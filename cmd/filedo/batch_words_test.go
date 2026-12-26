package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestBatch_CodePageLinesAreRefused: a name in a Windows code page cannot be
// read, so its line does not run; comments and plain lines of the same list do
// (FILEDO-1391).
func TestBatch_CodePageLinesAreRefused(t *testing.T) {
	t.Setenv("FILEDO_STATE_DIR", t.TempDir())
	dir := t.TempDir()
	list, good := filepath.Join(dir, "a.lst"), filepath.Join(dir, "good")
	raw := "# \xef\xf0\xe8\xec\xe5\xf0\r\nmkdir " + good + "\r\nmkdir " + filepath.Join(dir, "x") + "\xb8\r\n"
	if err := os.WriteFile(list, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	_, out, code := runJSONDispatch(t, "from", list, "--json")
	left, _ := os.ReadDir(dir)
	if code != 10 || !strings.Contains(out, "not UTF-8") || len(left) != 2 || !planExists(good) {
		t.Fatalf("from: code=%d, %d entries: %s", code, len(left), out)
	}
	if _, out, code = runJSONDispatch(t, "chain", "--file", list, "--json"); code != 10 || !strings.Contains(out, "not UTF-8") {
		t.Errorf("chain: code=%d: %s", code, out)
	}
	if _, out, code = runJSONDispatch(t, "from", dir, "--json"); code != 10 || !strings.Contains(out, "is a folder") {
		t.Errorf("from a folder: code=%d: %s", code, out)
	}
}

func TestUsageError_SaysTheReasonOnly(t *testing.T) {
	err := usagef("no %s", "password")
	if err.Error() != "no password" || !errors.Is(err, errFdsecUsage) || failureExitCode(err) != 10 {
		t.Errorf("%q, class %d", err, failureExitCode(err))
	}
}

func TestSwallowedQuoteHint(t *testing.T) {
	for arg, want := range map[string]bool{
		`C:\some dir" D:\to`:   true,
		`\\srv\a b" --json`:    true,
		`C:\some dir`:          false,
		`{"a": "b"}`:           false,
		`p:he"llo`:             false,
		`C:\a.txt: say "hi"`:   false,
		`print("C:\some dir")`: false,
	} {
		if got := swallowedQuoteHint([]string{"copy", arg}) != ""; got != want {
			t.Errorf("%s: %v, want %v", arg, got, want)
		}
	}
	// The word of a password is never repeated, also when it looks like a path.
	if got := swallowedQuoteHint([]string{"secure", `C:\a.txt`, `p:\he"llo`}); got != "" {
		t.Errorf("the hint repeats a password: %s", got)
	}
}
