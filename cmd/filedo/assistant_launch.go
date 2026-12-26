package main

// Safe folder-handoff launch primitives for the installed assistant catalog
// (FILEDO-0741, FILEDO-0753, SIBLING-INVOCATION 0.6 rule 8 section 7 items A,
// C, D and section 8 items A, C, CLIPBOARD-GUARD section 7 item B and items
// E and Q).
//
// Validation normalizes the target folder to an existing absolute directory
// path without enumerating or reading folder contents, and no starter or
// clipboard seam fires before the explicit launch call. Three handoff modes
// are supported through injectable seams: CLI assistants start with the
// folder as working directory (shims via their fixed system interpreter),
// GUI editors start by absolute executable with the folder as documented
// argument, and GUI assistants without a documented argument start directly
// (via executable or synchronous AUMID activation) with only the folder path
// written to CF_UNICODETEXT (no backup, no restore, no privacy markers). A
// clipboard failure after a successful start returns a distinct typed error
// carrying the normalized folder path for manual copy. No CLI verbs, no
// manifest entries, no Explorer or Commander surface.

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// Launch outcomes reported to the caller for user notification.
const (
	assistantLaunchLaunched         = "launched"
	assistantLaunchClipboardCopied  = "clipboard-copied"
	assistantLaunchClipboardFailed  = "clipboard-failed"
	assistantLaunchAumidShellPrefix = "shell:AppsFolder\\"
)

// Launch refusals. Every refusal leaves the starter and clipboard untouched.
var (
	errAssistantLaunchRelative  = errors.New("assistant launch needs an absolute path")
	errAssistantLaunchNoFolder  = errors.New("assistant launch needs an existing folder")
	errAssistantLaunchStale     = errors.New("assistant target is stale")
	errAssistantLaunchCarried   = errors.New("assistant target is a carried copy")
	errAssistantLaunchUnknown   = errors.New("unknown assistant needs an explicit target and handoff mode")
	errAssistantClipboardFailed = errors.New("assistant opened, but copying the folder path failed")
)

// assistantClipboardError reports a clipboard write failure after the target
// assistant already started (SIBLING-INVOCATION 0.6 section 8 item A.5).
// Folder holds the normalized absolute folder path for manual copy.
type assistantClipboardError struct {
	Folder string
	Err    error
}

func (e *assistantClipboardError) Error() string {
	if e == nil {
		return errAssistantClipboardFailed.Error()
	}
	if e.Err != nil {
		return errAssistantClipboardFailed.Error() + ": " + e.Folder + " (" + e.Err.Error() + ")"
	}
	return errAssistantClipboardFailed.Error() + ": " + e.Folder
}

