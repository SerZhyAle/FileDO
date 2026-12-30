//go:build windows

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"filedo/statedir"

	"golang.org/x/sys/windows"
)

const (
	devicesProbeCacheFileName = "devices-probe-cache.json"
	devicesProbeCacheSchema   = 1

	devicesConnConnected    = "connected"
	devicesConnDisconnected = "disconnected"
	devicesConnOffline      = "offline"
	devicesConnUnauthorized = "unauthorized"
	devicesConnUnknown      = "unknown"

	devicesADBStatusOK       = "ok"
	devicesADBStatusNotFound = "not-found"
	devicesADBStatusTimeout  = "timeout"
	devicesADBStatusError    = "error"
	devicesADBStatusSkipped  = "skipped"
)

// DevicesSnapshotOptions controls filtering, caching, and probe timeout for
// CollectDevicesSnapshot.
type DevicesSnapshotOptions struct {
	Kind    string
	Name    string
	Fresh   bool
	Timeout time.Duration
	Cache   *gatewayDeviceProbeCache
}

// DeviceStatus describes one configured device or attached unconfigured Android
// device joined with connectivity and always-fresh read-only lease state.
type DeviceStatus struct {
	Name            string       `json:"name"`
	Kind            string       `json:"kind"`
	Configured      bool         `json:"configured"`
	SSH             string       `json:"ssh,omitempty"`
	Serial          string       `json:"serial,omitempty"`
	AVD             string       `json:"avd,omitempty"`
	Model           string       `json:"model,omitempty"`
	Product         string       `json:"product,omitempty"`
	LeaseKey        string       `json:"leaseKey,omitempty"`
	Connected       bool         `json:"connected"`
	ConnectionState string       `json:"connectionState"`
	CheckedAt       string       `json:"checkedAt,omitempty"`
	ProbeAgeMs      int64        `json:"probeAgeMs"`
	ProbeCached     bool         `json:"probeCached"`
	Use             string       `json:"use"`
	Lease           *deviceLease `json:"lease,omitempty"`
}

// DevicesSnapshot is the unified read-only device discovery snapshot returned
// by CollectDevicesSnapshot.
type DevicesSnapshot struct {
	Devices      []DeviceStatus `json:"devices"`
	LeasesStatus string         `json:"leasesStatus"`
	ADBStatus    string         `json:"adbStatus"`
	ProbeCached  bool           `json:"probeCached"`
	ProbeAgeMs   int64          `json:"probeAgeMs"`
	CheckedAt    string         `json:"checkedAt,omitempty"`
}

// devicesProbeCache persists short-lived connectivity probe results only.
// Lease state is never cached here.
type devicesProbeCache struct {
	Schema            int                           `json:"schema"`
	ConfigFingerprint string                        `json:"configFingerprint"`
	CheckedAtUnixMs   int64                         `json:"checkedAtUnixMs"`
	CheckedAt         string                        `json:"checkedAt"`
	ADBStatus         string                        `json:"adbStatus"`
	ADBDevices        []cachedADBDevice             `json:"adbDevices,omitempty"`
	WindowsProbes     map[string]cachedWindowsProbe `json:"windowsProbes,omitempty"`
}

type cachedADBDevice struct {
	Serial  string `json:"serial"`
	State   string `json:"state"`
	Model   string `json:"model,omitempty"`
	Product string `json:"product,omitempty"`
}

type cachedWindowsProbe struct {
	Connected       bool   `json:"connected"`
	ConnectionState string `json:"connectionState"`
	CheckedAtUnixMs int64  `json:"checkedAtUnixMs"`
	CheckedAt       string `json:"checkedAt"`
}

var (
	devicesProbeNowFn    = func() time.Time { return time.Now().UTC() }
	devicesLoadConfigFn  = loadRemoteHosts
	devicesLoadLeasesFn  = loadDeviceLeases
	devicesSSHLookPathFn = exec.LookPath
	devicesSSHExecFn     = defaultSSHProbeExec
	devicesSSHProbeFn    = probeWindowsHostSSH
)

