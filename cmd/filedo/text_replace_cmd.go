//go:build windows

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/dlclark/regexp2"

	"filedo/fsx"
	"filedo/servwire"
)

// Text replacement command (FILEDO-0300, FILEDO-0365):
//
//	filedo replace-text <target>... (--old <text> --new <text> | --old-file <path> --new-file <path> |
//	                    --pairs <file.json|json> |
//	                    --insert-after <text|line> (--new <text> | --new-file <path>) |
//	                    --insert-before <text|line> (--new <text> | --new-file <path>) |
//	                    --append (--new <text> | --new-file <path>) | --delete-lines <from>-<to>)
//	filedo replace-text --plan <file|-> (edits per file, see text_edit_plan.go)
//	                    [--regex] [--expect <N|all>] [--all] [--dry-run]
//	                    [--allow-shrink] [--max-shrink <pct>] [--allow-empty]
//	                    [--encoding <name>] [--literal-newlines] [--no-undo] [--json] [nohist]
//	                    [--line-endings <auto|crlf|lf>] (alone or after the edits, see text_line_endings.go)

type textExpectRule struct {
	Every bool
	Count int
}

func (e textExpectRule) Describe() string {
	if e.Every {
		return "every (>= 1)"
	}
	return fmt.Sprintf("%d", e.Count)
}

func (e textExpectRule) Matches(found int) bool {
	if e.Every {
		return found >= 1
	}
	return found == e.Count
}

type textPairSpec struct {
	Mode        textPairMode
	Old         string
	New         string
	Compiled    *regexp2.Regexp
	AnchorLine  int
	AnchorRegex *regexp2.Regexp
	DeleteRange lineRangeSpec
	Expect      textExpectRule
	// LiteralNewlines writes New as given: no line ending is converted or added (FILEDO-1135).
	LiteralNewlines bool
}

type rawTextPairJSON struct {
	Mode    string          `json:"mode,omitempty"`
	Old     *string         `json:"old"`
	New     *string         `json:"new"`
	OldFile string          `json:"oldFile"`
	NewFile string          `json:"newFile"`
	Line    *int            `json:"line,omitempty"`
	Lines   string          `json:"lines,omitempty"`
	From    *int            `json:"from,omitempty"`
	To      *int            `json:"to,omitempty"`
	Regex   bool            `json:"regex,omitempty"`
	Expect  json.RawMessage `json:"expect"`
}

type rawTextPairsWrapper struct {
	Pairs []rawTextPairJSON `json:"pairs"`
}

type textReplaceMismatch struct {
	Path     string `json:"path"`
	Pair     int    `json:"pair"`
	Expected string `json:"expected"`
	Found    int    `json:"found"`
	Lines    []int  `json:"lines,omitempty"`
	// Closest is filled for an edit plan when the old text was not found.
	Closest *textNearPlace `json:"closest,omitempty"`
	// Note tells why the pattern cannot match as written.
	Note string `json:"note,omitempty"`
}

type textReplaceRefusal struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
	Detail string `json:"detail"`
}

type textReplaceFileReport struct {
	Path            string         `json:"path"`
	Encoding        textEncoding   `json:"encoding"`
	LineEndings     string         `json:"lineEndings"`
	TrailingNewline string         `json:"trailingNewline"`
	Changed         bool           `json:"changed"`
	Replacements    int            `json:"replacements"`
	OrigBytes       int64          `json:"origBytes"`
	NewBytes        int64          `json:"newBytes"`
	Hunks           []textDiffHunk `json:"hunks,omitempty"`
	PreviewTrunc    bool           `json:"previewTruncated,omitempty"`
	AlreadyThere    []int          `json:"alreadyThere,omitempty"`
	// LineEndingsChanged counts the endings that --line-endings gave another form.
	LineEndingsChanged int `json:"lineEndingsChanged,omitempty"`
}

type textReplaceFilePlan struct {
	path         string
	volRoot      string
	origSize     int64
	origMtime    time.Time
	origMode     uint32
	origBytes    []byte
	newBytes     []byte
	newSha256    string
	encoding     textEncoding
	lineEndings  string
	trailing     string
	replacements int
	changed      bool
	hunks        []textDiffHunk
	previewTrunc bool
	alreadyThere []int
	eolChanged   int
	partial      *fsx.PartialFile
}

type replaceTextOpts struct {
	targets         []string
	oldFile         string
	newFile         string
	oldText         string
	hasOldText      bool
	newText         string
	hasNewText      bool
	pairsFile       string
	regex           bool
	insertAfter     string
	hasInsertAfter  bool
	insertBefore    string
	hasInsertBefore bool
	appendMode      bool
	deleteLines     string
	hasDeleteLines  bool
	expect          textExpectRule
	expectSet       bool
	dryRun          bool
	allowShrink     bool
	maxShrink       int
	allowEmpty      bool
	encoding        string
	noUndo          bool
	literalNewlines bool
	lineEndings     string // --line-endings; "": as they are
	noEdits         bool   // --line-endings is the whole request
	summary         bool
	planSource      string
	// planEdits holds the edits of targetPaths[i]; nil outside --plan.
	planEdits [][]textPairSpec
}

func parseExpectValue(raw string) (textExpectRule, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	switch s {
	case "all", "every", "*":
		return textExpectRule{Every: true}, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 {
		return textExpectRule{}, exitClassf(10, "invalid --expect value %q (use a positive integer or \"all\")", raw)
	}
	return textExpectRule{Count: n}, nil
}

func parseJSONExpect(raw json.RawMessage, fallback textExpectRule) (textExpectRule, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return fallback, nil
	}
	var str string
	if err := json.Unmarshal(raw, &str); err == nil {
		return parseExpectValue(str)
	}
	var num int
	if err := json.Unmarshal(raw, &num); err == nil {
		if num < 1 {
			return textExpectRule{}, exitClassf(10, "pair expect count must be >= 1, got %d", num)
		}
		return textExpectRule{Count: num}, nil
	}
	return textExpectRule{}, exitClassf(10, "invalid pair expect value %s (use a positive integer or \"all\")", trimmed)
}

// summaryReports drops the hunk text when --summary is set; numbers and per-file facts stay.
func summaryReports(reports []textReplaceFileReport, summary bool) []textReplaceFileReport {
	if !summary {
		return reports
	}
	out := make([]textReplaceFileReport, len(reports))
	copy(out, reports)
	for i := range out {
		out[i].Hunks = nil
		out[i].PreviewTrunc = false
	}
	return out
}

func parseReplaceTextArgs(args []string) (*replaceTextOpts, error) {
	return parseReplaceTextArgsMode(args, true)
}

func parseSelectReplaceTextArgs(args []string) (*replaceTextOpts, error) {
	return parseReplaceTextArgsMode(args, false)
}

// refuseSplattedNohist refuses the trailing targets a PowerShell scalar splat leaves behind (FILEDO-0488).
// `@h` with $h = 'nohist' passes one argument per character, so the modifier arrives as six one-letter
// targets, and the first of them, "n", reads as drive N:\ and fails as target-missing (exit 11) with a
// drive the owner never typed. A run that spells a modifier this verb skips is refused here (exit 10)
// with the bare or array form; a drive list that spells no modifier (`c d`) stays a target list.
func refuseSplattedNohist(targets []string) error {
	for _, word := range []string{"nohist", "no_history"} {
		for i := 0; i+len(word) <= len(targets); i++ {
			run := targets[i : i+len(word)]
			var spelled strings.Builder
			for _, t := range run {
				if len(t) != 1 {
					break
				}
				spelled.WriteString(t)
			}
			if strings.ToLower(spelled.String()) != word {
				continue
			}
			quoted := make([]string, len(run))
			for k, t := range run {
				quoted[k] = fmt.Sprintf("%q", t)
			}
			return exitClassf(10, "trailing arguments %s spell %q: PowerShell passed a string variable with @name one character at a time; write the word bare (%s) or splat an array (@('%s')), not a string",
				strings.Join(quoted, " "), word, word, word)
		}
	}
	return nil
}

