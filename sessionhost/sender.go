package sessionhost

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// SenderRole identifies who originated a message sent to a managed session.
type SenderRole string

const (
	// SenderRoleOwner marks a message authored by the human owner.
	SenderRoleOwner SenderRole = "owner"
	// SenderRoleAgent marks a message authored by another agent process.
	SenderRoleAgent SenderRole = "agent"
)

// ValidSenderRole reports whether role is a recognized sender role.
func ValidSenderRole(role SenderRole) bool {
	return role == SenderRoleOwner || role == SenderRoleAgent
}

// DeliveryMode reports how a wire adapter delivered a message to a session.
type DeliveryMode string

const (
	// DeliveryImmediate means the adapter delivered the message immediately
	// (either starting a new turn while idle or steering an active turn).
	DeliveryImmediate DeliveryMode = "immediate"
	// DeliveryMidTurn means the message was injected into the active turn to be
	// delivered after the current tool call completes.
	DeliveryMidTurn DeliveryMode = "mid_turn"
	// DeliveryNextTurn means the message was queued for the next turn.
	DeliveryNextTurn DeliveryMode = "next_turn"
	// DeliveryPaused records a bounded pause event without burning a turn.
	DeliveryPaused DeliveryMode = "paused"
)

// MessageAttribution identifies the sender and role recorded for a message.
type MessageAttribution struct {
	Sender     string     `json:"sender"`
	SenderRole SenderRole `json:"senderRole"`
}

// MessageRecord records sender attribution and delivery timing for a message
// sent into a session. It intentionally omits message body text so secrets
// are not duplicated in session metadata.
type MessageRecord struct {
	Sender       string       `json:"sender"`
	SenderRole   SenderRole   `json:"senderRole"`
	DeliveryMode DeliveryMode `json:"deliveryMode"`
	SentAt       time.Time    `json:"sentAt"`
}

// Redacted returns a copy of r with Sender masked via RedactText.
func (r MessageRecord) Redacted(extraSecrets ...string) MessageRecord {
	r.Sender = RedactText(r.Sender, extraSecrets...)
	return r
}

// ValidateAndFormatMessage validates sender attribution and message text, then
// returns the normalized attribution and wire-ready text. Agent-originated
// messages are framed explicitly so they are never presented as the owner's
// word.
func ValidateAndFormatMessage(sender string, role SenderRole, text string) (MessageAttribution, string, error) {
	if !ValidSenderRole(role) {
		return MessageAttribution{}, "", fmt.Errorf("invalid senderRole %q: expected %q or %q", role, SenderRoleOwner, SenderRoleAgent)
	}
	trimmedSender := strings.TrimSpace(sender)
	if hasControlChar(trimmedSender) {
		return MessageAttribution{}, "", errors.New("sender must not contain control characters")
	}
	if len(trimmedSender) > 128 {
		return MessageAttribution{}, "", errors.New("sender must be at most 128 characters")
	}
	if trimmedSender == "" {
		if role == SenderRoleOwner {
			trimmedSender = string(SenderRoleOwner)
		} else {
			trimmedSender = string(SenderRoleAgent)
		}
	}
	if strings.ContainsRune(text, 0) {
		return MessageAttribution{}, "", errors.New("message text must not contain NUL bytes")
	}
	if strings.TrimSpace(text) == "" {
		return MessageAttribution{}, "", errors.New("message text must not be empty")
	}

	attr := MessageAttribution{
		Sender:     trimmedSender,
		SenderRole: role,
	}
	if role == SenderRoleAgent {
		return attr, fmt.Sprintf("[Message from agent %q (not the owner)]: %s", trimmedSender, text), nil
	}
	return attr, text, nil
}
