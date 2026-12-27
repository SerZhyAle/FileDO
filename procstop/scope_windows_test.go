//go:build windows

package procstop

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"filedo/procinfo"

	"golang.org/x/sys/windows"
)

func TestNormalizeScopeDirRefusesRoots(t *testing.T) {
	for _, dir := range []string{"", "  ", `\`, "C:", `C:\`, `p:/`, `C:\x\..`, `\\?\C:\`, `\\server\share`, `\\server\share\`, `\\?\UNC\server\share`} {
		if got, err := NormalizeScopeDir(dir); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("NormalizeScopeDir(%q) = %q, %v, want ErrInvalidRequest", dir, got, err)
		}
	}
}

func TestPathUnderRespectsBoundaries(t *testing.T) {
	dirs := []string{`C:\no-such\app`}
	if !PathUnder(`c:\NO-SUCH\App\bin\foo.exe`, dirs) {
		t.Error("a file inside the folder, in another case, was not matched")
	}
	for _, path := range []string{"", `C:\no-such\app2\foo.exe`, `C:\no-such\app`, `C:\no-such\app\..\other\foo.exe`} {
		if PathUnder(path, dirs) {
			t.Errorf("PathUnder(%q) = true, want false", path)
		}
	}
}

// A process that may not be opened for a stop shows no command line to the
// caller: it is spared, not reported as refused. The absent text keeps every
// process safe, whatever the PID turns out to be.
func TestStop_ScopeSparesAccessDeniedByCmdline(t *testing.T) {
	entries, _, err := procinfo.Snapshot(context.Background(), procinfo.SnapshotOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.PID <= 4 || e.Name == "" {
			continue
		}
		h, err := openPinned(e.PID, true)
		if err == nil {
			windows.CloseHandle(h)
			continue
		}
		if !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			continue
		}
		req := Request{PID: e.PID, ExpectedName: e.Name, CmdlineContains: "filedo-1611-absent-text"}
		res, err := Stop(context.Background(), req)
		if !errors.Is(err, ErrCmdlineMismatch) || len(res.Refused) != 0 {
			t.Fatalf("access-denied PID %d (%s): err = %v, refused = %d, want ErrCmdlineMismatch and none", e.PID, e.Name, err, len(res.Refused))
		}
		return
	}
	t.Skip("every process can be opened for a stop (elevated run)")
}

func TestStop_ScopeSparesAndStops(t *testing.T) {
	_, pid, _ := startScratchChild(t, "sleep")
	base := Request{PID: pid, ExpectedName: filepath.Base(os.Args[0]), Force: true}

	req := base
	req.PathUnder = []string{t.TempDir()}
	if _, err := Stop(context.Background(), req); !errors.Is(err, ErrOutsidePath) {
		t.Fatalf("outside folder err = %v, want ErrOutsidePath", err)
	}
	req = base
	req.CmdlineContains = "filedo-1747-absent-text"
	if _, err := Stop(context.Background(), req); !errors.Is(err, ErrCmdlineMismatch) {
		t.Fatalf("other command line err = %v, want ErrCmdlineMismatch", err)
	}
	if !isPIDAlive(pid) {
		t.Fatal("a spared process was stopped")
	}

	req = base
	req.PathUnder = []string{filepath.Dir(os.Args[0])}
	req.CmdlineContains = "TestHelperProcStop"
	res, err := Stop(context.Background(), req)
	if err != nil || !hasEntryPID(res.Stopped, pid) {
		t.Fatalf("scoped stop = %+v, %v, want PID %d stopped", res, err, pid)
	}
}
