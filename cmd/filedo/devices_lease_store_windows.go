//go:build windows

package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"filedo/fsx"

	"golang.org/x/sys/windows"
)

// DEVICE-LEASE 0.1 storage, locking, ownership, and sweep engine.
// Zero hardcoded device names, lease paths, or canon names exist here (rule 1).
// Read-only loadDeviceLeases in devices_leases_windows.go remains untouched.

const (
	deviceLeaseSchemaVersion      = 1
	deviceLeaseOwnerHoldSession   = "owner-hold"
	deviceLeaseLockFileName       = ".lease.lock"
	defaultDeviceLeaseLockTimeout = 30 * time.Second
	deviceLeaseLockPollInterval   = 10 * time.Millisecond
	deviceLeaseCorruptGrace       = 60 * time.Second
	deviceLeaseMaxKeyLen          = 96
	deviceLeaseMaxHolderLen       = 64
	dotnetToFiletimeTicksOffset   = int64(504911232000000000)

	deviceLeaseOutcomeClaimed     = "claimed"
	deviceLeaseOutcomeAlreadyMine = "already-mine"
	deviceLeaseOutcomeBusy        = "busy"
	deviceLeaseOutcomeReleased    = "released"
	deviceLeaseOutcomeAbsent      = "absent"
	deviceLeaseOutcomeRefused     = "refused"
	deviceLeaseOutcomeRenewed     = "renewed"
)

var (
	ErrDeviceLeasesNotConfigured = errors.New("device leases directory is not configured")
	ErrDeviceLeasesUnreadable    = errors.New("device leases directory is unreadable")
	ErrDeviceLeaseLockTimeout    = errors.New("device lease store stayed locked")
)

type deviceLeaseProcessProbe struct {
	Running    bool
	HasStart   bool
	StartedAt  time.Time
	StartTicks int64
}

var (
	devicesLeaseStoreNowFn          = func() time.Time { return time.Now().UTC() }
	devicesLeaseStoreProbeProcessFn = probeDeviceLeaseProcessWindows
	devicesLeaseStoreStatModTimeFn  = statFileModTimeReadOnly
)

type leaseFileStatus int

const (
	leaseFileValid leaseFileStatus = iota
	leaseFileCorrupt
	leaseFileUnknownSchema
	leaseFileInvalid
)

type deviceLeaseRecord struct {
	Schema             int    `json:"schema"`
	ID                 string `json:"id"`
	SessionID          string `json:"sessionId"`
	Holder             string `json:"holder"`
	Project            string `json:"project,omitempty"`
	Host               string `json:"host,omitempty"`
	PID                int    `json:"pid,omitempty"`
	Reason             string `json:"reason,omitempty"`
	ClaimedAt          int64  `json:"claimedAt"`
	LastSeenAt         int64  `json:"lastSeenAt"`
	TranscriptPath     string `json:"transcriptPath,omitempty"`
	OwnerPID           int    `json:"ownerPid,omitempty"`
	OwnerPIDStartTicks int64  `json:"ownerPidStartTicks,omitempty"`
}

type parsedDeviceLeaseFile struct {
	status       leaseFileStatus
	record       deviceLeaseRecord
	claimedTime  time.Time
	lastSeenTime time.Time
	hasLastSeen  bool
	rawSessionID string
}

// DeviceLeaseCallerOptions overrides identity resolution for claim/release/renew.
type DeviceLeaseCallerOptions struct {
	SessionID          string
	Holder             string
	Project            string
	Host               string
	Reason             string
	TranscriptPath     string
	OwnerPID           int   // <0 disables ownerPid, 0 resolves persistent ancestor host, >0 uses explicit PID
	OwnerPIDStartTicks int64 // optional raw Windows FILETIME ticks when OwnerPID > 0
	Getenv             func(string) string
	SelfPID            int
	Ancestors          func() ([]agentAncestorProcess, error)
}

// DeviceLeaseIdentity is the resolved caller ownership tuple and owner process metadata.
type DeviceLeaseIdentity struct {
	SessionID          string `json:"sessionId"`
	Holder             string `json:"holder"`
	Project            string `json:"project,omitempty"`
	Host               string `json:"host,omitempty"`
	PID                int    `json:"pid,omitempty"`
	OwnerPID           int    `json:"ownerPid,omitempty"`
	OwnerPIDStartTicks int64  `json:"ownerPidStartTicks,omitempty"`
	TranscriptPath     string `json:"transcriptPath,omitempty"`
	Reason             string `json:"reason,omitempty"`
}

// DeviceLeaseHolderSummary describes a blocking holder on busy/refused answers.
type DeviceLeaseHolderSummary struct {
	Key                    string `json:"key"`
	ExistingID             string `json:"existingId,omitempty"`
	SessionID              string `json:"sessionId,omitempty"`
	Holder                 string `json:"holder,omitempty"`
	Project                string `json:"project,omitempty"`
	Host                   string `json:"host,omitempty"`
	Reason                 string `json:"reason,omitempty"`
	ClaimedAt              int64  `json:"claimedAt,omitempty"`
	LastSeenAt             int64  `json:"lastSeenAt,omitempty"`
	LastActivityAgeSeconds *int64 `json:"lastActivityAgeSeconds,omitempty"`
	Message                string `json:"message,omitempty"`
}

type DeviceLeaseClaimOptions struct {
	Devices     remoteDevicesConfig
	HostsConfig remoteHostsConfig
	Agents      agentsConfig
	Caller      DeviceLeaseCallerOptions
	Targets     []string
	Any         bool
	LockTimeout time.Duration
	SkipSweep   bool
}

type DeviceLeaseClaimResult struct {
	Outcome     string                     `json:"outcome"`
	Claimed     []string                   `json:"claimed,omitempty"`
	Created     []string                   `json:"created,omitempty"`
	AlreadyMine []string                   `json:"alreadyMine,omitempty"`
	Busy        []DeviceLeaseHolderSummary `json:"busy,omitempty"`
	Swept       []string                   `json:"swept,omitempty"`
	Identity    DeviceLeaseIdentity        `json:"identity"`
}

type DeviceLeaseReleaseOptions struct {
	Devices             remoteDevicesConfig
	HostsConfig         remoteHostsConfig
	Agents              agentsConfig
	Caller              DeviceLeaseCallerOptions
	Targets             []string
	All                 bool
	ForceOwnerSessionID string
	LockTimeout         time.Duration
}

type DeviceLeaseReleaseResult struct {
	Outcome  string                     `json:"outcome"`
	Released []string                   `json:"released,omitempty"`
	Absent   []string                   `json:"absent,omitempty"`
	Refused  []DeviceLeaseHolderSummary `json:"refused,omitempty"`
}

type DeviceLeaseRenewOptions struct {
	Devices     remoteDevicesConfig
	HostsConfig remoteHostsConfig
	Agents      agentsConfig
	Caller      DeviceLeaseCallerOptions
	Targets     []string
	All         bool
	LockTimeout time.Duration
}

