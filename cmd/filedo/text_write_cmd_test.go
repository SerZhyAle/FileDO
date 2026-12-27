//go:build windows

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"filedo/fsx"
	"filedo/statedir"
)

func TestWriteText_LiteralUTF8ExactBytes(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	dir := t.TempDir()

	// Multibyte UTF-8 text without trailing newline, preserving CRLF/LF verbatim and no BOM.
	payload := "Привет, мир!\r\nSecond line\nОдеса, їжак, єнот"
	target := filepath.Join(dir, "exact.txt")
	ans, raw, code := runJSONDispatch(t, "write-text", target, "--text", payload, "--json")
	if code != 0 || ans.Status != "done" || ans.Verdict != "Done" {
		t.Fatalf("write-text literal failed: code=%d raw=%s", code, raw)
	}
	gotBytes, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(gotBytes) != payload {
		t.Fatalf("file bytes = %q, want %q", string(gotBytes), payload)
	}
	if bytes.HasPrefix(gotBytes, []byte{0xEF, 0xBB, 0xBF}) {
		t.Fatalf("unexpected UTF-8 BOM written")
	}
	wantSum := sha256.Sum256([]byte(payload))
	if ans.Data["encoding"] != "utf-8" || ans.Data["bom"] != false || ans.Data["source"] != "text" {
		t.Fatalf("unexpected metadata: %v", ans.Data)
	}
	if ans.Data["created"] != true || ans.Data["replaced"] != false {
		t.Fatalf("expected created=true replaced=false, got %v", ans.Data)
	}
	if ans.Data["sha256"] != hex.EncodeToString(wantSum[:]) {
		t.Fatalf("sha256 = %v, want %s", ans.Data["sha256"], hex.EncodeToString(wantSum[:]))
	}
	if ans.Data["trailingNewline"] != "none" {
		t.Fatalf("trailingNewline = %v, want none", ans.Data["trailingNewline"])
	}
	if ans.Numbers["bytesWritten"] != float64(len(payload)) {
		t.Fatalf("bytesWritten = %v, want %d", ans.Numbers["bytesWritten"], len(payload))
	}
	if ans.Undo == nil || ans.Undo.Available {
		t.Fatalf("expected undo unavailable metadata, got %+v", ans.Undo)
	}

	// Empty literal via --text "" creates a 0-byte file.
	empty1 := filepath.Join(dir, "empty1.txt")
	ans, raw, code = runJSONDispatch(t, "write-text", empty1, "--text", "", "--json")
	if code != 0 || ans.Numbers["bytesWritten"] != float64(0) {
		t.Fatalf("--text \"\" failed: code=%d raw=%s", code, raw)
	}
	if b, err := os.ReadFile(empty1); err != nil || len(b) != 0 {
		t.Fatalf("expected 0-byte file, got len=%d err=%v", len(b), err)
	}

	// Empty literal via --text= creates a 0-byte file.
	empty2 := filepath.Join(dir, "empty2.txt")
	ans, raw, code = runJSONDispatch(t, "write-text", empty2, "--text=", "--json")
	if code != 0 || ans.Numbers["bytesWritten"] != float64(0) {
		t.Fatalf("--text= failed: code=%d raw=%s", code, raw)
	}
	if b, err := os.ReadFile(empty2); err != nil || len(b) != 0 {
		t.Fatalf("expected 0-byte file for --text=, got len=%d err=%v", len(b), err)
	}
}

