//go:build windows

package main

import (
	"container/list"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"filedo/gateway"
)

const defaultGatewayDeviceProbeCacheLimit = 64

type gatewayDeviceProbeKey struct {
	stateDir    string
	fingerprint string
}

type gatewayDeviceProbeEntry struct {
	key   gatewayDeviceProbeKey
	value devicesProbeCache
}

// gatewayDeviceProbeCacheStats holds counters for the shared in-memory device
// connectivity cache.
type gatewayDeviceProbeCacheStats struct {
	Entries   int    `json:"entries"`
	Limit     int    `json:"limit"`
	Hits      uint64 `json:"hits"`
	Misses    uint64 `json:"misses"`
	Evictions uint64 `json:"evictions"`
	Trims     uint64 `json:"trims"`
}

// gatewayDeviceProbeCache holds short-lived connectivity-only probe snapshots
// in memory for the resident gateway. Lease state is never stored here.
type gatewayDeviceProbeCache struct {
	mu      sync.Mutex
	limit   int
	entries map[gatewayDeviceProbeKey]*list.Element
	order   *list.List

	hits      uint64
	misses    uint64
	evictions uint64
	trims     uint64
}

func newGatewayDeviceProbeCache(limit int) *gatewayDeviceProbeCache {
	if limit <= 0 {
		limit = defaultGatewayDeviceProbeCacheLimit
	}
	return &gatewayDeviceProbeCache{
		limit:   limit,
		entries: make(map[gatewayDeviceProbeKey]*list.Element),
		order:   list.New(),
	}
}

func normalizeGatewayStateDirKey(stateDir string) string {
	s := strings.TrimSpace(stateDir)
	if s == "" {
		return ""
	}
	return strings.ToLower(trimTrailingSeparators(filepath.Clean(s)))
}

func cloneDevicesProbeCache(in devicesProbeCache) devicesProbeCache {
	out := in
	if in.ADBDevices != nil {
		out.ADBDevices = make([]cachedADBDevice, len(in.ADBDevices))
		copy(out.ADBDevices, in.ADBDevices)
	}
	if in.WindowsProbes != nil {
		out.WindowsProbes = make(map[string]cachedWindowsProbe, len(in.WindowsProbes))
		for k, v := range in.WindowsProbes {
			out.WindowsProbes[k] = v
		}
	}
	return out
}

// Get returns a deep copy of a non-expired connectivity snapshot when present.
// Lease state is never cached or returned here.
func (c *gatewayDeviceProbeCache) Get(stateDir, fingerprint string, ttl time.Duration, now time.Time) (devicesProbeCache, int64, bool) {
	if ttl <= 0 || fingerprint == "" {
		c.mu.Lock()
		c.misses++
		c.mu.Unlock()
		return devicesProbeCache{}, 0, false
	}
	key := gatewayDeviceProbeKey{
		stateDir:    normalizeGatewayStateDirKey(stateDir),
		fingerprint: fingerprint,
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	el, ok := c.entries[key]
	if !ok {
		c.misses++
		return devicesProbeCache{}, 0, false
	}
	ent := el.Value.(*gatewayDeviceProbeEntry)
	if ent.value.Schema != devicesProbeCacheSchema || ent.value.CheckedAtUnixMs <= 0 {
		c.removeElementLocked(el)
		c.evictions++
		c.misses++
		return devicesProbeCache{}, 0, false
	}
	ageMs := now.UnixMilli() - ent.value.CheckedAtUnixMs
	if ageMs < 0 || ageMs >= ttl.Milliseconds() {
		c.removeElementLocked(el)
		c.evictions++
		c.misses++
		return devicesProbeCache{}, 0, false
	}
	c.order.MoveToBack(el)
	c.hits++
	return cloneDevicesProbeCache(ent.value), ageMs, true
}

// Put stores a deep copy of a connectivity-only probe snapshot, evicting the
// oldest entry when the configured entry ceiling is exceeded.
func (c *gatewayDeviceProbeCache) Put(stateDir, fingerprint string, val devicesProbeCache) {
	if fingerprint == "" {
		return
	}
	key := gatewayDeviceProbeKey{
		stateDir:    normalizeGatewayStateDirKey(stateDir),
		fingerprint: fingerprint,
	}
	cloned := cloneDevicesProbeCache(val)
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, exists := c.entries[key]; exists {
		el.Value.(*gatewayDeviceProbeEntry).value = cloned
		c.order.MoveToBack(el)
		return
	}
	el := c.order.PushBack(&gatewayDeviceProbeEntry{
		key:   key,
		value: cloned,
	})
	c.entries[key] = el
	c.trimLocked(c.limit)
}

func (c *gatewayDeviceProbeCache) removeElementLocked(el *list.Element) {
	ent := c.order.Remove(el).(*gatewayDeviceProbeEntry)
	delete(c.entries, ent.key)
}

func (c *gatewayDeviceProbeCache) trimLocked(target int) int {
	if target < 0 {
		target = 0
	}
	evicted := 0
	for c.order.Len() > target {
		front := c.order.Front()
		if front == nil {
			break
		}
		c.removeElementLocked(front)
		evicted++
	}
	if evicted > 0 {
		c.evictions += uint64(evicted)
	}
	return evicted
}

// Len returns the number of entries currently held in cache.
func (c *gatewayDeviceProbeCache) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.order.Len()
}