type DeviceLeaseRenewResult struct {
	Outcome string                     `json:"outcome"`
	Renewed []string                   `json:"renewed,omitempty"`
	Absent  []string                   `json:"absent,omitempty"`
	Refused []DeviceLeaseHolderSummary `json:"refused,omitempty"`
}

type DeviceLeaseSweepOptions struct {
	Devices     remoteDevicesConfig
	LockTimeout time.Duration
}

type DeviceLeaseSweepEntry struct {
	File   string `json:"file"`
	ID     string `json:"id,omitempty"`
	Reason string `json:"reason"`
}

type DeviceLeaseSweepResult struct {
	Removed        []DeviceLeaseSweepEntry `json:"removed,omitempty"`
	Kept           int                     `json:"kept"`
	SkippedUnknown int                     `json:"skippedUnknown"`
}

func isDeviceLeaseASCIIAlphaNum(c byte) bool {
	return (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
}

func isDeviceLeaseKeyChar(c byte) bool {
	return isDeviceLeaseASCIIAlphaNum(c) || c == '.' || c == '_' || c == ':' || c == '-'
}

// isValidDeviceLeaseKey enforces DEVICE-LEASE rule 2: ^[A-Za-z0-9][A-Za-z0-9._:-]{0,95}$.
func isValidDeviceLeaseKey(key string) bool {
	if len(key) == 0 || len(key) > deviceLeaseMaxKeyLen {
		return false
	}
	if !isDeviceLeaseASCIIAlphaNum(key[0]) {
		return false
	}
	for i := 1; i < len(key); i++ {
		if !isDeviceLeaseKeyChar(key[i]) {
			return false
		}
	}
	return true
}

// isValidDeviceLeaseHolder enforces DEVICE-LEASE rule 2: "" or ^[A-Za-z0-9][A-Za-z0-9._:-]{0,63}$.
func isValidDeviceLeaseHolder(holder string) bool {
	if holder == "" {
		return true
	}
	if len(holder) > deviceLeaseMaxHolderLen {
		return false
	}
	if !isDeviceLeaseASCIIAlphaNum(holder[0]) {
		return false
	}
	for i := 1; i < len(holder); i++ {
		if !isDeviceLeaseKeyChar(holder[i]) {
			return false
		}
	}
	return true
}

// deviceLeaseFileName maps a target key to its filename per DEVICE-LEASE rule 2.
func deviceLeaseFileName(key string) string {
	return strings.ReplaceAll(key, ":", "_") + ".json"
}

func deviceLeaseFilePath(leasesDir, key string) string {
	return filepath.Join(leasesDir, deviceLeaseFileName(key))
}

func isSameDeviceLeaseOwner(rec deviceLeaseRecord, sessionID, holder string) bool {
	return rec.SessionID == sessionID && strings.EqualFold(rec.Holder, holder)
}

func ancestorStartTicksToFiletime(dotnetTicks int64) int64 {
	if dotnetTicks > dotnetToFiletimeTicksOffset {
		return dotnetTicks - dotnetToFiletimeTicksOffset
	}
	return 0
}

// resolveDeviceLeaseTargetKey maps a configured host name, "adb:<serial>", or
// raw lease key to its canonical lease key and validates it against rule 2.
func resolveDeviceLeaseTargetKey(raw string, cfg remoteHostsConfig) (string, error) {
	want := strings.TrimSpace(raw)
	if want == "" {
		return "", errors.New("device lease target must not be empty")
	}
	if hasControlChar(want) {
		return "", fmt.Errorf("device lease target %q must not contain control characters", want)
	}

	var key string
	if len(want) >= 4 && strings.EqualFold(want[:4], "adb:") {
		serial := strings.TrimSpace(want[4:])
		if err := validateADBSerial(serial); err != nil {
			return "", fmt.Errorf("invalid Android serial in %q: %w", want, err)
		}
		for _, h := range cfg.Hosts {
			if h.Kind == remoteHostKindAndroid && h.Serial != "" && strings.EqualFold(h.Serial, serial) {
				if lk := strings.TrimSpace(h.LeaseKey); lk != "" {
					key = lk
					break
				}
			}
		}
		if key == "" {
			key = serial
		}
	} else {
		for _, h := range cfg.Hosts {
			if strings.EqualFold(h.Name, want) {
				key = canonicalLeaseKeyForHost(h)
				break
			}
		}
		if key == "" {
			key = want
		}
	}

	if !isValidDeviceLeaseKey(key) {
		return "", fmt.Errorf("invalid device lease key %q (must match ^[A-Za-z0-9][A-Za-z0-9._:-]{0,95}$)", key)
	}
	return key, nil
}

func canonicalLeaseKeyForHost(h remoteHost) string {
	if lk := strings.TrimSpace(h.LeaseKey); lk != "" {
		return lk
	}
	kind := h.Kind
	if kind == "" {
		kind = remoteHostKindWindows
	}
	if kind == remoteHostKindWindows {
		name := strings.TrimSpace(h.Name)
		if len(name) >= 5 && strings.EqualFold(name[:5], "node:") {
			return name
		}
		return "node:" + name
	}
	if serial := strings.TrimSpace(h.Serial); serial != "" {
		return serial
	}
	if avd := strings.TrimSpace(h.AVD); avd != "" {
		return normalizeAVDLeaseKey(avd)
	}
	return normalizeAVDLeaseKey(h.Name)
}

func resolveDeviceLeaseTargets(rawTargets []string, cfg remoteHostsConfig) ([]string, error) {
	seen := make(map[string]struct{}, len(rawTargets))
	out := make([]string, 0, len(rawTargets))
	for _, raw := range rawTargets {
		key, err := resolveDeviceLeaseTargetKey(raw, cfg)
		if err != nil {
			return nil, err
		}
		norm := strings.ToLower(key)
		if _, dup := seen[norm]; dup {
			continue
		}
		seen[norm] = struct{}{}
		out = append(out, key)
	}
	return out, nil
}

func resolveDeviceLeaseIdentity(agentsCfg agentsConfig, devicesCfg remoteDevicesConfig, opts DeviceLeaseCallerOptions) (DeviceLeaseIdentity, error) {
	devicesCfg = devicesCfg.withLeaseDefaults()
	getenv := opts.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	selfPID := opts.SelfPID
	if selfPID <= 0 {
		selfPID = os.Getpid()
	}

	var (
		ancestorsLoaded bool
		ancestors       []agentAncestorProcess
		ancestorsErr    error
	)
	loadAncestors := func() ([]agentAncestorProcess, error) {
		if !ancestorsLoaded {
			ancestorsLoaded = true
			if opts.Ancestors != nil {
				ancestors, ancestorsErr = opts.Ancestors()
			} else {
				ancestors, ancestorsErr = defaultAgentAncestors(selfPID)
			}
		}
		return ancestors, ancestorsErr
	}

	var ci *agentMCPClientInfo
	if name, ver := cleanIdentityToken(getenv(agentMCPClientNameEnv)), cleanIdentityToken(getenv(agentMCPClientVersionEnv)); name != "" || ver != "" {
		ci = &agentMCPClientInfo{Name: name, Version: ver}
	}
	idOpts := agentIdentityOptions{
		ExplicitAgentID: opts.SessionID,
		ExplicitProject: opts.Project,
		ClientInfo:      ci,
		Getenv:          getenv,
		SelfPID:         selfPID,
		Ancestors:       loadAncestors,
	}
	caller := resolveCallerIdentity(agentsCfg, idOpts)

	sessionID := cleanIdentityToken(caller.ID)
	if sessionID == "" {
		return DeviceLeaseIdentity{}, errors.New("resolved device lease sessionId must not be empty")
	}

	holderRaw := opts.Holder
	if holderRaw == "" {
		if isValidAgentEnvVarName(devicesCfg.HolderEnv) {
			holderRaw = getenv(devicesCfg.HolderEnv)
		}
	}
	holder := strings.TrimSpace(holderRaw)
	if hasControlChar(holder) || !isValidDeviceLeaseHolder(holder) {
		return DeviceLeaseIdentity{}, fmt.Errorf("invalid device lease holder %q (must be empty or match ^[A-Za-z0-9][A-Za-z0-9._:-]{0,63}$)", holder)
	}

	host := strings.TrimSpace(opts.Host)
	if host == "" {
		if hn, err := os.Hostname(); err == nil {
			host = strings.TrimSpace(hn)
		}
	}

	var ownerPID int
	var ownerStartTicks int64
	switch {
	case opts.OwnerPID < 0:
		// Explicitly disabled (legacy lease mode).
	case opts.OwnerPID > 0:
		ownerPID = opts.OwnerPID
		if opts.OwnerPIDStartTicks > 0 {
			ownerStartTicks = opts.OwnerPIDStartTicks
		} else if probe, err := devicesLeaseStoreProbeProcessFn(ownerPID); err == nil && probe.Running && probe.HasStart {
			ownerStartTicks = probe.StartTicks
		}
	default:
		if list, err := loadAncestors(); err == nil {
			if idx, _ := resolveAgentHostWalk(list); idx >= 0 && list[idx].PID > 0 {
				ownerPID = int(list[idx].PID)
				ownerStartTicks = ancestorStartTicksToFiletime(list[idx].StartTicks)
				if ownerStartTicks <= 0 {
					if probe, perr := devicesLeaseStoreProbeProcessFn(ownerPID); perr == nil && probe.Running && probe.HasStart {
						ownerStartTicks = probe.StartTicks
					}
				}
			}
		}
	}

	return DeviceLeaseIdentity{
		SessionID:          sessionID,
		Holder:             holder,
		Project:            strings.TrimSpace(caller.Project),
		Host:               host,
		PID:                selfPID,
		OwnerPID:           ownerPID,
		OwnerPIDStartTicks: ownerStartTicks,
		TranscriptPath:     strings.TrimSpace(opts.TranscriptPath),
		Reason:             opts.Reason,
	}, nil
}

func probeDeviceLeaseProcessWindows(pid int) (deviceLeaseProcessProbe, error) {
	if pid <= 0 || int64(pid) > int64(^uint32(0)) {
		return deviceLeaseProcessProbe{}, errors.New("invalid pid")
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
			return deviceLeaseProcessProbe{Running: false}, nil
		}
		return deviceLeaseProcessProbe{}, err
	}
	defer windows.CloseHandle(h)

	var exitCode uint32
	if err := windows.GetExitCodeProcess(h, &exitCode); err != nil {
		return deviceLeaseProcessProbe{}, err
	}
	if exitCode != windowsStillActiveExitCode {
		return deviceLeaseProcessProbe{Running: false}, nil
	}

	var created, exited, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &created, &exited, &kernel, &user); err != nil {
		return deviceLeaseProcessProbe{}, err
	}
	if exited.LowDateTime != 0 || exited.HighDateTime != 0 {
		return deviceLeaseProcessProbe{Running: false}, nil
	}
	if created.LowDateTime == 0 && created.HighDateTime == 0 {
		return deviceLeaseProcessProbe{Running: true, HasStart: false}, nil
	}
	ticks := int64(created.HighDateTime)<<32 | int64(created.LowDateTime)
	return deviceLeaseProcessProbe{
		Running:    true,
		HasStart:   true,
		StartedAt:  fsx.TimeFromFiletime(created).UTC(),
		StartTicks: ticks,
	}, nil
}

