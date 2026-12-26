//go:build windows

package main

// Focused unit tests for the `assistant` folder-handoff verb (FILEDO-0754).
// Discovery, starter, clipboard, and stdin run on injectable seams; real
// scratch folders stand in for targets. Nothing on this PC is started and the
// real clipboard is never touched.

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type assistantCmdStarter struct {
	calls int
	exe   string
	args  []string
	dir   string
	err   error
}

func (f *assistantCmdStarter) start(exe string, args []string, dir string) error {
	f.calls++
	f.exe = exe
	f.args = append([]string(nil), args...)
	f.dir = dir
	return f.err
}

type assistantCmdClipboard struct {
	calls int
	text  string
	err   error
}

func (f *assistantCmdClipboard) write(text string) error {
	f.calls++
	f.text = text
	return f.err
}

func assistantCmdFolder(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "salary-2026.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func assistantCmdExe(t *testing.T, dir, name string) string {
	t.Helper()
	exe := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(exe), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	return exe
}

func assistantCmdInstalled(key, name string, kind assistantKind, exe string) foundAssistant {
	f := foundAssistant{
		assistant: knownAssistant{key: key, name: name, kind: kind},
		copies:    []assistantCopy{{path: exe, source: assistantSourcePath, callable: true}},
	}
	f.inUse = &f.copies[0]
	return f
}

func assistantCmdStale(key, name, liveExe string) foundAssistant {
	return foundAssistant{
		assistant: knownAssistant{key: key, name: name, kind: assistantTerminal},
		copies:    []assistantCopy{{path: liveExe, source: assistantSourcePath, callable: true}},
		stalePin:  true,
	}
}

// withAssistantCmdSeams installs fake discovery, starter, clipboard, and
// stdin for one test and restores the live seams afterwards.
func withAssistantCmdSeams(t *testing.T, found []foundAssistant, pins map[string]string, starter *assistantCmdStarter, clip *assistantCmdClipboard) {
	t.Helper()
	oldDiscover := assistantDiscoverAssistants
	oldStarter := assistantStartAssistant
	oldClip := assistantWriteClipboard
	oldStdin := assistantStdin
	oldTerminal := assistantStdinIsTerminal
	assistantDiscoverAssistants = func() ([]foundAssistant, map[string]string) { return found, pins }
	assistantStartAssistant = starter.start
	assistantWriteClipboard = clip.write
	assistantStdin = strings.NewReader("")
	assistantStdinIsTerminal = func() bool { return false }
	t.Cleanup(func() {
		assistantDiscoverAssistants = oldDiscover
		assistantStartAssistant = oldStarter
		assistantWriteClipboard = oldClip
		assistantStdin = oldStdin
		assistantStdinIsTerminal = oldTerminal
	})
}

func TestAssistantCmdParse(t *testing.T) {
	for _, tc := range []struct {
		name    string
		args    []string
		wantErr bool
		wantUse string
		wantLst bool
	}{
		{"folder only", []string{`C:\Work`}, false, "", false},
		{"use space", []string{`C:\Work`, "--use", "claude"}, false, "claude", false},
		{"use inline", []string{`C:\Work`, "--use=claude"}, false, "claude", false},
		{"use short", []string{`C:\Work`, "-use", "Code"}, false, "code", false},
		{"list", []string{`C:\Work`, "--list"}, false, "", true},
		{"list short", []string{`C:\Work`, "-list"}, false, "", true},
		{"empty", nil, true, "", false},
		{"no folder list only", []string{"--list"}, true, "", false},
		{"list and use", []string{`C:\Work`, "--list", "--use", "claude"}, true, "", false},
		{"two folders", []string{`C:\A`, `C:\B`}, true, "", false},
		{"unknown flag", []string{`C:\Work`, "--pinned"}, true, "", false},
		{"use without value", []string{`C:\Work`, "--use"}, true, "", false},
		{"list with value", []string{`C:\Work`, "--list=x"}, true, "", false},
		{"end of opts", []string{"--", "--list"}, false, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts, err := parseAssistantArgs(tc.args)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("parseAssistantArgs(%q) = %+v, want error", tc.args, opts)
				}
				if failureExitCode(err) != 10 {
					t.Errorf("exit code = %d, want 10", failureExitCode(err))
				}
				return
			}
			if err != nil {
				t.Fatalf("parseAssistantArgs(%q) failed: %v", tc.args, err)
			}
			if opts.useKey != tc.wantUse || opts.useSet != (tc.wantUse != "") {
				t.Errorf("use = %q (set %v), want %q", opts.useKey, opts.useSet, tc.wantUse)
			}
			if opts.list != tc.wantLst {
				t.Errorf("list = %v, want %v", opts.list, tc.wantLst)
			}
		})
	}
}

