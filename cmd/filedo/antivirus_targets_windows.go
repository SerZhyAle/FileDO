package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"filedo/servwire"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// The antivirus targets (APP-COMMANDS section 22, FILEDO-1869) come from the program's own installation
// and never from a caller: the folder of the running program, the folders the installers recorded in the
// machine registry and the folder of the registered service.

// avBinaries are the program's own executables and libraries, relative to an installation folder. The
// service program is not here: only its service entry names it.
var avBinaries = []string{
	"filedo.exe", "filedo_win.exe", "filedo_commander.exe", "filedo_check.exe", "filedo_fill.exe",
	"filedo_test.exe", "FileDOShell.dll", `fms-share-worker\fms-share-worker.exe`,
}

const avServiceImage = "filedoserv.exe"

// avInstall is where the parts of this installation may be. An empty member is a part that is not there.
type avInstall struct {
	ExeDir       string // the folder of the running program
	InstallDir   string // HKLM, written by the installer
	CommanderDir string // HKLM, written by the installer; Commander has a folder of its own
	ServiceExe   string // the program of the service entry
}

// avTargets is what Defender is asked to exclude. Stale is what an earlier selection of the same
// installation may have left in the list (a folder that is writable now, a file a folder covers now):
// add never writes it, remove clears it too.
type avTargets struct {
	Paths     []string
	Processes []string
	Stale     []string
}

// avForbidden are the places whose exclusion would expose unrelated files.
type avForbidden struct {
	Trees []string // refused at, below and above
	Exact []string // refused at and above; a folder of its own below is allowed
	Names []string // a folder of this name anywhere in the path, so another profile's or a moved one counts
}

type avSelector struct {
	forbidden avForbidden
	adminOnly func(dir string) error // nil when administrators alone can write the whole tree
	resolve   func(path string) (string, error)
}

func avSystemSelector() avSelector {
	return avSelector{forbidden: avSystemForbidden(), adminOnly: avAdminOnlyTree, resolve: avFinalPath}
}

// targets selects what to exclude for the installation in. A folder replaces its files only when an
// installer or the service entry names it, it is no forbidden place and administrators alone can write it.
func (s avSelector) targets(in avInstall) (avTargets, error) {
	var t avTargets
	var files, folders []string
	add := func(list *[]string, path string) {
		for _, have := range *list {
			if strings.EqualFold(have, path) {
				return
			}
		}
		*list = append(*list, path)
	}
	take := func(path string) error {
		if st, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) || err == nil && st.IsDir() {
			return nil
		} else if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		final, err := s.resolve(path)
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		// Defender reads these as a wildcard or a variable, which would widen the exclusion.
		if strings.ContainsAny(final, "*?%") {
			return fmt.Errorf("%s: a path with *, ? or %% cannot be excluded", final)
		}
		add(&files, final)
		return nil
	}

	registered := []string{in.InstallDir, in.CommanderDir}
	for _, dir := range []string{in.ExeDir, in.InstallDir, in.CommanderDir} {
		if !filepath.IsAbs(dir) {
			continue
		}
		for _, name := range avBinaries {
			if err := take(filepath.Join(dir, name)); err != nil {
				return t, err
			}
		}
	}
	if filepath.IsAbs(in.ServiceExe) && strings.EqualFold(filepath.Base(in.ServiceExe), avServiceImage) {
		if err := take(in.ServiceExe); err != nil {
			return t, err
		}
		registered = append(registered, filepath.Dir(in.ServiceExe))
	}
	if len(files) == 0 {
		return t, errors.New("none of the program's own files was found")
	}

	var protected []string
	for _, dir := range registered {
		if !filepath.IsAbs(dir) {
			continue
		}
		final, err := s.resolve(filepath.Clean(dir))
		if err != nil || strings.ContainsAny(final, "*?%") || s.forbidden.refuses(final) {
			continue
		}
		// A folder that holds none of the files is not this installation.
		if !avHoldsAny(final, files) {
			continue
		}
		add(&folders, final)
		if s.adminOnly(final) == nil {
			add(&protected, final)
		}
	}

	for _, dir := range protected {
		if !avBelowAny(dir, protected) {
			add(&t.Paths, dir)
		}
	}
	for _, file := range files {
		if avIsExe(file) {
			t.Processes = append(t.Processes, file)
		}
		if !avBelowAny(file, t.Paths) {
			add(&t.Paths, file)
		}
	}
	for _, old := range append(folders, files...) {
		listed := false
		for _, p := range t.Paths {
			listed = listed || strings.EqualFold(p, old)
		}
		if !listed {
			add(&t.Stale, old)
		}
	}
	return t, nil
}

func avIsExe(path string) bool { return strings.EqualFold(filepath.Ext(path), ".exe") }

