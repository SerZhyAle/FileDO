//go:build windows

package main

import (
	"bytes"
	"encoding/json"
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
	"unicode"
	"unicode/utf8"

	"filedo/fsx"
	"filedo/inspectrule"

	"github.com/dlclark/regexp2"
)

// Read-only encoding-aware text search across a folder tree (FILEDO-0707):
//
//	filedo find-text <file|folder|share>... --pattern <text>... [--context <N>] [--before <N>] [--after <N>] [--regex] [--ignore-case] [--multiline]
//	                 [--type <name>] [--name <glob>] [--exclude <glob>] [--exclude-dir <glob>] [--exclude-file <glob>] [--keep-dir <glob>]
//	                 [--depth <N>] [--min-size <size>] [--max-size <size>]
//	                 [--newer <dur|date>] [--older <dur|date>] [--encoding <name>]
//	                 [--max-matches <N>] [--max-file-bytes <size>] [--files-only] [--count] [--only-matching] [--offset <N>]
//	                 [--max-line-chars <N>] [--exclude-line <pattern>]..
//	                 [--gitignore] [--include-git] [--list-out <path>] [--overwrite] [--binary] [--in-archive]
//	                 [--skip-online-only] [--compact] [--json] [nohist]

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
	before       int
	after        int
	hasBefore    bool
	hasAfter     bool
	regex        bool
	ignoreCase   bool
	multiline    bool
	types        []string
	typeFilter   *findTextTypeFilter
	names        []string
	excludes     *copyExcludeFilter
	gitignore    bool // --gitignore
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
	countOnly    bool // --count / -c
	onlyMatching bool // --only-matching / -o
	offset       int  // --offset <N>
	paged        bool // --offset was given, 0 included: the answer is one page of the sorted whole
	binary       bool
	inArchive    bool // --in-archive (find_text_archive.go)
	includeGit   bool
	skipOnline   bool // --skip-online-only
	listOut      string
	overwrite    bool
	compact      bool // --compact: hits grouped by file (compact_answer.go)

	maxLineChars int // 0: maxFindTextSnippetRunes (find_text_line.go)
	excludeLines []string
	excludeRes   []*regexp2.Regexp // with regex
}

func (o *findTextOpts) hasContext() bool {
	return o != nil && (o.before > 0 || o.after > 0)
}

func (o *findTextOpts) contextFlagName() string {
	if o != nil {
		if o.context > 0 {
			return "--context"
		}
		if o.before > 0 {
			return "--before"
		}
		if o.after > 0 {
			return "--after"
		}
	}
	return "--context"
}

func parseFindTextContextCount(key, v string) (int, error) {
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil || n < 0 || n > maxFindTextContextLines {
		return 0, exitClassf(10, "%s expects an integer from 0 to %d, not %q", key, maxFindTextContextLines, v)
	}
	return n, nil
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
	Path        string `json:"path"`
	Entry       string `json:"entry,omitempty"` // entry inside the archive at Path
	Relative    string `json:"relative,omitempty"`
	Line        int    `json:"line"`
	Column      int    `json:"column"`
	Offset      *int64 `json:"offset,omitempty"` // byte offset, --binary hits only
	Match       string `json:"match"`
	Snippet     string `json:"snippet"`
	Encoding    string `json:"encoding"`
	matchSpan   int    // line breaks in the full match before lineCap() truncation
	omitSnippet bool
}

// MarshalJSON keeps "snippet" (including "") in default output and omits it only
// when --only-matching sets omitSnippet.
func (m findTextMatch) MarshalJSON() ([]byte, error) {
	if !m.omitSnippet {
		type plain findTextMatch
		return json.Marshal(plain(m))
	}
	return json.Marshal(struct {
		Path     string `json:"path"`
		Entry    string `json:"entry,omitempty"`
		Relative string `json:"relative,omitempty"`
		Line     int    `json:"line"`
		Column   int    `json:"column"`
		Offset   *int64 `json:"offset,omitempty"`
		Match    string `json:"match"`
		Encoding string `json:"encoding"`
	}{
		Path:     m.Path,
		Entry:    m.Entry,
		Relative: m.Relative,
		Line:     m.Line,
		Column:   m.Column,
		Offset:   m.Offset,
		Match:    m.Match,
		Encoding: m.Encoding,
	})
}

type findTextFileCount struct {
	Path     string `json:"path"`
	Entry    string `json:"entry,omitempty"`
	Relative string `json:"relative,omitempty"`
	Count    int    `json:"count"`
}

