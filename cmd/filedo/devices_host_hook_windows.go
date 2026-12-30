//go:build windows

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

// Remote host-call lease renewal and foreign-holder warning hook (DEVICE-LEASE 0.1 rule 8).
//
// Zero hardcoded device names, lease paths, or canon names live here (rule 1).
// Foreign lease liveness is evaluated strictly read-only; this hook never deletes
// or modifies another holder's lease file.

const defaultDeviceHostHookLockTimeout = 250 * time.Millisecond

var (
	devicesHostHookLoadConfigFn           = loadRemoteHosts
	devicesHostHookLoadAgentsFn           = loadAgentsConfig
	deviceHostHookWarnOut       io.Writer = os.Stderr
)

// deviceLeaseWarning is the additive structured warning emitted on CLI --json
// and MCP remote host calls when another live session, sibling holder, or
// owner-hold owns a matching device lease (DEVICE-LEASE 0.1 rule 8).
type deviceLeaseWarning struct {
	Key                    string `json:"key"`
	SessionID              string `json:"sessionId,omitempty"`
	Holder                 string `json:"holder,omitempty"`
	Project                string `json:"project,omitempty"`
	Host                   string `json:"host,omitempty"`
	Reason                 string `json:"reason,omitempty"`
	LastActivityAgeSeconds *int64 `json:"lastActivityAgeSeconds,omitempty"`
	Message                string `json:"message"`
}

type deviceHostHookTarget struct {
	Host          *remoteHost
	RawHost       string
	RuntimeSerial string
	RuntimeAVD    string
}

type deviceHostHookOptions struct {
	Devices     remoteDevicesConfig
	HostsConfig remoteHostsConfig
	Agents      agentsConfig
	Caller      DeviceLeaseCallerOptions
	Targets     []deviceHostHookTarget
	LockTimeout time.Duration
}

type deviceHostHookResult struct {
	Renewed  []string
	Warnings []deviceLeaseWarning
	Warning  *deviceLeaseWarning
	Refused  bool
}

func resolveHostHookKeys(target deviceHostHookTarget, cfg remoteHostsConfig) []string {
	seen := make(map[string]struct{}, 6)
	var rawKeys []string
	add := func(keys []string) {
		for _, k := range keys {
			rawKeys = appendUniqueLeaseKey(rawKeys, seen, k)
		}
	}

	raw := strings.TrimSpace(target.RawHost)
	if target.Host != nil && raw == "" {
		raw = strings.TrimSpace(target.Host.Name)
	}
	if target.Host == nil && (raw == "" || strings.EqualFold(raw, crossHostLocalName)) {
		return nil
	}

	var matchedCfg *remoteHost
	if target.Host != nil {
		name := strings.TrimSpace(target.Host.Name)
		if name != "" && !strings.EqualFold(name, "adb") && !strings.HasPrefix(strings.ToLower(name), "adb:") {
			for i := range cfg.Hosts {
				if strings.EqualFold(cfg.Hosts[i].Name, name) {
					matchedCfg = &cfg.Hosts[i]
					break
				}
			}
		}
		if matchedCfg == nil && target.Host.Kind == remoteHostKindAndroid {
			serial := strings.TrimSpace(target.Host.Serial)
			if serial == "" {
				serial = strings.TrimSpace(target.RuntimeSerial)
			}
			if serial != "" {
				for i := range cfg.Hosts {
					if cfg.Hosts[i].Kind == remoteHostKindAndroid && cfg.Hosts[i].Serial != "" && strings.EqualFold(cfg.Hosts[i].Serial, serial) {
						matchedCfg = &cfg.Hosts[i]
						break
					}
				}
			}
		}

		if target.Host.Kind == remoteHostKindAndroid || isADBHostSelector(name) {
			serial := strings.TrimSpace(target.Host.Serial)
			if serial == "" {
				serial = strings.TrimSpace(target.RuntimeSerial)
			}
			if matchedCfg != nil {
				add(leaseKeysForRemoteHost(*matchedCfg, target.RuntimeSerial, target.RuntimeAVD))
				if serial != "" {
					add(leaseKeysForUnconfiguredADB(serial, target.RuntimeAVD))
				}
			} else if target.Host.LeaseKey != "" || target.Host.AVD != "" || (name != "" && !isADBHostSelector(name)) {
				add(leaseKeysForRemoteHost(*target.Host, target.RuntimeSerial, target.RuntimeAVD))
				if serial != "" {
					add(leaseKeysForUnconfiguredADB(serial, target.RuntimeAVD))
				}
			} else {
				add(leaseKeysForUnconfiguredADB(serial, target.RuntimeAVD))
			}
		} else {
			h := *target.Host
			if matchedCfg != nil {
				h = *matchedCfg
			}
			add(leaseKeysForRemoteHost(h, target.RuntimeSerial, target.RuntimeAVD))
		}
	} else if isADBHostSelector(raw) {
		var serial string
		if len(raw) >= 4 && strings.EqualFold(raw[:4], "adb:") {
			serial = strings.TrimSpace(raw[4:])
		}
		if serial == "" {
			serial = strings.TrimSpace(target.RuntimeSerial)
		}
		if serial != "" {
			for i := range cfg.Hosts {
				if cfg.Hosts[i].Kind == remoteHostKindAndroid && cfg.Hosts[i].Serial != "" && strings.EqualFold(cfg.Hosts[i].Serial, serial) {
					matchedCfg = &cfg.Hosts[i]
					break
				}
			}
		}
		if matchedCfg != nil {
			add(leaseKeysForRemoteHost(*matchedCfg, serial, target.RuntimeAVD))
		}
		add(leaseKeysForUnconfiguredADB(serial, target.RuntimeAVD))
	} else {
		for i := range cfg.Hosts {
			if strings.EqualFold(cfg.Hosts[i].Name, raw) {
				matchedCfg = &cfg.Hosts[i]
				break
			}
		}
		if matchedCfg != nil {
			add(leaseKeysForRemoteHost(*matchedCfg, target.RuntimeSerial, target.RuntimeAVD))
		} else {
			add(leaseKeysForRemoteHost(remoteHost{Name: raw, Kind: remoteHostKindWindows}, target.RuntimeSerial, target.RuntimeAVD))
		}
	}

	out := make([]string, 0, len(rawKeys))
	for _, k := range rawKeys {
		if isValidDeviceLeaseKey(k) {
			out = append(out, k)
		}
	}
	return out
}

