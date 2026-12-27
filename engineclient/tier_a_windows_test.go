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
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func argValue(args []string, flag string) string {
	for i := 0; i < len(args); i++ {
		if args[i] == flag && i+1 < len(args) {
			return args[i+1]
		}
		if strings.HasPrefix(args[i], flag+"=") {
			return strings.TrimPrefix(args[i], flag+"=")
		}
	}
	return ""
}

func TestTierAHelperProcess(t *testing.T) {
	mode := os.Getenv("ENGINECLIENT_HELPER_MODE")
	if mode == "" {
		return
	}
	// Strip test harness flags before checking engine args.
	args := os.Args[1:]
	for i, a := range args {
		if a == "--" {
			args = args[i+1:]
			break
		}
	}
	eventsPath := argValue(args, "--events")
	stopPath := argValue(args, "--stop-file")

	writeEvent := func(line string) {
		if eventsPath == "" {
			return
		}
		f, err := os.OpenFile(eventsPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			return
		}
		_, _ = f.WriteString(line)
		_ = f.Close()
	}

	switch mode {
	case "inspect":
		stateDir := os.Getenv("FILEDO_STATE_DIR")
		secretVal := os.Getenv("FD_HELPER_PW")
		payload := map[string]any{
			"schemaVersion": 1,
			"command":       "copy",
			"status":        "done",
			"verdict":       "Done",
			"exitCode":      0,
			"message":       "Copied raw English prose with C:\\SecretUser\\file.txt",
			"numbers":       map[string]any{"filesCopied": 2},
			"undo":          map[string]any{"available": true, "runId": 7, "storage": "recycle-bin"},
			"data": map[string]any{
				"stateDir":  stateDir,
				"hasState":  stateDir != "",
				"hasNohist": slices.Contains(args, "nohist"),
				"secretLen": len(secretVal),
				"secretArg": slices.Contains(args, secretVal) && secretVal != "",
				"clashList": `C:\lists\clash.lst`,
			},
		}
		_, _ = fmt.Fprintln(os.Stderr, "raw stderr C:\\SecretUser\\private.txt")
		_, _ = fmt.Fprintln(os.Stderr, "reason=destination-name")
		b, _ := json.Marshal(payload)
		_, _ = fmt.Println(string(b))
		os.Exit(0)

	case "events-and-version-bad":
		half := `{"schemaVersion":1,"kind":"progress","data":{"doneItems":1,"totalItems":0`
		writeEvent(half)
		time.Sleep(40 * time.Millisecond)
		writeEvent(`,"doneBytes":10,"totalBytes":0}}` + "\n")
		writeEvent(`{"schemaVersion":2,"kind":"result","data":{"verdict":"Done"}}` + "\n")
		fmt.Println(`{"schemaVersion":1,"command":"copy","status":"done","verdict":"Done","exitCode":0}`)
		os.Exit(0)

	case "graceful-stop":
		writeEvent(`{"schemaVersion":1,"kind":"progress","data":{"doneItems":0,"totalItems":0,"doneBytes":0,"totalBytes":0}}` + "\n")
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if stopPath != "" {
				if _, err := os.Stat(stopPath); err == nil {
					writeEvent(`{"schemaVersion":1,"kind":"result","data":{"verdict":"Stopped"}}` + "\n")
					fmt.Println(`{"schemaVersion":1,"command":"copy","status":"stopped","verdict":"Stopped","exitCode":16}`)
					os.Exit(16)
				}
			}
			time.Sleep(15 * time.Millisecond)
		}
		os.Exit(2)

	case "defect-before-stop":
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if stopPath != "" {
				if _, err := os.Stat(stopPath); err == nil {
					writeEvent(`{"schemaVersion":1,"kind":"result","data":{"verdict":"Failed"}}` + "\n")
					fmt.Println(`{"schemaVersion":1,"command":"check","status":"defect","verdict":"Failed","exitCode":1,"reason":"defect"}`)
					os.Exit(1)
				}
			}
			time.Sleep(15 * time.Millisecond)
		}
		os.Exit(2)

	case "ignore-stop-grandchild":
		grandPIDFile := os.Getenv("ENGINECLIENT_GRANDCHILD_PID_FILE")
		gc := exec.Command(os.Args[0], "-test.run=^TestTierAGrandchildProcess$")
		gc.Env = append(os.Environ(), "ENGINECLIENT_GRANDCHILD=1")
		gc.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x08000000} // CREATE_NO_WINDOW
		if err := gc.Start(); err == nil && grandPIDFile != "" {
			_ = os.WriteFile(grandPIDFile, []byte(fmt.Sprintf("%d", gc.Process.Pid)), 0o600)
		}
		time.Sleep(30 * time.Second)
		os.Exit(2)
	}
}

