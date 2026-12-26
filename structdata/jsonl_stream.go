package structdata

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"syscall"
	"time"
	"unicode/utf8"

	"golang.org/x/text/encoding/unicode"
	"golang.org/x/text/transform"
)

// DefaultMaxLineBytes caps one JSONL line, so a corrupt file cannot exhaust memory.
const DefaultMaxLineBytes = 16 << 20

// JSONLReport is the result of ValidateJSONL.
type JSONLReport struct {
	TotalLines   int // blank lines included; they are neither valid nor damaged
	ValidLines   int
	DamagedCount int
	DamagedLines []int // the first damaged 1-based line numbers
}

// lockRetryReader waits out the short range lock of a concurrent AppendJSONL.
type lockRetryReader struct {
	ctx context.Context
	r   io.Reader
}

func (l lockRetryReader) Read(p []byte) (int, error) {
	const errLockViolation = syscall.Errno(33)
	deadline := time.Now().Add(defaultRetryLocked)
	for {
		if err := l.ctx.Err(); err != nil {
			return 0, err
		}
		n, err := l.r.Read(p)
		if n > 0 || !errors.Is(err, errLockViolation) || time.Now().After(deadline) {
			return n, err
		}
		select {
		case <-l.ctx.Done():
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// scanLines calls fn for every line without its line ending. A line longer than
// maxLine is skipped in bounded memory and reported with tooLong set. The slice
// is valid only during the call.
func scanLines(ctx context.Context, r io.Reader, maxLine int, fn func(number int, line []byte, tooLong bool)) error {
	if maxLine <= 0 {
		maxLine = DefaultMaxLineBytes
	}
	br := bufio.NewReaderSize(lockRetryReader{ctx, r}, 64<<10)
	head, err := br.Peek(3) // Peek consumes the error it returns
	if err != nil && err != io.EOF {
		return err
	}
	switch {
	case bytes.HasPrefix(head, bomUTF8):
		_, _ = br.Discard(len(bomUTF8))
	case bytes.HasPrefix(head, bomUTF16LE), bytes.HasPrefix(head, bomUTF16BE):
		decoder := unicode.UTF16(unicode.LittleEndian, unicode.ExpectBOM).NewDecoder()
		br = bufio.NewReaderSize(transform.NewReader(br, decoder), 64<<10)
	}
	var line []byte
	tooLong := false
	for number := 1; ; {
		if err := ctx.Err(); err != nil {
			return err
		}
		part, err := br.ReadSlice('\n')
		if err != nil && err != bufio.ErrBufferFull && err != io.EOF {
			return err
		}
		if !tooLong {
			// Two bytes of slack for the line ending, which is not counted.
			if len(line)+len(part) > maxLine+2 {
				tooLong, line = true, line[:0]
			} else {
				line = append(line, part...)
			}
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		if len(line) > 0 || tooLong {
			text := bytes.TrimSuffix(bytes.TrimSuffix(line, []byte{'\n'}), []byte{'\r'})
			fn(number, text, tooLong || len(text) > maxLine)
			number++
		}
		line, tooLong = line[:0], false
		if err == io.EOF {
			return ctx.Err()
		}
	}
}

// parseLine returns the value of one line: nil and true for a blank line, nil and
// false for a damaged one.
func parseLine(line []byte, tooLong bool) (*JSONNode, bool) {
	if tooLong {
		return nil, false
	}
	if len(bytes.TrimSpace(line)) == 0 {
		return nil, true
	}
	if !utf8.Valid(line) {
		return nil, false
	}
	doc, err := ParseJSON(string(line))
	if err != nil {
		return nil, false
	}
	return doc.Root, true
}

// ValidateJSONL checks every line of a JSONL stream, going on past damaged ones.
// maxLine optionally replaces DefaultMaxLineBytes.
func ValidateJSONL(ctx context.Context, r io.Reader, maxLine ...int) (*JSONLReport, error) {
	limit := 0
	if len(maxLine) > 0 {
		limit = maxLine[0]
	}
	rep := &JSONLReport{}
	err := scanLines(ctx, r, limit, func(number int, line []byte, tooLong bool) {
		rep.TotalLines = number
		node, ok := parseLine(line, tooLong)
		switch {
		case !ok:
			rep.DamagedCount++
			if len(rep.DamagedLines) < damagedSample {
				rep.DamagedLines = append(rep.DamagedLines, number)
			}
		case node != nil:
			rep.ValidLines++
		}
	})
	if err != nil {
		return nil, err
	}
	return rep, nil
}

// QueryJSONL queries a JSONL stream without holding the file in memory. Without a
// sort field and with a limit or a tail, only that many rows are kept; a sort of
// all rows or Limit 0 keeps every match. It writes no temporary files.
func QueryJSONL(ctx context.Context, r io.Reader, opts QueryOptions) (*QueryResult, error) {
	if opts.Path != "" {
		return nil, fmt.Errorf("a row path is not supported for JSONL")
	}
	c, err := newCollector(opts)
	if err != nil {
		return nil, err
	}
	err = scanLines(ctx, r, opts.MaxLineBytes, func(number int, line []byte, tooLong bool) {
		node, ok := parseLine(line, tooLong)
		switch {
		case !ok:
			c.damaged(number)
		case node != nil:
			c.add(node)
		}
	})
	if err != nil {
		return nil, err
	}
	return c.result(), nil
}