func normalizeLeasesDir(raw string, create bool) (string, bool, error) {
	dir := strings.TrimSpace(raw)
	if dir == "" {
		return "", false, ErrDeviceLeasesNotConfigured
	}
	info, err := os.Stat(dir)
	if errors.Is(err, os.ErrNotExist) {
		if !create {
			return dir, false, nil
		}
		if mkErr := os.MkdirAll(dir, 0o700); mkErr != nil {
			return "", false, fmt.Errorf("%w: %v", ErrDeviceLeasesUnreadable, mkErr)
		}
		return dir, true, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("%w: %v", ErrDeviceLeasesUnreadable, err)
	}
	if !info.IsDir() {
		return "", false, fmt.Errorf("%w: path is not a directory", ErrDeviceLeasesUnreadable)
	}
	return dir, true, nil
}

// acquireDeviceLeaseStoreLock acquires an OS exclusive LockFileEx on
// <leasesDir>/.lease.lock with bounded wait. The file is never unlinked on
// unlock to avoid two-inode races on Windows; OS releases the lock on crash.
func acquireDeviceLeaseStoreLock(ctx context.Context, leasesDir string, timeout time.Duration) (func(), error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if timeout <= 0 {
		timeout = defaultDeviceLeaseLockTimeout
	}
	lockPath := filepath.Join(leasesDir, deviceLeaseLockFileName)
	ptr, err := windows.UTF16PtrFromString(fsx.LongPath(lockPath))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDeviceLeasesUnreadable, err)
	}

	deadline := time.Now().Add(timeout)
	var handle windows.Handle
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		h, oerr := windows.CreateFile(
			ptr,
			windows.GENERIC_READ|windows.GENERIC_WRITE,
			windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
			nil,
			windows.OPEN_ALWAYS,
			windows.FILE_ATTRIBUTE_NORMAL,
			0,
		)
		if oerr == nil {
			handle = h
			break
		}
		if errors.Is(oerr, windows.ERROR_SHARING_VIOLATION) && time.Now().Before(deadline) {
			if err := sleepWithContext(ctx, deviceLeaseLockPollInterval); err != nil {
				return nil, err
			}
			continue
		}
		return nil, fmt.Errorf("%w: open lock file: %v", ErrDeviceLeasesUnreadable, oerr)
	}

	var ol windows.Overlapped
	for {
		if err := ctx.Err(); err != nil {
			_ = windows.CloseHandle(handle)
			return nil, err
		}
		lerr := windows.LockFileEx(handle, windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &ol)
		if lerr == nil {
			return func() {
				var uol windows.Overlapped
				_ = windows.UnlockFileEx(handle, 0, 1, 0, &uol)
				_ = windows.CloseHandle(handle)
			}, nil
		}
		if errors.Is(lerr, windows.ERROR_LOCK_VIOLATION) {
			if !time.Now().Before(deadline) {
				_ = windows.CloseHandle(handle)
				return nil, fmt.Errorf("%w after %s", ErrDeviceLeaseLockTimeout, timeout)
			}
			if err := sleepWithContext(ctx, deviceLeaseLockPollInterval); err != nil {
				_ = windows.CloseHandle(handle)
				return nil, err
			}
			continue
		}
		_ = windows.CloseHandle(handle)
		return nil, fmt.Errorf("%w: lock file: %v", ErrDeviceLeasesUnreadable, lerr)
	}
}

func sleepWithContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

type rawDeviceLeaseStoreRecord struct {
	Schema             json.RawMessage `json:"schema"`
	ID                 json.RawMessage `json:"id"`
	SessionID          json.RawMessage `json:"sessionId"`
	Holder             json.RawMessage `json:"holder"`
	Project            json.RawMessage `json:"project"`
	Host               json.RawMessage `json:"host"`
	PID                json.RawMessage `json:"pid"`
	Reason             json.RawMessage `json:"reason"`
	ClaimedAt          json.RawMessage `json:"claimedAt"`
	LastSeenAt         json.RawMessage `json:"lastSeenAt"`
	TranscriptPath     json.RawMessage `json:"transcriptPath"`
	OwnerPID           json.RawMessage `json:"ownerPid"`
	OwnerPIDStartTicks json.RawMessage `json:"ownerPidStartTicks"`
}

func parseOptionalJSONString(raw json.RawMessage) (string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return "", nil
	}
	return parseJSONStringField(trimmed, "string")
}

func parseOptionalJSONInt64(raw json.RawMessage) (int64, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return 0, nil
	}
	if bytes.ContainsAny(trimmed, ".eE\"tfn[{") {
		return 0, errors.New("expected integer")
	}
	return strconv.ParseInt(string(trimmed), 10, 64)
}

func parseDeviceLeaseRecord(data []byte) parsedDeviceLeaseFile {
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF}))
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return parsedDeviceLeaseFile{status: leaseFileCorrupt}
	}
	var rawObj map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &rawObj); err != nil {
		return parsedDeviceLeaseFile{status: leaseFileCorrupt}
	}
	var raw rawDeviceLeaseStoreRecord
	if err := json.Unmarshal(trimmed, &raw); err != nil {
		return parsedDeviceLeaseFile{status: leaseFileCorrupt}
	}
	// The session id is read before anything can reject the file: an owner hold
	// is protected whatever else it lacks (DEVICE-LEASE rules 4 and 7).
	rawSessionID, _ := parseOptionalJSONString(raw.SessionID)
	out := parsedDeviceLeaseFile{
		status:       leaseFileCorrupt,
		rawSessionID: strings.TrimSpace(rawSessionID),
	}
	rawSchema := bytes.TrimSpace(raw.Schema)
	if len(rawSchema) == 0 || bytes.Equal(rawSchema, []byte("null")) {
		return out
	}
	schema, err := parseJSONIntField(rawSchema, "schema")
	if err != nil {
		return out
	}
	if schema != deviceLeaseSchemaVersion {
		out.status = leaseFileUnknownSchema
		return out
	}
	out.status = leaseFileInvalid

	id, err := parseOptionalJSONString(raw.ID)
	if err != nil {
		return out
	}
	id = strings.TrimSpace(id)
	if !isValidDeviceLeaseKey(id) {
		return out
	}

	sessionID := strings.TrimSpace(rawSessionID)
	if sessionID == "" || hasControlChar(sessionID) {
		return out
	}

	holder, err := parseOptionalJSONString(raw.Holder)
	if err != nil {
		return out
	}
	holder = strings.TrimSpace(holder)
	if !isValidDeviceLeaseHolder(holder) {
		return out
	}

	project, err := parseOptionalJSONString(raw.Project)
	if err != nil {
		return out
	}
	host, err := parseOptionalJSONString(raw.Host)
	if err != nil {
		return out
	}
	reason, err := parseOptionalJSONString(raw.Reason)
	if err != nil {
		return out
	}
	transcriptPath, err := parseOptionalJSONString(raw.TranscriptPath)
	if err != nil {
		return out
	}

	pidVal, err := parseOptionalJSONInt64(raw.PID)
	if err != nil {
		return out
	}
	if pidVal < 0 {
		pidVal = 0
	}

	ownerPIDVal, err := parseOptionalJSONInt64(raw.OwnerPID)
	if err != nil {
		return out
	}
	if ownerPIDVal < 0 {
		ownerPIDVal = 0
	}

	ownerStartTicks, err := parseOptionalJSONInt64(raw.OwnerPIDStartTicks)
	if err != nil {
		return out
	}
	if ownerStartTicks < 0 {
		ownerStartTicks = 0
	}

	claimedTime, hasClaimed, err := parseLeaseTimestamp(raw.ClaimedAt)
	if err != nil || !hasClaimed {
		return out
	}
	lastSeenTime, hasLastSeen, err := parseLeaseTimestamp(raw.LastSeenAt)
	if err != nil {
		return out
	}

	rec := deviceLeaseRecord{
		Schema:             deviceLeaseSchemaVersion,
		ID:                 id,
		SessionID:          sessionID,
		Holder:             holder,
		Project:            strings.TrimSpace(project),
		Host:               strings.TrimSpace(host),
		PID:                int(pidVal),
		Reason:             reason,
		ClaimedAt:          claimedTime.UnixMilli(),
		TranscriptPath:     strings.TrimSpace(transcriptPath),
		OwnerPID:           int(ownerPIDVal),
		OwnerPIDStartTicks: ownerStartTicks,
	}
	if hasLastSeen {
		rec.LastSeenAt = lastSeenTime.UnixMilli()
	}

	return parsedDeviceLeaseFile{
		status:       leaseFileValid,
		record:       rec,
		claimedTime:  claimedTime,
		lastSeenTime: lastSeenTime,
		hasLastSeen:  hasLastSeen,
		rawSessionID: sessionID,
	}
}

func computeLeaseLastActivity(p parsedDeviceLeaseFile) time.Time {
	latest := p.claimedTime
	if p.hasLastSeen && p.lastSeenTime.After(latest) {
		latest = p.lastSeenTime
	}
	if p.record.TranscriptPath != "" {
		if mt, ok := devicesLeaseStoreStatModTimeFn(p.record.TranscriptPath); ok {
			mt = mt.UTC()
			if mt.After(latest) {
				latest = mt
			}
		}
	}
	return latest
}

