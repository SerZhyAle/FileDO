//go:build windows

package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/sys/windows"
	"golang.org/x/text/encoding/charmap"

	"filedo/servwire"
)

// Read-only encoding-safe text file reader (FILEDO-0364):
//
//	filedo read-text (<file>.. | --items-from <file>) [--lines <from>-<to>[,<from>-<to>..]] [--head <N>]
//	                 [--tail <N>] [--offset <N>] [--length <size>] [--base64] [--keep-eol]
//	                 [--only text|lines] [--max-bytes <size>] [--encoding <name>] [--json] [nohist]
//	                 [--if-exists | --allow-missing] [--include-stat] [--max-line-chars <N>]
//	                 [--include-line <pattern>].. [--exclude-line <pattern>].. [--regex] [--ignore-case|-i]
//	                 [--compact]
//	filedo read-text <file> --ranges-stdin [--max-bytes <size>]   (text_read_ranges.go)
//	filedo read-text --from-dir <dir>.. [--name <glob>] [--exclude-dir <glob>]
//	                 [--exclude-file <glob>] [--exclude-hidden] [--depth <N>]
//	                 [--max-file-bytes <size>] [--max-files <N>]   (text_read_from_dir.go)
//
// With --if-exists a file that is not there is a row {exists: false, status:
// "missing"}, not a failure (FILEDO-1603); every other error stays an error.
// One part is one file with one line range. A call with more than one part
// (FILEDO-1215) answers with data.parts. A --lines written after a file belongs
// to that file; one written before the first file applies to every file that
// has none.

const (
	defaultReadTextMaxBytes int64 = 1 * 1024 * 1024
	hardReadTextMaxBytes    int64 = maxTextReplaceFileBytes // 64 MiB
	maxEncodingDetectSample       = 65536
)

type readTextRange struct {
	from int
	to   int // 0 means open-ended to EOF
}

type readTextTarget struct {
	path   string
	ranges []readTextRange // empty: the whole file, or --head/--tail
	err    error           // --from-dir: refused before it is read
}

type readTextOpts struct {
	target   string
	targets  []readTextTarget
	hasLines bool
	lineFrom int
	lineTo   int // 0 means open-ended to EOF when hasLines is true
	head     int
	tail     int
	maxBytes int64
	encoding string
	window   bool  // --offset, --length or --base64: read these bytes only
	offset   int64 // below 0: from the end
	length   int64 // 0: to the end
	base64   bool
	keepEOL  bool
	only     string // "text" or "lines": the one copy the answer carries

	rangesStdin bool // the windows are asked line by line on standard input

	ifExists    bool // a missing file is an answer, not a failure
	includeStat bool // data carries modTime and kind

	dirs    readTextDirOpts // --from-dir and its filters
	dirsCut int             // files --max-files left out

	filter readTextFilter // line filters and the width cut (text_read_filter.go)

	compact bool // --compact: the short answer form (compact_answer.go)
}

func parseReadTextLinesSpec(raw string) (from int, to int, err error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, 0, exitClassf(10, "--lines requires a 1-based range such as 10-20, 5, or 10-")
	}
	if idx := strings.IndexByte(s, '-'); idx >= 0 {
		left := strings.TrimSpace(s[:idx])
		right := strings.TrimSpace(s[idx+1:])
		if left == "" || strings.Contains(right, "-") {
			return 0, 0, exitClassf(10, "invalid --lines range %q (use <from>-<to>, <N>, or <from>-; 1-based, e.g. 10-20)", raw)
		}
		from, err = strconv.Atoi(left)
		if err != nil || from < 1 {
			return 0, 0, exitClassf(10, "invalid --lines start %q (must be a positive 1-based integer)", raw)
		}
		if right == "" {
			return from, 0, nil
		}
		to, err = strconv.Atoi(right)
		if err != nil || to < 1 {
			return 0, 0, exitClassf(10, "invalid --lines end %q (must be a positive 1-based integer)", raw)
		}
		if to < from {
			return 0, 0, exitClassf(10, "invalid --lines range %q: end (%d) is before start (%d)", raw, to, from)
		}
		return from, to, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 {
		return 0, 0, exitClassf(10, "invalid --lines value %q (use <from>-<to>, <N>, or <from>-; 1-based)", raw)
	}
	return n, n, nil
}

// parseReadTextRanges reads a comma-separated list of --lines ranges.
func parseReadTextRanges(raw string) ([]readTextRange, error) {
	var out []readTextRange
	for _, one := range strings.Split(raw, ",") {
		from, to, err := parseReadTextLinesSpec(one)
		if err != nil {
			return nil, err
		}
		out = append(out, readTextRange{from: from, to: to})
	}
	return out, nil
}

func parseReadTextArgs(args []string) (*readTextOpts, error) {
	return parseReadTextArgsMode(args, true)
}

