package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/windows"
)

const (
	devicesLeasesStatusOK            = "ok"
	devicesLeasesStatusNotConfigured = "not-configured"
	devicesLeasesStatusUnknown       = "unknown"

	devicesUseFree    = "free"
	devicesUseInUse   = "in-use"
	devicesUseUnknown = "unknown"

	devicesOwnerAliveYes     = "yes"
	devicesOwnerAliveNo      = "no"
	devicesOwnerAliveUnknown = "unknown"

	deviceLeaseProcessStartSkew = time.Minute
	windowsStillActiveExitCode  = 259
	unixMillisThreshold         = int64(100_000_000_000)
)

// deviceLease holds the parsed read-only view of one schema-1 lease JSON file.
// FileDO never creates, modifies, renews, sweeps, or removes lease files here.
type deviceLease struct {
	ID                     string `json:"id"`
	SessionID              string `json:"sessionId,omitempty"`
	Holder                 string `json:"holder,omitempty"`
	Project                string `json:"project,omitempty"`
	Host                   string `json:"host,omitempty"`
	PID                    int    `json:"pid,omitempty"`
	Reason                 string `json:"reason,omitempty"`
	ClaimedAt              string `json:"claimedAt,omitempty"`
	LastSeenAt             string `json:"lastSeenAt,omitempty"`
	LastActivityAt         string `json:"lastActivityAt,omitempty"`
	LastActivityAgeSeconds *int64 `json:"lastActivityAgeSeconds,omitempty"`
	OwnerProcessAlive      string `json:"ownerProcessAlive"`

	transcriptPath string
	claimedTime    time.Time
	lastSeenTime   time.Time
	lastActivity   time.Time
}

// deviceLeaseStore is the result of one strictly read-only pass over devices.leasesDir.
type deviceLeaseStore struct {
	Status          string
	UnreadableCount int
	ByID            map[string]deviceLease
}

type leaseProcessProbeResult struct {
	running    bool
	hasStart   bool
	startedAt  time.Time
	startTicks int64
}

var (
	devicesLeaseNowFn          = func() time.Time { return time.Now().UTC() }
	devicesLeaseProbeProcessFn = probeLeaseProcessWindows
	devicesLeaseStatModTimeFn  = statFileModTimeReadOnly
)

// loadDeviceLeases reads schema-1 JSON lease files from leasesDir strictly read-only.
// It degrades fail-closed: unconfigured -> "not-configured"; missing, non-directory,
// unreadable directory, or any unreadable/corrupt .json file -> "unknown".
func loadDeviceLeases(leasesDir string) deviceLeaseStore {
	dir := strings.TrimSpace(leasesDir)
	if dir == "" {
		return deviceLeaseStore{Status: devicesLeasesStatusNotConfigured}
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return deviceLeaseStore{Status: devicesLeasesStatusUnknown}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return deviceLeaseStore{Status: devicesLeasesStatusUnknown}
	}
	now := devicesLeaseNowFn().UTC()
	store := deviceLeaseStore{
		ByID: make(map[string]deviceLease, len(entries)),
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.EqualFold(filepath.Ext(name), ".json") {
			continue
		}
		fullPath := filepath.Join(dir, name)
		data, rerr := os.ReadFile(fullPath)
		if rerr != nil {
			store.UnreadableCount++
			continue
		}
		lease, perr := parseDeviceLease(data, now)
		if perr != nil {
			store.UnreadableCount++
			continue
		}
		key := strings.ToLower(lease.ID)
		if existing, exists := store.ByID[key]; exists {
			if !lease.lastActivity.After(existing.lastActivity) {
				continue
			}
		}
		store.ByID[key] = lease
	}
	if store.UnreadableCount > 0 {
		store.Status = devicesLeasesStatusUnknown
	} else {
		store.Status = devicesLeasesStatusOK
	}
	return store
}