func TestTierAGrandchildProcess(t *testing.T) {
	if os.Getenv("ENGINECLIENT_GRANDCHILD") != "1" {
		return
	}
	time.Sleep(30 * time.Second)
	os.Exit(0)
}

func helperCopy(t *testing.T) ResolvedCopy {
	t.Helper()
	m, err := ParseManifest([]byte(sampleManifestJSON))
	if err != nil {
		t.Fatal(err)
	}
	return ResolvedCopy{
		Exe:      os.Args[0],
		Source:   SourceSharedPath,
		Manifest: m,
	}
}

func TestTierA_StateIsolationVDOptOutSecretEnvAndRedaction(t *testing.T) {
	stateDir := filepath.Join(t.TempDir(), "isolated-state")
	c := New(Config{StateDir: stateDir})
	copy := helperCopy(t)

	credArg, err := CredentialArg("FD_HELPER_PW")
	if err != nil {
		t.Fatal(err)
	}

	// Non-vd call isolates state, adds nohist, passes secret only in env, matches closed stderr line, redacts prose.
	res, err := c.RunTierAWithCopy(context.Background(), copy, RunRequest{
		Verb:        "copy",
		Args:        []string{"-test.run=^TestTierAHelperProcess$", "--", "copy", credArg},
		BaseEnv:     append(os.Environ(), "ENGINECLIENT_HELPER_MODE=inspect", "FILEDO_STATE_DIR="+`C:\Old\Personal`),
		SecretEnv:   map[string]string{"FD_HELPER_PW": "TopSecret987"},
		StderrRules: []StderrLineRule{DestinationNameStderrRule},
	})
	if err != nil {
		t.Fatalf("RunTierAWithCopy(copy) failed: %v", err)
	}
	if res.Verdict != VerdictDone || res.ExitCode != 0 || res.Response == nil {
		t.Fatalf("unexpected result: %+v", res)
	}
	if res.Response.Data["stateDir"] != stateDir || res.Response.Data["hasNohist"] != true {
		t.Fatalf("state/nohist isolation failed: data=%v", res.Response.Data)
	}
	if res.Response.Data["secretLen"] != json.Number("12") || res.Response.Data["secretArg"] != false {
		t.Fatalf("secret env hygiene failed: data=%v", res.Response.Data)
	}
	if !res.Response.UndoAvailable || res.Response.UndoRunID != "7" || res.Response.ClashList != `C:\lists\clash.lst` {
		t.Fatalf("undo/clash parsing failed: undo=%+v clash=%q", res.Response.Undo, res.Response.ClashList)
	}
	if !res.HasStderrToken("destination-name") {
		t.Fatalf("expected destination-name stderr token, got %v", res.MatchedStderrTokens)
	}
	summary := res.SafeSummary()
	if strings.Contains(summary, "SecretUser") || strings.Contains(summary, "private.txt") || strings.Contains(summary, "Copied raw") {
		t.Fatalf("SafeSummary leaked raw stdout/stderr prose: %q", summary)
	}
	if !strings.Contains(summary, "filesCopied=2") {
		t.Fatalf("SafeSummary missing safe count filesCopied=2: %q", summary)
	}

	// vd call with ShareDiskManagerState strips FILEDO_STATE_DIR and skips nohist.
	resVD, err := c.RunTierAWithCopy(context.Background(), copy, RunRequest{
		Verb:                  "vd info",
		Args:                  []string{"-test.run=^TestTierAHelperProcess$", "--", "vd", "info"},
		ShareDiskManagerState: true,
		BaseEnv:               append(os.Environ(), "ENGINECLIENT_HELPER_MODE=inspect", "FILEDO_STATE_DIR="+`C:\Old\Personal`),
	})
	if err != nil {
		t.Fatalf("RunTierAWithCopy(vd) failed: %v", err)
	}
	if resVD.Response.Data["hasState"] != false || resVD.Response.Data["hasNohist"] != false {
		t.Fatalf("expected vd opt-out to omit stateDir and nohist, got data=%v", resVD.Response.Data)
	}
}