func parseReadTextArgsMode(args []string, allowTargets bool) (*readTextOpts, error) {
	o := &readTextOpts{}
	endOpts := false
	var targets []readTextTarget
	var shared []readTextRange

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
			if handled, err := readTextDirFlag(&o.dirs, args, &i, key, inlineVal, hasEq); handled {
				if err != nil {
					return nil, err
				}
				if !allowTargets {
					return nil, exitClassf(10, "select --then read-text does not support %s", key)
				}
				continue
			}
			switch key {
			case "--lines", "-lines":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				ranges, err := parseReadTextRanges(v)
				if err != nil {
					return nil, err
				}
				o.hasLines = true
				if len(targets) == 0 {
					shared = ranges
				} else {
					targets[len(targets)-1].ranges = ranges
				}
				continue

			case "--head", "-head":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				n, err := strconv.Atoi(strings.TrimSpace(v))
				if err != nil || n < 1 {
					return nil, exitClassf(10, "%s expects a positive integer >= 1, not %q", key, v)
				}
				o.head = n
				continue

			case "--tail", "-tail":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				n, err := strconv.Atoi(strings.TrimSpace(v))
				if err != nil || n < 1 {
					return nil, exitClassf(10, "%s expects a positive integer >= 1, not %q", key, v)
				}
				o.tail = n
				continue

			case "--offset", "-offset":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				if o.offset, err = parseByteOffset(key, v); err != nil {
					return nil, err
				}
				o.window = true
				continue

			case "--length", "-length":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				if o.length, err = parseByteOffset(key, v); err != nil || o.length < 1 {
					return nil, exitClassf(10, "%s expects a number of bytes or a size such as 64KB, not %q", key, v)
				}
				o.window = true
				continue

			case "--base64", "-base64", "--keep-eol", "-keep-eol":
				if hasEq {
					return nil, exitClassf(10, "%s does not take a value", key)
				}
				if strings.HasSuffix(key, "base64") {
					o.base64, o.window = true, true
				} else {
					o.keepEOL = true
				}
				continue

			case "--compact", "-compact":
				if hasEq {
					return nil, exitClassf(10, "%s does not take a value", key)
				}
				o.compact = true
				continue

			case "--max-line-chars", "-max-line-chars":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				n, err := strconv.Atoi(strings.TrimSpace(v))
				if err != nil || n < 1 {
					return nil, exitClassf(10, "%s expects a positive integer >= 1, not %q", key, v)
				}
				o.filter.maxLineChars = n
				continue

			case "--include-line", "-include-line", "--exclude-line", "-exclude-line":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				if v == "" {
					return nil, exitClassf(10, "%s requires a non-empty pattern", key)
				}
				if strings.HasSuffix(key, "include-line") {
					o.filter.include = append(o.filter.include, v)
				} else {
					o.filter.exclude = append(o.filter.exclude, v)
				}
				continue

			case "--regex", "-regex", "--ignore-case", "-ignore-case", "-i":
				if hasEq {
					return nil, exitClassf(10, "%s does not take a value", key)
				}
				if strings.HasSuffix(key, "regex") {
					o.filter.regex = true
				} else {
					o.filter.ignoreCase = true
				}
				continue

			case "--ranges-stdin", "-ranges-stdin":
				if hasEq {
					return nil, exitClassf(10, "%s does not take a value", key)
				}
				if !allowTargets {
					return nil, exitClassf(10, "select --then read-text does not support %s", key)
				}
				o.rangesStdin = true
				continue

			case "--if-exists", "-if-exists", "--allow-missing", "-allow-missing", "--include-stat", "-include-stat":
				if hasEq {
					return nil, exitClassf(10, "%s does not take a value", key)
				}
				if strings.HasSuffix(key, "include-stat") {
					o.includeStat = true
				} else {
					if !allowTargets {
						return nil, exitClassf(10, "select --then read-text does not support %s", key)
					}
					o.ifExists = true
				}
				continue

			case "--only", "-only":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				o.only = strings.ToLower(strings.TrimSpace(v))
				if o.only != "text" && o.only != "lines" {
					return nil, exitClassf(10, "--only takes text or lines, not %q", v)
				}
				continue

			case "--max-bytes", "-max-bytes":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				n, perr := parseGuardBytes(v)
				if perr != nil {
					return nil, exitClassf(10, "invalid %s value: %v", key, perr)
				}
				o.maxBytes = n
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
			}

			if strings.HasPrefix(tok, "-") {
				return nil, exitClassf(10, "unknown option %q for read-text", tok)
			}
		}
		if !allowTargets {
			return nil, exitClassf(10, "select --then read-text gets its files from select; unexpected argument %q", tok)
		}
		targets = append(targets, readTextTarget{path: tok})
	}

	if o.rangesStdin && (len(targets) != 1 || len(o.dirs.roots) > 0 || o.dirs.filtered() || o.dirs.maxFiles > 0 ||
		o.hasLines || o.head > 0 || o.tail > 0 || o.window || o.keepEOL || o.only != "" || o.encoding != "" ||
		o.ifExists || o.includeStat || o.compact || o.filter.shaped() || o.filter.regex || o.filter.ignoreCase) {
		return nil, exitClassf(10, "read-text: --ranges-stdin takes one file and only --max-bytes; each request line names its offset and length, and the bytes come as base64")
	}

	rangeFlags := 0
	if o.hasLines {
		rangeFlags++
	}
	if o.head > 0 {
		rangeFlags++
	}
	if o.tail > 0 {
		rangeFlags++
	}
	if rangeFlags > 1 {
		return nil, exitClassf(10, "read-text: --lines, --head and --tail cannot be combined")
	}
	if o.window && o.hasLines {
		return nil, exitClassf(10, "read-text: --lines counts from the start of the file and cannot be combined with --offset, --length or --base64")
	}
	if o.base64 && (rangeFlags > 0 || o.keepEOL || o.only != "" || o.encoding != "") {
		return nil, exitClassf(10, "read-text: --base64 gives the bytes as they are; it goes only with --offset, --length and --max-bytes")
	}
	if o.keepEOL && o.only == "lines" {
		return nil, exitClassf(10, "read-text: --keep-eol is about data.text and cannot be combined with --only lines")
	}
	if err := o.filter.prepare(o.base64, o.keepEOL); err != nil {
		return nil, err
	}

	if len(o.dirs.roots) > 0 {
		if len(targets) > 0 {
			return nil, exitClassf(10, "read-text: --from-dir cannot be combined with file paths or --items-from")
		}
		// The one target without a path carries the shared --lines until the walk.
		o.targets = []readTextTarget{{ranges: shared}}
		o.target = o.dirs.roots[0]
		return o, nil
	}
	if o.dirs.filtered() {
		return nil, exitClassf(10, "read-text: --name, --exclude-dir, --exclude-file, --exclude-hidden, --depth and --max-file-bytes go only with --from-dir")
	}
	if o.dirs.maxFiles > 0 {
		return nil, exitClassf(10, "read-text: --max-files goes only with --from-dir")
	}

	if allowTargets {
		if len(targets) == 0 {
			return nil, exitClassf(10, "read-text requires a file path: filedo read-text (<file>.. | --items-from <file>) [--lines <from>-<to>[,<from>-<to>..]] [--head <N>] [--tail <N>] [--offset <N>] [--length <size>] [--base64] [--keep-eol] [--only <text|lines>] [--max-bytes <size>] [--encoding <name>] [--if-exists] [--include-stat] [--max-line-chars <N>] [--include-line <pattern>] [--exclude-line <pattern>] [--regex] [--ignore-case] [--compact] [--json]")
		}
		for i := range targets {
			if len(targets[i].ranges) == 0 {
				targets[i].ranges = shared
			}
		}
		o.targets = targets
		o.target = targets[0].path
	} else {
		o.targets = []readTextTarget{{ranges: shared}}
	}
	return o, nil
}