type rawDeviceLease struct {
	Schema             json.RawMessage `json:"schema"`
	ID                 json.RawMessage `json:"id"`
	SessionID          string          `json:"sessionId"`
	Holder             string          `json:"holder"`
	Project            string          `json:"project"`
	Host               string          `json:"host"`
	PID                json.RawMessage `json:"pid"`
	Reason             string          `json:"reason"`
	ClaimedAt          json.RawMessage `json:"claimedAt"`
	LastSeenAt         json.RawMessage `json:"lastSeenAt"`
	TranscriptPath     string          `json:"transcriptPath"`
	OwnerPID           json.RawMessage `json:"ownerPid"`
	OwnerPIDStartTicks json.RawMessage `json:"ownerPidStartTicks"`
}

func parseDeviceLease(data []byte, now time.Time) (deviceLease, error) {
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF}))
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return deviceLease{}, errors.New("expected JSON object")
	}
	var raw rawDeviceLease
	if err := json.Unmarshal(trimmed, &raw); err != nil {
		return deviceLease{}, err
	}
	if len(bytes.TrimSpace(raw.Schema)) == 0 {
		return deviceLease{}, errors.New("missing schema")
	}
	schema, err := parseJSONIntField(raw.Schema, "schema")
	if err != nil || schema != 1 {
		return deviceLease{}, errors.New("unsupported schema")
	}
	if len(bytes.TrimSpace(raw.ID)) == 0 {
		return deviceLease{}, errors.New("missing id")
	}
	id, err := parseJSONStringField(raw.ID, "id")
	if err != nil {
		return deviceLease{}, err
	}
	id = strings.TrimSpace(id)
	if id == "" || hasControlChar(id) {
		return deviceLease{}, errors.New("invalid id")
	}

	var pid int
	if rp := bytes.TrimSpace(raw.PID); len(rp) > 0 && !bytes.Equal(rp, []byte("null")) {
		parsedPID, perr := parseJSONIntField(rp, "pid")
		if perr != nil {
			return deviceLease{}, perr
		}
		if parsedPID > 0 {
			pid = parsedPID
		}
	}

	ownerPID, err := parseOptionalJSONInt64(raw.OwnerPID)
	if err != nil {
		return deviceLease{}, err
	}
	ownerStartTicks, err := parseOptionalJSONInt64(raw.OwnerPIDStartTicks)
	if err != nil {
		return deviceLease{}, err
	}

	claimedTime, hasClaimed, err := parseLeaseTimestamp(raw.ClaimedAt)
	if err != nil {
		return deviceLease{}, err
	}
	lastSeenTime, hasLastSeen, err := parseLeaseTimestamp(raw.LastSeenAt)
	if err != nil {
		return deviceLease{}, err
	}

	lease := deviceLease{
		ID:             id,
		SessionID:      strings.TrimSpace(raw.SessionID),
		Holder:         strings.TrimSpace(raw.Holder),
		Project:        strings.TrimSpace(raw.Project),
		Host:           strings.TrimSpace(raw.Host),
		PID:            pid,
		Reason:         raw.Reason,
		transcriptPath: strings.TrimSpace(raw.TranscriptPath),
	}
	if hasClaimed {
		lease.claimedTime = claimedTime
		lease.ClaimedAt = claimedTime.Format(time.RFC3339)
	}
	if hasLastSeen {
		lease.lastSeenTime = lastSeenTime
		lease.LastSeenAt = lastSeenTime.Format(time.RFC3339)
	}

	latest := time.Time{}
	if hasLastSeen {
		latest = lastSeenTime
	}
	if hasClaimed && claimedTime.After(latest) {
		latest = claimedTime
	}
	if lease.transcriptPath != "" {
		if mt, ok := devicesLeaseStatModTimeFn(lease.transcriptPath); ok {
			mt = mt.UTC()
			if mt.After(latest) {
				latest = mt
			}
		}
	}
	if !latest.IsZero() {
		lease.lastActivity = latest
		lease.LastActivityAt = latest.Format(time.RFC3339)
		age := int64(now.Sub(latest) / time.Second)
		if age < 0 {
			age = 0
		}
		lease.LastActivityAgeSeconds = &age
	}

	// ownerPid names the agent itself; pid is only the process that wrote the
	// file, which for a FileDO claim has already ended.
	if ownerPID > 0 {
		lease.OwnerProcessAlive = evaluateLeaseOwnerPIDAlive(int(ownerPID), ownerStartTicks, lease.claimedTime)
	} else {
		lease.OwnerProcessAlive = evaluateLeaseOwnerAlive(lease.PID, lease.claimedTime)
	}
	return lease, nil
}