func makeHolderSummary(requestedKey string, p parsedDeviceLeaseFile, now time.Time, msg string) DeviceLeaseHolderSummary {
	summary := DeviceLeaseHolderSummary{
		Key:        requestedKey,
		ExistingID: p.record.ID,
		SessionID:  p.record.SessionID,
		Holder:     p.record.Holder,
		Project:    p.record.Project,
		Host:       p.record.Host,
		Reason:     p.record.Reason,
		ClaimedAt:  p.record.ClaimedAt,
		LastSeenAt: p.record.LastSeenAt,
		Message:    msg,
	}
	if summary.SessionID == "" {
		summary.SessionID = p.rawSessionID
	}
	if !p.claimedTime.IsZero() {
		latest := computeLeaseLastActivity(p)
		age := int64(now.Sub(latest) / time.Second)
		if age < 0 {
			age = 0
		}
		summary.LastActivityAgeSeconds = &age
	}
	if summary.Message == "" {
		summary.Message = formatDeviceLeaseBusyMessage(summary)
	}
	return summary
}

func formatDeviceLeaseBusyMessage(s DeviceLeaseHolderSummary) string {
	owner := s.SessionID
	if owner == "" {
		owner = "unknown"
	}
	if s.Holder != "" {
		owner += " (holder " + s.Holder + ")"
	}
	parts := []string{fmt.Sprintf("device %s is held by session %s", s.Key, owner)}
	if s.Project != "" {
		parts = append(parts, "project "+s.Project)
	}
	if s.Host != "" {
		parts = append(parts, "on "+s.Host)
	}
	if s.Reason != "" {
		parts = append(parts, "reason: "+s.Reason)
	}
	if s.LastActivityAgeSeconds != nil {
		parts = append(parts, fmt.Sprintf("last seen %ds ago", *s.LastActivityAgeSeconds))
	}
	return strings.Join(parts, ", ")
}

func createDeviceLeaseFileExclusive(path string, rec deviceLeaseRecord) error {
	payload, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	payload = append(payload, '\n')

	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(payload); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return err
	}
	return nil
}