func (e *assistantClipboardError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

func (e *assistantClipboardError) Is(target error) bool {
	return target == errAssistantClipboardFailed
}

// assistantStarter starts exe with argv and working directory without shell
// interpolation. dir is empty unless the mode sets a working directory.
type assistantStarter func(exe string, args []string, dir string) error

// assistantClipboardWriter writes plain Unicode text to CF_UNICODETEXT.
type assistantClipboardWriter func(text string) error

// assistantStartPlan is the resolved start: what to run, where, and whether
// the folder path follows onto the clipboard.
type assistantStartPlan struct {
	exe            string
	args           []string
	dir            string
	writeClipboard bool
}

// assistantCustomTarget is an explicitly configured unknown app: its
// executable and its handoff mode. Nothing is guessed from it.
type assistantCustomTarget struct {
	exe  string
	kind assistantKind
}

// assistantDirExists is the production folder probe: existence as a
// directory only, never enumeration or content reads.
func assistantDirExists(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.IsDir()
}

// normalizeAssistantFolder trims surrounding whitespace and one layer of
// surrounding double quotes, then accepts an existing absolute directory
// only. Environment variables are deliberately not expanded: names holding
// %...% resolve verbatim. A relative, missing, or non-directory target is
// refused before anything starts or is written.
func normalizeAssistantFolder(folder string, dirExists func(string) bool) (string, error) {
	t := strings.TrimSpace(folder)
	if len(t) >= 2 && strings.HasPrefix(t, `"`) && strings.HasSuffix(t, `"`) {
		t = strings.TrimSpace(t[1 : len(t)-1])
	}
	if t == "" || !filepath.IsAbs(t) {
		return "", errAssistantLaunchRelative
	}
	full := filepath.Clean(t)
	if !dirExists(full) {
		return "", errAssistantLaunchNoFolder
	}
	return full, nil
}

// assistantWinDir returns the absolute Windows root directory (SYSTEMROOT or
// WINDIR, falling back to C:\Windows) so system interpreters are always
// invoked by absolute path (SIBLING-INVOCATION rule 8).
func assistantWinDir() string {
	for _, key := range []string{"SYSTEMROOT", "WINDIR"} {
		if v := strings.TrimSpace(os.Getenv(key)); v != "" && filepath.IsAbs(v) {
			return filepath.Clean(v)
		}
	}
	return `C:\Windows`
}

// assistantEscapeArgForCmd formats one token for a cmd.exe /d /s /c command
// body (mirrors filedo_wpf/ArgQuoting.vb EscapeArgForCmd): quotes tokens
// holding whitespace or cmd metacharacters (&|<>^%()), doubles backslashes
// before closing quotes, and isolates % outside quotes as ^% so cmd.exe
// passes it verbatim without expanding environment variables.
func assistantEscapeArgForCmd(arg string) string {
	if arg == "" {
		return `""`
	}
	if strings.Contains(arg, `"`) {
		var b strings.Builder
		b.WriteByte('"')
		bs := 0
		for i := 0; i < len(arg); i++ {
			switch arg[i] {
			case '\\':
				bs++
			case '"':
				for k := 0; k < bs*2+1; k++ {
					b.WriteByte('\\')
				}
				b.WriteByte('"')
				bs = 0
			default:
				for k := 0; k < bs; k++ {
					b.WriteByte('\\')
				}
				bs = 0
				b.WriteByte(arg[i])
			}
		}
		for k := 0; k < bs*2; k++ {
			b.WriteByte('\\')
		}
		b.WriteByte('"')
		return b.String()
	}
	needsQuotes := false
	for i := 0; i < len(arg); i++ {
		c := arg[i]
		if c == ' ' || c == '\t' || strings.IndexByte("&|<>^%()", c) >= 0 {
			needsQuotes = true
			break
		}
	}
	if !needsQuotes {
		return arg
	}
	var b strings.Builder
	b.WriteByte('"')
	bs := 0
	for i := 0; i < len(arg); i++ {
		c := arg[i]
		if c == '\\' {
			bs++
			continue
		}
		if c == '%' {
			for k := 0; k < bs*2; k++ {
				b.WriteByte('\\')
			}
			bs = 0
			b.WriteString(`"^%"`)
			continue
		}
		for k := 0; k < bs; k++ {
			b.WriteByte('\\')
		}
		bs = 0
		b.WriteByte(c)
	}
	for k := 0; k < bs*2; k++ {
		b.WriteByte('\\')
	}
	b.WriteByte('"')
	return b.String()
}

// assistantShimCommand routes a .cmd/.bat/.ps1 shim through its fixed
// absolute system interpreter. Extra arguments (such as a GUI editor folder
// path for code.cmd) are escaped safely without shell interpolation.
func assistantShimCommand(shimPath string, extraArgs ...string) (string, []string) {
	sysDir := filepath.Join(assistantWinDir(), "System32")
	if strings.EqualFold(filepath.Ext(shimPath), ".ps1") {
		args := make([]string, 0, 6+len(extraArgs))
		args = append(args, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", shimPath)
		args = append(args, extraArgs...)
		return filepath.Join(sysDir, "WindowsPowerShell", "v1.0", "powershell.exe"), args
	}
	parts := make([]string, 0, 1+len(extraArgs))
	parts = append(parts, assistantEscapeArgForCmd(shimPath))
	for _, a := range extraArgs {
		parts = append(parts, assistantEscapeArgForCmd(a))
	}
	return filepath.Join(sysDir, "cmd.exe"), []string{"/d", "/s", "/c", `"` + strings.Join(parts, " ") + `"`}
}

// assistantAumidShellPath wraps a bare PackageFamilyName!AppId identity into
// its shell launch path. An already wrapped path passes through.
func assistantAumidShellPath(aumid string) string {
	t := strings.TrimSpace(aumid)
	if t == "" {
		return ""
	}
	if strings.HasPrefix(strings.ToLower(t), strings.ToLower(assistantLaunchAumidShellPrefix)) {
		return t
	}
	return assistantLaunchAumidShellPrefix + t
}

// assistantParseAumidShellPath extracts the PackageFamilyName!AppId from a
// shell:AppsFolder\ launch target.
func assistantParseAumidShellPath(target string) (string, bool) {
	t := strings.TrimSpace(target)
	prefixLen := len(assistantLaunchAumidShellPrefix)
	if len(t) <= prefixLen || !strings.EqualFold(t[:prefixLen], assistantLaunchAumidShellPrefix) {
		return "", false
	}
	aumid := strings.TrimSpace(t[prefixLen:])
	if aumid == "" {
		return "", false
	}
	return aumid, true
}

// checkAssistantTarget re-validates the discovered copy immediately before
// launch: absolute, present, and never a carried copy. An AUMID identity is
// accepted for GuiClipboard assistants only, with no file probe and no
// guessed CLI argument.
func checkAssistantTarget(kind assistantKind, c assistantCopy, fileExists func(string) bool) (assistantCopy, error) {
	switch kind {
	case assistantTerminal, assistantGuiPathArg, assistantGuiClipboard:
	default:
		return assistantCopy{}, errAssistantLaunchUnknown
	}
	if strings.TrimSpace(c.aumid) != "" {
		if kind != assistantGuiClipboard {
			return assistantCopy{}, errAssistantLaunchUnknown
		}
		if !strings.Contains(strings.TrimSpace(c.aumid), "!") {
			return assistantCopy{}, errAssistantLaunchStale
		}
		return c, nil
	}
	t := strings.Trim(strings.TrimSpace(c.path), `"`)
	if t == "" || !filepath.IsAbs(t) {
		return assistantCopy{}, errAssistantLaunchRelative
	}
	full := filepath.Clean(t)
	if !fileExists(full) {
		return assistantCopy{}, errAssistantLaunchStale
	}
	if siblingIsCarried(full, fileExists) {
		return assistantCopy{}, errAssistantLaunchCarried
	}
	c.path = full
	return c, nil
}

// planAssistantLaunch resolves the handoff mode into a start plan. The
// folder is already normalized; no probe runs here.
func planAssistantLaunch(kind assistantKind, target assistantCopy, folder string) (assistantStartPlan, error) {
	switch kind {
	case assistantTerminal:
		if assistantIsShim(target.path) {
			exe, args := assistantShimCommand(target.path)
			return assistantStartPlan{exe: exe, args: args, dir: folder}, nil
		}
		return assistantStartPlan{exe: target.path, dir: folder}, nil
	case assistantGuiPathArg:
		if assistantIsShim(target.path) {
			exe, args := assistantShimCommand(target.path, folder)
			return assistantStartPlan{exe: exe, args: args}, nil
		}
		return assistantStartPlan{exe: target.path, args: []string{folder}}, nil
	case assistantGuiClipboard:
		if strings.TrimSpace(target.aumid) != "" {
			return assistantStartPlan{exe: assistantAumidShellPath(target.aumid), writeClipboard: true}, nil
		}
		return assistantStartPlan{exe: target.path, writeClipboard: true}, nil
	default:
		return assistantStartPlan{}, errAssistantLaunchUnknown
	}
}

// launchAssistant validates the folder, re-validates the target, starts the
// assistant for the explicit user action, and writes the clipboard only in
// clipboard mode. Any refusal returns before the starter or clipboard runs.
func launchAssistant(kind assistantKind, c assistantCopy, folder string, starter assistantStarter, writeClipboard assistantClipboardWriter, fileExists func(string) bool, dirExists func(string) bool) (string, error) {
	normal, err := normalizeAssistantFolder(folder, dirExists)
	if err != nil {
		return "", err
	}
	target, err := checkAssistantTarget(kind, c, fileExists)
	if err != nil {
		return "", err
	}
	plan, err := planAssistantLaunch(kind, target, normal)
	if err != nil {
		return "", err
	}
	if err := starter(plan.exe, plan.args, plan.dir); err != nil {
		return "", err
	}
	if plan.writeClipboard {
		if err := writeClipboard(normal); err != nil {
			return assistantLaunchClipboardFailed, &assistantClipboardError{Folder: normal, Err: err}
		}
		return assistantLaunchClipboardCopied, nil
	}
	return assistantLaunchLaunched, nil
}

// launchCustomAssistant runs an explicitly configured unknown app. Both the
// target executable and the handoff mode are required; anything else is
// refused with no guessed argument.
func launchCustomAssistant(t assistantCustomTarget, folder string, starter assistantStarter, writeClipboard assistantClipboardWriter, fileExists func(string) bool, dirExists func(string) bool) (string, error) {
	if strings.TrimSpace(t.exe) == "" {
		return "", errAssistantLaunchUnknown
	}
	return launchAssistant(t.kind, assistantCopy{path: t.exe, source: "custom", callable: true}, folder, starter, writeClipboard, fileExists, dirExists)
}
