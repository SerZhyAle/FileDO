package sessionhost

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// SlotHolder identifies a session currently occupying a named slot.
type SlotHolder struct {
	SessionID string    `json:"sessionId"`
	Profile   string    `json:"profile,omitempty"`
	Title     string    `json:"title,omitempty"`
	StartedAt time.Time `json:"startedAt"`
}

// SlotState is a read-only point-in-time snapshot of one configured slot.
type SlotState struct {
	Name    string       `json:"name"`
	Limit   int          `json:"limit"`
	Used    int          `json:"used"`
	Free    int          `json:"free"`
	Holders []SlotHolder `json:"holders"`
}

// FullSlotDetail describes a slot that prevented acquisition and lists its holders.
type FullSlotDetail struct {
	Name    string       `json:"name"`
	Limit   int          `json:"limit"`
	Used    int          `json:"used"`
	Holders []SlotHolder `json:"holders"`
}

// SlotFullError is returned when one or more requested slots are at capacity.
type SlotFullError struct {
	FullSlots []FullSlotDetail `json:"fullSlots"`
	Waited    time.Duration    `json:"-"`
	WaitedMs  int64            `json:"waitedMs,omitempty"`
	TimedOut  bool             `json:"timedOut,omitempty"`
}

// Error formats a human-readable summary of all full slots and their holders.
func (e *SlotFullError) Error() string {
	if e == nil || len(e.FullSlots) == 0 {
		return "requested slot is full"
	}
	parts := make([]string, 0, len(e.FullSlots))
	for _, s := range e.FullSlots {
		holderText := formatSlotHolders(s.Holders)
		if holderText != "" {
			parts = append(parts, fmt.Sprintf("%s (%d/%d held by %s)", s.Name, s.Used, s.Limit, holderText))
		} else {
			parts = append(parts, fmt.Sprintf("%s (%d/%d)", s.Name, s.Used, s.Limit))
		}
	}
	msg := "slot full: " + strings.Join(parts, "; ")
	if e.TimedOut {
		if e.Waited > 0 {
			msg += fmt.Sprintf(" (timed out after %s)", e.Waited.Round(time.Millisecond))
		} else {
			msg += " (timed out)"
		}
	}
	return msg
}

// IsSlotFull reports whether err is (or wraps) a *SlotFullError.
func IsSlotFull(err error) (*SlotFullError, bool) {
	var sfe *SlotFullError
	if errors.As(err, &sfe) {
		return sfe, true
	}
	return nil, false
}

func formatSlotHolders(holders []SlotHolder) string {
	if len(holders) == 0 {
		return ""
	}
	parts := make([]string, 0, len(holders))
	for _, h := range holders {
		label := h.SessionID
		var meta []string
		if h.Profile != "" {
			meta = append(meta, h.Profile)
		}
		if h.Title != "" {
			meta = append(meta, h.Title)
		}
		if len(meta) > 0 {
			label += " [" + strings.Join(meta, ": ") + "]"
		}
		parts = append(parts, label)
	}
	return strings.Join(parts, ", ")
}

type slotBucket struct {
	name    string
	limit   int
	holders []SlotHolder
	removed bool
}

// SlotManager coordinates atomic all-or-nothing acquisition and release of
// named session slots with bounded waiting and wake-up on release.
type SlotManager struct {
	mu           sync.Mutex
	maxWait      time.Duration
	slots        map[string]*slotBucket
	slotOrder    []string
	sessionSlots map[string][]string
	notify       chan struct{}
}

// NewSlotManager creates a SlotManager from configured slot limits and wait cap.
// A negative maxWait selects DefaultMaxSlotWaitSeconds; values above
// MaxAllowedSlotWaitSeconds are capped; 0 disables waiting.
func NewSlotManager(limits map[string]int, maxWait time.Duration) (*SlotManager, error) {
	normalized, err := validateSlotLimits(limits)
	if err != nil {
		return nil, err
	}
	m := &SlotManager{
		maxWait:      normalizeMaxWait(maxWait),
		slots:        make(map[string]*slotBucket, len(normalized)),
		slotOrder:    make([]string, 0, len(normalized)),
		sessionSlots: make(map[string][]string),
		notify:       make(chan struct{}),
	}
	for norm, entry := range normalized {
		m.slots[norm] = &slotBucket{
			name:  entry.name,
			limit: entry.limit,
		}
		m.slotOrder = append(m.slotOrder, norm)
	}
	sort.Strings(m.slotOrder)
	return m, nil
}

type normalizedSlotLimit struct {
	name  string
	limit int
}

