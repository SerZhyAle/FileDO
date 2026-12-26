package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// FILEDO-1270: the common --quiet, and text without console decoration in a file or a pipe.

func TestUndecorated(t *testing.T) {
	for in, want := range map[string]string{
		"\n🚀 Executing %s\n":             "\nExecuting %s\n",
		"⚠️  WARNING: x":                 "WARNING: x",
		"✓ Volume locked":                "Volume locked",
		"  Fast (SSD → HDD)":             "  Fast (SSD → HDD)",
		"Copying while the tree is ..\n": "Copying while the tree is ..\n",
	} {
		if got := undecorated(in); got != want {
			t.Errorf("undecorated(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestProgressAndNotesFollowThePolicy(t *testing.T) {
	oldQuiet, oldConsole := quietMode, stdoutIsConsole
	defer func() { quietMode, stdoutIsConsole = oldQuiet, oldConsole }()
	for _, c := range []struct {
		quiet, console bool
		want           string
	}{
		{false, true, "\r50%🔍 how\n"},
		{false, false, "how\n"},
		{true, true, ""},
		{true, false, ""},
	} {
		quietMode, stdoutIsConsole = c.quiet, func() bool { return c.console }
		got := captureStdout(t, func() {
			progressf("\r%d%%", 50)
			notef("🔍 how\n")
		})
		if got != c.want {
			t.Errorf("quiet=%v console=%v printed %q, want %q", c.quiet, c.console, got, c.want)
		}
	}
}

func TestQuietIsTheGlobalSwitchOnlyWhereItIsOne(t *testing.T) {
	oldQuiet := quietMode
	defer func() { quietMode = oldQuiet }()
	for _, c := range []struct {
		line  string
		quiet bool
		left  string
	}{
		{"hash f --quiet", true, "hash f"},
		{"--quiet hash f", true, "hash f"},
		{"hash check --quiet", true, "hash check"},
		{"info f --hash --quiet", true, "info f --hash"},
		{"hash f -- --quiet", false, "hash f -- --quiet"},
		{"find-text f --pattern --quiet", false, "find-text f --pattern --quiet"},
		// check had this switch first, and it keeps its meaning.
		{"check D: --quiet", false, "check D: --quiet"},
		{"nohist check D: --quiet", false, "nohist check D: --quiet"},
		{"D: check --quiet", false, "D: check --quiet"},
	} {
		quietMode = false
		left, _, _, _, _, _, _ := extractGlobalFlags(append([]string{"filedo"}, strings.Fields(c.line)...))
		if quietMode != c.quiet || !slices.Equal(left[1:], strings.Fields(c.left)) {
			t.Errorf("%q: quiet=%v left=%q", c.line, quietMode, left[1:])
		}
	}
}

func TestQuietAndRedirectedOutputOfTheProgram(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := range 3 {
		if err := os.WriteFile(filepath.Join(src, fmt.Sprintf("f%d.txt", i)), []byte("hello\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run := func(args ...string) (string, string, int) {
		cmd := exec.Command(filedoExe, args...)
		cmd.Env = append(os.Environ(), "FILEDO_STATE_DIR="+filepath.Join(dir, "state"))
		var out, errOut strings.Builder
		cmd.Stdout, cmd.Stderr = &out, &errOut
		_ = cmd.Run()
		return out.String(), errOut.String(), cmd.ProcessState.ExitCode()
	}
	out, errOut, code := run("hash", filepath.Join(src, "f0.txt"), "--quiet")
	if want := "5891b5b522d5df086d0ff0b110fbd9d21bb4fc7163af34d08286a2e846f6be03  f0.txt\n"; out != want || errOut != "" || code != 0 {
		t.Errorf("hash --quiet: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	out, errOut, code = run("hash", filepath.Join(dir, "missing"), "--quiet")
	if out != "" || !strings.Contains(errOut, "Error: ") || code != 11 {
		t.Errorf("hash of a missing file --quiet: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	// A failed run ends as a good one does, and both name the typed word (FILEDO-0968 T1, T2).
	out, _, code = run("copy", filepath.Join(dir, "missing"), filepath.Join(dir, "none"))
	if code != 11 || !strings.Contains(out, "Result: copy | Not proven (exit 11") || strings.Count(out, "Finish:") != 1 {
		t.Errorf("failed copy: exit %d, stdout %q", code, out)
	}
	out, _, code = run("copy", src, filepath.Join(dir, "one"))
	if code != 0 || !strings.Contains(out, "Result: copy | Done (exit 0)") || strings.Count(out, "Finish:") != 1 || strings.Contains(out, "\r") || undecoratedLines(out) != out {
		t.Errorf("redirected copy: exit %d, stdout %q", code, out)
	}
	// The last line says how long it took and under which names the run is found again (FILEDO-0968 A8).
	if !regexp.MustCompile(`Result: copy \| Done \(exit 0\) \| [^|\n]+ \| undo run \d+\r?\n`).MatchString(out) {
		t.Errorf("copy: no duration or undo run in the result line of %q", out)
	}
	out, _, _ = run("list", src, "--run-id", "seen-1", "--events", filepath.Join(dir, "events.jsonl"))
	if !regexp.MustCompile(`Result: list \| Done \(exit 0\) \| [^|\n]+ \| job seen-1\r?\n`).MatchString(out) {
		t.Errorf("list with events: no job id in the result line of %q", out)
	}
	out, _, _ = run("job", "list")
	if !regexp.MustCompile(`seen-1 \(\w+\) started \d{4}-\d\d-\d\d \d\d:\d\d:\d\d Done`).MatchString(out) {
		t.Errorf("job list: %q", out)
	}
	for flag, reports := range map[string]int{"--no-report": 0, "--by-hash": 1} {
		cwd := t.TempDir()
		cmd := exec.Command(filedoExe, "compare", src, filepath.Join(dir, "one"), flag)
		cmd.Dir, cmd.Env = cwd, append(os.Environ(), "FILEDO_STATE_DIR="+filepath.Join(dir, "state"))
		text, err := cmd.CombinedOutput()
		if left, _ := filepath.Glob(filepath.Join(cwd, "compare_report_*")); err != nil || len(left) != reports {
			t.Errorf("compare %s: %v, report files %q\n%s", flag, err, left, text)
		}
	}
	// The place of a failure in a list is told on the same stream as the results (FILEDO-0968 A7).
	out, _, code = run("chain", "hash "+filepath.Join(src, "f0.txt"), "list "+filepath.Join(dir, "missing"), "list "+src)
	if code != 11 || !strings.Contains(out, "Step 2 failed (exit 11, reason: target-missing)") || !strings.Contains(out, "Stopped on error at step 2: 1 remaining step(s) not run.") {
		t.Errorf("chain: exit %d, stdout %q", code, out)
	}
	out, _, code = run("copy", src, filepath.Join(dir, "two"), "--quiet")
	if code != 0 || !strings.Contains(out, "3 copied") || strings.Contains(out, "strategy") || strings.Contains(out, "Result:") ||
		strings.Contains(out, "Finish:") || strings.Contains(out, "Author:") {
		t.Errorf("copy --quiet: exit %d, stdout %q", code, out)
	}
}

func TestShortDurationsAreNotZero(t *testing.T) {
	for d, want := range map[time.Duration]string{
		0: "0s", 900 * time.Millisecond: "900 ms", 1200 * time.Millisecond: "1s", 61 * time.Second: "1:01",
	} {
		if got := formatDurationDetailed(d); got != want {
			t.Errorf("%v = %q, want %q", d, got, want)
		}
	}
}

func undecoratedLines(text string) string {
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		lines[i] = undecorated(l)
	}
	return strings.Join(lines, "\n")
}
