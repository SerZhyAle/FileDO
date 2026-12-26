//go:build windows

package main

// Focused unit tests for the safe folder-handoff launch primitives
// (FILEDO-0741). Fake starter and clipboard seams record calls without
// starting anything or touching the real clipboard; scratch folders stand
// in for targets and carried markers.

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
)

type fakeAssistantStarter struct {
	calls int
	exe   string
	args  []string
	dir   string
	err   error
}

func (f *fakeAssistantStarter) start(exe string, args []string, dir string) error {
	f.calls++
	f.exe = exe
	f.args = append([]string(nil), args...)
	f.dir = dir
	return f.err
}

type fakeAssistantClipboard struct {
	calls       int
	text        string
	backupUsed  bool
	markersUsed bool
	err         error
}

func (f *fakeAssistantClipboard) write(text string) error {
	f.calls++
	f.text = text
	return f.err
}

func launchTestFolder(t *testing.T, name string) string {
	t.Helper()
	dir := t.TempDir()
	if name != "" {
		dir = filepath.Join(dir, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func launchTestExe(t *testing.T, dir, name string) string {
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

func launchTestCopy(path string) assistantCopy {
	return assistantCopy{path: path, source: assistantSourcePath, callable: true, isShim: assistantIsShim(path)}
}

func launchRealProbes() (func(string) bool, func(string) bool) {
	return siblingFileExists, assistantDirExists
}

func TestAssistantLaunchTerminalWorkingDir(t *testing.T) {
	bin := launchTestFolder(t, "bin")
	folder := launchTestFolder(t, "work folder")
	exe := launchTestExe(t, bin, "claude.exe")
	starter := &fakeAssistantStarter{}
	clip := &fakeAssistantClipboard{}
	fileExists, dirExists := launchRealProbes()
	out, err := launchAssistant(assistantTerminal, launchTestCopy(exe), folder, starter.start, clip.write, fileExists, dirExists)
	if err != nil {
		t.Fatalf("terminal launch failed: %v", err)
	}
	if out != assistantLaunchLaunched {
		t.Errorf("outcome %q, want %q", out, assistantLaunchLaunched)
	}
	if starter.calls != 1 || starter.exe != exe {
		t.Errorf("starter got %d calls exe %q, want 1 call exe %q", starter.calls, starter.exe, exe)
	}
	if starter.dir != folder {
		t.Errorf("working directory %q, want folder %q", starter.dir, folder)
	}
	if len(starter.args) != 0 {
		t.Errorf("terminal launch passed argv %q, want none (folder travels as working directory)", starter.args)
	}
	if clip.calls != 0 {
		t.Errorf("clipboard written %d times during terminal launch, want 0", clip.calls)
	}
}

func TestAssistantLaunchTerminalShimFixedInterpreter(t *testing.T) {
	bin := launchTestFolder(t, "bin & %pct%")
	folder := launchTestFolder(t, "work folder")
	for _, tc := range []struct {
		shim        string
		interpreter string
		isCmd       bool
	}{
		{"claude.cmd", "cmd.exe", true},
		{"claude.bat", "cmd.exe", true},
		{"claude.ps1", "powershell.exe", false},
	} {
		shim := launchTestExe(t, bin, tc.shim)
		starter := &fakeAssistantStarter{}
		clip := &fakeAssistantClipboard{}
		fileExists, dirExists := launchRealProbes()
		out, err := launchAssistant(assistantTerminal, launchTestCopy(shim), folder, starter.start, clip.write, fileExists, dirExists)
		if err != nil {
			t.Fatalf("%s: shim launch failed: %v", tc.shim, err)
		}
		if out != assistantLaunchLaunched {
			t.Errorf("%s: outcome %q, want %q", tc.shim, out, assistantLaunchLaunched)
		}
		if starter.calls != 1 || !filepath.IsAbs(starter.exe) || !strings.EqualFold(filepath.Base(starter.exe), tc.interpreter) {
			t.Errorf("%s: starter ran %q, want absolute fixed interpreter %q", tc.shim, starter.exe, tc.interpreter)
		}
		if tc.isCmd {
			wantBody := `"` + assistantEscapeArgForCmd(shim) + `"`
			if len(starter.args) != 4 || starter.args[0] != "/d" || starter.args[1] != "/s" || starter.args[2] != "/c" || starter.args[3] != wantBody {
				t.Errorf("%s: cmd argv = %q, want [/d /s /c %s]", tc.shim, starter.args, wantBody)
			}
		} else {
			found := false
			for _, a := range starter.args {
				if a == shim {
					found = true
					break
				}
			}
			if !found {
				t.Errorf("%s: shim path missing from interpreter argv %q", tc.shim, starter.args)
			}
		}
		if starter.dir != folder {
			t.Errorf("%s: working directory %q, want folder %q", tc.shim, starter.dir, folder)
		}
		if clip.calls != 0 {
			t.Errorf("%s: clipboard written %d times, want 0", tc.shim, clip.calls)
		}
	}
}

func TestAssistantLaunchTerminalSpecialChars(t *testing.T) {
	root := t.TempDir()
	// Legal NTFS special characters on disk; |, <, > and " cannot appear in
	// Windows file names and are proved via the fake directory probe below.
	folder := filepath.Join(root, `work &()%^ !'-_ folder`)
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	bin := launchTestFolder(t, "bin")
	exe := launchTestExe(t, bin, "opencode.exe")
	starter := &fakeAssistantStarter{}
	clip := &fakeAssistantClipboard{}
	fileExists, dirExists := launchRealProbes()
	out, err := launchAssistant(assistantTerminal, launchTestCopy(exe), folder, starter.start, clip.write, fileExists, dirExists)
	if err != nil {
		t.Fatalf("special-chars launch failed: %v", err)
	}
	if out != assistantLaunchLaunched {
		t.Errorf("outcome %q, want %q", out, assistantLaunchLaunched)
	}
	if starter.dir != folder {
		t.Errorf("working directory %q, want verbatim folder %q", starter.dir, folder)
	}
	// A folder name with | < > and quotes cannot exist on disk, so a fake probe
	// proves the quoting boundary: the name travels verbatim with no shell in between.
	quoted := `C:\work &|<>()%^ "quoted" folder`
	wantQuoted := filepath.Clean(quoted)
	fakeDir := func(p string) bool { return strings.EqualFold(p, wantQuoted) }
	starter2 := &fakeAssistantStarter{}
	if _, err := launchAssistant(assistantGuiPathArg, launchTestCopy(exe), quoted, starter2.start, clip.write, fileExists, fakeDir); err != nil {
		t.Fatalf("quoted launch failed: %v", err)
	}
	if len(starter2.args) != 1 || starter2.args[0] != wantQuoted {
		t.Errorf("argv %q, want the quoted folder verbatim", starter2.args)
	}
}

func TestAssistantLaunchGuiPathArgShim(t *testing.T) {
	bin := launchTestFolder(t, "bin")
	folder := launchTestFolder(t, "my & (1) %OS% project")
	shim := launchTestExe(t, bin, "code.cmd")
	starter := &fakeAssistantStarter{}
	clip := &fakeAssistantClipboard{}
	fileExists, dirExists := launchRealProbes()
	out, err := launchAssistant(assistantGuiPathArg, launchTestCopy(shim), folder, starter.start, clip.write, fileExists, dirExists)
	if err != nil {
		t.Fatalf("gui path-arg shim launch failed: %v", err)
	}
	if out != assistantLaunchLaunched {
		t.Errorf("outcome %q, want %q", out, assistantLaunchLaunched)
	}
	if starter.calls != 1 || !filepath.IsAbs(starter.exe) || !strings.EqualFold(filepath.Base(starter.exe), "cmd.exe") {
		t.Errorf("starter got %d calls exe %q, want absolute cmd.exe", starter.calls, starter.exe)
	}
	wantBody := `"` + assistantEscapeArgForCmd(shim) + " " + assistantEscapeArgForCmd(folder) + `"`
	if len(starter.args) != 4 || starter.args[0] != "/d" || starter.args[1] != "/s" || starter.args[2] != "/c" || starter.args[3] != wantBody {
		t.Errorf("cmd argv = %q, want [/d /s /c %s]", starter.args, wantBody)
	}
	if starter.dir != "" || clip.calls != 0 {
		t.Errorf("gui path-arg shim dir=%q clip=%d, want empty dir and 0 clipboard writes", starter.dir, clip.calls)
	}
}

func TestAssistantLaunchGuiPathArg(t *testing.T) {
	bin := launchTestFolder(t, "bin")
	folder := launchTestFolder(t, "my project")
	exe := launchTestExe(t, bin, "code.exe")
	starter := &fakeAssistantStarter{}
	clip := &fakeAssistantClipboard{}
	fileExists, dirExists := launchRealProbes()
	out, err := launchAssistant(assistantGuiPathArg, launchTestCopy(exe), folder, starter.start, clip.write, fileExists, dirExists)
	if err != nil {
		t.Fatalf("gui path-arg launch failed: %v", err)
	}
	if out != assistantLaunchLaunched {
		t.Errorf("outcome %q, want %q", out, assistantLaunchLaunched)
	}
	if starter.calls != 1 || starter.exe != exe {
		t.Errorf("starter got %d calls exe %q, want 1 call exe %q", starter.calls, starter.exe, exe)
	}
	if len(starter.args) != 1 || starter.args[0] != folder {
		t.Errorf("argv %q, want exactly the normalized folder", starter.args)
	}
	if clip.calls != 0 {
		t.Errorf("clipboard written %d times during path-arg launch, want 0", clip.calls)
	}
}

func TestAssistantLaunchGuiClipboardExactText(t *testing.T) {
	bin := launchTestFolder(t, "bin")
	folder := launchTestFolder(t, "my project")
	exe := launchTestExe(t, bin, "Copilot.exe")
	starter := &fakeAssistantStarter{}
	clip := &fakeAssistantClipboard{}
	fileExists, dirExists := launchRealProbes()
	out, err := launchAssistant(assistantGuiClipboard, launchTestCopy(exe), folder, starter.start, clip.write, fileExists, dirExists)
	if err != nil {
		t.Fatalf("gui clipboard launch failed: %v", err)
	}
	if out != assistantLaunchClipboardCopied {
		t.Errorf("outcome %q, want %q", out, assistantLaunchClipboardCopied)
	}
	if starter.calls != 1 || starter.exe != exe {
		t.Errorf("starter got %d calls exe %q, want 1 call exe %q", starter.calls, starter.exe, exe)
	}
	if len(starter.args) != 0 {
		t.Errorf("clipboard launch passed argv %q, want no guessed argument", starter.args)
	}
	if clip.calls != 1 || clip.text != folder {
		t.Errorf("clipboard got %d writes text %q, want 1 write of exactly the folder", clip.calls, clip.text)
	}
	if clip.backupUsed || clip.markersUsed {
		t.Errorf("clipboard used backup=%v markers=%v, want no backup and no markers", clip.backupUsed, clip.markersUsed)
	}
}

func TestAssistantLaunchGuiClipboardAumid(t *testing.T) {
	folder := launchTestFolder(t, "my project")
	starter := &fakeAssistantStarter{}
	clip := &fakeAssistantClipboard{}
	fileExists, dirExists := launchRealProbes()
	aumidCopy := assistantCopy{source: assistantSourceStore, callable: true, aumid: "Claude_pzs8sxrjxfjjc!Claude"}
	out, err := launchAssistant(assistantGuiClipboard, aumidCopy, folder, starter.start, clip.write, fileExists, dirExists)
	if err != nil {
		t.Fatalf("gui clipboard AUMID launch failed: %v", err)
	}
	if out != assistantLaunchClipboardCopied {
		t.Errorf("outcome %q, want %q", out, assistantLaunchClipboardCopied)
	}
	if starter.calls != 1 || starter.exe != `shell:AppsFolder\Claude_pzs8sxrjxfjjc!Claude` {
		t.Errorf("starter got %d calls exe %q, want 1 call exe shell:AppsFolder\\Claude_pzs8sxrjxfjjc!Claude", starter.calls, starter.exe)
	}
	if len(starter.args) != 0 {
		t.Errorf("argv %q, want none (direct AUMID activation without explorer.exe)", starter.args)
	}
	if clip.calls != 1 || clip.text != folder {
		t.Errorf("clipboard got %d writes text %q, want 1 write of %q", clip.calls, clip.text, folder)
	}
}

func TestAssistantLaunchStaleRefused(t *testing.T) {
	folder := launchTestFolder(t, "work")
	missing := filepath.Join(t.TempDir(), "gone", "claude.exe")
	starter := &fakeAssistantStarter{}
	clip := &fakeAssistantClipboard{}
	fileExists, dirExists := launchRealProbes()
	if _, err := launchAssistant(assistantTerminal, launchTestCopy(missing), folder, starter.start, clip.write, fileExists, dirExists); !errors.Is(err, errAssistantLaunchStale) {
		t.Errorf("stale target error = %v, want stale refusal", err)
	}
	if starter.calls != 0 || clip.calls != 0 {
		t.Errorf("stale target started %d and wrote %d, want nothing started or written", starter.calls, clip.calls)
	}
}

func TestAssistantLaunchRelativeRefused(t *testing.T) {
	folder := launchTestFolder(t, "work")
	starter := &fakeAssistantStarter{}
	clip := &fakeAssistantClipboard{}
	fileExists, dirExists := launchRealProbes()
	if _, err := launchAssistant(assistantTerminal, launchTestCopy(`tools\claude.exe`), folder, starter.start, clip.write, fileExists, dirExists); !errors.Is(err, errAssistantLaunchRelative) {
		t.Errorf("relative target error = %v, want relative refusal", err)
	}
	if starter.calls != 0 || clip.calls != 0 {
		t.Errorf("relative target started %d and wrote %d, want nothing started or written", starter.calls, clip.calls)
	}
}

func TestAssistantLaunchCarriedRefused(t *testing.T) {
	bin := launchTestFolder(t, "bin")
	folder := launchTestFolder(t, "work")
	exe := launchTestExe(t, bin, "claude.exe")
	assistantMarkCarried(t, exe)
	starter := &fakeAssistantStarter{}
	clip := &fakeAssistantClipboard{}
	fileExists, dirExists := launchRealProbes()
	if _, err := launchAssistant(assistantTerminal, launchTestCopy(exe), folder, starter.start, clip.write, fileExists, dirExists); !errors.Is(err, errAssistantLaunchCarried) {
		t.Errorf("carried target error = %v, want carried refusal", err)
	}
	if starter.calls != 0 || clip.calls != 0 {
		t.Errorf("carried target started %d and wrote %d, want nothing started or written", starter.calls, clip.calls)
	}
}

func TestAssistantLaunchUnknownNoGuess(t *testing.T) {
	bin := launchTestFolder(t, "bin")
	folder := launchTestFolder(t, "work")
	exe := launchTestExe(t, bin, "mystery.exe")
	starter := &fakeAssistantStarter{}
	clip := &fakeAssistantClipboard{}
	fileExists, dirExists := launchRealProbes()
	if _, err := launchAssistant(assistantKind(0), launchTestCopy(exe), folder, starter.start, clip.write, fileExists, dirExists); !errors.Is(err, errAssistantLaunchUnknown) {
		t.Errorf("unknown kind error = %v, want unknown refusal", err)
	}
	if _, err := launchCustomAssistant(assistantCustomTarget{}, folder, starter.start, clip.write, fileExists, dirExists); !errors.Is(err, errAssistantLaunchUnknown) {
		t.Errorf("empty custom target error = %v, want unknown refusal", err)
	}
	if starter.calls != 0 || clip.calls != 0 {
		t.Errorf("unknown app started %d and wrote %d, want nothing started or written", starter.calls, clip.calls)
	}
	// An explicitly configured custom target runs with its declared mode.
	out, err := launchCustomAssistant(assistantCustomTarget{exe: exe, kind: assistantGuiPathArg}, folder, starter.start, clip.write, fileExists, dirExists)
	if err != nil {
		t.Fatalf("custom target launch failed: %v", err)
	}
	if out != assistantLaunchLaunched || starter.calls != 1 {
		t.Errorf("custom target outcome %q calls %d, want launched with 1 call", out, starter.calls)
	}
}

func TestAssistantLaunchNoHandoffBeforeAction(t *testing.T) {
	folder := launchTestFolder(t, "work")
	bin := launchTestFolder(t, "bin")
	exe := launchTestExe(t, bin, "claude.exe")
	starter := &fakeAssistantStarter{}
	clip := &fakeAssistantClipboard{}
	fileExists, dirExists := launchRealProbes()
	// Validation alone resolves the folder and probes nothing else.
	normal, err := normalizeAssistantFolder(folder, dirExists)
	if err != nil || normal != folder {
		t.Fatalf("validation = %q, %v; want folder %q", normal, err, folder)
	}
	if starter.calls != 0 || clip.calls != 0 {
		t.Fatalf("validation started %d and wrote %d, want 0", starter.calls, clip.calls)
	}
	// A refused folder never reaches the starter or the clipboard.
	if _, err := launchAssistant(assistantTerminal, launchTestCopy(exe), `relative\folder`, starter.start, clip.write, fileExists, dirExists); !errors.Is(err, errAssistantLaunchRelative) {
		t.Fatalf("relative folder error = %v, want relative refusal", err)
	}
	if starter.calls != 0 || clip.calls != 0 {
		t.Errorf("refused folder started %d and wrote %d, want nothing started or written", starter.calls, clip.calls)
	}
}

func TestAssistantClipboardRetrySucceedsOnTwelfthAttempt(t *testing.T) {
	const folder = `C:\Work\My Folder`
	var events []string
	var openHwnds []uintptr
	var sleeps []time.Duration
	var written []uint16
	attempts := 0
	ops := assistantClipboardOps{
		createOwner: func() (uintptr, error) {
			events = append(events, "createOwner")
			return 0x1234, nil
		},
		destroyOwner: func(hwnd uintptr) {
			if hwnd != 0x1234 {
				t.Errorf("destroyOwner hwnd = %#x, want 0x1234", hwnd)
			}
			events = append(events, "destroyOwner")
		},
		open: func(hwnd uintptr) error {
			openHwnds = append(openHwnds, hwnd)
			attempts++
			if attempts < assistantClipboardOpenAttempts {
				return errors.New("clipboard locked")
			}
			events = append(events, "open")
			return nil
		},
		close: func() {
			events = append(events, "close")
		},
		empty: func() error {
			events = append(events, "empty")
			return nil
		},
		setUnicodeText: func(units []uint16) error {
			written = append([]uint16(nil), units...)
			events = append(events, "set")
			return nil
		},
		sleep: func(d time.Duration) {
			sleeps = append(sleeps, d)
		},
	}
	if err := writeAssistantClipboardWithOps(folder, ops); err != nil {
		t.Fatalf("clipboard write failed on 12th attempt: %v", err)
	}
	if len(openHwnds) != 12 {
		t.Fatalf("open attempts = %d, want 12", len(openHwnds))
	}
	for i, h := range openHwnds {
		if h == 0 {
			t.Errorf("open attempt %d used null owner hwnd", i+1)
		}
	}
	if len(sleeps) != 11 {
		t.Fatalf("sleep count = %d, want 11", len(sleeps))
	}
	for i, d := range sleeps {
		if d != 15*time.Millisecond {
			t.Errorf("sleep %d = %v, want 15ms", i+1, d)
		}
	}
	wantUnits := append(utf16.Encode([]rune(folder)), 0)
	if len(written) != len(wantUnits) {
		t.Fatalf("written UTF-16 length = %d, want %d", len(written), len(wantUnits))
	}
	for i := range wantUnits {
		if written[i] != wantUnits[i] {
			t.Fatalf("written UTF-16 unit %d = %#x, want %#x", i, written[i], wantUnits[i])
		}
	}
	if strings.HasSuffix(folder, "\n") || strings.HasSuffix(folder, "\r") {
		t.Fatal("test folder must have no trailing newline")
	}
	wantOrder := []string{"createOwner", "open", "empty", "set", "close", "destroyOwner"}
	if strings.Join(events, ",") != strings.Join(wantOrder, ",") {
		t.Errorf("call order = %v, want %v", events, wantOrder)
	}
}

func TestAssistantClipboardRetryExhausted(t *testing.T) {
	openCount := 0
	sleepCount := 0
	closeCount := 0
	emptyCount := 0
	setCount := 0
	destroyCount := 0
	lockErr := errors.New("still locked")
	ops := assistantClipboardOps{
		createOwner: func() (uintptr, error) { return 0x42, nil },
		destroyOwner: func(hwnd uintptr) {
			if hwnd != 0x42 {
				t.Errorf("destroyOwner hwnd = %#x, want 0x42", hwnd)
			}
			destroyCount++
		},
		open: func(hwnd uintptr) error {
			if hwnd == 0 {
				t.Error("open used null owner hwnd")
			}
			openCount++
			return lockErr
		},
		close:          func() { closeCount++ },
		empty:          func() error { emptyCount++; return nil },
		setUnicodeText: func([]uint16) error { setCount++; return nil },
		sleep:          func(time.Duration) { sleepCount++ },
	}
	if err := writeAssistantClipboardWithOps(`C:\Work\My Folder`, ops); !errors.Is(err, lockErr) {
		t.Fatalf("err = %v, want %v", err, lockErr)
	}
	if openCount != 12 || sleepCount != 11 {
		t.Errorf("open=%d sleep=%d, want 12 and 11", openCount, sleepCount)
	}
	if closeCount != 0 || emptyCount != 0 || setCount != 0 {
		t.Errorf("close=%d empty=%d set=%d, want all 0", closeCount, emptyCount, setCount)
	}
	if destroyCount != 1 {
		t.Errorf("destroyOwner count = %d, want 1", destroyCount)
	}
}

func TestAssistantClipboardCloseUnconditionalOnSetFailure(t *testing.T) {
	var events []string
	setErr := errors.New("SetClipboardData failed")
	ops := assistantClipboardOps{
		createOwner:  func() (uintptr, error) { return 0x99, nil },
		destroyOwner: func(uintptr) { events = append(events, "destroyOwner") },
		open:         func(uintptr) error { events = append(events, "open"); return nil },
		close:        func() { events = append(events, "close") },
		empty:        func() error { events = append(events, "empty"); return nil },
		setUnicodeText: func([]uint16) error {
			events = append(events, "set")
			return setErr
		},
		sleep: func(time.Duration) {},
	}
	if err := writeAssistantClipboardWithOps(`C:\Work\Folder`, ops); !errors.Is(err, setErr) {
		t.Fatalf("err = %v, want %v", err, setErr)
	}
	wantOrder := []string{"open", "empty", "set", "close", "destroyOwner"}
	if strings.Join(events, ",") != strings.Join(wantOrder, ",") {
		t.Errorf("call order = %v, want %v", events, wantOrder)
	}
}

func TestAssistantLaunchClipboardFailureReturnsTypedErrorWithFolder(t *testing.T) {
	bin := launchTestFolder(t, "bin")
	folder := launchTestFolder(t, "my project")
	exe := launchTestExe(t, bin, "Copilot.exe")
	starter := &fakeAssistantStarter{}
	underlying := errors.New("clipboard locked")
	clip := &fakeAssistantClipboard{err: underlying}
	fileExists, dirExists := launchRealProbes()
	out, err := launchAssistant(assistantGuiClipboard, launchTestCopy(exe), folder+`\`, starter.start, clip.write, fileExists, dirExists)
	if out != assistantLaunchClipboardFailed {
		t.Errorf("outcome = %q, want %q", out, assistantLaunchClipboardFailed)
	}
	if starter.calls != 1 || clip.calls != 1 {
		t.Errorf("starter=%d clip=%d, want 1 and 1", starter.calls, clip.calls)
	}
	if !errors.Is(err, errAssistantClipboardFailed) || !errors.Is(err, underlying) {
		t.Fatalf("err = %v, want wrapped errAssistantClipboardFailed and %v", err, underlying)
	}
	var clipErr *assistantClipboardError
	if !errors.As(err, &clipErr) {
		t.Fatalf("err type = %T, want *assistantClipboardError", err)
	}
	if clipErr.Folder != folder {
		t.Errorf("clipErr.Folder = %q, want normalized %q", clipErr.Folder, folder)
	}
	if !strings.Contains(clipErr.Error(), folder) {
		t.Errorf("error string %q missing normalized folder %q", clipErr.Error(), folder)
	}
}

func TestAssistantLaunchFailureLeavesClipboardUntouched(t *testing.T) {
	bin := launchTestFolder(t, "bin")
	folder := launchTestFolder(t, "work folder")
	exe := launchTestExe(t, bin, "Copilot.exe")
	fileExists, dirExists := launchRealProbes()

	startErr := errors.New("access denied")
	starter := &fakeAssistantStarter{err: startErr}
	clip := &fakeAssistantClipboard{}
	out, err := launchAssistant(assistantGuiClipboard, launchTestCopy(exe), folder, starter.start, clip.write, fileExists, dirExists)
	if out != "" || !errors.Is(err, startErr) {
		t.Fatalf("process start failure: out=%q err=%v, want empty and %v", out, err, startErr)
	}
	var clipErr *assistantClipboardError
	if errors.As(err, &clipErr) {
		t.Fatalf("launch failure must not return *assistantClipboardError: %v", err)
	}
	if clip.calls != 0 {
		t.Errorf("clipboard written %d times after process start failure, want 0", clip.calls)
	}

	// Verify liveAssistantStarter routes AUMID through assistantAumidActivator
	// and propagates activation failure without touching the clipboard.
	oldAct := assistantAumidActivator
	t.Cleanup(func() { assistantAumidActivator = oldAct })
	actErr := errors.New("activation failed: 0x80070002")
	actCalls := 0
	var gotAumid string
	assistantAumidActivator = func(aumid string) error {
		actCalls++
		gotAumid = aumid
		return actErr
	}
	clip2 := &fakeAssistantClipboard{}
	aumidCopy := assistantCopy{source: assistantSourceStore, callable: true, aumid: "Claude_pzs8sxrjxfjjc!Claude"}
	out2, err2 := launchAssistant(assistantGuiClipboard, aumidCopy, folder, liveAssistantStarter, clip2.write, fileExists, dirExists)
	if out2 != "" || !errors.Is(err2, actErr) {
		t.Fatalf("AUMID failure: out=%q err=%v, want empty and %v", out2, err2, actErr)
	}
	if actCalls != 1 || gotAumid != "Claude_pzs8sxrjxfjjc!Claude" {
		t.Errorf("activator calls=%d aumid=%q, want 1 and Claude_pzs8sxrjxfjjc!Claude", actCalls, gotAumid)
	}
	if errors.As(err2, &clipErr) {
		t.Fatalf("AUMID failure must not return *assistantClipboardError: %v", err2)
	}
	if clip2.calls != 0 {
		t.Errorf("clipboard written %d times after AUMID failure, want 0", clip2.calls)
	}
}

func TestAssistantLaunchClipboardNoFolderContentsOrNewline(t *testing.T) {
	bin := launchTestFolder(t, "bin")
	folder := launchTestFolder(t, "private work folder")
	const secretName = "secret-file-name-xyz.txt"
	const secretBody = "TOP_SECRET_PAYLOAD_987654"
	if err := os.WriteFile(filepath.Join(folder, secretName), []byte(secretBody), 0o600); err != nil {
		t.Fatal(err)
	}
	exe := launchTestExe(t, bin, "Copilot.exe")
	starter := &fakeAssistantStarter{}
	clip := &fakeAssistantClipboard{}
	fileExists, dirExists := launchRealProbes()
	out, err := launchAssistant(assistantGuiClipboard, launchTestCopy(exe), folder, starter.start, clip.write, fileExists, dirExists)
	if err != nil || out != assistantLaunchClipboardCopied {
		t.Fatalf("launch = %q, %v; want %q, nil", out, err, assistantLaunchClipboardCopied)
	}
	if clip.text != folder {
		t.Fatalf("clipboard text = %q, want exact folder %q", clip.text, folder)
	}
	if strings.ContainsAny(clip.text, "\r\n") {
		t.Errorf("clipboard text %q must not contain trailing or embedded newlines", clip.text)
	}
	if strings.Contains(clip.text, secretName) || strings.Contains(clip.text, secretBody) {
		t.Errorf("clipboard text leaked folder contents: %q", clip.text)
	}
	for _, arg := range starter.args {
		if strings.Contains(arg, secretName) || strings.Contains(arg, secretBody) {
			t.Errorf("launch arg leaked folder contents: %q", arg)
		}
	}
}
