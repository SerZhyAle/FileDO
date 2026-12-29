//go:build windows

package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"

	"filedo/fsx"
)

// Zero-dependency opt-in .gitignore evaluator for `find-text --gitignore` and
// `list --gitignore` (FILEDO-1891). Stacks are immutable so parallel directory
// walks share ancestor rule layers without locks or races.

const (
	maxGitignoreFileBytes   = 4 << 20
	maxGitDirPointerBytes   = 4096
	gitignoreFileName       = ".gitignore"
	gitignoreInfoExcludeRel = "info/exclude"
)

type gitignoreRule struct {
	negated  bool
	dirOnly  bool
	anchored bool
	matchAll bool     // bare "**" or "/**"
	rawPat   string   // lowercased single-segment pattern when !anchored
	segs     []string // lowercased slash-split segments when anchored
}

type gitignoreLayer struct {
	prefix string          // lowercased slash path from ancestor layer to targetDir ("" for targetDir and below)
	relDir string          // lowercased slash path from targetDir to nested layer dir ("" for targetDir and above)
	rules  []gitignoreRule // immutable
}

// gitignoreStack holds ordered rule layers from lowest precedence (.git/info/exclude)
// to highest precedence (deepest nested .gitignore).
type gitignoreStack struct {
	layers []gitignoreLayer // immutable; push copies into a fresh slice
}

func newGitignoreStack(targetDir string) *gitignoreStack {
	absTarget := filepath.Clean(targetDir)
	var chain []string
	var repoRoot, excludePath string

	cur := absTarget
	for {
		chain = append(chain, cur)
		gitPath := filepath.Join(cur, ".git")
		if fi, err := inspectStat(gitPath); err == nil {
			repoRoot = cur
			if fi.IsDir() {
				excludePath = filepath.Join(gitPath, filepath.FromSlash(gitignoreInfoExcludeRel))
			} else if gitDir := readGitDirPointer(cur, gitPath); gitDir != "" {
				excludePath = filepath.Join(gitDir, filepath.FromSlash(gitignoreInfoExcludeRel))
			}
			break
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}

	var layers []gitignoreLayer
	if repoRoot != "" {
		prefix := gitignoreRelPrefix(repoRoot, absTarget)
		if excludePath != "" {
			if rules := readGitignoreFile(excludePath); len(rules) > 0 {
				layers = append(layers, gitignoreLayer{prefix: prefix, rules: rules})
			}
		}
		// Load from repo root down to absTarget so deeper .gitignore overrides parent.
		for i := len(chain) - 1; i >= 0; i-- {
			dir := chain[i]
			if rules := readGitignoreFile(filepath.Join(dir, gitignoreFileName)); len(rules) > 0 {
				layers = append(layers, gitignoreLayer{
					prefix: gitignoreRelPrefix(dir, absTarget),
					rules:  rules,
				})
			}
		}
	} else {
		if rules := readGitignoreFile(filepath.Join(absTarget, gitignoreFileName)); len(rules) > 0 {
			layers = append(layers, gitignoreLayer{rules: rules})
		}
	}
	return &gitignoreStack{layers: layers}
}

func gitignoreRelPrefix(ancestor, target string) string {
	rel, err := filepath.Rel(ancestor, target)
	if err != nil || rel == "." || rel == "" {
		return ""
	}
	return strings.ToLower(slashRel(rel))
}

func readGitDirPointer(repoRoot, gitFile string) string {
	data, err := readSmallRegularFile(gitFile, maxGitDirPointerBytes)
	if err != nil {
		return ""
	}
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	for _, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		if line == "" {
			continue
		}
		if len(line) > 7 && strings.EqualFold(line[:7], "gitdir:") {
			target := strings.TrimSpace(line[7:])
			if target == "" {
				return ""
			}
			if !filepath.IsAbs(target) {
				target = filepath.Join(repoRoot, target)
			}
			return filepath.Clean(target)
		}
		break
	}
	return ""
}

func readSmallRegularFile(path string, maxBytes int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || fi.IsDir() {
		return nil, os.ErrInvalid
	}
	return io.ReadAll(io.LimitReader(f, maxBytes))
}

func readGitignoreFile(path string) []gitignoreRule {
	data, err := readSmallRegularFile(path, maxGitignoreFileBytes)
	if err != nil {
		return nil
	}
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	lines := strings.Split(string(data), "\n")
	var rules []gitignoreRule
	for _, line := range lines {
		if r, ok := parseGitignoreLine(line); ok {
			rules = append(rules, r)
		}
	}
	return rules
}

