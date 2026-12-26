package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// FILEDO-0416: `job run` in filedo.exe (APP-COMMANDS 0.10 item AG.1) and the
// queued run cards of the window program's job host. What the host does with a
// job - lines, queues, the notice - is the window program's self-test group
// jobhost.

func TestJobRun_RefusalsBeforeForwarding(t *testing.T) {
	cases := []struct {
		args   []string
		reason string
	}{
		{[]string{"job", "run", "--json"}, "bad-argument"},
		{[]string{"job", "run", "--json", "--"}, "bad-argument"},
		{[]string{"job", "run", "--json", "--place", "queue", "--", "copy", "a", "b"}, "bad-argument"},
		{[]string{"job", "run", "--json", "--queue", "NAS", "--", "copy", "a", "b"}, "bad-argument"},
		{[]string{"job", "run", "--json", "--place", "queue", "--queue", "../x", "--", "copy", "a", "b"}, "bad-argument"},
		{[]string{"job", "run", "--json", "--place", "soon", "--", "copy", "a", "b"}, "bad-argument"},
		{[]string{"job", "run", "--json", "--", "job", "list"}, "not-queueable"},
		{[]string{"job", "run", "--json", "--", "quit"}, "not-queueable"},
		{[]string{"job", "run", "--json", "--", "ui"}, "not-queueable"},
	}
	for _, c := range cases {
		pipe := testPipePath(t)
		h := newAppCmdHarness(t, pipe)
		f := startFakeFirstInstance(t, pipe, doneAnswer(nil))
		if code := runAppCmd(t, c.args...); code != 10 {
			t.Fatalf("%v: exit %d, want 10; out %q err %q", c.args, code, h.out.String(), h.err.String())
		}
		var r appCmdResponse
		if err := json.Unmarshal(h.out.Bytes(), &r); err != nil || r.Status != "refused" || r.Reason != c.reason {
			t.Fatalf("%v: answer %q, want refused %s", c.args, h.out.String(), c.reason)
		}
		f.mu.Lock()
		n := len(f.requests)
		f.mu.Unlock()
		if n != 0 || h.launched != 0 {
			t.Fatalf("%v: a refused job run reached the window program (%d requests, %d starts)", c.args, n, h.launched)
		}
	}
}

func TestJobRun_ForwardsTheWholeLineAndAnswersAccepted(t *testing.T) {
	pipe := testPipePath(t)
	h := newAppCmdHarness(t, pipe)
	f := startFakeFirstInstance(t, pipe, func(req appCmdRequest) *appCmdResponse {
		return &appCmdResponse{SchemaVersion: 1, RequestID: req.RequestID, Status: "accepted", ExitCode: 0,
			Data: map[string]interface{}{"runId": "j1", "state": "queued", "place": "queue", "origin": "script", "eventsPath": "x.jsonl"}}
	})
	args := []string{"job", "run", "--place", "queue", "--queue", "NAS", "--json", "--", "copy", "C:\\a", "D:\\b", "--json"}
	if code := runAppCmd(t, args...); code != 0 {
		t.Fatalf("exit %d, want 0; err %q", code, h.err.String())
	}
	f.mu.Lock()
	requests := append([]appCmdRequest(nil), f.requests...)
	f.mu.Unlock()
	if len(requests) != 1 || requests[0].Command != "job run" || !reflect.DeepEqual(requests[0].Args, args[2:]) {
		t.Fatalf("requests %+v, want one job run with the raw arguments", requests)
	}
	var r appCmdResponse
	if err := json.Unmarshal(h.out.Bytes(), &r); err != nil || r.Status != "accepted" || r.Verdict != "Done" || r.Data["runId"] != "j1" {
		t.Fatalf("answer %q", h.out.String())
	}
}

func TestJobRun_ColdStartStartsTheTray(t *testing.T) {
	if got := appCmdStartArgs("job run"); !reflect.DeepEqual(got, []string{"--startup", "--tray"}) {
		t.Fatalf("cold start of job run = %v, want --startup --tray", got)
	}
}

