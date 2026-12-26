package structdata

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"filedo/fsx"

	"golang.org/x/sys/windows"
)

// defaultRetryLocked is how long a locked file is retried when the caller names no time.
const defaultRetryLocked = 10 * time.Second

// sampleBytes is how much of the head and the tail of an existing file is inspected.
const sampleBytes = 64 << 10

// ErrLocked is returned when another program kept the file locked for the whole retry time.
var ErrLocked = errors.New("file is locked by another writer")

// AppendOptions tunes AppendJSONL.
type AppendOptions struct {
	RetryLocked time.Duration // 0 means 10 s; negative means one attempt
	Encoding    string        // empty: what the file has, utf-8 for a new one
}

// compactRecord returns a record as one line of JSON, or refuses it.
func compactRecord(record []byte) (string, error) {
	record = bytes.TrimSpace(record)
	switch {
	case len(record) == 0:
		return "", fmt.Errorf("record is empty")
	case bytes.ContainsAny(record, "\r\n"):
		return "", fmt.Errorf("record spans several lines; a JSONL record is one line")
	case !utf8.Valid(record):
		return "", fmt.Errorf("record is not valid UTF-8")
	}
	var out bytes.Buffer
	if err := json.Compact(&out, record); err != nil {
		return "", fmt.Errorf("record is not valid JSON: %w", err)
	}
	return out.String(), nil
}

// retryLocked repeats op while it fails on a lock or a sharing conflict.
func retryLocked(ctx context.Context, limit time.Duration, op func() error) error {
	if limit == 0 {
		limit = defaultRetryLocked
	}
	deadline := time.Now().Add(limit)
	wait := time.Millisecond
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := op()
		if !errors.Is(err, windows.ERROR_LOCK_VIOLATION) && !errors.Is(err, windows.ERROR_SHARING_VIOLATION) &&
			!errors.Is(err, windows.ERROR_IO_PENDING) {
			return err
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%w: %w", ErrLocked, err)
		}
		select {
		case <-ctx.Done():
		case <-time.After(wait):
		}
		wait = min(wait*2, 20*time.Millisecond)
	}
}

// AppendJSONL appends records, each one line of JSON, under an exclusive lock and
// in one write, keeping the file's encoding and line ending. Every record is
// checked before the file is opened; the file is created when it does not exist.
func AppendJSONL(ctx context.Context, path string, opts AppendOptions, records ...[]byte) (err error) {
	if len(records) == 0 {
		return fmt.Errorf("no record to append")
	}
	lines := make([]string, len(records))
	for i, r := range records {
		if lines[i], err = compactRecord(r); err != nil {
			return err
		}
	}
	enc, _, err := resolveEncoding(opts.Encoding)
	if err != nil {
		return err
	}
	if err := CheckContent(path, []byte("{}")); err != nil { // refuses by extension
		return err
	}
	name, err := windows.UTF16PtrFromString(fsx.LongPath(path))
	if err != nil {
		return err
	}
	var handle windows.Handle
	err = retryLocked(ctx, opts.RetryLocked, func() (e error) {
		handle, e = windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE,
			windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_ALWAYS, windows.FILE_ATTRIBUTE_NORMAL, 0)
		return e
	})
	if err != nil {
		return fmt.Errorf("open %s: %w", path, err)
	}
	f := os.NewFile(uintptr(handle), path)
	defer func() {
		if cerr := f.Close(); err == nil {
			err = cerr
		}
	}()

	var overlapped windows.Overlapped
	err = retryLocked(ctx, opts.RetryLocked, func() error {
		return windows.LockFileEx(handle, windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY,
			0, math.MaxUint32, math.MaxUint32, &overlapped)
	})
	if err != nil {
		return fmt.Errorf("lock %s: %w", path, err)
	}
	defer func() {
		if uerr := windows.UnlockFileEx(handle, 0, math.MaxUint32, math.MaxUint32, &overlapped); err == nil {
			err = uerr
		}
	}()

	info, err := f.Stat()
	if err != nil {
		return err
	}
	size := info.Size()
	meta, eol, needEOL, err := inspectJSONL(f, path, size, enc)
	if err != nil {
		return err
	}
	text := strings.Join(lines, eol) + eol
	if needEOL {
		text = eol + text
	}
	out, err := EncodeBytes(text, meta)
	if err != nil {
		return err
	}
	if _, err := f.Seek(size, io.SeekStart); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	var written uint32
	err = windows.WriteFile(handle, out, &written, nil)
	if err == nil && int(written) != len(out) {
		err = io.ErrShortWrite
	}
	if err != nil {
		// Leave no half record behind.
		if terr := f.Truncate(size); terr != nil {
			return errors.Join(err, terr)
		}
		return fmt.Errorf("write %s: %w", path, err)
	}
	return windows.FlushFileBuffers(handle)
}

