//go:build windows

package sandbox

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	disableMaxPrivilege          uint32 = 0x1
	extStartupInfoPresent        uint32 = 0x00080000
	defaultLightJobTerminateWait        = 5 * time.Second
)

// LaunchLight starts opts.Program inside the light sandbox tier: a restricted
// Low-IL primary token with privileges stripped and administrator/elevated SIDs
// disabled, journaled Low-IL write labels on explicit ReadWritePaths only, and
// a shared Job Object adopted before resuming the main thread.
func LaunchLight(cfg Config, opts LaunchOptions) (*LaunchInfo, error) {
	norm, err := cfg.Normalize()
	if err != nil {
		return nil, err
	}
	if norm.Tier != TierLight {
		return nil, fmt.Errorf("%w: LaunchLight requires tier light, got %s", ErrInvalidConfig, norm.Tier)
	}
	if strings.TrimSpace(opts.Program) == "" {
		return nil, fmt.Errorf("%w: program path must not be empty", ErrInvalidConfig)
	}

	// Best-effort sweep of dead-owner journals before mutating labels.
	_, _ = SweepStale()

	appPath, err := resolveProgramPath(opts.Program, opts.Dir)
	if err != nil {
		return nil, err
	}

	grants := make([]JournalGrant, 0, len(norm.ReadWritePaths))
	for _, p := range norm.ReadWritePaths {
		if _, err := os.Stat(p); err != nil {
			return nil, fmt.Errorf("stat readWritePath %s: %w", p, err)
		}
		origLabel, err := ReadExplicitLabelSDDL(p)
		if err != nil {
			return nil, fmt.Errorf("read existing label on %s: %w", p, err)
		}
		grants = append(grants, JournalGrant{
			Path:          p,
			Mode:          AccessReadWrite.String(),
			LabelModified: true,
			OriginalLabel: origLabel,
		})
	}

	journalID := ""
	if len(grants) > 0 {
		journalID, err = NewJournalID()
		if err != nil {
			return nil, err
		}
		if _, err := WriteJournal(JournalEntry{
			ID:           journalID,
			Tier:         TierLight,
			GrantedPaths: grants,
		}); err != nil {
			return nil, fmt.Errorf("write light sandbox journal: %w", err)
		}
	}

	rollbackLabels := func(applied int) error {
		var errs []error
		for i := applied - 1; i >= 0; i-- {
			g := grants[i]
			if rerr := RestoreMandatoryLabel(g.Path, g.OriginalLabel); rerr != nil && !isNotFoundErr(rerr) {
				errs = append(errs, rerr)
			}
		}
		if len(errs) == 0 && journalID != "" {
			if rerr := RemoveJournal(journalID); rerr != nil {
				errs = append(errs, rerr)
			}
		}
		return errors.Join(errs...)
	}

	applied := 0
	for _, g := range grants {
		if err := SetLowIntegrityLabel(g.Path); err != nil {
			_ = rollbackLabels(applied)
			return nil, fmt.Errorf("grant Low-IL write on %s: %w", g.Path, err)
		}
		applied++
	}

	job, err := NewJob(norm)
	if err != nil {
		_ = rollbackLabels(applied)
		return nil, err
	}

	token, err := createLightToken()
	if err != nil {
		_ = windows.CloseHandle(job)
		_ = rollbackLabels(applied)
		return nil, err
	}
	tokenClosed := false
	closeToken := func() {
		if !tokenClosed {
			tokenClosed = true
			_ = token.Close()
		}
	}
	defer closeToken()

	inH, outH, errH, handleList, cleanupStdio, err := prepareStdioHandles(opts)
	if err != nil {
		_ = windows.CloseHandle(job)
		_ = rollbackLabels(applied)
		return nil, err
	}
	stdioCleaned := false
	cleanStdio := func() {
		if !stdioCleaned {
			stdioCleaned = true
			cleanupStdio()
		}
	}
	defer cleanStdio()

	attrList, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		_ = windows.CloseHandle(job)
		_ = rollbackLabels(applied)
		return nil, fmt.Errorf("init process attribute list: %w", err)
	}
	attrDeleted := false
	deleteAttrs := func() {
		if !attrDeleted {
			attrDeleted = true
			attrList.Delete()
		}
	}
	defer deleteAttrs()

	var pinner runtime.Pinner
	defer pinner.Unpin()
	pinner.Pin(&handleList[0])
	if err := attrList.Update(
		windows.PROC_THREAD_ATTRIBUTE_HANDLE_LIST,
		unsafe.Pointer(&handleList[0]),
		uintptr(len(handleList))*unsafe.Sizeof(handleList[0]),
	); err != nil {
		_ = windows.CloseHandle(job)
		_ = rollbackLabels(applied)
		return nil, fmt.Errorf("set handle allow-list attribute: %w", err)
	}

	appPtr, err := windows.UTF16PtrFromString(appPath)
	if err != nil {
		_ = windows.CloseHandle(job)
		_ = rollbackLabels(applied)
		return nil, fmt.Errorf("encode program path: %w", err)
	}
	cmdArgs := make([]string, 0, len(opts.Args)+1)
	cmdArgs = append(cmdArgs, opts.Program)
	cmdArgs = append(cmdArgs, opts.Args...)
	cmdLine, err := windows.UTF16FromString(windows.ComposeCommandLine(cmdArgs))
	if err != nil {
		_ = windows.CloseHandle(job)
		_ = rollbackLabels(applied)
		return nil, fmt.Errorf("encode command line: %w", err)
	}
	var dirPtr *uint16
	if opts.Dir != "" {
		dirPtr, err = windows.UTF16PtrFromString(opts.Dir)
		if err != nil {
			_ = windows.CloseHandle(job)
			_ = rollbackLabels(applied)
			return nil, fmt.Errorf("encode working directory: %w", err)
		}
	}
	envBlock := buildUnicodeEnvBlock(opts.Env)

	var siEx windows.StartupInfoEx
	siEx.Cb = uint32(unsafe.Sizeof(siEx))
	siEx.Flags = windows.STARTF_USESTDHANDLES
	siEx.StdInput = inH
	siEx.StdOutput = outH
	siEx.StdErr = errH
	siEx.ProcThreadAttributeList = attrList.List()

	creationFlags := uint32(windows.CREATE_SUSPENDED | windows.CREATE_UNICODE_ENVIRONMENT | extStartupInfoPresent)
	if opts.NoWindow {
		creationFlags |= windows.CREATE_NO_WINDOW
	}

	var pi windows.ProcessInformation
	err = windows.CreateProcessAsUser(
		token,
		appPtr,
		&cmdLine[0],
		nil,
		nil,
		true,
		creationFlags,
		&envBlock[0],
		dirPtr,
		&siEx.StartupInfo,
		&pi,
	)
	cleanStdio()
	deleteAttrs()
	closeToken()
	if err != nil {
		_ = windows.CloseHandle(job)
		_ = rollbackLabels(applied)
		return nil, fmt.Errorf("CreateProcessAsUserW (light sandbox): %w", err)
	}

	// Adopt into the Job Object before resuming the main thread so no child
	// can ever execute or spawn outside the resource limits.
	if err := AssignProcessToJob(job, pi.Process); err != nil {
		_ = windows.TerminateProcess(pi.Process, 1)
		_ = windows.CloseHandle(pi.Thread)
		_ = windows.CloseHandle(pi.Process)
		_ = windows.CloseHandle(job)
		_ = rollbackLabels(applied)
		return nil, fmt.Errorf("adopt light sandbox process into job: %w", err)
	}

	if !opts.StartSuspended {
		_, rerr := windows.ResumeThread(pi.Thread)
		_ = windows.CloseHandle(pi.Thread)
		pi.Thread = 0
		if rerr != nil {
			_ = TerminateJob(job, 1, defaultLightJobTerminateWait)
			_ = windows.CloseHandle(pi.Process)
			_ = windows.CloseHandle(job)
			_ = rollbackLabels(applied)
			return nil, fmt.Errorf("resume light sandbox process: %w", rerr)
		}
	}

	info := &LaunchInfo{
		Tier:          TierLight,
		PID:           int(pi.ProcessId),
		ProcessHandle: pi.Process,
		ThreadHandle:  pi.Thread,
		JobHandle:     job,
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
				if terr := TerminateJob(info.JobHandle, 1, defaultLightJobTerminateWait); terr != nil {
					errs = append(errs, terr)
				}
			}
			labelFailed := false
			for i := applied - 1; i >= 0; i-- {
				g := grants[i]
				if rerr := RestoreMandatoryLabel(g.Path, g.OriginalLabel); rerr != nil && !isNotFoundErr(rerr) {
					errs = append(errs, rerr)
					labelFailed = true
				}
			}
			if !labelFailed && journalID != "" {
				if rerr := RemoveJournal(journalID); rerr != nil {
					errs = append(errs, rerr)
				}
			}
			info.CloseHandles()
			teardownErr = errors.Join(errs...)
		})
		return teardownErr
	}

	return info, nil
}

