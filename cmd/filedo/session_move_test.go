//go:build windows

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"golang.org/x/sys/windows"

	"filedo/statedir"
)

const (
	sessionMoveSrcContent = "new-move-content\r\n"
	sessionMoveDstContent = "old-dst-content\r\n"
)

func sessionMoveFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for _, dir := range []string{"sub", "target"} {
		if err := os.Mkdir(filepath.Join(root, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for name, content := range map[string]string{
		"src.txt": sessionMoveSrcContent,
		"dst.txt": sessionMoveDstContent,
		"ro.txt":  sessionMoveDstContent,
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(filepath.Join(root, "ro.txt"), 0o400); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(root, "ro.txt"), 0o600) })
	makeJunction(t, filepath.Join(root, "linked"), filepath.Join(root, "target"))
	return root
}

// The answer made without a child, and the files left on disk, match the CLI.
func TestSessionMoveParity(t *testing.T) {
	t.Setenv(envNoRecycleName, "1")
	state := t.TempDir()
	for _, c := range []struct {
		src  string
		dst  string
		argv []string
	}{
		{"src.txt", "dst.txt", []string{"move", "src.txt", "dst.txt", "--replace", "--yes"}},
		{"src.txt", "dst.txt", []string{"move", "src.txt", "dst.txt", "--on-conflict=replace", "--yes", "--permanent"}},
		{"src.txt", "dst.txt", []string{"move", "src.txt", "to", "dst.txt", "--on-conflict", "replace", "-y", "nohist"}},
		{"src.txt", "new.txt", []string{"move", "src.txt", "new.txt", "--replace", "--yes"}},
		{"src.txt", "new.txt", []string{"move", "src.txt", "new.txt", "--yes"}},
		{"src.txt", "new.txt", []string{"move", "src.txt", "new.txt", "--exact", "--yes", "--permanent"}},
		{"src.txt", `sub\moved.txt`, []string{"move", "src.txt", `sub\moved.txt`, "--yes", "--permanent"}},
	} {
		theirs, ours := sessionMoveFixture(t), sessionMoveFixture(t)
		cli := exec.Command(filedoExe, append([]string{"--json", "--no-history"}, c.argv...)...)
		cli.Dir = theirs
		cli.Env = append(os.Environ(), statedir.EnvOverride+"="+state, envNoRecycleName+"=1")
		want, err := cli.Output()
		if err != nil {
			t.Fatalf("cli %v: %v (%s)", c.argv, err, want)
		}
		ans, handled := tryInProcess(context.Background(), c.argv, ours)
		if !handled {
			t.Errorf("%v: left to a child", c.argv)
			continue
		}
		got, _ := mcpAnswerResult(ans)["structuredContent"].(json.RawMessage)
		escaped := func(p string) []byte { return []byte(strings.ReplaceAll(p, `\`, `\\`)) }
		got = bytes.ReplaceAll(got, escaped(ours), escaped(theirs))
		if !reflect.DeepEqual(steadyAnswer(t, got), steadyAnswer(t, want)) {
			t.Errorf("%v:\n got %s\nwant %s", c.argv, got, want)
		}
		if _, err := os.Stat(filepath.Join(ours, c.src)); !os.IsNotExist(err) {
			t.Errorf("%v: source %s still exists", c.argv, c.src)
		}
		gotBytes, err := os.ReadFile(filepath.Join(ours, c.dst))
		if err != nil {
			t.Errorf("%v: read dst: %v", c.argv, err)
		}
		wantBytes, _ := os.ReadFile(filepath.Join(theirs, c.dst))
		if !bytes.Equal(gotBytes, wantBytes) {
			t.Errorf("%v: content %q, CLI wrote %q", c.argv, gotBytes, wantBytes)
		}
	}
}

// Explicit --permanent is answered in-process even when FILEDO_NO_RECYCLE=0,
// while non-permanent moves stay in the child.
func TestSessionMoveNoRecycleGate(t *testing.T) {
	t.Setenv(envNoRecycleName, "0")
	root := sessionMoveFixture(t)

	if ans, handled := tryInProcess(context.Background(), []string{"move", "src.txt", "dst.txt", "--replace", "--yes"}, root); handled {
		t.Fatalf("non-permanent move with FILEDO_NO_RECYCLE=0 answered in-process: %+v", ans)
	}
	if _, err := os.Stat(filepath.Join(root, "src.txt")); err != nil {
		t.Fatalf("src.txt should still exist: %v", err)
	}

	ans, handled := tryInProcess(context.Background(), []string{"move", "src.txt", "dst.txt", "--replace", "--yes", "--permanent"}, root)
	if !handled || ans.ExitCode != 0 {
		t.Fatalf("explicit --permanent move: handled=%v ans=%+v", handled, ans)
	}
}

// Every refusal, error, and unsupported mode belongs to a child with nothing changed.
func TestSessionMoveLeavesToChild(t *testing.T) {
	t.Setenv(envNoRecycleName, "1")
	root := sessionMoveFixture(t)
	at := func(name string) string { return filepath.Join(root, name) }

	lockedSrc := at("locked-src.txt")
	lockedDst := at("locked-dst.txt")
	for _, p := range []string{lockedSrc, lockedDst} {
		if err := os.WriteFile(p, []byte(sessionMoveDstContent), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	openExclusive := func(p string) windows.Handle {
		u, err := windows.UTF16PtrFromString(p)
		if err != nil {
			t.Fatal(err)
		}
		h, err := windows.CreateFile(u, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	hSrc := openExclusive(lockedSrc)
	defer windows.CloseHandle(hSrc)
	hDst := openExclusive(lockedDst)
	defer windows.CloseHandle(hDst)

	for _, argv := range [][]string{
		{"move", "src.txt", "dst.txt", "--replace"},                        // missing --yes
		{"move", "src.txt", "dst.txt", "--yes"},                            // conflict without --replace
		{"move", "src.txt", "ro.txt", "--replace", "--yes"},                // read-only destination
		{"move", "locked-src.txt", "new.txt", "--yes"},                     // locked source
		{"move", "src.txt", "locked-dst.txt", "--replace", "--yes"},        // locked destination
		{"move", "missing.txt", "new.txt", "--yes"},                        // missing source
		{"move", "sub", "sub2", "--yes"},                                   // directory source
		{"move", "src.txt", "sub", "--replace", "--yes"},                   // existing directory destination
		{"move", "src.txt", `sub\`, "--replace", "--yes"},                  // trailing separator
		{"move", "src.txt", `linked\new.txt`, "--yes"},                     // junction parent
		{"move", "src.txt", `missing\new.txt`, "--yes"},                    // missing parent dir
		{"move", "src.txt", `C:\Windows\filedo-session-move.txt`, "--yes"}, // protected destination
		{"move", "src.txt", "src.txt", "--replace", "--yes"},               // same path
		{"move", "src.txt", "SRC.TXT", "--replace", "--yes"},               // case-only rename
		{"move", "*.txt", "sub", "--yes"},                                  // glob mask
		{"move", "src.txt", "dst.txt", "--yes", "--rename"},                // unsupported policy
		{"move", "src.txt", "dst.txt", "--yes", "--on-conflict=keep"},      // unsupported policy
		{"move", "src.txt", "dst.txt", "--replace", "--yes", "--atomic"},   // atomic mode
		{"move", "src.txt", "dst.txt", "--replace", "--yes", "--dry-run"},
		{"move", "src.txt", "dst.txt", "--replace", "--yes", "--verified"},
		{"move", "src.txt", "dst.txt", "--replace", "--yes", "--exact"},
		{"move", "src.txt", "dst.txt", "--replace", "--yes", "--resume"},
		{"move", "src.txt", "dst.txt", "--replace", "--yes", "--origin=owner"},
		{"move", "--", "src.txt", "new.txt", "--yes"},
		{"move", `\\no-such-server\share\a.txt`, "new.txt", "--yes"},
	} {
		if ans, handled := tryInProcess(context.Background(), argv, root); handled {
			t.Errorf("%v: answered without a child: %+v", argv, ans)
		}
	}

	if got, err := os.ReadFile(at("src.txt")); err != nil || string(got) != sessionMoveSrcContent {
		t.Errorf("src.txt changed: err=%v got=%q", err, got)
	}
	for _, kept := range []string{"dst.txt", "ro.txt"} {
		if got, err := os.ReadFile(at(kept)); err != nil || string(got) != sessionMoveDstContent {
			t.Errorf("%s changed: err=%v got=%q", kept, err, got)
		}
	}
	if _, err := os.Stat(at("new.txt")); err == nil {
		t.Error("new.txt was created by a refused call")
	}
}

// A stop, timeout, or panic before the rename leaves both files intact.
func TestSessionMoveStopAndPanic(t *testing.T) {
	t.Setenv(envNoRecycleName, "1")
	root := sessionMoveFixture(t)
	argv := []string{"move", "src.txt", "dst.txt", "--replace", "--yes"}
	intact := func(when string) {
		t.Helper()
		if got, err := os.ReadFile(filepath.Join(root, "src.txt")); err != nil || string(got) != sessionMoveSrcContent {
			t.Errorf("%s: src.txt err=%v got=%q", when, err, got)
		}
		if got, err := os.ReadFile(filepath.Join(root, "dst.txt")); err != nil || string(got) != sessionMoveDstContent {
			t.Errorf("%s: dst.txt err=%v got=%q", when, err, got)
		}
	}

	stopped, stop := context.WithCancel(context.Background())
	stop()
	if ans, handled := tryInProcess(stopped, argv, root); !handled || ans.ExitCode != 16 {
		t.Errorf("stopped: handled=%v %+v", handled, ans)
	}
	late, release := context.WithTimeout(context.Background(), 0)
	defer release()
	if ans, handled := tryInProcess(late, argv, root); !handled || ans.Reason != reasonTimeout {
		t.Errorf("timed out: handled=%v %+v", handled, ans)
	}
	intact("stopped/timed out before rename")

	saved := sessionMoveBeforeRename
	defer func() { sessionMoveBeforeRename = saved }()

	midCancel, cancel := context.WithCancel(context.Background())
	defer cancel()
	sessionMoveBeforeRename = func(string, string) error { cancel(); return nil }
	if ans, handled := tryInProcess(midCancel, argv, root); !handled || ans.ExitCode != 16 {
		t.Errorf("cancelled right before rename: handled=%v %+v", handled, ans)
	}
	intact("cancelled right before rename")

	sessionMoveBeforeRename = func(string, string) error { panic("test-before-rename") }
	if ans, handled := tryInProcess(context.Background(), argv, root); handled {
		t.Errorf("panic before rename was answered in-process: %+v", ans)
	}
	intact("panic before rename")
}

// Rule R9 (FILEDO-1659): sessionMove reconciles dead active undo markers
// before the rename.
func TestSessionMoveReconcilesActiveUndo(t *testing.T) {
	state := t.TempDir()
	t.Setenv(statedir.EnvOverride, state)
	t.Setenv(envNoRecycleName, "1")

	undoDir := filepath.Join(state, "undo")
	if err := os.MkdirAll(undoDir, 0o700); err != nil {
		t.Fatal(err)
	}
	// Dead-PID active marker with no matching journal is removed by reconcileActiveUndoRuns.
	deadMarker := filepath.Join(undoDir, "active-999999")
	if err := os.WriteFile(deadMarker, []byte("999999"), 0o600); err != nil {
		t.Fatal(err)
	}

	saved := sessionMoveBeforeRename
	defer func() { sessionMoveBeforeRename = saved }()
	markerAtRename := true
	sessionMoveBeforeRename = func(string, string) error {
		_, err := os.Stat(deadMarker)
		markerAtRename = !os.IsNotExist(err)
		return nil
	}

	root := sessionMoveFixture(t)
	ans, handled := tryInProcess(context.Background(), []string{"move", "src.txt", "dst.txt", "--replace", "--yes"}, root)
	if !handled || ans.ExitCode != 0 {
		t.Fatalf("handled=%v exit=%d msg=%s", handled, ans.ExitCode, ans.Message)
	}
	if markerAtRename {
		t.Fatal("dead active undo marker was not reconciled before the rename")
	}
}

// Concurrent in-process moves of independent files succeed without races.
func TestSessionMoveConcurrent(t *testing.T) {
	t.Setenv(envNoRecycleName, "1")
	root := t.TempDir()
	const n = 16
	for i := range n {
		name := filepath.Join(root, "src-"+string(rune('a'+i))+".txt")
		if err := os.WriteFile(name, []byte("payload-"+string(rune('a'+i))), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			s := "src-" + string(rune('a'+idx)) + ".txt"
			d := "dst-" + string(rune('a'+idx)) + ".txt"
			ans, handled := tryInProcess(context.Background(), []string{"move", s, d, "--replace", "--yes"}, root)
			if !handled || ans.ExitCode != 0 {
				t.Errorf("concurrent move %d: handled=%v ans=%+v", idx, handled, ans)
			}
		}(i)
	}
	wg.Wait()
	for i := range n {
		d := filepath.Join(root, "dst-"+string(rune('a'+i))+".txt")
		got, err := os.ReadFile(d)
		want := "payload-" + string(rune('a'+i))
		if err != nil || string(got) != want {
			t.Errorf("dst %d: err=%v got=%q want=%q", i, err, got, want)
		}
	}
}
