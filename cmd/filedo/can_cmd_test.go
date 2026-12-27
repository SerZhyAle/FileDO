package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"filedo/statedir"
)

func canCatalog(t *testing.T) *helpCatalog {
	t.Helper()
	cat, err := loadHelpCatalog()
	if err != nil {
		t.Fatal(err)
	}
	return cat
}

func TestCanAsk_Answers(t *testing.T) {
	cat := canCatalog(t)
	cases := []struct {
		line      string
		supported bool
		want      string
	}{
		{"copy --keep-tree", true, "yes - copy takes --keep-tree"},
		{"cp --keep-tree", true, "yes - copy takes"},
		{`copy D:\a E:\b --exclude-dir node_modules --json`, true, "yes - copy takes --exclude-dir --json"},
		{"copy replace --turbo --events run.jsonl", true, "yes - copy takes"},
		{"copy", true, "yes - copy is a command"},
		{"query past processes --last 1h", true, "yes - query past takes --last"},
		{"copy --keep-treee", false, "copy has no --keep-treee (nearest: --keep-tree)"},
		{"list --sort=date", false, "one of: name, size, mtime"},
		{"list --sort date", false, "one of: name, size, mtime"},
		{"cpy --keep-tree", false, `no command "cpy" (nearest: copy)`},
		{"cpoy", false, "(nearest: copy)"},
		{`D: speed`, true, "yes - speed is a command"},
		{`folder E:\data info`, true, "yes - info is a command"},
		{"job", false, `"job" needs a second word: list`},
		{"fetch check --fingerprint", true, "yes - fetch check takes --fingerprint"},
	}
	for _, c := range cases {
		res := canAsk(cat, strings.Fields(c.line))
		if res.Supported != c.supported || !strings.Contains(res.Message, c.want) {
			t.Errorf("can %s: supported=%v %q, want supported=%v containing %q", c.line, res.Supported, res.Message, c.supported, c.want)
		}
		if strings.Contains(res.Message, "\n") {
			t.Errorf("can %s: the answer is more than one line: %q", c.line, res.Message)
		}
	}
}

// Every option the database declares for a command is answered yes.
func TestCanAsk_EveryDeclaredOptionIsSupported(t *testing.T) {
	cat := canCatalog(t)
	for _, cmd := range cat.Commands {
		_, options := canShortHelp(cat, &cmd)
		for _, o := range options {
			word, _, _ := strings.Cut(o, " ")
			if strings.ContainsAny(word, "<|") {
				continue
			}
			res := canAsk(cat, append(strings.Fields(cmd.Name), word))
			if !res.Supported {
				t.Errorf("can %s %s: %q", cmd.Name, word, res.Message)
			}
		}
	}
}

func TestCanDistance(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want int
	}{{"copy", "copy", 0}, {"cpoy", "copy", 1}, {"cpy", "copy", 1}, {"", "ab", 2}, {"abcd", "abxx", 2}} {
		if got := canDistance(c.a, c.b); got != c.want {
			t.Errorf("canDistance(%q, %q) = %d, want %d", c.a, c.b, got, c.want)
		}
	}
}

func runCanForTest(t *testing.T, args ...string) (string, int) {
	t.Helper()
	var out bytes.Buffer
	oldOut, oldErr, oldVersion := appCmdOut, appCmdErr, version
	appCmdOut, appCmdErr, version = io.Writer(&out), io.Discard, "dev"
	defer func() { appCmdOut, appCmdErr, version = oldOut, oldErr, oldVersion }()
	code, handled := probeVerbMain(args)
	if !handled {
		t.Fatalf("%v was not handled", args)
	}
	return out.String(), code
}

func TestCanMain_ExitCodesAndShortHelp(t *testing.T) {
	if out, code := runCanForTest(t, "can", "copy", "--keep-tree"); code != 0 || out != "yes - copy takes --keep-tree\n" {
		t.Errorf("yes: exit %d, %q", code, out)
	}
	if out, code := runCanForTest(t, "can", "copy", "--nope"); code != 1 || !strings.HasPrefix(out, "no - ") || strings.Count(out, "\n") != 1 {
		t.Errorf("no: exit %d, %q", code, out)
	}
	if _, code := runCanForTest(t, "can"); code != 10 {
		t.Errorf("can alone: exit %d, want 10", code)
	}
	out, code := runCanForTest(t, "can", "copy", "--help")
	if code != 0 || !strings.HasPrefix(out, "filedo copy ") || !strings.Contains(out, "\n  --keep-tree\n") {
		t.Errorf("short help: exit %d, %q", code, out)
	}
	out, code = runCanForTest(t, "can", "copy", "--nope", "--json")
	var resp appCmdResponse
	if err := json.Unmarshal([]byte(out), &resp); err != nil || code != 1 || resp.Reason != reasonNoOption || resp.Data["supported"] != false {
		t.Errorf("json no: exit %d, err %v, %q", code, err, out)
	}
	if out, code = runCanForTest(t, "can", "--json", "copy"); code != 0 || !strings.Contains(out, `"supported":true`) {
		t.Errorf("leading --json: exit %d, %q", code, out)
	}
	if _, handled := probeVerbMain([]string{"copy", "can"}); handled {
		t.Error("`copy can` was taken for the question")
	}
}

