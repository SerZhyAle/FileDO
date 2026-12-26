package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func leftoverName(o runOwner) string {
	return fmt.Sprintf("%sp%d-%s-77", fdsecRestorePrefix, o.PID, strconv.FormatInt(o.PIDStart, 36))
}

// Only what a process that no longer runs has left goes: not the work of a
// living one, not a folder kept for --resume, not a file of an older build.
func TestDeadFdsecRestoresGo(t *testing.T) {
	dir := t.TempDir()
	alive := exec.Command("cmd", "/c", "pause")
	in, err := alive.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := alive.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { in.Close(); _ = alive.Process.Kill(); _ = alive.Wait() }()
	living := runOwner{PID: alive.Process.Pid, PIDStart: processStartTime(alive.Process.Pid)}
	reused := runOwner{PID: alive.Process.Pid, PIDStart: living.PIDStart - 1}

	keep := []string{leftoverName(living), leftoverName(thisRunOwner()), fdsecRestorePrefix + "123456", fdsecRestorePrefix + "photo", "p1-2-3"}
	gone := []string{leftoverName(reused), leftoverName(runOwner{PID: 4194300, PIDStart: 5})}
	for _, n := range append(append([]string{}, keep...), gone...) {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	tree := leftoverName(runOwner{PID: 4194296, PIDStart: 5})
	if err := os.MkdirAll(filepath.Join(dir, tree, "deep"), 0o755); err != nil {
		t.Fatal(err)
	}
	removeDeadFdsecRestores(dir)
	for _, n := range keep {
		if !exists(filepath.Join(dir, n)) {
			t.Errorf("%s was removed", n)
		}
	}
	for _, n := range append(gone, tree) {
		if exists(filepath.Join(dir, n)) {
			t.Errorf("%s is still there", n)
		}
	}
}

func TestOldFdsecPartialsGo(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "a.fd-sec")
	old, fresh := dst+".fdsec-partial-0123456789ab", dst+".fdsec-partial-ba9876543210"
	mine, open := dst+".fdsec-partial-notes", dst+".fdsec-partial-aaaaaaaaaaaa"
	past := time.Now().Add(-time.Hour)
	for _, p := range []string{old, fresh, mine, open} {
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		if p != fresh {
			if err := os.Chtimes(p, past, past); err != nil {
				t.Fatal(err)
			}
		}
	}
	held, err := os.Open(open)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	removeOldFdsecPartials(dst)
	if exists(old) {
		t.Error("the unfinished container is still there")
	}
	for _, p := range []string{fresh, mine, open} {
		if !exists(p) {
			t.Errorf("%s was removed", filepath.Base(p))
		}
	}
}
