package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// FILEDO-0415: run cards, the run id / link / origin of history lines, the
// history length setting, interrupted lines, `job list` from the cards and
// `job stop --id`.

const runCardTestSecret = "Hunter2Secret"

func isolateRunCards(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("FILEDO_STATE_DIR", dir)
	t.Setenv("FILEDO_RUN_ID", "")
	t.Setenv("FILEDO_ORIGIN", "")
	t.Setenv("FILEDO_HISTORY_LIMIT", "")
	saved, savedNoHist := runIdentity, noHistoryFlag
	runIdentity = runIdentityState{}
	noHistoryFlag = false
	t.Cleanup(func() { runIdentity, noHistoryFlag = saved, savedNoHist })
	return dir
}

func readTestHistory(t *testing.T) []HistoryEntry {
	t.Helper()
	p, err := historyFilePath()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return nil
	}
	var h []HistoryEntry
	if err := json.Unmarshal(data, &h); err != nil {
		t.Fatalf("history.json: %v", err)
	}
	return h
}

// writeTestCard puts a running card on disk for a process id.
func writeTestCard(t *testing.T, id string, pid int, pidStart int64) string {
	t.Helper()
	dir, err := runCardsDir()
	if err != nil {
		t.Fatal(err)
	}
	c := &runCard{SchemaVersion: runCardSchemaVersion, RunID: id, Verb: "copy", State: runCardStateRunning,
		StartedAt: time.Now().Add(-time.Minute).Format(time.RFC3339), PID: pid, PIDStart: pidStart,
		EventsPath: filepath.Join(dir, id+".events.jsonl"), StopPath: filepath.Join(dir, id+".stop"), OwnStopFile: true,
		Disk: "D:", Origin: "schedule", Args: []string{"copy", "D:\\a", "E:\\b"}}
	p := filepath.Join(dir, id+".json")
	if err := writeRunCard(p, c); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestRunCards_CardAppearsAndIsFinished(t *testing.T) {
	dir := isolateRunCards(t)
	args, err := extractRunIdentityFlags([]string{"filedo", "--run-id", "job-1", "--origin=owner", "copy", "D:\\a", "p:" + runCardTestSecret})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(args, " ") != "filedo copy D:\\a p:"+runCardTestSecret {
		t.Fatalf("flags left in the arguments: %q", args)
	}
	events := filepath.Join(dir, "ev.jsonl")
	prepareRunCard(events, "")
	startRunCard("copy", "D:\\a", args[1:])
	cardPath := filepath.Join(dir, runCardsDirName, "job-1.json")
	c, ok := readRunCard(cardPath)
	if !ok {
		t.Fatal("no run card after the run began")
	}
	if c.State != "running" || c.PID != os.Getpid() || c.Origin != "owner" || c.Verb != "copy" || c.Disk != "D:" || c.EventsPath != events {
		t.Fatalf("card = %+v", c)
	}
	if !strings.HasPrefix(c.StopPath, filepath.Join(dir, runCardsDirName)) || !c.OwnStopFile {
		t.Fatalf("a run without --stop-file has its own stop file in the state folder, got %q", c.StopPath)
	}
	finishRunCard("Done", 0, "")
	c, _ = readRunCard(cardPath)
	if c.State != "done" || c.Verdict != "Done" || c.ExitCode == nil || *c.ExitCode != 0 || c.FinishedAt == "" {
		t.Fatalf("finished card = %+v", c)
	}
	raw, _ := os.ReadFile(cardPath)
	if strings.Contains(string(raw), runCardTestSecret) {
		t.Fatalf("the password reached the card: %s", raw)
	}
}

func TestRunCards_NoEventsFileNoCard(t *testing.T) {
	dir := isolateRunCards(t)
	prepareRunCard("", "")
	startRunCard("copy", "D:\\a", []string{"copy"})
	if entries, _ := os.ReadDir(filepath.Join(dir, runCardsDirName)); len(entries) != 0 {
		t.Fatalf("a run without an events file left %d files", len(entries))
	}
}

func TestRunCards_BadIdentityIsUsageError(t *testing.T) {
	isolateRunCards(t)
	if _, err := extractRunIdentityFlags([]string{"filedo", "--run-id", "a/b", "copy"}); err == nil {
		t.Fatal("a run id with a slash was taken")
	}
	if _, err := extractRunIdentityFlags([]string{"filedo", "--origin", "boss", "copy"}); err == nil {
		t.Fatal("an origin outside the closed set was taken")
	}
	t.Setenv("FILEDO_ORIGIN", "agent")
	if _, err := extractRunIdentityFlags([]string{"filedo", "copy"}); err != nil || runIdentity.origin != "agent" || !runIdentity.originGiven {
		t.Fatalf("FILEDO_ORIGIN not read: %v %+v", err, runIdentity)
	}
}

func TestRunCards_KilledRunGivesOneInterruptedLine(t *testing.T) {
	isolateRunCards(t)
	// A process id that is not running: the card's process is gone.
	cardPath := writeTestCard(t, "dead-1", 0x7FFFFFF0, 12345)
	reconcileInterruptedRunCards()
	reconcileInterruptedRunCards()
	h := readTestHistory(t)
	if len(h) != 1 {
		t.Fatalf("history holds %d lines, want exactly one interrupted line", len(h))
	}
	e := h[0]
	if e.Reason != "interrupted" || e.RunID != "dead-1" || e.Origin != "schedule" || e.Link == "" || e.Verdict != "Not proven" || e.Success {
		t.Fatalf("interrupted line = %+v", e)
	}
	c, _ := readRunCard(cardPath)
	if c.State != "done" || c.Verdict != "Not proven" || c.Reason != "no-result" {
		t.Fatalf("card after reconcile = %+v", c)
	}
}

func TestRunCards_HistoryCarriesRunIDLinkAndOrigin(t *testing.T) {
	dir := isolateRunCards(t)
	args, _ := extractRunIdentityFlags([]string{"filedo", "--run-id", "hist-1", "--origin", "agent", "copy", "D:\\a", "p:" + runCardTestSecret})
	events := filepath.Join(dir, "ev.jsonl")
	prepareRunCard(events, "")
	startRunCard("copy", "D:\\a", args[1:])
	hl := NewHistoryLogger(args)
	hl.SetCommand("copy", "D:\\a", "copy")
	hl.SetSuccess()
	hl.Finish()
	h := readTestHistory(t)
	if len(h) != 1 {
		t.Fatalf("history holds %d lines", len(h))
	}
	if h[0].RunID != "hist-1" || h[0].Link != events || h[0].Origin != "agent" {
		t.Fatalf("history line = runId %q link %q origin %q", h[0].RunID, h[0].Link, h[0].Origin)
	}
	p, _ := historyFilePath()
	raw, _ := os.ReadFile(p)
	if strings.Contains(string(raw), runCardTestSecret) {
		t.Fatal("the password reached history.json")
	}
}

func TestRunCards_HistoryLimitSettingTrims(t *testing.T) {
	dir := isolateRunCards(t)
	if historyLimit() != 1000 {
		t.Fatalf("default limit %d, want 1000", historyLimit())
	}
	if err := os.WriteFile(filepath.Join(dir, "cli-settings.json"), []byte(`{"historyLimit": 12}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 15; i++ {
		if err := saveToHistory(HistoryEntry{Timestamp: time.Now(), Command: fmt.Sprintf("c%d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	h := readTestHistory(t)
	if len(h) != 12 || h[0].Command != "c3" || h[11].Command != "c14" {
		t.Fatalf("history kept %d lines (first %q), want the last 12", len(h), h[0].Command)
	}
	t.Setenv("FILEDO_HISTORY_LIMIT", "1")
	if historyLimit() != historyLimitMin {
		t.Fatalf("limit %d, want the floor %d", historyLimit(), historyLimitMin)
	}
}

func TestRunCards_JobListWithoutWindowListsRunningCard(t *testing.T) {
	h := newAppCmdHarness(t, testPipePath(t))
	saved := runIdentity
	t.Cleanup(func() { runIdentity = saved })
	writeTestCard(t, "live-1", os.Getpid(), ownProcessStartTime())
	if code := runAppCmd(t, "job", "list", "--state", "running", "--json"); code != 0 {
		t.Fatalf("exit %d, want 0; %s", code, h.out.String())
	}
	var r appCmdResponse
	if err := json.Unmarshal(h.out.Bytes(), &r); err != nil {
		t.Fatalf("job list --json: %q", h.out.String())
	}
	jobs, _ := r.Data["jobs"].([]interface{})
	if len(jobs) != 1 {
		t.Fatalf("jobs = %v, want the one running card", r.Data["jobs"])
	}
	j := jobs[0].(map[string]interface{})
	if j["runId"] != "live-1" || j["state"] != "running" || j["where"] != "run" || j["origin"] != "schedule" {
		t.Fatalf("job = %v", j)
	}
	if _, leaked := j["stopPath"]; leaked {
		t.Fatal("the stop path is listed")
	}
	if h.launched != 0 {
		t.Fatal("job list started the window program")
	}
}

func TestRunCards_JobStopByIDStopsOnlyThatRun(t *testing.T) {
	h := newAppCmdHarness(t, testPipePath(t))
	a := writeTestCard(t, "stop-a", os.Getpid(), ownProcessStartTime())
	b := writeTestCard(t, "stop-b", os.Getpid(), ownProcessStartTime())
	ca, _ := readRunCard(a)
	cb, _ := readRunCard(b)
	if code := runAppCmd(t, "job", "stop", "--id", "stop-a", "--json"); code != 0 {
		t.Fatalf("exit %d; %s", code, h.out.String())
	}
	var r appCmdResponse
	if err := json.Unmarshal(h.out.Bytes(), &r); err != nil || r.Data["outcome"] != "stop-requested" {
		t.Fatalf("job stop --id: %q", h.out.String())
	}
	if _, err := os.Stat(ca.StopPath); err != nil {
		t.Fatal("the stop file of the named run was not made")
	}
	if _, err := os.Stat(cb.StopPath); err == nil {
		t.Fatal("the other run was asked to stop too")
	}
	h.out.Reset()
	if code := runAppCmd(t, "job", "stop", "--id", "nobody", "--json"); code != 11 {
		t.Fatalf("unknown id: exit %d, want 11", code)
	}
	if err := json.Unmarshal(h.out.Bytes(), &r); err != nil || r.Reason != "unknown-run" {
		t.Fatalf("unknown id: %q", h.out.String())
	}
	if code := runAppCmd(t, "job", "stop", "--id", "stop-b", "--where", "all"); code != 10 {
		t.Fatalf("--id with --where: exit %d, want 10", code)
	}
}

func TestRunCards_RunEventCarriesGivenIDAndOrigin(t *testing.T) {
	dir := isolateRunCards(t)
	path := filepath.Join(dir, "ev.jsonl")
	savedEM := globalEventManager
	em, err := InitEventManager(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { em.Close(); globalEventManager = savedEM })
	if _, err := extractRunIdentityFlags([]string{"filedo", "--run-id", "ev-1", "--origin", "owner", "copy"}); err != nil {
		t.Fatal(err)
	}
	EmitRunEvent("v", "copy", "D:\\a", []string{"copy", "p:" + runCardTestSecret})
	runIdentity = runIdentityState{origin: "script"}
	EmitRunEvent("v", "copy", "D:\\a", []string{"copy"})
	em.Close()
	raw, _ := os.ReadFile(path)
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 2 {
		t.Fatalf("%d lines", len(lines))
	}
	if !strings.Contains(lines[0], `"runId":"ev-1"`) || !strings.Contains(lines[0], `"origin":"owner"`) {
		t.Fatalf("run event without the given id and origin: %s", lines[0])
	}
	if strings.Contains(lines[1], "runId") || strings.Contains(lines[1], "origin") {
		t.Fatalf("a run started without them wrote them: %s", lines[1])
	}
	if strings.Contains(string(raw), runCardTestSecret) {
		t.Fatal("the password reached the events file")
	}
}
