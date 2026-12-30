//go:build windows

package main

import (
	"container/list"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"filedo/fsx"
	"filedo/gateway"
	"filedo/servwire"
)

const mcpVersionCacheLimit = 2048

type mcpVersionKey struct {
	host string
	path string
}

type mcpSessionVersionKey struct {
	session string
	target  mcpVersionKey
}

type mcpVersionEntry struct {
	key         mcpSessionVersionKey
	origPath    string
	version     string
	invalidated bool
}

// mcpVersionCacheStats holds counters for the shared multi-session version cache.
type mcpVersionCacheStats struct {
	Entries       int    `json:"entries"`
	Limit         int    `json:"limit"`
	Sessions      int    `json:"sessions"`
	Hits          uint64 `json:"hits"`
	Misses        uint64 `json:"misses"`
	Evictions     uint64 `json:"evictions"`
	Invalidations uint64 `json:"invalidations"`
	Trims         uint64 `json:"trims"`
}

// mcpVersionCache stores the last content version token observed by each MCP
// session for each (session, host, canonicalPath), evicting the oldest entry
// on overflow. Reads are isolated per session so one agent's read never masks
// another agent's stale-write check, while writes by one session mark other
// sessions' entries for the same target as invalidated (preserving their old
// version token so their next write fails the stale-write guard).
type mcpVersionCache struct {
	mu        sync.Mutex
	limit     int
	entries   map[mcpSessionVersionKey]*list.Element
	byTarget  map[mcpVersionKey]map[string]*list.Element
	bySession map[string]int
	order     *list.List

	hits          uint64
	misses        uint64
	evictions     uint64
	invalidations uint64
	trims         uint64
}

func newMCPVersionCache(limit int) *mcpVersionCache {
	if limit <= 0 {
		limit = mcpVersionCacheLimit
	}
	return &mcpVersionCache{
		limit:     limit,
		entries:   make(map[mcpSessionVersionKey]*list.Element),
		byTarget:  make(map[mcpVersionKey]map[string]*list.Element),
		bySession: make(map[string]int),
		order:     list.New(),
	}
}