func makeDeviceLeaseWarning(key string, p parsedDeviceLeaseFile, now time.Time) deviceLeaseWarning {
	wKey := strings.TrimSpace(p.record.ID)
	if wKey == "" {
		wKey = key
	}
	sessionID := strings.TrimSpace(p.record.SessionID)
	if sessionID == "" {
		sessionID = strings.TrimSpace(p.rawSessionID)
	}
	w := deviceLeaseWarning{
		Key:       wKey,
		SessionID: sessionID,
		Holder:    strings.TrimSpace(p.record.Holder),
		Project:   strings.TrimSpace(p.record.Project),
		Host:      strings.TrimSpace(p.record.Host),
		Reason:    p.record.Reason,
	}
	if !p.claimedTime.IsZero() {
		latest := computeLeaseLastActivity(p)
		age := int64(now.Sub(latest) / time.Second)
		if age < 0 {
			age = 0
		}
		w.LastActivityAgeSeconds = &age
	}
	if sessionID == deviceLeaseOwnerHoldSession {
		msg := fmt.Sprintf("device %s is held by owner-hold", wKey)
		if w.Reason != "" {
			msg += ", reason: " + w.Reason
		}
		if w.LastActivityAgeSeconds != nil {
			msg += fmt.Sprintf(", last seen %ds ago", *w.LastActivityAgeSeconds)
		}
		w.Message = msg
		return w
	}
	summary := DeviceLeaseHolderSummary{
		Key:                    wKey,
		SessionID:              w.SessionID,
		Holder:                 w.Holder,
		Project:                w.Project,
		Host:                   w.Host,
		Reason:                 w.Reason,
		LastActivityAgeSeconds: w.LastActivityAgeSeconds,
	}
	w.Message = formatDeviceLeaseBusyMessage(summary)
	return w
}

