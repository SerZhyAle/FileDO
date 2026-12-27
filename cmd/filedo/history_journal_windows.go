//go:build windows

package main

// The deferred history journal (FILEDO-1761): a run appends one line to
// history.pending.jsonl, and a later fold moves the lines into history.json in
// one flushed write.

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"filedo/statedir"
)

const (
	historyPendingName  = "history.pending.jsonl"
	historyFoldInterval = 10 * time.Second
	historyFoldMaxBytes = 512 * 1024

	historyFoldPrefix = "history.pending."
	historyFoldSuffix = ".fold"

	// historyOpenWait is how long a journal held by another process is waited for.
	historyOpenWait = 2 * time.Second
)

// CreateFileW is called directly: windows.CreateFile drops the last error of a
// successful call, which tells a new file from an existing one.
var procHistoryCreateFile = windows.NewLazySystemDLL("kernel32.dll").NewProc("CreateFileW")

// openHistoryJournal is CreateFileW with a short back-off while the file is
// shared in a way that refuses this open. existed is meaningful for OPEN_ALWAYS.
func openHistoryJournal(path string, access, share, disposition uint32) (h windows.Handle, existed bool, err error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return windows.InvalidHandle, false, err
	}
	deadline := time.Now().Add(historyOpenWait)
	for pause := time.Millisecond; ; pause = min(2*pause, 8*time.Millisecond) {
		r, _, lastErr := procHistoryCreateFile.Call(uintptr(unsafe.Pointer(name)), uintptr(access), uintptr(share), 0,
			uintptr(disposition), uintptr(windows.FILE_ATTRIBUTE_NORMAL), 0)
		if h = windows.Handle(r); h != windows.InvalidHandle {
			return h, errors.Is(lastErr, windows.ERROR_ALREADY_EXISTS), nil
		}
		if !errors.Is(lastErr, windows.ERROR_SHARING_VIOLATION) || time.Now().After(deadline) {
			return h, false, &os.PathError{Op: "open", Path: path, Err: lastErr}
		}
		time.Sleep(pause)
	}
}

// appendPendingHistory adds one line to the journal beside historyFile, without
// a flush. due reports that the journal is old or big enough to be folded.
func appendPendingHistory(historyFile string, entry HistoryEntry) (due bool, err error) {
	line, err := json.Marshal(entry)
	if err != nil {
		return false, err
	}
	line = append(line, '\n')
	path := filepath.Join(filepath.Dir(historyFile), historyPendingName)
	// No FILE_SHARE_DELETE: the file cannot be renamed away under a writer.
	h, existed, err := openHistoryJournal(path, windows.FILE_APPEND_DATA|windows.FILE_WRITE_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, windows.OPEN_ALWAYS)
	if err != nil {
		return false, err
	}
	defer windows.CloseHandle(h)
	if !existed {
		// NTFS tunneling gives a name reused within 15 s its old creation time.
		now := windows.NsecToFiletime(time.Now().UnixNano())
		if err := windows.SetFileTime(h, &now, nil, nil); err != nil {
			return false, &os.PathError{Op: "set creation time", Path: path, Err: err}
		}
	}
	var n uint32
	if err := windows.WriteFile(h, line, &n, nil); err != nil {
		return false, &os.PathError{Op: "write", Path: path, Err: err}
	}
	if int(n) != len(line) {
		return false, fmt.Errorf("%s: short write (%d of %d bytes)", path, n, len(line))
	}
	if !existed {
		return false, nil
	}
	var fi windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &fi); err != nil {
		return false, nil // the line is written; a later run asks again
	}
	age := time.Since(time.Unix(0, fi.CreationTime.Nanoseconds()))
	size := int64(fi.FileSizeHigh)<<32 | int64(fi.FileSizeLow)
	return age >= historyFoldInterval || size >= historyFoldMaxBytes, nil
}

