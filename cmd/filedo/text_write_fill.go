//go:build windows

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"

	"filedo/fsx"
	"filedo/servwire"

	"golang.org/x/sys/windows"
)

// The sized forms of write-text (FILEDO-1858):
//
//	--fill <size>         the input repeated (zero bytes without input) up to size
//	--set-length <size>   the input as the start of a file of size, sparse where
//	                      the volume allows it
//
// Both stream into the staged file, so the size is not bound by the input limit.

const (
	fillChunkBytes = 1 << 20
	fsctlSetSparse = 0x000900C4
)

func (o *writeTextOpts) sized() bool { return o.hasFill || o.hasSetLength }

func (o *writeTextOpts) targetSize() int64 {
	if o.hasFill {
		return o.fill
	}
	return o.setLength
}

// checkSizedForms refuses what contradicts --fill and --set-length.
func (o *writeTextOpts) checkSizedForms() error {
	switch {
	case !o.sized():
		return nil
	case o.hasFill && o.hasSetLength:
		return exitClassf(10, "write-text: --fill and --set-length cannot be combined")
	case o.appendTo || o.hasAt || o.truncate || o.ifChanged || o.writesFrom != "":
		return exitClassf(10, "write-text: --fill and --set-length write a whole file and cannot be combined with --append, --at, --truncate, --if-changed or --writes-from")
	case o.hasFill && o.bom:
		return exitClassf(10, "write-text: --fill repeats the input and cannot be combined with --bom")
	}
	return nil
}

// sizedContent checks the size against the guardrail and the input, and returns
// the bytes to repeat or to start the file with.
func (o *writeTextOpts) sizedContent(payload []byte) ([]byte, error) {
	size := o.targetSize()
	if limit := activeGuardrails().MaxBytes; limit > 0 && size > limit {
		return nil, &jsonRefusalError{code: 10, reason: reasonFileTooLarge,
			err: fmt.Errorf("write-text refused: %s exceeds maximum limit %s", formatBytesInt64(size), formatBytesInt64(limit))}
	}
	if o.hasFill {
		if !o.hasText && !o.fromStdin {
			return []byte{0}, nil
		}
		if len(payload) == 0 && size > 0 {
			return nil, &jsonRefusalError{code: 10, reason: reasonBadArgument,
				err: errors.New("write-text: --fill cannot repeat empty input")}
		}
		return payload, nil
	}
	if int64(len(payload)) > size {
		return nil, &jsonRefusalError{code: 10, reason: reasonBadArgument,
			err: fmt.Errorf("write-text: the input of %d bytes is longer than --set-length %d", len(payload), size)}
	}
	return payload, nil
}

// writeSized puts the sized file in place in one step and reports it.
func (o *writeTextOpts) writeSized(abs string, payload []byte, sourceName string, existed bool) error {
	size := o.targetSize()
	written := int64(len(payload))
	sum := sha256.New()
	sparse := false
	write := func(partial *fsx.PartialFile) error {
		if o.hasSetLength {
			var returned uint32
			sparse = windows.DeviceIoControl(windows.Handle(partial.Fd()), fsctlSetSparse,
				nil, 0, nil, 0, &returned, nil) == nil
			if _, err := writeAllBytes(partial, payload); err != nil {
				return err
			}
			return partial.Truncate(size)
		}
		written = 0
		sum.Reset()
		if size == 0 {
			return nil
		}
		// A whole number of patterns, so every chunk continues the one before.
		chunk := bytes.Repeat(payload, max(1, fillChunkBytes/len(payload)))
		for written < size {
			if inspectStopped() {
				return errRunStopped
			}
			part := chunk[:min(int64(len(chunk)), size-written)]
			if _, err := writeAllBytes(partial, part); err != nil {
				return err
			}
			sum.Write(part)
			written += int64(len(part))
		}
		return nil
	}

	runStep("write", fmt.Sprintf("Writing file %s", abs))
	if err := writeTextStagedFunc(abs, write, o.replace, o.noFlush, writeTextBeforeCommit, writeTextRetry(abs, o.replace)); err != nil {
		return err
	}

	runUndo(false, "none", 0)
	runNumber("bytesWritten", written)
	runData("path", abs)
	runData("bytesWritten", written)
	runData("sizeBytes", size)
	runData("source", sourceName)
	runData("created", !existed)
	runData("replaced", existed)
	runData("appended", false)
	if o.hasSetLength {
		runData("sparse", sparse)
		recordFileActivityTouch(servwire.FileActivityActionWrite, abs, "")
		fmt.Printf("Wrote %d bytes to %s, length %d bytes, sparse: %v\n", written, abs, size, sparse)
		return nil
	}
	hexSum := hex.EncodeToString(sum.Sum(nil))
	ver := fileVersionFromSHA256Hex(hexSum)
	runData("sha256", hexSum)
	runData("version", ver)
	recordFileActivityTouch(servwire.FileActivityActionWrite, abs, ver)
	fmt.Printf("Filled %s with %d bytes (source: %s)\n", abs, written, sourceName)
	return nil
}
