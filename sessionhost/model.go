package sessionhost

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"strings"
	"time"
)

// State describes the lifecycle state of a managed session.
type State string

const (
	StateWorking      State = "working"
	StateWaitingInput State = "waiting_input"
	StateEnded        State = "ended"
	StateFailed       State = "failed"
)

// ValidState reports whether s is one of the defined session states.
func ValidState(s State) bool {
	switch s {
	case StateWorking, StateWaitingInput, StateEnded, StateFailed:
		return true
	default:
		return false
	}
}

// IsTerminal reports whether the session has finished running.
func (s State) IsTerminal() bool {
	return s == StateEnded || s == StateFailed
}

// SessionInfo is the public metadata record for a session. It intentionally
// omits environment variable values so secrets are never persisted or listed.
type SessionInfo struct {
	ID                   string    `json:"id"`
	Profile              string    `json:"profile"`
	Program              string    `json:"program"`
	Model                string    `json:"model,omitempty"`
	Cwd                  string    `json:"cwd,omitempty"`
	Title                string    `json:"title,omitempty"`
	StartedAt            time.Time `json:"startedAt"`
	LastOutputAt         time.Time `json:"lastOutputAt,omitzero"`
	LastOutputAgeSeconds int64     `json:"lastOutputAgeSeconds"`
	State                State     `json:"state"`
	ExitCode             *int      `json:"exitCode,omitempty"`
	StopReason           string    `json:"stopReason,omitempty"`
	ParentSessionID      string    `json:"parentSessionId,omitempty"`
	Depth                int       `json:"depth"`
	Slots                []string  `json:"slots,omitempty"`
	LogPath              string    `json:"logPath,omitempty"`
	AgentID              string    `json:"agentId,omitempty"`
	Project              string    `json:"project,omitempty"`
	Ticket               string    `json:"ticket,omitempty"`
	Paused               bool      `json:"paused,omitempty"`
	PausedUntil          time.Time `json:"pausedUntil,omitzero"`
	PauseMsgID           string    `json:"pauseMsgId,omitempty"`
	PauseSender          string    `json:"pauseSender,omitempty"`
}

// WithAge returns a copy of info with LastOutputAgeSeconds computed against now.
// When LastOutputAt is zero, StartedAt is used as the reference timestamp.
func (info SessionInfo) WithAge(now time.Time) SessionInfo {
	ref := info.LastOutputAt
	if ref.IsZero() {
		ref = info.StartedAt
	}
	if ref.IsZero() {
		info.LastOutputAgeSeconds = 0
		return info
	}
	age := int64(now.Sub(ref) / time.Second)
	if age < 0 {
		age = 0
	}
	info.LastOutputAgeSeconds = age
	return info
}

// GenerateSessionID returns a fresh cryptographically random session identifier.
func GenerateSessionID() (string, error) {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", err
	}
	return "sess-" + hex.EncodeToString(buf[:]), nil
}

// ValidateSessionID checks that id is safe to use in file names and IPC names.
func ValidateSessionID(id string) error {
	if id == "" {
		return errors.New("session id must not be empty")
	}
	if len(id) > 128 {
		return errors.New("session id must be at most 128 characters")
	}
	if strings.Contains(id, "..") {
		return errors.New("session id must not contain '..'")
	}
	if strings.HasPrefix(id, ".") || strings.HasPrefix(id, "-") || strings.HasSuffix(id, ".") {
		return errors.New("session id must not start with '.' or '-' or end with '.'")
	}
	for i := 0; i < len(id); i++ {
		ch := id[i]
		if !((ch >= 'A' && ch <= 'Z') || (ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') || ch == '.' || ch == '_' || ch == '-') {
			return errors.New("session id must contain only ASCII letters, digits, '.', '_', or '-'")
		}
	}
	if isWindowsReservedName(id) {
		return errors.New("session id must not be a reserved device name")
	}
	return nil
}

func isWindowsReservedName(id string) bool {
	base := id
	if dot := strings.IndexByte(base, '.'); dot >= 0 {
		base = base[:dot]
	}
	switch strings.ToUpper(base) {
	case "CON", "PRN", "AUX", "NUL",
		"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return true
	default:
		return false
	}
}
