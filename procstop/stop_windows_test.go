//go:build windows

package procstop

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"filedo/procinfo"

	"golang.org/x/sys/windows"
)

func TestHelperProcStop(t *testing.T) {
	if os.Getenv("FILEDO_PROCSTOP_HELPER") != "1" {
		return
	}
	mode := "sleep"
	for i := 0; i < len(os.Args); i++ {
		if os.Args[i] == "--" && i+1 < len(os.Args) {
			mode = os.Args[i+1]
			break
		}
	}
	switch mode {
	case "parent":
		child := exec.Command(os.Args[0], "-test.run=^TestHelperProcStop$", "--", "sleep")
		child.Env = append(os.Environ(), "FILEDO_PROCSTOP_HELPER=1")
		if err := child.Start(); err != nil {
			fmt.Fprintf(os.Stderr, "start child: %v\n", err)
			os.Exit(2)
		}
		fmt.Printf("CHILD_PID=%d\n", child.Process.Pid)
		_ = os.Stdout.Sync()
		time.Sleep(30 * time.Second)
		_ = child.Process.Kill()
		_, _ = child.Process.Wait()
	case "spawner": // starts one child after another, as a build does
		for i := range 40 {
			child := exec.Command(os.Args[0], "-test.run=^TestHelperProcStop$", "--", "sleep")
			child.Env = append(os.Environ(), "FILEDO_PROCSTOP_HELPER=1")
			_ = child.Start()
			if i == 3 {
				fmt.Printf("CHILD_PID=%d\n", child.Process.Pid)
				_ = os.Stdout.Sync()
			}
		}
		time.Sleep(30 * time.Second)
	default:
		time.Sleep(30 * time.Second)
	}
	os.Exit(0)
}

func startScratchChild(t *testing.T, mode string) (*exec.Cmd, uint32, uint32) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperProcStop$", "--", mode)
	cmd.Env = append(os.Environ(), "FILEDO_PROCSTOP_HELPER=1")
	var childPID uint32
	if mode != "sleep" {
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatalf("StdoutPipe: %v", err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatalf("start scratch parent: %v", err)
		}
		line, err := bufio.NewReader(stdout).ReadString('\n')
		if err != nil {
			_ = cmd.Process.Kill()
			_, _ = cmd.Process.Wait()
			t.Fatalf("read CHILD_PID: %v", err)
		}
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "CHILD_PID=") {
			_ = cmd.Process.Kill()
			_, _ = cmd.Process.Wait()
			t.Fatalf("unexpected helper output %q", line)
		}
		parsed, err := strconv.ParseUint(strings.TrimPrefix(line, "CHILD_PID="), 10, 32)
		if err != nil || parsed == 0 {
			_ = cmd.Process.Kill()
			_, _ = cmd.Process.Wait()
			t.Fatalf("invalid CHILD_PID line %q: %v", line, err)
		}
		childPID = uint32(parsed)
	} else {
		if err := cmd.Start(); err != nil {
			t.Fatalf("start scratch child: %v", err)
		}
	}
	parentPID := uint32(cmd.Process.Pid)
	t.Cleanup(func() {
		if childPID != 0 {
			if p, err := os.FindProcess(int(childPID)); err == nil {
				_ = p.Kill()
			}
		}
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
	})
	return cmd, parentPID, childPID
}

func isPIDAlive(pid uint32) bool {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, pid)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	event, err := windows.WaitForSingleObject(h, 0)
	return err == nil && event == uint32(windows.WAIT_TIMEOUT)
}

func findMissingPID(t *testing.T) uint32 {
	t.Helper()
	for pid := uint32(40000000); pid < 40001000; pid += 4 {
		h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
		if err != nil && errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
			return pid
		}
		if err == nil {
			windows.CloseHandle(h)
		}
	}
	t.Fatal("could not find an unused PID")
	return 0
}

func readProcessStart(t *testing.T, pid uint32) (time.Time, Identity) {
	t.Helper()
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		t.Fatalf("OpenProcess(%d): %v", pid, err)
	}
	defer windows.CloseHandle(h)
	id, err := InspectHandle(pid, h)
	if err != nil {
		t.Fatalf("InspectHandle(%d): %v", pid, err)
	}
	if id.CreatedUnixNano <= 0 {
		t.Fatalf("expected non-zero CreatedUnixNano for PID %d", pid)
	}
	return time.Unix(0, id.CreatedUnixNano).UTC(), id
}

func hasEntryPID(entries []Entry, pid uint32) bool {
	for _, e := range entries {
		if e.PID == pid {
			return true
		}
	}
	return false
}

