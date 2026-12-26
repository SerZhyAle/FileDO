//go:build windows

package supervise

import (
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

	"golang.org/x/sys/windows"
)

// The test binary is its own child program.
const helperEnv = "SUPERVISE_TEST_HELPER"

func TestMain(m *testing.M) {
	// Started by StartDetached: this process is the supervisor of a recorded run.
	if len(os.Args) == 4 && os.Args[2] == InternalWord {
		id, err := strconv.Atoi(os.Args[3])
		if err == nil {
			err = Supervise(context.Background(), id)
		}
		if err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	switch os.Getenv(helperEnv) {
	case "":
		os.Exit(m.Run())
	case "fail":
		fmt.Println("starting")
		fmt.Fprintln(os.Stderr, "x.go:7: error: broken")
		fmt.Println("done")
		os.Exit(3)
	case "sleep":
		time.Sleep(30 * time.Second)
	case "hang":
		startGrandchild()
		time.Sleep(30 * time.Second)
	case "leave":
		startGrandchild()
	}
	os.Exit(0)
}

func startGrandchild() {
	c := exec.Command(os.Args[0])
	c.Env = append(os.Environ(), helperEnv+"=sleep")
	c.Stdout, c.Stderr = os.Stdout, os.Stderr
	if err := c.Start(); err != nil {
		panic(err)
	}
	fmt.Println("grandchild", c.Process.Pid)
}

func helper(t *testing.T, mode string) Config {
	return Config{
		Program: os.Args[0],
		Env:     append(os.Environ(), helperEnv+"="+mode),
		LogPath: filepath.Join(t.TempDir(), "run.log"),
	}
}

func assertGone(t *testing.T, tail []string) {
	t.Helper()
	for _, line := range tail {
		text, ok := strings.CutPrefix(line, "grandchild ")
		if !ok {
			continue
		}
		pid, err := strconv.Atoi(text)
		if err != nil {
			t.Fatal(err)
		}
		h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
		if err != nil {
			return
		}
		defer windows.CloseHandle(h)
		if s, _ := windows.WaitForSingleObject(h, 1000); s != windows.WAIT_OBJECT_0 {
			t.Errorf("grandchild %d survived", pid)
		}
		return
	}
	t.Errorf("no grandchild line in %q", tail)
}

func TestRunFailingCommand(t *testing.T) {
	cfg := helper(t, "fail")
	res, err := Run(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != StatusFailed || res.ExitCode != 3 || res.KilledCount != 0 || res.PeakMemoryBytes == 0 {
		t.Fatalf("result = %+v", res)
	}
	if res.ErrorCount != 1 || res.Errors[0] != (ErrorLine{Line: 2, Text: "x.go:7: error: broken"}) {
		t.Fatalf("errors = %+v", res.Errors)
	}
	log, _ := os.ReadFile(cfg.LogPath)
	if got := strings.ReplaceAll(string(log), "\r", ""); got != "starting\nx.go:7: error: broken\ndone\n" {
		t.Fatalf("log = %q", got)
	}
}

func TestRunStopsTheWholeTree(t *testing.T) {
	for _, want := range []Status{StatusTimedOut, StatusWentSilent, StatusCancelled} {
		t.Run(string(want), func(t *testing.T) {
			cfg := helper(t, "hang")
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			switch want {
			case StatusTimedOut:
				cfg.Timeout = 500 * time.Millisecond
			case StatusWentSilent:
				cfg.SilenceTimeout = 500 * time.Millisecond
			case StatusCancelled:
				time.AfterFunc(500*time.Millisecond, cancel)
			}
			res, err := Run(ctx, cfg)
			if err != nil {
				t.Fatal(err)
			}
			if res.Status != want || res.KilledCount < 2 || !res.KilledDescendants {
				t.Fatalf("result = %+v", res)
			}
			assertGone(t, res.Tail)
		})
	}
}

func TestRunEndsWhatTheProgramLeftBehind(t *testing.T) {
	res, err := Run(context.Background(), helper(t, "leave"))
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != StatusPassed || res.KilledCount != 1 || !res.KilledDescendants {
		t.Fatalf("result = %+v", res)
	}
	assertGone(t, res.Tail)
}

func TestRunDidNotStart(t *testing.T) {
	cfg := helper(t, "fail")
	cfg.Program = filepath.Join(t.TempDir(), "missing.exe")
	res, err := Run(context.Background(), cfg)
	if !errors.Is(err, ErrDidNotStart) || res.Status != StatusDidNotStart {
		t.Fatalf("status = %s err = %v", res.Status, err)
	}
}

func TestRunBadPatternLaunchesNothing(t *testing.T) {
	cfg := helper(t, "fail")
	cfg.ErrorPatterns = []string{"("}
	if _, err := Run(context.Background(), cfg); !errors.Is(err, ErrBadPattern) {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(cfg.LogPath); !os.IsNotExist(err) {
		t.Fatalf("log was created: %v", err)
	}
}