func parseReplaceTextArgsMode(args []string, allowTargets bool) (*replaceTextOpts, error) {
	o := &replaceTextOpts{
		expect:    textExpectRule{Count: 1},
		maxShrink: 50,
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
			if !allowTargets && (low == "--yes" || low == "-y" || low == "y") {
				continue
			}
			key, inlineVal, hasEq := splitFlagToken(tok)
			switch key {
			case "--old-file", "-old-file":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				o.oldFile = v
				continue

			case "--old", "-old":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				o.oldText = v
				o.hasOldText = true
				continue

			case "--new-file", "-new-file":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				o.newFile = v
				continue

			case "--new", "-new":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				o.newText = v
				o.hasNewText = true
				continue

			case "--pairs", "-pairs", "--pairs-file", "-pairs-file":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				o.pairsFile = v
				continue

			case "--plan", "-plan":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				if v == "" {
					return nil, exitClassf(10, "--plan needs a file path or - for standard input")
				}
				o.planSource = v
				continue

			case "--regex", "-regex", "--pattern", "-pattern":
				if hasEq {
					return nil, exitClassf(10, "%s does not take a value", key)
				}
				o.regex = true
				continue

			case "--insert-after", "-insert-after":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				o.insertAfter = v
				o.hasInsertAfter = true
				continue

			case "--insert-before", "-insert-before":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				o.insertBefore = v
				o.hasInsertBefore = true
				continue

			case "--append", "-append":
				if hasEq {
					return nil, exitClassf(10, "%s does not take a value", key)
				}
				o.appendMode = true
				continue

			case "--delete-lines", "-delete-lines":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				o.deleteLines = v
				o.hasDeleteLines = true
				continue

			case "--expect", "-expect", "--count", "-count":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				rule, err := parseExpectValue(v)
				if err != nil {
					return nil, err
				}
				o.expect = rule
				o.expectSet = true
				continue

			case "--all", "-all", "--every", "-every":
				if hasEq {
					return nil, exitClassf(10, "%s does not take a value", key)
				}
				o.expect = textExpectRule{Every: true}
				o.expectSet = true
				continue

			case "--dry-run", "-dry-run", "--trial", "-trial", "--preview", "-preview", "-n":
				if hasEq {
					return nil, exitClassf(10, "%s does not take a value", key)
				}
				o.dryRun = true
				continue

			case "--allow-shrink", "-allow-shrink":
				if hasEq {
					return nil, exitClassf(10, "%s does not take a value", key)
				}
				o.allowShrink = true
				continue

			case "--max-shrink", "-max-shrink":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				pct, err := strconv.Atoi(strings.TrimSpace(v))
				if err != nil || pct < 1 || pct > 99 {
					return nil, exitClassf(10, "--max-shrink must be a percentage from 1 to 99, not %q", v)
				}
				o.maxShrink = pct
				continue

			case "--allow-empty", "-allow-empty":
				if hasEq {
					return nil, exitClassf(10, "%s does not take a value", key)
				}
				o.allowEmpty = true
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

			case "--literal-newlines", "-literal-newlines":
				if hasEq {
					return nil, exitClassf(10, "%s does not take a value", key)
				}
				o.literalNewlines = true
				continue

			case "--line-endings", "-line-endings":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				if o.lineEndings, err = parseLineEndings(v); err != nil {
					return nil, err
				}
				continue

			case "--summary", "-summary", "--no-hunks", "-no-hunks":
				if hasEq {
					return nil, exitClassf(10, "%s does not take a value", key)
				}
				o.summary = true
				continue

			case "--no-undo", "-no-undo", "--permanent", "-permanent":
				if hasEq {
					return nil, exitClassf(10, "%s does not take a value", key)
				}
				o.noUndo = true
				continue
			}
			if strings.HasPrefix(tok, "-") {
				return nil, exitClassf(10, "unknown option %q for replace-text", tok)
			}
		}
		if !allowTargets {
			return nil, exitClassf(10, "select --then replace-text gets its files from select; unexpected argument %q", tok)
		}
		o.targets = append(o.targets, tok)
	}

	if err := refuseSplattedNohist(o.targets); err != nil {
		return nil, err
	}
	if o.hasOldText && o.oldFile != "" {
		return nil, exitClassf(10, "cannot combine --old with --old-file")
	}
	if o.hasNewText && o.newFile != "" {
		return nil, exitClassf(10, "cannot combine --new with --new-file")
	}
	hasOld := o.oldFile != "" || o.hasOldText
	hasNew := o.newFile != "" || o.hasNewText

	if o.planSource != "" {
		switch {
		case !allowTargets:
			return nil, exitClassf(10, "select --then replace-text cannot take --plan")
		case len(o.targets) > 0:
			return nil, exitClassf(10, "--plan names its own files; unexpected argument %q", o.targets[0])
		case hasNew || o.regex:
			return nil, exitClassf(10, "cannot combine --plan with --new/--new-file or --regex")
		}
	}
	if allowTargets && len(o.targets) == 0 && o.planSource == "" {
		return nil, exitClassf(10, "replace-text requires at least one target file or pattern")
	}

	modeCount := 0
	for _, active := range []bool{o.pairsFile != "", hasOld, o.hasInsertAfter, o.hasInsertBefore, o.appendMode, o.hasDeleteLines, o.planSource != ""} {
		if active {
			modeCount++
		}
	}
	o.noEdits = modeCount == 0 && !hasNew && o.lineEndings != ""
	if modeCount == 0 && !o.noEdits {
		return nil, exitClassf(10, "replace-text requires --old/--old-file with --new/--new-file, --pairs, --insert-after, --insert-before, --append, --delete-lines, --plan, or --line-endings")
	}
	if modeCount > 1 {
		return nil, exitClassf(10, "cannot combine --old/--old-file, --pairs, --insert-after, --insert-before, --append, --delete-lines, and --plan")
	}
	if o.pairsFile != "" && hasNew {
		return nil, exitClassf(10, "cannot combine --pairs with --new/--new-file")
	}
	if o.hasDeleteLines && hasNew {
		return nil, exitClassf(10, "cannot combine --delete-lines with --new/--new-file")
	}
	if (hasOld || o.hasInsertAfter || o.hasInsertBefore || o.appendMode) && !hasNew {
		return nil, exitClassf(10, "replace-text requires --new <text> or --new-file <path> with this mode")
	}
	if o.regex && (o.appendMode || o.hasDeleteLines) {
		return nil, exitClassf(10, "--regex cannot be combined with --append or --delete-lines")
	}
	if o.hasInsertAfter {
		if o.insertAfter == "" {
			return nil, exitClassf(10, "--insert-after anchor cannot be empty")
		}
		if !o.regex && isAllASCIIDigits(o.insertAfter) {
			if ln, err := strconv.Atoi(o.insertAfter); err != nil || ln < 1 {
				return nil, exitClassf(10, "--insert-after line number must be >= 1, got %q", o.insertAfter)
			}
		}
	}
	if o.hasInsertBefore {
		if o.insertBefore == "" {
			return nil, exitClassf(10, "--insert-before anchor cannot be empty")
		}
		if !o.regex && isAllASCIIDigits(o.insertBefore) {
			if ln, err := strconv.Atoi(o.insertBefore); err != nil || ln < 1 {
				return nil, exitClassf(10, "--insert-before line number must be >= 1, got %q", o.insertBefore)
			}
		}
	}
	if o.literalNewlines && (o.planSource != "" || o.hasDeleteLines) {
		return nil, exitClassf(10, "--literal-newlines cannot be combined with --plan or --delete-lines")
	}
	if o.literalNewlines && o.lineEndings != "" {
		return nil, exitClassf(10, "--literal-newlines keeps the line endings as given and cannot be combined with --line-endings")
	}
	if o.hasDeleteLines {
		if _, err := parseLineRange(o.deleteLines); err != nil {
			return nil, err
		}
	}
	return o, nil
}

func resolvePairTextField(idx int, label string, inline *string, file string, baseDir, encoding string) (string, bool, error) {
	switch {
	case inline != nil && file != "":
		return "", false, exitClassf(10, "pairs[%d]: specify either %q or \"%sFile\", not both", idx, label, label)
	case inline != nil:
		return *inline, true, nil
	case file != "":
		p := file
		if !filepath.IsAbs(p) {
			p = filepath.Join(baseDir, p)
		}
		s, err := decodeInputTextFile(p, encoding)
		if err != nil {
			return "", false, err
		}
		return s, true, nil
	default:
		return "", false, nil
	}
}

// decodeOptionTextFile names the option that asked for the file, so a value meant as inline text
// (--old TARGET) is not read as an unexplained missing target (FILEDO-0569).
func decodeOptionTextFile(option, path, encoding string) (string, error) {
	text, err := decodeInputTextFile(path, encoding)
	if err != nil {
		return "", fmt.Errorf("%s: %w", option, err)
	}
	return text, nil
}

func loadReplacePairs(o *replaceTextOpts) ([]textPairSpec, error) {
	if o.noEdits {
		return nil, nil
	}
	pairs, err := readReplacePairs(o)
	if err != nil || !o.literalNewlines {
		return pairs, err
	}
	for i := range pairs {
		switch pairs[i].Mode {
		case textModeRegex:
			// Captured groups lose their line endings in regex matching.
			return nil, exitClassf(10, "--literal-newlines cannot be used with a regex replacement")
		case textModeDeleteLines:
			return nil, exitClassf(10, "--literal-newlines cannot be used with delete-lines")
		}
		pairs[i].LiteralNewlines = true
	}
	return pairs, nil
}

