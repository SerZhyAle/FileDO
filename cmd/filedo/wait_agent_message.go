//go:build windows

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/windows"
)

// waitAgentMessageSummary is the compact, text-free metadata returned in
// data.message when `filedo wait --message` wakes on a new coordination message.
type waitAgentMessageSummary struct {
	ID       string             `json:"id"`
	Kind     string             `json:"kind"`
	Sender   agentMessageSender `json:"sender"`
	At       string             `json:"at"`
	Target   agentMessageTarget `json:"target"`
	ReadWith string             `json:"readWith"`
}

// scanWaitAgentMessages performs a strictly read-only, filename-prefiltered
// scan of <messagesDir>/messages/ for active, unconfirmed messages addressed to
// caller whose IDs are not in baselineIDs.
func scanWaitAgentMessages(
	cfg agentsConfig,
	caller agentIdentity,
	kindFilter map[string]bool,
	baselineIDs map[string]struct{},
	now time.Time,
) (matches []agentNoteCandidate, messagesDirExists bool, unreadableErr error) {
	rootInfo, err := os.Stat(cfg.MessagesDir)
	if err != nil {
		return nil, false, fmt.Errorf("cannot access messagesDir: %w", err)
	}
	if !rootInfo.IsDir() {
		return nil, false, errors.New("configured messagesDir is not a directory")
	}
	if _, err := os.ReadDir(cfg.MessagesDir); err != nil {
		return nil, false, fmt.Errorf("cannot read messagesDir: %w", err)
	}

	acksDir := filepath.Join(cfg.MessagesDir, "acks")
	if acksInfo, aerr := os.Stat(acksDir); aerr != nil {
		if !errors.Is(aerr, os.ErrNotExist) {
			return nil, false, fmt.Errorf("cannot access acks directory: %w", aerr)
		}
	} else if !acksInfo.IsDir() {
		return nil, false, errors.New("acks path is not a directory")
	}

	messagesDir := filepath.Join(cfg.MessagesDir, "messages")
	msgsInfo, err := os.Stat(messagesDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("cannot access messages directory: %w", err)
	}
	if !msgsInfo.IsDir() {
		return nil, false, errors.New("messages path is not a directory")
	}

	entries, err := os.ReadDir(messagesDir)
	if err != nil {
		return nil, true, fmt.Errorf("cannot read messages directory: %w", err)
	}

	callerID := strings.TrimSpace(caller.ID)
	callerProject := strings.TrimSpace(caller.Project)
	callerTicket := strings.TrimSpace(caller.Ticket)
	callerAgentKey := sanitizeAgentFileToken(callerID)
	callerProjectKey := sanitizeAgentFileToken(callerProject)
	callerTicketKey := sanitizeAgentFileToken(callerTicket)
	re := agentMessageFileRegex.Get()

	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.Contains(name, ".tmp-") {
			continue
		}
		m := re.FindStringSubmatch(name)
		if m == nil {
			continue
		}
		kind := m[2]
		targetType := m[3]
		targetKey := m[4]
		msgID := m[5]

		if len(kindFilter) > 0 && !kindFilter[kind] {
			continue
		}

		var match bool
		switch targetType {
		case agentTargetAgent:
			match = callerID != "" && targetKey == callerAgentKey
		case agentTargetProject:
			match = callerProject != "" && strings.EqualFold(targetKey, callerProjectKey)
		case agentTargetTicket:
			match = callerTicket != "" && strings.EqualFold(targetKey, callerTicketKey)
		}
		if !match {
			continue
		}

		if baselineIDs != nil {
			if _, existed := baselineIDs[msgID]; existed {
				continue
			}
		}

		if callerID != "" {
			ackPath := filepath.Join(acksDir, buildAgentAckFilename(msgID, callerID, agentAckConfirmed))
			if ackInfo, serr := os.Stat(ackPath); serr == nil && !ackInfo.IsDir() {
				continue
			} else if serr != nil && !errors.Is(serr, os.ErrNotExist) {
				return nil, true, fmt.Errorf("cannot check confirmation ack: %w", serr)
			}
		}

		raw, rerr := os.ReadFile(filepath.Join(messagesDir, name))
		if rerr != nil {
			continue
		}
		trimmed := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}))
		if len(trimmed) == 0 {
			continue
		}
		var msg agentMessage
		if uerr := json.Unmarshal(trimmed, &msg); uerr != nil {
			continue
		}
		if verr := validateAgentMessage(msg, name); verr != nil {
			continue
		}
		if msg.ExpiresAt != "" {
			exp, perr := parseActivityTimestamp(msg.ExpiresAt)
			if perr != nil || !exp.After(now) {
				continue
			}
		}
		if !messageMatchesCaller(msg, caller) {
			continue
		}
		atTime, perr := parseActivityTimestamp(msg.At)
		if perr != nil {
			continue
		}
		matches = append(matches, agentNoteCandidate{msg: msg, atTime: atTime})
	}
	return matches, true, nil
}