// writeQueuedCard puts a queued card of a job host on disk.
func writeQueuedCard(t *testing.T, id string, pid int, pidStart int64) string {
	t.Helper()
	dir, err := runCardsDir()
	if err != nil {
		t.Fatal(err)
	}
	c := &runCard{SchemaVersion: runCardSchemaVersion, RunID: id, Verb: "copy", State: runCardStateQueued,
		PID: pid, PIDStart: pidStart, EventsPath: filepath.Join(dir, id+".jsonl"), StopPath: filepath.Join(dir, id+".stop"),
		Disk: "D:", Origin: "script", Args: []string{"copy", "C:\\a", "D:\\b", "--bg"}}
	p := filepath.Join(dir, id+".json")
	if err := writeRunCard(p, c); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestRunCardsQueued_ListedWithoutStartedAt(t *testing.T) {
	isolateRunCards(t)
	writeQueuedCard(t, "q-live", os.Getpid(), ownProcessStartTime())
	jobs := runCardJobsFiltered("queued")
	if len(jobs) != 1 {
		t.Fatalf("queued jobs = %v, want one", jobs)
	}
	j := jobs[0].(map[string]interface{})
	if _, has := j["startedAt"]; has || j["state"] != "queued" || j["lowPriority"] != true {
		t.Fatalf("queued entry = %v, want no startedAt, state queued, lowPriority", j)
	}
	if _, has := j["secondsLeft"]; has {
		t.Fatalf("a queued entry carries secondsLeft: %v", j)
	}
}

func TestRunCardsQueued_TakenOverByItsRun(t *testing.T) {
	isolateRunCards(t)
	p := writeQueuedCard(t, "q-take", os.Getpid(), ownProcessStartTime())
	runIdentity.runID, runIdentity.runIDGiven = "q-take", true
	runIdentity.origin = "script"
	prepareRunCard(filepath.Join(t.TempDir(), "q-take.jsonl"), filepath.Join(t.TempDir(), "q-take.stop"))
	if runIdentity.cardPath != p {
		t.Fatalf("card path %q, want the queued card %q to be taken over", runIdentity.cardPath, p)
	}
	startRunCard("copy", "D:\\b", []string{"copy", "C:\\a", "D:\\b"})
	c, ok := readRunCard(p)
	if !ok || c.State != runCardStateRunning || c.StartedAt == "" || c.PID != os.Getpid() {
		t.Fatalf("card after the run began = %+v", c)
	}
}

func TestRunCardsQueued_GoneHostEndsWithoutHistory(t *testing.T) {
	isolateRunCards(t)
	p := writeQueuedCard(t, "q-dead", 0x7FFFFFF0, 12345)
	reconcileInterruptedRunCards()
	c, _ := readRunCard(p)
	if c == nil || c.State != "done" || c.Verdict != "Not proven" || c.Reason != "no-result" {
		t.Fatalf("card after reconcile = %+v", c)
	}
	if h := readTestHistory(t); len(h) != 0 {
		t.Fatalf("history holds %d lines for a job that never ran", len(h))
	}
}

func TestRunCardsQueued_StopByIDWritesTheHostsStopFile(t *testing.T) {
	isolateRunCards(t)
	p := writeQueuedCard(t, "q-stop", os.Getpid(), ownProcessStartTime())
	outcome, c := stopRunCardByID("q-stop")
	if outcome != "stop-requested" || c == nil {
		t.Fatalf("outcome %q, want stop-requested", outcome)
	}
	data, err := os.ReadFile(c.StopPath)
	if err != nil || !strings.Contains(string(data), "q-stop") {
		t.Fatalf("stop file %q: %v", c.StopPath, err)
	}
	// The host is gone: the card ends and the answer is already-finished.
	_ = os.Remove(c.StopPath)
	c.PID, c.PIDStart = 0x7FFFFFF0, 12345
	if err := writeRunCard(p, c); err != nil {
		t.Fatal(err)
	}
	time.Sleep(10 * time.Millisecond)
	if outcome, _ := stopRunCardByID("q-stop"); outcome != "already-finished" {
		t.Fatalf("outcome %q for a queued card of a gone host, want already-finished", outcome)
	}
}