// partCount is how many (file, range) parts the call asks for.
func (o *readTextOpts) partCount() int {
	n := 0
	for _, t := range o.targets {
		n += max(1, len(t.ranges))
	}
	return n
}

// parts narrows the options to one file, once for each of its ranges.
func (o *readTextOpts) parts(t readTextTarget) []*readTextOpts {
	one := func(r *readTextRange) *readTextOpts {
		p := *o
		p.target, p.targets = t.path, nil
		p.hasLines, p.lineFrom, p.lineTo = r != nil, 0, 0
		if r != nil {
			p.lineFrom, p.lineTo = r.from, r.to
		}
		return &p
	}
	if len(t.ranges) == 0 {
		return []*readTextOpts{one(nil)}
	}
	out := make([]*readTextOpts, 0, len(t.ranges))
	for i := range t.ranges {
		out = append(out, one(&t.ranges[i]))
	}
	return out
}

func (o *readTextOpts) sliced() bool {
	return o.hasLines || o.head > 0 || o.tail > 0
}

func detectReadTextBinary(path string, head, full []byte, explicitEnc string) (bool, string) {
	if explicitEnc == "utf-16le" || explicitEnc == "utf-16be" {
		ext := strings.ToLower(filepath.Ext(path))
		if desc, ok := nonTextExtensions[ext]; ok {
			return true, fmt.Sprintf("non-text format %s (%s)", ext, desc)
		}
		return false, ""
	}
	return detectBinaryReason(path, head, full)
}

func isCyrillicLower(r rune) bool {
	return (r >= 0x0430 && r <= 0x044F) || r == 0x0451 || r == 0x0454 || r == 0x0456 || r == 0x0457 || r == 0x0491
}

func isCyrillicUpper(r rune) bool {
	return (r >= 0x0410 && r <= 0x042F) || r == 0x0401 || r == 0x0404 || r == 0x0406 || r == 0x0407 || r == 0x0490
}

func isCyrillicLetter(r rune) bool {
	return isCyrillicLower(r) || isCyrillicUpper(r)
}

func isCommonCyrillicLower(r rune) bool {
	switch r {
	case 'о', 'е', 'а', 'и', 'н', 'т', 'с', 'р', 'в', 'л', 'к', 'м', 'д', 'п', 'у', 'я', 'ы', 'ь', 'г', 'з', 'б', 'ч', 'й', 'х', 'ж', 'ш', 'ю', 'ц', 'щ', 'э', 'ф', 'ё', 'і', 'ї', 'є', 'ґ':
		return true
	}
	return false
}

func isLatinExtendedLetter(r rune) bool {
	if (r >= 0x00C0 && r <= 0x00D6) || (r >= 0x00D8 && r <= 0x00F6) || (r >= 0x00F8 && r <= 0x00FF) {
		return true
	}
	switch r {
	case 'Š', 'š', 'Ž', 'ž', 'Œ', 'œ', 'Ÿ', 'ƒ':
		return true
	}
	return false
}

func isASCIILetterRune(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
}

func isCommonTypographicPunct(r rune) bool {
	switch r {
	case '«', '»', '—', '–', '…', '„', '“', '”', '‘', '’', '•', '§', '©', '®', '°', '±', '€', '£', '¥', '№', '·', '×', '÷', '¿', '¡':
		return true
	}
	return false
}

// detectSingleByteEncoding scores common Windows single-byte code pages on
// non-UTF-8 text bytes for read-only decoding. It returns ok=false when no
// encoding fits cleanly so corrupt/ambiguous files are refused rather than
// printed as mojibake.
func detectSingleByteEncoding(raw []byte) (string, *charmap.Charmap, bool) {
	sample := raw
	if len(sample) > maxEncodingDetectSample {
		sample = sample[:maxEncodingDetectSample]
	}

	candidates := []struct {
		name     string
		cm       *charmap.Charmap
		cyrillic bool
	}{
		{"windows-1251", charmap.Windows1251, true},
		{"koi8-r", charmap.KOI8R, true},
		{"cp866", charmap.CodePage866, true},
		{"windows-1252", charmap.Windows1252, false},
	}

	bestName := ""
	var bestCM *charmap.Charmap
	bestScore := 0
	bestNonASCII := 0

	for _, cand := range candidates {
		decodedBytes, err := cand.cm.NewDecoder().Bytes(sample)
		if err != nil {
			continue
		}
		runes := []rune(string(decodedBytes))
		if len(runes) == 0 {
			continue
		}
		nonASCII := 0
		score := 0
		disqualified := false

		for i, r := range runes {
			if r < 0x80 {
				continue
			}
			nonASCII++
			if r == utf8.RuneError || (r >= 0x80 && r <= 0x9F) {
				disqualified = true
				break
			}
			var prev, next rune
			if i > 0 {
				prev = runes[i-1]
			}
			if i+1 < len(runes) {
				next = runes[i+1]
			}

			if r >= 0x2500 && r <= 0x259F {
				// Box-drawing / block graphics: strong negative signal in prose.
				score -= 8
				continue
			}

			if cand.cyrillic {
				switch {
				case isCyrillicLower(r):
					score += 4
					if isCommonCyrillicLower(r) {
						score += 2
					}
					if isCyrillicLetter(prev) {
						score += 2
					}
					if isCyrillicUpper(prev) {
						// Title-case word start (e.g. "Пр").
						score += 4
					}
					if isASCIILetterRune(prev) || isASCIILetterRune(next) {
						score -= 3
					} else if !isCyrillicLetter(prev) && !isCyrillicLetter(next) {
						// An isolated Cyrillic letter with no Cyrillic neighbor
						// should not outscore typographic punctuation (e.g.
						// cp866 'й' vs windows-1252 '©' at 0xA9).
						score -= 3
					}
				case isCyrillicUpper(r):
					score += 2
					if isCyrillicLower(prev) {
						// Lowercase followed directly by uppercase is a strong
						// indicator of inverted Cyrillic case (e.g. KOI8-R vs 1251).
						score -= 6
					} else if isCyrillicUpper(prev) {
						score += 1
					}
					if isASCIILetterRune(prev) || isASCIILetterRune(next) {
						score -= 3
					}
				case isCommonTypographicPunct(r):
					score += 3
				default:
					score -= 4
				}
			} else {
				// windows-1252
				switch {
				case isLatinExtendedLetter(r):
					score += 3
					if isASCIILetterRune(prev) || isASCIILetterRune(next) {
						score += 5
					}
					if isLatinExtendedLetter(prev) {
						// Consecutive accented bytes are rare in Western prose
						// and typical of misread Cyrillic words.
						score -= 4
					}
				case isCommonTypographicPunct(r):
					score += 4
				default:
					score -= 4
				}
			}
		}

		if disqualified || nonASCII == 0 {
			continue
		}
		if score > bestScore {
			bestScore = score
			bestName = cand.name
			bestCM = cand.cm
			bestNonASCII = nonASCII
		}
	}

	if bestCM == nil || bestNonASCII == 0 || bestScore <= 0 {
		return "", nil, false
	}
	minPerByte := 2
	if bestNonASCII < 3 {
		minPerByte = 3
	}
	if bestScore < bestNonASCII*minPerByte {
		return "", nil, false
	}
	return bestName, bestCM, true
}

