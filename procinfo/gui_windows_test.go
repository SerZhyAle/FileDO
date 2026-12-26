//go:build windows

package procinfo

import (
	"os"
	"syscall"
	"testing"

	"golang.org/x/sys/windows"
)

func TestGuiCount(t *testing.T) {
	if _, ok := guiCount(0, windows.ERROR_ACCESS_DENIED); ok {
		t.Fatal("zero with an error must be unavailable")
	}
	if n, ok := guiCount(0, syscall.Errno(0)); !ok || n != 0 {
		t.Fatal("zero without an error is a figure")
	}
	if n, ok := guiCount(7, syscall.Errno(0)); !ok || n != 7 {
		t.Fatalf("got %d %v", n, ok)
	}
}

func TestGUIResources_Live(t *testing.T) {
	got, err := GUIResources(uint32(os.Getpid()))
	if err != nil || got.GDIObjects == nil || got.UserObjects == nil {
		t.Fatalf("own process: %+v err=%v", got, err)
	}
	// The idle process cannot be opened.
	got, err = GUIResources(0)
	if err == nil || got.GDIObjects != nil || got.UserObjects != nil {
		t.Fatalf("a refused process must have no figures: %+v err=%v", got, err)
	}
}
