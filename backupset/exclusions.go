package backupset

import (
	"fmt"
	"path"
	"strings"
	"sync/atomic"

	"filedo/inspectrule"
)

type compiledExclude struct {
	rule     ExcludeRule
	norm     string // lowercased, slash-normalized pattern or path
	isAbs    bool   // for kind "path": true when pattern is an absolute path
	hasSlash bool   // for kind "dir"/"file": true when pattern matches relative path
	itemNorm string // lowercased trimmed scope; empty matches every item
	itemPath bool   // true when rule.Item looks like a path
}

// ExcludeMatcher is an immutable compiled list of backup-set exclude rules.
type ExcludeMatcher struct {
	rules []compiledExclude
}

// ExcludeRuleCount reports how many entries one exclude rule omitted.
type ExcludeRuleCount struct {
	Kind    string `json:"kind"`
	Pattern string `json:"pattern"`
	Item    string `json:"item,omitempty"`
	Matched int64  `json:"matched"`
}

// ExcludeTracker counts matches per rule safely across concurrent walk workers.
type ExcludeTracker struct {
	matcher *ExcludeMatcher
	counts  []atomic.Int64
}

// NewExcludeMatcher validates and compiles rules in declaration order,
// deduplicating identical normalized rules.
func NewExcludeMatcher(rules []ExcludeRule) (*ExcludeMatcher, error) {
	seen := make(map[string]bool, len(rules))
	compiled := make([]compiledExclude, 0, len(rules))
	for i, r := range rules {
		kind := strings.ToLower(strings.TrimSpace(r.Kind))
		pat := strings.TrimSpace(r.Pattern)
		itemScope := strings.TrimSpace(r.Item)
		ce := compiledExclude{
			rule: ExcludeRule{
				Kind:    kind,
				Pattern: pat,
				Item:    itemScope,
			},
		}
		if itemScope != "" {
			if isAbsSlashPath(toSlash(itemScope)) {
				ce.itemNorm = normalizeAbsSlash(itemScope)
				ce.itemPath = true
			} else {
				ce.itemNorm = strings.ToLower(itemScope)
			}
		}

		switch kind {
		case ExcludeKindPath:
			norm, isAbs, err := normalizePathExclude(pat)
			if err != nil {
				return nil, fmt.Errorf("exclude rule %d: %w", i+1, err)
			}
			ce.norm = norm
			ce.isAbs = isAbs
		case ExcludeKindDir, ExcludeKindFile:
			norm, hasSlash, err := normalizeGlobExclude(kind, pat)
			if err != nil {
				return nil, fmt.Errorf("exclude rule %d: %w", i+1, err)
			}
			ce.norm = norm
			ce.hasSlash = hasSlash
		default:
			return nil, fmt.Errorf("exclude rule %d: invalid exclude kind %q (want %q, %q, or %q)", i+1, r.Kind, ExcludeKindPath, ExcludeKindDir, ExcludeKindFile)
		}

		dedupKey := fmt.Sprintf("%s|%t|%s|%s", kind, ce.isAbs, ce.itemNorm, ce.norm)
		if seen[dedupKey] {
			continue
		}
		seen[dedupKey] = true
		compiled = append(compiled, ce)
	}
	return &ExcludeMatcher{rules: compiled}, nil
}

// NewExcludeTracker returns a fresh per-run match counter for m.
func NewExcludeTracker(m *ExcludeMatcher) *ExcludeTracker {
	if m == nil || len(m.rules) == 0 {
		return &ExcludeTracker{}
	}
	return &ExcludeTracker{
		matcher: m,
		counts:  make([]atomic.Int64, len(m.rules)),
	}
}