// isDeviceLeaseLive evaluates DEVICE-LEASE 0.1 rule 7 strictly read-only.
// Dead or expired non-owner-hold leases return false without removing the file.
// Undetermined process probes return true (fail-safe: keep warning).
func isDeviceLeaseLive(p parsedDeviceLeaseFile, cfg remoteDevicesConfig, now time.Time) bool {
	if p.rawSessionID == deviceLeaseOwnerHoldSession {
		return true
	}
	if p.status != leaseFileValid {
		return false
	}
	cfg = cfg.withLeaseDefaults()
	deadOwnerGrace := time.Duration(cfg.DeadOwnerGraceSeconds) * time.Second
	legacyDeadGrace := time.Duration(cfg.LegacyDeadOwnerGraceMinutes) * time.Minute
	sessionStale := time.Duration(cfg.SessionStaleMinutes) * time.Minute
	leaseCeiling := time.Duration(cfg.LeaseCeilingMinutes) * time.Minute

	rec := p.record
	lastActivity := computeLeaseLastActivity(p)
	quiet := now.Sub(lastActivity)
	age := now.Sub(p.claimedTime)

	if rec.OwnerPID > 0 {
		probe, perr := devicesLeaseStoreProbeProcessFn(rec.OwnerPID)
		if perr != nil {
			return true
		}
		if !probe.Running {
			return deadOwnerGrace > 0 && quiet <= deadOwnerGrace
		}
		if rec.OwnerPIDStartTicks > 0 {
			if !probe.HasStart || probe.StartTicks <= 0 {
				return true
			}
			if probe.StartTicks != rec.OwnerPIDStartTicks {
				return deadOwnerGrace > 0 && quiet <= deadOwnerGrace
			}
		} else {
			if !probe.HasStart || probe.StartedAt.IsZero() {
				return true
			}
			if probe.StartedAt.After(p.claimedTime.Add(deviceLeaseProcessStartSkew)) {
				return deadOwnerGrace > 0 && quiet <= deadOwnerGrace
			}
		}
		return age <= leaseCeiling
	}

	ownerAlive := devicesOwnerAliveUnknown
	if rec.PID > 0 {
		probe, perr := devicesLeaseStoreProbeProcessFn(rec.PID)
		if perr == nil {
			if !probe.Running {
				ownerAlive = devicesOwnerAliveNo
			} else if probe.HasStart && !p.claimedTime.IsZero() {
				if probe.StartedAt.After(p.claimedTime.Add(deviceLeaseProcessStartSkew)) {
					ownerAlive = devicesOwnerAliveNo
				} else {
					ownerAlive = devicesOwnerAliveYes
				}
			}
		}
	}
	if ownerAlive == devicesOwnerAliveNo && quiet > legacyDeadGrace {
		return false
	}
	if quiet > sessionStale {
		return false
	}
	if age > leaseCeiling {
		return false
	}
	return true
}

func renewOwnDeviceLeaseBestEffort(
	ctx context.Context,
	leasesDir, path, key, sessionID, holder string,
	cfg remoteDevicesConfig,
	lockTimeout time.Duration,
	now time.Time,
) (renewed bool, changedWarn *deviceLeaseWarning) {
	if lockTimeout <= 0 {
		lockTimeout = defaultDeviceHostHookLockTimeout
	}
	unlock, err := acquireDeviceLeaseStoreLock(ctx, leasesDir, lockTimeout)
	if err != nil {
		return false, nil
	}
	defer unlock()

	data, rerr := os.ReadFile(path)
	if rerr != nil {
		return false, nil
	}
	parsed := parseDeviceLeaseRecord(data)
	if parsed.rawSessionID == deviceLeaseOwnerHoldSession {
		if parsed.record.ID != "" && !strings.EqualFold(parsed.record.ID, key) {
			return false, nil
		}
		w := makeDeviceLeaseWarning(key, parsed, now)
		return false, &w
	}
	if parsed.status != leaseFileValid || !strings.EqualFold(parsed.record.ID, key) {
		return false, nil
	}
	if !isSameDeviceLeaseOwner(parsed.record, sessionID, holder) {
		if isDeviceLeaseLive(parsed, cfg, now) {
			w := makeDeviceLeaseWarning(key, parsed, now)
			return false, &w
		}
		return false, nil
	}
	if err := refreshDeviceLeaseLastSeenAtomic(path, now.UnixMilli()); err != nil {
		return false, nil
	}
	return true, nil
}

