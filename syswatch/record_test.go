package syswatch

import (
	"encoding/hex"
	"strings"
	"testing"
)

// Bytes of the start and end events of `cmd.exe /c "exit 7"`, version 4, taken
// from a live session on 2026-12-23; the machine part of the account is made up.
const (
	sid       = "010500000000000515000000111111112222222233333333e9030000"
	tail      = "636d642e6578650063006d0064002e0065007800650020002f006300200022006500780069007400200037002200000000000000"
	startHex  = "c0b0fc1000e3ffff00710000683d0000010000000301000000d049750e0000000000000060e286d187b1ffff0000000000000000" + sid + tail
	endHex    = "c0b0fc1000e3ffff00710000683d0000010000000700000000d049750e0000000000000060e684d487b1ffff0000000000000000" + sid + tail
	textAfter = `cmd.exe /c "exit 7"`
)

func bytesOf(t testing.TB, s string) []byte {
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestParseRealEvents(t *testing.T) {
	for _, c := range []struct {
		op   uint8
		hex  string
		code uint32
	}{{opStart, startHex, 259}, {opEnd, endHex, 7}} {
		e, err := parseRecord(4, c.op, 5, bytesOf(t, c.hex))
		if err != nil {
			t.Fatal(err)
		}
		want := procEvent{op: c.op, at: 5, pid: 0x7100, ppid: 0x3d68, code: c.code, image: "cmd.exe", cmdLine: textAfter}
		if e != want {
			t.Errorf("opcode %d: %+v, want %+v", c.op, e, want)
		}
	}
}

func TestParseCutAndWrong(t *testing.T) {
	whole := bytesOf(t, startHex)
	end := len(whole) - 4 // two empty strings of the package follow the command line
	for n := range len(whole) {
		_, err := parseRecord(4, opStart, 0, whole[:n])
		if (err != nil) != (n < end) {
			t.Errorf("%d bytes of %d: %v", n, len(whole), err)
		}
	}
	name := strings.Index(startHex, "636d642e657865") / 2
	for what, spoil := range map[string]func(b []byte){
		"sid revision": func(b []byte) { b[52] = 9 },
		"sid too long": func(b []byte) { b[53] = 200 },
		"no end of name": func(b []byte) {
			for i := name; i < len(b); i++ {
				b[i] = 'x'
			}
		},
	} {
		b := bytesOf(t, startHex)
		spoil(b)
		if _, err := parseRecord(4, opStart, 0, b); err == nil {
			t.Errorf("%s: accepted", what)
		}
	}
	if _, err := parseRecord(2, opStart, 0, whole); err == nil {
		t.Error("version 2: accepted")
	}
}

func FuzzParseRecord(f *testing.F) {
	f.Add(uint8(4), bytesOf(f, startHex))
	f.Add(uint8(3), bytesOf(f, endHex))
	f.Fuzz(func(t *testing.T, version uint8, b []byte) { parseRecord(version, opStart, 0, b) })
}