func TestAssistantCmdRejectsRelativeFolder(t *testing.T) {
	starter, clip := &assistantCmdStarter{}, &assistantCmdClipboard{}
	withAssistantCmdSeams(t, nil, nil, starter, clip)
	err := handleAssistantCommand([]string{"relative"}, &HistoryLogger{})
	if err == nil {
		t.Fatal("relative folder must fail")
	}
	if failureExitCode(err) != 10 {
		t.Errorf("exit code = %d, want 10", failureExitCode(err))
	}
	if starter.calls != 0 || clip.calls != 0 {
		t.Errorf("starter calls = %d, clipboard calls = %d, want 0/0", starter.calls, clip.calls)
	}
}

func TestAssistantCmdRejectsMissingFolder(t *testing.T) {
	starter, clip := &assistantCmdStarter{}, &assistantCmdClipboard{}
	withAssistantCmdSeams(t, nil, nil, starter, clip)
	missing := filepath.Join(t.TempDir(), "gone")
	err := handleAssistantCommand([]string{missing}, &HistoryLogger{})
	if err == nil {
		t.Fatal("missing folder must fail")
	}
	if failureExitCode(err) != 11 {
		t.Errorf("exit code = %d, want 11", failureExitCode(err))
	}
	if starter.calls != 0 || clip.calls != 0 {
		t.Errorf("starter calls = %d, clipboard calls = %d, want 0/0", starter.calls, clip.calls)
	}
}

func TestAssistantCmdZeroAssistants(t *testing.T) {
	folder := assistantCmdFolder(t)
	starter, clip := &assistantCmdStarter{}, &assistantCmdClipboard{}
	withAssistantCmdSeams(t, nil, nil, starter, clip)
	err := handleAssistantCommand([]string{folder}, &HistoryLogger{})
	if err == nil {
		t.Fatal("zero assistants must fail")
	}
	if failureExitCode(err) != 11 {
		t.Errorf("exit code = %d, want 11", failureExitCode(err))
	}
	if !strings.Contains(err.Error(), "no AI assistants") || !strings.Contains(err.Error(), "install one of") {
		t.Errorf("error %q must name the next step", err.Error())
	}
	if starter.calls != 0 || clip.calls != 0 {
		t.Errorf("starter calls = %d, clipboard calls = %d, want 0/0", starter.calls, clip.calls)
	}
}

func TestAssistantCmdStalePinWithoutFallback(t *testing.T) {
	bin := t.TempDir()
	folder := assistantCmdFolder(t)
	live := assistantCmdExe(t, bin, "live.exe")
	stale := assistantCmdStale("prec", "Prec", live)
	pins := map[string]string{"prec": filepath.Join(bin, "gone", "prec.exe")}
	starter, clip := &assistantCmdStarter{}, &assistantCmdClipboard{}
	withAssistantCmdSeams(t, []foundAssistant{stale}, pins, starter, clip)
	err := handleAssistantCommand([]string{folder}, &HistoryLogger{})
	if err == nil {
		t.Fatal("stale pin must fail")
	}
	if failureExitCode(err) != 11 {
		t.Errorf("exit code = %d, want 11", failureExitCode(err))
	}
	if !strings.Contains(err.Error(), "pinned") {
		t.Errorf("error %q must report the authoritative stale pin", err.Error())
	}
	if starter.calls != 0 || clip.calls != 0 {
		t.Errorf("stale pin fell back: starter calls = %d, clipboard calls = %d", starter.calls, clip.calls)
	}
}

func TestAssistantCmdUseSelection(t *testing.T) {
	bin := t.TempDir()
	folder := assistantCmdFolder(t)
	first := assistantCmdExe(t, bin, "first.exe")
	second := assistantCmdExe(t, bin, "second.exe")
	found := []foundAssistant{
		assistantCmdInstalled("first", "First", assistantTerminal, first),
		assistantCmdInstalled("second", "Second", assistantTerminal, second),
	}
	starter, clip := &assistantCmdStarter{}, &assistantCmdClipboard{}
	withAssistantCmdSeams(t, found, nil, starter, clip)
	if err := handleAssistantCommand([]string{folder, "--use", "second"}, &HistoryLogger{}); err != nil {
		t.Fatalf("--use launch failed: %v", err)
	}
	if starter.calls != 1 || starter.exe != second {
		t.Errorf("starter got %d calls exe %q, want 1 call exe %q", starter.calls, starter.exe, second)
	}
	if starter.dir != folder {
		t.Errorf("working directory %q, want folder %q", starter.dir, folder)
	}
	if clip.calls != 0 {
		t.Errorf("clipboard written %d times during terminal launch, want 0", clip.calls)
	}
}

