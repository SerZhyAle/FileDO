package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"filedo/callstat"
	"filedo/fsx"

	"golang.org/x/term"
)

// The list file of items (FILEDO-0413). A selection of hundreds of files never
// fits the Windows command line (32,767 characters), so the verbs a file
// manager calls with a selection read their items from a UTF-8 file instead:
// one path per line. The flag follows FileDO's "<what>-from" habit (`from
// <list.lst>`, `--from <file>` on touch, `--plan-out`/`--detail-file` naming).

const itemsFromFlag = "--items-from"

// itemsFromStdin is the list-file value that means standard input, as in
// `write-text --writes-from -`. A file named - is still reached as .\-
const itemsFromStdin = "-"

// Tests swap both.
var (
	itemsStdin           io.Reader = os.Stdin
	itemsStdinIsTerminal           = func() bool { return term.IsTerminal(int(os.Stdin.Fd())) }
)

const (
	// itemsFileMaxBytes bounds the list file; a million long paths fit.
	itemsFileMaxBytes = 64 << 20
	// itemsFileMaxItems bounds the number of items one run takes.
	itemsFileMaxItems = 1_000_000
)

// itemsFromVerbs are the canonical verbs that take --items-from. The copy
// family takes many sources into one destination; move, delete and archive
// already take many items, so the list simply becomes their item list.
var itemsFromVerbs = map[string]bool{
	"copy": true, "fastcopy": true, "synccopy": true, "balanced": true,
	"maxcopy": true, "smartcopy": true, "safecopy": true,
	"move": true, "delete": true, "archive": true, "mkdir": true,
	"hash": true, "secure": true, "wipe": true,
	"list": true, "exists": true, "read-text": true,
}

// itemsFromRequested reports whether args name the list-file flag before a
// "--" end-of-options marker.
func itemsFromRequested(args []string) bool {
	for _, a := range args {
		if a == "--" {
			return false
		}
		if isItemsFromToken(a) {
			return true
		}
	}
	return false
}

func isItemsFromToken(a string) bool {
	low := strings.ToLower(a)
	return low == itemsFromFlag || strings.HasPrefix(low, itemsFromFlag+"=")
}

// readItemsFile reads a list file: UTF-8 (a BOM is dropped), one path per line,
// CRLF or LF, blank lines skipped, surrounding spaces and one pair of double
// quotes removed. A relative path is taken from the current folder, the way
// the same path on the command line would be. Every item comes back absolute,
// so a path can never be mistaken for an option or a keyword (to, replace,
// del, level ..) of the verb it is handed to. The path - reads the same list
// from standard input.
func readItemsFile(path string) ([]string, error) {
	if strings.TrimSpace(path) == "" {
		return nil, exitClassf(10, "%s needs a list file: %s <file>", itemsFromFlag, itemsFromFlag)
	}
	if path == itemsFromStdin {
		return readItemsStdin()
	}
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, exitClassf(11, "the list file %s was not found", path)
		}
		return nil, fmt.Errorf("cannot read the list file %s: %w", path, err)
	}
	if info.IsDir() {
		return nil, exitClassf(10, "%s names a folder, not a list file: %s", itemsFromFlag, path)
	}
	if info.Size() > itemsFileMaxBytes {
		return nil, exitClassf(10, "the list file %s is %s; a list file holds at most %s", path, formatBytesInt64(info.Size()), formatBytesInt64(itemsFileMaxBytes))
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("cannot read the list file %s: %w", path, err)
	}
	return parseItemsList(path, data)
}

