//go:build windows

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

func TestCollectFiledoCopies(t *testing.T) {
	versions := map[string]string{
		`C:\old\filedo.exe`:          "2612071149",
		`C:\new\filedo.exe`:          "2612231326",
		`C:\host\filedo\filedo.exe`:  "2612241000",
		`C:\plain\filedo\filedo.exe`: "",
	}
	probe := copyProbe{
		exists: func(p string) bool {
			if p == `C:\host\filedo\filedo.carried` {
				return true
			}
			_, ok := versions[p]
			return ok
		},
		version: func(p string) string { return versions[p] },
		same:    func(a, b string) bool { return strings.EqualFold(a, b) },
	}
	copies := collectFiledoCopies([]copyCandidate{
		{path: `C:\missing\filedo.exe`, onPath: true},
		{path: `C:\old\filedo.exe`, onPath: true},
		{path: `C:\new\filedo.exe`, onPath: true},
		{path: `C:\OLD\filedo.exe`, host: "FileDO"},
		{path: `C:\host\filedo\filedo.exe`, host: "Some.Host"},
		{path: `C:\plain\filedo\filedo.exe`},
	}, `C:\new\filedo.exe`, probe)

	if len(copies) != 4 {
		t.Fatalf("got %d copies: %+v", len(copies), copies)
	}
	if !copies[0].Default || copies[0].Host != "" || !copies[0].Older || copies[1].Default || !copies[1].Self || copies[1].Older {
		t.Errorf("default and self: %+v", copies[:2])
	}
	if !copies[2].Carried {
		t.Errorf("carried copy not marked: %+v", copies[2])
	}
	if newest := newestCopy(copies); newest == nil || newest.Path != `C:\new\filedo.exe` {
		t.Errorf("a carried copy must not be offered as the newest: %+v", newest)
	}
	text := copiesText(copies)
	for _, want := range []string{
		"* 2612071149  C:\\old\\filedo.exe  [starts by default, older]",
		"inside Some.Host",
		"unknown",
		"Warning: the copy started by default is older than C:\\new\\filedo.exe (2612231326).",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in:\n%s", want, text)
		}
	}
}

func TestStampFromVersionWords(t *testing.T) {
	if got := stampFromVersionWords(26<<16|12, 22<<16|631); got != "2612220631" {
		t.Errorf("got %q", got)
	}
	if got := stampFromVersionWords(0, 0); got != "" {
		t.Errorf("no resource gave %q", got)
	}
}

func TestFileStampVersionOfFileWithoutStamp(t *testing.T) {
	// Not the test binary: the release build gives that one a version resource.
	plain := filepath.Join(t.TempDir(), "plain.exe")
	if err := os.WriteFile(plain, []byte("MZ, and nothing else"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := fileStampVersion(plain); got != "" {
		t.Errorf("a file without a stamp gave %q", got)
	}
}

func TestCopiesMain_SharedOptions(t *testing.T) {
	runProbe := func(args ...string) (string, int) {
		t.Helper()
		var out bytes.Buffer
		oldOut, oldErr := appCmdOut, appCmdErr
		appCmdOut, appCmdErr = io.Writer(&out), io.Discard
		defer func() { appCmdOut, appCmdErr = oldOut, oldErr }()
		code, handled := probeVerbMain(args)
		if !handled {
			t.Fatalf("%v was not handled", args)
		}
		return out.String(), code
	}

	out, code := runProbe("--json", "copies")
	if code != 0 || !strings.Contains(out, `"copies":[`) || !json.Valid([]byte(out)) {
		t.Errorf("--json copies: exit %d, %q", code, out)
	}
	for _, args := range [][]string{
		{"--json=false", "copies"},
		{"--json", "copies", "--json=false"},
	} {
		out, code = runProbe(args...)
		if code != 0 || strings.HasPrefix(strings.TrimSpace(out), "{") {
			t.Errorf("%v: expected plain text, got exit %d, %q", args, code, out)
		}
	}
	for _, args := range [][]string{
		{"--no-history", "copies", "--json"},
		{"--quiet", "--no-history", "copies", "--json"},
		{"copies", "--no-history", "--json"},
	} {
		out, code = runProbe(args...)
		if code != 0 || !strings.Contains(out, `"copies":[`) || !json.Valid([]byte(out)) {
			t.Errorf("%v: exit %d, %q", args, code, out)
		}
	}
	dir := t.TempDir()
	ev := filepath.Join(dir, "ev.jsonl")
	for _, args := range [][]string{
		{"--no-history", "--events", ev, "copies", "--json"},
		{"copies", "--events", ev, "--json"},
	} {
		out, code = runProbe(args...)
		var resp appCmdResponse
		if err := json.Unmarshal([]byte(out), &resp); err != nil || code != 10 || resp.Reason != reasonBadArgument ||
			!strings.Contains(resp.Message, "event stream") || !strings.Contains(resp.Message, "--events") {
			t.Errorf("%v: exit %d, err %v, %q", args, code, err, out)
		}
	}
	out, code = runProbe("--json=maybe", "copies")
	var resp appCmdResponse
	if err := json.Unmarshal([]byte(out), &resp); err != nil || code != 10 || resp.Reason != reasonBadArgument {
		t.Errorf("--json=maybe copies: exit %d, err %v, %q", code, err, out)
	}

	// End-to-end CLI subprocess checks.
	runCLI := func(args ...string) (string, int) {
		cmd := exec.Command(filedoExe, args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), statedir.EnvOverride+"="+filepath.Join(dir, "state"))
		b, _ := cmd.CombinedOutput()
		return string(b), cmd.ProcessState.ExitCode()
	}
	if out, code := runCLI("--json", "copies"); code != 0 || !strings.Contains(out, `"copies":[`) || !json.Valid([]byte(out)) {
		t.Errorf("CLI --json copies: exit %d, %q", code, out)
	}
	if out, code := runCLI("--no-history", "--events", ev, "copies", "--json"); code != 10 || !strings.Contains(out, "event stream") {
		t.Errorf("CLI --events copies --json: exit %d, %q", code, out)
	}
	if out, code := runCLI("--stop-file", filepath.Join(dir, "stop.txt"), "copies", "--json"); code != 10 ||
		!strings.Contains(out, "run options") || strings.Contains(out, "Unknown command") {
		t.Errorf("CLI --stop-file copies: exit %d, %q", code, out)
	}
}