func TestStop_ValidationErrors(t *testing.T) {
	if _, err := Stop(context.Background(), Request{PID: 0, ExpectedName: "x.exe"}); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("PID 0: got %v, want ErrInvalidRequest", err)
	}
	if _, err := Stop(context.Background(), Request{PID: 1234}); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("missing guard: got %v, want ErrInvalidRequest", err)
	}
}

func TestCheckIdentity_Rules(t *testing.T) {
	baseTime := time.Date(2026, 12, 23, 14, 5, 10, 250_000_000, time.UTC)
	id := Identity{
		PID:             1234,
		Name:            "Notepad.exe",
		CreatedUnixNano: baseTime.UnixNano(),
	}
	if err := CheckIdentity(id, "notepad", time.Time{}, false); err != nil {
		t.Fatalf("expected dotless stem to match: %v", err)
	}
	if err := CheckIdentity(id, "NOTEPAD.EXE", time.Time{}, false); err != nil {
		t.Fatalf("expected case-insensitive exact match: %v", err)
	}
	dotted := Identity{PID: 1234, Name: "procstop.test.exe", CreatedUnixNano: baseTime.UnixNano()}
	if err := CheckIdentity(dotted, "procstop.test", time.Time{}, false); !errors.Is(err, ErrIdentityMismatch) {
		t.Fatalf("expected dotted name without .exe to mismatch, got %v", err)
	}
	if err := CheckIdentity(id, "", baseTime.Truncate(time.Second), false); err != nil {
		t.Fatalf("expected RFC3339 second-precision match: %v", err)
	}
	if err := CheckIdentity(id, "", baseTime.Add(500*time.Microsecond), true); err != nil {
		t.Fatalf("expected subsecond match within 1ms: %v", err)
	}
	if err := CheckIdentity(id, "", baseTime.Add(2*time.Millisecond), true); !errors.Is(err, ErrIdentityMismatch) {
		t.Fatalf("expected subsecond mismatch beyond 1ms, got %v", err)
	}
	unknownStart := Identity{PID: 1234, Name: "Notepad.exe"}
	if err := CheckIdentity(unknownStart, "", baseTime, false); !errors.Is(err, ErrIdentityMismatch) {
		t.Fatalf("expected unknown actual start time to mismatch, got %v", err)
	}
}

func TestStop_MatchingChildStoppedCleanly(t *testing.T) {
	_, pid, _ := startScratchChild(t, "sleep")
	startedAt, id := readProcessStart(t, pid)

	res, err := Stop(context.Background(), Request{
		PID:                 pid,
		ExpectedName:        strings.ToUpper(id.Name),
		ExpectedStartedAt:   startedAt,
		StartedHasSubsecond: true,
		Force:               true,
	})
	if err != nil {
		t.Fatalf("Stop failed: %v", err)
	}
	if !hasEntryPID(res.Stopped, pid) {
		t.Fatalf("expected PID %d in Stopped, got %+v", pid, res)
	}
	if isPIDAlive(pid) {
		t.Fatalf("expected PID %d to be stopped", pid)
	}
}

func TestStop_WrongNameStopsNothing(t *testing.T) {
	_, pid, _ := startScratchChild(t, "sleep")
	res, err := Stop(context.Background(), Request{
		PID:          pid,
		ExpectedName: "definitely-not-this-process.exe",
		Force:        true,
	})
	if !errors.Is(err, ErrIdentityMismatch) {
		t.Fatalf("got err %v, want ErrIdentityMismatch", err)
	}
	if !strings.Contains(err.Error(), "definitely-not-this-process.exe") || !strings.Contains(err.Error(), res.Target.Name) {
		t.Fatalf("expected error to name expected and actual, got %q", err.Error())
	}
	if len(res.Stopped) != 0 {
		t.Fatalf("expected nothing stopped, got %+v", res.Stopped)
	}
	if !isPIDAlive(pid) {
		t.Fatalf("expected PID %d to remain alive", pid)
	}
}

func TestStop_WrongStartTimeStopsNothing(t *testing.T) {
	_, pid, _ := startScratchChild(t, "sleep")
	startedAt, _ := readProcessStart(t, pid)

	// Sub-second mismatch (off by 50 ms).
	res, err := Stop(context.Background(), Request{
		PID:                 pid,
		ExpectedStartedAt:   startedAt.Add(50 * time.Millisecond),
		StartedHasSubsecond: true,
		Force:               true,
	})
	if !errors.Is(err, ErrIdentityMismatch) {
		t.Fatalf("subsecond mismatch: got %v, want ErrIdentityMismatch", err)
	}
	if len(res.Stopped) != 0 || !isPIDAlive(pid) {
		t.Fatalf("expected PID %d alive and nothing stopped, got %+v", pid, res)
	}

	// Second-level mismatch (off by 10 s).
	_, err = Stop(context.Background(), Request{
		PID:                 pid,
		ExpectedStartedAt:   startedAt.Add(-10 * time.Second),
		StartedHasSubsecond: false,
		Force:               true,
	})
	if !errors.Is(err, ErrIdentityMismatch) {
		t.Fatalf("second mismatch: got %v, want ErrIdentityMismatch", err)
	}
	if !isPIDAlive(pid) {
		t.Fatalf("expected PID %d to remain alive", pid)
	}
}

