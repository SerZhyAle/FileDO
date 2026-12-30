//go:build windows

package sandbox

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	appContainerNamePrefix = "FileDO.Sandbox."

	procThreadAttributeSecurityCapabilities uintptr = 0x00020009

	capabilityInternetClient             = "S-1-15-3-1"
	capabilityPrivateNetworkClientServer = "S-1-15-3-3"
)

// securityCapabilities mirrors Win32 SECURITY_CAPABILITIES.
type securityCapabilities struct {
	appContainerSID *windows.SID
	capabilities    *windows.SIDAndAttributes
	capabilityCount uint32
	reserved        uint32
}

// LaunchStrict starts opts.Program inside the strict sandbox tier: a per-run
// AppContainer with no network capability unless cfg.AllowNetwork, journaled
// ACL grants on the explicit paths and on the program image, an isolated TEMP
// folder, and a shared Job Object adopted before the main thread resumes.
// An empty opts.Dir starts the process in the isolated TEMP folder, because
// the caller's current folder is not granted to the container.
// Windows never lets an AppContainer reach a listener on the same computer
// (loopback or its own LAN address), with or without cfg.AllowNetwork.
func LaunchStrict(cfg Config, opts LaunchOptions) (_ *LaunchInfo, retErr error) {
	norm, err := cfg.Normalize()
	if err != nil {
		return nil, err
	}
	if norm.Tier != TierStrict {
		return nil, fmt.Errorf("%w: LaunchStrict requires tier strict, got %s", ErrInvalidConfig, norm.Tier)
	}
	if strings.TrimSpace(opts.Program) == "" {
		return nil, fmt.Errorf("%w: program path must not be empty", ErrInvalidConfig)
	}
	if err := checkAppContainerSupport(); err != nil {
		return nil, err
	}

	// Best-effort sweep of dead-owner journals before creating new state.
	_, _ = SweepStale()

	appPath, err := resolveProgramPath(opts.Program, opts.Dir)
	if err != nil {
		return nil, err
	}
	grants, err := strictGrants(norm, appPath)
	if err != nil {
		return nil, err
	}

	journalID, err := NewJournalID()
	if err != nil {
		return nil, err
	}
	containerName := appContainerNamePrefix + strings.Replace(journalID, "-", ".", 1)
	sid, err := deriveAppContainerSID(containerName)
	if err != nil {
		return nil, err
	}
	journalDir, err := JournalDir()
	if err != nil {
		return nil, err
	}
	entry := JournalEntry{
		ID:            journalID,
		Tier:          TierStrict,
		ContainerName: containerName,
		ContainerSID:  sid.String(),
		TempDir:       filepath.Join(journalDir, tempDirPrefix+journalID),
		GrantedPaths:  grants,
	}
	// The journal is on disk before the profile, the folder or any ACE exists.
	if _, err := WriteJournal(entry); err != nil {
		return nil, fmt.Errorf("write strict sandbox journal: %w", err)
	}

	var job windows.Handle
	var pi windows.ProcessInformation
	defer func() {
		if retErr == nil {
			return
		}
		if pi.Process != 0 {
			_ = windows.TerminateProcess(pi.Process, 1)
			_, _ = windows.WaitForSingleObject(pi.Process, uint32(defaultJobTerminateWait.Milliseconds()))
			_ = windows.CloseHandle(pi.Process)
		}
		if pi.Thread != 0 {
			_ = windows.CloseHandle(pi.Thread)
		}
		if job != 0 {
			_ = windows.CloseHandle(job)
		}
		if rerr := releaseOwnJournal(journalDir, entry); rerr != nil {
			retErr = errors.Join(retErr, rerr)
		}
	}()

	if err := createAppContainerProfile(containerName); err != nil {
		return nil, err
	}
	childTemp := containerTempPath(entry.TempDir, containerName)
	if err := os.MkdirAll(childTemp, 0o700); err != nil {
		return nil, fmt.Errorf("create sandbox temp folder: %w", err)
	}
	// The journal lock also serializes DACL read-modify-write between parallel
	// runs that grant the same folder.
	if err := withJournalLock(journalDir, func() error {
		if err := GrantPathAccess(entry.TempDir, sid, AccessReadWrite); err != nil {
			return fmt.Errorf("grant sandbox temp folder: %w", err)
		}
		for _, g := range grants {
			mode := AccessReadOnly
			if g.Mode == AccessReadWrite.String() {
				mode = AccessReadWrite
			}
			if err := GrantPathAccess(g.Path, sid, mode); err != nil {
				return fmt.Errorf("grant %s access on %s: %w", g.Mode, g.Path, err)
			}
		}
		return nil
	}); err != nil {
		return nil, err
	}

	job, err = NewJob(norm)
	if err != nil {
		return nil, err
	}
	if err := createInAppContainer(sid, norm.AllowNetwork, appPath, entry.TempDir, childTemp, opts, &pi); err != nil {
		return nil, err
	}

	// Adopt into the Job Object before resuming the main thread so no child
	// can ever execute or spawn outside the resource limits.
	if err := AssignProcessToJob(job, pi.Process); err != nil {
		return nil, fmt.Errorf("adopt strict sandbox process into job: %w", err)
	}
	if !opts.StartSuspended {
		if _, err := windows.ResumeThread(pi.Thread); err != nil {
			return nil, fmt.Errorf("resume strict sandbox process: %w", err)
		}
		_ = windows.CloseHandle(pi.Thread)
		pi.Thread = 0
	}

	info := &LaunchInfo{
		Tier:          TierStrict,
		PID:           int(pi.ProcessId),
		ProcessHandle: pi.Process,
		ThreadHandle:  pi.Thread,
		JobHandle:     job,
		ContainerName: containerName,
		ContainerSID:  entry.ContainerSID,
		TempDir:       entry.TempDir,
		JournalID:     journalID,
	}
	var (
		once        sync.Once
		teardownErr error
	)
	info.Teardown = func() error {
		once.Do(func() {
			var errs []error
			if info.JobHandle != 0 && info.JobHandle != windows.InvalidHandle {
				if terr := TerminateJob(info.JobHandle, 1, defaultJobTerminateWait); terr != nil {
					errs = append(errs, terr)
				}
			}
			if rerr := releaseOwnJournal(journalDir, entry); rerr != nil {
				errs = append(errs, rerr)
			}
			info.CloseHandles()
			teardownErr = errors.Join(errs...)
		})
		return teardownErr
	}
	return info, nil
}