func parseLeaseTimestamp(raw json.RawMessage) (time.Time, bool, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return time.Time{}, false, nil
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return time.Time{}, false, err
		}
		s = strings.TrimSpace(s)
		if s == "" {
			return time.Time{}, false, nil
		}
		if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
			return t.UTC(), true, nil
		}
		if t, err := time.Parse(time.RFC3339, s); err == nil {
			return t.UTC(), true, nil
		}
		return time.Time{}, false, errors.New("invalid timestamp string")
	}
	if bytes.ContainsAny(trimmed, ".eE") {
		return time.Time{}, false, errors.New("non-integer timestamp")
	}
	n, err := strconv.ParseInt(string(trimmed), 10, 64)
	if err != nil || n <= 0 {
		return time.Time{}, false, errors.New("invalid numeric timestamp")
	}
	if n >= unixMillisThreshold {
		return time.UnixMilli(n).UTC(), true, nil
	}
	return time.Unix(n, 0).UTC(), true, nil
}

func statFileModTimeReadOnly(path string) (time.Time, bool) {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return time.Time{}, false
	}
	return info.ModTime().UTC(), true
}

func evaluateLeaseOwnerAlive(pid int, claimedAt time.Time) string {
	if pid <= 0 {
		return devicesOwnerAliveUnknown
	}
	res, err := devicesLeaseProbeProcessFn(pid)
	if err != nil {
		return devicesOwnerAliveUnknown
	}
	if !res.running {
		return devicesOwnerAliveNo
	}
	if claimedAt.IsZero() || !res.hasStart {
		return devicesOwnerAliveUnknown
	}
	if res.startedAt.After(claimedAt.Add(deviceLeaseProcessStartSkew)) {
		return devicesOwnerAliveNo
	}
	return devicesOwnerAliveYes
}

// evaluateLeaseOwnerPIDAlive judges the ownerPid of a lease. With start ticks
// the running process must be the very one that was recorded.
func evaluateLeaseOwnerPIDAlive(pid int, startTicks int64, claimedAt time.Time) string {
	if startTicks <= 0 {
		return evaluateLeaseOwnerAlive(pid, claimedAt)
	}
	res, err := devicesLeaseProbeProcessFn(pid)
	switch {
	case err != nil:
		return devicesOwnerAliveUnknown
	case !res.running:
		return devicesOwnerAliveNo
	case !res.hasStart || res.startTicks <= 0:
		return devicesOwnerAliveUnknown
	case res.startTicks != startTicks:
		return devicesOwnerAliveNo
	}
	return devicesOwnerAliveYes
}

func probeLeaseProcessWindows(pid int) (leaseProcessProbeResult, error) {
	if pid <= 0 {
		return leaseProcessProbeResult{}, errors.New("invalid pid")
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
			return leaseProcessProbeResult{running: false}, nil
		}
		return leaseProcessProbeResult{}, err
	}
	defer windows.CloseHandle(h)

	var exitCode uint32
	if err := windows.GetExitCodeProcess(h, &exitCode); err != nil {
		return leaseProcessProbeResult{}, err
	}
	if exitCode != windowsStillActiveExitCode {
		return leaseProcessProbeResult{running: false}, nil
	}

	var created, exited, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &created, &exited, &kernel, &user); err != nil {
		return leaseProcessProbeResult{}, err
	}
	if exited.LowDateTime != 0 || exited.HighDateTime != 0 {
		return leaseProcessProbeResult{running: false}, nil
	}
	if created.LowDateTime == 0 && created.HighDateTime == 0 {
		return leaseProcessProbeResult{running: true, hasStart: false}, nil
	}
	return leaseProcessProbeResult{
		running:    true,
		hasStart:   true,
		startedAt:  time.Unix(0, created.Nanoseconds()).UTC(),
		startTicks: int64(created.HighDateTime)<<32 | int64(created.LowDateTime),
	}, nil
}