func TestStop_SelfAndPID4Refused(t *testing.T) {
	selfPID := uint32(os.Getpid())
	selfRes, err := Stop(context.Background(), Request{
		PID:          selfPID,
		ExpectedName: filepath.Base(os.Args[0]),
		Force:        true,
	})
	if !errors.Is(err, ErrRefusedSelf) {
		t.Fatalf("self: got %v, want ErrRefusedSelf", err)
	}
	if !hasEntryPID(selfRes.Refused, selfPID) {
		t.Fatalf("expected self PID %d in Refused, got %+v", selfPID, selfRes)
	}

	sysRes, err := Stop(context.Background(), Request{
		PID:          4,
		ExpectedName: "System",
		Force:        true,
	})
	if !errors.Is(err, ErrRefusedSystem) {
		t.Fatalf("PID 4: got %v, want ErrRefusedSystem", err)
	}
	if !hasEntryPID(sysRes.Refused, 4) {
		t.Fatalf("expected PID 4 in Refused, got %+v", sysRes)
	}
}

func TestCheckSafety_WindowsSessionPrograms(t *testing.T) {
	// No handle and no real process: the image name alone must refuse.
	for _, name := range []string{"Explorer.EXE", "sihost.exe", "taskhostw.exe", "svchost.exe"} {
		err := CheckSafety(1234, 0, Identity{PID: 1234, Name: name}, 1, nil)
		if !errors.Is(err, ErrRefusedSystem) {
			t.Fatalf("%s: got %v, want ErrRefusedSystem", name, err)
		}
	}
}

func TestStop_MissingPIDReturnsAlreadyGone(t *testing.T) {
	missingPID := findMissingPID(t)
	res, err := Stop(context.Background(), Request{
		PID:          missingPID,
		ExpectedName: "missing.exe",
		Force:        true,
	})
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing PID: got %v, want ErrNotFound", err)
	}
	if !hasEntryPID(res.AlreadyGone, missingPID) {
		t.Fatalf("expected missing PID %d in AlreadyGone, got %+v", missingPID, res)
	}
}

// The exec.Cmd keeps a handle until Wait, so the ended process can still be opened.
func TestStop_ExitedPIDWithOpenHandleReturnsAlreadyGone(t *testing.T) {
	cmd, pid, _ := startScratchChild(t, "sleep")
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, pid)
	if err != nil {
		t.Fatalf("OpenProcess(%d): %v", pid, err)
	}
	defer windows.CloseHandle(h)
	if err := cmd.Process.Kill(); err != nil {
		t.Fatalf("Kill: %v", err)
	}
	if event, err := windows.WaitForSingleObject(h, 2000); err != nil || event != windows.WAIT_OBJECT_0 {
		t.Fatalf("child did not exit: event %d, %v", event, err)
	}

	res, err := Stop(context.Background(), Request{PID: pid, ExpectedName: filepath.Base(os.Args[0]), Force: true})
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("exited PID: got %v, want ErrNotFound", err)
	}
	if !hasEntryPID(res.AlreadyGone, pid) || len(res.Stopped) != 0 {
		t.Fatalf("expected PID %d only in AlreadyGone, got %+v", pid, res)
	}
}

func TestStop_DryRunListsTreeAndStopsNothing(t *testing.T) {
	_, parentPID, childPID := startScratchChild(t, "parent")
	if !isPIDAlive(childPID) {
		t.Fatalf("expected grandchild PID %d to be alive", childPID)
	}
	res, err := Stop(context.Background(), Request{
		PID:          parentPID,
		ExpectedName: filepath.Base(os.Args[0]),
		Tree:         true,
		Force:        true,
		DryRun:       true,
	})
	if err != nil {
		t.Fatalf("dry-run Stop failed: %v", err)
	}
	if !res.DryRun {
		t.Fatalf("expected DryRun=true")
	}
	if !hasEntryPID(res.Planned, parentPID) || !hasEntryPID(res.Planned, childPID) {
		t.Fatalf("expected Planned to include parent %d and child %d, got %+v", parentPID, childPID, res.Planned)
	}
	if len(res.Stopped) != 0 {
		t.Fatalf("expected nothing stopped in dry-run, got %+v", res.Stopped)
	}
	if !isPIDAlive(parentPID) || !isPIDAlive(childPID) {
		t.Fatalf("expected both parent %d and child %d to stay alive", parentPID, childPID)
	}
}

