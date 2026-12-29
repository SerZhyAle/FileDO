package main

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// avCmdFake swaps the Defender side and the choice of targets of the antivirus verbs; nothing here
// reaches Defender, the registry or the installation.
func avCmdFake(t *testing.T, run func(string) (string, error), elevated bool, targets func() (avTargets, error)) {
	t.Helper()
	savedEngine, savedTargets := avCmdEngine, avCmdTargets
	avCmdEngine = func() avEngine { return avEngine{run: run, elevated: func() bool { return elevated }} }
	avCmdTargets = targets
	t.Cleanup(func() { avCmdEngine, avCmdTargets = savedEngine, savedTargets })
}

func avCmdCall(t *testing.T, line ...string) (appCmdResponse, int) {
	t.Helper()
	h := newAppCmdHarness(t, testPipePath(t))
	e, rest := appCommandOf(line)
	if e == nil {
		t.Fatalf("%v is not an app command", line)
	}
	code := appCommandMain(e, append(rest, "--json"))
	var resp appCmdResponse
	if err := json.Unmarshal(h.out.Bytes(), &resp); err != nil {
		t.Fatalf("%v: answer %q: %v", line, h.out.String(), err)
	}
	if h.launched != 0 {
		t.Fatalf("%v started the window program", line)
	}
	return resp, code
}

func TestAvCmdRefusalsTouchNothing(t *testing.T) {
	run := func(script string) (string, error) { t.Fatalf("PowerShell was run: %s", script); return "", nil }
	targets := func() (avTargets, error) { t.Fatal("the installation was read"); return avTargets{}, nil }
	for _, c := range []struct {
		line     []string
		elevated bool
		code     int
		reason   string
		says     string
	}{
		{[]string{"antivirus", "add"}, true, 10, reasonBadArgument, "--yes"},
		{[]string{"antivirus", "add", "--yes=false"}, true, 10, reasonBadArgument, "--yes"},
		{[]string{"antivirus", "add"}, false, 10, reasonBadArgument, "--yes"},
		{[]string{"antivirus", "add", "--yes"}, false, 12, reasonNeedsPerson, "run it as administrator"},
		{[]string{"antivirus", "remove"}, false, 12, reasonNeedsPerson, "run it as administrator"},
		{[]string{"antivirus", "remove", "--yes"}, true, 10, reasonBadArgument, "--yes"},
		{[]string{"antivirus", "add", "--yes", `--path=C:\`}, true, 10, reasonBadArgument, "--path"},
		{[]string{"antivirus", "status", `C:\`}, true, 10, reasonBadArgument, "takes no value"},
	} {
		avCmdFake(t, run, c.elevated, targets)
		resp, code := avCmdCall(t, c.line...)
		if code != c.code || resp.ExitCode != c.code || resp.Status != "refused" || resp.Reason != c.reason ||
			!strings.Contains(resp.Message, c.says) || resp.Data != nil {
			t.Errorf("%v (elevated %v): %d %+v", c.line, c.elevated, code, resp)
		}
	}
}

func TestAvCmdAnswers(t *testing.T) {
	want := avTargets{Paths: []string{`C:\P\FileDO`}, Processes: []string{`C:\P\FileDO\filedo.exe`}}
	targets := func() (avTargets, error) { return want, nil }
	both := []string{`path|C:\P\FileDO`, `process|C:\P\FileDO\filedo.exe`}
	for _, c := range []struct {
		name     string
		line     []string
		fake     avFakeDefender
		elevated bool
		code     int
		status   string
		reason   string
		state    avState
	}{
		{"excluded", []string{"antivirus", "status"}, avFakeDefender{listed: both}, true, 0, "done", "", avExcluded},
		{"partial", []string{"antivirus", "status"}, avFakeDefender{listed: both[:1]}, true, 0, "done", "", avPartial},
		{"not excluded", []string{"antivirus", "status"}, avFakeDefender{}, true, 0, "done", "", avNotExcluded},
		{"no administrator", []string{"antivirus", "status"}, avFakeDefender{listed: both}, false, 0, "done", "", avUnknown},
		{"added", []string{"antivirus", "add", "--yes"}, avFakeDefender{listed: both}, true, 0, "done", "", avExcluded},
		{"removed", []string{"antivirus", "remove"}, avFakeDefender{}, true, 0, "done", "", avNotExcluded},
		{"add ignored", []string{"antivirus", "add", "--yes"}, avFakeDefender{listed: both[:1]}, true, 1, "failed", "verify-mismatch", avPartial},
		{"remove ignored", []string{"antivirus", "remove"}, avFakeDefender{listed: both}, true, 1, "failed", "verify-mismatch", avExcluded},
		{"inactive status", []string{"antivirus", "status"}, avFakeDefender{inactive: true}, false, 11, "failed", "target-missing", avUnknown},
		{"inactive add", []string{"antivirus", "add", "--yes"}, avFakeDefender{inactive: true}, true, 11, "failed", "target-missing", avUnknown},
		{"inactive remove", []string{"antivirus", "remove"}, avFakeDefender{inactive: true}, true, 11, "failed", "target-missing", avUnknown},
	} {
		fake := c.fake
		avCmdFake(t, fake.run, c.elevated, targets)
		resp, code := avCmdCall(t, c.line...)
		data := map[string]interface{}{"state": string(c.state),
			"paths": []interface{}{want.Paths[0]}, "processes": []interface{}{want.Processes[0]}}
		if code != c.code || resp.Status != c.status || resp.Reason != c.reason || !reflect.DeepEqual(resp.Data, data) {
			t.Errorf("%s: %d %+v", c.name, code, resp)
		}
	}
}

// The three verbs are answered by the process that received them and declare the risks of section 22;
// none is offered through REMOTE-CONTROL.
func TestAvCmdManifest(t *testing.T) {
	var m struct {
		Commands []map[string]interface{} `json:"commands"`
	}
	if err := json.Unmarshal(appCmdManifestBytes(), &m); err != nil {
		t.Fatal(err)
	}
	risks := map[string]string{avStatusVerb: "safe", avAddVerb: "writes-user-data", avRemoveVerb: "writes-user-data"}
	found := 0
	for _, c := range m.Commands {
		name, _ := c["name"].(string)
		risk, ok := risks[name]
		if !ok {
			continue
		}
		found++
		if _, remote := c["remote"]; remote || c["risk"] != risk || c["forward"] != "never" || c["coldStart"] != "oneshot" {
			t.Errorf("%s: %v", name, c)
		}
	}
	if found != len(risks) {
		t.Errorf("found %d of %d antivirus verbs", found, len(risks))
	}
}
