//go:build windows

package main

import (
	"context"
	"errors"
	"strings"
	"time"

	"filedo/sessionhost"
)

const (
	agentsDeliverDialTimeout    = 250 * time.Millisecond
	agentsDeliverRequestTimeout = 3 * time.Second
)

var agentsDeliverClientFactory = defaultAgentsDeliverClient

func defaultAgentsDeliverClient() (*sessionhost.Client, error) {
	noAutoStart := false
	return sessionhost.NewClient(sessionhost.ClientOptions{
		AutoStart:      &noAutoStart,
		DialTimeout:    agentsDeliverDialTimeout,
		RequestTimeout: agentsDeliverRequestTimeout,
	})
}

func agentDeliverTargetLabel(msg agentMessage) string {
	if msg.Target.Type == agentTargetAgent {
		return msg.Target.Value
	}
	return msg.Target.Type + ":" + msg.Target.Value
}

func storePendingOutcome(msg agentMessage, errText string) []agentDeliveryOutcome {
	return []agentDeliveryOutcome{{
		ReceiverID: agentDeliverTargetLabel(msg),
		Channel:    agentDeliveryChannelStorePending,
		Status:     agentDeliveryChannelStorePending,
		Error:      errText,
	}}
}

// DeliverAgentMessage performs a best-effort, non-auto-starting live push to
// a running session host after a message has been written to the store.
// When the host is not running or has no matching session, it returns a single
// "store-pending" outcome with no error so external sessions receive the
// message via hook, MCP note, or read.
func DeliverAgentMessage(ctx context.Context, cfg agentsConfig, msg agentMessage) []agentDeliveryOutcome {
	if ctx == nil {
		ctx = context.Background()
	}
	client, err := agentsDeliverClientFactory()
	if err != nil {
		return storePendingOutcome(msg, redactAgentMessageText(err.Error()))
	}
	reqCtx, cancel := context.WithTimeout(ctx, agentsDeliverRequestTimeout)
	defer cancel()

	params := sessionhost.IPCDeliverParams{
		MessagesDir: cfg.MessagesDir,
		MsgID:       msg.ID,
		At:          msg.At,
		Kind:        msg.Kind,
		TargetType:  msg.Target.Type,
		TargetValue: msg.Target.Value,
		SenderID:    msg.Sender.ID,
		SenderName:  msg.Sender.Name,
		SenderProg:  msg.Sender.Program,
		SenderProj:  msg.Sender.Project,
		SenderTkt:   msg.Sender.Ticket,
		Authority:   msg.Authority,
		Text:        msg.Text,
		Ticket:      msg.Ticket,
		Paths:       msg.Paths,
		ExpiresAt:   msg.ExpiresAt,
	}

	res, err := client.Deliver(reqCtx, params)
	if err != nil {
		if errors.Is(err, sessionhost.ErrHostNotRunning) {
			return storePendingOutcome(msg, "")
		}
		return storePendingOutcome(msg, redactAgentMessageText(err.Error()))
	}
	if !res.HostRunning || res.Matched == 0 || len(res.Outcomes) == 0 {
		return storePendingOutcome(msg, "")
	}

	targetLabel := agentDeliverTargetLabel(msg)
	out := make([]agentDeliveryOutcome, 0, len(res.Outcomes))
	for _, o := range res.Outcomes {
		receiverID := strings.TrimSpace(o.ReceiverID)
		if receiverID == "" {
			receiverID = targetLabel
		}
		channel := agentDeliveryChannelStorePending
		if o.Status == sessionhost.DeliverStatusDelivered ||
			(o.Status == sessionhost.DeliverStatusAlreadyDelivered && o.Via == sessionhost.DeliveryViaSessionHost) {
			channel = agentDeliveryChannelSessionHost
		}
		out = append(out, agentDeliveryOutcome{
			ReceiverID:   receiverID,
			SessionID:    o.SessionID,
			Channel:      channel,
			Status:       o.Status,
			Via:          o.Via,
			DeliveryMode: string(o.DeliveryMode),
			Interrupted:  o.Interrupted,
			Paused:       o.Paused,
			PausedUntil:  o.PausedUntil,
			Error:        redactAgentMessageText(o.Error),
		})
	}
	return out
}

func deliverAgentMessage(cfg agentsConfig, msg agentMessage) []agentDeliveryOutcome {
	return DeliverAgentMessage(context.Background(), cfg, msg)
}
