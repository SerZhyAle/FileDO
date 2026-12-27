//go:build windows

package main

// `filedo copies` (FILEDO-0950): every filedo.exe this computer has in the places
// a program is started from - the search path, the installed programs and the
// family's known places, never the whole disk - with its version, the one that
// starts by default and the older ones. It reads version resources and the
// registry; it starts, updates, replaces and deletes nothing.

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	copiesWord    = "copies"
	copiesExeName = "filedo.exe"
)

// filedoCopy is one copy found.
type filedoCopy struct {
	Path    string `json:"path"`
	Version string `json:"version,omitempty"`
	Default bool   `json:"default"`
	Self    bool   `json:"self"`
	Carried bool   `json:"carried"`
	Host    string `json:"host,omitempty"`
	Older   bool   `json:"older"`
}

// copyCandidate is a place where a copy may lie. Host names the product that
// place belongs to; onPath marks a directory of the search path.
type copyCandidate struct {
	path   string
	host   string
	onPath bool
}

// The seams the tests swap.
type copyProbe struct {
	exists  func(string) bool
	version func(string) string
	same    func(a, b string) bool
}

func systemCopyProbe() copyProbe {
	return copyProbe{exists: siblingFileExists, version: fileStampVersion, same: copiesSameFile}
}

// collectFiledoCopies keeps each existing file once, in the order found. The
// first one that lies on the search path is the one started by default.
func collectFiledoCopies(candidates []copyCandidate, self string, probe copyProbe) []filedoCopy {
	var out []filedoCopy
	haveDefault := false
	for _, c := range candidates {
		if c.path == "" || !filepath.IsAbs(c.path) || !probe.exists(c.path) {
			continue
		}
		at := -1
		for i := range out {
			if probe.same(out[i].Path, c.path) {
				at = i
				break
			}
		}
		if at < 0 {
			out = append(out, filedoCopy{Path: filepath.Clean(c.path), Version: probe.version(c.path),
				Self: self != "" && probe.same(self, c.path), Carried: siblingIsCarried(c.path, probe.exists)})
			at = len(out) - 1
		}
		if out[at].Carried && out[at].Host == "" {
			out[at].Host = c.host
		}
		if c.onPath && !haveDefault {
			out[at].Default, haveDefault = true, true
		}
	}
	newest := newestCopy(out)
	for i := range out {
		out[i].Older = newest != nil && out[i].Version != "" && stampLess(out[i].Version, newest.Version)
	}
	return out
}

// newestCopy is the newest installed copy. A carried copy is private to the
// product that holds it (SIBLING-INVOCATION rule 7) and is never offered.
func newestCopy(copies []filedoCopy) *filedoCopy {
	var best *filedoCopy
	for i := range copies {
		c := &copies[i]
		if c.Carried || c.Version == "" {
			continue
		}
		if best == nil || stampLess(best.Version, c.Version) {
			best = c
		}
	}
	return best
}

// stampLess compares two yyMMddHHmm stamps.
func stampLess(a, b string) bool {
	if len(a) != len(b) {
		return len(a) < len(b)
	}
	return a < b
}

