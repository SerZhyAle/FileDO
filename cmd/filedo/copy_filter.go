package main

import (
	"fmt"
	"path"
	"path/filepath"
	"strings"
	"sync/atomic"
)

// copyExcludeRule is one validated --exclude-dir or --exclude-file rule
// (FILEDO-0359). Patterns use plain names and shell-style globs (*, ?, [...]),
// never regular expressions, and match case-insensitively on Windows.
type copyExcludeRule struct {
	kind     string // "dir" or "file"
	raw      string // caller-supplied rule spelling for reporting
	norm     string // lowercased, slash-normalized glob pattern
	hasSlash bool   // true when the pattern targets relative path instead of basename
}

// copyExcludeFilter is the immutable set of exclude rules parsed for one copy
// command dispatch. A nil or empty filter excludes nothing.
type copyExcludeFilter struct {
	rules []copyExcludeRule
	seen  map[string]bool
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
	return f == nil || len(f.rules) == 0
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
	if _, err := path.Match(norm, "test"); err != nil {
		return exitClassf(10, "invalid %s pattern %q: %v", flagName, raw, err)
	}
	dedupKey := "dir:" + norm
	if f.seen[dedupKey] {
		return nil
	}
	f.seen[dedupKey] = true
	f.rules = append(f.rules, copyExcludeRule{
		kind:     "dir",
		raw:      raw,
		norm:     norm,
		hasSlash: strings.Contains(norm, "/"),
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
	if _, err := path.Match(norm, "test"); err != nil {
		return exitClassf(10, "invalid %s pattern %q: %v", flagName, raw, err)
	}
	dedupKey := "file:" + norm
	if f.seen[dedupKey] {
		return nil
	}
	f.seen[dedupKey] = true
	f.rules = append(f.rules, copyExcludeRule{
		kind:     "file",
		raw:      raw,
		norm:     norm,
		hasSlash: strings.Contains(norm, "/"),
	})
	return nil
}

func (r copyExcludeRule) matches(lowBase, lowRel string) bool {
	target := lowBase
	if r.hasSlash {
		target = lowRel
	}
	ok, err := path.Match(r.norm, target)
	return err == nil && ok
}

// matchDirIndex returns the index of the first --exclude-dir rule matching the
// directory, or -1 if none match. The source root (rel == "." or "") is never
// excluded.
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
		if r.kind != "dir" {
			continue
		}
		if r.matches(lowBase, lowRel) {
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
		if r.kind != "file" {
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
}

func newCopyExcludeTracker(filter *copyExcludeFilter) *copyExcludeTracker {
	if filter == nil || len(filter.rules) == 0 {
		return &copyExcludeTracker{}
	}
	return &copyExcludeTracker{
		filter: filter,
		counts: make([]atomic.Int64, len(filter.rules)),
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
	runItem("excluded", fullPath, "excluded by --exclude-dir "+rule)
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
	runItem("excluded", fullPath, "excluded by --exclude-file "+rule)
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
	if !t.active() {
		return
	}
	d := t.dirs()
	f := t.files()
	runNumber("excludedEntries", d+f)
	runNumber("excludedDirs", d)
	runNumber("excludedFiles", f)
	runData("excludedByRule", t.breakdown())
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
	precount       bool
	resume         bool
	reset          bool
	replace        bool
	conflictPolicy ConflictPolicy
	allowPermanent bool
	skipEmptyDirs  bool
	excludes       *copyExcludeFilter
}

func snapshotCopyFlags() copyFlagsSnapshot {
	return copyFlagsSnapshot{
		precount:       copyPrecount,
		resume:         copyResume,
		reset:          copyReset,
		replace:        copyReplace,
		conflictPolicy: copyConflictPolicy,
		allowPermanent: copyAllowPermanent,
		skipEmptyDirs:  copySkipEmptyDirs,
		excludes:       copyExcludes,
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
	copyExcludes = s.excludes
}