// runDeviceHostHook performs best-effort own-lease heartbeat renewal and
// read-only foreign-holder warning checks for remote host calls.
// When devices.leasesDir is unconfigured, it returns immediately with zero I/O.
func runDeviceHostHook(ctx context.Context, opts deviceHostHookOptions) deviceHostHookResult {
	leasesDir := strings.TrimSpace(opts.Devices.LeasesDir)
	if leasesDir == "" {
		return deviceHostHookResult{}
	}
	info, err := os.Stat(leasesDir)
	if err != nil || !info.IsDir() {
		return deviceHostHookResult{}
	}

	keySeen := make(map[string]struct{}, len(opts.Targets)*2)
	var keys []string
	for _, t := range opts.Targets {
		for _, k := range resolveHostHookKeys(t, opts.HostsConfig) {
			keys = appendUniqueLeaseKey(keys, keySeen, k)
		}
	}
	if len(keys) == 0 {
		return deviceHostHookResult{}
	}

	devicesCfg := opts.Devices.withLeaseDefaults()
	now := devicesLeaseStoreNowFn().UTC()
	lockTimeout := opts.LockTimeout
	if lockTimeout <= 0 {
		lockTimeout = defaultDeviceHostHookLockTimeout
	}

	var (
		identityResolved bool
		hasIdentity      bool
		identity         DeviceLeaseIdentity
	)
	resolveOnce := func() {
		if identityResolved {
			return
		}
		identityResolved = true
		callerOpts := opts.Caller
		callerOpts.OwnerPID = -1
		if id, ierr := resolveDeviceLeaseIdentity(opts.Agents, devicesCfg, callerOpts); ierr == nil {
			identity = id
			hasIdentity = true
		}
	}

	var res deviceHostHookResult
	warnSeen := make(map[string]struct{}, len(keys))
	addWarning := func(w deviceLeaseWarning) {
		norm := strings.ToLower(strings.TrimSpace(w.Key))
		if norm == "" {
			return
		}
		if _, dup := warnSeen[norm]; dup {
			return
		}
		warnSeen[norm] = struct{}{}
		res.Warnings = append(res.Warnings, w)
	}

	for _, key := range keys {
		path := deviceLeaseFilePath(leasesDir, key)
		data, rerr := os.ReadFile(path)
		if rerr != nil {
			continue
		}
		parsed := parseDeviceLeaseRecord(data)
		if parsed.rawSessionID == deviceLeaseOwnerHoldSession {
			if parsed.record.ID != "" && !strings.EqualFold(parsed.record.ID, key) {
				continue
			}
			addWarning(makeDeviceLeaseWarning(key, parsed, now))
			continue
		}
		if parsed.status != leaseFileValid {
			continue
		}
		if !strings.EqualFold(parsed.record.ID, key) {
			continue
		}
		resolveOnce()
		if hasIdentity && isSameDeviceLeaseOwner(parsed.record, identity.SessionID, identity.Holder) {
			renewed, changedWarn := renewOwnDeviceLeaseBestEffort(
				ctx, leasesDir, path, key, identity.SessionID, identity.Holder, devicesCfg, lockTimeout, now,
			)
			if renewed {
				res.Renewed = append(res.Renewed, key)
			} else if changedWarn != nil {
				addWarning(*changedWarn)
			}
			continue
		}
		if isDeviceLeaseLive(parsed, devicesCfg, now) {
			addWarning(makeDeviceLeaseWarning(key, parsed, now))
		}
	}

	if len(res.Warnings) > 0 {
		primary := res.Warnings[0]
		if len(res.Warnings) > 1 {
			others := make([]string, 0, len(res.Warnings)-1)
			for _, w := range res.Warnings[1:] {
				others = append(others, w.Key)
			}
			primary.Message = fmt.Sprintf("%s (+%d other leased target(s): %s)", primary.Message, len(others), strings.Join(others, ", "))
		}
		res.Warning = &primary
		if devicesCfg.ForeignHostPolicy == devicesForeignHostPolicyRefuse {
			res.Refused = true
		}
	}
	return res
}

func runDeviceHostHookForTargets(ctx context.Context, cfg *remoteHostsConfig, targets ...deviceHostHookTarget) deviceHostHookResult {
	var loaded remoteHostsConfig
	if cfg != nil {
		loaded = *cfg
	} else {
		var err error
		loaded, err = devicesHostHookLoadConfigFn()
		if err != nil {
			return deviceHostHookResult{}
		}
	}
	if strings.TrimSpace(loaded.Devices.LeasesDir) == "" {
		return deviceHostHookResult{}
	}
	agentsCfg, _ := devicesHostHookLoadAgentsFn()
	return runDeviceHostHook(ctx, deviceHostHookOptions{
		Devices:     loaded.Devices,
		HostsConfig: loaded,
		Agents:      agentsCfg,
		Targets:     targets,
	})
}

func runDeviceHostHookForHost(ctx context.Context, cfg *remoteHostsConfig, host remoteHost) deviceHostHookResult {
	cp := host
	return runDeviceHostHookForTargets(ctx, cfg, deviceHostHookTarget{Host: &cp})
}