// releaseOwnJournal undoes everything one strict run recorded. The record
// stays on disk when any step fails, so a later SweepStale retries it.
func releaseOwnJournal(journalDir string, entry JournalEntry) error {
	return withJournalLock(journalDir, func() error {
		var report SweepReport
		releaseJournalEntry(journalDir, entry.ID, entry, deleteAppContainerProfile, &report)
		if len(report.Errors) > 0 {
			return errors.New(strings.Join(report.Errors, "; "))
		}
		return nil
	})
}

// strictGrants lists the explicit grants of cfg plus read and execute on the
// program image. Read-only grants and images under the system folders are left
// out: every AppContainer can read those already, and their DACLs normally
// cannot be changed. Every path must exist before any state is created.
func strictGrants(cfg Config, appPath string) ([]JournalGrant, error) {
	var grants []JournalGrant
	add := func(field, path string, mode AccessMode) error {
		if _, err := os.Stat(path); err != nil {
			return fmt.Errorf("stat %s %s: %w", field, path, err)
		}
		if mode == AccessReadOnly && inSystemFolder(path) {
			return nil
		}
		grants = append(grants, JournalGrant{Path: path, Mode: mode.String()})
		return nil
	}
	for _, p := range cfg.ReadOnlyPaths {
		if err := add("readOnlyPath", p, AccessReadOnly); err != nil {
			return nil, err
		}
	}
	for _, p := range cfg.ReadWritePaths {
		if err := add("readWritePath", p, AccessReadWrite); err != nil {
			return nil, err
		}
	}
	listed := slices.ContainsFunc(grants, func(g JournalGrant) bool { return strings.EqualFold(g.Path, appPath) })
	if !listed {
		if err := add("program", appPath, AccessReadOnly); err != nil {
			return nil, err
		}
	}
	return grants, nil
}

