//go:build windows

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"
)

// Read-only encoding-safe text file reader (FILEDO-0364):
//
//	filedo read-text <file> [--lines <from>-<to>] [--head <N>] [--tail <N>]
//	                 [--max-bytes <size>] [--encoding <name>] [--json] [nohist]

const (
	defaultReadTextMaxBytes int64 = 1 * 1024 * 1024
	hardReadTextMaxBytes    int64 = maxTextReplaceFileBytes // 64 MiB
	maxEncodingDetectSample       = 65536
)

type readTextOpts struct {
	target   string
	hasLines bool
	lineFrom int
	lineTo   int // 0 means open-ended to EOF when hasLines is true
	head     int
	tail     int
	maxBytes int64
	encoding string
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

func parseReadTextArgs(args []string) (*readTextOpts, error) {
	o := &readTextOpts{}
	endOpts := false
	var targets []string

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
			case "--lines", "-lines":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				from, to, err := parseReadTextLinesSpec(v)
				if err != nil {
					return nil, err
				}
				o.hasLines = true
				o.lineFrom = from
				o.lineTo = to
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
				return nil, exitClassf(10, "read-text: unknown option %q", tok)
			}
		}
		targets = append(targets, tok)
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

	if len(targets) == 0 {
		return nil, exitClassf(10, "read-text requires one file path: filedo read-text <file> [--lines <from>-<to>] [--head <N>] [--tail <N>] [--max-bytes <size>] [--encoding <name>] [--json]")
	}
	if len(targets) > 1 {
		return nil, exitClassf(10, "read-text takes one file path at a time (got %d)", len(targets))
	}
	o.target = targets[0]
	return o, nil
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
	var lines []string
	start := 0
	for i := 0; i < len(text); {
		if text[i] == '\r' {
			lines = append(lines, text[start:i])
			if i+1 < len(text) && text[i+1] == '\n' {
				i += 2
			} else {
				i++
			}
			start = i
		} else if text[i] == '\n' {
			lines = append(lines, text[start:i])
			i++
			start = i
		} else {
			i++
		}
	}
	if start < len(text) {
		lines = append(lines, text[start:])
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
	return runReadText(o, hl)
}

