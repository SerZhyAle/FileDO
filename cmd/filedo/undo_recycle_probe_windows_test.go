//go:build windows

package main

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

// A volume that already has its Recycle Bin folder must not have the whole bin
// sized before a delete starts (13-19 s with a full, cold bin, FILEDO-0589).
func TestRecycleProbeDoesNotSizeAnExistingBin(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "$Recycle.Bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { recycleBinSeen.Delete(root) })
	// The shell refuses to size a path that does not exist, so a true answer
	// proves the sizing call was not made.
	noSuchPath, err := windows.UTF16PtrFromString(filepath.Join(root, "missing") + `\`)
	if err != nil {
		t.Fatal(err)
	}
	if !recycleBinAnswers(root, noSuchPath) {
		t.Fatal("an existing $Recycle.Bin folder was not accepted without sizing the bin")
	}
}