func normalizeAVDLeaseKey(avd string) string {
	trimmed := strings.TrimSpace(avd)
	if trimmed == "" {
		return ""
	}
	if len(trimmed) >= 4 && strings.EqualFold(trimmed[:4], "avd:") {
		return trimmed
	}
	return "avd:" + trimmed
}

func appendUniqueLeaseKey(out []string, seen map[string]struct{}, key string) []string {
	k := strings.TrimSpace(key)
	if k == "" {
		return out
	}
	norm := strings.ToLower(k)
	if _, exists := seen[norm]; exists {
		return out
	}
	seen[norm] = struct{}{}
	return append(out, k)
}

func leaseKeysForRemoteHost(h remoteHost, runtimeSerial, runtimeAVD string) []string {
	seen := make(map[string]struct{}, 6)
	var out []string
	kind := h.Kind
	if kind == "" {
		kind = remoteHostKindWindows
	}
	if kind == remoteHostKindWindows {
		if key := strings.TrimSpace(h.LeaseKey); key != "" {
			return appendUniqueLeaseKey(out, seen, key)
		}
		name := strings.TrimSpace(h.Name)
		if name == "" {
			return nil
		}
		if len(name) >= 5 && strings.EqualFold(name[:5], "node:") {
			out = appendUniqueLeaseKey(out, seen, name)
			out = appendUniqueLeaseKey(out, seen, name[5:])
			return out
		}
		out = appendUniqueLeaseKey(out, seen, "node:"+name)
		out = appendUniqueLeaseKey(out, seen, name)
		return out
	}
	out = appendUniqueLeaseKey(out, seen, h.LeaseKey)
	out = appendUniqueLeaseKey(out, seen, h.Serial)
	out = appendUniqueLeaseKey(out, seen, runtimeSerial)
	out = appendUniqueLeaseKey(out, seen, normalizeAVDLeaseKey(h.AVD))
	out = appendUniqueLeaseKey(out, seen, normalizeAVDLeaseKey(runtimeAVD))
	out = appendUniqueLeaseKey(out, seen, normalizeAVDLeaseKey(h.Name))
	return out
}

func leaseKeysForUnconfiguredADB(serial, avd string) []string {
	seen := make(map[string]struct{}, 2)
	var out []string
	out = appendUniqueLeaseKey(out, seen, serial)
	out = appendUniqueLeaseKey(out, seen, normalizeAVDLeaseKey(avd))
	return out
}

func (s deviceLeaseStore) matchKeys(keys []string) (string, *deviceLease) {
	for _, key := range keys {
		norm := strings.ToLower(strings.TrimSpace(key))
		if norm == "" {
			continue
		}
		if lease, ok := s.ByID[norm]; ok {
			cp := lease
			return devicesUseInUse, &cp
		}
	}
	if s.Status == devicesLeasesStatusOK {
		return devicesUseFree, nil
	}
	return devicesUseUnknown, nil
}

func (s deviceLeaseStore) matchRemoteHost(h remoteHost, runtimeSerial, runtimeAVD string) (string, *deviceLease) {
	return s.matchKeys(leaseKeysForRemoteHost(h, runtimeSerial, runtimeAVD))
}

func (s deviceLeaseStore) matchUnconfiguredADB(serial, avd string) (string, *deviceLease) {
	return s.matchKeys(leaseKeysForUnconfiguredADB(serial, avd))
}