func createLightToken() (windows.Token, error) {
	var current windows.Token
	if err := windows.OpenProcessToken(
		windows.CurrentProcess(),
		windows.TOKEN_DUPLICATE|windows.TOKEN_QUERY|windows.TOKEN_ADJUST_DEFAULT|windows.TOKEN_ASSIGN_PRIMARY,
		&current,
	); err != nil {
		return 0, fmt.Errorf("open process token: %w", err)
	}
	defer current.Close()

	groups, err := current.GetTokenGroups()
	if err != nil {
		return 0, fmt.Errorf("query token groups: %w", err)
	}
	defer runtime.KeepAlive(groups)

	elevatedTypes := []windows.WELL_KNOWN_SID_TYPE{
		windows.WinBuiltinAdministratorsSid,
		windows.WinBuiltinPowerUsersSid,
		windows.WinBuiltinAccountOperatorsSid,
		windows.WinBuiltinSystemOperatorsSid,
		windows.WinBuiltinPrintOperatorsSid,
		windows.WinBuiltinBackupOperatorsSid,
		windows.WinBuiltinReplicatorSid,
		windows.WinBuiltinRemoteDesktopUsersSid,
		windows.WinBuiltinNetworkConfigurationOperatorsSid,
		windows.WinBuiltinHyperVAdminsSid,
		windows.WinLocalAccountAndAdministratorSid,
	}

	var pinner runtime.Pinner
	defer pinner.Unpin()

	present := groups.AllGroups()
	disableSIDs := make([]windows.SIDAndAttributes, 0, len(elevatedTypes))
	for _, sidType := range elevatedTypes {
		sid, err := windows.CreateWellKnownSid(sidType)
		if err != nil {
			continue
		}
		if !tokenGroupsContain(present, sid) {
			continue
		}
		pinner.Pin(sid)
		disableSIDs = append(disableSIDs, windows.SIDAndAttributes{
			Sid:        sid,
			Attributes: 0,
		})
	}

	var disablePtr unsafe.Pointer
	if len(disableSIDs) > 0 {
		disablePtr = unsafe.Pointer(&disableSIDs[0])
	}

	var restricted windows.Token
	proc := windows.NewLazySystemDLL("advapi32.dll").NewProc("CreateRestrictedToken")
	r1, _, callErr := proc.Call(
		uintptr(current),
		uintptr(disableMaxPrivilege),
		uintptr(len(disableSIDs)),
		uintptr(disablePtr),
		0,
		0,
		0,
		0,
		uintptr(unsafe.Pointer(&restricted)),
	)
	if r1 == 0 {
		return 0, fmt.Errorf("CreateRestrictedToken: %w", callErr)
	}

	lowSID, err := windows.CreateWellKnownSid(windows.WinLowLabelSid)
	if err != nil {
		_ = restricted.Close()
		return 0, fmt.Errorf("create Low integrity SID: %w", err)
	}
	pinner.Pin(lowSID)

	tml := windows.Tokenmandatorylabel{
		Label: windows.SIDAndAttributes{
			Sid:        lowSID,
			Attributes: windows.SE_GROUP_INTEGRITY,
		},
	}
	if err := windows.SetTokenInformation(
		restricted,
		windows.TokenIntegrityLevel,
		(*byte)(unsafe.Pointer(&tml)),
		tml.Size(),
	); err != nil {
		_ = restricted.Close()
		return 0, fmt.Errorf("set token Low integrity level: %w", err)
	}

	if current.IsElevated() {
		if err := openDefaultDACLToUser(current, restricted); err != nil {
			_ = restricted.Close()
			return 0, err
		}
	}

	return restricted, nil
}