// avBelow reports whether path is below dir, not dir itself.
func avBelow(path, dir string) bool {
	prefix := strings.TrimRight(dir, `\`) + `\`
	return len(path) > len(prefix) && strings.EqualFold(path[:len(prefix)], prefix)
}

func avBelowAny(path string, dirs []string) bool {
	for _, d := range dirs {
		if avBelow(path, d) {
			return true
		}
	}
	return false
}

// avHoldsAny reports whether dir holds one of paths below it.
func avHoldsAny(dir string, paths []string) bool {
	for _, p := range paths {
		if avBelow(p, dir) {
			return true
		}
	}
	return false
}

// refuses reports whether dir must never be a path exclusion: a drive or share root, a user data, desktop,
// download or temporary folder, or a folder above one of them.
func (f avForbidden) refuses(dir string) bool {
	dir = filepath.Clean(dir)
	volume := filepath.VolumeName(dir)
	if len(volume) != 2 || volume[1] != ':' || !filepath.IsAbs(dir) || len(dir) == len(volume)+1 {
		return true
	}
	for _, part := range strings.Split(dir[len(volume):], `\`) {
		for _, name := range f.Names {
			if strings.EqualFold(part, name) {
				return true
			}
		}
	}
	for _, root := range f.Trees {
		if strings.EqualFold(dir, root) || avBelow(dir, root) || avBelow(root, dir) {
			return true
		}
	}
	for _, root := range f.Exact {
		if strings.EqualFold(dir, root) || avBelow(root, dir) {
			return true
		}
	}
	return false
}

func avSystemForbidden() avForbidden {
	f := avForbidden{Names: []string{"Downloads", "Desktop", "Temp", "tmp"}}
	known := func(list *[]string, ids ...*windows.KNOWNFOLDERID) {
		for _, id := range ids {
			if p, err := windows.KnownFolderPath(id, windows.KF_FLAG_DONT_VERIFY); err == nil && p != "" {
				*list = append(*list, filepath.Clean(p))
			}
		}
	}
	known(&f.Trees, windows.FOLDERID_UserProfiles, windows.FOLDERID_Profile, windows.FOLDERID_Public,
		windows.FOLDERID_ProgramData, windows.FOLDERID_Windows, windows.FOLDERID_Desktop, windows.FOLDERID_Downloads,
		windows.FOLDERID_Documents, windows.FOLDERID_Pictures, windows.FOLDERID_Music, windows.FOLDERID_Videos,
		windows.FOLDERID_RoamingAppData, windows.FOLDERID_LocalAppData)
	known(&f.Exact, windows.FOLDERID_ProgramFiles, windows.FOLDERID_ProgramFilesX86,
		windows.FOLDERID_ProgramFilesCommon, windows.FOLDERID_ProgramFilesCommonX86)
	f.Trees = append(f.Trees, filepath.Clean(os.TempDir()))
	return f
}

// avFinalPath is the drive-letter path path leads to, every junction and symbolic link resolved.
func avFinalPath(path string) (string, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return "", err
	}
	h, err := windows.CreateFile(name, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n, err := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), 0)
	if err != nil {
		return "", err
	}
	if n == 0 || int(n) >= len(buf) {
		return "", errors.New("the final path does not fit")
	}
	final, ok := strings.CutPrefix(windows.UTF16ToString(buf[:n]), `\\?\`)
	if !ok || len(final) < 3 || final[1] != ':' {
		return "", errors.New("it is not on a drive of this computer")
	}
	return final, nil
}

// The rights that let an account change what a path exclusion covers.
const (
	avFileWriteEA     = 0x0010
	avFileDeleteChild = 0x0040

	// avReplaceRights, asked of the folders above, rename or delete an element or rewrite who may.
	avReplaceRights = windows.DELETE | windows.WRITE_DAC | windows.WRITE_OWNER | windows.GENERIC_ALL | avFileDeleteChild
	// avWriteRights, asked of the folder and everything in it, also write a file or add one.
	avWriteRights = avReplaceRights | windows.GENERIC_WRITE | windows.FILE_WRITE_DATA | windows.FILE_APPEND_DATA |
		avFileWriteEA | windows.FILE_WRITE_ATTRIBUTES

	avTreeLimit = 10000 // a bigger tree is not an installation; its files are listed instead
)

var avTrustedSIDs = map[string]bool{
	"S-1-5-18":     true, // SYSTEM
	"S-1-5-32-544": true, // Administrators
	"S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464": true, // TrustedInstaller
}

const (
	avCreatorOwnerSID = "S-1-3-0" // inherited by what is created later, which only a writer can create
	avOwnerRightsSID  = "S-1-3-4" // grants to the owner, who is held to avTrustedSIDs
)

// avAdminOnlyTree is nil when dir is on a local fixed drive, administrators alone can write dir and
// everything below it, no link leads out of it and no account can replace a folder above it. Anything
// that cannot be read refuses.
func avAdminOnlyTree(dir string) error {
	root, err := windows.UTF16PtrFromString(filepath.VolumeName(dir) + `\`)
	if err != nil {
		return err
	}
	if windows.GetDriveType(root) != windows.DRIVE_FIXED {
		return errors.New("it is not on a local fixed drive")
	}
	seen := 0
	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if seen++; seen > avTreeLimit {
			return errors.New("the folder holds too much to be checked")
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if a, ok := info.Sys().(*syscall.Win32FileAttributeData); !ok || a.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
			return fmt.Errorf("%s is a link", path)
		}
		return avPathHeld(path, avWriteRights, d.IsDir())
	})
	if err != nil {
		return err
	}
	for up := filepath.Dir(dir); ; up = filepath.Dir(up) {
		if err := avPathHeld(up, avReplaceRights, false); err != nil {
			return err
		}
		if filepath.Dir(up) == up {
			return nil
		}
	}
}

func avPathHeld(path string, rights uint32, inherited bool) error {
	sd, err := windows.GetNamedSecurityInfo(`\\?\`+path, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err == nil {
		err = avHeldByAdmins(sd, rights, inherited)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

// avHeldByAdmins refuses an owner outside avTrustedSIDs and any other account granted one of rights. With
// inherited, a grant that only what is created in the folder receives counts too. A denial is not taken
// away from a grant, which only refuses more.
func avHeldByAdmins(sd *windows.SECURITY_DESCRIPTOR, rights uint32, inherited bool) error {
	owner, _, err := sd.Owner()
	if err != nil || owner == nil {
		return errors.New("its owner cannot be read")
	}
	if !avTrustedSIDs[owner.String()] {
		return fmt.Errorf("it is owned by %s", owner)
	}
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil { // no list at all grants everything to everyone
		return errors.New("it has no readable access list")
	}
	for i := uint32(0); i < uint32(dacl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil {
			return fmt.Errorf("its access list cannot be read: %w", err)
		}
		if ace.Header.AceFlags&windows.INHERIT_ONLY_ACE != 0 && !inherited {
			continue
		}
		switch ace.Header.AceType {
		case 1, 6, 10, 12: // the denial kinds
			continue
		case 0, 9: // allowed, allowed with a condition
		default:
			return fmt.Errorf("its access list has an entry of unknown kind %d", ace.Header.AceType)
		}
		if uint32(ace.Mask)&rights == 0 {
			continue
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart)).String()
		if !avTrustedSIDs[sid] && sid != avOwnerRightsSID && sid != avCreatorOwnerSID {
			return fmt.Errorf("account %s can change it", sid)
		}
	}
	return nil
}

// avInstallFromSystem reads where the parts of this installation are. A missing registry value is a part
// that is not installed.
func avInstallFromSystem() (avInstall, error) {
	var in avInstall
	exe, err := os.Executable()
	if err != nil {
		return in, err
	}
	if exe, err = avFinalPath(exe); err != nil {
		return in, fmt.Errorf("the program path: %w", err)
	}
	in.ExeDir = filepath.Dir(exe)
	read := func(key, name string) (string, error) {
		k, err := registry.OpenKey(registry.LOCAL_MACHINE, key, registry.QUERY_VALUE|registry.WOW64_64KEY)
		if errors.Is(err, registry.ErrNotExist) {
			return "", nil
		} else if err != nil {
			return "", fmt.Errorf(`HKLM\%s: %w`, key, err)
		}
		defer k.Close()
		v, kind, err := k.GetStringValue(name)
		if errors.Is(err, registry.ErrNotExist) {
			return "", nil
		} else if err != nil {
			return "", fmt.Errorf(`HKLM\%s %s: %w`, key, name, err)
		}
		if kind == registry.EXPAND_SZ {
			return registry.ExpandString(v)
		}
		return v, nil
	}
	if in.InstallDir, err = read(`Software\FileDO`, "InstallPath"); err != nil {
		return in, err
	}
	if in.CommanderDir, err = read(`Software\FileDO`, "CommanderPath"); err != nil {
		return in, err
	}
	line, err := read(`SYSTEM\CurrentControlSet\Services\`+servwire.ServiceName, "ImagePath")
	if err != nil || line == "" {
		return in, err
	}
	args, err := windows.DecomposeCommandLine(line)
	if err != nil {
		return in, fmt.Errorf("the service entry: %w", err)
	}
	if len(args) > 0 {
		in.ServiceExe = args[0]
	}
	return in, nil
}