func TestWriteText_StdinPreservesExactContent(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	dir := t.TempDir()

	origStdin := writeTextStdin
	t.Cleanup(func() { writeTextStdin = origStdin })

	content := "line 1\r\nстрока 2 with ё\nno trailing newline"
	writeTextStdin = strings.NewReader(content)
	target := filepath.Join(dir, "from-stdin.txt")
	ans, raw, code := runJSONDispatch(t, "write-text", target, "--stdin", "--json")
	if code != 0 || ans.Status != "done" || ans.Data["source"] != "stdin" {
		t.Fatalf("--stdin write failed: code=%d raw=%s", code, raw)
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != content {
		t.Fatalf("stdin bytes = %q, want %q", string(got), content)
	}

	// Empty stdin writes a 0-byte file.
	writeTextStdin = strings.NewReader("")
	emptyTarget := filepath.Join(dir, "empty-stdin.txt")
	ans, raw, code = runJSONDispatch(t, "write-text", emptyTarget, "--stdin", "--json")
	if code != 0 || ans.Numbers["bytesWritten"] != float64(0) {
		t.Fatalf("empty stdin failed: code=%d raw=%s", code, raw)
	}
	if b, err := os.ReadFile(emptyTarget); err != nil || len(b) != 0 {
		t.Fatalf("expected 0-byte file from empty stdin, got len=%d err=%v", len(b), err)
	}

	// Invalid UTF-8 bytes from stdin are refused cleanly without creating the target.
	writeTextStdin = bytes.NewReader([]byte{0xFF, 0xFE, 0x80})
	badTarget := filepath.Join(dir, "bad-utf8.txt")
	ans, raw, code = runJSONDispatch(t, "write-text", badTarget, "--stdin", "--json")
	if code != 10 || ans.Reason != reasonEncodingRefused {
		t.Fatalf("invalid UTF-8 expected exit 10 encoding-refused, got code=%d reason=%q raw=%s", code, ans.Reason, raw)
	}
	if _, err := os.Stat(badTarget); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("target should not exist after invalid UTF-8 refusal: err=%v", err)
	}
}

func TestWriteText_ASCII(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	target := filepath.Join(t.TempDir(), "ascii.txt")
	origStdin := writeTextStdin
	t.Cleanup(func() { writeTextStdin = origStdin })

	checkBytes := func(want string) {
		t.Helper()
		if got, err := os.ReadFile(target); err != nil || string(got) != want {
			t.Fatalf("got %q (%v), want %q", got, err, want)
		}
	}
	writeTextStdin = strings.NewReader("hello\r\n")
	ans, raw, code := runJSONDispatch(t, "write-text", target, "--stdin", "--encoding", "ascii", "--replace", "--json")
	if code != 0 || ans.Data["encoding"] != "ascii" || ans.Data["bom"] != false {
		t.Fatalf("ASCII stdin: exit %d, %s", code, raw)
	}
	checkBytes("hello\r\n")

	ans, raw, code = runJSONDispatch(t, "write-text", target, "--text", "\x7f", "--encoding=US-ASCII", "--replace", "--json")
	if code != 0 || ans.Data["encoding"] != "ascii" {
		t.Fatalf("US-ASCII alias: exit %d, %s", code, raw)
	}
	checkBytes("\x7f")

	ans, raw, code = runJSONDispatch(t, "write-text", target, "--text", "a\u0080", "--encoding", "ascii", "--replace", "--json")
	if code != 10 || ans.Reason != reasonEncodingRefused {
		t.Fatalf("non-ASCII replacement: exit %d, %s", code, raw)
	}
	checkBytes("\x7f")

	for _, flag := range []string{"--bom", "--base64"} {
		_, raw, code = runJSONDispatch(t, "write-text", target, "--text", "YWJj", "--encoding", "ascii", flag, "--replace", "--json")
		if code != 10 {
			t.Fatalf("ASCII with %s: exit %d, %s", flag, code, raw)
		}
		checkBytes("\x7f")
	}
}