func resolveOptionOldText(o *replaceTextOpts) (string, error) {
	if o.hasOldText {
		return o.oldText, nil
	}
	return decodeOptionTextFile("--old-file", o.oldFile, o.encoding)
}

func resolveOptionNewText(o *replaceTextOpts) (string, error) {
	if o.hasNewText {
		return o.newText, nil
	}
	return decodeOptionTextFile("--new-file", o.newFile, o.encoding)
}

func hasAnyInlinePairKey(obj map[string]json.RawMessage) bool {
	for _, k := range []string{"mode", "old", "new", "oldFile", "newFile", "line", "lines", "from", "to"} {
		if _, ok := obj[k]; ok {
			return true
		}
	}
	return false
}

func readReplacePairs(o *replaceTextOpts) ([]textPairSpec, error) {
	if o.pairsFile == "" {
		switch {
		case o.hasInsertAfter || o.hasInsertBefore:
			mode := textModeInsertAfter
			anchor := o.insertAfter
			if o.hasInsertBefore {
				mode = textModeInsertBefore
				anchor = o.insertBefore
			}
			newText, err := resolveOptionNewText(o)
			if err != nil {
				return nil, err
			}
			if newText == "" {
				if o.hasNewText {
					return nil, exitClassf(10, "--new text is empty; inserted text must not be empty")
				}
				return nil, exitClassf(10, "--new-file %q is empty; inserted text must not be empty", o.newFile)
			}
			spec := textPairSpec{Mode: mode, New: newText, Expect: o.expect}
			if o.regex {
				re, rerr := compileDotNetRegex(anchor)
				if rerr != nil {
					return nil, rerr
				}
				spec.AnchorRegex = re
			} else if isAllASCIIDigits(anchor) {
				ln, _ := strconv.Atoi(anchor)
				spec.AnchorLine = ln
			} else {
				spec.Old = anchor
			}
			return []textPairSpec{spec}, nil

		case o.appendMode:
			newText, err := resolveOptionNewText(o)
			if err != nil {
				return nil, err
			}
			if newText == "" {
				if o.hasNewText {
					return nil, exitClassf(10, "--new text is empty; appended text must not be empty")
				}
				return nil, exitClassf(10, "--new-file %q is empty; appended text must not be empty", o.newFile)
			}
			return []textPairSpec{{
				Mode:   textModeAppend,
				New:    newText,
				Expect: o.expect,
			}}, nil

		case o.hasDeleteLines:
			rng, err := parseLineRange(o.deleteLines)
			if err != nil {
				return nil, err
			}
			return []textPairSpec{{
				Mode:        textModeDeleteLines,
				DeleteRange: rng,
				Expect:      o.expect,
			}}, nil

		default:
			oldText, err := resolveOptionOldText(o)
			if err != nil {
				return nil, err
			}
			if oldText == "" {
				if o.hasOldText {
					return nil, exitClassf(10, "--old text must not be empty")
				}
				return nil, exitClassf(10, "--old-file %q is empty; old text must not be empty", o.oldFile)
			}
			newText, err := resolveOptionNewText(o)
			if err != nil {
				return nil, err
			}
			spec := textPairSpec{
				Mode:   textModeLiteral,
				Old:    oldText,
				New:    newText,
				Expect: o.expect,
			}
			if o.regex {
				re, rerr := compileDotNetRegex(oldText)
				if rerr != nil {
					return nil, rerr
				}
				spec.Mode = textModeRegex
				spec.Compiled = re
			}
			return []textPairSpec{spec}, nil
		}
	}

	pAbs, err := fsx.Abs(o.pairsFile)
	if err != nil {
		pAbs = o.pairsFile
	}
	var (
		rawPairs []rawTextPairJSON
		baseDir  string
	)
	info, statErr := os.Lstat(pAbs)
	if statErr == nil {
		if info.IsDir() {
			return nil, exitClassf(10, "pairs path %q is a folder, expected a JSON file", o.pairsFile)
		}
		if info.Size() > maxTextReplaceFileBytes {
			return nil, exitClassf(10, "pairs file %q is too large", o.pairsFile)
		}
		raw, rerr := os.ReadFile(pAbs)
		if rerr != nil {
			return nil, rerr
		}
		// Strip UTF-8 BOM if present on pairs JSON.
		raw = bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})

		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) == 0 {
			return nil, exitClassf(10, "pairs file %q is empty", o.pairsFile)
		}
		if trimmed[0] == '[' {
			if err := json.Unmarshal(trimmed, &rawPairs); err != nil {
				return nil, exitClassf(10, "pairs file %q is not valid JSON array: %v", o.pairsFile, err)
			}
		} else if trimmed[0] == '{' {
			var wrap rawTextPairsWrapper
			if err := json.Unmarshal(trimmed, &wrap); err != nil {
				return nil, exitClassf(10, "pairs file %q is not valid JSON object: %v", o.pairsFile, err)
			}
			rawPairs = wrap.Pairs
		} else {
			return nil, exitClassf(10, "pairs file %q must be a JSON array or {\"pairs\":[...]}", o.pairsFile)
		}

		if len(rawPairs) == 0 {
			return nil, exitClassf(10, "pairs file %q contains no replacement pairs", o.pairsFile)
		}
		baseDir = filepath.Dir(pAbs)
	} else {
		trimmedVal := strings.TrimSpace(strings.TrimPrefix(o.pairsFile, "\xef\xbb\xbf"))
		if len(trimmedVal) == 0 || (trimmedVal[0] != '[' && trimmedVal[0] != '{') {
			return nil, preRunError(fmt.Errorf("cannot read pairs file %q (neither an existing file nor inline JSON starting with '[' or '{'): %w", o.pairsFile, statErr))
		}
		if int64(len(o.pairsFile)) > maxTextReplaceFileBytes {
			return nil, exitClassf(10, "inline --pairs JSON is too large")
		}
		if trimmedVal[0] == '[' {
			if err := json.Unmarshal([]byte(trimmedVal), &rawPairs); err != nil {
				return nil, exitClassf(10, "--pairs %q is neither an existing file nor valid inline JSON pairs array: %v", o.pairsFile, err)
			}
		} else {
			var obj map[string]json.RawMessage
			if err := json.Unmarshal([]byte(trimmedVal), &obj); err != nil {
				return nil, exitClassf(10, "--pairs %q is neither an existing file nor valid inline JSON pairs object: %v", o.pairsFile, err)
			}
			if _, hasPairs := obj["pairs"]; hasPairs {
				var wrap rawTextPairsWrapper
				if err := json.Unmarshal([]byte(trimmedVal), &wrap); err != nil {
					return nil, exitClassf(10, "--pairs %q is neither an existing file nor valid inline JSON pairs object: %v", o.pairsFile, err)
				}
				rawPairs = wrap.Pairs
			} else if hasAnyInlinePairKey(obj) {
				var single rawTextPairJSON
				if err := json.Unmarshal([]byte(trimmedVal), &single); err != nil {
					return nil, exitClassf(10, "--pairs %q is neither an existing file nor valid inline JSON pair object: %v", o.pairsFile, err)
				}
				rawPairs = []rawTextPairJSON{single}
			} else {
				return nil, exitClassf(10, "--pairs %q is neither an existing file nor valid inline JSON pairs (expected JSON array, {\"pairs\":[...]}, or {\"old\":...,\"new\":...})", o.pairsFile)
			}
		}
		if len(rawPairs) == 0 {
			return nil, exitClassf(10, "inline --pairs contains no replacement pairs")
		}
		baseDir, _ = os.Getwd()
		if baseDir == "" {
			baseDir = "."
		}
	}

	out := make([]textPairSpec, 0, len(rawPairs))
	for idx, rp := range rawPairs {
		var mode textPairMode
		switch strings.ToLower(strings.TrimSpace(rp.Mode)) {
		case "":
			if rp.Regex || o.regex {
				mode = textModeRegex
			} else {
				mode = textModeLiteral
			}
		case "literal", "exact":
			if rp.Regex {
				return nil, exitClassf(10, "pairs[%d]: mode %q cannot be combined with regex=true", idx, rp.Mode)
			}
			mode = textModeLiteral
		case "regex", "pattern":
			mode = textModeRegex
		case "insert-after":
			mode = textModeInsertAfter
		case "insert-before":
			mode = textModeInsertBefore
		case "append":
			mode = textModeAppend
		case "delete-lines":
			mode = textModeDeleteLines
		default:
			return nil, exitClassf(10, "pairs[%d]: unknown mode %q (use literal, regex, insert-after, insert-before, append, or delete-lines)", idx, rp.Mode)
		}

		expRule, err := parseJSONExpect(rp.Expect, o.expect)
		if err != nil {
			return nil, err
		}

		oldStr, hasOld, err := resolvePairTextField(idx, "old", rp.Old, rp.OldFile, baseDir, o.encoding)
		if err != nil {
			return nil, err
		}
		newStr, hasNew, err := resolvePairTextField(idx, "new", rp.New, rp.NewFile, baseDir, o.encoding)
		if err != nil {
			return nil, err
		}

		spec := textPairSpec{Mode: mode, Old: oldStr, New: newStr, Expect: expRule}
		switch mode {
		case textModeLiteral, textModeRegex:
			if rp.Line != nil || rp.Lines != "" || rp.From != nil || rp.To != nil {
				return nil, exitClassf(10, "pairs[%d]: line/lines/from/to are only valid for line operations", idx)
			}
			if !hasOld {
				return nil, exitClassf(10, "pairs[%d]: missing \"old\" or \"oldFile\"", idx)
			}
			if oldStr == "" {
				return nil, exitClassf(10, "pairs[%d]: old text must not be empty", idx)
			}
			if !hasNew {
				return nil, exitClassf(10, "pairs[%d]: missing \"new\" or \"newFile\"", idx)
			}
			if mode == textModeRegex {
				re, rerr := compileDotNetRegex(oldStr)
				if rerr != nil {
					return nil, exitClassf(10, "pairs[%d]: %v", idx, rerr)
				}
				spec.Compiled = re
			}

		case textModeInsertAfter, textModeInsertBefore:
			if rp.Lines != "" || rp.From != nil || rp.To != nil {
				return nil, exitClassf(10, "pairs[%d]: lines/from/to are only valid for delete-lines", idx)
			}
			if !hasNew {
				return nil, exitClassf(10, "pairs[%d]: missing \"new\" or \"newFile\"", idx)
			}
			if newStr == "" {
				return nil, exitClassf(10, "pairs[%d]: inserted text must not be empty", idx)
			}
			if rp.Line != nil {
				if hasOld || rp.Regex {
					return nil, exitClassf(10, "pairs[%d]: cannot combine \"line\" with \"old\"/\"oldFile\" or \"regex\"", idx)
				}
				if *rp.Line < 1 {
					return nil, exitClassf(10, "pairs[%d]: line must be >= 1, got %d", idx, *rp.Line)
				}
				spec.AnchorLine = *rp.Line
			} else {
				if !hasOld {
					return nil, exitClassf(10, "pairs[%d]: %s requires \"line\", \"old\", or \"oldFile\"", idx, mode)
				}
				if oldStr == "" {
					return nil, exitClassf(10, "pairs[%d]: anchor text must not be empty", idx)
				}
				if rp.Regex || o.regex {
					re, rerr := compileDotNetRegex(oldStr)
					if rerr != nil {
						return nil, exitClassf(10, "pairs[%d]: %v", idx, rerr)
					}
					spec.AnchorRegex = re
				}
			}

		case textModeAppend:
			if hasOld || rp.Line != nil || rp.Lines != "" || rp.From != nil || rp.To != nil || rp.Regex {
				return nil, exitClassf(10, "pairs[%d]: append accepts only \"new\" or \"newFile\"", idx)
			}
			if !hasNew {
				return nil, exitClassf(10, "pairs[%d]: missing \"new\" or \"newFile\"", idx)
			}
			if newStr == "" {
				return nil, exitClassf(10, "pairs[%d]: appended text must not be empty", idx)
			}

		case textModeDeleteLines:
			if hasOld || hasNew || rp.Line != nil || rp.Regex {
				return nil, exitClassf(10, "pairs[%d]: delete-lines does not accept old/new/line/regex", idx)
			}
			switch {
			case rp.Lines != "" && (rp.From != nil || rp.To != nil):
				return nil, exitClassf(10, "pairs[%d]: specify either \"lines\" or \"from\"/\"to\", not both", idx)
			case rp.Lines != "":
				rng, rerr := parseLineRange(rp.Lines)
				if rerr != nil {
					return nil, exitClassf(10, "pairs[%d]: %v", idx, rerr)
				}
				spec.DeleteRange = rng
			case rp.From != nil:
				from := *rp.From
				to := from
				if rp.To != nil {
					to = *rp.To
				}
				if from < 1 || to < from {
					return nil, exitClassf(10, "pairs[%d]: invalid line range %d-%d", idx, from, to)
				}
				spec.DeleteRange = lineRangeSpec{From: from, To: to}
			default:
				return nil, exitClassf(10, "pairs[%d]: delete-lines requires \"lines\" or \"from\"/\"to\"", idx)
			}
		}

		out = append(out, spec)
	}
	return out, nil
}