func findTextCountPath(c findTextFileCount) string {
	if c.Entry != "" {
		return c.Path + "!" + c.Entry
	}
	return c.Path
}

func findTextCountLess(a, b findTextFileCount) bool {
	if a.Path != b.Path {
		return findTextPathLess(a.Path, b.Path)
	}
	return findTextPathLess(a.Entry, b.Entry)
}

func pageSliceRange(total, offset, limit int) (start, end int, truncated bool) {
	if offset < 0 {
		offset = 0
	}
	if offset >= total {
		return total, total, false
	}
	start = offset
	end = total
	if limit > 0 && start+limit < end {
		end = start + limit
		truncated = true
	}
	return start, end, truncated
}

func emitFindTextMatchEvent(h findTextMatch, pattern string, multi, onlyMatching bool) {
	data := map[string]interface{}{
		"path":     h.Path,
		"relative": h.Relative,
		"line":     h.Line,
		"column":   h.Column,
		"match":    h.Match,
		"encoding": h.Encoding,
	}
	if !onlyMatching {
		data["snippet"] = h.Snippet
	}
	if h.Entry != "" {
		data["entry"] = h.Entry
	}
	if multi {
		data["pattern"] = pattern
	}
	if h.Offset != nil {
		data["offset"] = *h.Offset
	}
	EmitFindingEvent("match", h.textLine(), data)
}