func TestProbeVerbMain_LeadingSharedOptions(t *testing.T) {
	dir := t.TempDir()
	ev := filepath.Join(dir, "ev.jsonl")

	// In-process checks via probeVerbMain.
	out, code := runCanForTest(t, "--no-history", "can", "copy", "--keep-tree", "--json")
	if code != 0 || !strings.Contains(out, `"supported":true`) {
		t.Errorf("--no-history can --json: exit %d, %q", code, out)
	}
	out, code = runCanForTest(t, "--quiet", "--no-history", "can", "copy", "--keep-tree")
	if code != 0 || out != "yes - copy takes --keep-tree\n" {
		t.Errorf("--quiet --no-history can: exit %d, %q", code, out)
	}
	for _, flag := range []string{"--json", "--json=true"} {
		out, code = runCanForTest(t, flag, "can", "copy", "--keep-tree")
		if code != 0 || !strings.Contains(out, `"supported":true`) {
			t.Errorf("%s can: exit %d, %q", flag, code, out)
		}
	}
	out, code = runCanForTest(t, "--json=false", "can", "copy", "--keep-tree")
	if code != 0 || out != "yes - copy takes --keep-tree\n" {
		t.Errorf("--json=false can: exit %d, %q", code, out)
	}
	out, code = runCanForTest(t, "--json=maybe", "can", "copy")
	var resp appCmdResponse
	if err := json.Unmarshal([]byte(out), &resp); err != nil || code != 10 || resp.Reason != reasonBadArgument {
		t.Errorf("--json=maybe can: exit %d, err %v, %q", code, err, out)
	}
	out, code = runCanForTest(t, "--no-history", "--events", ev, "can", "copy", "--keep-tree", "--json")
	resp = appCmdResponse{}
	if err := json.Unmarshal([]byte(out), &resp); err != nil || code != 10 || resp.Reason != reasonBadArgument ||
		!strings.Contains(resp.Message, "event stream") || !strings.Contains(resp.Message, "--events") {
		t.Errorf("--events can --json: exit %d, err %v, %q", code, err, out)
	}
	if _, err := os.Stat(ev); err == nil {
		t.Errorf("events file %s should not have been created", ev)
	}
	out, code = runCanForTest(t, "can", "copy", "--events", "run.jsonl")
	if code != 0 || out != "yes - copy takes --events\n" {
		t.Errorf("can copy --events: exit %d, %q", code, out)
	}

	// End-to-end subprocess checks against filedoExe.
	runCLI := func(args ...string) (string, int) {
		cmd := exec.Command(filedoExe, args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), statedir.EnvOverride+"="+filepath.Join(dir, "state"))
		b, _ := cmd.CombinedOutput()
		return string(b), cmd.ProcessState.ExitCode()
	}
	if out, code := runCLI("--no-history", "can", "copy", "--keep-tree", "--json"); code != 0 || !strings.Contains(out, `"supported":true`) {
		t.Errorf("CLI --no-history can --json: exit %d, %q", code, out)
	}
	if out, code := runCLI("--no-history", "--events", ev, "can", "copy", "--keep-tree", "--json"); code != 10 || !strings.Contains(out, "event stream") {
		t.Errorf("CLI --events can --json: exit %d, %q", code, out)
	}
	if _, err := os.Stat(ev); err == nil {
		t.Errorf("CLI events file %s should not have been created", ev)
	}
	if out, code := runCLI("--stop-file", filepath.Join(dir, "stop.txt"), "can", "copy", "--keep-tree", "--json"); code != 10 ||
		!strings.Contains(out, "run options") || strings.Contains(out, "does not exist") {
		t.Errorf("CLI --stop-file can: exit %d, %q", code, out)
	}
}
