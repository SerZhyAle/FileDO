//go:build windows

package procinfo

import (
	"errors"
	"fmt"

	"golang.org/x/sys/windows"
)

// GUICounts are the window system objects of one process; a count Windows did
// not tell is nil.
type GUICounts struct {
	GDIObjects  *uint32 `json:"gdiObjects,omitempty"`
	UserObjects *uint32 `json:"userObjects,omitempty"`
}

var getGuiResources = windows.NewLazySystemDLL("user32.dll").NewProc("GetGuiResources")

const (
	grGDIObjects  = 0
	grUserObjects = 1
)

// GUIResources counts the GDI and USER objects of one process. A process that
// cannot be opened, or a zero that comes with a last error, is unavailable and
// reported in the error, never as 0.
func GUIResources(pid uint32) (GUICounts, error) {
	var out GUICounts
	if err := getGuiResources.Find(); err != nil {
		return out, err
	}
	p, err := Open(pid)
	if err != nil {
		return out, fmt.Errorf("open process %d: %w", pid, err)
	}
	defer p.Close()

	read := func(what uintptr, name string) (*uint32, error) {
		n, _, callErr := getGuiResources.Call(uintptr(p.handle), what)
		v, ok := guiCount(n, callErr)
		if !ok {
			return nil, fmt.Errorf("%s objects of process %d: %w", name, pid, callErr)
		}
		return &v, nil
	}
	gdi, gdiErr := read(grGDIObjects, "GDI")
	user, userErr := read(grUserObjects, "USER")
	out.GDIObjects, out.UserObjects = gdi, user
	return out, errors.Join(gdiErr, userErr)
}

// guiCount judges one GetGuiResources answer: zero is a figure only when no
// error came with it.
func guiCount(n uintptr, callErr error) (uint32, bool) {
	if n == 0 && callErr != nil && !errors.Is(callErr, windows.ERROR_SUCCESS) {
		return 0, false
	}
	return uint32(n), true
}