// CollectDevicesSnapshot gathers configured devices and unconfigured attached
// Android devices, probes connectivity concurrently with a short-lived shared
// connectivity-only cache in statedir, and joins always-fresh read-only lease
// state on every call.
func CollectDevicesSnapshot(ctx context.Context, opts DevicesSnapshotOptions) (DevicesSnapshot, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	kindFilter, err := normalizeDevicesKindFilter(opts.Kind)
	if err != nil {
		return DevicesSnapshot{}, err
	}
	if opts.Timeout < 0 {
		return DevicesSnapshot{}, fmt.Errorf("devices probe timeout must not be negative: %s", opts.Timeout)
	}
	nameFilter := strings.TrimSpace(opts.Name)
	isFiltered := kindFilter != "" || nameFilter != ""

	cfg, err := devicesLoadConfigFn()
	if err != nil {
		return DevicesSnapshot{}, err
	}

	probeTimeout := opts.Timeout
	if probeTimeout <= 0 {
		ms := cfg.Devices.ProbeTimeoutMs
		if ms <= 0 {
			ms = defaultDevicesProbeTimeoutMs
		}
		probeTimeout = time.Duration(ms) * time.Millisecond
	}
	cacheTTL := time.Duration(cfg.Devices.CacheTTLSeconds) * time.Second
	fingerprint := computeDevicesConfigFingerprint(cfg)
	now := devicesProbeNowFn().UTC()

	var (
		adbStatus     string
		adbDevices    []cachedADBDevice
		windowsProbes map[string]cachedWindowsProbe
		probeCached   bool
		probeAgeMs    int64
		checkedAt     string
	)

	memCache := opts.Cache
	if memCache == nil {
		memCache = activeGatewayDeviceProbeCache()
	}
	var stateDirKey string
	if memCache != nil {
		if dir, derr := statedir.Dir(); derr == nil {
			stateDirKey = dir
		}
	}

	if !opts.Fresh && cacheTTL > 0 {
		if memCache != nil {
			if cached, ageMs, ok := memCache.Get(stateDirKey, fingerprint, cacheTTL, now); ok {
				adbStatus = cached.ADBStatus
				adbDevices = cached.ADBDevices
				windowsProbes = cached.WindowsProbes
				probeCached = true
				probeAgeMs = ageMs
				checkedAt = cached.CheckedAt
			}
		} else if cached, ageMs, ok := readDevicesProbeCache(fingerprint, cacheTTL, now); ok {
			adbStatus = cached.ADBStatus
			adbDevices = cached.ADBDevices
			windowsProbes = cached.WindowsProbes
			probeCached = true
			probeAgeMs = ageMs
			checkedAt = cached.CheckedAt
		}
	}

	if !probeCached {
		runADB := shouldProbeADB(cfg.Hosts, kindFilter, nameFilter)
		winHosts := selectWindowsHostsToProbe(cfg.Hosts, kindFilter, nameFilter)
		adbStatus, adbDevices, windowsProbes = runConcurrentDeviceProbes(ctx, cfg, winHosts, runADB, probeTimeout)
		finishedAt := devicesProbeNowFn().UTC()
		probeAgeMs = 0
		checkedAt = finishedAt.Format(time.RFC3339)

		if !isFiltered && cacheTTL > 0 {
			cache := devicesProbeCache{
				Schema:            devicesProbeCacheSchema,
				ConfigFingerprint: fingerprint,
				CheckedAtUnixMs:   finishedAt.UnixMilli(),
				CheckedAt:         checkedAt,
				ADBStatus:         adbStatus,
				ADBDevices:        adbDevices,
				WindowsProbes:     windowsProbes,
			}
			if memCache != nil {
				memCache.Put(stateDirKey, fingerprint, cache)
			}
			writeDevicesProbeCacheBestEffort(cache)
		}
	}

	// Lease state is always read fresh and never stored in or served from cache.
	leaseStore := devicesLoadLeasesFn(cfg.Devices.LeasesDir)
	nowMs := devicesProbeNowFn().UTC().UnixMilli()

	devices := assembleDeviceStatuses(cfg.Hosts, adbStatus, adbDevices, windowsProbes, leaseStore, probeCached, probeAgeMs, checkedAt, nowMs)
	devices = filterDeviceStatuses(devices, kindFilter, nameFilter)

	if devices == nil {
		devices = make([]DeviceStatus, 0)
	}
	return DevicesSnapshot{
		Devices:      devices,
		LeasesStatus: leaseStore.Status,
		ADBStatus:    adbStatus,
		ProbeCached:  probeCached,
		ProbeAgeMs:   probeAgeMs,
		CheckedAt:    checkedAt,
	}, nil
}