func validateSlotLimits(limits map[string]int) (map[string]normalizedSlotLimit, error) {
	if len(limits) == 0 {
		return nil, nil
	}
	keys := make([]string, 0, len(limits))
	for k := range limits {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	out := make(map[string]normalizedSlotLimit, len(limits))
	for _, rawName := range keys {
		if err := ValidateSlotName(rawName); err != nil {
			return nil, fmt.Errorf("invalid slot name %q: %w", rawName, err)
		}
		limit := limits[rawName]
		if limit < 1 || limit > MaxAllowedSlotLimit {
			return nil, fmt.Errorf("invalid limit %d for slot %q: must be between 1 and %d", limit, rawName, MaxAllowedSlotLimit)
		}
		norm := strings.ToLower(rawName)
		if prev, dup := out[norm]; dup {
			return nil, fmt.Errorf("duplicate slot name %q (conflicts with %q); slot names must be unique ignoring case", rawName, prev.name)
		}
		out[norm] = normalizedSlotLimit{name: rawName, limit: limit}
	}
	return out, nil
}

func normalizeMaxWait(d time.Duration) time.Duration {
	if d < 0 {
		return time.Duration(DefaultMaxSlotWaitSeconds) * time.Second
	}
	capWait := time.Duration(MaxAllowedSlotWaitSeconds) * time.Second
	if d > capWait {
		return capWait
	}
	return d
}

// Acquire atomically reserves all named slots for holder. If any requested
// slot is full, no slots are taken. When wait > 0 (capped to maxWait), Acquire
// waits until slots free up, ctx is cancelled, or the wait deadline expires.
func (m *SlotManager) Acquire(ctx context.Context, holder SlotHolder, slotNames []string, wait time.Duration) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(slotNames) == 0 {
		return nil
	}
	if err := ValidateSessionID(holder.SessionID); err != nil {
		return fmt.Errorf("invalid holder session id: %w", err)
	}
	holder.Profile = RedactText(strings.TrimSpace(holder.Profile))
	holder.Title = RedactText(strings.TrimSpace(holder.Title))
	if holder.StartedAt.IsZero() {
		holder.StartedAt = time.Now().UTC()
	}

	m.mu.Lock()
	effWait := wait
	if effWait < 0 {
		effWait = 0
	}
	if effWait > m.maxWait {
		effWait = m.maxWait
	}

	keys, err := m.resolveKeysLocked(slotNames)
	if err != nil {
		m.mu.Unlock()
		return err
	}
	if _, exists := m.sessionSlots[holder.SessionID]; exists {
		m.mu.Unlock()
		return fmt.Errorf("session %q already holds slots", holder.SessionID)
	}

	full := m.tryAcquireLocked(holder, keys)
	if len(full) == 0 {
		m.mu.Unlock()
		return nil
	}
	if effWait <= 0 {
		m.mu.Unlock()
		return &SlotFullError{FullSlots: full}
	}

	waitStart := time.Now()
	timer := time.NewTimer(effWait)
	defer timer.Stop()

	for {
		ch := m.notify
		m.mu.Unlock()

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			m.mu.Lock()
			if err := m.recheckWaitLocked(holder.SessionID, keys); err != nil {
				m.mu.Unlock()
				return err
			}
			full = m.tryAcquireLocked(holder, keys)
			m.mu.Unlock()
			if len(full) == 0 {
				return nil
			}
			waited := time.Since(waitStart)
			return &SlotFullError{
				FullSlots: full,
				Waited:    waited,
				WaitedMs:  waited.Milliseconds(),
				TimedOut:  true,
			}
		case <-ch:
			m.mu.Lock()
			if err := m.recheckWaitLocked(holder.SessionID, keys); err != nil {
				m.mu.Unlock()
				return err
			}
			full = m.tryAcquireLocked(holder, keys)
			if len(full) == 0 {
				m.mu.Unlock()
				return nil
			}
		}
	}
}

func (m *SlotManager) recheckWaitLocked(sessionID string, keys []string) error {
	for _, k := range keys {
		b, ok := m.slots[k]
		if !ok || b.removed {
			return fmt.Errorf("slot %q was removed while waiting", k)
		}
	}
	if _, exists := m.sessionSlots[sessionID]; exists {
		return fmt.Errorf("session %q already holds slots", sessionID)
	}
	return nil
}

func (m *SlotManager) resolveKeysLocked(slotNames []string) ([]string, error) {
	seen := make(map[string]struct{}, len(slotNames))
	keys := make([]string, 0, len(slotNames))
	for _, raw := range slotNames {
		trimmed := strings.TrimSpace(raw)
		if err := ValidateSlotName(trimmed); err != nil {
			return nil, fmt.Errorf("invalid slot name %q: %w", raw, err)
		}
		norm := strings.ToLower(trimmed)
		b, ok := m.slots[norm]
		if !ok || b.removed {
			return nil, fmt.Errorf("unknown slot %q", trimmed)
		}
		if _, dup := seen[norm]; dup {
			continue
		}
		seen[norm] = struct{}{}
		keys = append(keys, norm)
	}
	sort.Strings(keys)
	return keys, nil
}