// MatchIndex returns the index of the first matching rule for an entry beneath
// item (or the item itself when rel is empty for a direct file item), or -1.
func (m *ExcludeMatcher) MatchIndex(item Item, fullPath, relPath string, dir bool) int {
	if m == nil || len(m.rules) == 0 {
		return -1
	}
	lowFull := normalizeAbsSlash(fullPath)
	lowRel := normalizeRelSlash(relPath)
	lowBase := ""
	if lowRel != "" {
		lowBase = path.Base(lowRel)
	} else {
		lowBase = path.Base(lowFull)
	}
	itemAbsNorm := normalizeAbsSlash(item.Path)
	itemLabelLow := strings.ToLower(strings.TrimSpace(item.Label))

	for i, r := range m.rules {
		if !r.matchesScope(itemAbsNorm, itemLabelLow) {
			continue
		}
		switch r.rule.Kind {
		case ExcludeKindPath:
			if r.isAbs {
				if absMatchesSubtree(lowFull, r.norm) {
					return i
				}
			} else if lowRel != "" && relMatchesSubtree(lowRel, r.norm) {
				return i
			}
		case ExcludeKindDir:
			if !dir || lowRel == "" {
				continue
			}
			if r.matchesGlob(lowBase, lowRel) {
				return i
			}
		case ExcludeKindFile:
			if dir {
				continue
			}
			if r.hasSlash && lowRel == "" {
				continue
			}
			if r.matchesGlob(lowBase, lowRel) {
				return i
			}
		}
	}
	return -1
}

// Match reports whether an entry matches any rule in m.
func (m *ExcludeMatcher) Match(item Item, fullPath, relPath string, dir bool) bool {
	return m.MatchIndex(item, fullPath, relPath, dir) >= 0
}

// Match checks an entry, increments the matched rule's counter, and returns
// the matching rule and true when excluded.
func (t *ExcludeTracker) Match(item Item, fullPath, relPath string, dir bool) (ExcludeRule, bool) {
	if t == nil || t.matcher == nil || len(t.matcher.rules) == 0 {
		return ExcludeRule{}, false
	}
	idx := t.matcher.MatchIndex(item, fullPath, relPath, dir)
	if idx < 0 {
		return ExcludeRule{}, false
	}
	t.counts[idx].Add(1)
	return t.matcher.rules[idx].rule, true
}

// Counts returns per-rule match counts in matcher order.
func (t *ExcludeTracker) Counts() []ExcludeRuleCount {
	if t == nil || t.matcher == nil || len(t.matcher.rules) == 0 {
		return nil
	}
	out := make([]ExcludeRuleCount, len(t.matcher.rules))
	for i, r := range t.matcher.rules {
		out[i] = ExcludeRuleCount{
			Kind:    r.rule.Kind,
			Pattern: r.rule.Pattern,
			Item:    r.rule.Item,
			Matched: t.counts[i].Load(),
		}
	}
	return out
}

// Total returns the total number of excluded entries recorded by t.
func (t *ExcludeTracker) Total() int64 {
	if t == nil {
		return 0
	}
	var sum int64
	for i := range t.counts {
		sum += t.counts[i].Load()
	}
	return sum
}

func (r compiledExclude) matchesScope(itemAbsNorm, itemLabelLow string) bool {
	if r.itemNorm == "" {
		return true
	}
	if r.itemPath {
		return itemAbsNorm == r.itemNorm
	}
	return itemLabelLow != "" && itemLabelLow == r.itemNorm
}

func (r compiledExclude) matchesGlob(lowBase, lowRel string) bool {
	target := lowBase
	if r.hasSlash {
		target = lowRel
	}
	return inspectrule.Glob(r.norm, target)
}

