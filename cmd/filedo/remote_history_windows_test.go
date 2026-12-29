//go:build windows

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filedo/statedir"
)

func TestHistoryEntry_HostOmittedWhenEmpty(t *testing.T) {
	local := HistoryEntry{
		Timestamp:   time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC),
		Command:     "copy",
		Target:      `D:\Src`,
		Operation:   "copy",
		FullCommand: `filedo copy D:\Src D:\Dst`,
		Duration:    "10ms",
		ElapsedMs:   10,
		Success:     true,
	}
	raw, err := json.Marshal(local)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"host"`) {
		t.Fatalf("local HistoryEntry must omit empty host, got %s", string(raw))
	}

	remote := local
	remote.Host = "W25"
	rawRemote, err := json.Marshal(remote)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]interface{}
	if err := json.Unmarshal(rawRemote, &doc); err != nil {
		t.Fatal(err)
	}
	if doc["host"] != "W25" {
		t.Fatalf("remote HistoryEntry host = %v, want W25", doc["host"])
	}
}

func TestHistoryLogger_SetHostAndShowLastHistory(t *testing.T) {
	hl := NewHistoryLogger([]string{"filedo", "copy", `D:\A`, `D:\B`})
	hl.SetHost("  W25  ")
	if hl.entry.Host != "W25" {
		t.Fatalf("SetHost = %q, want W25", hl.entry.Host)
	}
	if hl.touched {
		t.Fatal("SetHost must not mark untouched logger as touched")
	}

	hlNoHist := NewHistoryLogger([]string{"filedo", "copy", `D:\A`, `D:\B`, "nohist"})
	hlNoHist.SetHost("W25")
	if hlNoHist.entry.Host != "" {
		t.Fatalf("disabled HistoryLogger recorded host %q", hlNoHist.entry.Host)
	}

	stateDir := t.TempDir()
	t.Setenv(statedir.EnvOverride, stateDir)
	entries := []HistoryEntry{
		{
			Timestamp:   time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC),
			Command:     "copy",
			Target:      `D:\Local`,
			Operation:   "copy",
			FullCommand: `filedo copy D:\Local D:\Dst`,
			Duration:    "1s",
			Success:     true,
		},
		{
			Timestamp:   time.Date(2026, 12, 27, 10, 5, 0, 0, time.UTC),
			Command:     "move",
			Target:      `D:\RemoteSrc -> D:\RemoteDst`,
			Operation:   "move",
			FullCommand: `filedo move --host W25 D:\RemoteSrc D:\RemoteDst`,
			Duration:    "2s",
			Success:     true,
			Host:        "W25",
		},
	}
	raw, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stateDir, "history.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}

	var showErr error
	out := captureStdout(t, func() { showErr = ShowLastHistory(5) })
	if showErr != nil {
		t.Fatalf("ShowLastHistory: %v", showErr)
	}
	if !strings.Contains(out, "    Host: W25\n") {
		t.Fatalf("ShowLastHistory missing Host line for remote entry:\n%s", out)
	}
	if strings.Count(out, "Host:") != 1 {
		t.Fatalf("ShowLastHistory expected exactly 1 Host line (local entry omitted):\n%s", out)
	}
}

func TestRecordRemoteWriteHistory_OutcomesAndNoHistory(t *testing.T) {
	stateDir := t.TempDir()
	t.Setenv(statedir.EnvOverride, stateDir)
	savedNoHist := noHistoryFlag
	noHistoryFlag = false
	t.Cleanup(func() { noHistoryFlag = savedNoHist })

	// Success, read-only refusal, and mid-change unknown connection drop.
	cases := []remoteWriteHistoryRecord{
		{
			Host:        "W25",
			Command:     "write-text",
			Target:      `D:\Work\notes.txt`,
			Operation:   "write-text",
			FullCommand: `filedo write-text --host W25 D:\Work\notes.txt`,
			Parameters:  map[string]interface{}{"mode": "replace"},
			Results:     map[string]interface{}{"bytes": 42},
			Summary:     "Wrote 42 bytes",
			ExitCode:    0,
			Verdict:     string(VerdictDone),
			ElapsedMs:   150,
			Origin:      "agent",
		},
		{
			Host:        "W25",
			Command:     "delete",
			Target:      `D:\Archive\keep.txt`,
			Operation:   "delete",
			FullCommand: `filedo delete --host W25 D:\Archive\keep.txt`,
			Parameters:  map[string]interface{}{"permanent": false},
			ExitCode:    10,
			Verdict:     string(VerdictNotProven),
			Reason:      reasonRemoteReadOnly,
			ErrorMsg:    `refused delete on remote computer "W25": target hits read-only folder`,
			ElapsedMs:   30,
			Origin:      "owner",
		},
		{
			Host:        "SZAMEDIA",
			Command:     "move",
			Target:      `E:\In\a.bin -> E:\Out\a.bin`,
			Operation:   "move",
			FullCommand: `filedo move --host SZAMEDIA E:\In\a.bin E:\Out\a.bin`,
			Parameters:  map[string]interface{}{"destination": `E:\Out`},
			ExitCode:    remoteUnknownDropExitCode,
			Verdict:     string(VerdictNotProven),
			Reason:      reasonRemoteConnectionLost,
			ErrorMsg:    `remote computer "SZAMEDIA": connection lost during "move". The operation was not retried; remote state is unknown.`,
			ElapsedMs:   420,
			Origin:      "agent",
		},
	}
	for _, rec := range cases {
		if err := recordRemoteWriteHistory(rec); err != nil {
			t.Fatalf("recordRemoteWriteHistory(%s): %v", rec.Command, err)
		}
	}

	// Skipped when rec.NoHistory is true.
	if err := recordRemoteWriteHistory(remoteWriteHistoryRecord{
		Host:      "W25",
		Command:   "write-text",
		Target:    `D:\Skip\one.txt`,
		ExitCode:  0,
		Verdict:   string(VerdictDone),
		NoHistory: true,
	}); err != nil {
		t.Fatalf("recordRemoteWriteHistory(noHistory): %v", err)
	}

	// Skipped when global noHistoryFlag is true.
	noHistoryFlag = true
	if err := recordRemoteWriteHistory(remoteWriteHistoryRecord{
		Host:     "W25",
		Command:  "write-text",
		Target:   `D:\Skip\two.txt`,
		ExitCode: 0,
		Verdict:  string(VerdictDone),
	}); err != nil {
		t.Fatalf("recordRemoteWriteHistory(noHistoryFlag): %v", err)
	}
	noHistoryFlag = false

	histPath := filepath.Join(stateDir, "history.json")
	merged, err := readMergedHistory(histPath)
	if err != nil {
		t.Fatalf("readMergedHistory: %v", err)
	}
	if len(merged) != 3 {
		t.Fatalf("got %d history entries, want 3: %+v", len(merged), merged)
	}

	// Fold into history.json to verify the full deferred pipeline round-trips host.
	if err := foldPendingHistory(histPath, nil, true); err != nil {
		t.Fatalf("foldPendingHistory: %v", err)
	}
	data, err := os.ReadFile(histPath)
	if err != nil {
		t.Fatalf("ReadFile(history.json): %v", err)
	}
	var persisted []HistoryEntry
	if err := json.Unmarshal(data, &persisted); err != nil {
		t.Fatalf("Unmarshal(history.json): %v", err)
	}
	if len(persisted) != 3 {
		t.Fatalf("persisted %d entries, want 3", len(persisted))
	}

	want := []struct {
		host     string
		cmd      string
		target   string
		exitCode int
		success  bool
		verdict  string
		reason   string
		errSub   string
	}{
		{"W25", "write-text", `D:\Work\notes.txt`, 0, true, string(VerdictDone), "", ""},
		{"W25", "delete", `D:\Archive\keep.txt`, 10, false, string(VerdictNotProven), reasonRemoteReadOnly, "read-only"},
		{"SZAMEDIA", "move", `E:\In\a.bin -> E:\Out\a.bin`, 15, false, string(VerdictNotProven), reasonRemoteConnectionLost, "not retried"},
	}
	for i, w := range want {
		got := persisted[i]
		if got.Host != w.host || got.Command != w.cmd || got.Target != w.target || got.Operation != w.cmd {
			t.Errorf("entry[%d] identity = {host:%q cmd:%q target:%q op:%q}, want %+v", i, got.Host, got.Command, got.Target, got.Operation, w)
		}
		if got.Target == got.Host {
			t.Errorf("entry[%d] replaced Target with only Host: %q", i, got.Target)
		}
		if got.ExitCode != w.exitCode || got.Success != w.success || got.Verdict != w.verdict || got.Reason != w.reason {
			t.Errorf("entry[%d] outcome = {exit:%d ok:%v verdict:%q reason:%q}, want %+v", i, got.ExitCode, got.Success, got.Verdict, got.Reason, w)
		}
		if w.errSub != "" && !strings.Contains(got.ErrorMsg, w.errSub) {
			t.Errorf("entry[%d] ErrorMsg = %q, missing %q", i, got.ErrorMsg, w.errSub)
		}
	}
	if persisted[0].Parameters["mode"] != "replace" {
		t.Errorf("entry[0] Parameters lost mode: %+v", persisted[0].Parameters)
	}
}

func TestRemoteUnknownDropContract_CLIAndMCP(t *testing.T) {
	dropErr := &remoteMCPError{
		Kind:    remoteErrTransportDrop,
		Host:    "W25",
		SSH:     "w25-ssh",
		Tool:    "write_text",
		Detail:  "unexpected EOF",
		Message: `remote computer "W25" (ssh "w25-ssh"): connection dropped during "write_text" (unexpected EOF). ` + remoteMCPNoRetryExplanation,
	}

	ans := remoteUnknownDropMachineAnswer("write-text", "W25", dropErr)
	if ans.Host != "W25" || ans.Command != "write-text" {
		t.Fatalf("unexpected identity: host=%q cmd=%q", ans.Host, ans.Command)
	}
	if ans.Status != "unknown" || ans.Status == "done" {
		t.Fatalf("status = %q, want unknown", ans.Status)
	}
	if ans.Verdict != "Not proven" {
		t.Fatalf("verdict = %q, want Not proven", ans.Verdict)
	}
	if ans.ExitCode != 15 || ans.ExitCode == 0 {
		t.Fatalf("exitCode = %d, want 15", ans.ExitCode)
	}
	if ans.Reason != "connection-lost" {
		t.Fatalf("reason = %q, want connection-lost", ans.Reason)
	}
	if ans.Next == nil || ans.Next.Retryable {
		t.Fatalf("Next must not mark unknown drop retryable: %+v", ans.Next)
	}
	if ans.Data["host"] != "W25" || ans.Data["remoteState"] != "unknown" || ans.Data["retried"] != false {
		t.Fatalf("unexpected data payload: %+v", ans.Data)
	}
	for _, want := range []string{"W25", "write-text", "not retried", "unknown"} {
		if !strings.Contains(ans.Message, want) {
			t.Errorf("message %q missing %q", ans.Message, want)
		}
	}

	res := mcpRemoteUnknownDropResult("write_text", "W25", dropErr)
	isErr, ok := res["isError"].(bool)
	if !ok || !isErr {
		t.Fatalf("MCP isError = %v (ok=%v), want true", res["isError"], ok)
	}
	rawSC, ok := res["structuredContent"].(json.RawMessage)
	if !ok || len(rawSC) == 0 {
		t.Fatalf("MCP result missing structuredContent: %+v", res)
	}
	var doc struct {
		Host     string                 `json:"host"`
		Status   string                 `json:"status"`
		Verdict  string                 `json:"verdict"`
		ExitCode int                    `json:"exitCode"`
		Reason   string                 `json:"reason"`
		Message  string                 `json:"message"`
		Data     map[string]interface{} `json:"data"`
	}
	if err := json.Unmarshal(rawSC, &doc); err != nil {
		t.Fatalf("Unmarshal structuredContent: %v", err)
	}
	if doc.Host != "W25" || doc.Status != "unknown" || doc.Status == "done" ||
		doc.Verdict != "Not proven" || doc.ExitCode != 15 || doc.ExitCode == 0 ||
		doc.Reason != "connection-lost" {
		t.Fatalf("unexpected MCP structuredContent: %+v", doc)
	}
	if doc.Data["host"] != "W25" || doc.Data["remoteState"] != "unknown" || doc.Data["retried"] != false {
		t.Fatalf("unexpected MCP data: %+v", doc.Data)
	}
	for _, want := range []string{"W25", "write_text", "not retried", "unknown"} {
		if !strings.Contains(doc.Message, want) {
			t.Errorf("MCP message %q missing %q", doc.Message, want)
		}
	}

	// Nil error pointer must still produce a safe unknown-drop answer.
	nilAns := remoteUnknownDropMachineAnswer("delete", "HW11", nil)
	if nilAns.Host != "HW11" || nilAns.Status != "unknown" || nilAns.ExitCode != 15 || nilAns.Data["retried"] != false {
		t.Fatalf("unexpected nil-error answer: %+v", nilAns)
	}
}