func mcpVersionPathKey(host, path string) (mcpVersionKey, bool) {
	p := strings.TrimSpace(path)
	if p == "" {
		return mcpVersionKey{}, false
	}
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "" {
		if _, stream, err := splitStream(p); err != nil || stream != "" {
			return mcpVersionKey{}, false
		}
		return mcpVersionKey{host: "", path: editTurnKey(p)}, true
	}
	norm := strings.ReplaceAll(p, "/", `\`)
	clean := trimTrailingSeparators(filepath.Clean(norm))
	return mcpVersionKey{host: h, path: strings.ToLower(clean)}, true
}

func (c *mcpVersionCache) len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.order.Len()
}

func (c *mcpVersionCache) insertEntryLocked(key mcpSessionVersionKey, origPath, normVer string) {
	if el, exists := c.entries[key]; exists {
		ent := el.Value.(*mcpVersionEntry)
		ent.origPath = origPath
		ent.version = normVer
		ent.invalidated = false
		c.order.MoveToBack(el)
		return
	}
	el := c.order.PushBack(&mcpVersionEntry{
		key:         key,
		origPath:    origPath,
		version:     normVer,
		invalidated: false,
	})
	c.entries[key] = el
	sessMap := c.byTarget[key.target]
	if sessMap == nil {
		sessMap = make(map[string]*list.Element)
		c.byTarget[key.target] = sessMap
	}
	sessMap[key.session] = el
	c.bySession[key.session]++
}

func (c *mcpVersionCache) removeElementLocked(el *list.Element) {
	ent := c.order.Remove(el).(*mcpVersionEntry)
	delete(c.entries, ent.key)
	if sessMap := c.byTarget[ent.key.target]; sessMap != nil {
		delete(sessMap, ent.key.session)
		if len(sessMap) == 0 {
			delete(c.byTarget, ent.key.target)
		}
	}
	if n := c.bySession[ent.key.session] - 1; n <= 0 {
		delete(c.bySession, ent.key.session)
	} else {
		c.bySession[ent.key.session] = n
	}
}

func (c *mcpVersionCache) trimLocked(target int) int {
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

func (c *mcpVersionCache) invalidateOthersLocked(target mcpVersionKey, writerSession string) {
	sessMap := c.byTarget[target]
	for sess, el := range sessMap {
		if sess == writerSession {
			continue
		}
		ent := el.Value.(*mcpVersionEntry)
		if !ent.invalidated {
			ent.invalidated = true
			c.invalidations++
		}
	}
}

func (c *mcpVersionCache) get(host, path string) (string, bool) {
	return c.getForSession("", host, path)
}

func (c *mcpVersionCache) getForSession(session, host, path string) (string, bool) {
	target, ok := mcpVersionPathKey(host, path)
	if !ok {
		return "", false
	}
	key := mcpSessionVersionKey{session: session, target: target}
	c.mu.Lock()
	defer c.mu.Unlock()
	el, exists := c.entries[key]
	if !exists {
		c.misses++
		return "", false
	}
	c.hits++
	c.order.MoveToBack(el)
	return el.Value.(*mcpVersionEntry).version, true
}

func (c *mcpVersionCache) getFreshForSession(session, host, path string) (version string, found bool, fresh bool) {
	target, ok := mcpVersionPathKey(host, path)
	if !ok {
		return "", false, false
	}
	key := mcpSessionVersionKey{session: session, target: target}
	c.mu.Lock()
	defer c.mu.Unlock()
	el, exists := c.entries[key]
	if !exists {
		c.misses++
		return "", false, false
	}
	c.hits++
	c.order.MoveToBack(el)
	ent := el.Value.(*mcpVersionEntry)
	return ent.version, true, !ent.invalidated
}

func (c *mcpVersionCache) isInvalidatedForSession(session, host, path string) bool {
	target, ok := mcpVersionPathKey(host, path)
	if !ok {
		return false
	}
	key := mcpSessionVersionKey{session: session, target: target}
	c.mu.Lock()
	defer c.mu.Unlock()
	el, exists := c.entries[key]
	if !exists {
		return false
	}
	return el.Value.(*mcpVersionEntry).invalidated
}

func (c *mcpVersionCache) set(host, path, version string) {
	c.setForSession("", host, path, version)
}

func (c *mcpVersionCache) setForSession(session, host, path, version string) {
	normVer, err := parseExpectVersion(version)
	if err != nil {
		return
	}
	target, ok := mcpVersionPathKey(host, path)
	if !ok {
		return
	}
	key := mcpSessionVersionKey{session: session, target: target}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.insertEntryLocked(key, path, normVer)
	c.trimLocked(c.limit)
}

func (c *mcpVersionCache) recordWriteForSession(session, host, path, version string) {
	normVer, err := parseExpectVersion(version)
	if err != nil {
		return
	}
	target, ok := mcpVersionPathKey(host, path)
	if !ok {
		return
	}
	key := mcpSessionVersionKey{session: session, target: target}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.insertEntryLocked(key, path, normVer)
	c.invalidateOthersLocked(target, session)
	c.trimLocked(c.limit)
}

func (c *mcpVersionCache) forget(host, path string) {
	c.forgetForSession("", host, path)
}

func (c *mcpVersionCache) forgetForSession(session, host, path string) {
	target, ok := mcpVersionPathKey(host, path)
	if !ok {
		return
	}
	key := mcpSessionVersionKey{session: session, target: target}
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, exists := c.entries[key]; exists {
		c.removeElementLocked(el)
	}
}

func (c *mcpVersionCache) forgetWriteForSession(session, host, path string) {
	target, ok := mcpVersionPathKey(host, path)
	if !ok {
		return
	}
	key := mcpSessionVersionKey{session: session, target: target}
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, exists := c.entries[key]; exists {
		c.removeElementLocked(el)
	}
	c.invalidateOthersLocked(target, session)
}

// DropSession removes all cached version entries owned by session.
func (c *mcpVersionCache) DropSession(session string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	var victim []*list.Element
	for k, el := range c.entries {
		if k.session == session {
			victim = append(victim, el)
		}
	}
	for _, el := range victim {
		c.removeElementLocked(el)
	}
	return len(victim)
}

// Trim evicts oldest entries until the cache holds at most target entries.
func (c *mcpVersionCache) Trim(target int) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	evicted := c.trimLocked(target)
	if evicted > 0 {
		c.trims++
	}
	return evicted
}

// TrimForPressure trims the cache according to the gateway memory pressure level.
func (c *mcpVersionCache) TrimForPressure(level gateway.PressureLevel) (int, error) {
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
func (c *mcpVersionCache) Stats() mcpVersionCacheStats {
	c.mu.Lock()
	defer c.mu.Unlock()
	return mcpVersionCacheStats{
		Entries:       c.order.Len(),
		Limit:         c.limit,
		Sessions:      len(c.bySession),
		Hits:          c.hits,
		Misses:        c.misses,
		Evictions:     c.evictions,
		Invalidations: c.invalidations,
		Trims:         c.trims,
	}
}

func (c *mcpVersionCache) prefixEntries(host, dirPath string) (string, []mcpVersionEntry) {
	return c.prefixEntriesForSession("", host, dirPath)
}

func (c *mcpVersionCache) prefixEntriesForSession(session, host, dirPath string) (string, []mcpVersionEntry) {
	dirKey, ok := mcpVersionPathKey(host, dirPath)
	if !ok {
		return "", nil
	}
	prefix := strings.TrimSuffix(dirKey.path, `\`) + `\`
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []mcpVersionEntry
	for _, el := range c.entries {
		ent := el.Value.(*mcpVersionEntry)
		if ent.key.session == session && ent.key.target.host == dirKey.host && strings.HasPrefix(ent.key.target.path, prefix) {
			out = append(out, *ent)
		}
	}
	return prefix, out
}

func (c *mcpVersionCache) allPrefixTargets(host, dirPath string) (string, []mcpVersionEntry) {
	dirKey, ok := mcpVersionPathKey(host, dirPath)
	if !ok {
		return "", nil
	}
	prefix := strings.TrimSuffix(dirKey.path, `\`) + `\`
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []mcpVersionEntry
	for target, sessMap := range c.byTarget {
		if target.host != dirKey.host || !strings.HasPrefix(target.path, prefix) {
			continue
		}
		for _, el := range sessMap {
			out = append(out, *el.Value.(*mcpVersionEntry))
			break
		}
	}
	return prefix, out
}

func (c *mcpVersionCache) markPrefixMissing(host, dirPath string) {
	c.markPrefixMissingForSession("", host, dirPath)
}

func (c *mcpVersionCache) markPrefixMissingForSession(session, host, dirPath string) {
	dirKey, ok := mcpVersionPathKey(host, dirPath)
	if !ok {
		return
	}
	prefix := strings.TrimSuffix(dirKey.path, `\`) + `\`
	c.mu.Lock()
	defer c.mu.Unlock()
	for target, sessMap := range c.byTarget {
		if target.host != dirKey.host || !strings.HasPrefix(target.path, prefix) {
			continue
		}
		for sess, el := range sessMap {
			ent := el.Value.(*mcpVersionEntry)
			if sess == session {
				ent.version = versionTokenMissing
				ent.invalidated = false
			} else if !ent.invalidated {
				ent.invalidated = true
				c.invalidations++
			}
		}
	}
}

func (c *mcpVersionCache) forgetPrefix(host, dirPath string) {
	c.forgetPrefixForSession("", host, dirPath)
}

func (c *mcpVersionCache) forgetPrefixForSession(session, host, dirPath string) {
	dirKey, ok := mcpVersionPathKey(host, dirPath)
	if !ok {
		return
	}
	prefix := strings.TrimSuffix(dirKey.path, `\`) + `\`
	c.mu.Lock()
	defer c.mu.Unlock()
	var victim []*list.Element
	for target, sessMap := range c.byTarget {
		if target.host != dirKey.host || !strings.HasPrefix(target.path, prefix) {
			continue
		}
		for sess, el := range sessMap {
			if sess == session {
				victim = append(victim, el)
			} else {
				ent := el.Value.(*mcpVersionEntry)
				if !ent.invalidated {
					ent.invalidated = true
					c.invalidations++
				}
			}
		}
	}
	for _, el := range victim {
		c.removeElementLocked(el)
	}
}

func (c *mcpVersionCache) hasEntryForSession(session, host, path string) bool {
	target, ok := mcpVersionPathKey(host, path)
	if !ok {
		return false
	}
	key := mcpSessionVersionKey{session: session, target: target}
	c.mu.Lock()
	defer c.mu.Unlock()
	_, exists := c.entries[key]
	return exists
}

func (c *mcpVersionCache) invalidateOthers(host, path, writerSession string) {
	target, ok := mcpVersionPathKey(host, path)
	if !ok {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.invalidateOthersLocked(target, writerSession)
}

type mcpMovedPath struct {
	src        string
	dst        string
	dstVersion string
}

func (c *mcpVersionCache) refreshLocalMaskDeleted(maskPath, moveDest string) []mcpMovedPath {
	return c.refreshLocalMaskDeletedForSession("", maskPath, moveDest)
}

func (c *mcpVersionCache) refreshLocalMaskDeletedForSession(session, maskPath, moveDest string) []mcpMovedPath {
	dir := filepath.Dir(maskPath)
	absDir, err := mcpPathArg(dir)
	if err != nil {
		return nil
	}
	var moved []mcpMovedPath
	_, snapshot := c.allPrefixTargets("", absDir)
	for _, ent := range snapshot {
		if _, serr := os.Lstat(ent.origPath); errors.Is(serr, os.ErrNotExist) {
			if c.hasEntryForSession(session, "", ent.origPath) {
				c.recordWriteForSession(session, "", ent.origPath, versionTokenMissing)
			} else {
				c.invalidateOthers("", ent.origPath, session)
			}
			item := mcpMovedPath{src: ent.origPath}
			if moveDest != "" {
				dst := filepath.Join(moveDest, filepath.Base(ent.origPath))
				item.dst = dst
				if v, verr := fileVersionFromFile(dst); verr == nil {
					if c.hasEntryForSession(session, "", ent.origPath) || c.hasEntryForSession(session, "", dst) {
						c.recordWriteForSession(session, "", dst, v)
					} else {
						c.invalidateOthers("", dst, session)
					}
					item.dstVersion = v
				} else {
					c.forgetWriteForSession(session, "", dst)
				}
			}
			moved = append(moved, item)
		}
	}
	return moved
}

func (c *mcpVersionCache) remapSubtreeOnMove(host, srcDir, dstDir string) []mcpMovedPath {
	return c.remapSubtreeOnMoveForSession("", host, srcDir, dstDir)
}

func (c *mcpVersionCache) remapSubtreeOnMoveForSession(session, host, srcDir, dstDir string) []mcpMovedPath {
	srcKey, ok := mcpVersionPathKey(host, srcDir)
	if !ok {
		return nil
	}
	prefix := strings.TrimSuffix(srcKey.path, `\`) + `\`
	_, snapshot := c.allPrefixTargets(host, srcDir)
	srcAbs := srcDir
	if host == "" {
		if a, err := mcpPathArg(srcDir); err == nil {
			srcAbs = a
		}
	}
	var moved []mcpMovedPath
	for _, ent := range snapshot {
		var rel string
		if host == "" {
			if r, rerr := filepath.Rel(srcAbs, ent.origPath); rerr == nil && r != "." && !strings.HasPrefix(r, "..") {
				rel = r
			}
		}
		if rel == "" {
			if len(ent.key.target.path) > len(prefix) {
				rel = ent.key.target.path[len(prefix):]
			} else {
				continue
			}
		}
		sessVer, hasSessSrc := "", false
		c.mu.Lock()
		if el, ok := c.entries[mcpSessionVersionKey{session: session, target: ent.key.target}]; ok {
			sessVer = el.Value.(*mcpVersionEntry).version
			hasSessSrc = true
		}
		c.mu.Unlock()

		if hasSessSrc {
			c.recordWriteForSession(session, host, ent.origPath, versionTokenMissing)
		} else {
			c.invalidateOthers(host, ent.origPath, session)
		}
		dstPath := filepath.Join(dstDir, rel)
		item := mcpMovedPath{src: ent.origPath, dst: dstPath}
		if host == "" {
			if v, verr := fileVersionFromFile(dstPath); verr == nil {
				if hasSessSrc || c.hasEntryForSession(session, "", dstPath) {
					c.recordWriteForSession(session, "", dstPath, v)
				} else {
					c.invalidateOthers("", dstPath, session)
				}
				item.dstVersion = v
			} else {
				c.forgetWriteForSession(session, "", dstPath)
			}
		} else if hasSessSrc && sessVer != versionTokenMissing {
			c.recordWriteForSession(session, host, dstPath, sessVer)
		} else {
			c.forgetWriteForSession(session, host, dstPath)
		}
		moved = append(moved, item)
	}
	return moved
}

func (s *mcpServer) versionCache() *mcpVersionCache {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.versions == nil {
		s.versions = newMCPVersionCache(mcpVersionCacheLimit)
	}
	return s.versions
}

func mcpCloneArgs(args map[string]json.RawMessage) map[string]json.RawMessage {
	out := make(map[string]json.RawMessage, len(args)+1)
	for k, v := range args {
		out[k] = v
	}
	return out
}

// applyWriteTextVersionGuard injects the session-remembered version as
// expect-version when the caller omitted an explicit expected version.
// Explicit caller tokens always win so subagents sharing one MCP process stay
// isolated, and unread paths get no token so blind replace keeps working.
func (s *mcpServer) applyWriteTextVersionGuard(host string, args map[string]json.RawMessage) map[string]json.RawMessage {
	return s.applyWriteTextVersionGuardForSession("", host, args)
}

func (s *mcpServer) applyWriteTextVersionGuardForSession(session, host string, args map[string]json.RawMessage) map[string]json.RawMessage {
	return applyWriteTextVersionGuardOnCache(s.versionCache(), session, host, args)
}

func applyWriteTextVersionGuardOnCache(cache *mcpVersionCache, session, host string, args map[string]json.RawMessage) map[string]json.RawMessage {
	if rawWrites, hasWrites := args["writes"]; hasWrites {
		var rows []map[string]json.RawMessage
		if err := json.Unmarshal(rawWrites, &rows); err != nil || len(rows) == 0 {
			return args
		}
		changed := false
		for _, row := range rows {
			if _, ok := row["expect-version"]; ok {
				continue
			}
			if _, ok := row["expectVersion"]; ok {
				continue
			}
			var kind string
			if rawKind, ok := row["kind"]; ok {
				_ = json.Unmarshal(rawKind, &kind)
				if kind == "dir" {
					continue
				}
			}
			var rawPath string
			if err := json.Unmarshal(row["path"], &rawPath); err != nil || strings.TrimSpace(rawPath) == "" {
				continue
			}
			lookup := rawPath
			if host == "" {
				abs, err := mcpPathArg(rawPath)
				if err != nil {
					continue
				}
				lookup = abs
			}
			ver, ok := cache.getForSession(session, host, lookup)
			if !ok {
				continue
			}
			b, err := json.Marshal(ver)
			if err != nil {
				continue
			}
			row["expect-version"] = b
			changed = true
		}
		if !changed {
			return args
		}
		b, err := json.Marshal(rows)
		if err != nil {
			return args
		}
		out := mcpCloneArgs(args)
		out["writes"] = b
		return out
	}

	if _, ok := args["expect-version"]; ok {
		return args
	}
	if _, ok := args["expectVersion"]; ok {
		return args
	}
	var rawPath string
	if err := json.Unmarshal(args["path"], &rawPath); err != nil || strings.TrimSpace(rawPath) == "" {
		return args
	}
	lookup := rawPath
	if host == "" {
		abs, err := mcpPathArg(rawPath)
		if err != nil {
			return args
		}
		lookup = abs
	}
	ver, ok := cache.getForSession(session, host, lookup)
	if !ok {
		return args
	}
	b, err := json.Marshal(ver)
	if err != nil {
		return args
	}
	out := mcpCloneArgs(args)
	out["expect-version"] = b
	return out
}

func mcpResultJSONBytes(result map[string]interface{}) []byte {
	if result == nil {
		return nil
	}
	switch sc := result["structuredContent"].(type) {
	case json.RawMessage:
		return sc
	case []byte:
		return sc
	default:
		return nil
	}
}

func mcpJSONNumberFloat(numbers map[string]interface{}, key string) float64 {
	if numbers == nil {
		return 0
	}
	if v, ok := numbers[key].(float64); ok {
		return v
	}
	return 0
}

// recordToolVersionResult updates the session version cache from successful
// read_text, write_text, replace_text, delete, move, and move_batch answers and
// records best-effort local delete/move file-activity hints.
func (s *mcpServer) recordToolVersionResult(host, toolName string, args map[string]json.RawMessage, result map[string]interface{}, ci *agentMCPClientInfo) {
	s.recordToolVersionResultForSession("", host, toolName, args, result, ci)
}

func (s *mcpServer) recordToolVersionResultForSession(session, host, toolName string, args map[string]json.RawMessage, result map[string]interface{}, ci *agentMCPClientInfo) {
	recordToolVersionResultOnCache(s.versionCache(), session, host, toolName, args, result, func() fileActivitySession {
		return s.activitySession(ci)
	})
}

func recordToolVersionResultOnCache(cache *mcpVersionCache, session, host, toolName string, args map[string]json.RawMessage, result map[string]interface{}, activityFn func() fileActivitySession) {
	raw := mcpResultJSONBytes(result)
	if len(raw) == 0 {
		return
	}
	isError, _ := result["isError"].(bool)
	var env struct {
		ExitCode  int                    `json:"exitCode"`
		Numbers   map[string]interface{} `json:"numbers"`
		Artifacts map[string]string      `json:"artifacts"`
		Data      json.RawMessage        `json:"data"`
	}
	if err := json.Unmarshal(raw, &env); err != nil || len(env.Data) == 0 {
		return
	}
	emitActivity := func(events []servwire.FileActivityEvent) {
		if activityFn != nil && len(events) > 0 {
			recordFileActivityTouchesWithSession(activityFn(), events)
		}
	}

	switch toolName {
	case "read_text":
		var d struct {
			Path    string `json:"path"`
			Version string `json:"version"`
			Parts   []struct {
				Path    string `json:"path"`
				Version string `json:"version"`
				Error   string `json:"error"`
			} `json:"parts"`
		}
		if json.Unmarshal(env.Data, &d) != nil {
			return
		}
		if !isError && env.ExitCode == 0 && d.Path != "" && d.Version != "" {
			cache.setForSession(session, host, d.Path, d.Version)
		}
		for _, part := range d.Parts {
			if part.Error == "" && part.Path != "" && part.Version != "" {
				cache.setForSession(session, host, part.Path, part.Version)
			}
		}

	case "write_text":
		var d struct {
			Path    string `json:"path"`
			Status  string `json:"status"`
			Version string `json:"version"`
			Files   []struct {
				Path    string `json:"path"`
				Status  string `json:"status"`
				Version string `json:"version"`
			} `json:"files"`
		}
		if json.Unmarshal(env.Data, &d) != nil {
			return
		}
		if !isError && env.ExitCode == 0 && d.Path != "" && d.Version != "" {
			if d.Status == writeSkippedUnchanged {
				cache.setForSession(session, host, d.Path, d.Version)
			} else {
				cache.recordWriteForSession(session, host, d.Path, d.Version)
			}
		}
		for _, f := range d.Files {
			if f.Path == "" || f.Version == "" {
				continue
			}
			switch f.Status {
			case writeSkippedUnchanged:
				cache.setForSession(session, host, f.Path, f.Version)
			case writeWritten:
				cache.recordWriteForSession(session, host, f.Path, f.Version)
			}
		}

	case "replace_text":
		if isError || env.ExitCode != 0 || mcpBoolOn(args["dry-run"]) {
			return
		}
		var d struct {
			DryRun bool `json:"dryRun"`
			Files  []struct {
				Path    string `json:"path"`
				Changed bool   `json:"changed"`
			} `json:"files"`
		}
		if json.Unmarshal(env.Data, &d) != nil || d.DryRun {
			return
		}
		for _, f := range d.Files {
			if !f.Changed || f.Path == "" {
				continue
			}
			if host == "" {
				if v, err := fileVersionFromFile(f.Path); err == nil {
					cache.recordWriteForSession(session, "", f.Path, v)
				} else {
					cache.forgetWriteForSession(session, "", f.Path)
				}
			} else {
				cache.forgetWriteForSession(session, host, f.Path)
			}
		}

	case "delete":
		if isError || env.ExitCode != 0 || mcpBoolOn(args["dry-run"]) {
			return
		}
		paths, err := mcpStrings(args["paths"], true)
		if err != nil {
			return
		}
		deletedCount := mcpJSONNumberFloat(env.Numbers, "deletedFiles")
		deletedFolders := mcpJSONNumberFloat(env.Numbers, "deletedFolders")
		didDelete := deletedCount > 0 || deletedFolders > 0
		var activityEvents []servwire.FileActivityEvent
		for _, p := range paths {
			if fsx.HasMask(p) {
				if host == "" {
					removed := cache.refreshLocalMaskDeletedForSession(session, p, "")
					if didDelete {
						for _, item := range removed {
							activityEvents = append(activityEvents, servwire.FileActivityEvent{
								Path:   item.src,
								Action: servwire.FileActivityActionDelete,
							})
						}
					}
				} else if didDelete {
					cache.forgetPrefixForSession(session, host, filepath.Dir(p))
				}
				continue
			}
			if host == "" {
				abs, aerr := mcpPathArg(p)
				if aerr != nil {
					continue
				}
				_, subEntries := cache.prefixEntriesForSession(session, "", abs)
				if _, serr := os.Lstat(abs); errors.Is(serr, os.ErrNotExist) {
					cache.recordWriteForSession(session, "", abs, versionTokenMissing)
					cache.markPrefixMissingForSession(session, "", abs)
					if didDelete {
						activityEvents = append(activityEvents, servwire.FileActivityEvent{
							Path:   abs,
							Action: servwire.FileActivityActionDelete,
						})
						for _, ent := range subEntries {
							activityEvents = append(activityEvents, servwire.FileActivityEvent{
								Path:   ent.origPath,
								Action: servwire.FileActivityActionDelete,
							})
						}
					}
				}
			} else if didDelete {
				cache.recordWriteForSession(session, host, p, versionTokenMissing)
				cache.markPrefixMissingForSession(session, host, p)
			}
		}
		if host == "" && len(activityEvents) > 0 {
			emitActivity(activityEvents)
		}

	case "move":
		if isError || env.ExitCode != 0 || mcpBoolOn(args["dry-run"]) {
			return
		}
		sources, err := mcpStrings(args["sources"], true)
		if err != nil || len(sources) == 0 {
			return
		}
		var destArg, toArg string
		_ = json.Unmarshal(args["destination"], &destArg)
		_ = json.Unmarshal(args["to"], &toArg)
		var d struct {
			Destination string `json:"destination"`
		}
		_ = json.Unmarshal(env.Data, &d)
		movedFiles := mcpJSONNumberFloat(env.Numbers, "movedFiles")
		movedFolders := mcpJSONNumberFloat(env.Numbers, "movedFolders")
		movedEmptyFolders := mcpJSONNumberFloat(env.Numbers, "movedEmptyFolders")
		remoteMoved := movedFiles > 0 || movedFolders > 0 || movedEmptyFolders > 0 || env.Artifacts["destination"] != "" || d.Destination != ""
		artDst := firstNonEmpty(env.Artifacts["destination"], d.Destination)
		var activityEvents []servwire.FileActivityEvent

		if len(sources) == 1 && !fsx.HasMask(sources[0]) {
			src := sources[0]
			if host == "" {
				srcAbs, serr := mcpPathArg(src)
				if serr != nil {
					return
				}
				_, lerr := os.Lstat(srcAbs)
				srcGone := errors.Is(lerr, os.ErrNotExist)
				dstPath := artDst
				if dstPath == "" {
					if toArg != "" {
						dstPath, _ = mcpPathArg(toArg)
						if dstAbs := dstPath; dstAbs != "" {
							if info, ierr := os.Stat(dstAbs); ierr == nil && info.IsDir() {
								dstPath = filepath.Join(dstAbs, filepath.Base(srcAbs))
							}
						}
					} else if destArg != "" {
						if destAbs, derr := mcpPathArg(destArg); derr == nil {
							dstPath = filepath.Join(destAbs, filepath.Base(srcAbs))
						}
					}
				}
				if srcGone || (toArg != "" && dstPath != "" && isCaseOnlyRename(srcAbs, dstPath)) {
					cache.recordWriteForSession(session, "", srcAbs, versionTokenMissing)
					activityEvents = append(activityEvents, servwire.FileActivityEvent{
						Path:   srcAbs,
						Action: servwire.FileActivityActionMove,
					})
					if dstPath != "" {
						if v, verr := fileVersionFromFile(dstPath); verr == nil {
							cache.recordWriteForSession(session, "", dstPath, v)
							activityEvents = append(activityEvents, servwire.FileActivityEvent{
								Path:    dstPath,
								Action:  servwire.FileActivityActionMove,
								Version: v,
							})
						} else {
							for _, rm := range cache.remapSubtreeOnMoveForSession(session, "", srcAbs, dstPath) {
								activityEvents = append(activityEvents, servwire.FileActivityEvent{
									Path:   rm.src,
									Action: servwire.FileActivityActionMove,
								})
								if rm.dst != "" {
									activityEvents = append(activityEvents, servwire.FileActivityEvent{
										Path:    rm.dst,
										Action:  servwire.FileActivityActionMove,
										Version: rm.dstVersion,
									})
								}
							}
						}
					}
					if len(activityEvents) > 0 {
						emitActivity(activityEvents)
					}
				}
				return
			}
			if !remoteMoved {
				return
			}
			prevVer, hasPrev := cache.getForSession(session, host, src)
			cache.recordWriteForSession(session, host, src, versionTokenMissing)
			dstPath := artDst
			if dstPath == "" {
				if toArg != "" {
					dstPath = toArg
				} else if destArg != "" {
					dstPath = filepath.Join(destArg, remoteWindowsBase(src))
				}
			}
			if dstPath != "" {
				if hasPrev && prevVer != versionTokenMissing {
					cache.recordWriteForSession(session, host, dstPath, prevVer)
				} else {
					cache.forgetWriteForSession(session, host, dstPath)
				}
				cache.remapSubtreeOnMoveForSession(session, host, src, dstPath)
			}
			return
		}

		for _, src := range sources {
			if fsx.HasMask(src) {
				if host == "" {
					destAbs, _ := mcpPathArg(destArg)
					for _, item := range cache.refreshLocalMaskDeletedForSession(session, src, destAbs) {
						activityEvents = append(activityEvents, servwire.FileActivityEvent{
							Path:   item.src,
							Action: servwire.FileActivityActionMove,
						})
						if item.dst != "" {
							activityEvents = append(activityEvents, servwire.FileActivityEvent{
								Path:    item.dst,
								Action:  servwire.FileActivityActionMove,
								Version: item.dstVersion,
							})
						}
					}
				} else if remoteMoved {
					cache.forgetPrefixForSession(session, host, filepath.Dir(src))
				}
				continue
			}
			if host == "" {
				srcAbs, serr := mcpPathArg(src)
				if serr != nil {
					continue
				}
				if _, lerr := os.Lstat(srcAbs); errors.Is(lerr, os.ErrNotExist) {
					cache.recordWriteForSession(session, "", srcAbs, versionTokenMissing)
					activityEvents = append(activityEvents, servwire.FileActivityEvent{
						Path:   srcAbs,
						Action: servwire.FileActivityActionMove,
					})
					if destArg != "" {
						if destAbs, derr := mcpPathArg(destArg); derr == nil {
							dstPath := filepath.Join(destAbs, filepath.Base(srcAbs))
							if v, verr := fileVersionFromFile(dstPath); verr == nil {
								cache.recordWriteForSession(session, "", dstPath, v)
								activityEvents = append(activityEvents, servwire.FileActivityEvent{
									Path:    dstPath,
									Action:  servwire.FileActivityActionMove,
									Version: v,
								})
							} else {
								for _, rm := range cache.remapSubtreeOnMoveForSession(session, "", srcAbs, dstPath) {
									activityEvents = append(activityEvents, servwire.FileActivityEvent{
										Path:   rm.src,
										Action: servwire.FileActivityActionMove,
									})
									if rm.dst != "" {
										activityEvents = append(activityEvents, servwire.FileActivityEvent{
											Path:    rm.dst,
											Action:  servwire.FileActivityActionMove,
											Version: rm.dstVersion,
										})
									}
								}
							}
						}
					}
				}
			} else if remoteMoved {
				prevVer, hasPrev := cache.getForSession(session, host, src)
				cache.recordWriteForSession(session, host, src, versionTokenMissing)
				if destArg != "" {
					dstPath := filepath.Join(destArg, remoteWindowsBase(src))
					if hasPrev && prevVer != versionTokenMissing {
						cache.recordWriteForSession(session, host, dstPath, prevVer)
					} else {
						cache.forgetWriteForSession(session, host, dstPath)
					}
					cache.remapSubtreeOnMoveForSession(session, host, src, dstPath)
				}
			}
		}
		if host == "" && len(activityEvents) > 0 {
			emitActivity(activityEvents)
		}

	case "move_batch":
		if isError || env.ExitCode != 0 || mcpBoolOn(args["dry-run"]) {
			return
		}
		var d struct {
			Files []struct {
				Src    string `json:"src"`
				Dst    string `json:"dst"`
				Status string `json:"status"`
				SHA256 string `json:"sha256"`
			} `json:"files"`
		}
		if json.Unmarshal(env.Data, &d) != nil {
			return
		}
		var activityEvents []servwire.FileActivityEvent
		for _, f := range d.Files {
			if f.Status != "moved" || f.Src == "" {
				continue
			}
			prevVer, hasPrev := cache.getForSession(session, host, f.Src)
			cache.recordWriteForSession(session, host, f.Src, versionTokenMissing)
			if host == "" {
				activityEvents = append(activityEvents, servwire.FileActivityEvent{
					Path:   f.Src,
					Action: servwire.FileActivityActionMove,
				})
			}
			if f.Dst == "" {
				continue
			}
			switch {
			case f.SHA256 != "":
				dstVer := fileVersionFromSHA256Hex(f.SHA256)
				cache.recordWriteForSession(session, host, f.Dst, dstVer)
				if host == "" {
					activityEvents = append(activityEvents, servwire.FileActivityEvent{
						Path:    f.Dst,
						Action:  servwire.FileActivityActionMove,
						Version: dstVer,
					})
				}
			case host == "":
				var dstVer string
				if v, verr := fileVersionFromFile(f.Dst); verr == nil {
					cache.recordWriteForSession(session, "", f.Dst, v)
					dstVer = v
				} else {
					cache.forgetWriteForSession(session, "", f.Dst)
				}
				activityEvents = append(activityEvents, servwire.FileActivityEvent{
					Path:    f.Dst,
					Action:  servwire.FileActivityActionMove,
					Version: dstVer,
				})
			case hasPrev && prevVer != versionTokenMissing:
				cache.recordWriteForSession(session, host, f.Dst, prevVer)
			default:
				cache.forgetWriteForSession(session, host, f.Dst)
			}
		}
		if host == "" && len(activityEvents) > 0 {
			emitActivity(activityEvents)
		}
	}
}
