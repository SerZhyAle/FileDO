package main

import "fmt"

// The job verbs over the run cards (FILEDO-0415; APP-COMMANDS 0.10 section 14,
// items AG and AH): `job list` answered from the cards when the window program
// does not run or does (forward never, coldStart oneshot), and `job stop --id`.

// runCardJobsFiltered is every card as a `job list` entry, filtered by state
// (running, queued, done or all).
func runCardJobsFiltered(state string) []interface{} {
	out := []interface{}{}
	for _, c := range listRunCards() {
		if state != "" && state != "all" && c.State != state {
			continue
		}
		out = append(out, runCardJob(c))
	}
	return out
}

func jobEntryState(v interface{}) string {
	j, _ := v.(map[string]interface{})
	s, _ := j["state"].(string)
	return s
}

// jobListFromCards is `job list` with no window program: the cards alone.
func jobListFromCards(reqID, state string) appCmdResponse {
	jobs := runCardJobsFiltered(state)
	msg := "FileDO's window is not running; no run of FileDO is recorded."
	running := 0
	for _, j := range jobs {
		if jobEntryState(j) == runCardStateRunning {
			running++
		}
	}
	if len(jobs) > 0 {
		msg = fmt.Sprintf("FileDO's window is not running; %d recorded runs, %d running.", len(jobs), running)
	}
	return appCmdResponse{SchemaVersion: appCmdSchemaVersion, RequestID: reqID, Command: "job list", Status: "done",
		Verdict: string(VerdictDone), ExitCode: 0, Message: msg, Data: map[string]interface{}{"jobs": jobs, "queues": []interface{}{}}}
}

// jobStopByIDAnswer is `job stop --id <run>`: stop-requested, already-finished
// (with the verdict) or unknown-run (exit 11, target missing). It does not
// wait for the end; the caller follows the run by its events file.
func jobStopByIDAnswer(id, reqID string) appCmdResponse {
	outcome, c := stopRunCardByID(id)
	resp := appCmdResponse{SchemaVersion: appCmdSchemaVersion, RequestID: reqID, Command: "job stop",
		Data: map[string]interface{}{"outcome": outcome, "runId": id, "stopped": 0, "cleared": 0}}
	switch outcome {
	case "stop-requested":
		resp.Status, resp.ExitCode = "done", 0
		resp.Message = fmt.Sprintf("Run %s was asked to stop.", id)
		resp.Data["stopped"] = 1
	case "already-finished":
		resp.Status, resp.ExitCode = "done", 0
		resp.Message = fmt.Sprintf("Run %s has already finished.", id)
		if c != nil && c.Verdict != "" {
			resp.Data["verdict"] = c.Verdict
		}
	default:
		resp.Status, resp.ExitCode, resp.Reason = "refused", 11, "unknown-run"
		resp.Message = fmt.Sprintf("No run of FileDO is recorded with the id %s.", id)
	}
	resp.Verdict = appCmdVerdict(resp.Status, resp.ExitCode)
	return resp
}