// tryAcquireLocked performs two-pass atomic acquisition across keys.
// Caller must hold m.mu.
func (m *SlotManager) tryAcquireLocked(holder SlotHolder, keys []string) []FullSlotDetail {
	var full []FullSlotDetail
	for _, k := range keys {
		b := m.slots[k]
		if len(b.holders) >= b.limit {
			full = append(full, FullSlotDetail{
				Name:    b.name,
				Limit:   b.limit,
				Used:    len(b.holders),
				Holders: cloneHoldersSorted(b.holders),
			})
		}
	}
	if len(full) > 0 {
		return full
	}
	for _, k := range keys {
		b := m.slots[k]
		b.holders = append(b.holders, holder)
	}
	recorded := make([]string, len(keys))
	copy(recorded, keys)
	m.sessionSlots[holder.SessionID] = recorded
	return nil
}

// Release frees all slots held by sessionID and wakes waiting callers.
// It is idempotent and returns true only if at least one slot was released.
func (m *SlotManager) Release(sessionID string) bool {
	m.mu.Lock()
	keys, ok := m.sessionSlots[sessionID]
	if !ok {
		m.mu.Unlock()
		return false
	}
	delete(m.sessionSlots, sessionID)
	for _, k := range keys {
		b, exists := m.slots[k]
		if !exists {
			continue
		}
		filtered := b.holders[:0]
		for _, h := range b.holders {
			if h.SessionID != sessionID {
				filtered = append(filtered, h)
			}
		}
		// Zero trailing element so released holder strings can be collected.
		for i := len(filtered); i < len(b.holders); i++ {
			b.holders[i] = SlotHolder{}
		}
		b.holders = filtered
		if b.removed && len(b.holders) == 0 {
			delete(m.slots, k)
		}
	}
	m.broadcastLocked()
	m.mu.Unlock()
	return true
}

// Snapshot returns a read-only copy of all configured (non-removed) slots and
// their current holders, sorted by slot name.
func (m *SlotManager) Snapshot() []SlotState {
	m.mu.Lock()
	defer m.mu.Unlock()

	out := make([]SlotState, 0, len(m.slotOrder))
	for _, norm := range m.slotOrder {
		b, ok := m.slots[norm]
		if !ok || b.removed {
			continue
		}
		used := len(b.holders)
		free := b.limit - used
		if free < 0 {
			free = 0
		}
		out = append(out, SlotState{
			Name:    b.name,
			Limit:   b.limit,
			Used:    used,
			Free:    free,
			Holders: cloneHoldersSorted(b.holders),
		})
	}
	return out
}

// HeldSlots returns the sorted canonical names of slots currently held by sessionID.
func (m *SlotManager) HeldSlots(sessionID string) []string {
	m.mu.Lock()
	defer m.mu.Unlock()

	keys, ok := m.sessionSlots[sessionID]
	if !ok || len(keys) == 0 {
		return nil
	}
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		if b, exists := m.slots[k]; exists {
			out = append(out, b.name)
		} else {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

// Reconfigure updates slot limits and maxWait while preserving active holders.
// Removed slots with active holders stop accepting new acquisitions and are
// pruned once their holders release. Waiters are woken up after reconfiguration.
func (m *SlotManager) Reconfigure(limits map[string]int, maxWait time.Duration) error {
	normalized, err := validateSlotLimits(limits)
	if err != nil {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	m.maxWait = normalizeMaxWait(maxWait)

	for norm, b := range m.slots {
		if entry, keep := normalized[norm]; keep {
			b.name = entry.name
			b.limit = entry.limit
			b.removed = false
			continue
		}
		if len(b.holders) == 0 {
			delete(m.slots, norm)
		} else {
			b.removed = true
			b.limit = 0
		}
	}

	order := make([]string, 0, len(normalized))
	for norm, entry := range normalized {
		if _, exists := m.slots[norm]; !exists {
			m.slots[norm] = &slotBucket{
				name:  entry.name,
				limit: entry.limit,
			}
		}
		order = append(order, norm)
	}
	sort.Strings(order)
	m.slotOrder = order
	m.broadcastLocked()
	return nil
}

func (m *SlotManager) broadcastLocked() {
	close(m.notify)
	m.notify = make(chan struct{})
}

func cloneHoldersSorted(src []SlotHolder) []SlotHolder {
	out := make([]SlotHolder, len(src))
	copy(out, src)
	sort.Slice(out, func(i, j int) bool {
		if !out[i].StartedAt.Equal(out[j].StartedAt) {
			return out[i].StartedAt.Before(out[j].StartedAt)
		}
		return out[i].SessionID < out[j].SessionID
	})
	return out
}