// foldPendingHistory moves the journal, the leftovers of an interrupted fold and
// extra into history.json. Without force it does so only when a fold is due.
func foldPendingHistory(historyFile string, extra *HistoryEntry, force bool) error {
	unlock, err := statedir.Lock(historyFile, 5*time.Second)
	if err != nil {
		return err
	}
	defer unlock()

	dir := filepath.Dir(historyFile)
	leftovers, err := historyFoldFiles(dir)
	if err != nil {
		return err
	}
	pending := filepath.Join(dir, historyPendingName)
	if !force && len(leftovers) == 0 {
		due, err := historyPendingDue(pending)
		if err != nil {
			return err
		}
		if !due && extra == nil {
			return nil
		}
	}
	// With extra or leftovers in hand a busy journal waits for the next fold.
	if err := drainPendingHistory(pending); err != nil && extra == nil && len(leftovers) == 0 {
		return err
	}

	folds, err := historyFoldFiles(dir)
	if err != nil {
		return err
	}
	// A fold that died after writing history.json left its file behind: its
	// entries are already there. Only those files are checked for that.
	var old, fresh []HistoryEntry
	for _, name := range folds {
		data, err := statedir.ReadFile(filepath.Join(dir, name))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if slices.Contains(leftovers, name) {
			old = append(old, parseHistoryLines(data)...)
		} else {
			fresh = append(fresh, parseHistoryLines(data)...)
		}
	}

	data, rerr := statedir.ReadFile(historyFile)
	if rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
		return fmt.Errorf("history.json could not be read, the pending entries stay: %w", rerr)
	}
	entries := append(missingFromHistory(data, old), fresh...)
	if extra != nil {
		entries = append(entries, *extra)
	}
	if len(entries) > 0 {
		if err := writeFoldedHistory(historyFile, data, entries); err != nil {
			return err
		}
	}
	for _, name := range folds {
		// One that stays is recognized as already folded next time.
		_ = os.Remove(filepath.Join(dir, name))
	}
	return nil
}

// writeFoldedHistory writes the text of history.json with entries added to it.
// A text that does not parse is set aside first (CLI-16).
func writeFoldedHistory(historyFile string, data []byte, entries []HistoryEntry) error {
	limit := historyLimit()
	out, ok, err := appendManyToHistoryBytes(data, entries, limit)
	if err != nil {
		return err
	}
	if !ok {
		var history []HistoryEntry
		if len(bytes.TrimSpace(data)) > 0 {
			if uerr := json.Unmarshal(data, &history); uerr != nil {
				kept := historyFile + ".corrupt-" + time.Now().Format("20060102-150405")
				if rerr := os.Rename(historyFile, kept); rerr != nil {
					return fmt.Errorf("history.json does not parse (%v) and could not be set aside: %w", uerr, rerr)
				}
				fmt.Fprintf(os.Stderr, "Warning: history.json did not parse (%v); kept it as %s and started a new one.\n", uerr, kept)
				history = nil
			}
		}
		history = append(history, entries...)
		if len(history) > limit {
			history = history[len(history)-limit:]
		}
		if out, err = json.MarshalIndent(history, "", "  "); err != nil {
			return err
		}
	}
	return statedir.WriteFileAtomic(historyFile, out, 0o644)
}

// historyPendingDue says whether the journal is big or old enough to be folded.
func historyPendingDue(pending string) (bool, error) {
	data, err := statedir.ReadFile(pending)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if len(data) >= historyFoldMaxBytes {
		return true, nil
	}
	for line := range bytes.Lines(data) {
		if entry, ok := parseHistoryLine(line); ok {
			return time.Since(entry.Timestamp) >= historyFoldInterval, nil
		}
	}
	return false, nil
}

// drainPendingHistory renames the journal to a .fold file of its own. The
// exclusive open succeeds only when no writer is in it.
func drainPendingHistory(pending string) error {
	h, _, err := openHistoryJournal(pending, windows.GENERIC_READ|windows.DELETE, 0, windows.OPEN_EXISTING)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	target, err := filepath.Abs(filepath.Join(filepath.Dir(pending),
		fmt.Sprintf("%s%d-%d%s", historyFoldPrefix, os.Getpid(), time.Now().UnixNano(), historyFoldSuffix)))
	if err != nil {
		return err
	}
	name, err := windows.UTF16FromString(target)
	if err != nil {
		return err
	}
	// FILE_RENAME_INFO; the name runs past the end of the struct.
	type renameInfo struct {
		replaceIfExists uint32
		rootDirectory   windows.Handle
		fileNameLength  uint32
		fileName        [1]uint16
	}
	offset := int(unsafe.Offsetof(renameInfo{}.fileName))
	size := max(offset+2*len(name), int(unsafe.Sizeof(renameInfo{})))
	words := make([]uint64, (size+7)/8) // aligned for the handle
	buf := unsafe.Slice((*byte)(unsafe.Pointer(&words[0])), 8*len(words))
	(*renameInfo)(unsafe.Pointer(&words[0])).fileNameLength = uint32(2 * (len(name) - 1))
	copy(unsafe.Slice((*uint16)(unsafe.Pointer(&buf[offset])), len(name)), name)
	if err := windows.SetFileInformationByHandle(h, windows.FileRenameInfo, &buf[0], uint32(len(buf))); err != nil {
		return &os.PathError{Op: "rename", Path: pending, Err: err}
	}
	return nil
}