func normalizeDevicesKindFilter(raw string) (string, error) {
	k := strings.ToLower(strings.TrimSpace(raw))
	switch k {
	case "", remoteHostKindWindows, remoteHostKindAndroid:
		return k, nil
	default:
		return "", fmt.Errorf("invalid device kind filter %q; expected %q or %q", raw, remoteHostKindWindows, remoteHostKindAndroid)
	}
}

func effectiveHostKind(h remoteHost) string {
	if strings.EqualFold(strings.TrimSpace(h.Kind), remoteHostKindAndroid) {
		return remoteHostKindAndroid
	}
	return remoteHostKindWindows
}

func shouldProbeADB(hosts []remoteHost, kindFilter, nameFilter string) bool {
	if kindFilter == remoteHostKindWindows {
		return false
	}
	if nameFilter == "" {
		return true
	}
	matchesWin := false
	matchesAndroid := false
	for _, h := range hosts {
		if !remoteHostMatchesName(h, nameFilter) {
			continue
		}
		if effectiveHostKind(h) == remoteHostKindAndroid {
			matchesAndroid = true
		} else {
			matchesWin = true
		}
	}
	if matchesWin && !matchesAndroid {
		return false
	}
	return true
}

func selectWindowsHostsToProbe(hosts []remoteHost, kindFilter, nameFilter string) []remoteHost {
	if kindFilter == remoteHostKindAndroid {
		return nil
	}
	var out []remoteHost
	for _, h := range hosts {
		if effectiveHostKind(h) != remoteHostKindWindows {
			continue
		}
		if nameFilter != "" && !remoteHostMatchesName(h, nameFilter) {
			continue
		}
		out = append(out, h)
	}
	return out
}

func remoteHostMatchesName(h remoteHost, filter string) bool {
	if strings.EqualFold(h.Name, filter) {
		return true
	}
	if h.Serial != "" {
		if strings.EqualFold(h.Serial, filter) || strings.EqualFold("adb:"+h.Serial, filter) {
			return true
		}
	}
	return false
}

func runConcurrentDeviceProbes(
	ctx context.Context,
	cfg remoteHostsConfig,
	winHosts []remoteHost,
	runADB bool,
	timeout time.Duration,
) (string, []cachedADBDevice, map[string]cachedWindowsProbe) {
	adbStatus := devicesADBStatusSkipped
	var adbDevices []cachedADBDevice
	winProbes := make(map[string]cachedWindowsProbe, len(winHosts))

	var mu sync.Mutex
	var wg sync.WaitGroup

	if runADB {
		wg.Add(1)
		go func() {
			defer wg.Done()
			st, devs := probeADBDevices(ctx, cfg, timeout)
			adbStatus = st
			adbDevices = devs
		}()
	}

	for _, host := range winHosts {
		h := host
		wg.Add(1)
		go func() {
			defer wg.Done()
			sshCtx, cancel := context.WithTimeout(ctx, timeout)
			defer cancel()
			connected, state := devicesSSHProbeFn(sshCtx, h, timeout)
			ts := devicesProbeNowFn().UTC()
			key := strings.ToLower(h.Name)
			mu.Lock()
			winProbes[key] = cachedWindowsProbe{
				Connected:       connected,
				ConnectionState: state,
				CheckedAtUnixMs: ts.UnixMilli(),
				CheckedAt:       ts.Format(time.RFC3339),
			}
			mu.Unlock()
		}()
	}

	wg.Wait()
	return adbStatus, adbDevices, winProbes
}