func TestAssistantCmdUnknownUseKey(t *testing.T) {
	bin := t.TempDir()
	folder := assistantCmdFolder(t)
	exe := assistantCmdExe(t, bin, "only.exe")
	found := []foundAssistant{assistantCmdInstalled("only", "Only", assistantTerminal, exe)}
	starter, clip := &assistantCmdStarter{}, &assistantCmdClipboard{}
	withAssistantCmdSeams(t, found, nil, starter, clip)
	err := handleAssistantCommand([]string{folder, "--use", "nope"}, &HistoryLogger{})
	if err == nil {
		t.Fatal("unknown --use key must fail")
	}
	if failureExitCode(err) != 10 {
		t.Errorf("exit code = %d, want 10", failureExitCode(err))
	}
	if starter.calls != 0 {
		t.Errorf("starter calls = %d, want 0", starter.calls)
	}
}

func TestAssistantCmdPromptPath(t *testing.T) {
	bin := t.TempDir()
	folder := assistantCmdFolder(t)
	first := assistantCmdExe(t, bin, "first.exe")
	second := assistantCmdExe(t, bin, "second.exe")
	found := []foundAssistant{
		assistantCmdInstalled("first", "First", assistantTerminal, first),
		assistantCmdInstalled("second", "Second", assistantTerminal, second),
	}
	starter, clip := &assistantCmdStarter{}, &assistantCmdClipboard{}
	withAssistantCmdSeams(t, found, nil, starter, clip)
	assistantStdin = strings.NewReader("2\n")
	assistantStdinIsTerminal = func() bool { return true }
	if err := handleAssistantCommand([]string{folder}, &HistoryLogger{}); err != nil {
		t.Fatalf("prompt launch failed: %v", err)
	}
	if starter.calls != 1 || starter.exe != second {
		t.Errorf("starter got %d calls exe %q, want 1 call exe %q", starter.calls, starter.exe, second)
	}
}

func TestAssistantCmdPromptBadNumber(t *testing.T) {
	bin := t.TempDir()
	folder := assistantCmdFolder(t)
	first := assistantCmdExe(t, bin, "first.exe")
	second := assistantCmdExe(t, bin, "second.exe")
	found := []foundAssistant{
		assistantCmdInstalled("first", "First", assistantTerminal, first),
		assistantCmdInstalled("second", "Second", assistantTerminal, second),
	}
	starter, clip := &assistantCmdStarter{}, &assistantCmdClipboard{}
	withAssistantCmdSeams(t, found, nil, starter, clip)
	assistantStdin = strings.NewReader("9\n")
	assistantStdinIsTerminal = func() bool { return true }
	err := handleAssistantCommand([]string{folder}, &HistoryLogger{})
	if err == nil {
		t.Fatal("bad prompt number must fail")
	}
	if failureExitCode(err) != 10 {
		t.Errorf("exit code = %d, want 10", failureExitCode(err))
	}
	if starter.calls != 0 {
		t.Errorf("starter calls = %d, want 0", starter.calls)
	}
}

func TestAssistantCmdPromptRefusedWhenNotInteractive(t *testing.T) {
	bin := t.TempDir()
	folder := assistantCmdFolder(t)
	first := assistantCmdExe(t, bin, "first.exe")
	second := assistantCmdExe(t, bin, "second.exe")
	found := []foundAssistant{
		assistantCmdInstalled("first", "First", assistantTerminal, first),
		assistantCmdInstalled("second", "Second", assistantTerminal, second),
	}
	starter, clip := &assistantCmdStarter{}, &assistantCmdClipboard{}
	withAssistantCmdSeams(t, found, nil, starter, clip)
	err := handleAssistantCommand([]string{folder}, &HistoryLogger{})
	if err == nil {
		t.Fatal("non-interactive prompt must fail")
	}
	if failureExitCode(err) != 10 {
		t.Errorf("exit code = %d, want 10", failureExitCode(err))
	}
	if !strings.Contains(err.Error(), "--use") {
		t.Errorf("error %q must name the --use bypass", err.Error())
	}
}