// Clear evicts all cached connectivity snapshots and returns how many were removed.
func (c *gatewayDeviceProbeCache) Clear() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	evicted := c.trimLocked(0)
	if evicted > 0 {
		c.trims++
	}
	return evicted
}

// Trim evicts oldest connectivity snapshots until at most target entries remain.
func (c *gatewayDeviceProbeCache) Trim(target int) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	evicted := c.trimLocked(target)
	if evicted > 0 {
		c.trims++
	}
	return evicted
}

// TrimForPressure trims the cache according to the gateway memory pressure level.
func (c *gatewayDeviceProbeCache) TrimForPressure(level gateway.PressureLevel) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var target int
	switch level {
	case gateway.PressureElevated:
		target = c.order.Len() / 2
	case gateway.PressureHigh:
		target = 0
	default:
		return 0, nil
	}
	evicted := c.trimLocked(target)
	if evicted > 0 {
		c.trims++
	}
	return evicted, nil
}

// Stats returns a point-in-time snapshot of cache size and counters.
func (c *gatewayDeviceProbeCache) Stats() gatewayDeviceProbeCacheStats {
	c.mu.Lock()
	defer c.mu.Unlock()
	return gatewayDeviceProbeCacheStats{
		Entries:   c.order.Len(),
		Limit:     c.limit,
		Hits:      c.hits,
		Misses:    c.misses,
		Evictions: c.evictions,
		Trims:     c.trims,
	}
}

var (
	activeGatewayDeviceProbeCacheMu  sync.RWMutex
	activeGatewayDeviceProbeCachePtr *gatewayDeviceProbeCache
)

func activeGatewayDeviceProbeCache() *gatewayDeviceProbeCache {
	activeGatewayDeviceProbeCacheMu.RLock()
	defer activeGatewayDeviceProbeCacheMu.RUnlock()
	return activeGatewayDeviceProbeCachePtr
}

func setActiveGatewayDeviceProbeCache(c *gatewayDeviceProbeCache) *gatewayDeviceProbeCache {
	activeGatewayDeviceProbeCacheMu.Lock()
	prev := activeGatewayDeviceProbeCachePtr
	activeGatewayDeviceProbeCachePtr = c
	activeGatewayDeviceProbeCacheMu.Unlock()
	return prev
}

// gatewayCachesSnapshot aggregates shared cache, SSH pool, and history writer
// metrics for gateway status payloads.
type gatewayCachesSnapshot struct {
	Versions *mcpVersionCacheStats         `json:"versions,omitempty"`
	Devices  *gatewayDeviceProbeCacheStats `json:"devices,omitempty"`
	SSHPool  *remoteMCPPoolStats           `json:"sshPool,omitempty"`
	History  *gatewayHistoryStats          `json:"history,omitempty"`
}

func collectGatewayCachesSnapshot(
	versions *mcpVersionCache,
	devices *gatewayDeviceProbeCache,
	sshPool *remoteMCPPool,
	history *gatewayHistoryWriter,
) gatewayCachesSnapshot {
	var snap gatewayCachesSnapshot
	if versions != nil {
		s := versions.Stats()
		snap.Versions = &s
	}
	if devices != nil {
		s := devices.Stats()
		snap.Devices = &s
	}
	if sshPool != nil {
		s := sshPool.Stats()
		snap.SSHPool = &s
	}
	if history != nil {
		s := history.Stats()
		snap.History = &s
	}
	return snap
}