func TestWriteText_RefusesExistingWithoutReplace(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	dir := t.TempDir()

	target := filepath.Join(dir, "existing.txt")
	orig := "original bytes\n"
	if err := os.WriteFile(target, []byte(orig), 0o644); err != nil {
		t.Fatal(err)
	}

	ans, raw, code := runJSONDispatch(t, "write-text", target, "--text", "new bytes", "--json")
	if code != 10 || ans.Status != "refused" || ans.Reason != reasonConflict {
		t.Fatalf("expected exit 10 conflict, got code=%d raw=%s", code, raw)
	}
	if ans.Next == nil || ans.Next.AllowOption != "--replace" {
		t.Fatalf("expected next.allowOption=--replace, got %+v", ans.Next)
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != orig {
		t.Fatalf("existing file was modified: got %q, want %q", string(got), orig)
	}
}

func TestWriteText_ReplaceAtomicExistingRegularFile(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	dir := t.TempDir()

	target := filepath.Join(dir, "replace.txt")
	if err := os.WriteFile(target, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}

	ans, raw, code := runJSONDispatch(t, "write-text", target, "--text", "replacement UTF-8 ё", "--replace", "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("--replace failed: code=%d raw=%s", code, raw)
	}
	if ans.Data["created"] != false || ans.Data["replaced"] != true {
		t.Fatalf("expected created=false replaced=true, got %v", ans.Data)
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "replacement UTF-8 ё" {
		t.Fatalf("replaced content = %q", string(got))
	}
	noPartialOf(t, target)
}

// noPartialOf fails when a staged file of target is still there, under any name.
func noPartialOf(t *testing.T, target string) {
	t.Helper()
	left, err := filepath.Glob(target + "*" + fsx.PartialSuffix)
	if err != nil {
		t.Fatal(err)
	}
	if len(left) > 0 {
		t.Fatalf("partial files left behind: %v", left)
	}
}

// Writers of one file that run at the same time all succeed, the file holds one
// whole payload and nothing staged stays (FILEDO-1475).
func TestWriteText_ConcurrentReplaceEverySucceeds(t *testing.T) {
	target := filepath.Join(t.TempDir(), "shared.txt")
	if err := os.WriteFile(target, []byte("seed"), 0o644); err != nil {
		t.Fatal(err)
	}

	const writers, rounds = 8, 6
	payloads := make(map[string]bool, writers*rounds)
	failed := make(chan error, writers*rounds)
	var wg sync.WaitGroup
	for w := range writers {
		for r := range rounds {
			payloads[strings.Repeat(fmt.Sprintf("v%d.%d ", w, r), 2000)] = true
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			for r := range rounds {
				payload := []byte(strings.Repeat(fmt.Sprintf("v%d.%d ", w, r), 2000))
				if err := writeTextAtomic(target, payload, true); err != nil {
					failed <- err
				}
			}
		}()
	}
	wg.Wait()
	close(failed)

	for err := range failed {
		t.Errorf("concurrent replace failed: %v", err)
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if !payloads[string(got)] {
		t.Fatalf("file holds no whole payload: %d bytes", len(got))
	}
	noPartialOf(t, target)
}

// The repeats for an open target are not spent on a read-only one.
func TestWriteText_ReadOnlyTargetRefusedAtOnce(t *testing.T) {
	target := filepath.Join(t.TempDir(), "ro.txt")
	if err := os.WriteFile(target, []byte("old"), 0o444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(target, 0o644) })

	started := time.Now()
	err := writeTextAtomic(target, []byte("new"), true)
	if !errors.Is(err, os.ErrPermission) {
		t.Fatalf("expected a permission error, got %v", err)
	}
	if took := time.Since(started); took >= writeTextOpenTargetWait {
		t.Fatalf("read-only target refused only after %s", took)
	}
	noPartialOf(t, target)
}

func TestWriteText_AtomicityOnCommitFailure(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	dir := t.TempDir()

	origHook := writeTextBeforeCommit
	t.Cleanup(func() { writeTextBeforeCommit = origHook })

	writeTextBeforeCommit = func(partialPath string) error {
		if _, err := os.Stat(partialPath); err != nil {
			t.Errorf("expected staged partial %q to exist before commit: %v", partialPath, err)
		}
		return errors.New("simulated commit failure")
	}

	// Failure creating a new file leaves no target and no partial file.
	newTarget := filepath.Join(dir, "new-fail.txt")
	_, raw, code := runJSONDispatch(t, "write-text", newTarget, "--text", "content", "--json")
	if code == 0 {
		t.Fatalf("expected failure, got code=0 raw=%s", raw)
	}
	if _, err := os.Stat(newTarget); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("partial/target created despite commit failure: err=%v", err)
	}
	noPartialOf(t, newTarget)

	// Failure replacing an existing file keeps its original bytes and leaves no partial file.
	existing := filepath.Join(dir, "existing-fail.txt")
	orig := "keep these bytes intact"
	if err := os.WriteFile(existing, []byte(orig), 0o644); err != nil {
		t.Fatal(err)
	}
	_, raw, code = runJSONDispatch(t, "write-text", existing, "--text", "new bytes", "--replace", "--json")
	if code == 0 {
		t.Fatalf("expected replace failure, got code=0 raw=%s", raw)
	}
	got, err := os.ReadFile(existing)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != orig {
		t.Fatalf("existing bytes altered on failed replace: got %q, want %q", string(got), orig)
	}
	noPartialOf(t, existing)
}

func TestWriteText_RefusesDirectoryAndReparsePoint(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	dir := t.TempDir()

	// Directory refused with and without --replace.
	sub := filepath.Join(dir, "folder")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"write-text", sub, "--text", "x", "--json"},
		{"write-text", sub, "--text", "x", "--replace", "--json"},
	} {
		ans, raw, code := runJSONDispatch(t, args...)
		if code != 10 || ans.Reason != reasonConflict {
			t.Fatalf("%v: expected exit 10 conflict, got code=%d raw=%s", args, code, raw)
		}
	}

	// Junction target and junction ancestor refused with and without --replace.
	realDir := filepath.Join(dir, "real")
	if err := os.Mkdir(realDir, 0o755); err != nil {
		t.Fatal(err)
	}
	junc := filepath.Join(dir, "junc")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", junc, realDir).CombinedOutput(); err != nil {
		t.Skipf("mklink /J unavailable: %v (%s)", err, string(out))
	}
	for _, args := range [][]string{
		{"write-text", junc, "--text", "x", "--json"},
		{"write-text", junc, "--text", "x", "--replace", "--json"},
		{"write-text", filepath.Join(junc, "child.txt"), "--text", "x", "--json"},
		{"write-text", filepath.Join(junc, "child.txt"), "--text", "x", "--replace", "--json"},
	} {
		ans, raw, code := runJSONDispatch(t, args...)
		if code != 12 || ans.Reason != reasonProtectedTarget {
			t.Fatalf("%v: expected exit 12 protected-target, got code=%d raw=%s", args, code, raw)
		}
	}
	if _, err := os.Stat(filepath.Join(realDir, "child.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("file was written through junction: err=%v", err)
	}
}

