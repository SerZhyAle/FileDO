package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func TestExchangeHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_EXCHANGE_HELPER") != "1" {
		return
	}
	var passed []string
	for i, a := range os.Args {
		if a == "--" {
			passed = os.Args[i+1:]
			break
		}
	}
	if argsFile := os.Getenv("EXCHANGE_HELPER_ARGS_FILE"); argsFile != "" {
		raw, _ := json.Marshal(passed)
		_ = os.WriteFile(argsFile, raw, 0o600)
	}
	if out := os.Getenv("EXCHANGE_HELPER_STDOUT"); out != "" {
		_, _ = fmt.Fprint(os.Stdout, out)
	}
	if errOut := os.Getenv("EXCHANGE_HELPER_STDERR"); errOut != "" {
		_, _ = fmt.Fprint(os.Stderr, errOut)
	}
	code, _ := strconv.Atoi(os.Getenv("EXCHANGE_HELPER_EXIT"))
	os.Exit(code)
}

func swapExchangeSeams(t *testing.T, cmdPath string, cmdFn func(string, []string) *exec.Cmd) {
	t.Helper()
	savedPath, savedCmd := exchangeCommanderPath, exchangeCommanderCommand
	exchangeCommanderPath = func() string { return cmdPath }
	if cmdFn != nil {
		exchangeCommanderCommand = cmdFn
	}
	t.Cleanup(func() {
		exchangeCommanderPath, exchangeCommanderCommand = savedPath, savedCmd
	})
}

func TestExchangeCommands_ListedInCommandsJSON(t *testing.T) {
	h := newAppCmdHarness(t, testPipePath(t))
	if code := runAppCmd(t, "commands", "--json"); code != 0 {
		t.Fatalf("commands --json exited %d, want 0", code)
	}
	var m struct {
		Commands []struct {
			Name      string `json:"name"`
			Forward   string `json:"forward"`
			ColdStart string `json:"coldStart"`
			Risk      string `json:"risk"`
			Args      []struct {
				Name string `json:"name"`
			} `json:"args"`
			Returns []struct {
				Name string `json:"name"`
			} `json:"returns"`
		} `json:"commands"`
	}
	if err := json.Unmarshal(h.out.Bytes(), &m); err != nil {
		t.Fatalf("unmarshal commands --json: %v", err)
	}
	byName := map[string]struct {
		forward   string
		coldStart string
		risk      string
		args      map[string]bool
		returns   map[string]bool
	}{}
	for _, c := range m.Commands {
		am := map[string]bool{}
		for _, a := range c.Args {
			am[a.Name] = true
		}
		rm := map[string]bool{}
		for _, r := range c.Returns {
			rm[r.Name] = true
		}
		byName[c.Name] = struct {
			forward   string
			coldStart string
			risk      string
			args      map[string]bool
			returns   map[string]bool
		}{c.Forward, c.ColdStart, c.Risk, am, rm}
	}

	wants := []struct {
		name    string
		risk    string
		args    []string
		returns []string
	}{
		{"exchange status", "safe", []string{"json", "result"}, []string{"accountConfigured", "state", "connected", "server", "since", "functions"}},
		{"exchange sign-in", "leaves-machine", []string{"server", "connection-file", "login", "secret-file", "code", "invitation-word-file", "fingerprint", "device-name", "replace", "json", "result"}, []string{"outcome", "fingerprint"}},
		{"exchange sign-out", "leaves-machine", []string{"yes", "json", "result"}, []string{"outcome", "serverTold"}},
		{"exchange link", "leaves-machine", []string{"out", "overwrite", "from", "device-name", "json", "result"}, []string{"outcome", "fingerprint"}},
		{"exchange devices", "reads-user-data", []string{"json", "result"}, []string{"state", "streamOnline", "linked", "serverSupportsLinking", "devices"}},
		{"exchange device-remove", "leaves-machine", []string{"device", "yes", "json", "result"}, []string{"outcome"}},
		{"exchange mode", "leaves-machine", []string{"mode", "yes", "json", "result"}, []string{"mode", "changed"}},
	}
	for _, w := range wants {
		got, ok := byName[w.name]
		if !ok {
			t.Fatalf("commands --json missing %q", w.name)
		}
		if got.forward != "never" || got.coldStart != "oneshot" || got.risk != w.risk {
			t.Errorf("%s: got forward=%q coldStart=%q risk=%q, want never/oneshot/%s", w.name, got.forward, got.coldStart, got.risk, w.risk)
		}
		for _, a := range w.args {
			if !got.args[a] {
				t.Errorf("%s: missing arg %q", w.name, a)
			}
		}
		for _, r := range w.returns {
			if !got.returns[r] {
				t.Errorf("%s: missing return %q", w.name, r)
			}
		}
	}
}