type utf8MultibyteStats struct {
	validSeqs    int
	validBytes   int
	invalidBytes int
}

// scanUTF8MultibyteStats counts valid printable multibyte UTF-8 sequences and
// invalid UTF-8 bytes so a mostly-UTF-8 file with stray legacy byte(s) is not
// silently re-decoded as a single-byte code page.
func scanUTF8MultibyteStats(raw []byte) utf8MultibyteStats {
	var s utf8MultibyteStats
	for i := 0; i < len(raw); {
		if raw[i] < 0x80 {
			i++
			continue
		}
		r, size := utf8.DecodeRune(raw[i:])
		if r == utf8.RuneError && size == 1 {
			s.invalidBytes++
			i++
			continue
		}
		if r >= 0xA0 && r != utf8.RuneError && r != '\uFEFF' {
			s.validSeqs++
			s.validBytes += size
		}
		i += size
	}
	return s
}

func prefersMixedUTF8(stats utf8MultibyteStats, detName string, detOK bool) bool {
	if stats.validSeqs == 0 {
		return false
	}
	if !detOK || detName == "windows-1252" {
		return stats.validBytes > stats.invalidBytes
	}
	// Cyrillic code pages can occasionally form an accidental 2- or 3-byte
	// UTF-8 sequence (e.g. cp1251 "Ні", koi8-r "всё", cp866 "привет"), so
	// require a stronger majority before overriding them.
	return stats.validSeqs >= 2 && stats.validBytes >= stats.invalidBytes*4
}

// decodeMixedUTF8ReplacingInvalid decodes valid UTF-8 sequences verbatim and
// replaces each invalid byte with U+FFFD while recording broken-character
// counts without double-counting inserted U+FFFD characters.
func decodeMixedUTF8ReplacingInvalid(raw []byte) (string, textBrokenSummary) {
	var b strings.Builder
	b.Grow(len(raw) + 8)
	var broken textBrokenSummary
	line := 1
	for i := 0; i < len(raw); {
		r, size := utf8.DecodeRune(raw[i:])
		if r == utf8.RuneError && size == 1 {
			broken.InvalidUTF8Count++
			broken.InvalidUTF8Lines = appendUniqueLimited(broken.InvalidUTF8Lines, line, maxBrokenLineSamples)
			b.WriteRune(utf8.RuneError)
			i++
			continue
		}
		switch {
		case r == '\uFFFD':
			broken.ReplacementCount++
			broken.ReplacementLines = appendUniqueLimited(broken.ReplacementLines, line, maxBrokenLineSamples)
		case r == '\uFEFF':
			broken.StrayBOMCount++
			broken.StrayBOMLines = appendUniqueLimited(broken.StrayBOMLines, line, maxBrokenLineSamples)
		case (r >= 0 && r < 0x20 && r != '\t' && r != '\n' && r != '\r') || r == 0x7F:
			broken.ControlCharCount++
			broken.ControlCharLines = appendUniqueLimited(broken.ControlCharLines, line, maxBrokenLineSamples)
			if r == 0 {
				broken.NulCount++
				broken.NulLines = appendUniqueLimited(broken.NulLines, line, maxBrokenLineSamples)
			}
		case r >= 0x80 && r <= 0x9F:
			broken.C1Count++
			broken.C1Lines = appendUniqueLimited(broken.C1Lines, line, maxBrokenLineSamples)
		}
		b.WriteRune(r)
		if r == '\n' || (r == '\r' && (i+size >= len(raw) || raw[i+size] != '\n')) {
			line++
		}
		i += size
	}
	return b.String(), broken
}

func decodeReadTextBytes(path string, raw []byte, explicitEnc string) (decoded string, enc textEncoding, detected bool, broken textBrokenSummary, err error) {
	if explicitEnc != "" {
		text, decEnc, decBroken, derr := decodeTextBytes(raw, explicitEnc)
		if derr != nil {
			return "", textEncoding{}, false, decBroken, derr
		}
		if decEnc.Name == "invalid-utf-8" || decBroken.LoneSurrogateCnt > 0 || decBroken.OddUTF16Bytes {
			return "", decEnc, false, decBroken, &jsonRefusalError{
				code:   10,
				reason: reasonEncodingRefused,
				err:    fmt.Errorf("read-text refused %q: cannot cleanly decode as %s (%s)", path, explicitEnc, decBroken.Describe()),
			}
		}
		return text, decEnc, false, decBroken, nil
	}

	text, decEnc, decBroken, derr := decodeTextBytes(raw, "")
	if derr != nil {
		return "", textEncoding{}, true, decBroken, derr
	}
	if decEnc.Name == "utf-32le" || decEnc.Name == "utf-32be" {
		return "", decEnc, true, decBroken, &jsonRefusalError{
			code:   10,
			reason: reasonEncodingRefused,
			err:    fmt.Errorf("read-text refused %q: unsupported encoding %s", path, decEnc.Name),
		}
	}
	if decBroken.LoneSurrogateCnt > 0 || decBroken.OddUTF16Bytes {
		return "", decEnc, true, decBroken, &jsonRefusalError{
			code:   10,
			reason: reasonEncodingRefused,
			err:    fmt.Errorf("read-text refused %q: unreadable %s stream (%s)", path, decEnc.Name, decBroken.Describe()),
		}
	}
	if decEnc.Name == "invalid-utf-8" {
		if decEnc.BOM {
			return "", decEnc, true, decBroken, &jsonRefusalError{
				code:        10,
				reason:      reasonEncodingRefused,
				allowOption: "--encoding <name>",
				err:         fmt.Errorf("read-text refused %q: file has a UTF-8 BOM but contains invalid UTF-8 bytes (%s)", path, decBroken.Describe()),
			}
		}
		detName, detCM, ok := detectSingleByteEncoding(raw)
		if prefersMixedUTF8(scanUTF8MultibyteStats(raw), detName, ok) {
			utfText, utfBroken := decodeMixedUTF8ReplacingInvalid(raw)
			return utfText, textEncoding{Name: "utf-8", BOM: false}, true, utfBroken, nil
		}
		if !ok {
			return "", decEnc, true, decBroken, &jsonRefusalError{
				code:        10,
				reason:      reasonEncodingRefused,
				allowOption: "--encoding <name>",
				err:         fmt.Errorf("read-text refused %q: invalid UTF-8 and legacy encoding could not be detected cleanly; pass --encoding <name>", path),
			}
		}
		decodedBytes, cmErr := detCM.NewDecoder().Bytes(raw)
		if cmErr != nil {
			return "", textEncoding{Name: detName}, true, textBrokenSummary{}, &jsonRefusalError{
				code:        10,
				reason:      reasonEncodingRefused,
				allowOption: "--encoding <name>",
				err:         fmt.Errorf("read-text refused %q: failed to decode as %s: %w", path, detName, cmErr),
			}
		}
		var sbBroken textBrokenSummary
		sbText := string(decodedBytes)
		scanDecodedBrokenChars(sbText, false, &sbBroken)
		return sbText, textEncoding{Name: detName, BOM: false}, true, sbBroken, nil
	}
	return text, decEnc, true, decBroken, nil
}

