//go:build windows

package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"filedo/driveeject"
	"filedo/procinfo"
)

// FILEDO-1067: eject - what is refused before Windows is asked, and what the
// answer says when Windows keeps the drive. No device is touched.

// freeLetter is a letter no drive has, so nothing real can be meant by it.
func freeLetter(t *testing.T) string {
	t.Helper()
	mask, err := windows.GetLogicalDrives()
	if err != nil {
		t.Fatal(err)
	}
	for l := byte('Z'); l > 'D'; l-- {
		if mask&(1<<(l-'A')) == 0 {
			return string(rune(l)) + ":"
		}
	}
	t.Skip("no free drive letter")
	return ""
}

func fakeEject(t *testing.T, d *ejectDevice, findErr error, processes ...procinfo.ProcessEntry) {
	t.Helper()
	t.Setenv("LOCALAPPDATA", t.TempDir())
	find, mounts, list := findEjectDevice, ejectMounts, ejectProcesses
	t.Cleanup(func() { findEjectDevice, ejectMounts, ejectProcesses = find, mounts, list })
	findEjectDevice = func(byte) (*ejectDevice, error) { return d, findErr }
	ejectMounts = func() ([]vdMountRow, error) { return []vdMountRow{{Letter: "Q:"}}, nil }
	ejectProcesses = func() ([]procinfo.ProcessEntry, error) { return processes, nil }
}

func TestEjectRefusesBeforeAsking(t *testing.T) {
	asked := false
	d := &ejectDevice{name: "Stick", letters: []string{"C:"}, removable: true, eject: func(context.Context) error { asked = true; return nil }}
	fakeEject(t, d, nil)
	wantCode(t, 10, "needs a drive letter", "eject")
	wantCode(t, 10, "not", "eject", `C:\folder`)
	wantCode(t, 10, "one drive at a time", "eject", "E:", "F:")
	wantCode(t, 10, "unknown option", "eject", "E:", "--force")
	wantCode(t, 11, "no drive", "eject", freeLetter(t))
	wantCode(t, 10, "vd unmount Q:", "eject", "q")
	for _, spelled := range []string{"C", "c:", `C:\`} {
		wantCode(t, 12, `"reason":"protected-target"`, "eject", spelled)
	}
	if asked {
		t.Fatal("Windows was asked although the command refused")
	}
}

func TestEjectNamesARunningJob(t *testing.T) {
	all := []procinfo.ProcessEntry{
		{PID: 7, CommandLine: `"C:\Program Files\FileDO\filedo.exe" copy D:\a E:\b`},
		{PID: 8, CommandLine: `filedo.exe list D:\ --name some:thing`},
		{PID: 9, CommandLine: `filedo.exe check "e:\"`},
		{PID: 10, CommandLine: `filedo.exe eject E:`},
	}
	busy := ejectBusyJobs(all, []string{"E:"}, 10)
	if len(busy) != 2 || busy[0].PID != 7 || busy[1].PID != 9 {
		t.Fatalf("jobs: %+v", busy)
	}
	asked := []procinfo.ProcessEntry{
		{PID: 20, Name: "filedo_commander.exe", CommandLine: `filedo_commander.exe E:\`},
		{PID: 21, ParentPID: 20, Name: "filedo.exe", CommandLine: `filedo.exe eject E:`},
	}
	if busy := ejectBusyJobs(asked, []string{"E:"}, 21); len(busy) != 0 {
		t.Fatalf("the asking window is no job: %+v", busy)
	}
	for line, want := range map[string]bool{
		`x "E:\a"`: true, `x --out=E:`: true, `x E:`: true, `x --size:1`: false, `x name:E`: false, `x re:some`: false, `x -e:1`: false, "": false,
	} {
		if namesDrive(line, "E:") != want {
			t.Errorf("%q: want %v", line, want)
		}
	}
}

// The drive is asked for again within --retry-locked and not without it.
func TestEjectWaits(t *testing.T) {
	free := freeLetter(t)
	asked := 0
	d := &ejectDevice{name: "Stick", letters: []string{free}, removable: true, eject: func(context.Context) error {
		if asked++; asked < 2 {
			return &driveeject.Refusal{Kind: 5, By: "X"}
		}
		return nil
	}}
	fakeEject(t, d, nil)
	defer setActiveLockRetry(setActiveLockRetry(LockRetryOptions{}))
	if err := d.release(free); err == nil || asked != 1 {
		t.Fatalf("asked %d times, %v", asked, err)
	}
	asked = 0
	setActiveLockRetry(LockRetryOptions{Budget: 3 * time.Second})
	if err := d.release(free); err != nil || asked != 2 {
		t.Fatalf("asked %d times, %v", asked, err)
	}
}

func TestEjectRefusedAnswers(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	free := freeLetter(t)
	for _, c := range []struct {
		err    error
		code   int
		want   string
		reason string
	}{
		{&driveeject.Refusal{Kind: 5, By: "X"}, 12, "still in use", reasonFileInUse},
		{&driveeject.Refusal{Kind: 8}, 0, "cannot be let go", ""},
		{&driveeject.Refusal{Err: errors.New("code 13")}, 0, "code 13", ""},
		{context.DeadlineExceeded, 2, "did not answer", ""},
	} {
		err := ejectRefused(free, []string{free}, c.err)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("%v: %v", c.err, err)
		}
		if c.code != 0 && failureExitCode(err) != c.code {
			t.Fatalf("%v: exit %d, want %d", c.err, failureExitCode(err), c.code)
		}
		var r *jsonRefusalError
		if c.reason != "" && (!errors.As(err, &r) || r.reason != c.reason) {
			t.Fatalf("%v: reason of %v", c.err, err)
		}
	}
}
