//go:build windows

package main

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// Where TEMP points, and which drives could hold it (FILEDO-1296):
//
//	filedo tempdir [--json] [nohist]
//
// It reads the registry, the process environment and the drives, and writes
// nothing: writability is asked by opening the folder for adding a file, no
// file is created. A missing value or folder is an answer (exit 0); only a
// registry value Windows would not read makes the run incomplete.

type tempFolder struct {
	Exists    bool   `json:"exists"`
	Writable  bool   `json:"writable"`
	DriveRoot string `json:"driveRoot,omitempty"`
	DriveKind string `json:"driveKind"`
	FreeBytes *int64 `json:"freeBytes,omitempty"`
}

type tempValue struct {
	Present  bool        `json:"present"`
	Raw      string      `json:"raw,omitempty"`
	Expanded string      `json:"expanded,omitempty"`
	Type     string      `json:"type,omitempty"`
	Folder   *tempFolder `json:"folder,omitempty"` // user values only
	Reason   string      `json:"reason,omitempty"`
}

type tempInherited struct {
	Value       string `json:"value"`
	MatchesUser *bool  `json:"matchesUser"` // null when there is no stored user value to compare with
}

type tempDrive struct {
	Root       string `json:"root"`
	Kind       string `json:"kind"`
	FreeBytes  int64  `json:"freeBytes"`
	TotalBytes int64  `json:"totalBytes"`
	rank       int
}

type tempdirAnswer struct {
	User       map[string]*tempValue    `json:"user"`
	Machine    map[string]*tempValue    `json:"machine"`
	Process    map[string]tempInherited `json:"process"`
	Candidates []tempDrive              `json:"candidates"`
}

var tempVarNames = []string{"TEMP", "TMP"}

// Test seams.
var (
	tempRegReadFn = readTempRegistry
	tempDrivesFn  = listTempDrives
)