func validateReplaceTextPath(protection *wipeProtection, trimmed string) error {
	info, serr := os.Lstat(trimmed)
	if serr != nil {
		return preRunError(fmt.Errorf("target %q is not accessible: %w", trimmed, serr))
	}
	if isInspectReparseLink(trimmed, info) {
		return &jsonRefusalError{
			code:   12,
			reason: reasonProtectedTarget,
			err:    fmt.Errorf("refusing reparse point %q (junction/symlink/mount point)", trimmed),
		}
	}
	if err := protection.checkUndoProtectedPath(trimmed); err != nil {
		return err
	}
	if info.IsDir() {
		return exitClassf(10, "target %q is a folder; replace-text operates on files", trimmed)
	}
	if !info.Mode().IsRegular() {
		return exitClassf(10, "target %q is not a regular file", trimmed)
	}
	if info.Mode().Perm()&0o200 == 0 {
		return exitClassf(12, "target %q is read-only", trimmed)
	}
	if info.Size() > maxTextReplaceFileBytes {
		return exitClassf(10, "target %q is too large (%s > 64 MiB)", trimmed, formatBytesInt64(info.Size()))
	}
	return nil
}

// replaceTextBeforeCommitCheck is a test seam run immediately before the
// pre-commit change check to simulate an external concurrent modification.
var replaceTextBeforeCommitCheck func(path string)

func validateReplaceTextPaths(paths []string) error {
	var protection wipeProtection // read once for all of them
	for _, p := range paths {
		if verr := validateReplaceTextPath(&protection, p); verr != nil {
			return verr
		}
	}
	return nil
}

func resolveReplaceTextTargets(rawTargets []string) ([]string, error) {
	var paths []string
	seen := make(map[string]struct{})

	for _, raw := range rawTargets {
		norm, err := normalizeInspectTarget(raw)
		if err != nil {
			return nil, err
		}
		var matched []string
		if fsx.HasMask(norm) {
			globbed, gerr := fsx.Glob(norm)
			if gerr != nil {
				return nil, exitClassf(10, "invalid pattern %q: %v", raw, gerr)
			}
			if len(globbed) == 0 {
				return nil, exitClassf(11, "no files matched pattern %q", raw)
			}
			sort.Strings(globbed)
			matched = globbed
		} else {
			matched = []string{norm}
		}

		for _, m := range matched {
			abs, aerr := fsx.Abs(m)
			if aerr != nil {
				abs = m
			}
			trimmed := trimTrailingSeparators(filepath.Clean(abs))

			key := editTurnKey(trimmed)
			if _, dup := seen[key]; dup {
				continue
			}
			seen[key] = struct{}{}
			paths = append(paths, trimmed)
		}
	}
	return paths, nil
}

func expandReplaceTextTargets(rawTargets []string) ([]string, error) {
	paths, err := resolveReplaceTextTargets(rawTargets)
	if err != nil {
		return nil, err
	}
	if verr := validateReplaceTextPaths(paths); verr != nil {
		return nil, verr
	}
	return paths, nil
}

func lineEndingsRefusal(path string, pairIdx int, err error) *textReplaceRefusal {
	return &textReplaceRefusal{
		Path:   path,
		Reason: reasonLineEndingsRefused,
		Detail: fmt.Sprintf("pair %d: %v", pairIdx+1, err),
	}
}

