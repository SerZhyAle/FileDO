package diskvolume

import (
	"fmt"
	"slices"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Table holds the security descriptors of folders, each once. Number 0 is "no
// descriptor"; it is safe for use by several goroutines.
type Table struct {
	mu      sync.Mutex
	numbers map[string]uint32
	list    []string
}

// NewTable returns a table that holds saved, the result of an earlier All, with
// the same numbers; nil gives an empty table.
func NewTable(saved [][]byte) *Table {
	t := &Table{numbers: map[string]uint32{}}
	for _, sd := range saved {
		t.list = append(t.list, string(sd))
		t.numbers[string(sd)] = uint32(len(t.list))
	}
	return t
}

// Add returns the number of a self-relative descriptor, the same for the same
// bytes.
func (t *Table) Add(sd []byte) uint32 {
	t.mu.Lock()
	defer t.mu.Unlock()
	if n, ok := t.numbers[string(sd)]; ok {
		return n
	}
	s := string(sd)
	t.list = append(t.list, s)
	n := uint32(len(t.list))
	t.numbers[s] = n
	return n
}

// Get returns the descriptor with this number.
func (t *Table) Get(n uint32) ([]byte, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if n == 0 || int(n) > len(t.list) {
		return nil, false
	}
	return []byte(t.list[n-1]), true
}

// All returns the descriptors in the order of their numbers, to be saved with
// an index that refers to them.
func (t *Table) All() [][]byte {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([][]byte, len(t.list))
	for i, s := range t.list {
		out[i] = []byte(s)
	}
	return out
}

var procAccessCheck = windows.NewLazySystemDLL("advapi32.dll").NewProc("AccessCheck")

// Access masks of files and folders (winnt.h).
const (
	fileGenericRead    = 0x00120089
	fileGenericWrite   = 0x00120116
	fileGenericExecute = 0x001200A0
	fileAllAccess      = 0x001F01FF
)

// MayRead reports whether the descriptor grants FILE_GENERIC_READ to token,
// which must be an impersonation token opened for query.
func MayRead(token windows.Token, sd []byte) (bool, error) {
	if len(sd) < 20 /* the self-relative header */ {
		return false, fmt.Errorf("diskvolume: no security descriptor")
	}
	sd = slices.Clone(sd) // an own allocation, aligned for the call
	mapping := struct{ read, write, execute, all uint32 }{fileGenericRead, fileGenericWrite, fileGenericExecute, fileAllAccess}
	var privileges [256]byte
	length := uint32(len(privileges))
	var granted uint32
	var status int32
	r, _, err := procAccessCheck.Call(uintptr(unsafe.Pointer(&sd[0])), uintptr(token), uintptr(fileGenericRead),
		uintptr(unsafe.Pointer(&mapping)), uintptr(unsafe.Pointer(&privileges[0])), uintptr(unsafe.Pointer(&length)),
		uintptr(unsafe.Pointer(&granted)), uintptr(unsafe.Pointer(&status)))
	if r == 0 {
		return false, fmt.Errorf("diskvolume: access check: %w", err)
	}
	return status != 0, nil
}