// refreshDeviceLeaseLastSeenAtomic updates only lastSeenAt in-place via a
// sibling .tmp-<pid>-<rand> file and RenameReplace, keeping claimedAt and all
// unknown optional JSON fields untouched (DEVICE-LEASE rules 3, 5, 8).
func refreshDeviceLeaseLastSeenAtomic(path string, nowMs int64) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF}))
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return errors.New("corrupt lease JSON")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &fields); err != nil {
		return err
	}
	fields["lastSeenAt"] = json.RawMessage(strconv.FormatInt(nowMs, 10))
	payload, err := json.MarshalIndent(fields, "", "  ")
	if err != nil {
		return err
	}
	payload = append(payload, '\n')

	var rnd [6]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return err
	}
	tmpPath := filepath.Join(filepath.Dir(path), fmt.Sprintf(".tmp-%d-%s", os.Getpid(), hex.EncodeToString(rnd[:])))
	f, err := os.OpenFile(tmpPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(payload); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := fsx.RenameReplace(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

// sweepDeviceLeasesLocked executes DEVICE-LEASE 0.1 rule 7 assuming the caller
// already holds <leasesDir>/.lease.lock.
func sweepDeviceLeasesLocked(leasesDir string, cfg remoteDevicesConfig, now time.Time) (DeviceLeaseSweepResult, error) {
	cfg = cfg.withLeaseDefaults()
	entries, err := os.ReadDir(leasesDir)
	if err != nil {
		return DeviceLeaseSweepResult{}, fmt.Errorf("%w: %v", ErrDeviceLeasesUnreadable, err)
	}

	deadOwnerGrace := time.Duration(cfg.DeadOwnerGraceSeconds) * time.Second
	legacyDeadGrace := time.Duration(cfg.LegacyDeadOwnerGraceMinutes) * time.Minute
	sessionStale := time.Duration(cfg.SessionStaleMinutes) * time.Minute
	leaseCeiling := time.Duration(cfg.LeaseCeilingMinutes) * time.Minute

	var res DeviceLeaseSweepResult
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.EqualFold(filepath.Ext(name), ".json") {
			continue
		}
		fullPath := filepath.Join(leasesDir, name)
		info, ierr := entry.Info()
		if ierr != nil {
			res.Kept++
			continue
		}
		data, rerr := os.ReadFile(fullPath)
		if rerr != nil {
			res.Kept++
			continue
		}

		parsed := parseDeviceLeaseRecord(data)
		if parsed.rawSessionID == deviceLeaseOwnerHoldSession {
			res.Kept++
			continue
		}
		switch parsed.status {
		case leaseFileUnknownSchema:
			res.SkippedUnknown++
			continue
		case leaseFileCorrupt, leaseFileInvalid:
			if now.Sub(info.ModTime().UTC()) > deviceLeaseCorruptGrace {
				if os.Remove(fullPath) == nil {
					res.Removed = append(res.Removed, DeviceLeaseSweepEntry{File: name, Reason: "corrupt"})
					continue
				}
			}
			res.Kept++
			continue
		}

		rec := parsed.record
		lastActivity := computeLeaseLastActivity(parsed)
		quiet := now.Sub(lastActivity)
		age := now.Sub(parsed.claimedTime)

		if rec.OwnerPID > 0 {
			probe, perr := devicesLeaseStoreProbeProcessFn(rec.OwnerPID)
			if perr != nil {
				// Undetermined probe (e.g. ERROR_ACCESS_DENIED): keep the lease.
				res.Kept++
				continue
			}
			if !probe.Running {
				if deadOwnerGrace <= 0 || quiet > deadOwnerGrace {
					if os.Remove(fullPath) == nil {
						res.Removed = append(res.Removed, DeviceLeaseSweepEntry{File: name, ID: rec.ID, Reason: "owner-dead"})
						continue
					}
				}
				res.Kept++
				continue
			}
			// Running process: verify it is still the original owner.
			if rec.OwnerPIDStartTicks > 0 {
				if !probe.HasStart || probe.StartTicks <= 0 {
					res.Kept++
					continue
				}
				if probe.StartTicks != rec.OwnerPIDStartTicks {
					if deadOwnerGrace <= 0 || quiet > deadOwnerGrace {
						if os.Remove(fullPath) == nil {
							res.Removed = append(res.Removed, DeviceLeaseSweepEntry{File: name, ID: rec.ID, Reason: "owner-pid-reused"})
							continue
						}
					}
					res.Kept++
					continue
				}
			} else {
				if !probe.HasStart || probe.StartedAt.IsZero() {
					res.Kept++
					continue
				}
				if probe.StartedAt.After(parsed.claimedTime.Add(deviceLeaseProcessStartSkew)) {
					if deadOwnerGrace <= 0 || quiet > deadOwnerGrace {
						if os.Remove(fullPath) == nil {
							res.Removed = append(res.Removed, DeviceLeaseSweepEntry{File: name, ID: rec.ID, Reason: "owner-pid-reused"})
							continue
						}
					}
					res.Kept++
					continue
				}
			}
			// Confirmed alive.
			if age > leaseCeiling {
				if os.Remove(fullPath) == nil {
					res.Removed = append(res.Removed, DeviceLeaseSweepEntry{File: name, ID: rec.ID, Reason: "lease-ceiling"})
					continue
				}
			}
			res.Kept++
			continue
		}

		// Legacy lease without ownerPid: evaluate writer PID + clock bounds.
		ownerAlive := devicesOwnerAliveUnknown
		if rec.PID > 0 {
			probe, perr := devicesLeaseStoreProbeProcessFn(rec.PID)
			if perr == nil {
				if !probe.Running {
					ownerAlive = devicesOwnerAliveNo
				} else if probe.HasStart && !parsed.claimedTime.IsZero() {
					if probe.StartedAt.After(parsed.claimedTime.Add(deviceLeaseProcessStartSkew)) {
						ownerAlive = devicesOwnerAliveNo
					} else {
						ownerAlive = devicesOwnerAliveYes
					}
				}
			}
		}

		switch {
		case ownerAlive == devicesOwnerAliveNo && quiet > legacyDeadGrace:
			if os.Remove(fullPath) == nil {
				res.Removed = append(res.Removed, DeviceLeaseSweepEntry{File: name, ID: rec.ID, Reason: "legacy-dead-owner"})
				continue
			}
		case quiet > sessionStale:
			if os.Remove(fullPath) == nil {
				res.Removed = append(res.Removed, DeviceLeaseSweepEntry{File: name, ID: rec.ID, Reason: "session-stale"})
				continue
			}
		case age > leaseCeiling:
			if os.Remove(fullPath) == nil {
				res.Removed = append(res.Removed, DeviceLeaseSweepEntry{File: name, ID: rec.ID, Reason: "lease-ceiling"})
				continue
			}
		}
		res.Kept++
	}
	return res, nil
}

// SweepDeviceLeases removes dead-holder, stale, ceiling-exceeded, and old
// corrupt lease files under <leasesDir>/.lease.lock per DEVICE-LEASE rule 7.
func SweepDeviceLeases(ctx context.Context, opts DeviceLeaseSweepOptions) (DeviceLeaseSweepResult, error) {
	dir, exists, err := normalizeLeasesDir(opts.Devices.LeasesDir, false)
	if err != nil {
		return DeviceLeaseSweepResult{}, err
	}
	if !exists {
		return DeviceLeaseSweepResult{}, nil
	}
	unlock, err := acquireDeviceLeaseStoreLock(ctx, dir, opts.LockTimeout)
	if err != nil {
		return DeviceLeaseSweepResult{}, err
	}
	defer unlock()
	return sweepDeviceLeasesLocked(dir, opts.Devices, devicesLeaseStoreNowFn().UTC())
}

// ClaimDeviceLeases claims one or more devices atomically under .lease.lock
// with O_CREATE|O_EXCL, pre-claim sweep, Any mode, idempotent re-claim, and
// multi-key rollback on partial loss (DEVICE-LEASE rule 5).
func ClaimDeviceLeases(ctx context.Context, opts DeviceLeaseClaimOptions) (DeviceLeaseClaimResult, error) {
	dir, _, err := normalizeLeasesDir(opts.Devices.LeasesDir, true)
	if err != nil {
		return DeviceLeaseClaimResult{}, err
	}
	if len(opts.Targets) == 0 {
		return DeviceLeaseClaimResult{}, errors.New("at least one device target is required")
	}
	keys, err := resolveDeviceLeaseTargets(opts.Targets, opts.HostsConfig)
	if err != nil {
		return DeviceLeaseClaimResult{}, err
	}
	identity, err := resolveDeviceLeaseIdentity(opts.Agents, opts.Devices, opts.Caller)
	if err != nil {
		return DeviceLeaseClaimResult{}, err
	}
	if identity.SessionID == deviceLeaseOwnerHoldSession {
		return DeviceLeaseClaimResult{}, errors.New("agents may not claim leases as owner-hold")
	}

	unlock, err := acquireDeviceLeaseStoreLock(ctx, dir, opts.LockTimeout)
	if err != nil {
		return DeviceLeaseClaimResult{}, err
	}
	defer unlock()

	now := devicesLeaseStoreNowFn().UTC()
	nowMs := now.UnixMilli()
	res := DeviceLeaseClaimResult{Identity: identity}

	if !opts.SkipSweep {
		sweepRes, serr := sweepDeviceLeasesLocked(dir, opts.Devices, now)
		if serr != nil {
			return DeviceLeaseClaimResult{}, serr
		}
		for _, item := range sweepRes.Removed {
			if item.ID != "" {
				res.Swept = append(res.Swept, item.ID)
			} else {
				res.Swept = append(res.Swept, item.File)
			}
		}
	}

	newRecord := func(key string) deviceLeaseRecord {
		return deviceLeaseRecord{
			Schema:             deviceLeaseSchemaVersion,
			ID:                 key,
			SessionID:          identity.SessionID,
			Holder:             identity.Holder,
			Project:            identity.Project,
			Host:               identity.Host,
			PID:                identity.PID,
			Reason:             identity.Reason,
			ClaimedAt:          nowMs,
			LastSeenAt:         nowMs,
			TranscriptPath:     identity.TranscriptPath,
			OwnerPID:           identity.OwnerPID,
			OwnerPIDStartTicks: identity.OwnerPIDStartTicks,
		}
	}

	inspectExisting := func(key, path string) (alreadyMine bool, busy *DeviceLeaseHolderSummary, err error) {
		data, rerr := os.ReadFile(path)
		if rerr != nil {
			return false, nil, fmt.Errorf("cannot read existing lease %s: %w", filepath.Base(path), rerr)
		}
		parsed := parseDeviceLeaseRecord(data)
		if parsed.rawSessionID == deviceLeaseOwnerHoldSession {
			s := makeHolderSummary(key, parsed, now, fmt.Sprintf("device %s is protected by owner-hold", key))
			return false, &s, nil
		}
		if parsed.status != leaseFileValid {
			s := DeviceLeaseHolderSummary{
				Key:     key,
				Message: fmt.Sprintf("device %s lease file is unrecognized or busy", key),
			}
			return false, &s, nil
		}
		if !strings.EqualFold(parsed.record.ID, key) {
			s := makeHolderSummary(key, parsed, now, fmt.Sprintf("device %s collides with existing lease %s", key, parsed.record.ID))
			return false, &s, nil
		}
		if isSameDeviceLeaseOwner(parsed.record, identity.SessionID, identity.Holder) {
			return true, nil, nil
		}
		s := makeHolderSummary(key, parsed, now, "")
		return false, &s, nil
	}

	if opts.Any {
		for _, key := range keys {
			path := deviceLeaseFilePath(dir, key)
			err := createDeviceLeaseFileExclusive(path, newRecord(key))
			if err == nil {
				res.Outcome = deviceLeaseOutcomeClaimed
				res.Claimed = []string{key}
				res.Created = []string{key}
				return res, nil
			}
			if !errors.Is(err, os.ErrExist) {
				return res, fmt.Errorf("failed to create lease for %s: %w", key, err)
			}
			mine, busy, ierr := inspectExisting(key, path)
			if ierr != nil {
				return res, ierr
			}
			if mine {
				res.Outcome = deviceLeaseOutcomeAlreadyMine
				res.Claimed = []string{key}
				res.AlreadyMine = []string{key}
				return res, nil
			}
			res.Busy = append(res.Busy, *busy)
		}
		res.Outcome = deviceLeaseOutcomeBusy
		return res, nil
	}

	var createdPaths []string
	rollback := func() error {
		var errs []error
		for _, p := range createdPaths {
			if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
				errs = append(errs, fmt.Errorf("failed to roll back lease %s: %w", filepath.Base(p), err))
			}
		}
		return errors.Join(errs...)
	}

	for _, key := range keys {
		path := deviceLeaseFilePath(dir, key)
		err := createDeviceLeaseFileExclusive(path, newRecord(key))
		if err == nil {
			createdPaths = append(createdPaths, path)
			res.Created = append(res.Created, key)
			continue
		}
		if !errors.Is(err, os.ErrExist) {
			res.Created = nil
			return res, errors.Join(fmt.Errorf("failed to create lease for %s: %w", key, err), rollback())
		}
		mine, busy, ierr := inspectExisting(key, path)
		if ierr != nil {
			res.Created = nil
			return res, errors.Join(ierr, rollback())
		}
		if mine {
			res.AlreadyMine = append(res.AlreadyMine, key)
			continue
		}
		res.Busy = append(res.Busy, *busy)
		res.Created = nil
		res.AlreadyMine = nil
		res.Outcome = deviceLeaseOutcomeBusy
		return res, rollback()
	}

	res.Claimed = append([]string(nil), keys...)
	if len(res.Created) == 0 {
		res.Outcome = deviceLeaseOutcomeAlreadyMine
	} else {
		res.Outcome = deviceLeaseOutcomeClaimed
	}
	return res, nil
}