func probeADBDevices(ctx context.Context, cfg remoteHostsConfig, timeout time.Duration) (string, []cachedADBDevice) {
	adbCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	runner := defaultADBRunnerFactory(cfg)
	res, err := runner.exec(adbCtx, []string{"devices", "-l"})
	if err != nil {
		if isADBErrorKind(err, adbErrNotFound) {
			return devicesADBStatusNotFound, nil
		}
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(adbCtx.Err(), context.DeadlineExceeded) {
			return devicesADBStatusTimeout, nil
		}
		return devicesADBStatusError, nil
	}
	if res.ExitCode != 0 {
		return devicesADBStatusError, nil
	}

	parsed, err := parseADBDevices(res.Stdout)
	if err != nil {
		return devicesADBStatusError, nil
	}
	out := make([]cachedADBDevice, 0, len(parsed))
	for _, dev := range parsed {
		model, product := parseADBDeviceExtras(dev.Extra)
		out = append(out, cachedADBDevice{
			Serial:  dev.Serial,
			State:   dev.State,
			Model:   model,
			Product: product,
		})
	}
	return devicesADBStatusOK, out
}

func parseADBDeviceExtras(extra string) (model, product string) {
	for _, tok := range strings.Fields(extra) {
		if strings.HasPrefix(tok, "model:") {
			model = strings.TrimPrefix(tok, "model:")
		} else if strings.HasPrefix(tok, "product:") {
			product = strings.TrimPrefix(tok, "product:")
		}
	}
	return model, product
}

func mapADBState(state string) (connected bool, connState string) {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "device":
		return true, devicesConnConnected
	case "offline":
		return false, devicesConnOffline
	case "unauthorized":
		return false, devicesConnUnauthorized
	default:
		return false, devicesConnUnknown
	}
}

func buildSSHProbeArgs(host remoteHost, timeout time.Duration) ([]string, error) {
	if err := validateRemoteSSHTarget(host.SSH); err != nil {
		return nil, err
	}
	connectSec := int((timeout + time.Second - 1) / time.Second)
	if connectSec < 1 {
		connectSec = 1
	}
	return []string{
		"-T",
		"-o", "BatchMode=yes",
		"-o", fmt.Sprintf("ConnectTimeout=%d", connectSec),
		"-o", "ConnectionAttempts=1",
		"--", host.SSH,
		"exit", "0",
	}, nil
}

func probeWindowsHostSSH(ctx context.Context, host remoteHost, timeout time.Duration) (bool, string) {
	sshBin, err := devicesSSHLookPathFn("ssh")
	if err != nil {
		return false, devicesConnUnknown
	}
	args, err := buildSSHProbeArgs(host, timeout)
	if err != nil {
		return false, devicesConnDisconnected
	}
	return devicesSSHExecFn(ctx, sshBin, args)
}

func defaultSSHProbeExec(ctx context.Context, binary string, args []string) (bool, string) {
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: childCreationFlags(windows.CREATE_NO_WINDOW)}
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = nil
	cmd.Cancel = func() error {
		if cmd.Process != nil {
			return cmd.Process.Kill()
		}
		return nil
	}
	cmd.WaitDelay = 500 * time.Millisecond

	err := cmd.Run()
	if err == nil {
		return true, devicesConnConnected
	}
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, exec.ErrNotFound) {
		return false, devicesConnUnknown
	}
	return false, devicesConnDisconnected
}

type devicesFingerprintPayload struct {
	ADBPath string                   `json:"adbPath"`
	Hosts   []devicesFingerprintHost `json:"hosts"`
}