func handleReplaceTextCommand(args []string, hl *HistoryLogger) error {
	opts, err := parseReplaceTextArgs(args)
	targetSummary := ""
	if opts != nil {
		targetSummary = summarizeTargetList(opts.targets)
	}
	hl.SetCommand("replace-text", targetSummary, "replace-text")
	beginRun(runActs, "replace-text", targetSummary, append([]string{"replace-text"}, args...))
	if perr := refusePlanOutUnsupported("replace-text"); perr != nil {
		return perr
	}
	if err != nil {
		return err
	}
	if isDryRun() {
		opts.dryRun = true
	}
	op := "replace-text"
	if opts.dryRun {
		op = "replace-text-dry-run"
	}
	restoreModes, rmErr := applyPendingRunModes(op)
	if rmErr != nil {
		return rmErr
	}
	defer restoreModes()
	if opts.noUndo {
		if aerr := refuseAtomicWithPermanent("replace-text"); aerr != nil {
			return aerr
		}
	} else if envNoRecycle() {
		opts.noUndo = true
	}

	var targetPaths []string
	if opts.planSource != "" {
		targetPaths, opts.planEdits, err = parseEditPlan(opts)
		if err == nil {
			targetSummary = summarizeTargetList(targetPaths)
			// The caller sent the texts; the answer does not echo them.
			opts.summary = true
		}
	} else {
		targetPaths, err = resolveReplaceTextTargets(opts.targets)
	}
	if err != nil {
		return err
	}
	if !opts.dryRun {
		releaseTurns, lerr := acquireEditTurns(inspectContext(), targetPaths)
		if lerr != nil {
			return lerr
		}
		defer releaseTurns()
	}
	if verr := validateReplaceTextPaths(targetPaths); verr != nil {
		return verr
	}
	return runReplaceTextWithTargets(opts, targetPaths, targetSummary, false)
}

type textReplacePhase1Outcome struct {
	plan            *textReplaceFilePlan
	refusal         *textReplaceRefusal
	mismatches      []textReplaceMismatch
	mismatchDetails []string
	fatalErr        error
}

// planReplaceTextFile validates raw bytes and computes the replacement plan for
// one file in memory without touching disk. Shared by handleReplaceTextCommand
// and sessionReplaceText so both apply identical encoding, line-ending, shrink,
// empty, and match-count rules.
func planReplaceTextFile(p string, info os.FileInfo, raw []byte, opts *replaceTextOpts, filePairs []textPairSpec, editWord string) (out textReplacePhase1Outcome) {
	if bin, reason := detectBinaryReason(p, nil, raw); bin {
		msg := fmt.Sprintf("refused binary/non-text file (%s)", reason)
		out.refusal = &textReplaceRefusal{Path: p, Reason: reasonBinaryFile, Detail: msg}
		return out
	}

	analysis, origText, derr := analyzeTextBytes(p, raw, opts.encoding)
	if derr != nil {
		out.refusal = &textReplaceRefusal{Path: p, Reason: reasonEncodingRefused, Detail: derr.Error()}
		return out
	}
	if analysis.Encoding.Name == "utf-32le" || analysis.Encoding.Name == "utf-32be" ||
		analysis.Encoding.Name == "invalid-utf-8" ||
		analysis.Broken.LoneSurrogateCnt > 0 || analysis.Broken.OddUTF16Bytes {
		detail := fmt.Sprintf("unsupported or invalid encoding %s", analysis.Encoding.Name)
		if analysis.Broken.Total() > 0 {
			detail += ": " + analysis.Broken.Describe()
		}
		out.refusal = &textReplaceRefusal{Path: p, Reason: reasonEncodingRefused, Detail: detail}
		return out
	}

	domEOL := dominantEOL(analysis.CRLFCount, analysis.LFCount, analysis.CRCount)
	curText := origText
	totalReplacements := 0
	fileRefused := false
	var alreadyThere []int

	recordPairMismatch := func(pairIdx int, expected textExpectRule, lines []int) {
		note := carriageReturnNote(filePairs[pairIdx])
		out.mismatches = append(out.mismatches, textReplaceMismatch{
			Path:     p,
			Pair:     pairIdx + 1,
			Expected: expected.Describe(),
			Found:    len(lines),
			Lines:    lines,
			Note:     note,
		})
		var detail string
		if len(lines) > 0 {
			detail = fmt.Sprintf("%s %d: expected %s occurrence(s), found %d (lines %s)",
				editWord, pairIdx+1, expected.Describe(), len(lines), formatIntSlice(lines))
		} else {
			detail = fmt.Sprintf("%s %d: expected %s occurrence(s), found 0 (no match)",
				editWord, pairIdx+1, expected.Describe())
		}
		if note != "" {
			detail += "; " + note
		}
		out.mismatchDetails = append(out.mismatchDetails, detail)
		fileRefused = true
	}

	for pairIdx, pair := range filePairs {
		switch pair.Mode {
		case textModeLiteral, "":
			matches := findExactMatches(curText, pair.Old)
			if opts.planEdits != nil && editAlreadyThere(curText, pair, matches) {
				alreadyThere = append(alreadyThere, pairIdx+1)
				continue
			}
			if !pair.Expect.Matches(len(matches)) {
				lines := make([]int, 0, len(matches))
				for _, m := range matches {
					lines = append(lines, m.Line)
				}
				recordPairMismatch(pairIdx, pair.Expect, lines)
				if opts.planEdits != nil && len(lines) == 0 {
					out.mismatches[len(out.mismatches)-1].Closest = nearestPlace(curText, pair.Old)
				}
				continue
			}
			var nextText string
			var aerr error
			if pair.LiteralNewlines {
				nextText = spliceTextMatches(curText, matches, pair.New)
			} else {
				nextText, aerr = applyTextReplacement(curText, matches, pair.Old, pair.New, domEOL)
			}
			if aerr != nil {
				out.refusal = lineEndingsRefusal(p, pairIdx, aerr)
				fileRefused = true
				break
			}
			curText = nextText
			totalReplacements += len(matches)

		case textModeRegex:
			matches, runes, merr := findRegexMatches(pair.Compiled, curText)
			if merr != nil {
				out.refusal = &textReplaceRefusal{
					Path:   p,
					Reason: reasonTimeout,
					Detail: fmt.Sprintf("pair %d: regex match failed: %v", pairIdx+1, merr),
				}
				fileRefused = true
				break
			}
			if !pair.Expect.Matches(len(matches)) {
				lines := make([]int, 0, len(matches))
				for _, m := range matches {
					lines = append(lines, m.Line)
				}
				recordPairMismatch(pairIdx, pair.Expect, lines)
				continue
			}
			nextText, aerr := applyRegexReplacement(curText, matches, runes, pair.New, domEOL)
			if aerr != nil {
				out.refusal = lineEndingsRefusal(p, pairIdx, aerr)
				fileRefused = true
				break
			}
			curText = nextText
			totalReplacements += len(matches)

		case textModeInsertAfter, textModeInsertBefore:
			nextText, cnt, foundLines, outOfRange, ierr := applyLineInsert(curText, pair, domEOL)
			if ierr != nil {
				out.refusal = &textReplaceRefusal{
					Path:   p,
					Reason: reasonTimeout,
					Detail: fmt.Sprintf("pair %d: regex anchor failed: %v", pairIdx+1, ierr),
				}
				fileRefused = true
				break
			}
			if outOfRange != "" {
				out.refusal = &textReplaceRefusal{
					Path:   p,
					Reason: reasonCountMismatch,
					Detail: fmt.Sprintf("pair %d: %s", pairIdx+1, outOfRange),
				}
				fileRefused = true
				break
			}
			if pair.AnchorLine == 0 && !pair.Expect.Matches(len(foundLines)) {
				recordPairMismatch(pairIdx, pair.Expect, foundLines)
				continue
			}
			curText = nextText
			totalReplacements += cnt

		case textModeAppend:
			var nextText string
			var cnt int
			if pair.LiteralNewlines {
				nextText, cnt = curText+pair.New, 1
			} else {
				nextText, cnt = applyLineAppend(curText, pair.New, domEOL)
			}
			curText = nextText
			totalReplacements += cnt

		case textModeDeleteLines:
			nextText, deleted, outOfRange := applyLineDelete(curText, pair.DeleteRange)
			if outOfRange != "" {
				out.refusal = &textReplaceRefusal{
					Path:   p,
					Reason: reasonCountMismatch,
					Detail: fmt.Sprintf("pair %d: %s", pairIdx+1, outOfRange),
				}
				fileRefused = true
				break
			}
			curText = nextText
			totalReplacements += deleted
		}
		if fileRefused && out.refusal != nil {
			break
		}
	}
	if fileRefused {
		return out
	}

	edited := curText
	curText, eolChanged := unifyLineEndings(curText, chosenLineEnding(opts.lineEndings, domEOL))

	if origText != "" && curText == "" && !opts.allowEmpty {
		detail := "replacement would empty the file (pass --allow-empty to permit)"
		out.refusal = &textReplaceRefusal{Path: p, Reason: reasonEmptyResultRefused, Detail: detail}
		return out
	}

	encoded, eerr := encodeTextBytes(curText, analysis.Encoding)
	if eerr != nil {
		out.refusal = &textReplaceRefusal{Path: p, Reason: reasonEncodingRefused, Detail: eerr.Error()}
		return out
	}

	if len(raw) >= 32 && len(encoded) > 0 && !opts.allowShrink {
		if (int64(len(raw))-int64(len(encoded)))*100 > int64(len(raw))*int64(opts.maxShrink) {
			dropPct := (int64(len(raw)) - int64(len(encoded))) * 100 / int64(len(raw))
			detail := fmt.Sprintf("result shrunk by %d%% (%d -> %d bytes, limit %d%%; pass --allow-shrink to permit)",
				dropPct, len(raw), len(encoded), opts.maxShrink)
			out.refusal = &textReplaceRefusal{Path: p, Reason: reasonShrinkRefused, Detail: detail}
			return out
		}
	}

	sum := sha256.Sum256(encoded)
	// The preview compares line texts; endings are counted in eolChanged.
	hunks, trunc := buildLineDiffPreview(origText, edited, 20)
	volRoot, _ := volumeRootForUndoPath(p)

	out.plan = &textReplaceFilePlan{
		path:         p,
		volRoot:      volRoot,
		origSize:     info.Size(),
		origMtime:    fsx.ModTimeOf(info),
		origMode:     uint32(info.Mode().Perm()),
		origBytes:    raw,
		newBytes:     encoded,
		newSha256:    hex.EncodeToString(sum[:]),
		encoding:     analysis.Encoding,
		lineEndings:  analysis.LineEndings,
		trailing:     analysis.TrailingNewline,
		replacements: totalReplacements,
		changed:      !bytes.Equal(raw, encoded),
		hunks:        hunks,
		previewTrunc: trunc,
		alreadyThere: alreadyThere,
		eolChanged:   eolChanged,
	}
	return out
}

