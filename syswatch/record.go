// Package syswatch watches what runs on the computer for the history of
// filedoserv (design of FILEDO-0984, sections 2 and 4): process starts and ends
// as Windows reports them. A command line is masked before a line is made of it,
// so no unmasked text leaves the package.
package syswatch

import (
	"bytes"
	"encoding/binary"
	"errors"
	"unicode/utf16"
)

// The opcodes of the kernel process events that are used; 4 and 39 are ignored.
const (
	opStart   = 1
	opEnd     = 2
	opRunning = 3 // one per process that runs when the session starts
)

// cmdLimit is where Windows cuts the command line of an event, in UTF-16 units.
const cmdLimit = 1024

// procEvent is what one event says. Cmd is as Windows gave it, not masked.
type procEvent struct {
	op             uint8
	at             int64 // Unix ms
	pid, ppid      uint32
	code           uint32
	image, cmdLine string
	cut            bool
}

var errRecord = errors.New("syswatch: the bytes of a process event cannot be read")

// parseRecord reads the data of one process event of a 64-bit system. Versions
// 3 and 4 differ by one member of 4 bytes; a later one adds members at the end.
func parseRecord(version, op uint8, at int64, b []byte) (procEvent, error) {
	e := procEvent{op: op, at: at}
	pos := 36
	if version == 3 {
		pos = 32
	}
	if version < 3 || len(b) < pos+4 {
		return e, errRecord
	}
	le := binary.LittleEndian
	e.pid, e.ppid, e.code = le.Uint32(b[8:]), le.Uint32(b[12:]), le.Uint32(b[20:])

	// The account: 4 zero bytes, or TOKEN_USER (two pointers) and the SID.
	if le.Uint32(b[pos:]) == 0 {
		pos += 4
	} else {
		pos += 16
		if len(b) < pos+8 || b[pos] != 1 || b[pos+1] > 15 {
			return e, errRecord
		}
		pos += 8 + 4*int(b[pos+1])
	}
	if len(b) < pos {
		return e, errRecord
	}
	n := bytes.IndexByte(b[pos:], 0)
	if n < 0 {
		return e, errRecord
	}
	e.image = string(b[pos : pos+n])
	pos += n + 1

	var units []uint16
	for ; ; pos += 2 {
		if pos+2 > len(b) {
			return e, errRecord
		}
		c := le.Uint16(b[pos:])
		if c == 0 {
			break
		}
		units = append(units, c)
	}
	e.cmdLine = string(utf16.Decode(units))
	e.cut = len(units) >= cmdLimit
	return e, nil
}