// inspectJSONL reads how an existing file is written. meta describes only the
// bytes to add: no line ending conversion, and a BOM only for a new UTF-16 file.
func inspectJSONL(f *os.File, path string, size int64, enc string) (meta FileMeta, eol string, needEOL bool, err error) {
	eol = "\n"
	if size == 0 {
		if enc == "" {
			enc = "utf-8"
		}
		return FileMeta{Encoding: enc, BOM: strings.HasPrefix(enc, "utf-16"), TrailingNewline: true}, eol, false, nil
	}
	head := make([]byte, min(size, sampleBytes))
	if _, err = f.ReadAt(head, 0); err != nil {
		return meta, eol, false, err
	}
	// An even offset keeps UTF-16 code units whole.
	tailAt := max(0, size-sampleBytes) &^ 1
	tail := make([]byte, size-tailAt)
	if _, err = f.ReadAt(tail, tailAt); err != nil {
		return meta, eol, false, err
	}
	if err = CheckContent(path, head); err != nil {
		return meta, eol, false, err
	}
	found, bomLen := "", 0
	switch {
	case bytes.HasPrefix(head, []byte{0xFF, 0xFE, 0, 0}), bytes.HasPrefix(head, []byte{0, 0, 0xFE, 0xFF}):
		return meta, eol, false, &BinaryError{Reason: "UTF-32 is not supported"}
	case bytes.HasPrefix(head, bomUTF8):
		found, bomLen = "utf-8", len(bomUTF8)
	case bytes.HasPrefix(head, bomUTF16LE):
		found, bomLen = "utf-16le", len(bomUTF16LE)
	case bytes.HasPrefix(head, bomUTF16BE):
		found, bomLen = "utf-16be", len(bomUTF16BE)
	}
	switch {
	case found != "" && enc != "" && enc != found:
		return meta, eol, false, fmt.Errorf("file has a %s byte order mark, encoding %s was requested", found, enc)
	case found != "":
		enc = found
	case strings.HasPrefix(enc, "utf-16"):
		return meta, eol, false, fmt.Errorf("file has no byte order mark, encoding %s was requested", enc)
	case enc == "":
		enc = "utf-8"
	}
	meta.Encoding, meta.TrailingNewline = enc, true

	body := head[bomLen:]
	newline := []byte{'\n'}
	switch enc {
	case "utf-16le":
		newline = []byte{'\n', 0}
	case "utf-16be":
		newline = []byte{0, '\n'}
	}
	if strings.HasPrefix(enc, "utf-16") {
		if size%2 != 0 {
			return meta, eol, false, &BinaryError{Reason: "UTF-16 file has an odd number of bytes"}
		}
		if bytes.Contains(body, pairOf(enc, '\r', '\n')) {
			eol = "\r\n"
		}
	} else {
		if found, _ := detectEOL(string(body)); found == "\r\n" {
			eol = found
		}
		if enc == "utf-8" {
			sample := tail
			// The sample may start inside a character.
			for tailAt > 0 && len(sample) > 0 && !utf8.RuneStart(sample[0]) {
				sample = sample[1:]
			}
			if !utf8.Valid(sample) {
				return meta, eol, false, &BinaryError{Reason: "not valid UTF-8; name its encoding explicitly"}
			}
		}
	}
	needEOL = size > int64(bomLen) && !bytes.HasSuffix(tail, newline)
	return meta, eol, needEOL, nil
}

func pairOf(enc string, a, b byte) []byte {
	if enc == "utf-16be" {
		return []byte{0, a, 0, b}
	}
	return []byte{a, 0, b, 0}
}
