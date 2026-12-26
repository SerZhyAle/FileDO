package main

import (
	"encoding/json"
	"reflect"
	"testing"
)

// FILEDO-0486: the change-of-mind verbs of the job host in filedo.exe. They are
// manifest verbs like any other: forwarded raw to the running program, refused
// when none runs (jobs and queues live in its memory).

func TestJobVerbs_ChangeOfMindRefusedWithNoProgram(t *testing.T) {
	for _, args := range [][]string{
		{"job", "start", "--id", "j1"},
		{"job", "continue", "--id", "j1"},
		{"job", "move", "--id", "j1", "--queue", "NAS"},
		{"job", "hold", "--queue", "NAS", "--off"},
	} {
		h := newAppCmdHarness(t, testPipePath(t))
		if code := runAppCmd(t, append(args, "--json")...); code != 11 {
			t.Fatalf("%v: exit %d, want 11", args, code)
		}
		var r appCmdResponse
		if err := json.Unmarshal(h.out.Bytes(), &r); err != nil || r.Reason != "not-running" {
			t.Fatalf("%v: %q, want reason not-running", args, h.out.String())
		}
		if h.launched != 0 {
			t.Fatalf("%v started the window program", args)
		}
	}
}

func TestJobVerbs_ChangeOfMindForwardsTheArguments(t *testing.T) {
	pipe := testPipePath(t)
	h := newAppCmdHarness(t, pipe)
	f := startFakeFirstInstance(t, pipe, doneAnswer(map[string]interface{}{"queue": "NAS", "held": false}))
	if code := runAppCmd(t, "job", "hold", "--queue", "NAS", "--off"); code != 0 {
		t.Fatalf("exit %d, want 0; err %q", code, h.err.String())
	}
	f.mu.Lock()
	requests := append([]appCmdRequest(nil), f.requests...)
	f.mu.Unlock()
	if len(requests) != 1 || requests[0].Command != "job hold" || !reflect.DeepEqual(requests[0].Args, []string{"--queue", "NAS", "--off"}) {
		t.Fatalf("requests %+v, want one job hold with the raw arguments", requests)
	}
}

// The named queues of the job host are section 16 of APP-COMMANDS (FILEDO-0529):
// until then `job list` answers from the run cards alone, never asks a running
// window program, and carries an empty queues array (section 14 item AG.2).
func TestJobVerbs_ListAnswersNoQueuesFromCards(t *testing.T) {
	pipe := testPipePath(t)
	h := newAppCmdHarness(t, pipe)
	f := startFakeFirstInstance(t, pipe, doneAnswer(map[string]interface{}{
		"jobs": []interface{}{},
		"queues": []interface{}{
			map[string]interface{}{"name": "NAS", "held": true, "clashRule": "newer"},
		},
	}))
	if code := runAppCmd(t, "job", "list", "--json"); code != 0 {
		t.Fatalf("exit %d, want 0; err %q", code, h.err.String())
	}
	var r appCmdResponse
	if err := json.Unmarshal(h.out.Bytes(), &r); err != nil {
		t.Fatalf("job list --json: %q", h.out.String())
	}
	if q, ok := r.Data["queues"].([]interface{}); !ok || len(q) != 0 {
		t.Fatalf("data.queues = %v, want an empty array", r.Data["queues"])
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.requests) != 0 {
		t.Fatalf("requests %+v, want none", f.requests)
	}
}