func waitForAgentMessage(ctx context.Context, opts *waitOpts) error {
	recordMsgData := func(status string, satisfied bool, watchMode string, checks int, elapsed time.Duration, matched *waitAgentMessageSummary, lastState waitLastState) {
		runNumber("elapsedMs", elapsed.Milliseconds())
		runNumber("timeoutMs", opts.timeout.Milliseconds())
		runNumber("checks", checks)
		runData("condition", opts.conditionLabel())
		runData("status", status)
		runData("satisfied", satisfied)
		runData("elapsedMs", elapsed.Milliseconds())
		runData("timeoutMs", opts.timeout.Milliseconds())
		runData("watchMode", watchMode)
		runData("lastState", lastState)
		if matched != nil {
			runData("matchedCondition", "agent-message")
			runData("message", matched)
		}
	}

	cfg, cfgErr := loadAgentsConfig()
	if cfgErr != nil {
		msg := redactAgentMessageText(cfgErr.Error())
		recordMsgData(agentsStatusUnknown, false, "poll", 0, 0, nil, waitLastState{Summary: msg})
		err := &jsonRefusalError{
			code:   2,
			reason: reasonUnreadable,
			err:    fmt.Errorf("wait --message: %s", msg),
		}
		if !jsonOutputMode {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		}
		return err
	}

	if !cfg.HasMessagesConfig() {
		msg := fmt.Sprintf("agent messages directory is not configured; add \"agents.messagesDir\" in %s", cliSettingsLabel(cfg.Path))
		recordMsgData(agentsStatusNotConfigured, false, "poll", 0, 0, nil, waitLastState{Summary: msg})
		err := &jsonRefusalError{
			code:   10,
			reason: reasonNotConfigured,
			err:    fmt.Errorf("wait --message: %s", msg),
		}
		if !jsonOutputMode {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		}
		return err
	}

	caller := resolveCallerIdentity(cfg, agentIdentityOptions{
		ExplicitAgentID: opts.agentID,
		ExplicitProject: opts.agentProject,
		ExplicitTicket:  opts.agentTicket,
		ClientInfo:      mcpClientInfoFromEnv(),
	})

	var kindFilter map[string]bool
	if len(opts.msgKinds) > 0 {
		kindFilter = make(map[string]bool, len(opts.msgKinds))
		for _, k := range opts.msgKinds {
			kindFilter[k] = true
		}
	}

	messagesDir := filepath.Join(cfg.MessagesDir, "messages")
	watchTarget := filepath.Join(messagesDir, "_watch")

	isNetwork := waitIsNetworkPathFn(messagesDir)
	watchMode := "poll"
	var watcher *waitDirWatcher
	if !isNetwork {
		watcher = newWaitDirWatcher(watchTarget)
		if watcher != nil {
			defer func() {
				if watcher != nil {
					watcher.Close()
				}
			}()
			watchMode = "native"
		}
	}

	pollInterval := defaultWaitLocalPoll
	if isNetwork {
		pollInterval = defaultWaitNetworkPoll
	}
	if opts.hasPoll {
		pollInterval = opts.poll
	}

	start := waitNowFn()
	deadline := start.Add(opts.timeout)

	// Snapshot already-present active unconfirmed matching messages before waiting
	// so wait --message wakes only when a new matching message arrives.
	initial, msgsExists, unreadableErr := scanWaitAgentMessages(cfg, caller, kindFilter, nil, start.UTC())
	if unreadableErr != nil {
		msg := redactAgentMessageText(unreadableErr.Error())
		elapsed := waitNowFn().Sub(start)
		recordMsgData(agentsStatusUnknown, false, watchMode, 1, elapsed, nil, waitLastState{Summary: msg})
		err := &jsonRefusalError{
			code:   2,
			reason: reasonUnreadable,
			err:    fmt.Errorf("wait --message: %s", msg),
		}
		if !jsonOutputMode {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		}
		return err
	}

	baselineIDs := make(map[string]struct{}, len(initial))
	for _, c := range initial {
		baselineIDs[c.msg.ID] = struct{}{}
	}

	ce := newWaitCancelEvent(ctx)
	if ce != nil {
		defer ce.Close()
	}

	checks := 1
	lastState := waitLastState{
		Exists:  msgsExists,
		IsDir:   msgsExists,
		Summary: fmt.Sprintf("no new matching message (%d pre-existing)", len(baselineIDs)),
	}

	for {
		if inspectStopped() || ctx.Err() != nil {
			return context.Canceled
		}

		now := waitNowFn()
		remaining := deadline.Sub(now)
		if remaining <= 0 {
			elapsed := now.Sub(start)
			recordMsgData(agentsStatusOK, false, watchMode, checks, elapsed, nil, lastState)
			runNext(outcomeNext{
				Retryable:   true,
				AllowOption: "--timeout",
				Hint:        "Increase --timeout or retry once a new message arrives.",
			})
			timeoutErr := &jsonRefusalError{
				code:   2,
				reason: reasonTimeout,
				err:    fmt.Errorf("timed out after %s waiting for %s: %s", formatWaitDuration(elapsed), opts.conditionLabel(), lastState.Summary),
			}
			if !jsonOutputMode {
				fmt.Fprintf(os.Stderr, "Timed out after %s waiting for %s: %s\n", formatWaitDuration(elapsed), opts.conditionLabel(), lastState.Summary)
			}
			return timeoutErr
		}

		sleepFor := remaining
		if pollInterval < sleepFor {
			sleepFor = pollInterval
		}

		var handles []windows.Handle
		dirIdx := -1
		if watcher != nil && watcher.Handle() != 0 {
			dirIdx = 0
			handles = []windows.Handle{watcher.Handle()}
		}

		sigIdx, canceled := waitSleepOrSignalFn(ctx, ce, handles, sleepFor)
		if canceled || inspectStopped() || ctx.Err() != nil {
			return context.Canceled
		}

		if watcher != nil {
			if dirIdx >= 0 && sigIdx == dirIdx {
				if !watcher.Reset() {
					watcher.Close()
					watcher = newWaitDirWatcher(watchTarget)
				}
			}
			if watcher != nil && watcher.subtree {
				if fi, serr := os.Stat(messagesDir); serr == nil && fi.IsDir() {
					watcher.Close()
					watcher = newWaitDirWatcher(watchTarget)
				}
			}
		}

		checks++
		matches, exists, scanErr := scanWaitAgentMessages(cfg, caller, kindFilter, baselineIDs, waitNowFn().UTC())
		if scanErr != nil {
			msg := redactAgentMessageText(scanErr.Error())
			elapsed := waitNowFn().Sub(start)
			recordMsgData(agentsStatusUnknown, false, watchMode, checks, elapsed, nil, waitLastState{Summary: msg})
			err := &jsonRefusalError{
				code:   2,
				reason: reasonUnreadable,
				err:    fmt.Errorf("wait --message: %s", msg),
			}
			if !jsonOutputMode {
				fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			}
			return err
		}

		lastState.Exists = exists
		lastState.IsDir = exists
		if len(matches) > 0 {
			best := matches[0]
			for i := 1; i < len(matches); i++ {
				if isHigherPriorityAgentMessage(matches[i], best) {
					best = matches[i]
				}
			}
			summary := &waitAgentMessageSummary{
				ID:       best.msg.ID,
				Kind:     best.msg.Kind,
				Sender:   best.msg.Sender,
				At:       best.msg.At,
				Target:   best.msg.Target,
				ReadWith: mcpAgentsToolName,
			}
			elapsed := waitNowFn().Sub(start)
			lastState.Summary = fmt.Sprintf("new %s message %s from %s", summary.Kind, summary.ID, agentNoteSender(summary.Sender))
			recordMsgData(agentsStatusOK, true, watchMode, checks, elapsed, summary, lastState)
			if !jsonOutputMode {
				fmt.Printf("Ready: %s (read with %s; elapsed %s)\n", lastState.Summary, summary.ReadWith, formatWaitDuration(elapsed))
			}
			return nil
		}
		lastState.Summary = fmt.Sprintf("no new matching message (%d pre-existing)", len(baselineIDs))
	}
}