type devicesFingerprintHost struct {
	Name   string `json:"name"`
	Kind   string `json:"kind"`
	SSH    string `json:"ssh"`
	Serial string `json:"serial"`
	AVD    string `json:"avd"`
}

func computeDevicesConfigFingerprint(cfg remoteHostsConfig) string {
	payload := devicesFingerprintPayload{
		ADBPath: cfg.ADBPath,
		Hosts:   make([]devicesFingerprintHost, len(cfg.Hosts)),
	}
	for i, h := range cfg.Hosts {
		payload.Hosts[i] = devicesFingerprintHost{
			Name:   h.Name,
			Kind:   effectiveHostKind(h),
			SSH:    h.SSH,
			Serial: h.Serial,
			AVD:    h.AVD,
		}
	}
	raw, _ := json.Marshal(payload)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func devicesProbeCachePath() (string, error) {
	dir, err := statedir.Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, devicesProbeCacheFileName), nil
}

func readDevicesProbeCache(fingerprint string, ttl time.Duration, now time.Time) (devicesProbeCache, int64, bool) {
	path, err := devicesProbeCachePath()
	if err != nil {
		return devicesProbeCache{}, 0, false
	}
	data, err := statedir.ReadFile(path)
	if err != nil {
		return devicesProbeCache{}, 0, false
	}
	var cache devicesProbeCache
	if err := json.Unmarshal(data, &cache); err != nil {
		return devicesProbeCache{}, 0, false
	}
	if cache.Schema != devicesProbeCacheSchema || cache.ConfigFingerprint != fingerprint || cache.CheckedAtUnixMs <= 0 {
		return devicesProbeCache{}, 0, false
	}
	ageMs := now.UnixMilli() - cache.CheckedAtUnixMs
	if ageMs < 0 || ageMs >= ttl.Milliseconds() {
		return devicesProbeCache{}, 0, false
	}
	return cache, ageMs, true
}

func writeDevicesProbeCacheBestEffort(cache devicesProbeCache) {
	path, err := devicesProbeCachePath()
	if err != nil {
		return
	}
	data, err := json.Marshal(cache)
	if err != nil {
		return
	}
	_ = statedir.WriteFileAtomicUnsynced(path, data, 0o600)
}