func TestTierA_EventsPartialAndVersionGate(t *testing.T) {
	c := New(Config{StateDir: t.TempDir()})
	copy := helperCopy(t)

	var mu sync.Mutex
	var seen []StreamEvent
	res, err := c.RunTierAWithCopy(context.Background(), copy, RunRequest{
		Verb:              "copy",
		Args:              []string{"-test.run=^TestTierAHelperProcess$", "--", "copy"},
		BaseEnv:           append(os.Environ(), "ENGINECLIENT_HELPER_MODE=events-and-version-bad"),
		EventPollInterval: 15 * time.Millisecond,
		OnEvent: func(ev StreamEvent) {
			mu.Lock()
			seen = append(seen, ev)
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("unexpected fallback error: %v", err)
	}
	if res.Verdict != VerdictNotProven || res.EventProtocolErr == nil {
		t.Fatalf("expected Not proven with EventProtocolErr on schemaVersion 2, got verdict=%q err=%v", res.Verdict, res.EventProtocolErr)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 1 || seen[0].Progress == nil || !seen[0].Progress.IsIndeterminate() {
		t.Fatalf("expected 1 indeterminate progress event from split write, got %+v", seen)
	}
}

func TestTierA_StopFileGracefulDefectAndForcedJobKill(t *testing.T) {
	c := New(Config{StateDir: t.TempDir()})
	copy := helperCopy(t)

	// 1. Graceful stop -> Stopped exit 16.
	ctx1, cancel1 := context.WithCancel(context.Background())
	go func() {
		time.Sleep(120 * time.Millisecond)
		cancel1()
	}()
	res1, err := c.RunTierAWithCopy(ctx1, copy, RunRequest{
		Verb:        "copy",
		Args:        []string{"-test.run=^TestTierAHelperProcess$", "--", "copy"},
		BaseEnv:     append(os.Environ(), "ENGINECLIENT_HELPER_MODE=graceful-stop"),
		CancelGrace: 2 * time.Second,
	})
	if err != nil {
		t.Fatalf("graceful stop error: %v", err)
	}
	if !res1.Stopped || res1.ForcedTermination || res1.Verdict != VerdictStopped || res1.ExitCode != 16 {
		t.Fatalf("unexpected graceful stop result: %+v", res1)
	}

	// 2. Defect recorded before stop -> stays Failed exit 1.
	ctx2, cancel2 := context.WithCancel(context.Background())
	go func() {
		time.Sleep(120 * time.Millisecond)
		cancel2()
	}()
	res2, err := c.RunTierAWithCopy(ctx2, copy, RunRequest{
		Verb:        "check",
		Args:        []string{"-test.run=^TestTierAHelperProcess$", "--", "check"},
		BaseEnv:     append(os.Environ(), "ENGINECLIENT_HELPER_MODE=defect-before-stop"),
		CancelGrace: 2 * time.Second,
	})
	if err != nil {
		t.Fatalf("defect-before-stop error: %v", err)
	}
	if res2.Stopped || res2.Verdict != VerdictFailed || res2.ExitCode != 1 {
		t.Fatalf("defect must outrank stop: got %+v", res2)
	}

	// 3. Ignored stop-file -> grace expires -> Job Object kills child AND grandchild -> Stopped exit 16.
	gcPIDFile := filepath.Join(t.TempDir(), "gc.pid")
	ctx3, cancel3 := context.WithCancel(context.Background())
	go func() {
		time.Sleep(150 * time.Millisecond)
		cancel3()
	}()
	res3, err := c.RunTierAWithCopy(ctx3, copy, RunRequest{
		Verb: "copy",
		Args: []string{"-test.run=^TestTierAHelperProcess$", "--", "copy"},
		BaseEnv: append(
			os.Environ(),
			"ENGINECLIENT_HELPER_MODE=ignore-stop-grandchild",
			"ENGINECLIENT_GRANDCHILD_PID_FILE="+gcPIDFile,
		),
		CancelGrace: 200 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("forced termination error: %v", err)
	}
	if !res3.Stopped || !res3.ForcedTermination || res3.Verdict != VerdictStopped || res3.ExitCode != 16 {
		t.Fatalf("unexpected forced termination result: %+v", res3)
	}
	if rawPID, readErr := os.ReadFile(gcPIDFile); readErr == nil {
		var gcPID int
		if _, scanErr := fmt.Sscanf(strings.TrimSpace(string(rawPID)), "%d", &gcPID); scanErr == nil && gcPID > 0 {
			// Give OS a moment to reap the terminated process.
			time.Sleep(50 * time.Millisecond)
			// Check process exit via Windows API.
			if proc, openErr := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(gcPID)); openErr == nil {
				var code uint32
				_ = windows.GetExitCodeProcess(proc, &code)
				_ = windows.CloseHandle(proc)
				const stillActive = 259
				if code == stillActive {
					t.Fatalf("grandchild pid %d remained active after Job Object termination", gcPID)
				}
			}
		}
	}
}
