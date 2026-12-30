package main

import (
	"fmt"
	"path"
	"path/filepath"
	"strings"
	"sync/atomic"

	"filedo/inspectrule"
)

// copyExcludeRule is one validated --exclude-dir, --exclude-file, or --keep-dir
// rule (FILEDO-0359, FILEDO-1491). Patterns use plain names and shell-style
// globs (*, ?, [...], and ** across path segments), never regular expressions,
// and match case-insensitively on Windows.
type copyExcludeRule struct {
	kind      string   // "dir", "file", or "keep-dir"
	raw       string   // caller-supplied rule spelling for reporting
	norm      string   // lowercased, slash-normalized glob pattern
	hasSlash  bool     // true when the pattern targets relative path instead of basename
	hasDouble bool     // true when the pattern contains a "**" path segment
	segs      []string // pre-split slash segments when hasDouble is true
}

// copyExcludeFilter is the immutable set of exclude and keep-dir rules parsed
// for one command dispatch. A nil or empty filter excludes nothing.
type copyExcludeFilter struct {
	rules    []copyExcludeRule
	keepDirs []copyExcludeRule
	seen     map[string]bool
}

// copyExcludeRuleCount is one element of the machine-readable data.excludedByRule
// breakdown emitted when exclude rules are active.
type copyExcludeRuleCount struct {
	Kind    string `json:"kind"`
	Rule    string `json:"rule"`
	Matched int64  `json:"matched"`
}

func newCopyExcludeFilter() *copyExcludeFilter {
	return &copyExcludeFilter{
		seen: make(map[string]bool),
	}
}

func (f *copyExcludeFilter) empty() bool {
	return f == nil || (len(f.rules) == 0 && len(f.keepDirs) == 0)
}

func parseFilterGlobSegments(norm string) (segs []string, hasDouble bool) {
	parts := strings.Split(norm, "/")
	for _, p := range parts {
		if p == "**" {
			hasDouble = true
			if len(segs) > 0 && segs[len(segs)-1] == "**" {
				continue
			}
		}
		segs = append(segs, p)
	}
	if !hasDouble {
		return nil, false
	}
	return segs, true
}

func validateFilterGlob(flagName, norm, raw string) error {
	for _, seg := range strings.Split(norm, "/") {
		if seg == "**" {
			continue
		}
		if _, err := path.Match(seg, "test"); err != nil {
			return exitClassf(10, "invalid %s pattern %q: %v", flagName, raw, err)
		}
	}
	return nil
}

// matchGlobSegments matches slash-split glob segments (with "**") against a
// slash-split relative path. Leading and interior "**" match zero or more
// segments; a trailing "**" matches one or more segments so "src/**" matches
// entries below "src" without matching "src" itself.
func matchGlobSegments(pSegs, tSegs []string) bool {
	T := len(tSegs)
	dp := make([]bool, T+1)
	dp[0] = true
	for i, pSeg := range pSegs {
		if pSeg == "**" {
			if i == len(pSegs)-1 {
				for j := 0; j < T; j++ {
					if dp[j] {
						return true
					}
				}
				return false
			}
			next := make([]bool, T+1)
			matched := false
			for j := 0; j <= T; j++ {
				if dp[j] {
					matched = true
				}
				next[j] = matched
			}
			dp = next
			continue
		}
		next := make([]bool, T+1)
		for j := 0; j < T; j++ {
			if dp[j] && inspectrule.Glob(pSeg, tSegs[j]) {
				next[j+1] = true
			}
		}
		dp = next
	}
	return dp[T]
}