// ReleaseDeviceLeases releases owned leases under .lease.lock with exact
// sessionId and case-insensitive holder checks, refusing foreign, sibling, and
// owner-hold leases (DEVICE-LEASE rule 6).
func ReleaseDeviceLeases(ctx context.Context, opts DeviceLeaseReleaseOptions) (DeviceLeaseReleaseResult, error) {
	forceSession := strings.TrimSpace(opts.ForceOwnerSessionID)
	if forceSession == deviceLeaseOwnerHoldSession {
		return DeviceLeaseReleaseResult{
			Outcome: deviceLeaseOutcomeRefused,
			Refused: []DeviceLeaseHolderSummary{{
				SessionID: deviceLeaseOwnerHoldSession,
				Message:   "refused to release reserved owner-hold leases",
			}},
		}, nil
	}
	if forceSession == "" && !opts.All && len(opts.Targets) == 0 {
		return DeviceLeaseReleaseResult{}, errors.New("specify target key(s), --all, or force owner session id")
	}

	var keys []string
	var err error
	if forceSession == "" && !opts.All {
		keys, err = resolveDeviceLeaseTargets(opts.Targets, opts.HostsConfig)
		if err != nil {
			return DeviceLeaseReleaseResult{}, err
		}
	}

	var identity DeviceLeaseIdentity
	if forceSession == "" {
		identity, err = resolveDeviceLeaseIdentity(opts.Agents, opts.Devices, opts.Caller)
		if err != nil {
			return DeviceLeaseReleaseResult{}, err
		}
	}

	dir, exists, err := normalizeLeasesDir(opts.Devices.LeasesDir, false)
	if err != nil {
		return DeviceLeaseReleaseResult{}, err
	}
	if !exists {
		return DeviceLeaseReleaseResult{
			Outcome: deviceLeaseOutcomeAbsent,
			Absent:  keys,
		}, nil
	}

	unlock, err := acquireDeviceLeaseStoreLock(ctx, dir, opts.LockTimeout)
	if err != nil {
		return DeviceLeaseReleaseResult{}, err
	}
	defer unlock()

	now := devicesLeaseStoreNowFn().UTC()
	var res DeviceLeaseReleaseResult

	if forceSession != "" || opts.All {
		var removeErrs []error
		entries, rerr := os.ReadDir(dir)
		if rerr != nil {
			return res, fmt.Errorf("%w: %v", ErrDeviceLeasesUnreadable, rerr)
		}
		for _, entry := range entries {
			if entry.IsDir() || !strings.EqualFold(filepath.Ext(entry.Name()), ".json") {
				continue
			}
			fullPath := filepath.Join(dir, entry.Name())
			data, ferr := os.ReadFile(fullPath)
			if ferr != nil {
				continue
			}
			parsed := parseDeviceLeaseRecord(data)
			if parsed.rawSessionID == deviceLeaseOwnerHoldSession || parsed.status != leaseFileValid {
				continue
			}
			matched := false
			if forceSession != "" {
				matched = parsed.record.SessionID == forceSession
			} else {
				matched = isSameDeviceLeaseOwner(parsed.record, identity.SessionID, identity.Holder)
			}
			if !matched {
				continue
			}
			if err := os.Remove(fullPath); err != nil {
				if !errors.Is(err, os.ErrNotExist) {
					removeErrs = append(removeErrs, fmt.Errorf("failed to remove lease for %s: %w", parsed.record.ID, err))
				}
				continue
			}
			res.Released = append(res.Released, parsed.record.ID)
		}
		sort.Strings(res.Released)
		if len(removeErrs) > 0 {
			return res, errors.Join(removeErrs...)
		}
		if len(res.Released) > 0 {
			res.Outcome = deviceLeaseOutcomeReleased
		} else {
			res.Outcome = deviceLeaseOutcomeAbsent
		}
		return res, nil
	}

	type releasePlan struct {
		key  string
		path string
	}
	var toRemove []releasePlan
	for _, key := range keys {
		path := deviceLeaseFilePath(dir, key)
		data, rerr := os.ReadFile(path)
		if errors.Is(rerr, os.ErrNotExist) {
			res.Absent = append(res.Absent, key)
			continue
		}
		if rerr != nil {
			res.Refused = append(res.Refused, DeviceLeaseHolderSummary{
				Key:     key,
				Message: fmt.Sprintf("cannot read lease file for %s: %v", key, rerr),
			})
			continue
		}
		parsed := parseDeviceLeaseRecord(data)
		if parsed.rawSessionID == deviceLeaseOwnerHoldSession {
			res.Refused = append(res.Refused, makeHolderSummary(key, parsed, now, fmt.Sprintf("refused to release owner-hold lease on %s", key)))
			continue
		}
		if parsed.status != leaseFileValid {
			res.Refused = append(res.Refused, DeviceLeaseHolderSummary{
				Key:     key,
				Message: fmt.Sprintf("refused to release unrecognized lease file for %s", key),
			})
			continue
		}
		if !strings.EqualFold(parsed.record.ID, key) {
			res.Refused = append(res.Refused, makeHolderSummary(key, parsed, now, fmt.Sprintf("refused to release %s: filename collides with lease %s", key, parsed.record.ID)))
			continue
		}
		if !isSameDeviceLeaseOwner(parsed.record, identity.SessionID, identity.Holder) {
			res.Refused = append(res.Refused, makeHolderSummary(key, parsed, now, fmt.Sprintf("refused to release %s: held by %s", key, formatDeviceLeaseBusyMessage(makeHolderSummary(key, parsed, now, "")))))
			continue
		}
		toRemove = append(toRemove, releasePlan{key: key, path: path})
	}

	if len(res.Refused) > 0 {
		res.Outcome = deviceLeaseOutcomeRefused
		return res, nil
	}

	for _, item := range toRemove {
		if err := os.Remove(item.path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return res, fmt.Errorf("failed to remove lease for %s: %w", item.key, err)
		}
		res.Released = append(res.Released, item.key)
	}
	if len(res.Released) > 0 {
		res.Outcome = deviceLeaseOutcomeReleased
	} else {
		res.Outcome = deviceLeaseOutcomeAbsent
	}
	return res, nil
}