func runDeviceHostHookForHostNames(ctx context.Context, hostNames ...string) deviceHostHookResult {
	targets := make([]deviceHostHookTarget, 0, len(hostNames))
	for _, name := range hostNames {
		trimmed := strings.TrimSpace(name)
		if trimmed == "" || strings.EqualFold(trimmed, crossHostLocalName) {
			continue
		}
		targets = append(targets, deviceHostHookTarget{RawHost: trimmed})
	}
	if len(targets) == 0 {
		return deviceHostHookResult{}
	}
	return runDeviceHostHookForTargets(ctx, nil, targets...)
}

func runDeviceHostHookPostADB(ctx context.Context, cfg *remoteHostsConfig, host remoteHost, ansHost string, existing deviceHostHookResult) deviceHostHookResult {
	if existing.Warning != nil || len(existing.Renewed) > 0 || strings.TrimSpace(host.Serial) != "" {
		return existing
	}
	trimmed := strings.TrimSpace(ansHost)
	if len(trimmed) <= 4 || !strings.EqualFold(trimmed[:4], "adb:") {
		return existing
	}
	serial := strings.TrimSpace(trimmed[4:])
	if serial == "" {
		return existing
	}
	cp := host
	return runDeviceHostHookForTargets(ctx, cfg, deviceHostHookTarget{Host: &cp, RuntimeSerial: serial})
}

// attachDeviceLeaseWarningJSON inserts top-level "deviceLeaseWarning" into a
// JSON object while preserving all other fields and integer precision verbatim.
func attachDeviceLeaseWarningJSON(raw []byte, warn *deviceLeaseWarning) (json.RawMessage, bool) {
	if warn == nil {
		return raw, false
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return raw, false
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &obj); err != nil {
		return raw, false
	}
	warnBytes, ok := mcpMarshalCompactJSON(warn)
	if !ok {
		return raw, false
	}
	obj["deviceLeaseWarning"] = json.RawMessage(warnBytes)
	updated, ok := mcpMarshalCompactJSON(obj)
	if !ok {
		return raw, false
	}
	return json.RawMessage(updated), true
}

func attachMCPDeviceLeaseWarning(result map[string]interface{}, warn *deviceLeaseWarning, wantAnswerOnce bool) {
	if result == nil || warn == nil {
		return
	}
	rawSC, ok := result["structuredContent"]
	if !ok || rawSC == nil {
		return
	}
	var scBytes []byte
	switch v := rawSC.(type) {
	case json.RawMessage:
		scBytes = v
	case []byte:
		scBytes = v
	default:
		var merr error
		scBytes, merr = json.Marshal(v)
		if merr != nil {
			return
		}
	}
	updated, ok := attachDeviceLeaseWarningJSON(scBytes, warn)
	if !ok {
		return
	}
	result["structuredContent"] = updated
	if !wantAnswerOnce || result["isError"] != false {
		result["content"] = mcpText(string(updated))
	}
}

func printDeviceLeaseWarningStderr(warn *deviceLeaseWarning) {
	if warn == nil || jsonOutputMode || deviceHostHookWarnOut == nil {
		return
	}
	_, _ = fmt.Fprintf(deviceHostHookWarnOut, "Warning: %s\n", warn.Message)
}

func mcpForeignDeviceLeaseRefusal(command, hostLabel string, warn *deviceLeaseWarning) map[string]interface{} {
	msg := "target device is held by another session"
	if warn != nil && warn.Message != "" {
		msg = warn.Message
	}
	now := time.Now().UTC()
	return mcpAnswerResult(machineAnswer{
		SchemaVersion:      SchemaVersion,
		Command:            command,
		Host:               hostLabel,
		Status:             "refused",
		Verdict:            string(VerdictNotProven),
		ExitCode:           10,
		Reason:             reasonConflict,
		Message:            msg,
		ElapsedMs:          0,
		StartedAt:          now.Format(time.RFC3339Nano),
		FinishedAt:         now.Format(time.RFC3339Nano),
		DeviceLeaseWarning: warn,
	})
}

func cliRefuseForeignDeviceLease(command, hostLabel string, rawArgs []string, warn *deviceLeaseWarning, hl *HistoryLogger, batch bool) error {
	_ = batch
	msg := "target device is held by another session"
	if warn != nil && warn.Message != "" {
		msg = warn.Message
	}
	setRunDeviceLeaseWarning(warn)
	return remoteFail(command, hostLabel, rawArgs, hl, &jsonRefusalError{
		code:   10,
		reason: reasonConflict,
		err:    errors.New(msg),
	})
}