func TestStop_TreeStopsParentAndChild(t *testing.T) {
	_, parentPID, childPID := startScratchChild(t, "parent")
	if !isPIDAlive(childPID) {
		t.Fatalf("expected grandchild PID %d to be alive", childPID)
	}
	res, err := Stop(context.Background(), Request{
		PID:          parentPID,
		ExpectedName: filepath.Base(os.Args[0]),
		Tree:         true,
		Force:        true,
	})
	if err != nil {
		t.Fatalf("tree Stop failed: %v", err)
	}
	if !hasEntryPID(res.Stopped, parentPID) || !hasEntryPID(res.Stopped, childPID) {
		t.Fatalf("expected Stopped to include parent %d and child %d, got %+v", parentPID, childPID, res)
	}
	if isPIDAlive(parentPID) || isPIDAlive(childPID) {
		t.Fatalf("expected both parent %d and child %d to be stopped", parentPID, childPID)
	}
}

// A program that goes on starting children while its tree is stopped leaves none.
func TestStop_TreeStopsChildrenStartedMeanwhile(t *testing.T) {
	_, parentPID, _ := startScratchChild(t, "spawner")
	res, err := Stop(context.Background(), Request{
		PID:          parentPID,
		ExpectedName: filepath.Base(os.Args[0]),
		Tree:         true,
		Force:        true,
	})
	if err != nil || len(res.StillRunning)+len(res.Refused) > 0 {
		t.Fatalf("tree Stop: %v, %+v", err, res)
	}
	all, _, err := procinfo.Snapshot(context.Background(), procinfo.SnapshotOptions{})
	if err != nil {
		t.Fatal(err)
	}
	left := 0
	for _, p := range all {
		if p.ParentPID == parentPID && p.Name == filepath.Base(os.Args[0]) && isPIDAlive(p.PID) {
			left++
			if h, herr := os.FindProcess(int(p.PID)); herr == nil {
				_ = h.Kill()
			}
		}
	}
	if left > 0 {
		t.Fatalf("%d child(ren) of PID %d still run, stopped %d", left, parentPID, len(res.Stopped))
	}
}

func TestStop_WithoutForceLeavesWindowlessChildStillRunning(t *testing.T) {
	_, pid, _ := startScratchChild(t, "sleep")
	res, err := Stop(context.Background(), Request{
		PID:          pid,
		ExpectedName: filepath.Base(os.Args[0]),
		Force:        false,
		Wait:         150 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("Stop failed: %v", err)
	}
	if !hasEntryPID(res.StillRunning, pid) {
		t.Fatalf("expected PID %d in StillRunning, got %+v", pid, res)
	}
	if len(res.Stopped) != 0 {
		t.Fatalf("expected nothing stopped without Force, got %+v", res.Stopped)
	}
	if !isPIDAlive(pid) {
		t.Fatalf("expected PID %d to remain alive without Force", pid)
	}
}

func TestStop_ExpectedNamesAnyMatchAndMismatch(t *testing.T) {
	_, pid, _ := startScratchChild(t, "sleep")
	_, id := readProcessStart(t, pid)

	// Mismatch across multiple expected names must refuse and leave process alive.
	_, err := Stop(context.Background(), Request{
		PID:           pid,
		ExpectedNames: []string{"alpha.exe", "beta.exe"},
		Force:         true,
	})
	if !errors.Is(err, ErrIdentityMismatch) {
		t.Fatalf("multi-name mismatch: got %v, want ErrIdentityMismatch", err)
	}
	if !isPIDAlive(pid) {
		t.Fatalf("expected PID %d to remain alive after multi-name mismatch", pid)
	}

	// Match when the actual image name is one of ExpectedNames.
	res, err := Stop(context.Background(), Request{
		PID:           pid,
		ExpectedNames: []string{"alpha.exe", strings.ToUpper(id.Name)},
		Force:         true,
	})
	if err != nil {
		t.Fatalf("multi-name stop failed: %v", err)
	}
	if !hasEntryPID(res.Stopped, pid) {
		t.Fatalf("expected PID %d in Stopped, got %+v", pid, res)
	}
	if isPIDAlive(pid) {
		t.Fatalf("expected PID %d to be stopped", pid)
	}
}