func readItemsStdin() ([]string, error) {
	if jsonOutputMode && itemsStdin == os.Stdin && itemsStdinIsTerminal() {
		return nil, exitClassf(10, "%s - cannot read standard input from an interactive console in --json mode; pipe the list in or pass a list file", itemsFromFlag)
	}
	// The time the caller takes to hand the list over is not this command's own.
	defer callstat.Start("stdin")()
	var buf bytes.Buffer
	chunk := make([]byte, 32*1024)
	for {
		if inspectStopped() {
			return nil, errRunStopped
		}
		n, rerr := itemsStdin.Read(chunk)
		if int64(buf.Len())+int64(n) > itemsFileMaxBytes {
			return nil, exitClassf(10, "the list on standard input is too large; a list holds at most %s", formatBytesInt64(itemsFileMaxBytes))
		}
		buf.Write(chunk[:n])
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return nil, fmt.Errorf("cannot read the list from standard input: %w", rerr)
		}
	}
	return parseItemsList("(standard input)", buf.Bytes())
}

func parseItemsList(path string, data []byte) ([]string, error) {
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	if len(data) >= 2 && ((data[0] == 0xFF && data[1] == 0xFE) || (data[0] == 0xFE && data[1] == 0xFF)) {
		return nil, exitClassf(10, "the list file %s is UTF-16; save it as UTF-8, one path per line", path)
	}
	if !utf8.Valid(data) {
		return nil, exitClassf(10, "the list file %s is not UTF-8 text; save it as UTF-8, one path per line", path)
	}
	var items []string
	for n, line := range strings.Split(string(data), "\n") {
		item := strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if len(item) >= 2 && item[0] == '"' && item[len(item)-1] == '"' {
			item = strings.TrimSpace(item[1 : len(item)-1])
		}
		if item == "" {
			continue
		}
		if strings.ContainsRune(item, 0) {
			return nil, exitClassf(10, "line %d of the list file %s holds a NUL character", n+1, path)
		}
		if len(items) >= itemsFileMaxItems {
			return nil, exitClassf(10, "the list file %s holds more than %d items", path, itemsFileMaxItems)
		}
		if !filepath.IsAbs(item) {
			// A bare drive letter followed by a colon means the drive root in
			// FileDO, never the drive's inherited working directory.
			if len(item) == 2 && isDriveLetter(item[0]) && item[1] == ':' {
				item += `\`
			} else {
				abs, err := fsx.Abs(item)
				if err != nil {
					return nil, fmt.Errorf("resolve list file %s line %d: %w", path, n+1, err)
				}
				item = abs
			}
		}
		items = append(items, item)
	}
	if len(items) == 0 {
		return nil, exitClassf(10, "the list file %s holds no items (one path per line)", path)
	}
	return items, nil
}

// expandItemsFrom replaces the one --items-from <file> in args with the items
// of the file, in place, so the items stand where the flag stood: before the
// destination of copy and move, among the targets of delete and archive.
// A verb that does not take a list file is refused, never handed the flag.
func expandItemsFrom(verb string, args []string) ([]string, error) {
	if !itemsFromRequested(args) {
		return args, nil
	}
	if !itemsFromVerbs[verb] {
		return nil, exitClassf(10, "%s does not take %s; see filedo commands for supported forms", verb, itemsFromFlag)
	}
	rest, items, _, at, err := extractItemsFrom(args)
	if err != nil {
		return nil, err
	}
	if verb == "read-text" {
		// A --lines behind a file belongs to that file only; put before the items it is for each of them.
		return append(rest, items...), nil
	}
	tail := rest[at:]
	if verb != "move" && verb != "delete" && verb != "archive" && verb != "list" && verb != "exists" && verb != "mkdir" {
		tail = dropToWord(tail)
	}
	out := make([]string, 0, len(rest)+len(items))
	out = append(out, rest[:at]...)
	out = append(out, items...)
	return append(out, tail...), nil
}

// dropToWord takes the word out of `copy --items-from <file> to <dst>`, which
// archive and move ask for or accept. A file named to stays the item it was.
func dropToWord(tail []string) []string {
	pos, extras := splitCopyPositionals(tail)
	if len(pos) < 2 || !strings.EqualFold(pos[len(pos)-2], "to") {
		return tail
	}
	toIdx := len(pos) - 2
	if _, err := os.Lstat(pos[toIdx]); err == nil {
		return tail
	}
	out := make([]string, 0, len(pos)-1+len(extras))
	out = append(out, pos[:toIdx]...)
	out = append(out, pos[toIdx+1])
	return append(out, extras...)
}

// Keep list items separate from options for verbs that own a selection.
func extractItemsFrom(args []string) (rest, items []string, listFile string, at int, err error) {
	out := make([]string, 0, len(args))
	seen := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			out = append(out, args[i:]...)
			break
		}
		if !isItemsFromToken(a) {
			out = append(out, a)
			continue
		}
		if seen {
			return nil, nil, "", 0, exitClassf(10, "%s is given twice; put every item into one list file", itemsFromFlag)
		}
		seen = true
		at = len(out)
		if eq := strings.IndexByte(a, '='); eq >= 0 {
			listFile = a[eq+1:]
		} else {
			if i+1 >= len(args) || args[i+1] == "--" || isItemsFromToken(args[i+1]) {
				return nil, nil, "", 0, exitClassf(10, "%s needs a list file: %s <file>", itemsFromFlag, itemsFromFlag)
			}
			i++
			listFile = args[i]
		}
	}
	items, err = readItemsFile(listFile)
	return out, items, listFile, at, err
}

func dispatchItemSelection(verb string, args []string, hl *HistoryLogger) error {
	options, items, listFile, _, err := extractItemsFrom(args[1:])
	if err != nil {
		beginRun(runActs, verb, "", args)
		return finishVerb(err, hl)
	}
	if err := refuseUnsupportedGuardrails(verb, activeGuardrails()); err != nil {
		beginRun(runActs, verb, listFile, args)
		return finishVerb(err, hl)
	}
	if err := refuseUnsupportedResume(verb, activeResume()); err != nil {
		beginRun(runActs, verb, listFile, args)
		return finishVerb(err, hl)
	}
	if verb == "hash" {
		if err := refuseAtomicOnReadOnly("hash", "hashing files is read-only"); err != nil {
			beginRun(runActs, verb, listFile, args)
			return finishVerb(err, hl)
		}
		return finishVerb(handleHashSelection(options, items, listFile, args, hl), hl)
	}

	hl.SetCommand(verb, listFile, verb)
	beginRun(runActs, verb, listFile, args)
	if isAtomicMode() {
		return finishVerb(refuseAtomicIrreversible(verb, "this operation does not support --atomic rollback"), hl)
	}
	if err := refusePlanOutUnsupported(verb); err != nil {
		return finishVerb(err, hl)
	}
	restoreModes, err := applyPendingRunModes(verb)
	if err != nil {
		return finishVerb(err, hl)
	}
	defer restoreModes()
	if verb == "secure" {
		if err := fdsecSecureTargets(listFile, items, options, hl); err != nil {
			reportFdsecError(fdsecHumanizeError(err), hl)
			return err
		}
		hl.SetSuccess()
		return nil
	}
	return finishVerb(wipeSelection(listFile, items, options), hl)
}

func itemSelectionKey(items []string) string {
	h := sha256.New()
	for _, path := range items {
		_, _ = h.Write([]byte(strings.ToLower(filepath.Clean(path))))
		_, _ = h.Write([]byte{0})
	}
	return "items:" + hex.EncodeToString(h.Sum(nil))
}

// A selected parent would also act on a separately selected child. Refuse
// the parent for destructive runs, including when the child itself is refused.
func selectedParents(items []string) map[string]bool {
	parents := make(map[string]bool)
	for _, path := range items {
		for p := filepath.Clean(path); ; {
			parent := filepath.Dir(p)
			if p == parent || parents[strings.ToLower(parent)] {
				break
			}
			parents[strings.ToLower(parent)] = true
			p = parent
		}
	}
	return parents
}
