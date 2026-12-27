//go:build windows

package engineclient

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestTierBHelperProcess(t *testing.T) {
	mode := os.Getenv("ENGINECLIENT_TIERB_HELPER_MODE")
	if mode == "" {
		return
	}

	switch mode {
	case "serve-normal":
		dec := json.NewDecoder(os.Stdin)
		pid := os.Getpid()
		stateDir := os.Getenv("FILEDO_STATE_DIR")
		for {
			var raw map[string]any
			if err := dec.Decode(&raw); err != nil {
				os.Exit(0)
			}
			kind, _ := raw["kind"].(string)
			reqID, _ := raw["requestId"].(string)
			if kind != "call" {
				continue
			}
			b, _ := json.Marshal(raw)
			var cf NDJSONCallFrame
			_ = json.Unmarshal(b, &cf)
			if cf.StreamEvents {
				ev := fmt.Sprintf(`{"schemaVersion":1,"kind":"event","requestId":%q,"event":{"schemaVersion":1,"kind":"progress","data":{"doneItems":1,"totalItems":0}}}`+"\n", reqID)
				_, _ = os.Stdout.WriteString(ev)
			}
			resp := map[string]any{
				"schemaVersion": 1,
				"kind":          "result",
				"requestId":     reqID,
				"command":       cf.Argv[0],
				"status":        "done",
				"verdict":       "Done",
				"exitCode":      0,
				"message":       "raw prose C:\\SecretUser\\private.txt",
				"numbers":       map[string]any{"served": 1},
				"data": map[string]any{
					"pid":       pid,
					"stateDir":  stateDir,
					"hasNohist": slices.Contains(cf.Argv, "nohist"),
				},
			}
			out, _ := json.Marshal(resp)
			_, _ = fmt.Fprintln(os.Stdout, string(out))
		}

	case "serve-ignore-cancel-grandchild":
		gcPIDFile := os.Getenv("ENGINECLIENT_TIERB_GC_PID_FILE")
		gc := exec.Command(os.Args[0], "-test.run=^TestTierBGrandchildProcess$")
		gc.Env = append(os.Environ(), "ENGINECLIENT_TIERB_GRANDCHILD=1")
		gc.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x08000000} // CREATE_NO_WINDOW
		if err := gc.Start(); err == nil && gcPIDFile != "" {
			_ = os.WriteFile(gcPIDFile, []byte(fmt.Sprintf("%d", gc.Process.Pid)), 0o600)
		}
		time.Sleep(30 * time.Second)
		os.Exit(2)

	case "serve-crash-immediately":
		os.Exit(3)

	case "serve-hang-timeout":
		time.Sleep(30 * time.Second)
		os.Exit(2)
	}
}

func TestTierBGrandchildProcess(t *testing.T) {
	if os.Getenv("ENGINECLIENT_TIERB_GRANDCHILD") != "1" {
		return
	}
	time.Sleep(30 * time.Second)
	os.Exit(0)
}

func helperResidentCopy(t *testing.T) ResolvedCopy {
	t.Helper()
	m, err := ParseManifest([]byte(residentManifestJSON))
	if err != nil {
		t.Fatal(err)
	}
	return ResolvedCopy{
		Exe:      os.Args[0],
		Source:   SourceSharedPath,
		Manifest: m,
	}
}

func TestTierBWindows_LiveSessionStateIsolationIdleAndClose(t *testing.T) {
	stateDir := filepath.Join(t.TempDir(), "tierb-state")
	c := New(Config{
		StateDir:    stateDir,
		IdleTimeout: 120 * time.Millisecond,
	})
	c.tierBLaunchArgs = []string{"-test.run=^TestTierBHelperProcess$"}
	c.tierBBaseEnv = append(os.Environ(), "ENGINECLIENT_TIERB_HELPER_MODE=serve-normal", "FILEDO_STATE_DIR="+`C:\Old\Personal`)
	copy := helperResidentCopy(t)

	var firstPID json.Number
	for i := 0; i < 10; i++ {
		res, err := c.RunWithCopy(context.Background(), copy, RunRequest{
			Verb: "copy",
			Args: []string{"copy", `C:\a`, `C:\b`},
		})
		if err != nil {
			t.Fatalf("call %d failed: %v", i, err)
		}
		if res.Transport != TransportTierB || res.Verdict != VerdictDone || res.Response == nil {
			t.Fatalf("call %d unexpected result: %+v", i, res)
		}
		if res.Response.Data["stateDir"] != stateDir || res.Response.Data["hasNohist"] != true {
			t.Fatalf("call %d state/nohist isolation failed: data=%v", i, res.Response.Data)
		}
		pidNum, _ := res.Response.Data["pid"].(json.Number)
		if i == 0 {
			firstPID = pidNum
		} else if pidNum != firstPID {
			t.Fatalf("call %d switched PID from %s to %s", i, firstPID, pidNum)
		}
		summary := res.SafeSummary()
		if strings.Contains(summary, "SecretUser") || strings.Contains(summary, "raw prose") {
			t.Fatalf("SafeSummary leaked prose: %q", summary)
		}
	}

	// Wait for idle timeout EOF exit.
	time.Sleep(350 * time.Millisecond)
	if c.session != nil && c.session.Active() {
		t.Fatalf("expected resident child exited after IdleTimeout")
	}

	// Calling again starts a fresh child, and Close() terminates it cleanly via EOF.
	resAfter, err := c.RunWithCopy(context.Background(), copy, RunRequest{
		Verb: "copy",
		Args: []string{"copy", `C:\a`, `C:\b`},
	})
	if err != nil {
		t.Fatalf("post-idle call failed: %v", err)
	}
	if secondPID, _ := resAfter.Response.Data["pid"].(json.Number); secondPID == firstPID {
		t.Fatalf("expected new PID after idle exit, still got %s", secondPID)
	}
	if err := c.Close(); err != nil {
		t.Fatalf("Close() failed: %v", err)
	}
}

