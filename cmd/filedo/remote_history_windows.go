//go:build windows

package main

import (
	"fmt"
	"strings"
	"time"
)

// Shared local history attribution and unknown-state mid-change transport drop
// contract for remote write and undo operations (FILEDO-1796).
//
// Both CLI `--host` writes and MCP remote writes call these helpers so local
// history records which remote computer ran the call (preserving the remote
// target summary) and a connection lost mid-change is reported as unknown,
// never as done and never retried automatically.

const (
	reasonRemoteConnectionLost = "connection-lost"
	remoteUnknownDropExitCode  = 15
	remoteUnknownDropStatus    = "unknown"
	remoteStateUnknown         = "unknown"
)

// remoteWriteHistoryRecord describes one local history entry for a remote
// write or undo operation, including refusals and mid-change unknown drops.
type remoteWriteHistoryRecord struct {
	Host        string
	Command     string
	Target      string
	Operation   string
	FullCommand string
	Parameters  map[string]interface{}
	Results     map[string]interface{}
	Summary     string
	ExitCode    int
	Verdict     string
	Reason      string
	ErrorMsg    string
	ElapsedMs   int64
	Origin      string
	NoHistory   bool
}

// recordRemoteWriteHistory writes one local HistoryEntry through the deferred
// pending-history / history.json pipeline honoring FILEDO_STATE_DIR and
// noHistory. Target preserves the actual remote target summary rather than
// replacing it with only the host name.
func recordRemoteWriteHistory(rec remoteWriteHistoryRecord) error {
	if rec.NoHistory || noHistoryFlag {
		return nil
	}
	cmd := strings.TrimSpace(rec.Command)
	op := strings.TrimSpace(rec.Operation)
	if op == "" {
		op = cmd
	}
	elapsedMs := rec.ElapsedMs
	if elapsedMs < 0 {
		elapsedMs = 0
	}
	params := cloneHistoryMap(rec.Parameters)
	results := cloneHistoryMap(rec.Results)

	entry := HistoryEntry{
		Timestamp:     time.Now(),
		Command:       cmd,
		Target:        redactCredentialTarget(rec.Target),
		Operation:     op,
		FullCommand:   redactCredentialText(rec.FullCommand),
		Parameters:    params,
		Results:       results,
		ResultSummary: redactCredentialText(rec.Summary),
		ElapsedMs:     elapsedMs,
		Duration:      formatHistoryDuration(time.Duration(elapsedMs) * time.Millisecond),
		Success:       rec.ExitCode == 0,
		ExitCode:      rec.ExitCode,
		Verdict:       rec.Verdict,
		Reason:        rec.Reason,
		Origin:        strings.TrimSpace(rec.Origin),
		Host:          strings.TrimSpace(rec.Host),
	}
	if entry.ExitCode != 0 && rec.ErrorMsg != "" {
		entry.ErrorMsg = redactCredentialText(rec.ErrorMsg)
	}
	if entry.Origin == "" {
		entry.Origin = defaultRunOrigin()
	}
	return saveToHistory(entry)
}

func cloneHistoryMap(src map[string]interface{}) map[string]interface{} {
	if len(src) == 0 {
		return make(map[string]interface{})
	}
	dst := make(map[string]interface{}, len(src))
	for k, v := range src {
		if s, ok := v.(string); ok {
			dst[k] = redactCredentialText(s)
		} else {
			dst[k] = v
		}
	}
	return dst
}

// remoteUnknownDropMessage formats a clear human-readable message for a
// transport drop during a mutating remote operation, naming the computer,
// operation, non-retry policy, and unknown remote state.
func remoteUnknownDropMessage(command, hostName string, err *remoteMCPError) string {
	cmd := strings.TrimSpace(command)
	if cmd == "" {
		cmd = "remote operation"
	}
	host := strings.TrimSpace(hostName)
	if host == "" && err != nil {
		host = strings.TrimSpace(err.Host)
	}
	detail := ""
	if err != nil {
		detail = sanitizeRemoteDetail(firstNonEmpty(err.Detail, err.Message))
	}
	if detail != "" {
		return fmt.Sprintf("remote computer %q: connection lost during %q (%s). %s", host, cmd, detail, remoteMCPNoRetryExplanation)
	}
	return fmt.Sprintf("remote computer %q: connection lost during %q. %s", host, cmd, remoteMCPNoRetryExplanation)
}

// remoteUnknownDropMachineAnswer builds the structured machineAnswer for a
// transport drop during a mutating remote call. It always reports unknown
// state, exit code 15, non-retryable, and never done or 0.
func remoteUnknownDropMachineAnswer(command, hostName string, err *remoteMCPError) machineAnswer {
	cmd := strings.TrimSpace(command)
	if cmd == "" {
		cmd = "unknown"
	}
	host := strings.TrimSpace(hostName)
	if host == "" && err != nil {
		host = strings.TrimSpace(err.Host)
	}
	msg := remoteUnknownDropMessage(cmd, host, err)
	return machineAnswer{
		SchemaVersion: SchemaVersion,
		Command:       cmd,
		Host:          host,
		Status:        remoteUnknownDropStatus,
		Verdict:       string(VerdictNotProven),
		ExitCode:      remoteUnknownDropExitCode,
		Reason:        reasonRemoteConnectionLost,
		Message:       msg,
		ElapsedMs:     0,
		Next: &outcomeNext{
			Retryable: false,
			Hint:      fmt.Sprintf("Check state and history on remote computer %q before repeating %q; %s", host, cmd, remoteMCPNoRetryExplanation),
		},
		Data: map[string]interface{}{
			"host":        host,
			"remoteState": remoteStateUnknown,
			"retried":     false,
		},
	}
}

// mcpRemoteUnknownDropResult wraps remoteUnknownDropMachineAnswer into an MCP
// tool result with isError: true.
func mcpRemoteUnknownDropResult(command, hostName string, err *remoteMCPError) map[string]interface{} {
	return mcpAnswerResult(remoteUnknownDropMachineAnswer(command, hostName, err))
}
