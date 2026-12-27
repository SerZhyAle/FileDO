//go:build windows

package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"filedo/fsx"
	"filedo/inspectrule"

	"github.com/dlclark/regexp2"
)

// Read-only encoding-aware text search across a folder tree (FILEDO-0707):
//
//	filedo find-text <file|folder|share>... --pattern <text>... [--context <N>] [--regex] [--ignore-case]
//	                 [--name <glob>] [--exclude <glob>] [--exclude-dir <glob>] [--exclude-file <glob>] [--keep-dir <glob>]
//	                 [--depth <N>] [--min-size <size>] [--max-size <size>]
//	                 [--newer <dur|date>] [--older <dur|date>] [--encoding <name>]
//	                 [--max-matches <N>] [--max-file-bytes <size>] [--files-only]
//	                 [--include-git] [--list-out <path>] [--overwrite] [--binary] [--skip-online-only]
//	                 [--json] [nohist]

const (
	defaultFindTextMaxFileBytes int64 = maxTextReplaceFileBytes // 64 MiB
	maxFindTextSnippetRunes           = 240
	maxFindTextContextLines           = 1000
	// maxFindTextContextBytes bounds the block text of one answer (FILEDO-1214);
	// several patterns share it equally, so one cannot starve the others.
	maxFindTextContextBytes = 256 << 10
)

type findTextOpts struct {
	targets      []string
	patterns     []string
	context      int
	regex        bool
	ignoreCase   bool
	names        []string
	excludes     *copyExcludeFilter
	maxDepth     int
	hasMinSize   bool
	minSize      int64
	hasMaxSize   bool
	maxSize      int64
	hasNewer     bool
	newerCut     time.Time
	hasOlder     bool
	olderCut     time.Time
	encoding     string
	maxMatches   int
	maxFileBytes int64
	filesOnly    bool
	binary       bool
	includeGit   bool
	skipOnline   bool // --skip-online-only
	listOut      string
	overwrite    bool
}

func (o *findTextOpts) bounds() inspectrule.Bounds {
	return inspectrule.Bounds{
		HasMinSize: o.hasMinSize, MinSize: o.minSize,
		HasMaxSize: o.hasMaxSize, MaxSize: o.maxSize,
		HasNewer: o.hasNewer, NewerCut: o.newerCut,
		HasOlder: o.hasOlder, OlderCut: o.olderCut,
	}
}

type findTextMatch struct {
	Path     string `json:"path"`
	Relative string `json:"relative,omitempty"`
	Line     int    `json:"line"`
	Column   int    `json:"column"`
	Offset   *int64 `json:"offset,omitempty"` // byte offset, --binary hits only
	Match    string `json:"match"`
	Snippet  string `json:"snippet"`
	Encoding string `json:"encoding"`
}

