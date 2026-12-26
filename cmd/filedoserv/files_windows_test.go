//go:build windows

package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// An open handle without delete sharing holds the target the way a still
// loaded image does.
func heldTarget(t *testing.T) (target string, holder *os.File) {
	t.Helper()
	target = filepath.Join(t.TempDir(), exeName)
	if err := os.WriteFile(target, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	holder, err := os.Open(target)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { holder.Close() })
	return target, holder
}

func TestReplaceFileWaitsForHolder(t *testing.T) {
	target, holder := heldTarget(t)
	released := make(chan struct{})
	go func() {
		defer close(released)
		time.Sleep(500 * time.Millisecond)
		holder.Close()
	}()
	err := replaceFile(target, []byte("new"))
	<-released
	if err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != "new" {
		t.Fatalf("target = %q, %v", got, err)
	}
}

func TestRenameGivesUp(t *testing.T) {
	target, _ := heldTarget(t)
	from := target + ".new"
	if err := os.WriteFile(from, []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := renameWhenFree(from, target, 300*time.Millisecond)
	if !errors.Is(err, windows.ERROR_ACCESS_DENIED) && !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		t.Fatalf("err = %v, want the target held", err)
	}
}