func runReplaceTextWithTargets(opts *replaceTextOpts, targetPaths []string, targetSummary string, skipGuardrails bool) error {
	ctx := inspectContext()
	var pairs []textPairSpec
	var err error
	editWord := "pair"
	if opts.planEdits != nil {
		editWord = "edit"
	} else if pairs, err = loadReplacePairs(opts); err != nil {
		return err
	}
	if !skipGuardrails {
		if scope := activeGuardrails().scope(); scope.MaxFiles > 0 || scope.MaxBytes > 0 {
			var totalBytes int64
			if scope.MaxBytes > 0 {
				for _, p := range targetPaths {
					info, serr := os.Lstat(p)
					if serr != nil {
						return preRunError(fmt.Errorf("cannot inspect %q: %w", p, serr))
					}
					totalBytes += info.Size()
				}
			}
			if gerr := refuseGuardrailPreflight("replace-text", int64(len(targetPaths)), totalBytes, scope); gerr != nil {
				return gerr
			}
		}
	}

	// Phase 1: Validate & plan every target in memory; zero disk writes.
	outcomes := make([]textReplacePhase1Outcome, len(targetPaths))
	readWorkers := workersForPaths(WorkloadCPURead, targetPaths...)
	memSem := newByteSemaphore(scaledByteLimit(128<<20, 512<<20, 32<<20))
	var anyFatal atomic.Bool
	phase1Stop := func() bool { return runStopRequested() || anyFatal.Load() }

	parallelForEach(readWorkers, targetPaths, phase1Stop, func(idx int, p string) {
		info, serr := os.Lstat(p)
		if serr != nil {
			outcomes[idx].fatalErr = preRunError(fmt.Errorf("cannot stat %q: %w", p, serr))
			anyFatal.Store(true)
			memSem.cancel()
			return
		}
		budget := info.Size()
		if !memSem.acquire(budget, phase1Stop) {
			return
		}
		defer memSem.release(budget)

		raw, rerr := readFileWithLockRetry(ctx, p)
		if rerr != nil {
			outcomes[idx].fatalErr = rerr
			anyFatal.Store(true)
			memSem.cancel()
			return
		}
		filePairs := pairs
		if opts.planEdits != nil {
			filePairs = opts.planEdits[idx]
		}
		outcomes[idx] = planReplaceTextFile(p, info, raw, opts, filePairs, editWord)
	})

	if runStopRequested() {
		return errRunStopped
	}

	plans := make([]*textReplaceFilePlan, 0, len(targetPaths))
	var mismatches []textReplaceMismatch
	var refusals []textReplaceRefusal
	for i, p := range targetPaths {
		out := outcomes[i]
		if out.fatalErr != nil {
			return out.fatalErr
		}
		if out.refusal != nil {
			refusals = append(refusals, *out.refusal)
			runItem("refused", p, out.refusal.Detail)
			continue
		}
		if len(out.mismatches) > 0 {
			mismatches = append(mismatches, out.mismatches...)
			for _, detail := range out.mismatchDetails {
				runItem("refused", p, detail)
			}
			continue
		}
		if out.plan != nil {
			plans = append(plans, out.plan)
		}
	}

	if len(mismatches) > 0 || len(refusals) > 0 {
		runNumber("filesScanned", len(targetPaths))
		runNumber("filesChanged", 0)
		if len(mismatches) > 0 {
			runData("mismatches", mismatches)
		}
		if len(refusals) > 0 {
			runData("refusals", refusals)
		}
		fmt.Println("replace-text refused; no files were modified:")
		for _, mm := range mismatches {
			if len(mm.Lines) > 0 {
				fmt.Printf("  %s (%s %d): expected %s occurrence(s), found %d at line(s) %s\n",
					mm.Path, editWord, mm.Pair, mm.Expected, mm.Found, formatIntSlice(mm.Lines))
			} else {
				fmt.Printf("  %s (%s %d): expected %s occurrence(s), found 0 (no match)\n",
					mm.Path, editWord, mm.Pair, mm.Expected)
			}
			if mm.Note != "" {
				fmt.Printf("    %s\n", mm.Note)
			}
			if mm.Closest != nil {
				printNearPlace(mm.Closest)
			}
		}
		for _, rf := range refusals {
			fmt.Printf("  %s: %s\n", rf.Path, rf.Detail)
		}

		if len(mismatches) > 0 {
			first := mismatches[0]
			note := ""
			if first.Note != "" {
				note = "; " + first.Note
			}
			if len(first.Lines) > 0 {
				return &jsonRefusalError{
					code:   10,
					reason: reasonCountMismatch,
					err: fmt.Errorf("match count mismatch in %s (%s %d): expected %s, found %d at line(s) %s; no files modified%s",
						first.Path, editWord, first.Pair, first.Expected, first.Found, formatIntSlice(first.Lines), note),
				}
			}
			closest := ""
			if first.Closest != nil {
				closest = fmt.Sprintf("; closest place: line %d", first.Closest.Line)
			}
			return &jsonRefusalError{
				code:   10,
				reason: reasonCountMismatch,
				err: fmt.Errorf("match count mismatch in %s (%s %d): expected %s, found 0 (no match); no files modified%s%s",
					first.Path, editWord, first.Pair, first.Expected, closest, note),
			}
		}
		firstRef := refusals[0]
		return &jsonRefusalError{
			code:   10,
			reason: firstRef.Reason,
			err:    fmt.Errorf("%s: %s; no files modified", firstRef.Path, firstRef.Detail),
		}
	}

	// Build summary metrics and file reports.
	changedCount := 0
	unchangedCount := 0
	totalReplacements := 0
	totalEOLChanged := 0
	alreadyThereCount := 0
	reports := make([]textReplaceFileReport, 0, len(plans))
	for _, pl := range plans {
		if pl.changed {
			changedCount++
		} else {
			unchangedCount++
		}
		totalReplacements += pl.replacements
		totalEOLChanged += pl.eolChanged
		alreadyThereCount += len(pl.alreadyThere)
		reports = append(reports, textReplaceFileReport{
			Path:            pl.path,
			Encoding:        pl.encoding,
			LineEndings:     pl.lineEndings,
			TrailingNewline: pl.trailing,
			Changed:         pl.changed,
			Replacements:    pl.replacements,
			OrigBytes:       int64(len(pl.origBytes)),
			NewBytes:        int64(len(pl.newBytes)),
			Hunks:           pl.hunks,
			PreviewTrunc:    pl.previewTrunc,
			AlreadyThere:    pl.alreadyThere,

			LineEndingsChanged: pl.eolChanged,
		})
	}
	if opts.lineEndings != "" {
		runNumber("lineEndingsChanged", totalEOLChanged)
		fmt.Printf("Line endings (%s): %d to change.\n", opts.lineEndings, totalEOLChanged)
	}
	if opts.planEdits != nil {
		runNumber("alreadyThere", alreadyThereCount)
		for _, r := range reports {
			if len(r.AlreadyThere) > 0 {
				fmt.Printf("%s: edit(s) %s already there\n", r.Path, formatIntSlice(r.AlreadyThere))
			}
		}
	}

	// Phase 2: Dry run prints diff hunks and writes nothing.
	if opts.dryRun {
		runNumber("filesScanned", len(plans))
		runNumber("filesChanged", changedCount)
		runNumber("unchangedFiles", unchangedCount)
		runNumber("replacements", totalReplacements)
		runData("dryRun", true)
		runData("undoable", false)
		runData("files", summaryReports(reports, opts.summary))

		fmt.Printf("Dry run: %d file(s) scanned, %d would change, %d replacement(s); nothing written.\n",
			len(plans), changedCount, totalReplacements)
		for _, r := range reports {
			fmt.Printf("\n%s (%s, eol=%s, replacements=%d):\n", r.Path, r.Encoding.Name, r.LineEndings, r.Replacements)
			if !r.Changed {
				fmt.Println("  (no byte change)")
				continue
			}
			if opts.summary {
				continue
			}
			for _, h := range r.Hunks {
				for idx, line := range h.BeforeLines {
					fmt.Printf("  - line %d: %s\n", h.BeforeStartLine+idx, line)
				}
				for idx, line := range h.AfterLines {
					fmt.Printf("  + line %d: %s\n", h.AfterStartLine+idx, line)
				}
			}
			if r.PreviewTrunc {
				fmt.Println("  .. preview truncated ..")
			}
		}
		return nil
	}

	// Collect changed plans for atomic stage & commit.
	changedPlans := make([]*textReplaceFilePlan, 0, changedCount)
	rbByVol := make(map[string]int64)
	var plannedBytes int64
	for _, pl := range plans {
		if !pl.changed {
			continue
		}
		changedPlans = append(changedPlans, pl)
		rbByVol[pl.volRoot] += pl.origSize
		plannedBytes += int64(len(pl.newBytes))
	}

	if len(changedPlans) == 0 {
		runNumber("filesScanned", len(plans))
		runNumber("filesChanged", 0)
		runNumber("unchangedFiles", unchangedCount)
		runNumber("replacements", totalReplacements)
		runData("dryRun", false)
		runData("undoable", false)
		runData("files", summaryReports(reports, opts.summary))
		fmt.Printf("Nothing changed (%d file(s) matched with identical resulting bytes).\n", len(plans))
		return nil
	}

	// Decide undo mode before Phase 3: the non-undo path commits via ReplaceOriginal
	// (ReplaceFileW), which natively preserves creation time, DACL, named streams,
	// and compression, so it does not need StandInFor ahead of it.
	useUndo := !opts.noUndo
	if useUndo {
		ok, _, perr := checkRecyclePreflight(rbByVol)
		if perr != nil || !ok {
			useUndo = false
		}
	}

	// The old files go to the Recycle Bin below; the shell loads meanwhile.
	if shell, ok := undoRecycle.(interface{ warmShell(string) func() }); ok && useUndo {
		defer shell.warmShell(changedPlans[0].path)()
	}

	// Phase 3: Stage & verify every partial file before touching any original.
	abortAllPartials := func() {
		for _, pl := range changedPlans {
			if pl.partial != nil {
				pl.partial.Abort()
				pl.partial = nil
			}
		}
	}

	writeWorkers := workersForPaths(WorkloadWriteModify, targetPaths...)
	stageErrs := make([]error, len(changedPlans))
	var stageFailed atomic.Bool
	stageStop := func() bool { return runStopRequested() || stageFailed.Load() }

	parallelForEach(writeWorkers, changedPlans, stageStop, func(idx int, pl *textReplaceFilePlan) {
		partial, serr := fsx.CreatePartialUnique(pl.path)
		if serr != nil {
			stageErrs[idx] = fmt.Errorf("cannot stage partial file for %q: %w", pl.path, serr)
			stageFailed.Store(true)
			return
		}
		if _, werr := writeAllBytes(partial, pl.newBytes); werr != nil {
			partial.Abort()
			stageErrs[idx] = fmt.Errorf("cannot write partial file for %q: %w", pl.path, werr)
			stageFailed.Store(true)
			return
		}
		if useUndo {
			if kerr := partial.StandInFor(pl.path); kerr != nil {
				partial.Abort()
				stageErrs[idx] = fmt.Errorf("cannot keep what belongs to %q: %w", pl.path, kerr)
				stageFailed.Store(true)
				return
			}
		}
		if isVerifiedMode() {
			if syerr := partial.SyncAndClose(time.Time{}); syerr != nil {
				partial.Abort()
				stageErrs[idx] = fmt.Errorf("cannot flush partial file for %q: %w", pl.path, syerr)
				stageFailed.Store(true)
				return
			}
			if verr := verifyWrittenFileHex(context.Background(), partial.PartialPath(), pl.newSha256, int64(len(pl.newBytes))); verr != nil {
				partial.Abort()
				stageErrs[idx] = verr
				stageFailed.Store(true)
				return
			}
		} else {
			if syerr := partial.Flush(); syerr != nil {
				partial.Abort()
				stageErrs[idx] = fmt.Errorf("cannot sync partial file for %q: %w", pl.path, syerr)
				stageFailed.Store(true)
				return
			}
			if _, skerr := partial.Seek(0, io.SeekStart); skerr != nil {
				partial.Abort()
				stageErrs[idx] = fmt.Errorf("cannot rewind partial file for %q: %w", pl.path, skerr)
				stageFailed.Store(true)
				return
			}
			h := sha256.New()
			readBack, rerr := io.Copy(h, partial)
			if rerr != nil || readBack != int64(len(pl.newBytes)) {
				partial.Abort()
				stageErrs[idx] = fmt.Errorf("staged verification failed for %q: read %d of %d bytes: %w", pl.path, readBack, len(pl.newBytes), rerr)
				stageFailed.Store(true)
				return
			}
			if gotHex := hex.EncodeToString(h.Sum(nil)); gotHex != pl.newSha256 {
				partial.Abort()
				stageErrs[idx] = fmt.Errorf("staged checksum mismatch for %q", pl.path)
				stageFailed.Store(true)
				return
			}
		}
		pl.partial = partial
	})

	if runStopRequested() {
		abortAllPartials()
		return errRunStopped
	}
	for _, serr := range stageErrs {
		if serr != nil {
			abortAllPartials()
			return serr
		}
	}

	// Confirm no target changed concurrently between Phase 1 and Phase 4.
	for _, pl := range changedPlans {
		if replaceTextBeforeCommitCheck != nil {
			replaceTextBeforeCommitCheck(pl.path)
		}
		curInfo, cerr := os.Lstat(pl.path)
		if cerr != nil {
			abortAllPartials()
			if errors.Is(cerr, os.ErrNotExist) {
				return &jsonRefusalError{
					code:   12,
					reason: reasonSourceChanged,
					err:    fmt.Errorf("target %q disappeared during preparation; aborted without modifying files", pl.path),
				}
			}
			return fmt.Errorf("target %q disappeared before commit: %w", pl.path, cerr)
		}
		if curInfo.Size() != pl.origSize || !fsx.ModTimeOf(curInfo).Equal(pl.origMtime) {
			abortAllPartials()
			return &jsonRefusalError{
				code:   12,
				reason: reasonSourceChanged,
				err:    fmt.Errorf("target %q changed on disk during preparation; aborted without modifying files", pl.path),
			}
		}
	}

	// Phase 4: Commit atomically (Recycle Bin + undo journal when available, else ReplaceOriginal with rollback).
	var runID int64
	storage := "none"
	if useUndo {
		storage = "recycle-bin"
		j, jerr := openUndoJournal(undoRunHeader{
			Operation:    "replace-text",
			Summary:      fmt.Sprintf("replace-text %s", targetSummary),
			Undoable:     true,
			Storage:      storage,
			PlannedFiles: int64(len(changedPlans)),
			PlannedBytes: plannedBytes,
		})
		if jerr != nil {
			abortAllPartials()
			return fmt.Errorf("cannot open undo journal: %w", jerr)
		}
		runID = j.runID

		type committedRecycle struct {
			plan *textReplaceFilePlan
			rec  recycleRecord
		}
		var committed []committedRecycle

		rollbackCommittedRecycle := func(curRec *recycleRecord, curPlan *textReplaceFilePlan) {
			var unreverted []atomicUnrevertedItem
			reverted := 0
			if curRec != nil && curPlan != nil && !fileExists(curPlan.path) {
				if rerr := undoRecycle.RestoreFile(*curRec, curPlan.path); rerr != nil {
					unreverted = append(unreverted, atomicUnrevertedItem{Path: curPlan.path, Status: "failed", Reason: rerr.Error()})
					if isAtomicMode() {
						runItem("rollback-failed", curPlan.path, rerr.Error())
					}
				} else {
					reverted++
				}
			}
			for k := len(committed) - 1; k >= 0; k-- {
				p := committed[k].plan.path
				if serr := swapRestoreFromRecycle(committed[k].rec, p); serr != nil {
					unreverted = append(unreverted, atomicUnrevertedItem{Path: p, Status: "failed", Reason: serr.Error()})
					if isAtomicMode() {
						runItem("rollback-failed", p, serr.Error())
					}
				} else {
					reverted++
				}
			}
			if isAtomicMode() {
				report := atomicRollbackReport{
					Enabled:         true,
					RolledBack:      reverted > 0 || len(unreverted) > 0,
					RollbackClean:   len(unreverted) == 0,
					RevertedItems:   reverted,
					UnrevertedCount: len(unreverted),
					Unreverted:      unreverted,
				}
				recordAtomicRollbackOutcome(report, 0, "none")
			}
		}

		var displacedBytes int64
		var binPlans []binPlan // of the wave
		for idx, pl := range changedPlans {
			seq := idx + 1
			if idx%recycleBatchWaveSize == 0 {
				// One flush holds the intents of a whole wave. An intent whose file
				// was not reached is no change: neither undo nor the next start acts on it.
				wave := changedPlans[idx:min(idx+recycleBatchWaveSize, len(changedPlans))]
				intents := make([]undoJournalLine, len(wave))
				binPlans = make([]binPlan, len(wave))
				for k, w := range wave {
					binPlans[k] = planBinItem(w.path)
					intents[k] = undoJournalLine{
						Seq:        seq + k,
						Op:         undoOpReplace,
						Phase:      undoPhaseIntent,
						Src:        w.path,
						Dst:        w.path,
						Size:       w.origSize,
						Mtime:      formatUndoTime(w.origMtime),
						Mode:       w.origMode,
						FileCount:  1,
						VolumeRoot: w.volRoot,
						NewSize:    int64(len(w.newBytes)),
						NewSha256:  w.newSha256,

						PlannedData: binPlans[k].data,
					}
				}
				if werr := j.recordEntries(intents); werr != nil {
					abortAllPartials()
					rollbackCommittedRecycle(nil, nil)
					_ = j.closeFinish("failed", 0, 0, displacedBytes)
					return werr
				}
			}

			rec, planned, rerr := recyclePlanned(ctx, pl.path, binPlans[idx%recycleBatchWaveSize])
			if rerr != nil {
				_ = j.recordEntry(undoJournalLine{Seq: seq, Op: undoOpReplace, Phase: undoPhaseAborted})
				abortAllPartials()
				rollbackCommittedRecycle(nil, nil)
				_ = j.closeFinish("failed", 0, 0, displacedBytes)
				return fmt.Errorf("cannot move %q to Recycle Bin: %w", pl.path, rerr)
			}
			// The way back to the old content is on disk before the new file
			// takes the place: in the intent, or with this line.
			record := j.recordEntries
			if planned {
				record = j.recordCompletions
			}
			_ = record([]undoJournalLine{{
				Seq:         seq,
				Op:          undoOpReplace,
				Phase:       undoPhaseRecycled,
				VolumeRoot:  rec.VolumeRoot,
				RecycleInfo: rec.InfoPath,
				RecycleData: rec.DataPath,
			}})
			displacedBytes += pl.origSize

			p := pl.partial
			pl.partial = nil
			if cerr := commitPartialPastOpenTarget(ctx, p, pl.path, time.Time{}, false, nil); cerr != nil {
				abortAllPartials()
				rollbackCommittedRecycle(&rec, pl)
				_ = j.closeFinish("failed", 0, 0, displacedBytes)
				return fmt.Errorf("cannot commit %q: %w", pl.path, cerr)
			}

			newInfo, nerr := os.Lstat(pl.path)
			var newMtime time.Time
			if nerr == nil {
				newMtime = newInfo.ModTime()
			}
			// Not flushed: with the new file in place the next start calls the
			// item done.
			_ = j.recordCompletions([]undoJournalLine{{
				Seq:       seq,
				Op:        undoOpReplace,
				Phase:     undoPhaseDone,
				NewSize:   int64(len(pl.newBytes)),
				NewMtime:  formatUndoTime(newMtime),
				NewSha256: pl.newSha256,
			}})
			committed = append(committed, committedRecycle{plan: pl, rec: rec})
		}
		_ = j.closeFinish("completed", int64(len(changedPlans)), plannedBytes, displacedBytes)
	} else {
		var committed []*textReplaceFilePlan
		rollbackInMemory := func() {
			var unreverted []atomicUnrevertedItem
			reverted := 0
			for k := len(committed) - 1; k >= 0; k-- {
				cp := committed[k]
				rp, rerr := fsx.CreatePartialUnique(cp.path)
				if rerr != nil {
					unreverted = append(unreverted, atomicUnrevertedItem{Path: cp.path, Status: "failed", Reason: rerr.Error()})
					if isAtomicMode() {
						runItem("rollback-failed", cp.path, rerr.Error())
					}
					continue
				}
				if _, werr := writeAllBytes(rp, cp.origBytes); werr != nil {
					rp.Abort()
					unreverted = append(unreverted, atomicUnrevertedItem{Path: cp.path, Status: "failed", Reason: werr.Error()})
					if isAtomicMode() {
						runItem("rollback-failed", cp.path, werr.Error())
					}
					continue
				}
				if serr := rp.ReplaceOriginal(cp.origMtime); serr != nil {
					rp.Abort()
					unreverted = append(unreverted, atomicUnrevertedItem{Path: cp.path, Status: "failed", Reason: serr.Error()})
					if isAtomicMode() {
						runItem("rollback-failed", cp.path, serr.Error())
					}
					continue
				}
				reverted++
			}
			if isAtomicMode() {
				report := atomicRollbackReport{
					Enabled:         true,
					RolledBack:      reverted > 0 || len(unreverted) > 0,
					RollbackClean:   len(unreverted) == 0,
					RevertedItems:   reverted,
					UnrevertedCount: len(unreverted),
					Unreverted:      unreverted,
				}
				recordAtomicRollbackOutcome(report, 0, "none")
			}
		}

		for _, pl := range changedPlans {
			p := pl.partial
			pl.partial = nil
			if rerr := replaceOriginalPastOpenTarget(ctx, p, pl.path, time.Time{}); rerr != nil {
				abortAllPartials()
				rollbackInMemory()
				return fmt.Errorf("cannot replace %q: %w", pl.path, rerr)
			}
			committed = append(committed, pl)
		}
	}

	runNumber("filesScanned", len(plans))
	runNumber("filesChanged", len(changedPlans))
	runNumber("unchangedFiles", unchangedCount)
	runNumber("replacements", totalReplacements)
	if useUndo {
		runNumber("runId", runID)
		runData("runId", runID)
	}
	runData("dryRun", false)
	runData("undoable", useUndo)
	runData("storage", storage)
	runData("files", summaryReports(reports, opts.summary))
	runUndo(useUndo, storage, runID)
	activityEvents := make([]servwire.FileActivityEvent, 0, len(changedPlans))
	for _, pl := range changedPlans {
		activityEvents = append(activityEvents, servwire.FileActivityEvent{
			Path:    pl.path,
			Action:  servwire.FileActivityActionReplace,
			Version: fileVersionFromSHA256Hex(pl.newSha256),
		})
	}
	recordFileActivityTouches(activityEvents)
	if isReceiptEnabled() {
		for _, pl := range changedPlans {
			recordReceiptFile("modified", "", pl.path, int64(len(pl.newBytes)), pl.newSha256, isVerifiedMode())
		}
	}
	recordAtomicSuccess()

	if useUndo {
		fmt.Printf("run %d: %d file(s) updated (%d replacement(s)), can be undone with: filedo undo %d\n",
			runID, len(changedPlans), totalReplacements, runID)
	} else {
		fmt.Printf("Updated %d file(s) (%d replacement(s), no undo).\n",
			len(changedPlans), totalReplacements)
	}
	return nil
}

func writeAllBytes(w io.Writer, data []byte) (int, error) {
	written := 0
	for written < len(data) {
		n, err := w.Write(data[written:])
		written += n
		if err != nil {
			return written, err
		}
		if n == 0 {
			return written, io.ErrShortWrite
		}
	}
	return written, nil
}