// isStampVersion is true for a release stamp; a development build has none.
func isStampVersion(v string) bool {
	if len(v) != 10 {
		return false
	}
	for _, r := range v {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// newerFiledoCopy is the installed copy newer than the running one, or nil.
func newerFiledoCopy() *filedoCopy {
	if !isStampVersion(version) {
		return nil
	}
	self, _ := os.Executable()
	best := newestCopy(collectFiledoCopies(systemCopyCandidates(self), self, systemCopyProbe()))
	if best == nil || !stampLess(version, best.Version) {
		return nil
	}
	return best
}

func stampFromVersionWords(ms, ls uint32) string {
	year, month, day, clock := ms>>16, ms&0xffff, ls>>16, ls&0xffff
	if year == 0 || year > 99 || month > 12 || day > 31 || clock > 2359 {
		return ""
	}
	return fmt.Sprintf("%02d%02d%02d%04d", year, month, day, clock)
}

// fileStampVersion reads FileDO's stamp from a file's version resource, without
// running the file. "" when it has none.
func fileStampVersion(path string) string {
	size, err := windows.GetFileVersionInfoSize(path, nil)
	if err != nil || size == 0 {
		return ""
	}
	buf := make([]byte, size)
	if err := windows.GetFileVersionInfo(path, 0, size, unsafe.Pointer(&buf[0])); err != nil {
		return ""
	}
	var fixed *windows.VS_FIXEDFILEINFO
	var n uint32
	if err := windows.VerQueryValue(unsafe.Pointer(&buf[0]), `\`, unsafe.Pointer(&fixed), &n); err != nil || fixed == nil || n == 0 {
		return ""
	}
	return stampFromVersionWords(fixed.FileVersionMS, fixed.FileVersionLS)
}

// copiesSameFile is true for two spellings of one file, a WinGet link and its
// package file included.
func copiesSameFile(a, b string) bool {
	if strings.EqualFold(filepath.Clean(a), filepath.Clean(b)) {
		return true
	}
	sa, errA := os.Stat(a)
	sb, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(sa, sb)
}

// systemCopyCandidates lists the places, the search path first and in its order.
func systemCopyCandidates(self string) []copyCandidate {
	var out []copyCandidate
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir = strings.Trim(dir, `"`); filepath.IsAbs(dir) {
			out = append(out, copyCandidate{path: filepath.Join(dir, copiesExeName), onPath: true})
		}
	}
	// A product folder holds the program itself or carries a copy in `filedo\`.
	folder := func(dir, host string) {
		if dir = strings.Trim(strings.TrimSpace(dir), `"`); dir != "" {
			out = append(out,
				copyCandidate{path: filepath.Join(dir, copiesExeName), host: host},
				copyCandidate{path: filepath.Join(dir, "filedo", copiesExeName), host: host})
		}
	}

	// The install records of the family (SIBLING-INVOCATION rule 1).
	for _, id := range registrySubKeys(registry.CURRENT_USER, siblingRecordRoot, 0) {
		if exe := registryString(registry.CURRENT_USER, siblingRecordRoot+`\`+id, "Exe", 0); exe != "" {
			folder(filepath.Dir(exe), id)
		}
	}
	// The installed programs: FileDO itself and the owner's other products.
	const uninstall = `Software\Microsoft\Windows\CurrentVersion\Uninstall`
	const appPaths = `Software\Microsoft\Windows\CurrentVersion\App Paths\` + copiesExeName
	for _, hive := range []registry.Key{registry.CURRENT_USER, registry.LOCAL_MACHINE} {
		for _, view := range []uint32{registry.WOW64_64KEY, registry.WOW64_32KEY} {
			if exe := registryString(hive, appPaths, "", view); exe != "" {
				folder(filepath.Dir(strings.Trim(exe, `"`)), "")
			}
			for _, id := range registrySubKeys(hive, uninstall, view) {
				key := uninstall + `\` + id
				if !familyProgram(registryString(hive, key, "Publisher", view), registryString(hive, key, "DisplayName", view)) {
					continue
				}
				folder(registryString(hive, key, "InstallLocation", view), registryString(hive, key, "DisplayName", view))
			}
		}
	}
	folder(registryString(registry.LOCAL_MACHINE, `Software\FileDO`, "InstallPath", registry.WOW64_64KEY), "FileDO")

	// The family's known places.
	programFiles, local, profile := os.Getenv("ProgramFiles"), os.Getenv("LOCALAPPDATA"), os.Getenv("USERPROFILE")
	if programFiles != "" {
		folder(filepath.Join(programFiles, "FileDO"), "FileDO")
	}
	for _, root := range []string{filepath.Join(local, "Microsoft", "WinGet", "Packages"), filepath.Join(programFiles, "WinGet", "Packages")} {
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if strings.HasPrefix(strings.ToLower(e.Name()), "serzhyale.") {
				folder(filepath.Join(root, e.Name()), e.Name())
			}
		}
	}
	if profile != "" {
		folder(filepath.Join(profile, "scoop", "apps", "filedo", "current"), "scoop")
	}
	if alias := siblingExecutionAlias(); alias != "" {
		out = append(out, copyCandidate{path: alias, host: "Microsoft Store"})
	}
	if self != "" {
		out = append(out, copyCandidate{path: self})
	}
	return out
}

// familyProgram picks the owner's products among the installed programs.
func familyProgram(publisher, displayName string) bool {
	switch strings.ToLower(strings.TrimSpace(publisher)) {
	case "serzhyale", "sza", "serhii zhyhunenko":
		return true
	}
	return strings.HasPrefix(strings.ToLower(displayName), "filedo")
}

func registrySubKeys(hive registry.Key, path string, view uint32) []string {
	k, err := registry.OpenKey(hive, path, registry.ENUMERATE_SUB_KEYS|view)
	if err != nil {
		return nil
	}
	defer k.Close()
	names, err := k.ReadSubKeyNames(-1)
	if err != nil {
		return nil
	}
	sort.Strings(names)
	return names
}

func registryString(hive registry.Key, path, name string, view uint32) string {
	k, err := registry.OpenKey(hive, path, registry.QUERY_VALUE|view)
	if err != nil {
		return ""
	}
	defer k.Close()
	v, _, err := k.GetStringValue(name)
	if err != nil {
		return ""
	}
	return v
}

// copiesText is the readable list: one copy to a line, then the warning about an
// older default.
func copiesText(copies []filedoCopy) string {
	if len(copies) == 0 {
		return "No copy of filedo.exe found.\n"
	}
	var b strings.Builder
	var def *filedoCopy
	for i := range copies {
		c := &copies[i]
		mark, shown := " ", c.Version
		if c.Default {
			mark, def = "*", c
		}
		if shown == "" {
			shown = "unknown"
		}
		var notes []string
		if c.Default {
			notes = append(notes, "starts by default")
		}
		if c.Self {
			notes = append(notes, "this copy")
		}
		if c.Carried {
			note := "inside another product"
			if c.Host != "" {
				note = "inside " + c.Host
			}
			notes = append(notes, note)
		}
		if c.Older {
			notes = append(notes, "older")
		}
		line := fmt.Sprintf("%s %-10s  %s", mark, shown, c.Path)
		if len(notes) > 0 {
			line += "  [" + strings.Join(notes, ", ") + "]"
		}
		b.WriteString(line + "\n")
	}
	newest := newestCopy(copies)
	switch {
	case def == nil:
		b.WriteString("No copy is on the search path: a bare `filedo` starts none of these.\n")
	case def.Older && newest != nil:
		fmt.Fprintf(&b, "Warning: the copy started by default is older than %s (%s).\n", newest.Path, newest.Version)
	}
	return b.String()
}

// copiesMain answers `filedo copies` and returns its exit code.
func copiesMain(args []string, jsonOut bool) int {
	var badJSON string
	for _, a := range args {
		if a == "--" {
			break
		}
		if isFlag, enabled, invalid, badVal := parseOptionalJSONFlag(a); isFlag {
			jsonOut = enabled
			if invalid && badJSON == "" {
				badJSON = badVal
			}
		}
	}
	respond := func(status string, code int, reason, message string, data map[string]interface{}) int {
		return printAppCmdResponse(appCmdResponse{SchemaVersion: appCmdSchemaVersion, RequestID: newRequestID(), Command: copiesWord,
			Status: status, Verdict: appCmdVerdict(status, code), ExitCode: code, Reason: reason, Message: message, Data: data}, jsonOut)
	}
	if badJSON != "" {
		jsonOut = true
		return respond("refused", 10, reasonBadArgument, fmt.Sprintf("--json takes true or false, not %q", badJSON), nil)
	}
	for _, a := range args {
		lower := strings.ToLower(a)
		isJSON, _, _, _ := parseOptionalJSONFlag(a)
		switch {
		case isCommandHelpFlag(a):
			text, _ := renderHelpForQuery([]string{copiesWord})
			fmt.Fprintln(appCmdOut, text)
			return 0
		case isJSON || isIdleAppSwitch(a):
			continue
		case lower == "--events" || strings.HasPrefix(lower, "--events="):
			return respond("refused", 10, reasonBadArgument, "copies does not write an event stream; remove --events", nil)
		default:
			return respond("refused", 10, reasonBadArgument, fmt.Sprintf("copies takes no %q; only --json", a), nil)
		}
	}
	self, _ := os.Executable()
	copies := collectFiledoCopies(systemCopyCandidates(self), self, systemCopyProbe())
	if !jsonOut {
		fmt.Fprint(appCmdOut, copiesText(copies))
		return 0
	}
	if copies == nil {
		copies = []filedoCopy{}
	}
	data := map[string]interface{}{"copies": copies}
	if newest := newestCopy(copies); newest != nil {
		data["newest"] = map[string]interface{}{"path": newest.Path, "version": newest.Version}
	}
	return respond("done", 0, "", fmt.Sprintf("%d copies", len(copies)), data)
}