func TestTierBWindows_InBandCancelKillsGrandchildViaJobObject(t *testing.T) {
	gcPIDFile := filepath.Join(t.TempDir(), "gc-tierb.pid")
	c := New(Config{
		StateDir:    t.TempDir(),
		CancelGrace: 150 * time.Millisecond,
	})
	c.tierBLaunchArgs = []string{"-test.run=^TestTierBHelperProcess$"}
	c.tierBBaseEnv = append(
		os.Environ(),
		"ENGINECLIENT_TIERB_HELPER_MODE=serve-ignore-cancel-grandchild",
		"ENGINECLIENT_TIERB_GC_PID_FILE="+gcPIDFile,
	)
	copy := helperResidentCopy(t)
	defer c.Close()

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(150 * time.Millisecond)
		cancel()
	}()
	res, err := c.RunWithCopy(ctx, copy, RunRequest{
		Verb: "copy",
		Args: []string{"copy", `C:\a`, `C:\b`},
	})
	if err != nil {
		t.Fatalf("forced cancel error: %v", err)
	}
	if !res.Stopped || !res.ForcedTermination || res.Verdict != VerdictStopped || res.ExitCode != 16 || res.Transport != TransportTierB {
		t.Fatalf("unexpected forced cancel result: %+v", res)
	}
	if rawPID, readErr := os.ReadFile(gcPIDFile); readErr == nil {
		var gcPID int
		if _, scanErr := fmt.Sscanf(strings.TrimSpace(string(rawPID)), "%d", &gcPID); scanErr == nil && gcPID > 0 {
			time.Sleep(50 * time.Millisecond)
			if proc, openErr := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(gcPID)); openErr == nil {
				var code uint32
				_ = windows.GetExitCodeProcess(proc, &code)
				_ = windows.CloseHandle(proc)
				const stillActive = 259
				if code == stillActive {
					t.Fatalf("grandchild pid %d remained active after Tier B Job Object termination", gcPID)
				}
			}
		}
	}
}

func TestTierBWindows_LiveCrashAndTimeoutDowngradeToTierA(t *testing.T) {
	copy := helperResidentCopy(t)
	cases := []struct {
		name     string
		mode     string
		timeout  time.Duration
		wantCode string
	}{
		{"live-crash", "serve-crash-immediately", 0, "tier-b-crash"},
		{"live-timeout", "serve-hang-timeout", 120 * time.Millisecond, "tier-b-timeout"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := New(Config{StateDir: t.TempDir()})
			c.tierBLaunchArgs = []string{"-test.run=^TestTierBHelperProcess$"}
			c.tierBBaseEnv = append(os.Environ(), "ENGINECLIENT_TIERB_HELPER_MODE="+tc.mode)
			defer c.Close()

			res, err := c.RunWithCopy(context.Background(), copy, RunRequest{
				Verb:    "copy",
				Args:    []string{"-test.run=^TestTierAHelperProcess$", "--", "copy"},
				BaseEnv: append(os.Environ(), "ENGINECLIENT_HELPER_MODE=inspect"),
				Timeout: tc.timeout,
			})
			if err != nil {
				t.Fatalf("expected transparent Tier A downgrade, got err=%v", err)
			}
			if res.Transport != TransportTierA || !res.DowngradedFromTierB || res.TierBDowngradeCode != tc.wantCode || res.Verdict != VerdictDone {
				t.Fatalf("unexpected downgrade result: %+v", res)
			}
		})
	}
}