func parseFindTextArgs(args []string, now time.Time) (*findTextOpts, error) {
	o := &findTextOpts{
		maxFileBytes: defaultFindTextMaxFileBytes,
	}
	endOpts := false

	for i := 0; i < len(args); i++ {
		tok := args[i]
		if !endOpts && tok == "--" {
			endOpts = true
			continue
		}
		if !endOpts {
			low := strings.ToLower(tok)
			if low == "nohist" || low == "no_history" {
				continue
			}
			key, inlineVal, hasEq := splitFlagToken(tok)
			switch key {
			case "--pattern", "-pattern", "--query", "-query", "--text", "-text":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				if v == "" {
					return nil, exitClassf(10, "%s cannot be empty", key)
				}
				o.patterns = append(o.patterns, v)
				continue

			case "--context", "-context":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				n, err := strconv.Atoi(strings.TrimSpace(v))
				if err != nil || n < 0 || n > maxFindTextContextLines {
					return nil, exitClassf(10, "%s expects an integer from 0 to %d, not %q", key, maxFindTextContextLines, v)
				}
				o.context = n
				continue

			case "--regex", "-regex":
				b, err := parseBoolFlagValue(key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				o.regex = b
				continue

			case "--ignore-case", "-ignore-case", "--case-insensitive", "-case-insensitive", "-i":
				b, err := parseBoolFlagValue(key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				o.ignoreCase = b
				continue

			case "--name", "-name":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				if strings.TrimSpace(v) == "" {
					return nil, exitClassf(10, "%s pattern cannot be empty", key)
				}
				normPat := strings.ToLower(strings.ReplaceAll(v, `\`, `/`))
				if _, err := filepath.Match(normPat, "test"); err != nil {
					return nil, exitClassf(10, "invalid %s pattern %q: %v", key, v, err)
				}
				o.names = append(o.names, normPat)
				continue

			case "--exclude", "-exclude":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				if o.excludes == nil {
					o.excludes = newCopyExcludeFilter()
				}
				if err := o.excludes.addDir(key, v); err != nil {
					return nil, err
				}
				if err := o.excludes.addFile(key, v); err != nil {
					return nil, err
				}
				continue

			case "--exclude-dir", "-exclude-dir":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				if o.excludes == nil {
					o.excludes = newCopyExcludeFilter()
				}
				if err := o.excludes.addDir(key, v); err != nil {
					return nil, err
				}
				continue

			case "--exclude-file", "-exclude-file":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				if o.excludes == nil {
					o.excludes = newCopyExcludeFilter()
				}
				if err := o.excludes.addFile(key, v); err != nil {
					return nil, err
				}
				continue

			case "--keep-dir", "-keep-dir":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				if o.excludes == nil {
					o.excludes = newCopyExcludeFilter()
				}
				if err := o.excludes.addKeepDir(key, v); err != nil {
					return nil, err
				}
				continue

			case "--depth", "-depth", "--max-depth", "-max-depth":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				n, err := strconv.Atoi(strings.TrimSpace(v))
				if err != nil || n < 0 {
					return nil, exitClassf(10, "%s expects a non-negative integer, not %q", key, v)
				}
				o.maxDepth = n
				continue

			case "--min-size", "-min-size", "--larger", "-larger":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				n, err := parseByteSize(v)
				if err != nil {
					return nil, err
				}
				o.hasMinSize = true
				o.minSize = n
				continue

			case "--max-size", "-max-size", "--smaller", "-smaller":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				n, err := parseByteSize(v)
				if err != nil {
					return nil, err
				}
				o.hasMaxSize = true
				o.maxSize = n
				continue

			case "--newer", "-newer", "--since", "-since":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				t, err := parseAgeOrTime(v, now)
				if err != nil {
					return nil, err
				}
				o.hasNewer = true
				o.newerCut = t
				continue

			case "--older", "-older", "--before", "-before":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				t, err := parseAgeOrTime(v, now)
				if err != nil {
					return nil, err
				}
				o.hasOlder = true
				o.olderCut = t
				continue

			case "--encoding", "-encoding":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				canon, _, err := resolveExplicitEncoding(v)
				if err != nil {
					return nil, err
				}
				if canon == "" {
					return nil, exitClassf(10, "--encoding value cannot be empty")
				}
				o.encoding = canon
				continue

			case "--max-matches", "-max-matches", "--limit", "-limit":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				n, err := strconv.Atoi(strings.TrimSpace(v))
				if err != nil || n < 0 {
					return nil, exitClassf(10, "%s expects a non-negative integer, not %q", key, v)
				}
				o.maxMatches = n
				continue

			case "--max-file-bytes", "-max-file-bytes":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				n, perr := parseGuardBytes(v)
				if perr != nil {
					return nil, exitClassf(10, "invalid %s value: %v", key, perr)
				}
				o.maxFileBytes = n
				continue

			case "--files-only", "-files-only":
				b, err := parseBoolFlagValue(key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				o.filesOnly = b
				continue

			case "--binary", "-binary":
				b, err := parseBoolFlagValue(key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				o.binary = b
				continue

			case skipOnlineOnlyFlag, "-skip-online-only":
				b, err := parseBoolFlagValue(key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				o.skipOnline = b
				continue

			case "--include-git", "-include-git":
				b, err := parseBoolFlagValue(key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				o.includeGit = b
				continue

			case "--list-out", "-list-out":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				if strings.TrimSpace(v) == "" {
					return nil, exitClassf(10, "%s requires a file path", key)
				}
				o.listOut = strings.TrimSpace(v)
				continue

			case "--overwrite", "-overwrite":
				b, err := parseBoolFlagValue(key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				o.overwrite = b
				continue
			}

			if strings.HasPrefix(tok, "-") {
				return nil, exitClassf(10, "unknown option %q for find-text", tok)
			}
		}
		o.targets = append(o.targets, tok)
	}

	if len(o.targets) == 0 {
		return nil, exitClassf(10, "find-text requires a folder, file or share path and --pattern <text>: filedo find-text <path>... --pattern <text> [options]")
	}
	if len(o.patterns) == 0 && len(o.targets) >= 2 {
		candidate := o.targets[len(o.targets)-1]
		prefix := o.targets[:len(o.targets)-1]
		if candidate != "" && refuseRawDevicePath(fsx.Typed(candidate)) == nil && !findTextTargetExists(candidate) {
			allPrefixExist := true
			for _, p := range prefix {
				if !findTextTargetExists(p) {
					allPrefixExist = false
					break
				}
			}
			if allPrefixExist {
				o.patterns = []string{candidate}
				o.targets = prefix
			}
		}
	}
	if len(o.patterns) == 0 {
		return nil, exitClassf(10, "find-text requires --pattern <text> (add --regex for .NET regular expressions)")
	}
	if o.hasMinSize && o.hasMaxSize && o.minSize > o.maxSize {
		return nil, exitClassf(10, "--min-size (%d B) cannot be larger than --max-size (%d B)", o.minSize, o.maxSize)
	}
	if o.context > 0 && o.filesOnly {
		return nil, exitClassf(10, "find-text: --context cannot be combined with --files-only")
	}
	if o.overwrite && o.listOut == "" {
		return nil, exitClassf(10, "find-text: --overwrite requires --list-out <path>")
	}
	if o.binary {
		if err := checkFindTextBinary(o); err != nil {
			return nil, err
		}
	}
	return o, nil
}

func findTextTargetExists(raw string) bool {
	norm, err := normalizeInspectTarget(raw)
	if err != nil {
		return false
	}
	_, serr := inspectStat(norm)
	return serr == nil
}

func handleFindTextCommand(args []string, hl *HistoryLogger) error {
	now := inspectNow()
	o, err := parseFindTextArgs(args, now)
	targetSummary := ""
	if o != nil {
		targetSummary = summarizeTargetList(o.targets)
	}
	hl.SetCommand("find-text", targetSummary, "find-text")
	beginRun(runActs, "find-text", targetSummary, append([]string{"find-text"}, args...))
	if isDryRun() {
		return refuseDryRunOnReadOnly("find-text", "searching text files is read-only")
	}
	if perr := refusePlanOutUnsupported("find-text"); perr != nil {
		return perr
	}
	restoreModes, rmErr := applyPendingRunModes("find-text")
	if rmErr != nil {
		return rmErr
	}
	defer restoreModes()
	if err != nil {
		return err
	}
	return runFindText(o, hl)
}

func truncateFindTextRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	var b strings.Builder
	b.Grow(maxRunes * 2)
	n := 0
	for _, r := range s {
		if n >= maxRunes {
			break
		}
		b.WriteRune(r)
		n++
	}
	return b.String()
}

func extractLineSnippetAt(text string, byteOff int) string {
	if byteOff < 0 {
		byteOff = 0
	}
	if byteOff > len(text) {
		byteOff = len(text)
	}
	start := byteOff
	for start > 0 && text[start-1] != '\n' && text[start-1] != '\r' {
		start--
	}
	end := byteOff
	for end < len(text) && text[end] != '\n' && text[end] != '\r' {
		end++
	}
	return truncateFindTextRunes(text[start:end], maxFindTextSnippetRunes)
}

func findLiteralMatchesInText(fullPath, relPath, encName, decoded, pattern string, ignoreCase, filesOnly bool, remain int, stop func() bool) (hits []findTextMatch, hitLimit bool, stopped bool) {
	if remain == 0 {
		return nil, true, false
	}
	if strings.ContainsAny(pattern, "\r\n") && !ignoreCase {
		raw := findExactMatches(decoded, pattern)
		for _, m := range raw {
			if stop() {
				return hits, false, true
			}
			lineStart := m.OrigStart
			for lineStart > 0 && decoded[lineStart-1] != '\n' && decoded[lineStart-1] != '\r' {
				lineStart--
			}
			col := utf8.RuneCountInString(decoded[lineStart:m.OrigStart]) + 1
			hits = append(hits, findTextMatch{
				Path:     fullPath,
				Relative: relPath,
				Line:     m.Line,
				Column:   col,
				Match:    truncateFindTextRunes(decoded[m.OrigStart:m.OrigEnd], maxFindTextSnippetRunes),
				Snippet:  extractLineSnippetAt(decoded, m.OrigStart),
				Encoding: encName,
			})
			if filesOnly {
				return hits, false, false
			}
			if remain > 0 && len(hits) >= remain {
				return hits, true, false
			}
		}
		return hits, false, false
	}

	needle := pattern
	if ignoreCase {
		needle = strings.ToLower(pattern)
	}
	if needle == "" {
		return nil, false, false
	}
	needleRunes := utf8.RuneCountInString(needle)
	lines := splitTextLines(decoded)
	for lineIdx, line := range lines {
		if lineIdx&255 == 0 && stop() {
			return hits, false, true
		}
		hay := line
		if ignoreCase {
			hay = strings.ToLower(line)
		}
		offset := 0
		for {
			pos := strings.Index(hay[offset:], needle)
			if pos < 0 {
				break
			}
			idx := offset + pos
			col := utf8.RuneCountInString(hay[:idx]) + 1
			matchText := line
			if !ignoreCase && idx+len(needle) <= len(line) {
				matchText = line[idx : idx+len(needle)]
			} else if ignoreCase {
				lineRunes := []rune(line)
				rStart := col - 1
				rEnd := rStart + needleRunes
				if rStart >= 0 && rEnd <= len(lineRunes) {
					matchText = string(lineRunes[rStart:rEnd])
				} else {
					matchText = hay[idx : idx+len(needle)]
				}
			}
			hits = append(hits, findTextMatch{
				Path:     fullPath,
				Relative: relPath,
				Line:     lineIdx + 1,
				Column:   col,
				Match:    truncateFindTextRunes(matchText, maxFindTextSnippetRunes),
				Snippet:  truncateFindTextRunes(line, maxFindTextSnippetRunes),
				Encoding: encName,
			})
			if filesOnly {
				return hits, false, false
			}
			if remain > 0 && len(hits) >= remain {
				return hits, true, false
			}
			step := len(needle)
			if step == 0 {
				step = 1
			}
			offset = idx + step
			if offset >= len(hay) {
				break
			}
		}
	}
	return hits, false, false
}

func findRegexMatchesInText(fullPath, relPath, encName, decoded string, re *regexp2.Regexp, filesOnly bool, remain int, stop func() bool) (hits []findTextMatch, hitLimit bool, stopped bool, err error) {
	if remain == 0 {
		return nil, true, false, nil
	}
	canonText, origByteOff := canonicalizeEOLWithMap(decoded)
	runes := make([]rune, 0, len(canonText))
	runeToCanonByte := make([]int, 0, len(canonText)+1)
	for bOff, r := range canonText {
		runeToCanonByte = append(runeToCanonByte, bOff)
		runes = append(runes, r)
	}
	runeToCanonByte = append(runeToCanonByte, len(canonText))

	m, err := re.FindRunesMatch(runes)
	if err != nil {
		return nil, false, false, err
	}
	prevCanonByte := 0
	line := 1
	for m != nil {
		if stop() {
			return hits, false, true, nil
		}
		canonStart := runeToCanonByte[m.Index]
		// The line end that closes the last line starts no further one: an empty
		// match behind it, or in an empty file, is in no line.
		if canonStart == len(canonText) && (canonStart == 0 || canonText[canonStart-1] == '\n') {
			break
		}
		canonEnd := runeToCanonByte[m.Index+m.Length]
		line += strings.Count(canonText[prevCanonByte:canonStart], "\n")
		prevCanonByte = canonStart

		origStart := origByteOff[canonStart]
		origEnd := origByteOff[canonEnd]
		lineStart := origStart
		for lineStart > 0 && decoded[lineStart-1] != '\n' && decoded[lineStart-1] != '\r' {
			lineStart--
		}
		col := utf8.RuneCountInString(decoded[lineStart:origStart]) + 1
		hits = append(hits, findTextMatch{
			Path:     fullPath,
			Relative: relPath,
			Line:     line,
			Column:   col,
			Match:    truncateFindTextRunes(decoded[origStart:origEnd], maxFindTextSnippetRunes),
			Snippet:  extractLineSnippetAt(decoded, origStart),
			Encoding: encName,
		})
		if filesOnly {
			return hits, false, false, nil
		}
		if remain > 0 && len(hits) >= remain {
			return hits, true, false, nil
		}
		m, err = re.FindNextMatch(m)
		if err != nil {
			return nil, false, false, err
		}
	}
	return hits, false, false, nil
}

// findTextBlock is a run of consecutive lines around matches; Lines[i] is line StartLine+i.
type findTextBlock struct {
	Path       string   `json:"path"`
	Relative   string   `json:"relative,omitempty"`
	StartLine  int      `json:"startLine"`
	EndLine    int      `json:"endLine"`
	MatchLines []int    `json:"matchLines"`
	Lines      []string `json:"lines"`
	Cut        bool     `json:"cut,omitempty"`
}

// buildFindTextBlocks takes the hits of one file in line order and merges the
// blocks that overlap or touch.
func buildFindTextBlocks(lines []string, hits []findTextMatch, context int) []findTextBlock {
	var blocks []findTextBlock
	for _, h := range hits {
		if h.Line < 1 || h.Line > len(lines) {
			continue
		}
		span := strings.Count(strings.ReplaceAll(h.Match, "\r\n", "\n"), "\n")
		start := max(h.Line-context, 1)
		end := min(h.Line+span+context, len(lines))
		if n := len(blocks); n > 0 && start <= blocks[n-1].EndLine+1 {
			last := &blocks[n-1]
			last.EndLine = max(last.EndLine, end)
			if last.MatchLines[len(last.MatchLines)-1] != h.Line {
				last.MatchLines = append(last.MatchLines, h.Line)
			}
			continue
		}
		blocks = append(blocks, findTextBlock{Path: h.Path, Relative: h.Relative, StartLine: start, EndLine: end, MatchLines: []int{h.Line}})
	}
	for i := range blocks {
		for n := blocks[i].StartLine; n <= blocks[i].EndLine; n++ {
			blocks[i].Lines = append(blocks[i].Lines, truncateFindTextRunes(lines[n-1], maxFindTextSnippetRunes))
		}
	}
	return blocks
}

// limitFindTextBlocks keeps whole lines up to budget bytes; a shortened block is
// marked Cut, and the second result says that anything was left out.
func limitFindTextBlocks(blocks []findTextBlock, budget int) ([]findTextBlock, bool) {
	out := []findTextBlock{}
	for _, b := range blocks {
		for i, line := range b.Lines {
			if budget -= len(line) + 1; budget >= 0 {
				continue
			}
			if i > 0 {
				b.Lines, b.EndLine, b.Cut = b.Lines[:i], b.StartLine+i-1, true
				for len(b.MatchLines) > 0 && b.MatchLines[len(b.MatchLines)-1] > b.EndLine {
					b.MatchLines = b.MatchLines[:len(b.MatchLines)-1]
				}
				out = append(out, b)
			}
			return out, true
		}
		out = append(out, b)
	}
	return out, false
}

// findTextAnswer is the separate answer for one of several --pattern values.
type findTextAnswer struct {
	Pattern      string           `json:"pattern"`
	MatchCount   int              `json:"matchCount"`
	MatchedFiles int              `json:"matchedFiles"`
	Truncated    bool             `json:"truncated"`
	Files        []string         `json:"files"`
	Matches      *[]findTextMatch `json:"matches,omitempty"`
	Blocks       *[]findTextBlock `json:"blocks,omitempty"`
}

type findTextFound struct {
	matches []findTextMatch
	blocks  []findTextBlock
	cut     bool
	files   []string
	fileSet map[string]bool
}

func findTextPathLess(a, b string) bool {
	la, lb := strings.ToLower(a), strings.ToLower(b)
	if la != lb {
		return la < lb
	}
	return a < b
}

func compileFindTextRegexes(o *findTextOpts) ([]*regexp2.Regexp, error) {
	res := make([]*regexp2.Regexp, len(o.patterns))
	if !o.regex {
		return res, nil
	}
	var extra regexp2.RegexOptions
	if o.ignoreCase {
		extra |= regexp2.IgnoreCase
	}
	for i, p := range o.patterns {
		compiled, err := compileDotNetRegexWithOptions(p, extra)
		if err != nil {
			return nil, err
		}
		res[i] = compiled
	}
	return res, nil
}

func writeFoundFilesListAtomic(dst string, files []string, overwrite bool) error {
	dir := filepath.Dir(dst)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("cannot create --list-out folder %q: %w", dir, err)
		}
	}
	pf, err := fsx.CreatePartial(dst)
	if err != nil {
		return fmt.Errorf("cannot create --list-out file %q: %w", dst, err)
	}
	var b strings.Builder
	for _, f := range files {
		b.WriteString(f)
		b.WriteByte('\n')
	}
	if _, werr := pf.WriteString(b.String()); werr != nil {
		pf.Abort()
		return fmt.Errorf("cannot write --list-out file %q: %w", dst, werr)
	}
	if cerr := pf.CommitWithVerify(time.Time{}, overwrite, nil); cerr != nil {
		return fmt.Errorf("cannot commit --list-out file %q: %w", dst, cerr)
	}
	return nil
}

func runFindText(o *findTextOpts, hl *HistoryLogger) error {
	if inspectStopped() {
		fmt.Println("Stopped before starting.")
		return errRunStopped
	}

	res, rxErr := compileFindTextRegexes(o)
	if rxErr != nil {
		return rxErr
	}
	multi := len(o.patterns) > 1

	type resolvedTarget struct {
		path  string
		isDir bool
		size  int64
	}
	var targets []resolvedTarget
	for _, raw := range o.targets {
		norm, err := normalizeInspectTarget(raw)
		if err != nil {
			return err
		}
		info, serr := inspectStat(norm)
		if serr != nil {
			return preRunError(fmt.Errorf("find-text: %q cannot be opened: %w", norm, serr))
		}
		targets = append(targets, resolvedTarget{
			path:  norm,
			isDir: info.IsDir(),
			size:  info.Size(),
		})
	}

	runStep("search", fmt.Sprintf("Searching text in %s", summarizeTargetList(o.targets)))
	jp := startJobProgress("Searching text files", 0, 0)
	if jp != nil {
		jp.SetTotals(0, 0, false)
	}

	type rawUnreadable struct {
		path string
		err  error
	}
	var (
		mu              sync.Mutex
		found           = make([]findTextFound, len(o.patterns))
		foundFileSet    = make(map[string]bool)
		foundFiles      []string
		rawUnreadables  []rawUnreadable
		unreadable      []unreadableEntry
		causes          causeKeeper
		scannedFiles    int64
		scannedBytes    int64
		searchedFiles   int64
		skippedBinary   int64
		skippedEncoding int64
		skippedTooLarge int64
		limitHit        atomic.Bool
		emittedMatches  = make([]atomic.Int64, len(o.patterns))
		fullPatterns    int
		onlineTally     onlineOnlyTally
	)
	for i := range found {
		found[i].fileSet = make(map[string]bool)
	}

	shouldStop := func() bool {
		return inspectStopped() || limitHit.Load()
	}

	// --max-matches applies to each pattern; the walk ends once all are full.
	recordHits := func(pi int, fullPath string, hits []findTextMatch, lines []string) {
		if len(hits) == 0 {
			return
		}
		mu.Lock()
		f := &found[pi]
		var accepted []findTextMatch
		for _, h := range hits {
			if o.maxMatches > 0 && len(f.matches) >= o.maxMatches {
				break
			}
			f.matches = append(f.matches, h)
			accepted = append(accepted, h)
			emittedMatches[pi].Add(1)
			if !f.fileSet[fullPath] {
				f.fileSet[fullPath] = true
				f.files = append(f.files, fullPath)
			}
			if !foundFileSet[fullPath] {
				foundFileSet[fullPath] = true
				foundFiles = append(foundFiles, fullPath)
			}
			if o.maxMatches > 0 && len(f.matches) >= o.maxMatches {
				if fullPatterns++; fullPatterns == len(o.patterns) {
					limitHit.Store(true)
				}
				break
			}
		}
		mu.Unlock()

		if o.context > 0 && len(accepted) > 0 {
			blocks, cutHere := limitFindTextBlocks(buildFindTextBlocks(lines, accepted, o.context), maxFindTextContextBytes/len(o.patterns))
			mu.Lock()
			f.blocks = append(f.blocks, blocks...)
			f.cut = f.cut || cutHere
			mu.Unlock()
		}

		for _, h := range accepted {
			data := map[string]interface{}{
				"path":     h.Path,
				"relative": h.Relative,
				"line":     h.Line,
				"column":   h.Column,
				"match":    h.Match,
				"snippet":  h.Snippet,
				"encoding": h.Encoding,
			}
			if multi {
				data["pattern"] = o.patterns[pi]
			}
			if h.Offset != nil {
				data["offset"] = *h.Offset
			}
			EmitFindingEvent("match", h.textLine(), data)
		}
	}

	recordUnreadable := func(p string, err error) {
		mu.Lock()
		rawUnreadables = append(rawUnreadables, rawUnreadable{path: p, err: err})
		mu.Unlock()
	}

	walkWorkers, readWorkers := 1, 1
	if !(len(targets) == 1 && !targets[0].isDir) {
		targetPaths := make([]string, len(targets))
		for i, t := range targets {
			targetPaths[i] = t.path
		}
		walkWorkers, readWorkers = workersPairForPaths(WorkloadMetadataWalk, WorkloadCPURead, targetPaths...)
	}

	searchOneFile := func(fullPath, relPath string, size int64, online bool, workerRes []*regexp2.Regexp) {
		if shouldStop() {
			return
		}
		if o.maxFileBytes > 0 && size > o.maxFileBytes {
			mu.Lock()
			skippedTooLarge++
			scannedFiles++
			mu.Unlock()
			jp.Advance(1, 0)
			return
		}
		head, raw, isBinary, stoppedNow, rerr := func() (head, raw []byte, isBinary, stoppedNow bool, err error) {
			in, oerr := inspectOpen(fullPath)
			if oerr != nil {
				return nil, nil, false, false, oerr
			}
			defer in.Close()
			head = make([]byte, binaryHeadProbeBytes)
			n, herr := io.ReadFull(in, head)
			if herr != nil && herr != io.EOF && herr != io.ErrUnexpectedEOF {
				return nil, nil, false, false, herr
			}
			head = head[:n]
			isBinary, _ = detectReadTextBinary(fullPath, head, nil, o.encoding)
			if isBinary && !o.binary {
				return head, nil, true, false, nil
			}
			if shouldStop() {
				return head, nil, isBinary, true, nil
			}
			raw = head
			if herr == nil { // the head was full: there may be more
				var rest bytes.Buffer
				rest.Grow(int(max(size, int64(n))) + bytes.MinRead)
				rest.Write(head)
				if _, ferr := rest.ReadFrom(in); ferr != nil {
					return head, nil, isBinary, false, ferr
				}
				raw = rest.Bytes()
			}
			return head, raw, isBinary, false, nil
		}()
		if rerr != nil {
			recordUnreadable(fullPath, rerr)
			jp.Advance(1, 0)
			return
		}
		if online {
			onlineTally.addRead()
		}
		if isBinary && !o.binary {
			mu.Lock()
			skippedBinary++
			scannedFiles++
			mu.Unlock()
			jp.Advance(1, int64(len(head)))
			return
		}
		if stoppedNow {
			return
		}
		if !isBinary {
			isBinary, _ = detectReadTextBinary(fullPath, nil, raw, o.encoding)
		}
		if isBinary && !o.binary {
			mu.Lock()
			skippedBinary++
			scannedFiles++
			scannedBytes += int64(len(raw))
			mu.Unlock()
			jp.Advance(1, int64(len(raw)))
			return
		}
		var decoded, encName, folded string
		if isBinary {
			if o.ignoreCase {
				folded = lowerASCII(raw)
			} else {
				folded = string(raw)
			}
		} else {
			text, enc, _, _, derr := decodeReadTextBytes(fullPath, raw, o.encoding)
			if derr != nil {
				mu.Lock()
				skippedEncoding++
				scannedFiles++
				scannedBytes += int64(len(raw))
				mu.Unlock()
				jp.Advance(1, int64(len(raw)))
				return
			}
			decoded, encName = text, enc.Name
		}
		if shouldStop() {
			return
		}

		type patternHits struct {
			pi   int
			hits []findTextMatch
		}
		var (
			all []patternHits
			err error
		)
		for pi, pattern := range o.patterns {
			remain := -1
			if o.maxMatches > 0 {
				remain = o.maxMatches - int(emittedMatches[pi].Load())
				if remain <= 0 {
					continue
				}
			}
			var hits []findTextMatch
			if isBinary {
				needle := pattern
				if o.ignoreCase {
					needle = lowerASCII([]byte(pattern))
				}
				hits = findBinaryMatches(fullPath, relPath, raw, folded, needle, o.filesOnly, remain, shouldStop)
			} else if workerRes[pi] != nil {
				var rerr error
				hits, _, _, rerr = findRegexMatchesInText(fullPath, relPath, encName, decoded, workerRes[pi], o.filesOnly, remain, shouldStop)
				if rerr != nil {
					err = rerr
				}
			} else {
				hits, _, _ = findLiteralMatchesInText(fullPath, relPath, encName, decoded, pattern, o.ignoreCase, o.filesOnly, remain, shouldStop)
			}
			if len(hits) > 0 {
				all = append(all, patternHits{pi: pi, hits: hits})
			}
		}

		mu.Lock()
		scannedFiles++
		scannedBytes += int64(len(raw))
		searchedFiles++
		mu.Unlock()
		jp.Advance(1, int64(len(raw)))

		if err != nil {
			recordUnreadable(fullPath, err)
		}
		var lines []string
		if o.context > 0 && len(all) > 0 {
			lines = splitTextLines(decoded)
		}
		for _, ph := range all {
			recordHits(ph.pi, fullPath, ph.hits, lines)
		}
	}

	type findTextJob struct {
		fullPath string
		relPath  string
		size     int64
		online   bool // found by the walk, data not on this disk
	}
	var (
		jobs   chan findTextJob
		memSem *byteSemaphore
		wg     sync.WaitGroup
	)
	if readWorkers > 1 {
		qCap := readWorkers * 4
		if qCap < 16 {
			qCap = 16
		}
		jobs = make(chan findTextJob, qCap)
		memSem = newByteSemaphore(scaledByteLimit(64<<20, 256<<20, 16<<20))
		wg.Add(readWorkers)
		for w := 0; w < readWorkers; w++ {
			// Each worker gets its own compiled set; the patterns already compiled once.
			workerRes, cerr := compileFindTextRegexes(o)
			if cerr != nil {
				workerRes = res
			}
			go func(wRes []*regexp2.Regexp) {
				defer wg.Done()
				for job := range jobs {
					if shouldStop() {
						continue
					}
					budget := job.size
					if o.maxFileBytes > 0 && budget > o.maxFileBytes {
						budget = o.maxFileBytes
					}
					if !memSem.acquire(budget, shouldStop) {
						continue
					}
					searchOneFile(job.fullPath, job.relPath, job.size, job.online, wRes)
					memSem.release(budget)
				}
			}(workerRes)
		}
	}

	var walkErr error
	for _, t := range targets {
		if shouldStop() {
			if inspectStopped() {
				walkErr = errRunStopped
			}
			break
		}
		if !t.isDir {
			if jobs != nil {
				jobs <- findTextJob{fullPath: t.path, relPath: filepath.Base(t.path), size: t.size}
			} else {
				searchOneFile(t.path, filepath.Base(t.path), t.size, false, res)
			}
			continue
		}

		werr := walkDirParallel(walkWorkers, walkDirTask{dir: t.path, rel: "", depth: 1}, shouldStop, inspectReadDir, func(task walkDirTask, des []os.DirEntry, rerr error) ([]walkDirTask, error) {
			if rerr != nil {
				if leaveOutWindowsOwn(t.path, task.dir) {
					return nil, nil
				}
				p := task.dir
				if task.rel != "" {
					p = slashRel(task.rel)
				}
				recordUnreadable(p, rerr)
				return nil, nil
			}
			var (
				subs      []walkDirTask
				localJobs []findTextJob
			)
			for _, de := range des {
				if shouldStop() {
					if inspectStopped() {
						return nil, errRunStopped
					}
					return nil, nil
				}
				name := de.Name()
				full := fsx.Child(task.dir, name)
				itemRel := name
				if task.rel != "" {
					itemRel = filepath.Join(task.rel, name)
				}
				relS := slashRel(itemRel)

				if leaveOutPagingFile(t.path, full) {
					continue
				}
				// The folder entry filters; only a file that passed is asked.
				fi, lerr := inspectEntryInfo(de)
				if lerr != nil {
					recordUnreadable(full, lerr)
					continue
				}
				if fi.IsDir() {
					if !o.includeGit && strings.EqualFold(name, ".git") {
						continue
					}
					if o.excludes.matchesDir(name, relS) {
						continue
					}
					if isInspectReparseLink(full, fi) {
						continue
					}
					if o.maxDepth > 0 && task.depth >= o.maxDepth {
						continue
					}
					subs = append(subs, walkDirTask{dir: full, rel: itemRel, depth: task.depth + 1})
					continue
				}
				if !isInspectRegularFile(full, fi) || isPartialName(name) {
					continue
				}
				if o.excludes.matchesFile(name, relS) {
					continue
				}
				if !inspectrule.MatchName(o.names, name, relS) {
					continue
				}
				// The entry's size and time can be stale (open file, hard link).
				if fi, lerr = inspectLstat(full); lerr != nil {
					recordUnreadable(full, lerr)
					continue
				}
				if !isInspectRegularFile(full, fi) {
					continue
				}
				sz := fi.Size()
				if b := o.bounds(); !b.SizeFits(sz) || !b.TimeFits(fi.ModTime()) {
					continue
				}
				online := isOnlineOnly(fi)
				// A file over --max-file-bytes is not opened either way.
				if online && o.skipOnline && !(o.maxFileBytes > 0 && sz > o.maxFileBytes) {
					onlineTally.addSkipped(full)
					continue
				}
				localJobs = append(localJobs, findTextJob{fullPath: full, relPath: relS, size: sz, online: online})
			}

			for _, job := range localJobs {
				if shouldStop() {
					if inspectStopped() {
						return nil, errRunStopped
					}
					return nil, nil
				}
				if jobs != nil {
					jobs <- job
				} else {
					searchOneFile(job.fullPath, job.relPath, job.size, job.online, res)
				}
			}
			return subs, nil
		})
		if werr == errRunStopped && !inspectStopped() {
			break // the walk was ended by --max-matches, which is a full answer
		}
		if werr != nil {
			walkErr = werr
			break
		}
	}

	if jobs != nil {
		close(jobs)
		if shouldStop() && memSem != nil {
			memSem.cancel()
		}
		wg.Wait()
	}

	jp.Finish(scannedFiles, scannedBytes)

	stopped := inspectStopped() || walkErr == errRunStopped

	sort.Slice(rawUnreadables, func(i, j int) bool {
		li, lj := strings.ToLower(rawUnreadables[i].path), strings.ToLower(rawUnreadables[j].path)
		if li != lj {
			return li < lj
		}
		return rawUnreadables[i].path < rawUnreadables[j].path
	})
	for _, u := range rawUnreadables {
		reason := u.err.Error()
		unreadable = append(unreadable, unreadableEntry{Path: u.path, Reason: reason})
		runItem("unreadable", u.path, reason)
		causes.keep(u.err)
	}

	if foundFiles == nil {
		foundFiles = []string{}
	}
	sort.Slice(foundFiles, func(i, j int) bool { return findTextPathLess(foundFiles[i], foundFiles[j]) })
	contextCut := false
	matchCount := 0
	truncated := false
	answers := make([]findTextAnswer, len(found))
	for pi := range found {
		f := &found[pi]
		if f.matches == nil {
			f.matches = []findTextMatch{} // nothing found is an empty list, not null
		}
		if f.files == nil {
			f.files = []string{}
		}
		matches := f.matches
		sort.Slice(matches, func(i, j int) bool {
			if matches[i].Path != matches[j].Path {
				return findTextPathLess(matches[i].Path, matches[j].Path)
			}
			if matches[i].Line != matches[j].Line {
				return matches[i].Line < matches[j].Line
			}
			if matches[i].Offset != nil && matches[j].Offset != nil {
				return *matches[i].Offset < *matches[j].Offset
			}
			return matches[i].Column < matches[j].Column
		})
		sort.Slice(f.files, func(i, j int) bool { return findTextPathLess(f.files[i], f.files[j]) })
		full := o.maxMatches > 0 && len(matches) >= o.maxMatches
		truncated = truncated || full
		matchCount += len(matches)
		answers[pi] = findTextAnswer{Pattern: o.patterns[pi], MatchCount: len(matches), MatchedFiles: len(f.files), Truncated: full, Files: f.files}
		if !o.filesOnly {
			answers[pi].Matches = &f.matches
		}
		if o.context > 0 {
			sort.Slice(f.blocks, func(i, j int) bool {
				if f.blocks[i].Path != f.blocks[j].Path {
					return findTextPathLess(f.blocks[i].Path, f.blocks[j].Path)
				}
				return f.blocks[i].StartLine < f.blocks[j].StartLine
			})
			var cutHere bool
			f.blocks, cutHere = limitFindTextBlocks(f.blocks, maxFindTextContextBytes/len(found))
			contextCut = contextCut || cutHere || f.cut
			answers[pi].Blocks = &f.blocks
		}
	}

	var listOutErr error
	if o.listOut != "" {
		if err := writeFoundFilesListAtomic(o.listOut, foundFiles, o.overwrite); err != nil {
			listOutErr = err
		}
	}

	onlineSkipped, onlineEntries := onlineTally.report()
	incomplete := len(unreadable) > 0 || onlineSkipped > 0

	runNumber("scannedFiles", scannedFiles)
	runNumber("searchedFiles", searchedFiles)
	runNumber("scannedBytes", scannedBytes)
	runNumber("matchedFiles", len(foundFiles))
	runNumber("matchCount", matchCount)
	runNumber("skippedBinary", skippedBinary)
	runNumber("skippedEncoding", skippedEncoding)
	runNumber("skippedTooLarge", skippedTooLarge)
	runNumber("unreadableCount", len(unreadable))

	runData("target", summarizeTargetList(o.targets))
	if multi {
		runData("patterns", o.patterns)
	} else {
		runData("pattern", o.patterns[0])
	}
	runData("regex", o.regex)
	runData("ignoreCase", o.ignoreCase)
	runData("filesOnly", o.filesOnly)
	runData("truncated", truncated)
	runData("stopped", stopped)
	runData("incomplete", incomplete)
	runData("files", foundFiles)
	if multi {
		runData("results", answers)
	} else {
		if !o.filesOnly {
			runData("matches", found[0].matches)
		}
		if o.context > 0 {
			runData("blocks", found[0].blocks)
		}
	}
	if o.context > 0 {
		runData("contextTruncated", contextCut)
	}
	if o.listOut != "" && listOutErr == nil {
		runData("listOut", o.listOut)
	}
	if len(unreadable) > 0 {
		runData("unreadable", unreadable)
	}
	if onlineSkipped > 0 {
		runData("onlineOnly", onlineEntries)
	}

	fmt.Printf("Find text in %s: %d match(es) in %d file(s) (%d searched, %d scanned)\n",
		summarizeTargetList(o.targets), matchCount, len(foundFiles), searchedFiles, scannedFiles)
	lines := longText()
	for _, a := range answers {
		if multi {
			fmt.Fprintf(lines, "Pattern %q: %d match(es) in %d file(s)\n", a.Pattern, a.MatchCount, a.MatchedFiles)
		}
		switch {
		case o.filesOnly:
			for _, f := range a.Files {
				fmt.Fprintf(lines, "  %s\n", f)
			}
		case o.context > 0:
			for _, b := range *a.Blocks {
				fmt.Fprintf(lines, "  %s:%d-%d\n", b.Path, b.StartLine, b.EndLine)
				next := 0
				for i, line := range b.Lines {
					mark := '-'
					if next < len(b.MatchLines) && b.MatchLines[next] == b.StartLine+i {
						mark = ':'
						next++
					}
					fmt.Fprintf(lines, "    %d%c %s\n", b.StartLine+i, mark, line)
				}
			}
		default:
			for _, m := range *a.Matches {
				fmt.Fprintf(lines, "  %s\n", m.textLine())
			}
		}
	}
	_ = lines.Flush()
	if contextCut {
		fmt.Printf("  .. context cut at %d KiB\n", maxFindTextContextBytes>>10)
	}
	if truncated {
		fmt.Printf("  .. stopped at --max-matches %d\n", o.maxMatches)
	}
	if skippedBinary > 0 || skippedEncoding > 0 || skippedTooLarge > 0 {
		fmt.Printf("  Skipped: binary=%d, undecodable=%d, tooLarge=%d\n", skippedBinary, skippedEncoding, skippedTooLarge)
	}
	if o.listOut != "" && listOutErr == nil {
		fmt.Printf("  Found files list: %s (%d file(s))\n", o.listOut, len(foundFiles))
	}
	if len(unreadable) > 0 {
		fmt.Printf("\nINCOMPLETE: %d path(s) could not be opened or read:\n", len(unreadable))
		for _, u := range unreadable {
			fmt.Printf("  %s: %s\n", u.Path, u.Reason)
		}
	}

	summary := fmt.Sprintf("Matches: %d in %d file(s)", matchCount, len(foundFiles))
	if truncated {
		summary += " (truncated)"
	}
	if len(unreadable) > 0 {
		summary += fmt.Sprintf(" (incomplete: %d unreadable)", len(unreadable))
	}
	if onlineSkipped > 0 {
		summary += fmt.Sprintf(" (incomplete: %d online-only not read)", onlineSkipped)
	}
	runSummary(summary)

	if listOutErr != nil {
		return listOutErr
	}
	if stopped {
		return errRunStopped
	}
	if walkErr != nil {
		return walkErr
	}
	if incomplete {
		return causes.classify(fmt.Errorf("find-text incomplete: %d path(s) could not be read", len(unreadable)+onlineSkipped))
	}
	return nil
}