func readTempRegistry(machine bool, name string) (string, uint32, error) {
	root, path := registry.CURRENT_USER, `Environment`
	if machine {
		root, path = registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Control\Session Manager\Environment`
	}
	k, err := registry.OpenKey(root, path, registry.QUERY_VALUE)
	if err != nil {
		return "", 0, err
	}
	defer k.Close()
	return k.GetStringValue(name)
}

func readTempValue(machine bool, name string) (*tempValue, error) {
	raw, typ, err := tempRegReadFn(machine, name)
	if errors.Is(err, registry.ErrNotExist) {
		return &tempValue{}, nil
	}
	if err != nil {
		return &tempValue{Reason: err.Error()}, err
	}
	v := &tempValue{Present: true, Raw: raw, Expanded: raw, Type: "REG_SZ"}
	if typ == registry.EXPAND_SZ {
		v.Type = "REG_EXPAND_SZ"
		if x, xerr := registry.ExpandString(raw); xerr == nil {
			v.Expanded = x
		}
	}
	return v, nil
}

func inspectTempFolder(path string) *tempFolder {
	f := &tempFolder{DriveKind: OpDriveUnknown.String()}
	// A relative or empty value names no drive; do not borrow the current one.
	if !filepath.IsAbs(path) {
		return f
	}
	f.DriveRoot = filepath.VolumeName(path) + `\`
	f.DriveKind = detectOpDriveKind(path).String()
	if free, _, ok := diskSpaceOf(f.DriveRoot); ok {
		f.FreeBytes = &free
	}
	if info, err := os.Stat(path); err == nil && info.IsDir() {
		f.Exists = true
		f.Writable = canAddFile(path)
	}
	return f
}

// canAddFile asks Windows for the right to create a file in the folder.
func canAddFile(dir string) bool {
	p, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return false
	}
	h, err := windows.CreateFile(p, windows.FILE_WRITE_DATA,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	var flags uint32
	if windows.GetVolumeInformationByHandle(h, nil, 0, nil, nil, &flags, nil, 0) == nil && flags&windows.FILE_READ_ONLY_VOLUME != 0 {
		return false
	}
	return true
}

func diskSpaceOf(root string) (free, total int64, ok bool) {
	p, err := windows.UTF16PtrFromString(root)
	if err != nil {
		return 0, 0, false
	}
	var avail, all, allFree uint64
	if windows.GetDiskFreeSpaceEx(p, &avail, &all, &allFree) != nil {
		return 0, 0, false
	}
	return int64(avail), int64(all), true
}

// listTempDrives returns the fixed and RAM drives of this PC that answer.
func listTempDrives() []tempDrive {
	mask, err := windows.GetLogicalDrives()
	if err != nil {
		return nil
	}
	var out []tempDrive
	for i := 0; i < 26; i++ {
		if mask&(1<<i) == 0 {
			continue
		}
		root := string(rune('A'+i)) + `:\`
		p, err := windows.UTF16PtrFromString(root)
		if err != nil {
			continue
		}
		if t := windows.GetDriveType(p); t != windows.DRIVE_FIXED && t != windows.DRIVE_RAMDISK {
			continue
		}
		var flags uint32
		if windows.GetVolumeInformation(p, nil, 0, nil, nil, &flags, nil, 0) != nil || flags&windows.FILE_READ_ONLY_VOLUME != 0 {
			continue
		}
		free, total, ok := diskSpaceOf(root)
		if !ok {
			continue
		}
		out = append(out, tempDrive{Root: root, Kind: detectOpDriveKind(root).String(), FreeBytes: free, TotalBytes: total})
	}
	return out
}

// rankTempDrives drops removable, network and optical drives and puts the
// fastest first; equal kinds go by free space.
func rankTempDrives(in []tempDrive) []tempDrive {
	rank := map[string]int{
		OpDriveRAM.String(): 1, OpDriveNVMe.String(): 2, OpDriveSSD.String(): 3,
		OpDriveHDD.String(): 4, OpDriveUnknown.String(): 5,
	}
	out := []tempDrive{}
	for _, d := range in {
		if d.rank = rank[d.Kind]; d.rank != 0 {
			out = append(out, d)
		}
	}
	slices.SortStableFunc(out, func(a, b tempDrive) int {
		return cmp.Or(cmp.Compare(a.rank, b.rank), cmp.Compare(b.FreeBytes, a.FreeBytes))
	})
	return out
}

// sameTempPath compares two folder spellings, short (8.3) names included.
func sameTempPath(a, b string) bool {
	long := func(s string) string {
		p, err := windows.UTF16PtrFromString(s)
		if err != nil {
			return filepath.Clean(s)
		}
		buf := make([]uint16, 32768)
		n, err := windows.GetLongPathName(p, &buf[0], uint32(len(buf)))
		if err != nil || n == 0 || int(n) > len(buf) {
			return filepath.Clean(s)
		}
		return filepath.Clean(windows.UTF16ToString(buf[:n]))
	}
	return strings.EqualFold(long(a), long(b))
}

// gatherTempdir collects the answer; the error is the first registry value
// that could not be read.
func gatherTempdir() (tempdirAnswer, error) {
	a := tempdirAnswer{User: map[string]*tempValue{}, Machine: map[string]*tempValue{}, Process: map[string]tempInherited{}}
	var first error
	for _, name := range tempVarNames {
		u, uerr := readTempValue(false, name)
		m, merr := readTempValue(true, name)
		first = cmp.Or(first, uerr, merr)
		if u.Present {
			u.Folder = inspectTempFolder(u.Expanded)
		}
		a.User[name], a.Machine[name] = u, m

		in := tempInherited{Value: os.Getenv(name)}
		if u.Present {
			same := sameTempPath(in.Value, u.Expanded)
			in.MatchesUser = &same
		}
		a.Process[name] = in
	}
	a.Candidates = rankTempDrives(tempDrivesFn())
	return a, first
}

func printTempdir(a tempdirAnswer) {
	gb := func(n int64) string { return fmt.Sprintf("%.1f GB", float64(n)/(1<<30)) }
	show := func(scope, name string, v *tempValue) {
		switch {
		case v.Reason != "":
			fmt.Printf("  %-8s %-5s cannot be read: %s\n", scope, name, v.Reason)
		case !v.Present:
			fmt.Printf("  %-8s %-5s not set\n", scope, name)
		default:
			fmt.Printf("  %-8s %-5s %s  (%s: %s)\n", scope, name, v.Expanded, v.Type, v.Raw)
		}
		if f := v.Folder; f != nil {
			state := "folder is missing"
			if f.Exists {
				state = "folder is not writable"
				if f.Writable {
					state = "folder is writable"
				}
			}
			if f.FreeBytes != nil {
				state += ", " + gb(*f.FreeBytes) + " free"
			}
			fmt.Printf("                 %s; %s drive %s\n", state, f.DriveKind, f.DriveRoot)
		}
	}
	for _, name := range tempVarNames {
		show("user", name, a.User[name])
	}
	for _, name := range tempVarNames {
		show("machine", name, a.Machine[name])
	}
	for _, name := range tempVarNames {
		p := a.Process[name]
		note := ""
		if p.MatchesUser != nil && !*p.MatchesUser {
			note = "  (differs from the stored user value)"
		}
		fmt.Printf("  %-8s %-5s %s%s\n", "process", name, p.Value, note)
	}
	fmt.Println("\n  Drives that could hold TEMP, fastest first:")
	for _, d := range a.Candidates {
		fmt.Printf("    %s %-8s %s free of %s\n", d.Root, d.Kind, gb(d.FreeBytes), gb(d.TotalBytes))
	}
}

func handleTempdirCommand(args []string, hl *HistoryLogger) error {
	hl.SetCommand("tempdir", "", "tempdir")
	beginRun(runActs, "tempdir", "", append([]string{"tempdir"}, args...))
	if len(args) > 0 {
		if action := strings.ToLower(args[0]); action == "set" || action == "restore" {
			return handleTempdirWrite(action, args[1:], hl)
		}
	}
	if isDryRun() {
		return refuseDryRunOnReadOnly("tempdir", "asking where TEMP points is read-only")
	}
	if perr := refusePlanOutUnsupported("tempdir"); perr != nil {
		return perr
	}
	for _, tok := range args {
		if low := strings.ToLower(tok); low != "nohist" && low != "no_history" {
			return exitClassf(10, "tempdir takes set <folder>, restore or nothing, got %q", tok)
		}
	}

	a, err := gatherTempdir()
	if !jsonOutputMode {
		printTempdir(a)
	}
	runSetData(map[string]interface{}{"user": a.User, "machine": a.Machine, "process": a.Process, "candidates": a.Candidates})
	runSummary(fmt.Sprintf("user TEMP %s, %d drive(s) could hold it", cmp.Or(a.User["TEMP"].Expanded, "not set"), len(a.Candidates)))
	if err != nil {
		return preRunError(fmt.Errorf("tempdir incomplete: a registry value cannot be read: %w", err))
	}
	return nil
}