func assembleDeviceStatuses(
	hosts []remoteHost,
	adbStatus string,
	adbDevices []cachedADBDevice,
	winProbes map[string]cachedWindowsProbe,
	leaseStore deviceLeaseStore,
	probeCached bool,
	cacheAgeMs int64,
	snapshotCheckedAt string,
	nowMs int64,
) []DeviceStatus {
	adbBySerial := make(map[string]cachedADBDevice, len(adbDevices))
	for _, dev := range adbDevices {
		adbBySerial[dev.Serial] = dev
	}

	matchedSerials := make(map[string]bool, len(adbDevices))
	androidMatches := make(map[int]cachedADBDevice)
	var serialLessAndroidIdx []int

	// Pass 1: exact serial match for configured Android hosts with explicit serial.
	for i, h := range hosts {
		if effectiveHostKind(h) != remoteHostKindAndroid {
			continue
		}
		if h.Serial == "" {
			serialLessAndroidIdx = append(serialLessAndroidIdx, i)
			continue
		}
		if dev, ok := adbBySerial[h.Serial]; ok {
			androidMatches[i] = dev
			matchedSerials[dev.Serial] = true
		}
	}

	// Pass 2: unambiguously attach a single serial-less Android host when exactly
	// one attached ADB device remains unmatched.
	if adbStatus == devicesADBStatusOK && len(serialLessAndroidIdx) == 1 {
		var unmatched []cachedADBDevice
		for _, dev := range adbDevices {
			if !matchedSerials[dev.Serial] {
				unmatched = append(unmatched, dev)
			}
		}
		if len(unmatched) == 1 {
			idx := serialLessAndroidIdx[0]
			androidMatches[idx] = unmatched[0]
			matchedSerials[unmatched[0].Serial] = true
		}
	}

	out := make([]DeviceStatus, 0, len(hosts)+len(adbDevices))
	for i, h := range hosts {
		kind := effectiveHostKind(h)
		st := DeviceStatus{
			Name:        h.Name,
			Kind:        kind,
			Configured:  true,
			SSH:         h.SSH,
			Serial:      h.Serial,
			AVD:         h.AVD,
			LeaseKey:    h.LeaseKey,
			CheckedAt:   snapshotCheckedAt,
			ProbeCached: probeCached,
		}
		if probeCached {
			st.ProbeAgeMs = cacheAgeMs
		}

		var runtimeSerial string
		if kind == remoteHostKindWindows {
			if wp, ok := winProbes[strings.ToLower(h.Name)]; ok {
				st.Connected = wp.Connected
				st.ConnectionState = wp.ConnectionState
				if wp.CheckedAt != "" {
					st.CheckedAt = wp.CheckedAt
				}
				if probeCached {
					if wp.CheckedAtUnixMs > 0 {
						age := nowMs - wp.CheckedAtUnixMs
						if age < 0 {
							age = 0
						}
						st.ProbeAgeMs = age
					} else {
						st.ProbeAgeMs = cacheAgeMs
					}
				}
			} else {
				st.ConnectionState = devicesConnUnknown
			}
		} else {
			if adbStatus != devicesADBStatusOK {
				st.ConnectionState = devicesConnUnknown
			} else if dev, ok := androidMatches[i]; ok {
				st.Connected, st.ConnectionState = mapADBState(dev.State)
				st.Serial = dev.Serial
				st.Model = dev.Model
				st.Product = dev.Product
				runtimeSerial = dev.Serial
			} else if h.Serial != "" || len(adbDevices) == 0 {
				st.ConnectionState = devicesConnDisconnected
			} else {
				st.ConnectionState = devicesConnUnknown
			}
		}

		st.Use, st.Lease = leaseStore.matchRemoteHost(h, runtimeSerial, "")
		out = append(out, st)
	}

	var extraADB []cachedADBDevice
	for _, dev := range adbDevices {
		if !matchedSerials[dev.Serial] {
			extraADB = append(extraADB, dev)
		}
	}
	sort.Slice(extraADB, func(i, j int) bool {
		return extraADB[i].Serial < extraADB[j].Serial
	})
	for _, dev := range extraADB {
		connected, connState := mapADBState(dev.State)
		use, lease := leaseStore.matchUnconfiguredADB(dev.Serial, "")
		age := int64(0)
		if probeCached {
			age = cacheAgeMs
		}
		out = append(out, DeviceStatus{
			Name:            dev.Serial,
			Kind:            remoteHostKindAndroid,
			Configured:      false,
			Serial:          dev.Serial,
			Model:           dev.Model,
			Product:         dev.Product,
			Connected:       connected,
			ConnectionState: connState,
			CheckedAt:       snapshotCheckedAt,
			ProbeAgeMs:      age,
			ProbeCached:     probeCached,
			Use:             use,
			Lease:           lease,
		})
	}

	return out
}

func filterDeviceStatuses(devices []DeviceStatus, kindFilter, nameFilter string) []DeviceStatus {
	if kindFilter == "" && nameFilter == "" {
		return devices
	}
	out := make([]DeviceStatus, 0, len(devices))
	for _, d := range devices {
		if kindFilter != "" && !strings.EqualFold(d.Kind, kindFilter) {
			continue
		}
		if nameFilter != "" {
			match := strings.EqualFold(d.Name, nameFilter) ||
				(d.Serial != "" && (strings.EqualFold(d.Serial, nameFilter) || strings.EqualFold("adb:"+d.Serial, nameFilter)))
			if !match {
				continue
			}
		}
		out = append(out, d)
	}
	return out
}