func (f *copyExcludeFilter) addDir(flagName, raw string) error {
	if strings.TrimSpace(raw) == "" {
		return exitClassf(10, "%s pattern cannot be empty", flagName)
	}
	norm := strings.ReplaceAll(raw, `\`, `/`)
	for strings.HasPrefix(norm, "./") {
		norm = strings.TrimPrefix(norm, "./")
	}
	norm = strings.TrimRight(norm, "/")
	if norm == "" || norm == "." {
		return exitClassf(10, "%s pattern cannot be empty", flagName)
	}
	norm = strings.ToLower(norm)
	if err := validateFilterGlob(flagName, norm, raw); err != nil {
		return err
	}
	dedupKey := "dir:" + norm
	if f.seen[dedupKey] {
		return nil
	}
	f.seen[dedupKey] = true
	segs, hasDouble := parseFilterGlobSegments(norm)
	f.rules = append(f.rules, copyExcludeRule{
		kind:      "dir",
		raw:       raw,
		norm:      norm,
		hasSlash:  strings.Contains(norm, "/"),
		hasDouble: hasDouble,
		segs:      segs,
	})
	return nil
}

func (f *copyExcludeFilter) addKeepDir(flagName, raw string) error {
	if strings.TrimSpace(raw) == "" {
		return exitClassf(10, "%s pattern cannot be empty", flagName)
	}
	norm := strings.ReplaceAll(raw, `\`, `/`)
	for strings.HasPrefix(norm, "./") {
		norm = strings.TrimPrefix(norm, "./")
	}
	norm = strings.TrimRight(norm, "/")
	if norm == "" || norm == "." {
		return exitClassf(10, "%s pattern cannot be empty", flagName)
	}
	norm = strings.ToLower(norm)
	if err := validateFilterGlob(flagName, norm, raw); err != nil {
		return err
	}
	dedupKey := "keep-dir:" + norm
	if f.seen[dedupKey] {
		return nil
	}
	f.seen[dedupKey] = true
	segs, hasDouble := parseFilterGlobSegments(norm)
	f.keepDirs = append(f.keepDirs, copyExcludeRule{
		kind:      "keep-dir",
		raw:       raw,
		norm:      norm,
		hasSlash:  strings.Contains(norm, "/"),
		hasDouble: hasDouble,
		segs:      segs,
	})
	return nil
}

func (f *copyExcludeFilter) addFile(flagName, raw string) error {
	if strings.TrimSpace(raw) == "" {
		return exitClassf(10, "%s pattern cannot be empty", flagName)
	}
	norm := strings.ReplaceAll(raw, `\`, `/`)
	for strings.HasPrefix(norm, "./") {
		norm = strings.TrimPrefix(norm, "./")
	}
	if norm == "" || norm == "." || strings.HasSuffix(norm, "/") {
		return exitClassf(10, "%s pattern cannot be empty or end with a path separator", flagName)
	}
	norm = strings.ToLower(norm)
	if err := validateFilterGlob(flagName, norm, raw); err != nil {
		return err
	}
	dedupKey := "file:" + norm
	if f.seen[dedupKey] {
		return nil
	}
	f.seen[dedupKey] = true
	segs, hasDouble := parseFilterGlobSegments(norm)
	f.rules = append(f.rules, copyExcludeRule{
		kind:      "file",
		raw:       raw,
		norm:      norm,
		hasSlash:  strings.Contains(norm, "/"),
		hasDouble: hasDouble,
		segs:      segs,
	})
	return nil
}

// addPath is an --exclude-path rule of `list` (FILEDO-1731): a glob over the
// whole path relative to the listed root, for a file and a folder alike.
// --keep-dir does not protect from it.
func (f *copyExcludeFilter) addPath(flagName, raw string) error {
	norm := strings.ReplaceAll(raw, `\`, `/`)
	for strings.HasPrefix(norm, "./") {
		norm = strings.TrimPrefix(norm, "./")
	}
	norm = strings.ToLower(strings.TrimRight(norm, "/"))
	if strings.TrimSpace(norm) == "" || norm == "." {
		return exitClassf(10, "%s pattern cannot be empty", flagName)
	}
	if strings.HasPrefix(norm, "/") || strings.Contains(norm, ":") {
		return exitClassf(10, "%s pattern %q must be relative to the listed folder", flagName, raw)
	}
	if err := validateFilterGlob(flagName, norm, raw); err != nil {
		return err
	}
	if f.seen["path:"+norm] {
		return nil
	}
	f.seen["path:"+norm] = true
	segs, hasDouble := parseFilterGlobSegments(norm)
	f.rules = append(f.rules, copyExcludeRule{
		kind: "path", raw: raw, norm: norm, hasSlash: true, hasDouble: hasDouble, segs: segs,
	})
	return nil
}

func (r copyExcludeRule) matches(lowBase, lowRel string) bool {
	if r.hasDouble {
		if lowRel == "" {
			return false
		}
		return matchGlobSegments(r.segs, strings.Split(lowRel, "/"))
	}
	target := lowBase
	if r.hasSlash {
		target = lowRel
	}
	return inspectrule.Glob(r.norm, target)
}

// isKeptDir reports whether lowRel is protected from --exclude-dir by a
// --keep-dir rule. A plain-name rule matches any path segment; a slash or "**"
// rule matches lowRel or any ancestor directory prefix.
func (f *copyExcludeFilter) isKeptDir(lowRel string) bool {
	if f == nil || len(f.keepDirs) == 0 || lowRel == "" {
		return false
	}
	var relSegs []string
	for _, k := range f.keepDirs {
		if !k.hasSlash && !k.hasDouble {
			if relSegs == nil {
				relSegs = strings.Split(lowRel, "/")
			}
			for _, seg := range relSegs {
				if inspectrule.Glob(k.norm, seg) {
					return true
				}
			}
			continue
		}
		if k.matches("", lowRel) {
			return true
		}
		for idx := len(lowRel) - 1; idx >= 0; idx-- {
			if lowRel[idx] == '/' {
				if k.matches("", lowRel[:idx]) {
					return true
				}
			}
		}
	}
	return false
}

// matchDirIndex returns the index of the first --exclude-dir rule matching the
// directory, or -1 if none match or a --keep-dir rule protects it. The source
// root (rel == "." or "") is never excluded.
func (f *copyExcludeFilter) matchDirIndex(baseName, relPath string) int {
	if f == nil || len(f.rules) == 0 {
		return -1
	}
	if relPath == "" || relPath == "." {
		return -1
	}
	lowBase := strings.ToLower(baseName)
	lowRel := strings.ToLower(filepath.ToSlash(relPath))
	for i, r := range f.rules {
		if r.kind != "dir" && r.kind != "path" {
			continue
		}
		if r.matches(lowBase, lowRel) {
			if r.kind == "dir" && f.isKeptDir(lowRel) {
				return -1
			}
			return i
		}
	}
	return -1
}

// matchFileIndex returns the index of the first --exclude-file rule matching
// the file, or -1 if none match.
func (f *copyExcludeFilter) matchFileIndex(baseName, relPath string) int {
	if f == nil || len(f.rules) == 0 {
		return -1
	}
	lowBase := strings.ToLower(baseName)
	lowRel := strings.ToLower(filepath.ToSlash(relPath))
	for i, r := range f.rules {
		if r.kind != "file" && r.kind != "path" {
			continue
		}
		if r.matches(lowBase, lowRel) {
			return i
		}
	}
	return -1
}

func (f *copyExcludeFilter) matchesDir(baseName, relPath string) bool {
	return f.matchDirIndex(baseName, relPath) >= 0
}

func (f *copyExcludeFilter) matchesFile(baseName, relPath string) bool {
	return f.matchFileIndex(baseName, relPath) >= 0
}

func (f *copyExcludeFilter) dirRuleSpecs() []string {
	if f == nil {
		return nil
	}
	var out []string
	for _, r := range f.rules {
		if r.kind == "dir" {
			out = append(out, r.raw)
		}
	}
	return out
}

func (f *copyExcludeFilter) keepDirRuleSpecs() []string {
	if f == nil {
		return nil
	}
	var out []string
	for _, r := range f.keepDirs {
		out = append(out, r.raw)
	}
	return out
}

func (f *copyExcludeFilter) fileRuleSpecs() []string {
	if f == nil {
		return nil
	}
	var out []string
	for _, r := range f.rules {
		if r.kind == "file" {
			out = append(out, r.raw)
		}
	}
	return out
}

// copyExcludeTracker counts excluded directories and files per rule for one
// copy run so retries and sequential batch lines never mix counts.
type copyExcludeTracker struct {
	filter        *copyExcludeFilter
	counts        []atomic.Int64
	excludedDirs  atomic.Int64
	excludedFiles atomic.Int64
	host          *copyHost
}

func newCopyExcludeTracker(filter *copyExcludeFilter) *copyExcludeTracker {
	return newCopyExcludeTrackerWithHost(filter, nil)
}

func newCopyExcludeTrackerWithHost(filter *copyExcludeFilter, host *copyHost) *copyExcludeTracker {
	if filter == nil || len(filter.rules) == 0 {
		return &copyExcludeTracker{host: host}
	}
	return &copyExcludeTracker{
		filter: filter,
		counts: make([]atomic.Int64, len(filter.rules)),
		host:   host,
	}
}

func (t *copyExcludeTracker) active() bool {
	return t != nil && t.filter != nil && len(t.filter.rules) > 0
}

// matchDir tests a directory and, if excluded, increments counters, records a
// bounded outcome item, and returns the matching rule string and true.
func (t *copyExcludeTracker) matchDir(fullPath, baseName, relPath string) (string, bool) {
	if !t.active() {
		return "", false
	}
	idx := t.filter.matchDirIndex(baseName, relPath)
	if idx < 0 {
		return "", false
	}
	t.counts[idx].Add(1)
	t.excludedDirs.Add(1)
	rule := t.filter.rules[idx].raw
	t.host.recordItem("excluded", fullPath, "excluded by --exclude-dir "+rule)
	return rule, true
}

// matchFile tests a file and, if excluded, increments counters, records a
// bounded outcome item, and returns the matching rule string and true.
func (t *copyExcludeTracker) matchFile(fullPath, baseName, relPath string) (string, bool) {
	if !t.active() {
		return "", false
	}
	idx := t.filter.matchFileIndex(baseName, relPath)
	if idx < 0 {
		return "", false
	}
	t.counts[idx].Add(1)
	t.excludedFiles.Add(1)
	rule := t.filter.rules[idx].raw
	t.host.recordItem("excluded", fullPath, "excluded by --exclude-file "+rule)
	return rule, true
}

func (t *copyExcludeTracker) dirs() int64 {
	if t == nil {
		return 0
	}
	return t.excludedDirs.Load()
}

func (t *copyExcludeTracker) files() int64 {
	if t == nil {
		return 0
	}
	return t.excludedFiles.Load()
}

func (t *copyExcludeTracker) total() int64 {
	return t.dirs() + t.files()
}

func (t *copyExcludeTracker) breakdown() []copyExcludeRuleCount {
	if !t.active() {
		return nil
	}
	out := make([]copyExcludeRuleCount, len(t.filter.rules))
	for i, r := range t.filter.rules {
		out[i] = copyExcludeRuleCount{
			Kind:    r.kind,
			Rule:    r.raw,
			Matched: t.counts[i].Load(),
		}
	}
	return out
}

// recordOutcome writes exclusion counts and the per-rule breakdown into the
// active run outcome when exclude rules were configured. Runs without exclude
// flags remain untouched.
func (t *copyExcludeTracker) recordOutcome() {
	t.recordOutcomeTo(nil)
}

func (t *copyExcludeTracker) recordOutcomeTo(h *copyHost) {
	if !t.active() {
		return
	}
	if h == nil {
		h = t.host
	}
	d := t.dirs()
	f := t.files()
	h.recordNumber("excludedEntries", d+f)
	h.recordNumber("excludedDirs", d)
	h.recordNumber("excludedFiles", f)
	h.recordData("excludedByRule", t.breakdown())
}

// summaryText returns a compact human-readable fragment for the copy summary
// line, e.g. "3 excluded (--exclude-dir build: 1, --exclude-file *.jks: 2)".
func (t *copyExcludeTracker) summaryText() string {
	if !t.active() {
		return ""
	}
	total := t.total()
	if total == 0 {
		return "0 excluded"
	}
	var parts []string
	for i, r := range t.filter.rules {
		n := t.counts[i].Load()
		if n == 0 {
			continue
		}
		flag := "--exclude-file"
		if r.kind == "dir" {
			flag = "--exclude-dir"
		}
		parts = append(parts, fmt.Sprintf("%s %s: %d", flag, r.raw, n))
	}
	return fmt.Sprintf("%d excluded (%s)", total, strings.Join(parts, ", "))
}

// copyFlagsSnapshot saves and restores per-dispatch copy globals for nested
// validation (e.g. chain preflight) and tests.
type copyFlagsSnapshot struct {
	precount        bool
	resume          bool
	reset           bool
	replace         bool
	conflictPolicy  ConflictPolicy
	allowPermanent  bool
	skipEmptyDirs   bool
	keepFolderDates bool
	keepTree        bool
	baseRoot        string
	excludes        *copyExcludeFilter
}

func snapshotCopyFlags() copyFlagsSnapshot {
	return copyFlagsSnapshot{
		precount:        copyPrecount,
		resume:          copyResume,
		reset:           copyReset,
		replace:         copyReplace,
		conflictPolicy:  copyConflictPolicy,
		allowPermanent:  copyAllowPermanent,
		skipEmptyDirs:   copySkipEmptyDirs,
		keepFolderDates: copyKeepFolderDates,
		keepTree:        copyKeepTree,
		baseRoot:        copyBaseRoot,
		excludes:        copyExcludes,
	}
}

func restoreCopyFlags(s copyFlagsSnapshot) {
	copyPrecount = s.precount
	copyResume = s.resume
	copyReset = s.reset
	copyReplace = s.replace
	copyConflictPolicy = s.conflictPolicy
	copyAllowPermanent = s.allowPermanent
	copySkipEmptyDirs = s.skipEmptyDirs
	copyKeepFolderDates = s.keepFolderDates
	copyKeepTree = s.keepTree
	copyBaseRoot = s.baseRoot
	copyExcludes = s.excludes
}