// splitTextLines splits decoded text on CRLF, LF, or lone CR so line numbering
// matches countLineEndings exactly (a trailing newline does not add a phantom line).
func splitTextLines(text string) []string {
	if text == "" {
		return []string{}
	}
	lines := make([]string, 0, strings.Count(text, "\n")+1)
	for text != "" {
		line, rest, ended := strings.Cut(text, "\n")
		text = rest
		if ended {
			line = strings.TrimSuffix(line, "\r") // the CR of a CRLF
		}
		// What is left of CR ends a line by itself.
		for {
			before, after, found := strings.Cut(line, "\r")
			if !found {
				break
			}
			lines, line = append(lines, before), after
			if line == "" && !ended {
				return lines // the text ends with a CR
			}
		}
		lines = append(lines, line)
	}
	return lines
}

func selectReadTextLines(all []string, o *readTextOpts) (selected []string, startLine, endLine int, truncated bool) {
	total := len(all)
	if total == 0 {
		return []string{}, 0, 0, false
	}
	switch {
	case o.hasLines:
		from := o.lineFrom
		to := o.lineTo
		if to == 0 || to > total {
			to = total
		}
		if from > total {
			return []string{}, 0, 0, true
		}
		selected = append([]string(nil), all[from-1:to]...)
		return selected, from, to, from > 1 || to < total
	case o.head > 0:
		n := o.head
		if n > total {
			n = total
		}
		selected = append([]string(nil), all[:n]...)
		return selected, 1, n, n < total
	case o.tail > 0:
		n := o.tail
		if n > total {
			n = total
		}
		startIdx := total - n
		selected = append([]string(nil), all[startIdx:]...)
		return selected, startIdx + 1, total, startIdx > 0
	default:
		selected = append([]string(nil), all...)
		return selected, 1, total, false
	}
}

func handleReadTextCommand(args []string, hl *HistoryLogger) error {
	o, err := parseReadTextArgs(args)
	targetSummary := ""
	if o != nil {
		targetSummary = o.target
		if n := len(o.targets); n > 1 {
			targetSummary = fmt.Sprintf("%s (+%d more)", o.target, n-1)
		}
	}
	hl.SetCommand("read-text", targetSummary, "read-text")
	beginRun(runActs, "read-text", targetSummary, append([]string{"read-text"}, args...))
	if isDryRun() {
		return refuseDryRunOnReadOnly("read-text", "reading a text file is read-only")
	}
	if perr := refusePlanOutUnsupported("read-text"); perr != nil {
		return perr
	}
	restoreModes, rmErr := applyPendingRunModes("read-text")
	if rmErr != nil {
		return rmErr
	}
	defer restoreModes()
	if err != nil {
		return err
	}
	if o.maxBytes == 0 {
		if gMax := activeGuardrails().MaxBytes; gMax > 0 {
			o.maxBytes = gMax
		}
	}
	// The dispatcher takes --max-files off the line as a guardrail.
	if gFiles := activeGuardrails().MaxFiles; gFiles > 0 {
		if len(o.dirs.roots) == 0 {
			return exitClassf(10, "read-text: --max-files goes only with --from-dir")
		}
		o.dirs.maxFiles = gFiles
	}
	return runReadText(o, hl)
}

// readTextFile is one loaded and decoded file, shared by all its parts.
type readTextFile struct {
	path        string
	size        int64
	enc         textEncoding
	detected    bool
	broken      textBrokenSummary
	lineEndings string
	mixed       bool
	trailing    string
	crlf        int
	lf          int
	cr          int
	lineCount   int
	lines       []string
	decoded     string
	version     string
	window      *readTextWindow // nil: the whole file was read
	modTime     time.Time
}

// readTextPart is the selection one (file, range) pair gives.
type readTextPart struct {
	lines     []string // nil when the answer needs only the text (--only text, whole file)
	selected  int      // selectedLines of the answer, also when lines is nil
	text      string
	startLine int
	endLine   int
	truncated bool
	only      string
	size      int  // bytes of text or base64 it adds to the answer
	exists    bool // the answer says exists: true (--if-exists)
	stat      bool // the answer says modTime and kind (--include-stat)

	filtering bool // a line filter ran: the answer says filteredLines
	filtered  int  // lines the filters dropped
	cut       int  // lines --max-line-chars shortened

	compact bool // --compact
	sliced  bool // --lines, --head or --tail
}

// readTextMissing says that err means there is no such file. A server that
// cannot be reached also matches fs.ErrNotExist (ERROR_BAD_NETPATH), and it is
// not a missing file.
func readTextMissing(err error) bool {
	return errors.Is(err, fs.ErrNotExist) && !errors.Is(err, windows.ERROR_BAD_NETPATH)
}