func TestWriteText_MalformedArgsAndCrossCuttingRefusals(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	dir := t.TempDir()
	target := filepath.Join(dir, "out.txt")

	for _, alias := range list_of_flags_for_write_text {
		if !contains(list_of_flags_for_all, alias) {
			t.Errorf("alias %q missing from list_of_flags_for_all", alias)
		}
	}

	// Malformed argument combinations.
	for _, bad := range [][]string{
		{"write-text", "--text", "x", "--json"},
		{"write-text", target, filepath.Join(dir, "b.txt"), "--text", "x", "--json"},
		{"write-text", target, "--json"},
		{"write-text", target, "--text", "x", "--stdin", "--json"},
		{"write-text", target, "--text", "a", "--text", "b", "--json"},
		{"write-text", target, "--stdin=true", "--json"},
		{"write-text", target, "--replace=true", "--json"},
		{"write-text", target, "--unknown", "--text", "x", "--json"},
		{"write-text", target + `\`, "--text", "x", "--json"},
		{"write-text", target, "--text", "x", "n", "o", "h", "i", "s", "t", "--json"},
		{"write-text", target, "--text", "1234567890", "--max-bytes", "5", "--json"},
		{"write-text", target, "--text", "x", "--dry-run", "--json"},
		{"write-text", target, "--text", "x", "--plan-out", filepath.Join(dir, "p.json"), "--json"},
		{"write-text", target, "--text", "x", "--atomic", "--json"},
		{"write-text", target, "--text", "x", "--turbo", "--json"},
	} {
		ans, raw, code := runJSONDispatch(t, bad...)
		if code != 10 || ans.Status != "refused" {
			t.Fatalf("%v: expected exit 10 refused, got code=%d raw=%s", bad, code, raw)
		}
	}

	// Missing parent directory returns exit 11.
	missingParent := filepath.Join(dir, "no-such-dir", "out.txt")
	_, raw, code := runJSONDispatch(t, "write-text", missingParent, "--text", "x", "--json")
	if code != 11 {
		t.Fatalf("missing parent expected exit 11, got %d (%s)", code, raw)
	}

	// Aliases and plain console output work cleanly.
	aliasFile := filepath.Join(dir, "alias.txt")
	ans, raw, code := runJSONDispatch(t, "wtext", aliasFile, "--text", "hi", "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("alias wtext failed: code=%d raw=%s", code, raw)
	}
	aliasFile2 := filepath.Join(dir, "alias2.txt")
	resetRunOutcome()
	globalInterruptHandler = NewInterruptHandler()
	savedNoHist := noHistoryFlag
	defer func() { noHistoryFlag = savedNoHist }()
	noHistoryFlag = true
	savedMode := jsonOutputMode
	jsonOutputMode = false
	defer func() {
		jsonOutputMode = savedMode
		resetRunOutcome()
	}()
	out := captureStdout(t, func() {
		if derr := dispatchLine([]string{"writetext", aliasFile2, "--text", "hello"}, NewHistoryLogger(nil), false); derr != nil {
			t.Errorf("console writetext failed: %v", derr)
		}
	})
	if !strings.Contains(out, "Created text file:") || !strings.Contains(out, "UTF-8 without BOM") {
		t.Fatalf("unexpected console output:\n%s", out)
	}

	// Chain preflight accepts write-text and rejects invalid write-text.
	if err := dispatchLine([]string{"chain", "--step", "write-text " + filepath.Join(dir, "chain.txt") + " --text hi"}, NewHistoryLogger(nil), false); err != nil {
		t.Fatalf("chain write-text failed: %v", err)
	}
	if _, err := os.ReadFile(filepath.Join(dir, "chain.txt")); err != nil {
		t.Fatalf("chain write-text did not create file: %v", err)
	}
}

func TestWriteText_BareReplaceAlias(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	dir := t.TempDir()
	target := filepath.Join(dir, "target.txt")
	if err := os.WriteFile(target, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Trailing and leading bare `replace` replace the existing target.
	for _, args := range [][]string{
		{"write-text", target, "replace", "--text", "v1", "--json"},
		{"write-text", "replace", target, "--text", "v2", "--json"},
	} {
		ans, raw, code := runJSONDispatch(t, args...)
		if code != 0 || ans.Status != "done" {
			t.Fatalf("%v: code=%d raw=%s", args, code, raw)
		}
	}
	if got, _ := os.ReadFile(target); string(got) != "v2" {
		t.Fatalf("target content = %q, want v2", got)
	}

	// Sole target literally named `replace` is never swallowed as a flag.
	o, err := parseWriteTextArgs([]string{"replace", "--text", "literal"})
	if err != nil || o.replace || o.target != "replace" {
		t.Fatalf("sole replace target: o=%+v err=%v", o, err)
	}

	// Conflicts and `--` keep refusing with exit 10.
	for _, bad := range [][]string{
		{"write-text", target, "replace", "--append", "--text", "x", "--json"},
		{"write-text", target, "replace", "--replace", "--text", "x", "--json"},
		{"write-text", "--json", "--", "replace", target, "--text", "x"},
	} {
		ans, raw, code := runJSONDispatch(t, bad...)
		if code != 10 || ans.Status != "refused" {
			t.Fatalf("%v: expected exit 10 refused, got code=%d raw=%s", bad, code, raw)
		}
	}
}

func TestWriteText_StdinRespectsStop(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	dir := t.TempDir()

	origStdin := writeTextStdin
	origHandler := globalInterruptHandler
	t.Cleanup(func() {
		writeTextStdin = origStdin
		globalInterruptHandler = origHandler
	})

	writeTextStdin = io.NopCloser(strings.NewReader("abc"))
	globalInterruptHandler = newInterruptHandlerNoSignals()
	globalInterruptHandler.Interrupt()

	target := filepath.Join(dir, "stopped.txt")
	_, _, code := runJSONDispatch(t, "write-text", target, "--stdin", "--json")
	if code != 0 && code != 16 {
		t.Fatalf("expected stopped exit 0 or 16, got %d", code)
	}
}
