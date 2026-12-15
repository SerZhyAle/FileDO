//go:build windows

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
)

const reasonVerifyMismatch = "verify-mismatch"

type verifyMismatchError struct {
	err          error
	path         string
	expectedSize int64
	actualSize   int64
}

func (e *verifyMismatchError) Error() string {
	if e.path != "" {
		return fmt.Sprintf("%s: %v", e.path, e.err)
	}
	return e.err.Error()
}

func (e *verifyMismatchError) Unwrap() error {
	return e.err
}

func isVerifyMismatch(err error) bool {
	var vm *verifyMismatchError
	return errors.As(err, &vm)
}

type verifyReadResult struct {
	SHA256     [sha256.Size]byte
	Size       int64
	Unbuffered bool
}

var verifyBufferedNoteOnce sync.Once

func noteBufferedFallback() {
	verifyBufferedNoteOnce.Do(func() {
		const msg = "verified mode: target volume refused FILE_FLAG_NO_BUFFERING; falling back to buffered read-back verification"
		EmitNoteEvent(msg)
		if !jsonOutputMode {
			fmt.Println("Note:", msg)
		}
	})
}

// hashFileUnbuffered opens path via openForVerify (FILE_FLAG_NO_BUFFERING)
// and computes its SHA-256 digest and on-disk byte count.
func hashFileUnbuffered(ctx context.Context, path string) (verifyReadResult, error) {
	if ctx != nil && ctx.Err() != nil {
		return verifyReadResult{}, errRunStopped
	}
	if runStopRequested() {
		return verifyReadResult{}, errRunStopped
	}
	r, err := openForVerify(path)
	if err != nil {
		return verifyReadResult{}, err
	}
	defer r.Close()

	size := r.Size()
	unbuf := r.Unbuffered()
	if size == 0 {
		return verifyReadResult{
			SHA256:     sha256.Sum256(nil),
			Size:       0,
			Unbuffered: unbuf,
		}, nil
	}

	chunkSize := scaledBufferSize(1<<20, 4<<20, 256<<10)
	if int64(chunkSize) > size {
		chunkSize = int(size)
	}
	if chunkSize < 4096 {
		chunkSize = 4096
	}
	buf := make([]byte, chunkSize)
	h := sha256.New()

	var off int64
	for off < size {
		if ctx != nil && ctx.Err() != nil {
			return verifyReadResult{}, errRunStopped
		}
		if runStopRequested() {
			return verifyReadResult{}, errRunStopped
		}
		toRead := len(buf)
		if rem := size - off; rem < int64(toRead) {
			toRead = int(rem)
		}
		n, rerr := r.ReadAt(buf[:toRead], off)
		if n > 0 {
			_, _ = h.Write(buf[:n])
			off += int64(n)
		}
		if rerr != nil {
			if rerr == io.EOF {
				break
			}
			return verifyReadResult{}, rerr
		}
		if n == 0 {
			break
		}
	}

	var sum [sha256.Size]byte
	copy(sum[:], h.Sum(nil))
	return verifyReadResult{
		SHA256:     sum,
		Size:       off,
		Unbuffered: unbuf,
	}, nil
}

// verifyWrittenFile reads path back past the OS cache and compares size and
// SHA-256 against what was written. Mismatch records a verify-mismatch defect.
func verifyWrittenFile(ctx context.Context, path string, expected [sha256.Size]byte, expectedSize int64) error {
	res, err := hashFileUnbuffered(ctx, path)
	if err != nil {
		return err
	}
	if !res.Unbuffered {
		noteBufferedFallback()
	}
	if res.Size != expectedSize || res.SHA256 != expected {
		msg := fmt.Sprintf("read-back verification mismatch: expected %d bytes (%s), got %d bytes (%s)",
			expectedSize, hex.EncodeToString(expected[:6]),
			res.Size, hex.EncodeToString(res.SHA256[:6]))
		defErr := recordedDefect(reasonVerifyMismatch, msg, map[string]interface{}{
			"expectedSize": expectedSize,
			"actualSize":   res.Size,
			"unbuffered":   res.Unbuffered,
		})
		return &verifyMismatchError{
			err:          defErr,
			path:         path,
			expectedSize: expectedSize,
			actualSize:   res.Size,
		}
	}
	return nil
}

func verifyWrittenFileHex(ctx context.Context, path, expectedHex string, expectedSize int64) error {
	raw, err := hex.DecodeString(strings.TrimSpace(expectedHex))
	if err != nil || len(raw) != sha256.Size {
		return fmt.Errorf("invalid expected sha256 digest %q", expectedHex)
	}
	var sum [sha256.Size]byte
	copy(sum[:], raw)
	return verifyWrittenFile(ctx, path, sum, expectedSize)
}

func hashFileBufferedSHA256(ctx context.Context, path string) ([sha256.Size]byte, int64, error) {
	var zero [sha256.Size]byte
	r, err := openBufferedForVerify(path)
	if err != nil {
		return zero, 0, err
	}
	defer r.Close()

	size := r.Size()
	if size == 0 {
		return sha256.Sum256(nil), 0, nil
	}
	buf := make([]byte, scaledBufferSize(1<<20, 4<<20, 256<<10))
	h := sha256.New()
	var off int64
	for off < size {
		if ctx != nil && ctx.Err() != nil {
			return zero, 0, errRunStopped
		}
		if runStopRequested() {
			return zero, 0, errRunStopped
		}
		toRead := len(buf)
		if rem := size - off; rem < int64(toRead) {
			toRead = int(rem)
		}
		n, rerr := r.ReadAt(buf[:toRead], off)
		if n > 0 {
			_, _ = h.Write(buf[:n])
			off += int64(n)
		}
		if rerr != nil {
			if rerr == io.EOF {
				break
			}
			return zero, 0, rerr
		}
		if n == 0 {
			break
		}
	}
	if off != size {
		return zero, off, fmt.Errorf("short read while hashing %q: got %d of %d bytes", path, off, size)
	}
	var sum [sha256.Size]byte
	copy(sum[:], h.Sum(nil))
	return sum, size, nil
}

type countingHashWriter struct {
	w io.Writer
	h io.Writer
	n *int64
}

func (c *countingHashWriter) Write(p []byte) (int, error) {
	nw, err := c.w.Write(p)
	if nw > 0 {
		_, _ = c.h.Write(p[:nw])
		*c.n += int64(nw)
	}
	return nw, err
}