// historyFoldFiles names the .fold files in dir, the oldest rename first.
func historyFoldFiles(dir string) ([]string, error) {
	all, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range all {
		if n := e.Name(); strings.HasPrefix(n, historyFoldPrefix) && strings.HasSuffix(n, historyFoldSuffix) {
			names = append(names, n)
		}
	}
	stamp := func(n string) int64 {
		_, ns, _ := strings.Cut(strings.TrimSuffix(strings.TrimPrefix(n, historyFoldPrefix), historyFoldSuffix), "-")
		v, _ := strconv.ParseInt(ns, 10, 64)
		return v
	}
	slices.SortStableFunc(names, func(a, b string) int { return cmp.Compare(stamp(a), stamp(b)) })
	return names, nil
}

// parseHistoryLine reads one journal line. A line cut short by a power cut has
// the next entry glued to it: that entry is still read.
func parseHistoryLine(line []byte) (entry HistoryEntry, ok bool) {
	line = bytes.TrimSpace(line)
	if len(line) == 0 {
		return entry, false
	}
	if line[0] == '{' && json.Unmarshal(line, &entry) == nil {
		return entry, true
	}
	if i := bytes.LastIndex(line, []byte(`{"timestamp":`)); i > 0 {
		entry = HistoryEntry{}
		if json.Unmarshal(line[i:], &entry) == nil {
			return entry, true
		}
	}
	return HistoryEntry{}, false
}

func parseHistoryLines(data []byte) (entries []HistoryEntry) {
	for line := range bytes.Lines(data) {
		if entry, ok := parseHistoryLine(line); ok {
			entries = append(entries, entry)
		}
	}
	return entries
}

// missingFromHistory returns the entries the text of history.json does not hold.
func missingFromHistory(data []byte, entries []HistoryEntry) (missing []HistoryEntry) {
	for _, entry := range entries {
		item, err := json.MarshalIndent(entry, "  ", "  ")
		if err != nil || !bytes.Contains(data, item) {
			missing = append(missing, entry)
		}
	}
	return missing
}

// readMergedHistory is history.json with the entries not folded into it yet. It
// takes no lock and writes nothing. It reads once more when a fold ran meanwhile.
func readMergedHistory(historyFile string) ([]HistoryEntry, error) {
	stamp := func() string {
		s := ""
		if fi, err := os.Stat(historyFile); err == nil {
			s = fmt.Sprintf("%d %d", fi.ModTime().UnixNano(), fi.Size())
		}
		names, _ := historyFoldFiles(filepath.Dir(historyFile))
		return s + " " + strings.Join(names, " ")
	}
	before := stamp()
	history, err := readHistoryOnce(historyFile)
	if stamp() != before {
		return readHistoryOnce(historyFile)
	}
	return history, err
}

func readHistoryOnce(historyFile string) ([]HistoryEntry, error) {
	dir := filepath.Dir(historyFile)
	read := func(path string) ([]byte, error) {
		data, err := statedir.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return data, err
	}
	data, err := read(historyFile)
	if err != nil {
		return nil, err
	}
	var history []HistoryEntry
	if len(bytes.TrimSpace(data)) > 0 {
		if err := json.Unmarshal(data, &history); err != nil {
			return nil, fmt.Errorf("history.json does not parse: %w", err)
		}
	}
	folds, err := historyFoldFiles(dir)
	if err != nil {
		return nil, err
	}
	for _, name := range folds {
		lines, err := read(filepath.Join(dir, name))
		if err != nil {
			return nil, err
		}
		history = append(history, missingFromHistory(data, parseHistoryLines(lines))...)
	}
	lines, err := read(filepath.Join(dir, historyPendingName))
	if err != nil {
		return nil, err
	}
	history = append(history, parseHistoryLines(lines)...)
	if limit := historyLimit(); len(history) > limit {
		history = history[len(history)-limit:]
	}
	return history, nil
}
