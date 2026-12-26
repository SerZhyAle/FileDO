//go:build windows

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestAppCommandLineTakesSharedSwitchesAnywhere(t *testing.T) {
	for _, c := range []struct{ typed, read []string }{
		{[]string{"--json", "version"}, []string{"version", "--json"}},
		{[]string{"--no-history", "status", "--json"}, []string{"status", "--json"}},
		{[]string{"status", "--json", "--no-history"}, []string{"status", "--json"}},
		{[]string{"nohist", "--json", "version", "nohist"}, []string{"version", "--json"}},
		{[]string{"--json", "copy", "version", "nohist"}, []string{"--json", "copy", "version", "nohist"}}, // no app command
		{[]string{"--json"}, []string{"--json"}},
		{[]string{"--json=no", "version"}, []string{"version", "--json=no"}}, // refused later, by its parser
	} {
		if got := appCommandLine(c.typed); !slices.Equal(got, c.read) {
			t.Errorf("%q is read as %q, want %q", c.typed, got, c.read)
		}
	}
	// The value of an option stays, whatever it looks like.
	m, err := loadAppCmdHeader()
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range m.Commands {
		for _, a := range e.Args {
			if a.Kind == "bool" || !appCmdServedHere(&e, m) {
				continue
			}
			line := append(strings.Fields(e.Name), "--"+a.Name, "nohist")
			if got := appCommandLine(append(line, "nohist")); !slices.Equal(got, line) {
				t.Errorf("%q lost a value: %q", line, got)
			}
			return
		}
	}
}

// One run of the real program: the texts are put together by several layers.
func TestAnswersOfPlainCalls(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "filedo.exe")
	if out, err := exec.Command("go", "build", "-o", exe, ".").CombinedOutput(); err != nil {
		t.Skipf("no build here: %v %s", err, out)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "tiny"), []byte("sixbyt"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		args  []string
		want  string
		count int
	}{
		{[]string{dir, "info", "short"}, "folders\nResult: info", 1},
		{[]string{filepath.Join(dir, "tiny"), "info", "short"}, "\nResult: info", 1},
		{[]string{"wait", "1s"}, "Error: wait requires", 1},
		{[]string{"undo", "999999999"}, `Run "filedo undo"`, 1},
		{[]string{"undo", "999999999"}, "path spelling", 0},
		{[]string{"cd", dir}, "Left out as smaller than 16 bytes: 1", 1},
		{[]string{"version", "--turbo", "--json"}, `"exitCode":10`, 1},
		{[]string{filepath.Join(dir, "gone", "x"), "info"}, "Error: ", 1},
		{[]string{"list", dir, "--bad"}, `Error: unknown option "--bad" for list`, 1},
		{[]string{dir, "fill", "--bad"}, `Error: unknown option "--bad" for fill`, 1},
		{[]string{dir, "speed", "--bad"}, `Error: unknown option "--bad" for speed`, 1},
		{[]string{dir, "test", "--bad"}, `Error: unknown option "--bad" for test`, 1},
		{[]string{"query", "processes", "--bad"}, `Error: unknown option "--bad" for query processes`, 1},
		{[]string{"status", "--bad"}, `Error: unknown option "--bad" for status`, 1},
		{[]string{dir, "fill", "-5"}, "must be positive", 1},
		{[]string{"list", dir, "--Events"}, "--events needs a file", 1},
		{[]string{"backup", "verify", "--bad"}, `Run "filedo help backup verify"`, 1},
		{[]string{"speed"}, "filedo <target> speed (", 1},
		{[]string{"help", "speed"}, "Unknown command", 0},
		{[]string{"speed", dir}, "speed goes after its target: filedo ", 1},
		{[]string{dir, "compare", dir}, "(filedo help compare)", 1},
		{[]string{dir, "compare", dir}, "filedo help info", 0},
	} {
		cmd := exec.Command(exe, append([]string{"--no-history"}, c.args...)...)
		cmd.Env = append(os.Environ(), "FILEDO_STATE_DIR="+filepath.Join(dir, "state"))
		out, _ := cmd.CombinedOutput() // the exit code is another test's matter
		if got := strings.Count(strings.ReplaceAll(string(out), "\r\n", "\n"), c.want); got != c.count {
			t.Errorf("%q: %q found %d times, want %d in\n%s", c.args, c.want, got, c.count, out)
		}
	}
}

// FILEDO-1272: a mistyped option is never taken for a path, and check never leaves a word out silently.
func TestATypoIsNotAPath(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "src", "k.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) (string, int) {
		cmd := exec.Command(filedoExe, args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "FILEDO_STATE_DIR="+filepath.Join(dir, "state"))
		out, _ := cmd.CombinedOutput()
		return string(out), cmd.ProcessState.ExitCode()
	}
	for _, line := range []string{
		"copy src --overwrite", "fastcopy src --overwrite", "synccopy src --overwrite", "balanced src --overwrite",
		"maxcopy src --overwrite", "smartcopy src --overwrite", "safecopy src --overwrite",
	} {
		out, code := run(strings.Fields(line)...)
		if _, err := os.Stat(filepath.Join(dir, "--overwrite")); code != 10 || err == nil || !strings.Contains(out, `unknown option "--overwrite"`) {
			t.Fatalf("%s: exit %d, %s", line, code, out)
		}
	}
	// A folder that has such a name already, or one spelled as a path, is still a target.
	if out, code := run("copy", "src", `.\--kept`); code != 0 {
		t.Errorf(`copy to .\--kept: exit %d, %s`, code, out)
	}
	if out, code := run("copy", "src", "--kept", "--replace"); code != 0 {
		t.Errorf("copy to the existing --kept: exit %d, %s", code, out)
	}
	if out, code := run("check", "src", "other"); code != 10 || !strings.Contains(out, `"other" is not an option of it`) {
		t.Errorf("check of two folders: exit %d, %s", code, out)
	}
	for _, line := range []string{"check src nohist", "check src deep", "check src --mode deep"} {
		if out, code := run(strings.Fields(line)...); code != 0 {
			t.Errorf("%s: exit %d, %s", line, code, out)
		}
	}
	if out, code := run("src/k.txt", "secure", "--typo"); code != 0 || !strings.Contains(out, "Warning: the last word is not an option") {
		t.Errorf("secure with a password like an option: exit %d, %s", code, out)
	}
}