// readTextMissingData is the row of a file that is not there.
func readTextMissingData(o *readTextOpts, target string) map[string]interface{} {
	if norm, err := normalizeInspectTarget(target); err == nil {
		target = norm
	}
	if !jsonOutputMode {
		fmt.Printf("Missing: %s\n", target)
	}
	d := map[string]interface{}{"path": target, "exists": false, "status": "missing", "version": versionTokenMissing}
	if o.hasLines {
		d["requestedFrom"], d["requestedTo"] = o.lineFrom, o.lineTo
	}
	return d
}

// splitLines is the file's lines, split once on first use: a read whose answer
// does not need the lines never pays for the split.
func (f *readTextFile) splitLines() []string {
	if f.lines == nil {
		f.lines = splitTextLines(f.decoded)
	}
	return f.lines
}

// wholeFileText is the text of the whole file without its final line break and
// with every CRLF as LF, as the join of its lines gives it. It needs no line
// slices when the file has no lone CR; ok is false otherwise.
func (f *readTextFile) wholeFileText() (text string, ok bool) {
	if f.cr > 0 {
		return "", false
	}
	text = f.decoded
	switch {
	case strings.HasSuffix(text, "\r\n"):
		text = text[:len(text)-2]
	case strings.HasSuffix(text, "\n"):
		text = text[:len(text)-1]
	}
	if f.crlf > 0 {
		text = strings.ReplaceAll(text, "\r\n", "\n")
	}
	return text, true
}

func readTextMaxBytes(o *readTextOpts) int64 {
	maxBytes := o.maxBytes
	if maxBytes <= 0 {
		maxBytes = defaultReadTextMaxBytes
	}
	return min(maxBytes, hardReadTextMaxBytes)
}

// loadReadTextFile applies every guard and decodes one file. wholeFile is true
// when the file is asked for without a slice.
func loadReadTextFile(o *readTextOpts, target string, wholeFile bool) (*readTextFile, error) {
	norm, err := normalizeInspectTarget(target)
	if err != nil {
		return nil, err
	}
	info, serr := inspectStat(norm)
	if serr != nil {
		return nil, preRunError(fmt.Errorf("read-text: %q cannot be opened: %w", norm, serr))
	}
	if info.IsDir() {
		return nil, exitClassf(10, "read-text: %q is a folder; pass a single text file path", norm)
	}

	runStep("read", fmt.Sprintf("Reading text file %s", norm))
	if o.window {
		return loadReadTextWindow(o, norm)
	}
	return loadReadTextWhole(o, norm, info, wholeFile)
}

// loadReadTextWhole reads and decodes one regular file.
func loadReadTextWhole(o *readTextOpts, norm string, info os.FileInfo, wholeFile bool) (*readTextFile, error) {
	maxBytes := readTextMaxBytes(o)

	// 1. Cheap 8 KiB head probe to refuse binary files before loading large payloads.
	in, herr := inspectOpen(norm)
	if herr != nil {
		return nil, herr
	}
	defer in.Close()
	head := make([]byte, binaryHeadProbeBytes)
	n, herr := io.ReadFull(in, head)
	if herr != nil && herr != io.EOF && herr != io.ErrUnexpectedEOF {
		return nil, herr
	}
	head = head[:n]
	if bin, reason := detectReadTextBinary(norm, head, nil, o.encoding); bin {
		return nil, &jsonRefusalError{
			code:   10,
			reason: reasonBinaryFile,
			err:    fmt.Errorf("read-text refused %q: binary file (%s)", norm, reason),
		}
	}

	// 2. Size-limit guard before reading the whole file into memory.
	if info.Size() > hardReadTextMaxBytes {
		return nil, &jsonRefusalError{
			code:   10,
			reason: reasonFileTooLarge,
			err: fmt.Errorf("read-text refused %q: file size %s exceeds maximum readable limit %s",
				norm, formatBytesInt64(info.Size()), formatBytesInt64(hardReadTextMaxBytes)),
		}
	}
	if wholeFile && !o.filter.shaped() && info.Size() > maxBytes {
		return nil, &jsonRefusalError{
			code:        10,
			reason:      reasonFileTooLarge,
			allowOption: "--max-bytes <size>",
			err: fmt.Errorf("read-text refused %q: file size %s exceeds limit %s (pass --max-bytes <size> or narrow with --lines/--head/--tail)",
				norm, formatBytesInt64(info.Size()), formatBytesInt64(maxBytes)),
		}
	}

	if inspectStopped() {
		return nil, errRunStopped
	}

	raw := head
	if herr == nil { // the head was full: there may be more
		var rest bytes.Buffer
		rest.Grow(int(max(info.Size(), int64(n))) + bytes.MinRead)
		rest.Write(head)
		if _, rerr := rest.ReadFrom(in); rerr != nil {
			return nil, rerr
		}
		raw = rest.Bytes()
	}
	if bin, reason := detectReadTextBinary(norm, nil, raw, o.encoding); bin {
		return nil, &jsonRefusalError{
			code:   10,
			reason: reasonBinaryFile,
			err:    fmt.Errorf("read-text refused %q: binary file (%s)", norm, reason),
		}
	}

	f := &readTextFile{path: norm, size: info.Size(), modTime: info.ModTime(), version: fileVersionFromBytes(raw)}
	if err := f.decode(raw, o.encoding); err != nil {
		return nil, err
	}
	return f, nil
}