// RenewDeviceLeases refreshes lastSeenAt atomically under .lease.lock while
// keeping claimedAt and unknown optional fields intact (DEVICE-LEASE rules 3, 8).
func RenewDeviceLeases(ctx context.Context, opts DeviceLeaseRenewOptions) (DeviceLeaseRenewResult, error) {
	if !opts.All && len(opts.Targets) == 0 {
		return DeviceLeaseRenewResult{}, errors.New("specify target key(s) or --all")
	}
	var keys []string
	var err error
	if !opts.All {
		keys, err = resolveDeviceLeaseTargets(opts.Targets, opts.HostsConfig)
		if err != nil {
			return DeviceLeaseRenewResult{}, err
		}
	}
	identity, err := resolveDeviceLeaseIdentity(opts.Agents, opts.Devices, opts.Caller)
	if err != nil {
		return DeviceLeaseRenewResult{}, err
	}

	dir, exists, err := normalizeLeasesDir(opts.Devices.LeasesDir, false)
	if err != nil {
		return DeviceLeaseRenewResult{}, err
	}
	if !exists {
		return DeviceLeaseRenewResult{
			Outcome: deviceLeaseOutcomeAbsent,
			Absent:  keys,
		}, nil
	}

	unlock, err := acquireDeviceLeaseStoreLock(ctx, dir, opts.LockTimeout)
	if err != nil {
		return DeviceLeaseRenewResult{}, err
	}
	defer unlock()

	now := devicesLeaseStoreNowFn().UTC()
	nowMs := now.UnixMilli()
	var res DeviceLeaseRenewResult

	if opts.All {
		entries, rerr := os.ReadDir(dir)
		if rerr != nil {
			return res, fmt.Errorf("%w: %v", ErrDeviceLeasesUnreadable, rerr)
		}
		for _, entry := range entries {
			if entry.IsDir() || !strings.EqualFold(filepath.Ext(entry.Name()), ".json") {
				continue
			}
			fullPath := filepath.Join(dir, entry.Name())
			data, ferr := os.ReadFile(fullPath)
			if ferr != nil {
				continue
			}
			parsed := parseDeviceLeaseRecord(data)
			if parsed.rawSessionID == deviceLeaseOwnerHoldSession || parsed.status != leaseFileValid {
				continue
			}
			if !isSameDeviceLeaseOwner(parsed.record, identity.SessionID, identity.Holder) {
				continue
			}
			if err := refreshDeviceLeaseLastSeenAtomic(fullPath, nowMs); err != nil {
				return res, fmt.Errorf("failed to renew lease for %s: %w", parsed.record.ID, err)
			}
			res.Renewed = append(res.Renewed, parsed.record.ID)
		}
		sort.Strings(res.Renewed)
		if len(res.Renewed) > 0 {
			res.Outcome = deviceLeaseOutcomeRenewed
		} else {
			res.Outcome = deviceLeaseOutcomeAbsent
		}
		return res, nil
	}

	for _, key := range keys {
		path := deviceLeaseFilePath(dir, key)
		data, rerr := os.ReadFile(path)
		if errors.Is(rerr, os.ErrNotExist) {
			res.Absent = append(res.Absent, key)
			continue
		}
		if rerr != nil {
			res.Refused = append(res.Refused, DeviceLeaseHolderSummary{
				Key:     key,
				Message: fmt.Sprintf("cannot read lease file for %s: %v", key, rerr),
			})
			continue
		}
		parsed := parseDeviceLeaseRecord(data)
		if parsed.rawSessionID == deviceLeaseOwnerHoldSession {
			res.Refused = append(res.Refused, makeHolderSummary(key, parsed, now, fmt.Sprintf("refused to renew owner-hold lease on %s", key)))
			continue
		}
		if parsed.status != leaseFileValid {
			res.Refused = append(res.Refused, DeviceLeaseHolderSummary{
				Key:     key,
				Message: fmt.Sprintf("refused to renew unrecognized lease file for %s", key),
			})
			continue
		}
		if !strings.EqualFold(parsed.record.ID, key) {
			res.Refused = append(res.Refused, makeHolderSummary(key, parsed, now, fmt.Sprintf("refused to renew %s: filename collides with lease %s", key, parsed.record.ID)))
			continue
		}
		if !isSameDeviceLeaseOwner(parsed.record, identity.SessionID, identity.Holder) {
			res.Refused = append(res.Refused, makeHolderSummary(key, parsed, now, fmt.Sprintf("refused to renew %s: not owned by caller", key)))
			continue
		}
		if err := refreshDeviceLeaseLastSeenAtomic(path, nowMs); err != nil {
			return res, fmt.Errorf("failed to renew lease for %s: %w", key, err)
		}
		res.Renewed = append(res.Renewed, key)
	}

	if len(res.Refused) > 0 {
		res.Outcome = deviceLeaseOutcomeRefused
	} else if len(res.Renewed) > 0 {
		res.Outcome = deviceLeaseOutcomeRenewed
	} else {
		res.Outcome = deviceLeaseOutcomeAbsent
	}
	return res, nil
}