// inSystemFolder reports whether path is Windows or Program Files or lies under
// one, which Windows already opens to every AppContainer for reading.
func inSystemFolder(path string) bool {
	clean := strings.ToLower(filepath.Clean(path))
	for _, id := range []*windows.KNOWNFOLDERID{
		windows.FOLDERID_Windows,
		windows.FOLDERID_ProgramFiles,
		windows.FOLDERID_ProgramFilesX64,
		windows.FOLDERID_ProgramFilesX86,
	} {
		root, err := windows.KnownFolderPath(id, 0)
		if err != nil || root == "" {
			continue
		}
		root = strings.ToLower(filepath.Clean(root))
		if clean == root || strings.HasPrefix(clean, root+`\`) {
			return true
		}
	}
	return false
}

// createInAppContainer starts appPath suspended with the container SID and,
// only when allowNetwork, the two network capability SIDs.
func createInAppContainer(sid *windows.SID, allowNetwork bool, appPath, tempDir, childTemp string, opts LaunchOptions, pi *windows.ProcessInformation) error {
	var pinner runtime.Pinner
	defer pinner.Unpin()
	pinner.Pin(sid)

	sc := securityCapabilities{appContainerSID: sid}
	if allowNetwork {
		var caps []windows.SIDAndAttributes
		for _, raw := range []string{capabilityInternetClient, capabilityPrivateNetworkClientServer} {
			capSID, err := windows.StringToSid(raw)
			if err != nil {
				return fmt.Errorf("parse capability SID %s: %w", raw, err)
			}
			pinner.Pin(capSID)
			caps = append(caps, windows.SIDAndAttributes{Sid: capSID, Attributes: windows.SE_GROUP_ENABLED})
		}
		pinner.Pin(&caps[0])
		sc.capabilities = &caps[0]
		sc.capabilityCount = uint32(len(caps))
	}
	pinner.Pin(&sc)

	// Same base token as the light tier, so an elevated caller does not hand
	// administrator groups or privileges to the container.
	token, err := createLightToken()
	if err != nil {
		return err
	}
	defer token.Close()

	inH, outH, errH, handleList, cleanupStdio, err := prepareStdioHandles(opts)
	if err != nil {
		return err
	}
	defer cleanupStdio()

	attrList, err := windows.NewProcThreadAttributeList(2)
	if err != nil {
		return fmt.Errorf("init process attribute list: %w", err)
	}
	defer attrList.Delete()
	pinner.Pin(&handleList[0])
	if err := attrList.Update(
		windows.PROC_THREAD_ATTRIBUTE_HANDLE_LIST,
		unsafe.Pointer(&handleList[0]),
		uintptr(len(handleList))*unsafe.Sizeof(handleList[0]),
	); err != nil {
		return fmt.Errorf("set handle allow-list attribute: %w", err)
	}
	if err := attrList.Update(
		procThreadAttributeSecurityCapabilities,
		unsafe.Pointer(&sc),
		unsafe.Sizeof(sc),
	); err != nil {
		return fmt.Errorf("set security capabilities attribute: %w", err)
	}

	appPtr, err := windows.UTF16PtrFromString(appPath)
	if err != nil {
		return fmt.Errorf("encode program path: %w", err)
	}
	cmdLine, err := windows.UTF16FromString(windows.ComposeCommandLine(append([]string{opts.Program}, opts.Args...)))
	if err != nil {
		return fmt.Errorf("encode command line: %w", err)
	}
	dir := opts.Dir
	if dir == "" {
		dir = childTemp
	}
	dirPtr, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return fmt.Errorf("encode working directory: %w", err)
	}
	env := opts.Env
	if env == nil {
		env = os.Environ()
	}
	// Windows replaces TEMP and TMP of an AppContainer with
	// %LOCALAPPDATA%\Packages\<name>\AC\Temp, computed from the block given
	// here. Pointing LOCALAPPDATA at the run folder keeps them inside it.
	envBlock := buildUnicodeEnvBlock(append(slices.Clone(env), "LOCALAPPDATA="+tempDir, "TEMP="+childTemp, "TMP="+childTemp))

	var siEx windows.StartupInfoEx
	siEx.Cb = uint32(unsafe.Sizeof(siEx))
	siEx.Flags = windows.STARTF_USESTDHANDLES
	siEx.StdInput = inH
	siEx.StdOutput = outH
	siEx.StdErr = errH
	siEx.ProcThreadAttributeList = attrList.List()

	flags := uint32(windows.CREATE_SUSPENDED | windows.CREATE_UNICODE_ENVIRONMENT | extStartupInfoPresent)
	if opts.NoWindow {
		flags |= windows.CREATE_NO_WINDOW
	}
	if err := windows.CreateProcessAsUser(token, appPtr, &cmdLine[0], nil, nil, true, flags, &envBlock[0], dirPtr, &siEx.StartupInfo, pi); err != nil {
		*pi = windows.ProcessInformation{}
		return fmt.Errorf("CreateProcessAsUserW (strict sandbox): %w", err)
	}
	return nil
}

// containerTempPath is the TEMP folder Windows gives a container whose
// LOCALAPPDATA is runDir.
func containerTempPath(runDir, containerName string) string {
	return filepath.Join(runDir, "Packages", strings.ToLower(containerName), "AC", "Temp")
}

// userenvProc resolves one userenv.dll entry point on demand; nothing is
// loaded until a strict run or a sweep of one needs it.
func userenvProc(name string) (*windows.LazyProc, error) {
	proc := windows.NewLazySystemDLL("userenv.dll").NewProc(name)
	if err := proc.Find(); err != nil {
		return nil, fmt.Errorf("%w: userenv.dll %s: %v", ErrTierUnavailable, name, err)
	}
	return proc, nil
}

func checkAppContainerSupport() error {
	for _, name := range []string{"CreateAppContainerProfile", "DeriveAppContainerSidFromAppContainerName", "DeleteAppContainerProfile"} {
		if _, err := userenvProc(name); err != nil {
			return err
		}
	}
	return nil
}

func hresultError(call string, r1 uintptr) error {
	if int32(r1) >= 0 {
		return nil
	}
	return fmt.Errorf("%s: HRESULT 0x%08X", call, uint32(r1))
}

func deriveAppContainerSID(name string) (*windows.SID, error) {
	proc, err := userenvProc("DeriveAppContainerSidFromAppContainerName")
	if err != nil {
		return nil, err
	}
	namePtr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	var sid *windows.SID
	r1, _, _ := proc.Call(uintptr(unsafe.Pointer(namePtr)), uintptr(unsafe.Pointer(&sid)))
	if err := hresultError("DeriveAppContainerSidFromAppContainerName", r1); err != nil {
		return nil, err
	}
	defer windows.FreeSid(sid)
	return sid.Copy()
}

func createAppContainerProfile(name string) error {
	proc, err := userenvProc("CreateAppContainerProfile")
	if err != nil {
		return err
	}
	namePtr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return err
	}
	descPtr, err := windows.UTF16PtrFromString("FileDO per-run sandbox")
	if err != nil {
		return err
	}
	var sid *windows.SID
	r1, _, _ := proc.Call(
		uintptr(unsafe.Pointer(namePtr)),
		uintptr(unsafe.Pointer(namePtr)),
		uintptr(unsafe.Pointer(descPtr)),
		0,
		0,
		uintptr(unsafe.Pointer(&sid)),
	)
	if err := hresultError("CreateAppContainerProfile", r1); err != nil {
		return err
	}
	_ = windows.FreeSid(sid)
	return nil
}

// deleteAppContainerProfile removes a per-run profile. It refuses any name
// outside FileDO's own prefix, so a damaged journal cannot delete the profile
// of an installed application.
func deleteAppContainerProfile(name string) error {
	if !strings.HasPrefix(name, appContainerNamePrefix) {
		return fmt.Errorf("refuse to delete foreign AppContainer profile %q", name)
	}
	proc, err := userenvProc("DeleteAppContainerProfile")
	if err != nil {
		return err
	}
	namePtr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return err
	}
	r1, _, _ := proc.Call(uintptr(unsafe.Pointer(namePtr)))
	return hresultError("DeleteAppContainerProfile", r1)
}