// openDefaultDACLToUser gives the account itself access to what a sandboxed
// process creates. The default DACL of an elevated token names only SYSTEM and
// the Administrators group; that group is disabled in restricted, so a program
// could not open even its own console and ended with 0xC0000142.
func openDefaultDACLToUser(current, restricted windows.Token) error {
	user, err := current.GetTokenUser()
	if err != nil {
		return fmt.Errorf("query token user: %w", err)
	}
	sd, err := windows.SecurityDescriptorFromString("D:(A;;GA;;;SY)(A;;GA;;;" + user.User.Sid.String() + ")")
	if err != nil {
		return fmt.Errorf("build token default DACL: %w", err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return fmt.Errorf("read token default DACL: %w", err)
	}
	var pinner runtime.Pinner
	defer pinner.Unpin()
	pinner.Pin(dacl)
	info := struct{ dacl *windows.ACL }{dacl}
	if err := windows.SetTokenInformation(
		restricted,
		windows.TokenDefaultDacl,
		(*byte)(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
	); err != nil {
		return fmt.Errorf("set token default DACL: %w", err)
	}
	runtime.KeepAlive(sd)
	return nil
}

func tokenGroupsContain(groups []windows.SIDAndAttributes, target *windows.SID) bool {
	for _, g := range groups {
		if g.Sid != nil && g.Sid.Equals(target) {
			return true
		}
	}
	return false
}

func resolveProgramPath(program, dir string) (string, error) {
	if strings.ContainsAny(program, `\/`) {
		candidate := program
		if !filepath.IsAbs(candidate) && dir != "" {
			candidate = filepath.Join(dir, candidate)
		}
		abs, err := filepath.Abs(candidate)
		if err != nil {
			return "", fmt.Errorf("resolve program %q: %w", program, err)
		}
		return abs, nil
	}
	found, err := exec.LookPath(program)
	if err != nil {
		return "", fmt.Errorf("locate program %q: %w", program, err)
	}
	return filepath.Abs(found)
}

func prepareStdioHandles(opts LaunchOptions) (inH, outH, errH windows.Handle, list []windows.Handle, cleanup func(), err error) {
	cur := windows.CurrentProcess()
	var owned []windows.Handle
	closeOwned := func() {
		for _, h := range owned {
			if h != 0 && h != windows.InvalidHandle {
				_ = windows.CloseHandle(h)
			}
		}
	}

	dupOrNul := func(src windows.Handle, access uint32) (windows.Handle, error) {
		if src != 0 && src != windows.InvalidHandle {
			var dup windows.Handle
			if derr := windows.DuplicateHandle(cur, src, cur, &dup, 0, true, windows.DUPLICATE_SAME_ACCESS); derr != nil {
				return 0, fmt.Errorf("duplicate stdio handle: %w", derr)
			}
			owned = append(owned, dup)
			return dup, nil
		}
		nulPtr, perr := windows.UTF16PtrFromString("NUL")
		if perr != nil {
			return 0, perr
		}
		sa := windows.SecurityAttributes{
			Length:        uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
			InheritHandle: 1,
		}
		h, oerr := windows.CreateFile(
			nulPtr,
			access,
			windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE,
			&sa,
			windows.OPEN_EXISTING,
			windows.FILE_ATTRIBUTE_NORMAL,
			0,
		)
		if oerr != nil {
			return 0, fmt.Errorf("open NUL for stdio: %w", oerr)
		}
		owned = append(owned, h)
		return h, nil
	}

	inH, err = dupOrNul(opts.Stdin, windows.GENERIC_READ)
	if err != nil {
		closeOwned()
		return 0, 0, 0, nil, nil, err
	}
	outH, err = dupOrNul(opts.Stdout, windows.GENERIC_WRITE)
	if err != nil {
		closeOwned()
		return 0, 0, 0, nil, nil, err
	}
	if opts.Stderr != 0 && opts.Stderr != windows.InvalidHandle && opts.Stderr == opts.Stdout {
		errH = outH
	} else {
		errH, err = dupOrNul(opts.Stderr, windows.GENERIC_WRITE)
		if err != nil {
			closeOwned()
			return 0, 0, 0, nil, nil, err
		}
	}

	addUnique := func(h windows.Handle) {
		if !slices.Contains(list, h) {
			list = append(list, h)
		}
	}
	addUnique(inH)
	addUnique(outH)
	addUnique(errH)

	return inH, outH, errH, list, closeOwned, nil
}

func buildUnicodeEnvBlock(env []string) []uint16 {
	if env == nil {
		env = os.Environ()
	}
	values := make(map[string]string, len(env))
	for _, entry := range env {
		eq := strings.IndexByte(entry, '=')
		if eq <= 0 {
			continue
		}
		if strings.IndexByte(entry, 0) >= 0 {
			continue
		}
		key := strings.ToLower(entry[:eq])
		values[key] = entry
	}
	keys := make([]string, 0, len(values))
	for k := range values {
		keys = append(keys, k)
	}
	slices.Sort(keys)

	var block []uint16
	for _, k := range keys {
		u, err := windows.UTF16FromString(values[k])
		if err != nil {
			continue
		}
		block = append(block, u...)
	}
	if len(block) == 0 {
		return []uint16{0, 0}
	}
	block = append(block, 0)
	return block
}