// selectReadTextPart cuts one part and holds it to the bytes left of the
// --max-bytes limit, which covers the whole answer.
func selectReadTextPart(f *readTextFile, o *readTextOpts, left int64) (readTextPart, error) {
	var p readTextPart
	p.only = o.only
	p.exists, p.stat = o.ifExists, o.includeStat
	whole := !o.hasLines && o.head == 0 && o.tail == 0
	p.compact, p.sliced = o.compact, !whole
	shaped := o.filter.shaped()
	if whole && !shaped && o.only == "text" && jsonOutputMode && f.cr == 0 {
		// Only the text is answered: the count gives selectedLines and no slices are built.
		p.selected = f.lineCount
		if f.lineCount > 0 {
			p.startLine, p.endLine = 1, f.lineCount
		}
	} else {
		p.lines, p.startLine, p.endLine, p.truncated = selectReadTextLines(f.splitLines(), o)
		if shaped {
			var err error
			if p.lines, p.filtered, p.cut, err = o.filter.apply(p.lines); err != nil {
				return readTextPart{}, err
			}
			p.filtering = o.filter.filtering()
		}
		p.selected = len(p.lines)
	}
	switch {
	case o.keepEOL:
		p.text = exactLines(f.decoded, p.startLine, p.endLine)
	case whole && !shaped && f.cr == 0:
		p.text, _ = f.wholeFileText()
	default:
		p.text = strings.Join(p.lines, "\n")
	}
	if f.window != nil {
		p.size = len(f.window.Base64)
	}
	p.size = max(p.size, len(p.text))
	if int64(len(p.text)) > left {
		maxBytes := readTextMaxBytes(o)
		limit := formatBytesInt64(maxBytes)
		if left < maxBytes {
			limit = fmt.Sprintf("%s (%s left)", limit, formatBytesInt64(left))
		}
		return readTextPart{}, &jsonRefusalError{
			code:        10,
			reason:      reasonFileTooLarge,
			allowOption: "--max-bytes <size>",
			err: fmt.Errorf("read-text refused %q: UTF-8 output size %s exceeds limit %s (raise --max-bytes <size> or narrow with --lines/--head/--tail)",
				f.path, formatBytesInt64(int64(len(p.text))), limit),
		}
	}
	return p, nil
}

func printReadTextPart(f *readTextFile, o *readTextOpts, p readTextPart, activityHint string) {
	if jsonOutputMode {
		return
	}
	fmt.Printf("Read text: %s\n", f.path)
	if w := f.window; w != nil {
		fmt.Printf("  Bytes: %d-%d of %d\n", w.Offset, w.Next, f.size)
		if o.base64 {
			if activityHint != "" {
				fmt.Printf("  Other session: %s\n", activityHint)
			}
			fmt.Println("---")
			fmt.Println(w.Base64)
			return
		}
	}
	fmt.Printf("  Encoding: %s (BOM: %v) -> UTF-8\n", f.enc.Name, f.enc.BOM)
	fmt.Printf("  Line endings: %s (mixed: %v, trailing: %s, lines: %d)\n", f.lineEndings, f.mixed, f.trailing, f.lineCount)
	if o.sliced() {
		if len(p.lines) == 0 {
			fmt.Printf("  Range: 0 lines selected of %d\n", f.lineCount)
		} else {
			fmt.Printf("  Range: lines %d-%d of %d (%d lines)\n", p.startLine, p.endLine, f.lineCount, len(p.lines))
		}
	}
	if f.broken.Total() > 0 {
		fmt.Printf("  Broken characters: %s\n", f.broken.Describe())
	}
	if activityHint != "" {
		fmt.Printf("  Other session: %s\n", activityHint)
	}
	fmt.Println("---")
	text := longText()
	for _, line := range p.lines {
		_, _ = text.WriteString(line)
		_ = text.WriteByte('\n')
	}
	_ = text.Flush()
}

// readTextPartData is what one part says, in a single answer's data or in one
// element of data.parts.
func readTextPartData(f *readTextFile, p readTextPart) map[string]interface{} {
	extras := func(d map[string]interface{}) map[string]interface{} {
		if p.compact {
			d = compactReadTextData(d, p)
		}
		if p.exists {
			d["exists"] = true
		}
		if p.stat {
			d["modTime"], d["kind"] = f.modTime.Format(time.RFC3339Nano), "file"
		}
		return d
	}
	if w := f.window; w != nil && w.isBase64 {
		d := map[string]interface{}{
			"path": f.path, "sizeBytes": f.size, "base64": w.Base64,
			"offset": w.Offset, "nextOffset": w.Next, "endOfFile": w.Next >= f.size,
		}
		if f.version != "" {
			d["version"] = f.version
		}
		return extras(d)
	}
	d := map[string]interface{}{
		"path":             f.path,
		"sizeBytes":        f.size,
		"encoding":         f.enc,
		"encodingDetected": f.detected,
		"outputEncoding":   "utf-8",
		"lineEndings":      f.lineEndings,
		"mixed":            f.mixed,
		"trailingNewline":  f.trailing,
		"totalLines":       f.lineCount,
		"startLine":        p.startLine,
		"endLine":          p.endLine,
		"selectedLines":    p.selected,
		"truncated":        p.truncated,
		"hasBroken":        f.broken.Total() > 0,
		"text":             p.text,
		"lines":            p.lines,
	}
	if f.version != "" {
		d["version"] = f.version
	}
	if f.broken.Total() > 0 {
		d["broken"] = f.broken
	}
	if p.filtering {
		d["filteredLines"] = p.filtered
	}
	if p.cut > 0 {
		d["linesTruncated"] = p.cut
	}
	if p.only == "text" {
		delete(d, "lines")
	} else if p.only == "lines" {
		delete(d, "text")
	}
	if w := f.window; w != nil {
		// Line numbers and totals of this answer count within the window.
		d["offset"], d["nextOffset"], d["endOfFile"] = w.Offset, w.Next, w.Next >= f.size
	}
	return extras(d)
}

func runReadText(o *readTextOpts, hl *HistoryLogger) error {
	if inspectStopped() {
		fmt.Println("Stopped before starting.")
		return nil
	}
	if o.rangesStdin {
		return runReadTextRanges(o)
	}
	if len(o.dirs.roots) > 0 {
		targets, cut, err := expandReadTextDirs(o)
		if err != nil {
			return err
		}
		o.targets, o.dirsCut = targets, cut
		return runReadTextParts(o)
	}
	if o.partCount() > 1 {
		return runReadTextParts(o)
	}

	one := o.parts(o.targets[0])[0]
	f, err := loadReadTextFile(one, one.target, !one.sliced())
	if err != nil {
		if one.ifExists && readTextMissing(err) {
			d := readTextMissingData(one, one.target)
			missingPath, _ := d["path"].(string)
			peers := recordFileActivityReadAndQuery(missingPath, versionTokenMissing)
			if len(peers) > 0 {
				d["otherSessions"] = peers
				if hint := formatOtherSessionHint(peers, versionTokenMissing); hint != "" {
					d["otherSessionHint"] = hint
					if !jsonOutputMode {
						fmt.Printf("  Other session: %s\n", hint)
					}
				}
			}
			for key, value := range d {
				runData(key, value)
			}
			return nil
		}
		return err
	}
	p, err := selectReadTextPart(f, one, readTextMaxBytes(one))
	if err != nil {
		return err
	}

	runNumber("sizeBytes", f.size)
	runNumber("totalLines", f.lineCount)
	runNumber("selectedLines", p.selected)
	runNumber("startLine", p.startLine)
	runNumber("endLine", p.endLine)
	runNumber("outputBytes", p.size)
	runNumber("crlfCount", f.crlf)
	runNumber("lfCount", f.lf)
	runNumber("crCount", f.cr)
	if p.filtering {
		runNumber("filteredLines", p.filtered)
	}
	if p.cut > 0 {
		runNumber("linesTruncated", p.cut)
	}

	d := readTextPartData(f, p)
	var activityHint string
	if peers := recordFileActivityReadAndQuery(f.path, f.version); len(peers) > 0 {
		d["otherSessions"] = peers
		activityHint = formatOtherSessionHint(peers, f.version)
		if activityHint != "" {
			d["otherSessionHint"] = activityHint
		}
	}
	for key, value := range d {
		runData(key, value)
	}

	printReadTextPart(f, one, p, activityHint)
	return nil
}