func parseFindTextArgs(args []string, now time.Time) (*findTextOpts, error) {
	o := &findTextOpts{
		maxFileBytes: defaultFindTextMaxFileBytes,
	}
	endOpts := false
	fileCapGiven := false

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

			case "--max-line-chars", "-max-line-chars":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				n, err := strconv.Atoi(strings.TrimSpace(v))
				if err != nil || n < 1 {
					return nil, exitClassf(10, "%s expects a positive integer, not %q", key, v)
				}
				o.maxLineChars = n
				continue

			case "--exclude-line", "-exclude-line":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				if v == "" {
					return nil, exitClassf(10, "%s cannot be empty", key)
				}
				o.excludeLines = append(o.excludeLines, v)
				continue

			case "--context", "-context":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				n, err := parseFindTextContextCount(key, v)
				if err != nil {
					return nil, err
				}
				o.context = n
				continue

			case "-b":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				n, err := parseFindTextContextCount(key, v)
				if err != nil {
					return nil, err
				}
				o.before = n
				o.hasBefore = true
				continue

			case "--after", "-after", "-a":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				n, err := parseFindTextContextCount(key, v)
				if err != nil {
					return nil, err
				}
				o.after = n
				o.hasAfter = true
				continue

			case "--multiline", "-multiline", "-u":
				b, err := parseBoolFlagValue(key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				o.multiline = b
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

			case "--type", "-type", "--file-type", "-file-type", "-t":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				name, err := parseFindTextType(v)
				if err != nil {
					return nil, err
				}
				o.types = append(o.types, name)
				continue

			case "--gitignore", "-gitignore":
				b, err := parseBoolFlagValue(key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				o.gitignore = b
				continue

			case "--name", "-name", "--glob", "-glob":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				if strings.TrimSpace(v) == "" {
					return nil, exitClassf(10, "%s pattern cannot be empty", key)
				}
				patterns, err := parseNameGlob(key, v)
				if err != nil {
					return nil, err
				}
				o.names = append(o.names, patterns...)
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

			case "--older", "-older":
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

			case "--before", "-before":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				// Disambiguate integer context count from the legacy --older duration/date alias.
				if n, ierr := strconv.Atoi(strings.TrimSpace(v)); ierr == nil {
					if n < 0 || n > maxFindTextContextLines {
						return nil, exitClassf(10, "%s expects an integer from 0 to %d, not %q", key, maxFindTextContextLines, v)
					}
					o.before = n
					o.hasBefore = true
					continue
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
				fileCapGiven = true
				continue

			case "--in-archive", "-in-archive":
				b, err := parseBoolFlagValue(key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				o.inArchive = b
				continue

			case "--files-only", "-files-only":
				b, err := parseBoolFlagValue(key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				o.filesOnly = b
				continue

			case "--count", "-count", "-c":
				b, err := parseBoolFlagValue(key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				o.countOnly = b
				continue

			case "--only-matching", "-only-matching", "-o":
				b, err := parseBoolFlagValue(key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				o.onlyMatching = b
				continue

			case "--offset", "-offset":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				n, err := strconv.Atoi(strings.TrimSpace(v))
				if err != nil || n < 0 {
					return nil, exitClassf(10, "%s expects a non-negative integer, not %q", key, v)
				}
				o.offset = n
				o.paged = true
				continue

			case "--compact", "-compact":
				b, err := parseBoolFlagValue(key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				o.compact = b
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
	if !o.hasBefore {
		o.before = o.context
	}
	if !o.hasAfter {
		o.after = o.context
	}
	if o.hasContext() && o.filesOnly {
		return nil, exitClassf(10, "find-text: %s cannot be combined with --files-only", o.contextFlagName())
	}
	if o.countOnly {
		if o.filesOnly {
			return nil, exitClassf(10, "find-text: --count cannot be combined with --files-only")
		}
		if o.onlyMatching {
			return nil, exitClassf(10, "find-text: --count cannot be combined with --only-matching")
		}
		if o.hasContext() {
			return nil, exitClassf(10, "find-text: --count cannot be combined with %s", o.contextFlagName())
		}
	}
	if o.onlyMatching {
		if o.filesOnly {
			return nil, exitClassf(10, "find-text: --only-matching cannot be combined with --files-only")
		}
		if o.hasContext() {
			return nil, exitClassf(10, "find-text: --only-matching cannot be combined with %s", o.contextFlagName())
		}
	}
	if o.overwrite && o.listOut == "" {
		return nil, exitClassf(10, "find-text: --overwrite requires --list-out <path>")
	}
	if o.binary && len(o.excludeLines) > 0 {
		return nil, exitClassf(10, "find-text: --binary cannot be combined with --exclude-line")
	}
	if len(o.types) > 0 {
		tf, terr := buildFindTextTypeFilter(o.types)
		if terr != nil {
			return nil, terr
		}
		o.typeFilter = tf
	}
	if o.inArchive {
		if err := checkFindTextArchive(o); err != nil {
			return nil, err
		}
		// Entries are streamed: no size limit unless one was asked.
		if !fileCapGiven {
			o.maxFileBytes = 0
		}
	} else if o.binary {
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

func extractLineSnippetAt(text string, byteOff, maxRunes int) string {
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
	return truncateFindTextRunes(text[start:end], maxRunes)
}

func countFindTextLineBreaks(s string) int {
	n := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '\r' {
			n++
			if i+1 < len(s) && s[i+1] == '\n' {
				i++
			}
		} else if s[i] == '\n' {
			n++
		}
	}
	return n
}

func findCaseInsensitiveExactMatches(text, pattern string) []textMatch {
	if pattern == "" {
		return nil
	}
	canonText, origMap := canonicalizeEOLWithMap(text)
	canonPat, _ := canonicalizeEOLWithMap(pattern)
	if canonPat == "" {
		return nil
	}
	patRunes := []rune(canonPat)
	for i, r := range patRunes {
		patRunes[i] = unicode.ToLower(r)
	}
	textRunes := make([]rune, 0, len(canonText))
	runeToCanonByte := make([]int, 0, len(canonText)+1)
	for bOff, r := range canonText {
		runeToCanonByte = append(runeToCanonByte, bOff)
		textRunes = append(textRunes, unicode.ToLower(r))
	}
	runeToCanonByte = append(runeToCanonByte, len(canonText))

	var matches []textMatch
	first := patRunes[0]
	patLen := len(patRunes)
	prevCanonByte := 0
	line := 1
	for i := 0; i+patLen <= len(textRunes); {
		if textRunes[i] != first {
			i++
			continue
		}
		ok := true
		for j := 1; j < patLen; j++ {
			if textRunes[i+j] != patRunes[j] {
				ok = false
				break
			}
		}
		if !ok {
			i++
			continue
		}
		canonStart := runeToCanonByte[i]
		canonEnd := runeToCanonByte[i+patLen]
		line += strings.Count(canonText[prevCanonByte:canonStart], "\n")
		matches = append(matches, textMatch{
			OrigStart: origMap[canonStart],
			OrigEnd:   origMap[canonEnd],
			Line:      line,
		})
		line += strings.Count(canonText[canonStart:canonEnd], "\n")
		prevCanonByte = canonEnd
		i += patLen
	}
	return matches
}

func findLiteralMatchesInText(fullPath, relPath, encName, decoded, pattern string, ignoreCase, filesOnly bool, remain int, stop func() bool, o *findTextOpts) (hits []findTextMatch, hitLimit bool, stopped bool) {
	if remain == 0 {
		return nil, true, false
	}
	if strings.ContainsAny(pattern, "\r\n") {
		var raw []textMatch
		if ignoreCase {
			raw = findCaseInsensitiveExactMatches(decoded, pattern)
		} else {
			raw = findExactMatches(decoded, pattern)
		}
		for _, m := range raw {
			if stop() {
				return hits, false, true
			}
			lineStart := m.OrigStart
			for lineStart > 0 && decoded[lineStart-1] != '\n' && decoded[lineStart-1] != '\r' {
				lineStart--
			}
			if drop, _ := o.dropsLine(lineAt(decoded, lineStart)); drop {
				continue
			}
			col := utf8.RuneCountInString(decoded[lineStart:m.OrigStart]) + 1
			rawMatch := decoded[m.OrigStart:m.OrigEnd]
			hits = append(hits, findTextMatch{
				Path:      fullPath,
				Relative:  relPath,
				Line:      m.Line,
				Column:    col,
				Match:     truncateFindTextRunes(rawMatch, o.lineCap()),
				Snippet:   extractLineSnippetAt(decoded, m.OrigStart, o.lineCap()),
				Encoding:  encName,
				matchSpan: countFindTextLineBreaks(rawMatch),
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
			if offset == 0 {
				// Literal mode: dropsLine has no error to give.
				if drop, _ := o.dropsLine(line); drop && !o.regex {
					break
				}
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
				Match:    truncateFindTextRunes(matchText, o.lineCap()),
				Snippet:  truncateFindTextRunes(line, o.lineCap()),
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

func findRegexMatchesInText(fullPath, relPath, encName, decoded string, re *regexp2.Regexp, filesOnly bool, remain int, stop func() bool, o *findTextOpts) (hits []findTextMatch, hitLimit bool, stopped bool, err error) {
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
		drop, derr := o.dropsLine(lineAt(decoded, lineStart))
		if derr != nil {
			return nil, false, false, derr
		}
		if drop {
			if m, err = re.FindNextMatch(m); err != nil {
				return nil, false, false, err
			}
			continue
		}
		col := utf8.RuneCountInString(decoded[lineStart:origStart]) + 1
		rawMatch := decoded[origStart:origEnd]
		hits = append(hits, findTextMatch{
			Path:      fullPath,
			Relative:  relPath,
			Line:      line,
			Column:    col,
			Match:     truncateFindTextRunes(rawMatch, o.lineCap()),
			Snippet:   extractLineSnippetAt(decoded, origStart, o.lineCap()),
			Encoding:  encName,
			matchSpan: strings.Count(canonText[canonStart:canonEnd], "\n"),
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
func buildFindTextBlocks(lines []string, hits []findTextMatch, before, after, maxRunes int) []findTextBlock {
	var blocks []findTextBlock
	for _, h := range hits {
		if h.Line < 1 || h.Line > len(lines) {
			continue
		}
		span := h.matchSpan
		if span == 0 {
			span = countFindTextLineBreaks(h.Match)
		}
		start := max(h.Line-before, 1)
		end := min(h.Line+span+after, len(lines))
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
			blocks[i].Lines = append(blocks[i].Lines, truncateFindTextRunes(lines[n-1], maxRunes))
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
	Pattern      string               `json:"pattern"`
	MatchCount   int                  `json:"matchCount"`
	MatchedFiles int                  `json:"matchedFiles"`
	Truncated    bool                 `json:"truncated"`
	Files        []string             `json:"files"`
	Counts       *[]findTextFileCount `json:"counts,omitempty"`
	Matches      *[]findTextMatch     `json:"matches,omitempty"`
	Blocks       *[]findTextBlock     `json:"blocks,omitempty"`
}

type findTextFound struct {
	matches  []findTextMatch
	blocks   []findTextBlock
	counts   []findTextFileCount
	countMap map[string]*findTextFileCount
	cut      bool
	files    []string
	fileSet  map[string]bool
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
	if o.multiline {
		extra |= regexp2.Singleline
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
	if err := o.compileExcludeLines(); err != nil {
		return err
	}
	multi := len(o.patterns) > 1

	type resolvedTarget struct {
		path  string
		isDir bool
		size  int64
	}
	type rawUnreadable struct {
		path string
		err  error
	}
	var (
		targets        []resolvedTarget
		rawUnreadables []rawUnreadable
	)
	for _, raw := range o.targets {
		norm, err := normalizeInspectTarget(raw)
		if err != nil {
			return err
		}
		info, serr := inspectStat(norm)
		if serr != nil {
			openErr := preRunError(fmt.Errorf("find-text: %q cannot be opened: %w", norm, serr))
			if len(o.targets) == 1 {
				return openErr
			}
			rawUnreadables = append(rawUnreadables, rawUnreadable{path: norm, err: openErr})
			continue
		}
		if o.inArchive {
			if info.IsDir() {
				return exitClassf(10, "find-text: --in-archive takes archive files, not the folder %q", norm)
			}
			if isSevenZipFile(norm) || isRarFile(norm) {
				return exitClassf(10, "find-text: --in-archive reads zip-family archives only, not %q", norm)
			}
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

	var (
		mu              sync.Mutex
		found           = make([]findTextFound, len(o.patterns))
		foundFileSet    = make(map[string]bool)
		foundFiles      []string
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
	earlyCap := o.maxMatches > 0 && !o.paged && !o.countOnly
	deferEvents := o.paged
	for i := range found {
		found[i].fileSet = make(map[string]bool)
		if o.countOnly {
			found[i].countMap = make(map[string]*findTextFileCount)
		}
	}

	shouldStop := func() bool {
		return inspectStopped() || limitHit.Load()
	}

	// --max-matches applies to each pattern; without --offset and --count the walk
	// ends once all patterns are full, so which matches it holds is not fixed.
	recordHits := func(pi int, fullPath string, hits []findTextMatch, lines []string) {
		if len(hits) == 0 {
			return
		}
		if o.countOnly {
			mu.Lock()
			f := &found[pi]
			c := f.countMap[fullPath]
			if c == nil {
				c = &findTextFileCount{Path: hits[0].Path, Entry: hits[0].Entry, Relative: hits[0].Relative}
				f.countMap[fullPath] = c
			}
			c.Count += len(hits)
			if !f.fileSet[fullPath] {
				f.fileSet[fullPath] = true
				f.files = append(f.files, fullPath)
			}
			if !foundFileSet[fullPath] {
				foundFileSet[fullPath] = true
				foundFiles = append(foundFiles, fullPath)
			}
			mu.Unlock()
			return
		}
		mu.Lock()
		f := &found[pi]
		var accepted []findTextMatch
		for _, h := range hits {
			if earlyCap && len(f.matches) >= o.maxMatches {
				break
			}
			if o.onlyMatching {
				h.omitSnippet = true
				h.Snippet = ""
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
			if earlyCap && len(f.matches) >= o.maxMatches {
				if fullPatterns++; fullPatterns == len(o.patterns) {
					limitHit.Store(true)
				}
				break
			}
		}
		mu.Unlock()

		if o.hasContext() && len(accepted) > 0 {
			blocks := buildFindTextBlocks(lines, accepted, o.before, o.after, o.lineCap())
			cutHere := false
			if !deferEvents {
				blocks, cutHere = limitFindTextBlocks(blocks, maxFindTextContextBytes/len(o.patterns))
			}
			mu.Lock()
			f.blocks = append(f.blocks, blocks...)
			f.cut = f.cut || cutHere
			mu.Unlock()
		}

		if !deferEvents {
			for _, h := range accepted {
				emitFindTextMatchEvent(h, o.patterns[pi], multi, o.onlyMatching)
			}
		}
	}

	recordUnreadable := func(p string, err error) {
		mu.Lock()
		rawUnreadables = append(rawUnreadables, rawUnreadable{path: p, err: err})
		mu.Unlock()
	}

	walkWorkers, readWorkers := 1, 1
	if len(targets) > 0 && !o.inArchive && !(len(targets) == 1 && !targets[0].isDir) {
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
			if earlyCap {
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
				hits = findBinaryMatches(fullPath, relPath, raw, folded, needle, o.filesOnly, remain, shouldStop, o.lineCap())
			} else if workerRes[pi] != nil {
				var rerr error
				hits, _, _, rerr = findRegexMatchesInText(fullPath, relPath, encName, decoded, workerRes[pi], o.filesOnly, remain, shouldStop, o)
				if rerr != nil {
					err = rerr
				}
			} else {
				hits, _, _ = findLiteralMatchesInText(fullPath, relPath, encName, decoded, pattern, o.ignoreCase, o.filesOnly, remain, shouldStop, o)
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
		if o.hasContext() && len(all) > 0 {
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

	// Archives are read one entry at a time, on this goroutine.
	archiveSink := findTextArchiveSink{
		remain: func() []int {
			remain := make([]int, len(o.patterns))
			for pi := range remain {
				remain[pi] = -1
				if earlyCap {
					remain[pi] = max(o.maxMatches-int(emittedMatches[pi].Load()), 0)
				}
			}
			return remain
		},
		stop:       shouldStop,
		record:     func(pi int, label string, hits []findTextMatch) { recordHits(pi, label, hits, nil) },
		unreadable: recordUnreadable,
		entry: func(read int64, searched, tooLarge bool) {
			scannedFiles++
			scannedBytes += read
			if searched {
				searchedFiles++
			}
			if tooLarge {
				skippedTooLarge++
			}
			jp.Advance(1, read)
		},
	}

	var walkErr error
	for _, t := range targets {
		if shouldStop() {
			if inspectStopped() {
				walkErr = errRunStopped
			}
			break
		}
		if o.inArchive {
			searchFindTextArchive(o, t.path, archiveSink)
			continue
		}
		if !t.isDir {
			if jobs != nil {
				jobs <- findTextJob{fullPath: t.path, relPath: filepath.Base(t.path), size: t.size}
			} else {
				searchOneFile(t.path, filepath.Base(t.path), t.size, false, res)
			}
			continue
		}

		var rootGI *gitignoreStack
		if o.gitignore {
			rootGI = newGitignoreStack(t.path)
		}
		werr := walkDirParallel(walkWorkers, walkDirTask{dir: t.path, rel: "", depth: 1, tag: rootGI}, shouldStop, inspectReadDir, func(task walkDirTask, des []os.DirEntry, rerr error) ([]walkDirTask, error) {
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
			gi, _ := task.tag.(*gitignoreStack)
			if gi != nil {
				gi = gi.extendFromEntries(task.dir, task.rel, des)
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
					if gi.isIgnored(name, relS, true) {
						continue
					}
					if isInspectReparseLink(full, fi) {
						continue
					}
					if o.maxDepth > 0 && task.depth >= o.maxDepth {
						continue
					}
					subs = append(subs, walkDirTask{dir: full, rel: itemRel, depth: task.depth + 1, tag: gi})
					continue
				}
				if !isInspectRegularFile(full, fi) || isPartialName(name) {
					continue
				}
				if o.excludes.matchesFile(name, relS) {
					continue
				}
				if gi.isIgnored(name, relS, false) {
					continue
				}
				if !o.typeFilter.matches(name) {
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
	totalMatches := 0
	hasTotalMatches := false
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
		sort.Slice(f.matches, func(i, j int) bool {
			if f.matches[i].Path != f.matches[j].Path {
				return findTextPathLess(f.matches[i].Path, f.matches[j].Path)
			}
			if f.matches[i].Entry != f.matches[j].Entry {
				return findTextPathLess(f.matches[i].Entry, f.matches[j].Entry)
			}
			if f.matches[i].Line != f.matches[j].Line {
				return f.matches[i].Line < f.matches[j].Line
			}
			if f.matches[i].Offset != nil && f.matches[j].Offset != nil {
				return *f.matches[i].Offset < *f.matches[j].Offset
			}
			return f.matches[i].Column < f.matches[j].Column
		})
		sort.Slice(f.files, func(i, j int) bool { return findTextPathLess(f.files[i], f.files[j]) })

		switch {
		case o.countOnly:
			counts := make([]findTextFileCount, 0, len(f.countMap))
			patternTotal := 0
			for _, c := range f.countMap {
				counts = append(counts, *c)
				patternTotal += c.Count
			}
			sort.Slice(counts, func(i, j int) bool { return findTextCountLess(counts[i], counts[j]) })
			start, end, full := pageSliceRange(len(counts), o.offset, o.maxMatches)
			pageCounts := make([]findTextFileCount, end-start)
			copy(pageCounts, counts[start:end])
			pageFiles := make([]string, len(pageCounts))
			pageSum := 0
			for i, c := range pageCounts {
				pageFiles[i] = findTextCountPath(c)
				pageSum += c.Count
			}
			f.counts = pageCounts
			f.files = pageFiles
			truncated = truncated || full
			matchCount += pageSum
			totalMatches += patternTotal
			if deferEvents || full {
				hasTotalMatches = true
			}
			answers[pi] = findTextAnswer{
				Pattern:      o.patterns[pi],
				MatchCount:   pageSum,
				MatchedFiles: len(pageFiles),
				Truncated:    full,
				Files:        pageFiles,
				Counts:       &f.counts,
			}

		case o.filesOnly:
			total := len(f.files)
			if deferEvents {
				start, end, full := pageSliceRange(total, o.offset, o.maxMatches)
				pageFiles := make([]string, end-start)
				copy(pageFiles, f.files[start:end])
				f.files = pageFiles
				truncated = truncated || full
				matchCount += len(pageFiles)
				totalMatches += total
				hasTotalMatches = true
				answers[pi] = findTextAnswer{
					Pattern:      o.patterns[pi],
					MatchCount:   len(pageFiles),
					MatchedFiles: len(pageFiles),
					Truncated:    full,
					Files:        pageFiles,
				}
			} else {
				full := o.maxMatches > 0 && len(f.matches) >= o.maxMatches
				truncated = truncated || full
				matchCount += len(f.matches)
				answers[pi] = findTextAnswer{
					Pattern:      o.patterns[pi],
					MatchCount:   len(f.matches),
					MatchedFiles: len(f.files),
					Truncated:    full,
					Files:        f.files,
				}
			}

		case o.hasContext():
			sort.Slice(f.blocks, func(i, j int) bool {
				if f.blocks[i].Path != f.blocks[j].Path {
					return findTextPathLess(f.blocks[i].Path, f.blocks[j].Path)
				}
				return f.blocks[i].StartLine < f.blocks[j].StartLine
			})
			if deferEvents {
				total := len(f.matches)
				start, end, full := pageSliceRange(len(f.blocks), o.offset, o.maxMatches)
				pageBlocks := make([]findTextBlock, end-start)
				copy(pageBlocks, f.blocks[start:end])
				blockMatchLines := make(map[string]map[int]bool, len(pageBlocks))
				pageFiles := make([]string, 0, len(pageBlocks))
				seenFile := make(map[string]bool, len(pageBlocks))
				for _, b := range pageBlocks {
					if !seenFile[b.Path] {
						seenFile[b.Path] = true
						pageFiles = append(pageFiles, b.Path)
					}
					lm := blockMatchLines[b.Path]
					if lm == nil {
						lm = make(map[int]bool, len(b.MatchLines))
						blockMatchLines[b.Path] = lm
					}
					for _, ln := range b.MatchLines {
						lm[ln] = true
					}
				}
				sort.Slice(pageFiles, func(i, j int) bool { return findTextPathLess(pageFiles[i], pageFiles[j]) })
				pageMatches := make([]findTextMatch, 0)
				for _, m := range f.matches {
					if blockMatchLines[m.Path][m.Line] {
						pageMatches = append(pageMatches, m)
					}
				}
				var cutHere bool
				pageBlocks, cutHere = limitFindTextBlocks(pageBlocks, maxFindTextContextBytes/len(found))
				contextCut = contextCut || cutHere || f.cut
				f.blocks = pageBlocks
				f.matches = pageMatches
				f.files = pageFiles
				truncated = truncated || full
				matchCount += len(pageMatches)
				totalMatches += total
				hasTotalMatches = true
				answers[pi] = findTextAnswer{
					Pattern:      o.patterns[pi],
					MatchCount:   len(pageMatches),
					MatchedFiles: len(pageFiles),
					Truncated:    full,
					Files:        pageFiles,
					Matches:      &f.matches,
					Blocks:       &f.blocks,
				}
				for _, h := range pageMatches {
					emitFindTextMatchEvent(h, o.patterns[pi], multi, o.onlyMatching)
				}
			} else {
				full := o.maxMatches > 0 && len(f.matches) >= o.maxMatches
				truncated = truncated || full
				matchCount += len(f.matches)
				var cutHere bool
				f.blocks, cutHere = limitFindTextBlocks(f.blocks, maxFindTextContextBytes/len(found))
				contextCut = contextCut || cutHere || f.cut
				answers[pi] = findTextAnswer{
					Pattern:      o.patterns[pi],
					MatchCount:   len(f.matches),
					MatchedFiles: len(f.files),
					Truncated:    full,
					Files:        f.files,
					Matches:      &f.matches,
					Blocks:       &f.blocks,
				}
			}

		default:
			total := len(f.matches)
			if deferEvents {
				start, end, full := pageSliceRange(total, o.offset, o.maxMatches)
				pageMatches := make([]findTextMatch, end-start)
				copy(pageMatches, f.matches[start:end])
				pageFiles := make([]string, 0)
				seenFile := make(map[string]bool)
				for _, m := range pageMatches {
					p := findTextHitPath(m)
					if !seenFile[p] {
						seenFile[p] = true
						pageFiles = append(pageFiles, p)
					}
				}
				sort.Slice(pageFiles, func(i, j int) bool { return findTextPathLess(pageFiles[i], pageFiles[j]) })
				f.matches = pageMatches
				f.files = pageFiles
				truncated = truncated || full
				matchCount += len(pageMatches)
				totalMatches += total
				hasTotalMatches = true
				answers[pi] = findTextAnswer{
					Pattern:      o.patterns[pi],
					MatchCount:   len(pageMatches),
					MatchedFiles: len(pageFiles),
					Truncated:    full,
					Files:        pageFiles,
					Matches:      &f.matches,
				}
				for _, h := range pageMatches {
					emitFindTextMatchEvent(h, o.patterns[pi], multi, o.onlyMatching)
				}
			} else {
				full := o.maxMatches > 0 && len(f.matches) >= o.maxMatches
				truncated = truncated || full
				matchCount += len(f.matches)
				answers[pi] = findTextAnswer{
					Pattern:      o.patterns[pi],
					MatchCount:   len(f.matches),
					MatchedFiles: len(f.files),
					Truncated:    full,
					Files:        f.files,
					Matches:      &f.matches,
				}
			}
		}
	}
	if o.countOnly || deferEvents {
		unionSet := make(map[string]bool)
		foundFiles = make([]string, 0)
		for _, a := range answers {
			for _, p := range a.Files {
				if !unionSet[p] {
					unionSet[p] = true
					foundFiles = append(foundFiles, p)
				}
			}
		}
		sort.Slice(foundFiles, func(i, j int) bool { return findTextPathLess(foundFiles[i], foundFiles[j]) })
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
	if hasTotalMatches {
		runNumber("totalMatches", totalMatches)
	}
	runNumber("skippedBinary", skippedBinary)
	runNumber("skippedEncoding", skippedEncoding)
	runNumber("skippedTooLarge", skippedTooLarge)
	runNumber("unreadableCount", len(unreadable))

	if o.compact {
		// The request is not echoed; a flag is there only when it is true.
		for _, f := range []struct {
			name string
			set  bool
		}{{"truncated", truncated}, {"stopped", stopped}, {"incomplete", incomplete}, {"contextTruncated", contextCut}} {
			if f.set {
				runData(f.name, true)
			}
		}
		if multi {
			results := make([]findTextCompactResult, len(answers))
			for i, a := range answers {
				results[i] = findTextCompactResult{Pattern: a.Pattern, Files: findTextCompactFiles(o, a), Truncated: a.Truncated}
			}
			runData("results", results)
		} else {
			runData("files", findTextCompactFiles(o, answers[0]))
		}
	}
	if !o.compact {
		runData("target", summarizeTargetList(o.targets))
		if multi {
			runData("patterns", o.patterns)
		} else {
			runData("pattern", o.patterns[0])
		}
		runData("regex", o.regex)
		runData("ignoreCase", o.ignoreCase)
		runData("filesOnly", o.filesOnly)
		if o.countOnly {
			runData("countOnly", true)
		}
		if o.onlyMatching {
			runData("onlyMatching", true)
		}
		runData("truncated", truncated)
		runData("stopped", stopped)
		runData("incomplete", incomplete)
		runData("files", foundFiles)
		if multi {
			runData("results", answers)
		} else {
			if o.countOnly {
				runData("counts", found[0].counts)
			} else if !o.filesOnly {
				runData("matches", found[0].matches)
			}
			if o.hasContext() {
				runData("blocks", found[0].blocks)
			}
		}
		if o.hasContext() {
			runData("contextTruncated", contextCut)
		}
	}
	if o.paged {
		runData("offset", o.offset)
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
		case o.countOnly:
			for _, c := range *a.Counts {
				fmt.Fprintf(lines, "  %s: %d\n", findTextCountPath(c), c.Count)
			}
		case o.hasContext():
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
		if o.paged {
			fmt.Printf("  .. paged at --offset %d --max-matches %d\n", o.offset, o.maxMatches)
		} else {
			fmt.Printf("  .. stopped at --max-matches %d\n", o.maxMatches)
		}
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