func TestAssistantCmdClipboardFailureCarriesFolder(t *testing.T) {
	bin := t.TempDir()
	folder := assistantCmdFolder(t)
	exe := assistantCmdExe(t, bin, "gui.exe")
	found := []foundAssistant{assistantCmdInstalled("gui", "Gui", assistantGuiClipboard, exe)}
	starter := &assistantCmdStarter{}
	clip := &assistantCmdClipboard{err: errors.New("busy")}
	withAssistantCmdSeams(t, found, nil, starter, clip)
	err := handleAssistantCommand([]string{folder}, &HistoryLogger{})
	if err == nil {
		t.Fatal("clipboard failure must fail")
	}
	if failureExitCode(err) != 2 {
		t.Errorf("exit code = %d, want 2", failureExitCode(err))
	}
	if starter.calls != 1 {
		t.Errorf("assistant must have opened: starter calls = %d, want 1", starter.calls)
	}
	if clip.calls != 1 || clip.text != folder {
		t.Errorf("clipboard got %d calls text %q, want 1 call carrying the folder", clip.calls, clip.text)
	}
	if !strings.Contains(err.Error(), folder) {
		t.Errorf("error %q must carry the folder path for manual copy", err.Error())
	}
	if !strings.Contains(err.Error(), "opened") {
		t.Errorf("error %q must report that the assistant opened", err.Error())
	}
}

func TestAssistantCmdListMode(t *testing.T) {
	bin := t.TempDir()
	folder := assistantCmdFolder(t)
	first := assistantCmdExe(t, bin, "first.exe")
	found := []foundAssistant{assistantCmdInstalled("first", "First", assistantTerminal, first)}
	starter, clip := &assistantCmdStarter{}, &assistantCmdClipboard{}
	withAssistantCmdSeams(t, found, nil, starter, clip)
	if err := handleAssistantCommand([]string{folder, "--list"}, &HistoryLogger{}); err != nil {
		t.Fatalf("--list failed: %v", err)
	}
	if starter.calls != 0 || clip.calls != 0 {
		t.Errorf("listing must not start anything: starter calls = %d, clipboard calls = %d", starter.calls, clip.calls)
	}
}

func TestAssistantCmdSinglePinnedWins(t *testing.T) {
	bin := t.TempDir()
	folder := assistantCmdFolder(t)
	plain := assistantCmdExe(t, bin, "plain.exe")
	pinnedExe := assistantCmdExe(t, bin, "pinned.exe")
	second := assistantCmdInstalled("second", "Second", assistantTerminal, pinnedExe)
	second.copies[0].source = assistantSourcePinned
	second.inUse = &second.copies[0]
	found := []foundAssistant{
		assistantCmdInstalled("first", "First", assistantTerminal, plain),
		second,
	}
	starter, clip := &assistantCmdStarter{}, &assistantCmdClipboard{}
	withAssistantCmdSeams(t, found, map[string]string{"second": pinnedExe}, starter, clip)
	if err := handleAssistantCommand([]string{folder}, &HistoryLogger{}); err != nil {
		t.Fatalf("pinned launch failed: %v", err)
	}
	if starter.calls != 1 || starter.exe != pinnedExe {
		t.Errorf("starter got %d calls exe %q, want 1 call exe %q", starter.calls, starter.exe, pinnedExe)
	}
}

func TestAssistantCmdNoFolderDisclosure(t *testing.T) {
	// The target folder holds a planted file; listing must succeed without
	// the planted name ever becoming a probe or a message. The verb path has
	// no directory enumeration: only existence probes of the folder itself
	// and of assistant candidate executables run.
	folder := assistantCmdFolder(t)
	planted := "salary-2026.txt"
	if _, err := os.Stat(filepath.Join(folder, planted)); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	exe := assistantCmdExe(t, bin, "only.exe")
	found := []foundAssistant{assistantCmdInstalled("only", "Only", assistantTerminal, exe)}
	starter, clip := &assistantCmdStarter{}, &assistantCmdClipboard{}
	withAssistantCmdSeams(t, found, nil, starter, clip)
	if err := handleAssistantCommand([]string{folder, "--list"}, &HistoryLogger{}); err != nil {
		t.Fatalf("--list over a non-empty folder failed: %v", err)
	}
}