// push returns a new immutable stack with one nested .gitignore layer appended.
func (s *gitignoreStack) push(relDir string, rules []gitignoreRule) *gitignoreStack {
	if s == nil || len(rules) == 0 {
		return s
	}
	next := make([]gitignoreLayer, len(s.layers)+1)
	copy(next, s.layers)
	next[len(s.layers)] = gitignoreLayer{
		relDir: strings.ToLower(strings.Trim(slashRel(relDir), "/")),
		rules:  rules,
	}
	return &gitignoreStack{layers: next}
}

// extendFromEntries loads a nested .gitignore from taskDir when one appears in
// des (already read during directory walk) without extra Stat calls.
func (s *gitignoreStack) extendFromEntries(taskDir, relDir string, des []os.DirEntry) *gitignoreStack {
	if s == nil {
		return nil
	}
	taskRel := slashRel(relDir)
	if taskRel == "" || taskRel == "." {
		return s
	}
	for _, de := range des {
		if de.IsDir() || !strings.EqualFold(de.Name(), gitignoreFileName) {
			continue
		}
		if rules := readGitignoreFile(fsx.Child(taskDir, de.Name())); len(rules) > 0 {
			return s.push(taskRel, rules)
		}
		return s
	}
	return s
}

// isIgnored reports whether a single entry relative to the search root is
// ignored by the stack. Callers walk top-down and skip ignored directories so
// negated rules can never re-include entries inside an ignored directory. The
// explicitly named target root (relS == "" or ".") is never ignored.
func (s *gitignoreStack) isIgnored(baseName, relS string, isDir bool) bool {
	if s == nil || len(s.layers) == 0 || relS == "" || relS == "." {
		return false
	}
	lowBase := strings.ToLower(baseName)
	lowRel := strings.ToLower(strings.Trim(slashRel(relS), "/"))
	if lowRel == "" {
		return false
	}

	ignored := false
	for i := range s.layers {
		layer := &s.layers[i]
		var layerRel string
		switch {
		case layer.prefix != "":
			layerRel = layer.prefix + "/" + lowRel
		case layer.relDir == "":
			layerRel = lowRel
		default:
			if !strings.HasPrefix(lowRel, layer.relDir+"/") {
				continue
			}
			layerRel = lowRel[len(layer.relDir)+1:]
		}
		var tSegs []string
		for j := range layer.rules {
			r := &layer.rules[j]
			if r.dirOnly && !isDir {
				continue
			}
			var matched bool
			switch {
			case r.matchAll:
				matched = true
			case !r.anchored:
				matched = matchGitignoreSegment(r.rawPat, lowBase)
			default:
				if tSegs == nil {
					tSegs = strings.Split(layerRel, "/")
				}
				matched = matchGitignoreSegments(r.segs, tSegs)
			}
			if matched {
				ignored = !r.negated
			}
		}
	}
	return ignored
}

// ignoredPath checks ancestor directories strictly inside the search root first
// so direct queries also enforce that negation cannot re-include inside an
// ignored directory.
func (s *gitignoreStack) ignoredPath(relS string, isDir bool) bool {
	if s == nil || len(s.layers) == 0 {
		return false
	}
	clean := strings.Trim(slashRel(relS), "/")
	if clean == "" || clean == "." {
		return false
	}
	parts := strings.Split(clean, "/")
	for i := 0; i < len(parts)-1; i++ {
		dirRel := strings.Join(parts[:i+1], "/")
		if s.isIgnored(parts[i], dirRel, true) {
			return true
		}
	}
	return s.isIgnored(parts[len(parts)-1], clean, isDir)
}

func trailingBackslashCount(s string) int {
	n := 0
	for i := len(s) - 1; i >= 0 && s[i] == '\\'; i-- {
		n++
	}
	return n
}

func splitUnescapedSlash(s string) []string {
	var parts []string
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '/' && trailingBackslashCount(s[:i])%2 == 0 {
			parts = append(parts, s[start:i])
			start = i + 1
		}
	}
	parts = append(parts, s[start:])
	return parts
}