func TestExchangeCommands_CanSupported(t *testing.T) {
	cases := [][]string{
		{"exchange", "sign-in", "--json"},
		{"exchange", "status", "--result", "out.json", "--json"},
		{"exchange", "sign-in", "--server", "host:443", "--login", "u", "--secret-file", "s.txt", "--fingerprint", "SHA256:aa", "--device-name", "PC", "--replace", "--result", "r.json", "--json"},
		{"exchange", "sign-out", "--yes", "--json"},
		{"exchange", "mode", "personal", "--yes", "--json"},
		{"exchange", "mode", "strict", "--json"},
	}
	for _, args := range cases {
		h := newAppCmdHarness(t, testPipePath(t))
		if code := canMain(args, true); code != 0 {
			t.Fatalf("can %v: exit %d, out=%s err=%s", args, code, h.out.String(), h.err.String())
		}
		var resp appCmdResponse
		if err := json.Unmarshal(h.out.Bytes(), &resp); err != nil {
			t.Fatalf("can %v: invalid JSON %q: %v", args, h.out.String(), err)
		}
		if sup, _ := resp.Data["supported"].(bool); !sup {
			t.Errorf("can %v: supported=%v, want true (out=%s)", args, resp.Data["supported"], h.out.String())
		}
	}
}

func TestExchangeCommands_ForwardsArgsOutputAndExitCodesWithoutHistoryOrSecrets(t *testing.T) {
	pipe := testPipePath(t)
	h := newAppCmdHarness(t, pipe)
	f := startFakeFirstInstance(t, pipe, doneAnswer(nil))

	stateDir := t.TempDir()
	t.Setenv("FILEDO_STATE_DIR", stateDir)

	const sentinel = "SuperSecret-Sentinel-9942"
	secretPath := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(secretPath, []byte(sentinel+"\n"), 0o600); err != nil {
		t.Fatalf("write secret file: %v", err)
	}

	argsFile := filepath.Join(t.TempDir(), "args.json")
	codes := []int{0, 1, 2, 10, 11, 15}
	for _, wantCode := range codes {
		t.Run(fmt.Sprintf("exit_%d", wantCode), func(t *testing.T) {
			h.out.Reset()
			h.err.Reset()
			wantOut := fmt.Sprintf(`{"schemaVersion":1,"command":"exchange sign-in","exitCode":%d}`+"\n", wantCode)
			wantErr := fmt.Sprintf("stderr-line-%d\n", wantCode)

			swapExchangeSeams(t, `C:\fake\filedo_commander.exe`, func(exePath string, args []string) *exec.Cmd {
				cmdArgs := append([]string{"-test.run=^TestExchangeHelperProcess$", "--"}, args...)
				cmd := exec.Command(os.Args[0], cmdArgs...)
				cmd.Env = append(os.Environ(),
					"GO_WANT_EXCHANGE_HELPER=1",
					"EXCHANGE_HELPER_EXIT="+strconv.Itoa(wantCode),
					"EXCHANGE_HELPER_STDOUT="+wantOut,
					"EXCHANGE_HELPER_STDERR="+wantErr,
					"EXCHANGE_HELPER_ARGS_FILE="+argsFile,
				)
				return cmd
			})

			callArgs := []string{"exchange", "sign-in", "--server", "ex.local:443", "--login", "u", "--secret-file", secretPath, "--json"}
			gotCode := runAppCmd(t, callArgs...)
			if gotCode != wantCode {
				t.Fatalf("exit %d, want %d (out=%q err=%q)", gotCode, wantCode, h.out.String(), h.err.String())
			}
			if h.out.String() != wantOut {
				t.Errorf("stdout = %q, want %q", h.out.String(), wantOut)
			}
			if h.err.String() != wantErr {
				t.Errorf("stderr = %q, want %q", h.err.String(), wantErr)
			}
			if strings.Contains(h.out.String(), sentinel) || strings.Contains(h.err.String(), sentinel) {
				t.Errorf("secret sentinel leaked in output")
			}
			rawArgs, err := os.ReadFile(argsFile)
			if err != nil {
				t.Fatalf("read helper args: %v", err)
			}
			var gotArgs []string
			if err := json.Unmarshal(rawArgs, &gotArgs); err != nil {
				t.Fatalf("unmarshal helper args: %v", err)
			}
			if !reflect.DeepEqual(gotArgs, callArgs) {
				t.Errorf("forwarded args = %v, want %v", gotArgs, callArgs)
			}
		})
	}

	f.mu.Lock()
	pipeReqs := len(f.requests)
	f.mu.Unlock()
	if pipeReqs != 0 || h.launched != 0 {
		t.Fatalf("forward: never touched pipe (%d requests) or launched GUI (%d)", pipeReqs, h.launched)
	}
	entries, err := os.ReadDir(stateDir)
	if err != nil {
		t.Fatalf("read stateDir: %v", err)
	}
	if len(entries) != 0 {
		var names []string
		for _, ent := range entries {
			names = append(names, ent.Name())
		}
		t.Fatalf("expected zero state/history/events/receipt files, found: %v", names)
	}
}