func runReadText(o *readTextOpts, hl *HistoryLogger) error {
	if inspectStopped() {
		fmt.Println("Stopped before starting.")
		return nil
	}

	norm, err := normalizeInspectTarget(o.target)
	if err != nil {
		return err
	}
	info, serr := inspectStat(norm)
	if serr != nil {
		return preRunError(fmt.Errorf("read-text: %q cannot be opened: %w", norm, serr))
	}
	if info.IsDir() {
		return exitClassf(10, "read-text: %q is a folder; pass a single text file path", norm)
	}

	maxBytes := o.maxBytes
	if maxBytes <= 0 {
		maxBytes = defaultReadTextMaxBytes
	}
	if maxBytes > hardReadTextMaxBytes {
		maxBytes = hardReadTextMaxBytes
	}
	hasSlice := o.hasLines || o.head > 0 || o.tail > 0

	runStep("read", fmt.Sprintf("Reading text file %s", norm))

	// 1. Cheap 8 KiB head probe to refuse binary files before loading large payloads.
	head, herr := readFileHeadProbe(norm, binaryHeadProbeBytes)
	if herr != nil {
		return herr
	}
	if bin, reason := detectReadTextBinary(norm, head, nil, o.encoding); bin {
		return &jsonRefusalError{
			code:   10,
			reason: reasonBinaryFile,
			err:    fmt.Errorf("read-text refused %q: binary file (%s)", norm, reason),
		}
	}

	// 2. Size-limit guard before reading the whole file into memory.
	if info.Size() > hardReadTextMaxBytes {
		return &jsonRefusalError{
			code:   10,
			reason: reasonFileTooLarge,
			err: fmt.Errorf("read-text refused %q: file size %s exceeds maximum readable limit %s",
				norm, formatBytesInt64(info.Size()), formatBytesInt64(hardReadTextMaxBytes)),
		}
	}
	if !hasSlice && info.Size() > maxBytes {
		return &jsonRefusalError{
			code:        10,
			reason:      reasonFileTooLarge,
			allowOption: "--max-bytes <size>",
			err: fmt.Errorf("read-text refused %q: file size %s exceeds limit %s (pass --max-bytes <size> or narrow with --lines/--head/--tail)",
				norm, formatBytesInt64(info.Size()), formatBytesInt64(maxBytes)),
		}
	}

	if inspectStopped() {
		return errRunStopped
	}

	raw, rerr := os.ReadFile(norm)
	if rerr != nil {
		return rerr
	}
	if bin, reason := detectReadTextBinary(norm, nil, raw, o.encoding); bin {
		return &jsonRefusalError{
			code:   10,
			reason: reasonBinaryFile,
			err:    fmt.Errorf("read-text refused %q: binary file (%s)", norm, reason),
		}
	}

	decoded, enc, detected, broken, derr := decodeReadTextBytes(norm, raw, o.encoding)
	if derr != nil {
		return derr
	}

	crlf, lf, cr, lineEndings, mixed, trailing, lineCount := countLineEndings(decoded)
	allLines := splitTextLines(decoded)
	selected, startLine, endLine, rangeTruncated := selectReadTextLines(allLines, o)
	joinedText := strings.Join(selected, "\n")

	if int64(len(joinedText)) > maxBytes {
		return &jsonRefusalError{
			code:        10,
			reason:      reasonFileTooLarge,
			allowOption: "--max-bytes <size>",
			err: fmt.Errorf("read-text refused %q: UTF-8 output size %s exceeds limit %s (raise --max-bytes <size> or narrow with --lines/--head/--tail)",
				norm, formatBytesInt64(int64(len(joinedText))), formatBytesInt64(maxBytes)),
		}
	}

	hasBroken := broken.Total() > 0

	runNumber("sizeBytes", info.Size())
	runNumber("totalLines", lineCount)
	runNumber("selectedLines", len(selected))
	runNumber("startLine", startLine)
	runNumber("endLine", endLine)
	runNumber("outputBytes", len(joinedText))
	runNumber("crlfCount", crlf)
	runNumber("lfCount", lf)
	runNumber("crCount", cr)

	runData("path", norm)
	runData("sizeBytes", info.Size())
	runData("encoding", enc)
	runData("encodingDetected", detected)
	runData("outputEncoding", "utf-8")
	runData("lineEndings", lineEndings)
	runData("mixed", mixed)
	runData("trailingNewline", trailing)
	runData("totalLines", lineCount)
	runData("startLine", startLine)
	runData("endLine", endLine)
	runData("selectedLines", len(selected))
	runData("truncated", rangeTruncated)
	runData("hasBroken", hasBroken)
	if hasBroken {
		runData("broken", broken)
	}
	runData("text", joinedText)
	runData("lines", selected)

	fmt.Printf("Read text: %s\n", norm)
	fmt.Printf("  Encoding: %s (BOM: %v) -> UTF-8\n", enc.Name, enc.BOM)
	fmt.Printf("  Line endings: %s (mixed: %v, trailing: %s, lines: %d)\n", lineEndings, mixed, trailing, lineCount)
	if hasSlice {
		if len(selected) == 0 {
			fmt.Printf("  Range: 0 lines selected of %d\n", lineCount)
		} else {
			fmt.Printf("  Range: lines %d-%d of %d (%d lines)\n", startLine, endLine, lineCount, len(selected))
		}
	}
	if hasBroken {
		fmt.Printf("  Broken characters: %s\n", broken.Describe())
	}
	fmt.Println("---")
	for _, line := range selected {
		fmt.Println(line)
	}
	return nil
}