func normalizeGlobExclude(kind, raw string) (norm string, hasSlash bool, err error) {
	if strings.TrimSpace(raw) == "" {
		return "", false, fmt.Errorf("%s exclude pattern cannot be empty", kind)
	}
	norm = toSlash(strings.TrimSpace(raw))
	for strings.HasPrefix(norm, "./") {
		norm = strings.TrimPrefix(norm, "./")
	}
	if kind == ExcludeKindDir {
		norm = strings.TrimRight(norm, "/")
	}
	if norm == "" || norm == "." || (kind == ExcludeKindFile && strings.HasSuffix(norm, "/")) {
		return "", false, fmt.Errorf("%s exclude pattern %q cannot be empty or end with a path separator", kind, raw)
	}
	norm = strings.ToLower(norm)
	if err := validateGlobPattern(kind, norm, raw); err != nil {
		return "", false, err
	}
	return norm, strings.Contains(norm, "/"), nil
}

func normalizePathExclude(raw string) (norm string, isAbs bool, err error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false, fmt.Errorf("path exclude pattern cannot be empty")
	}
	sl := toSlash(trimmed)
	if isAbsSlashPath(sl) {
		return normalizeAbsSlash(trimmed), true, nil
	}
	rel := normalizeRelSlash(trimmed)
	if rel == "" || rel == "." {
		return "", false, fmt.Errorf("path exclude pattern %q cannot be empty or '.'", raw)
	}
	if rel == ".." || strings.HasPrefix(rel, "../") {
		return "", false, fmt.Errorf("path exclude pattern %q escapes the item root", raw)
	}
	return rel, false, nil
}

func toSlash(p string) string {
	return strings.ReplaceAll(p, `\`, `/`)
}

func stripExtendedSlashPrefix(s string) string {
	switch {
	case len(s) >= 8 && strings.EqualFold(s[:8], "//?/unc/"):
		return "//" + s[8:]
	case strings.HasPrefix(s, "//?/") && len(s) >= 6 && isASCIIAlpha(s[4]) && s[5] == ':':
		return s[4:]
	}
	return s
}

func isAbsSlashPath(sl string) bool {
	s := stripExtendedSlashPrefix(sl)
	if strings.HasPrefix(s, "//") {
		return true
	}
	return len(s) >= 2 && isASCIIAlpha(s[0]) && s[1] == ':'
}

func normalizeAbsSlash(raw string) string {
	s := stripExtendedSlashPrefix(toSlash(strings.TrimSpace(raw)))
	if strings.HasPrefix(s, "//") {
		rest := path.Clean("/" + strings.TrimLeft(s[2:], "/"))
		s = "//" + strings.TrimLeft(rest, "/")
	} else if len(s) >= 2 && isASCIIAlpha(s[0]) && s[1] == ':' {
		drive := strings.ToLower(s[:2])
		tail := strings.TrimLeft(s[2:], "/")
		if tail == "" {
			return drive + "/"
		}
		cleaned := path.Clean("/" + tail)
		if cleaned == "/" {
			return drive + "/"
		}
		s = drive + cleaned
	} else {
		s = path.Clean(s)
	}
	s = strings.ToLower(s)
	if len(s) == 3 && isASCIIAlpha(s[0]) && s[1] == ':' && s[2] == '/' {
		return s
	}
	return strings.TrimRight(s, "/")
}

func normalizeRelSlash(raw string) string {
	s := toSlash(strings.TrimSpace(raw))
	for strings.HasPrefix(s, "./") {
		s = strings.TrimPrefix(s, "./")
	}
	s = strings.TrimLeft(s, "/")
	s = strings.TrimRight(s, "/")
	if s == "" {
		return ""
	}
	cleaned := path.Clean(s)
	if cleaned == "." {
		return ""
	}
	return strings.ToLower(cleaned)
}

func absMatchesSubtree(lowFull, ruleAbs string) bool {
	if lowFull == ruleAbs {
		return true
	}
	if strings.HasSuffix(ruleAbs, "/") {
		return strings.HasPrefix(lowFull, ruleAbs)
	}
	return strings.HasPrefix(lowFull, ruleAbs+"/")
}

func relMatchesSubtree(lowRel, ruleRel string) bool {
	return lowRel == ruleRel || strings.HasPrefix(lowRel, ruleRel+"/")
}
