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

	"filedo/statedir"
)

const sessionReplaceSample = "alpha line\r\nbeta line\r\n"

func sessionReplaceFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for _, dir := range []string{"sub", "target"} {
		if err := os.Mkdir(filepath.Join(root, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	files := map[string][]byte{
		"a.txt":            []byte(sessionReplaceSample),
		"b.txt":            []byte("alpha line\r\n"),
		"bom.txt":          append([]byte{0xEF, 0xBB, 0xBF}, []byte("alpha\r\nbeta\r\n")...),
		"sub/doc.txt":      []byte("alpha\nbeta\n"),
		"target/in.txt":    []byte("alpha\n"),
		"bin.dat":          {0x00, 0x01, 0x02, 'a', 'l', 'p', 'h', 'a'},
		"shrink.txt":       []byte(strings.Repeat("alpha ", 20) + "\r\n"),
		"pairs.json":       []byte(`[{"old":"alpha","new":"omega"}]`),
		"pairs_multi.json": []byte(`[{"old":"alpha","new":"omega"},{"old":"beta","new":"gamma"}]`),
	}
	for rel, content := range files {
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(rel)), content, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	makeJunction(t, filepath.Join(root, "linked"), filepath.Join(root, "target"))
	return root
}

// Parity: in-process replace-text matches the child answer, bytes, and metadata.
func TestSessionReplaceParity(t *testing.T) {
	state := t.TempDir()
	t.Setenv(statedir.EnvOverride, state)
	t.Setenv(envNoRecycleName, "1")

	cases := []struct {
		file string
		argv []string
	}{
		{"a.txt", []string{"replace-text", "a.txt", "--old", "alpha", "--new", "omega", "--no-undo"}},
		{"a.txt", []string{"replace-text", "a.txt", "--pairs", "pairs.json"}},
		{"a.txt", []string{"replace-text", "a.txt", "--pairs", "pairs_multi.json", "--no-undo"}},
		{"a.txt", []string{"replace-text", "a.txt", "--pairs", `[{"old":"alpha","new":"omega"}]`, "--no-undo"}},
		{"a.txt", []string{"replace-text", "a.txt", "--old", "a[a-z]+a", "--new", "omega", "--regex", "--no-undo"}},
		{"a.txt", []string{"replace-text", "a.txt", "--old", "alpha", "--new", "alpha", "--no-undo"}},
		{"a.txt", []string{"replace-text", "a.txt", "--old", "alpha", "--new", "omega", "--summary", "--no-undo"}},
		{"a.txt", []string{"replace-text", "a.txt", "--line-endings", "lf", "--no-undo"}},
		{"a.txt", []string{"replace-text", "a.txt", "--line-endings", "auto", "--no-undo"}},
		{"bom.txt", []string{"replace-text", "bom.txt", "--old", "alpha", "--new", "omega", "--no-undo"}},
		{`sub\doc.txt`, []string{"replace-text", `sub\doc.txt`, "--old", "alpha", "--new", "omega", "--no-undo"}},
	}

	for _, c := range cases {
		theirs, ours := sessionReplaceFixture(t), sessionReplaceFixture(t)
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
		a := sessionWriteBytes(filepath.Join(theirs, c.file))
		b := sessionWriteBytes(filepath.Join(ours, c.file))
		if !bytes.Equal(a, b) {
			t.Errorf("%v: content %q, command wrote %q", c.argv, b, a)
		}
		sessionWriteNoPartial(t, filepath.Dir(filepath.Join(ours, c.file)))
	}
}

// ReplaceFileW preserves alternate data streams on NTFS/ReFS without StandInFor.
func TestSessionReplacePreservesNamedStream(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	t.Setenv(envNoRecycleName, "1")
	root := sessionReplaceFixture(t)
	target := filepath.Join(root, "a.txt")
	stream := target + ":filedo_test_stream"
	if err := os.WriteFile(stream, []byte("keep-me"), 0o600); err != nil {
		t.Skipf("alternate data streams unavailable: %v", err)
	}
	ans, handled := tryInProcess(context.Background(), []string{"replace-text", target, "--old", "alpha", "--new", "omega", "--no-undo"}, "")
	if !handled || ans.ExitCode != 0 {
		t.Fatalf("handled=%v exit=%d msg=%s", handled, ans.ExitCode, ans.Message)
	}
	got, err := os.ReadFile(stream)
	if err != nil || string(got) != "keep-me" {
		t.Fatalf("named stream lost: got=%q err=%v", got, err)
	}
}

// Every refusal, unsupported form, and undoable run goes to a child untouched.
func TestSessionReplaceLeavesToChild(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	root := sessionReplaceFixture(t)
	at := func(name string) string { return filepath.Join(root, name) }

	big := at("big.txt")
	if err := os.WriteFile(big, bytes.Repeat([]byte("alpha\n"), int(sessionMaxFile/6)+2), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv(envNoRecycleName, "1")
	cases := [][]string{
		{"replace-text", at("a.txt"), "--old", "not-found", "--new", "x", "--no-undo"},
		{"replace-text", at("a.txt"), "--old", "alpha", "--new", "omega", "--dry-run", "--no-undo"},
		{"replace-text", at("a.txt"), at("b.txt"), "--old", "alpha", "--new", "omega", "--no-undo"},
		{"replace-text", filepath.Join(root, "*.txt"), "--old", "alpha", "--new", "omega", "--no-undo"},
		{"replace-text", at("missing.txt"), "--old", "alpha", "--new", "omega", "--no-undo"},
		{"replace-text", at("bin.dat"), "--old", "alpha", "--new", "omega", "--no-undo"},
		{"replace-text", at("b.txt"), "--old", "alpha line\r\n", "--new", "", "--no-undo"},
		{"replace-text", at("shrink.txt"), "--old", strings.Repeat("alpha ", 19), "--new", "x", "--no-undo"},
		{"replace-text", at(`linked\in.txt`), "--old", "alpha", "--new", "omega", "--no-undo"},
		{"replace-text", big, "--old", "alpha", "--new", "omega", "--no-undo"},
		{"replace-text", at("a.txt"), "--old", "-alpha", "--new", "omega", "--no-undo"},
	}
	for _, argv := range cases {
		if _, handled := tryInProcess(context.Background(), argv, ""); handled {
			t.Errorf("expected child fallback for %v", argv)
		}
	}

	// Human undo mode (FILEDO_NO_RECYCLE=0 without --no-undo) stays in the child.
	t.Setenv(envNoRecycleName, "0")
	if _, handled := tryInProcess(context.Background(), []string{"replace-text", at("a.txt"), "--old", "alpha", "--new", "omega"}, ""); handled {
		t.Errorf("expected child fallback when Recycle Bin undo is enabled")
	}

	if got := string(sessionWriteBytes(at("a.txt"))); got != sessionReplaceSample {
		t.Errorf("a.txt was modified: %q", got)
	}
	sessionWriteNoPartial(t, root)
}

// Stop or panic before commit leaves the file untouched and no partial behind.
func TestSessionReplaceStopAndPanic(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	t.Setenv(envNoRecycleName, "1")
	root := sessionReplaceFixture(t)
	target := filepath.Join(root, "a.txt")
	argv := []string{"replace-text", target, "--old", "alpha", "--new", "omega", "--no-undo"}

	// Cancelled before start.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	ans, handled := tryInProcess(ctx, argv, "")
	if !handled || ans.Verdict != string(VerdictStopped) {
		t.Fatalf("cancelled call: handled=%v verdict=%q", handled, ans.Verdict)
	}

	// Cancelled after staging, before commit.
	prev := sessionReplaceBeforeCommit
	t.Cleanup(func() { sessionReplaceBeforeCommit = prev })
	ctx2, cancel2 := context.WithCancel(context.Background())
	sessionReplaceBeforeCommit = func(string) error {
		cancel2()
		return nil
	}
	ans, handled = tryInProcess(ctx2, argv, "")
	if !handled || ans.Verdict != string(VerdictStopped) {
		t.Fatalf("mid-stage cancel: handled=%v verdict=%q", handled, ans.Verdict)
	}

	// Panic before commit falls back cleanly without leaving a partial.
	sessionReplaceBeforeCommit = func(string) error {
		panic("boom before commit")
	}
	if _, handled := tryInProcess(context.Background(), argv, ""); handled {
		t.Fatalf("panic before commit should fall back to child")
	}
	sessionReplaceBeforeCommit = prev

	if got := string(sessionWriteBytes(target)); got != sessionReplaceSample {
		t.Fatalf("file changed after stop/panic: %q", got)
	}
	sessionWriteNoPartial(t, root)
}

// Two concurrent in-process replacements serialize cleanly via acquireEditTurns.
func TestSessionReplaceConcurrentWriters(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	t.Setenv(envNoRecycleName, "1")
	root := sessionReplaceFixture(t)
	target := filepath.Join(root, "a.txt")

	var wg sync.WaitGroup
	errs := make(chan string, 2)
	run := func(old, new string) {
		defer wg.Done()
		ans, handled := tryInProcess(context.Background(), []string{"replace-text", target, "--old", old, "--new", new, "--no-undo"}, "")
		if !handled || ans.ExitCode != 0 {
			errs <- ans.Message
		}
	}
	wg.Add(2)
	go run("alpha", "ALPHA")
	go run("beta", "BETA")
	wg.Wait()
	close(errs)
	for msg := range errs {
		t.Fatalf("concurrent replace failed: %s", msg)
	}
	want := "ALPHA line\r\nBETA line\r\n"
	if got := string(sessionWriteBytes(target)); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	sessionWriteNoPartial(t, root)
}

// Rule R9 (FILEDO-1659): sessionReplaceText reconciles dead active undo markers before writing.
func TestSessionReplaceReconcilesActiveUndo(t *testing.T) {
	state := t.TempDir()
	t.Setenv(statedir.EnvOverride, state)
	t.Setenv(envNoRecycleName, "1")

	undoDir := filepath.Join(state, "undo")
	if err := os.MkdirAll(undoDir, 0o700); err != nil {
		t.Fatal(err)
	}
	// Dead-PID active marker with no matching journal is removed by reconcileActiveUndoRuns.
	deadMarker := filepath.Join(undoDir, "active-999999")
	if err := os.WriteFile(deadMarker, []byte(`{"pid":999999,"pidStart":1}`), 0o600); err != nil {
		t.Fatal(err)
	}

	root := sessionReplaceFixture(t)
	target := filepath.Join(root, "a.txt")
	ans, handled := tryInProcess(context.Background(), []string{"replace-text", target, "--old", "alpha", "--new", "omega", "--no-undo"}, "")
	if !handled || ans.ExitCode != 0 {
		t.Fatalf("handled=%v exit=%d msg=%s", handled, ans.ExitCode, ans.Message)
	}
	if _, err := os.Stat(deadMarker); !os.IsNotExist(err) {
		t.Fatalf("dead active undo marker still present: err=%v", err)
	}
}