func TestExchangeCommands_MissingCommanderReturnsExit11(t *testing.T) {
	swapExchangeSeams(t, "", nil)
	secretPath := filepath.Join(t.TempDir(), "super-secret-path.txt")

	jsonCases := [][]string{
		{"exchange", "status", "--json"},
		{"exchange", "sign-in", "--secret-file", secretPath, "--json"},
		{"exchange", "sign-out", "--yes", "--json"},
		{"exchange", "mode", "strict", "--json"},
	}
	for _, args := range jsonCases {
		h := newAppCmdHarness(t, testPipePath(t))
		if code := runAppCmd(t, args...); code != 11 {
			t.Fatalf("%v: exit %d, want 11", args, code)
		}
		var resp appCmdResponse
		if err := json.Unmarshal(h.out.Bytes(), &resp); err != nil {
			t.Fatalf("%v: invalid JSON %q: %v", args, h.out.String(), err)
		}
		if resp.Status != "failed" || resp.Verdict != "Not proven" || resp.ExitCode != 11 || resp.Reason != "target-missing" {
			t.Errorf("%v: unexpected response %+v", args, resp)
		}
		if strings.Contains(resp.Message, secretPath) {
			t.Errorf("%v: message leaked secret path: %q", args, resp.Message)
		}
	}

	h := newAppCmdHarness(t, testPipePath(t))
	if code := runAppCmd(t, "exchange", "status"); code != 11 {
		t.Fatalf("text status: exit %d, want 11", code)
	}
	if h.out.Len() != 0 {
		t.Errorf("text status: expected empty stdout, got %q", h.out.String())
	}
	if !strings.Contains(h.err.String(), "Error: filedo_commander.exe was not found") {
		t.Errorf("text status: unexpected stderr %q", h.err.String())
	}
}

func TestFindCommanderExecutable_SiblingAndRegistry(t *testing.T) {
	savedExe, savedReg := exchangeExecutablePath, exchangeRegistryCommanderDir
	t.Cleanup(func() {
		exchangeExecutablePath, exchangeRegistryCommanderDir = savedExe, savedReg
	})

	siblingDir := t.TempDir()
	regDir := t.TempDir()
	emptyDir := t.TempDir()
	siblingExe := filepath.Join(siblingDir, exchangeCommanderExeName)
	regExe := filepath.Join(regDir, exchangeCommanderExeName)
	if err := os.WriteFile(siblingExe, []byte("sib"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(regExe, []byte("reg"), 0o600); err != nil {
		t.Fatal(err)
	}

	exchangeExecutablePath = func() (string, error) { return filepath.Join(siblingDir, "filedo.exe"), nil }
	exchangeRegistryCommanderDir = func() string { return regDir }
	if got := findCommanderExecutable(); got != siblingExe {
		t.Errorf("side-by-side: got %q, want %q", got, siblingExe)
	}

	exchangeExecutablePath = func() (string, error) { return filepath.Join(emptyDir, "filedo.exe"), nil }
	if got := findCommanderExecutable(); got != regExe {
		t.Errorf("registry fallback: got %q, want %q", got, regExe)
	}

	exchangeRegistryCommanderDir = func() string { return emptyDir }
	if got := findCommanderExecutable(); got != "" {
		t.Errorf("neither present: got %q, want empty", got)
	}
}

func TestExchangeCommands_ForwardsModeArgs(t *testing.T) {
	pipe := testPipePath(t)
	h := newAppCmdHarness(t, pipe)
	stateDir := t.TempDir()
	t.Setenv("FILEDO_STATE_DIR", stateDir)
	argsFile := filepath.Join(t.TempDir(), "mode-args.json")
	swapExchangeSeams(t, `C:\fake\filedo_commander.exe`, func(exePath string, args []string) *exec.Cmd {
		cmdArgs := append([]string{"-test.run=^TestExchangeHelperProcess$", "--"}, args...)
		cmd := exec.Command(os.Args[0], cmdArgs...)
		cmd.Env = append(os.Environ(),
			"GO_WANT_EXCHANGE_HELPER=1",
			"EXCHANGE_HELPER_EXIT=0",
			`EXCHANGE_HELPER_STDOUT={"schemaVersion":1,"command":"exchange mode","exitCode":0,"data":{"mode":"personal","changed":true}}`+"\n",
			"EXCHANGE_HELPER_ARGS_FILE="+argsFile,
		)
		return cmd
	})
	callArgs := []string{"exchange", "mode", "personal", "--yes", "--json"}
	if code := runAppCmd(t, callArgs...); code != 0 {
		t.Fatalf("exit %d, want 0 (out=%q err=%q)", code, h.out.String(), h.err.String())
	}
	rawArgs, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatalf("read helper args: %v", err)
	}
	var gotArgs []string
	if err := json.Unmarshal(rawArgs, &gotArgs); err != nil {
		t.Fatalf("unmarshal helper args: %v", err)
	}
	if !reflect.DeepEqual(gotArgs, callArgs) {
		t.Errorf("forwarded args = %v, want %v", gotArgs, callArgs)
	}
	entries, err := os.ReadDir(stateDir)
	if err != nil {
		t.Fatalf("read stateDir: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected zero state files, found %d", len(entries))
	}
}