func parseGitignoreLine(raw string) (gitignoreRule, bool) {
	line := strings.TrimSuffix(raw, "\r")
	// Trailing ASCII spaces are ignored unless escaped with a backslash.
	for len(line) > 0 && line[len(line)-1] == ' ' {
		if trailingBackslashCount(line[:len(line)-1])%2 == 1 {
			break
		}
		line = line[:len(line)-1]
	}
	if line == "" || line[0] == '#' {
		return gitignoreRule{}, false
	}

	var r gitignoreRule
	if line[0] == '!' {
		r.negated = true
		line = line[1:]
		if line == "" {
			return gitignoreRule{}, false
		}
	}

	for len(line) > 0 && line[len(line)-1] == '/' {
		if trailingBackslashCount(line[:len(line)-1])%2 == 1 {
			break
		}
		r.dirOnly = true
		line = line[:len(line)-1]
	}
	if line == "" {
		return gitignoreRule{}, false
	}

	parts := splitUnescapedSlash(line)
	if len(parts) > 1 {
		r.anchored = true
		segs := make([]string, 0, len(parts))
		for _, p := range parts {
			if p == "" {
				continue
			}
			p = strings.ToLower(p)
			if p == "**" && len(segs) > 0 && segs[len(segs)-1] == "**" {
				continue
			}
			segs = append(segs, p)
		}
		if len(segs) == 0 {
			return gitignoreRule{}, false
		}
		if len(segs) == 1 && segs[0] == "**" {
			r.matchAll = true
			return r, true
		}
		r.segs = segs
		return r, true
	}

	seg := strings.ToLower(parts[0])
	if seg == "" {
		return gitignoreRule{}, false
	}
	if seg == "**" {
		r.anchored = true
		r.matchAll = true
		return r, true
	}
	r.rawPat = seg
	return r, true
}

// matchGitignoreSegments matches slash-split anchored segments supporting full
// "**" segments: leading/interior "**" match zero or more segments, trailing
// "**" matches one or more segments inside the directory.
func matchGitignoreSegments(pSegs, tSegs []string) bool {
	tLen := len(tSegs)
	dp := make([]bool, tLen+1)
	dp[0] = true
	for i, pSeg := range pSegs {
		if pSeg == "**" {
			if i == len(pSegs)-1 {
				for j := 0; j < tLen; j++ {
					if dp[j] {
						return true
					}
				}
				return false
			}
			next := make([]bool, tLen+1)
			matched := false
			for j := 0; j <= tLen; j++ {
				if dp[j] {
					matched = true
				}
				next[j] = matched
			}
			dp = next
			continue
		}
		next := make([]bool, tLen+1)
		for j := 0; j < tLen; j++ {
			if dp[j] && matchGitignoreSegment(pSeg, tSegs[j]) {
				next[j+1] = true
			}
		}
		dp = next
	}
	return dp[tLen]
}

// matchGitignoreSegment matches one path segment against a lowercased gitignore
// glob supporting *, ?, [...], [!...] / [^...], and backslash escapes.
func matchGitignoreSegment(pat, name string) bool {
	pRunes := []rune(pat)
	tRunes := []rune(name)
	pi, ti := 0, 0
	starP, starT := -1, 0

	for ti < len(tRunes) {
		if pi < len(pRunes) {
			switch pRunes[pi] {
			case '*':
				starP = pi
				starT = ti
				pi++
				continue
			case '?':
				pi++
				ti++
				continue
			case '\\':
				if pi+1 < len(pRunes) {
					if pRunes[pi+1] == tRunes[ti] {
						pi += 2
						ti++
						continue
					}
				} else if tRunes[ti] == '\\' {
					pi++
					ti++
					continue
				}
			case '[':
				if matched, nextP, ok := matchGitignoreCharClass(pRunes, pi, tRunes[ti]); ok {
					if matched {
						pi = nextP
						ti++
						continue
					}
				} else if tRunes[ti] == '[' {
					pi++
					ti++
					continue
				}
			default:
				if pRunes[pi] == tRunes[ti] {
					pi++
					ti++
					continue
				}
			}
		}
		if starP >= 0 {
			pi = starP + 1
			starT++
			ti = starT
			continue
		}
		return false
	}
	for pi < len(pRunes) && pRunes[pi] == '*' {
		pi++
	}
	return pi == len(pRunes)
}

func matchGitignoreCharClass(pRunes []rune, start int, ch rune) (matched bool, nextIdx int, valid bool) {
	i := start + 1
	if i >= len(pRunes) {
		return false, start + 1, false
	}
	neg := false
	if pRunes[i] == '!' || pRunes[i] == '^' {
		neg = true
		i++
	}
	first := true
	hit := false
	for i < len(pRunes) {
		if !first && pRunes[i] == ']' {
			return hit != neg, i + 1, true
		}
		first = false
		lo := pRunes[i]
		if lo == '\\' && i+1 < len(pRunes) {
			i++
			lo = pRunes[i]
		}
		i++
		if i+1 < len(pRunes) && pRunes[i] == '-' && pRunes[i+1] != ']' {
			i++
			hi := pRunes[i]
			if hi == '\\' && i+1 < len(pRunes) {
				i++
				hi = pRunes[i]
			}
			i++
			if ch >= lo && ch <= hi {
				hit = true
			}
		} else if ch == lo {
			hit = true
		}
	}
	return false, start + 1, false
}
