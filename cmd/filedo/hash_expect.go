//go:build windows

package main

import (
	"bufio"
	"bytes"
	"cmp"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"filedo/fsx"
)

// The expected sums of `hash --expect-from` and the CRLF folding of `--eol lf`
// (FILEDO-1610).

// lfWriter passes what it is given to w with every CRLF pair as one LF. A CR
// that ends a write waits for the next one; flush hands over a last one.
type lfWriter struct {
	w  io.Writer
	cr bool
}

func (l *lfWriter) Write(p []byte) (int, error) {
	total := len(p)
	for len(p) > 0 {
		if l.cr {
			l.cr = false
			if p[0] != '\n' {
				l.flushCR()
			}
		}
		i := bytes.IndexByte(p, '\r')
		if i < 0 {
			if _, err := l.w.Write(p); err != nil {
				return 0, err
			}
			break
		}
		if _, err := l.w.Write(p[:i]); err != nil {
			return 0, err
		}
		l.cr, p = true, p[i+1:]
	}
	return total, nil
}

func (l *lfWriter) flushCR() { _, _ = l.w.Write([]byte{'\r'}) }

func (l *lfWriter) flush() {
	if l.cr {
		l.cr = false
		l.flushCR()
	}
}

// absoluteHashItem spells a path the way the items of a list file are spelled.
func absoluteHashItem(path string) (string, error) {
	if len(path) == 2 && isDriveLetter(path[0]) && path[1] == ':' {
		return path + `\`, nil
	}
	return fsx.Abs(path)
}

func absoluteHashItems(paths []string) ([]string, error) {
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		abs, err := absoluteHashItem(p)
		if err != nil {
			return nil, fmt.Errorf("hash: cannot resolve %q: %w", p, err)
		}
		out = append(out, abs)
	}
	return out, nil
}

type hashExpectation struct {
	path string
	hash string
}

func hashExpectKey(path string) string { return strings.ToLower(filepath.Clean(path)) }

// loadExpected reads --expect-from: one "<checksum>  <path>" per line, the
// shape --write makes, with a path resolved as a command-line one is. Blank
// lines and # comments are skipped; - is standard input.
func (o *hashOpts) loadExpected() error {
	var data []byte
	var err error
	if o.expectFrom == itemsFromStdin {
		if jsonOutputMode && itemsStdin == os.Stdin && itemsStdinIsTerminal() {
			return exitClassf(10, "--expect-from - cannot read standard input from an interactive console in --json mode; pipe the list in or pass a file")
		}
		data, err = io.ReadAll(io.LimitReader(itemsStdin, itemsFileMaxBytes+1))
	} else {
		var f *os.File
		if f, err = inspectOpen(o.expectFrom); err == nil {
			data, err = io.ReadAll(io.LimitReader(f, itemsFileMaxBytes+1))
			f.Close()
		}
	}
	if err != nil {
		return preRunError(fmt.Errorf("cannot read the expected checksums %q: %w", o.expectFrom, err))
	}
	if len(data) > itemsFileMaxBytes {
		return exitClassf(10, "the expected checksums %q are too large", o.expectFrom)
	}

	o.expected = map[string]hashExpectation{}
	algo := ""
	if o.algoSet {
		algo = o.algo
	}
	sc := bufio.NewScanner(bytes.NewReader(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))))
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for line := 1; sc.Scan(); line++ {
		text := strings.TrimSpace(sc.Text())
		if text == "" || strings.HasPrefix(text, "#") {
			continue
		}
		at := strings.IndexAny(text, " \t")
		if at <= 0 || !isHexString(text[:at]) {
			return exitClassf(10, "--expect-from line %d: expected '<checksum>  <path>'", line)
		}
		sum, rest := text[:at], strings.TrimLeft(text[at:], " \t")
		rest = strings.TrimPrefix(rest, "*")
		if len(rest) >= 2 && rest[0] == '"' && rest[len(rest)-1] == '"' {
			rest = rest[1 : len(rest)-1]
		}
		lineAlgo := algoFromHexLen(len(sum))
		if lineAlgo == "" || (algo != "" && algo != lineAlgo) {
			return exitClassf(10, "--expect-from line %d: a checksum of %d characters is not %s", line, len(sum), strings.ToUpper(cmp.Or(algo, "a known algorithm")))
		}
		algo = lineAlgo
		if rest == "" {
			return exitClassf(10, "--expect-from line %d: missing file path", line)
		}
		abs, err := absoluteHashItem(rest)
		if err != nil {
			return exitClassf(10, "--expect-from line %d: cannot resolve %q: %v", line, rest, err)
		}
		sum = formatHashHex(algo, sum)
		key := hashExpectKey(abs)
		if prev, ok := o.expected[key]; ok && prev.hash != sum {
			return exitClassf(10, "--expect-from line %d: %q is given two different checksums", line, rest)
		}
		o.expected[key] = hashExpectation{path: abs, hash: sum}
	}
	if err := sc.Err(); err != nil {
		return exitClassf(10, "--expect-from cannot be read: %v", err)
	}
	if len(o.expected) == 0 {
		return exitClassf(10, "--expect-from %q holds no checksums", o.expectFrom)
	}
	o.algo, o.algoSet = algo, true
	return nil
}

// judgeExpected compares the hashed files with --expect-from, adds what it
// found to the answer and returns how many files did not match: a different
// sum, a sum for a file that was not hashed, or a file with no sum. A file the
// run could not read is left to the incomplete answer.
func (o *hashOpts) judgeExpected(entries []hashFileEntry, unreadable []unreadableEntry, paths map[string]string, data map[string]interface{}) int64 {
	mismatched := []hashDiffEntry{}
	missing := []string{}
	unexpected := []string{}
	seen := map[string]bool{}
	for _, u := range unreadable {
		full := u.Path
		if p, ok := paths[u.Path]; ok {
			full = p
		}
		seen[hashExpectKey(full)] = true
	}
	var matched int64
	for _, e := range entries {
		key := hashExpectKey(e.FullPath)
		seen[key] = true
		want, ok := o.expected[key]
		switch {
		case !ok:
			unexpected = append(unexpected, e.FullPath)
			runDefect("checksum-unexpected", "no expected checksum for "+e.FullPath, map[string]interface{}{"path": e.FullPath, "actual": e.Hash})
		case !strings.EqualFold(want.hash, e.Hash):
			mismatched = append(mismatched, hashDiffEntry{Path: e.FullPath, Expected: want.hash, Actual: e.Hash})
			runDefect("checksum-mismatch", "checksum differs: "+e.FullPath,
				map[string]interface{}{"path": e.FullPath, "expected": want.hash, "actual": e.Hash})
		default:
			matched++
		}
	}
	for key, want := range o.expected {
		if !seen[key] {
			missing = append(missing, want.path)
		}
	}
	sort.Strings(missing)
	for _, path := range missing {
		runDefect("checksum-missing", "expected a checksum of "+path+", which was not hashed", map[string]interface{}{"path": path})
	}
	runNumber("matchedFiles", matched)
	runNumber("differedFiles", int64(len(mismatched)))
	runNumber("missingFiles", int64(len(missing)))
	runNumber("unexpectedFiles", int64(len(unexpected)))
	data["mismatched"], data["missing"], data["unexpected"] = mismatched, missing, unexpected
	for _, d := range mismatched {
		fmt.Printf("  DIFFERS: %s (expected %s, got %s)\n", d.Path, d.Expected, d.Actual)
	}
	for _, p := range missing {
		fmt.Printf("  MISSING: %s\n", p)
	}
	for _, p := range unexpected {
		fmt.Printf("  NO EXPECTED SUM: %s\n", p)
	}
	return int64(len(mismatched) + len(missing) + len(unexpected))
}