// runReadTextParts reads every part it can. A part that cannot be read is named
// in data.parts, and the returned error makes the exit code say that not
// everything was read.
func runReadTextParts(o *readTextOpts) error {
	return runReadTextPartsHook(o, nil)
}

func runReadTextPartsHook(o *readTextOpts, onPart func(targetIdx int, path string, err error)) error {
	total := o.partCount()
	parts := make([]map[string]interface{}, 0, total)
	left := readTextMaxBytes(o)
	var outputBytes, read, failed, missing int
	skipped := o.dirsCut // --from-dir: files a cap left out
	var firstErr error

	fail := func(part *readTextOpts, path string, err error) {
		failed++
		if firstErr == nil {
			firstErr = err
		}
		message := formatCLIError(err)
		entry := map[string]interface{}{
			"path":     path,
			"error":    message,
			"exitCode": failureExitCode(err),
		}
		if reason := jsonRefusalReason(err); reason != "" {
			entry["reason"] = reason
		}
		if part.hasLines {
			entry["requestedFrom"], entry["requestedTo"] = part.lineFrom, part.lineTo
		}
		parts = append(parts, entry)
		fmt.Printf("Not read: %s\n  %s\n", path, message)
	}
	record := func() {
		runNumber("parts", total)
		runNumber("partsRead", read)
		runNumber("partsFailed", failed)
		if o.ifExists {
			runNumber("partsMissing", missing)
		}
		runNumber("outputBytes", outputBytes)
		runData("parts", parts)
		if len(o.dirs.roots) > 0 {
			runData("truncated", skipped > 0)
			runData("skipped", skipped)
		}
	}

	var activityEvents []servwire.FileActivityEvent
	var activityQueries []string
	activitySeen := make(map[string]int)
	noteActivity := func(path, version string) {
		norm, ok := fileActivityLocalPath(path)
		if !ok {
			return
		}
		key := strings.ToLower(norm)
		if idx, seen := activitySeen[key]; seen {
			if activityEvents[idx].Version == "" && version != "" {
				activityEvents[idx].Version = version
			}
			return
		}
		activitySeen[key] = len(activityEvents)
		activityEvents = append(activityEvents, servwire.FileActivityEvent{
			Path:    norm,
			Action:  servwire.FileActivityActionRead,
			Version: version,
		})
		activityQueries = append(activityQueries, norm)
	}

	ahead := newReadTextAhead(o)
	defer ahead.stop()
	for i, target := range o.targets {
		if inspectStopped() {
			record()
			return errRunStopped
		}
		wanted := o.parts(target)
		f, loadErr := ahead.load(i, !wanted[0].sliced())
		if errors.Is(loadErr, errRunStopped) {
			record()
			return errRunStopped
		}
		overCap := false
		for _, part := range wanted {
			if loadErr != nil && o.ifExists && readTextMissing(loadErr) {
				missing++
				md := readTextMissingData(part, target.path)
				if mp, ok := md["path"].(string); ok {
					noteActivity(mp, versionTokenMissing)
				}
				parts = append(parts, md)
				continue
			}
			if loadErr != nil {
				overCap = overCap || jsonRefusalReason(loadErr) == reasonFileTooLarge
				fail(part, target.path, loadErr)
				if onPart != nil {
					onPart(i, target.path, loadErr)
				}
				continue
			}
			p, err := selectReadTextPart(f, part, left)
			if err != nil {
				overCap = overCap || jsonRefusalReason(err) == reasonFileTooLarge
				fail(part, f.path, err)
				if onPart != nil {
					onPart(i, f.path, err)
				}
				continue
			}
			left -= int64(p.size)
			outputBytes += p.size
			read++
			noteActivity(f.path, f.version)
			parts = append(parts, readTextPartData(f, p))
			printReadTextPart(f, part, p, "")
			if onPart != nil {
				onPart(i, f.path, nil)
			}
		}
		if overCap {
			skipped++
		}
	}
	if byPath := reportAndQueryFileActivity(activityEvents, activityQueries); len(byPath) > 0 {
		printedHint := make(map[string]bool)
		for _, entry := range parts {
			if _, hasErr := entry["error"]; hasErr {
				continue
			}
			path, _ := entry["path"].(string)
			peers := lookupFileActivityPeers(byPath, path)
			if len(peers) == 0 {
				continue
			}
			entry["otherSessions"] = peers
			ver, _ := entry["version"].(string)
			hint := formatOtherSessionHint(peers, ver)
			if hint != "" {
				entry["otherSessionHint"] = hint
				if !jsonOutputMode {
					key := strings.ToLower(path)
					if !printedHint[key] {
						printedHint[key] = true
						fmt.Printf("Other session (%s): %s\n", path, hint)
					}
				}
			}
		}
	}
	record()
	if len(o.dirs.roots) > 0 && skipped > 0 && !jsonOutputMode {
		fmt.Printf("Truncated: a cap left out %d file(s).\n", skipped)
	}

	if firstErr == nil {
		return nil
	}
	return &jsonRefusalError{
		code:        failureExitCode(firstErr),
		reason:      jsonRefusalReason(firstErr),
		allowOption: jsonRefusalAllowOption(firstErr),
		err:         fmt.Errorf("read-text: %d of %d parts were not read; first: %w", failed, total, firstErr),
	}
}
