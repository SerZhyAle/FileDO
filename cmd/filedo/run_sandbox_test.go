//go:build windows

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"filedo/sandbox"
	"filedo/statedir"
)

// End to end tests of the sandbox options of `filedo run` (FILEDO-1975). The program under the sandbox is this test
// binary in a probe mode, so it says exactly what Windows refused.

const sandboxProbeEnv = "FILEDO_SANDBOX_PROBE"

func init() {
	if os.Getenv(sandboxProbeEnv) != "1" || len(os.Args) < 3 {
		return
	}
	fail := func(err error) {
		fmt.Fprintln(os.Stderr, err)
		if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			os.Exit(42)
		}
		os.Exit(41)
	}
	switch mode, arg := os.Args[1], os.Args[2]; mode {
	case "write":
		if err := os.WriteFile(arg, []byte("probe"), 0o600); err != nil {
			fail(err)
		}
	case "read":
		data, err := os.ReadFile(arg)
		if err != nil {
			fail(err)
		}
		fmt.Println(string(data))
	case "dial":
		c, err := net.DialTimeout("tcp", arg, 300*time.Millisecond)
		if err != nil {
			fail(err)
		}
		c.Close()
		fmt.Println("CONNECTED")
	case "alloc":
		mib, _ := strconv.Atoi(arg)
		for i := 0; i < mib; i++ {
			if _, err := windows.VirtualAlloc(0, 1<<20, windows.MEM_COMMIT|windows.MEM_RESERVE, windows.PAGE_READWRITE); err != nil {
				fmt.Fprintln(os.Stderr, "out of memory:", err)
				os.Exit(45)
			}
		}
	case "tree": // arg is the file that takes the two process numbers
		child := exec.Command(os.Args[0], "sleep", "30")
		// Without Stdin Go opens NUL, which Windows Server refuses to a container.
		child.Stdin, child.Stdout, child.Stderr = os.Stdin, os.Stdout, os.Stderr
		if err := child.Start(); err != nil {
			fail(err)
		}
		if err := os.WriteFile(arg, fmt.Appendf(nil, "%d %d\n", os.Getpid(), child.Process.Pid), 0o600); err != nil {
			fail(err)
		}
		time.Sleep(30 * time.Second)
	case "sleep":
		time.Sleep(30 * time.Second)
	default:
		os.Exit(2)
	}
	os.Exit(0)
}

type sandboxAnswer struct {
	ExitCode int                    `json:"exitCode"`
	Status   string                 `json:"status"`
	Reason   string                 `json:"reason"`
	Message  string                 `json:"message"`
	Data     map[string]interface{} `json:"data"`
}

// runSandboxVerb runs the built filedo.exe and returns the JSON answer (when asked for) and everything printed.
func runSandboxVerb(t *testing.T, state string, args ...string) (sandboxAnswer, int, string) {
	t.Helper()
	cmd := exec.Command(filedoExe, append([]string{"run"}, args...)...)
	cmd.Env = append(os.Environ(), statedir.EnvOverride+"="+state, sandboxProbeEnv+"=1")
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if err := cmd.Run(); err != nil && cmd.ProcessState == nil {
		t.Fatalf("filedo did not start: %v", err)
	}
	var ans sandboxAnswer
	if s := strings.TrimSpace(out.String()); strings.HasPrefix(s, "{") {
		if err := json.Unmarshal([]byte(s), &ans); err != nil {
			t.Fatalf("not one JSON answer: %v\n%s", err, s)
		}
	}
	return ans, cmd.ProcessState.ExitCode(), out.String() + errOut.String()
}

func probeArgs(options []string, mode, arg string) []string {
	return append(append([]string{"--json"}, options...), "--", os.Args[0], mode, arg)
}

func assertNoSandboxLeft(t *testing.T, state string, folders ...string) {
	t.Helper()
	t.Setenv(statedir.EnvOverride, state)
	if js, err := sandbox.ListJournals(); err != nil || len(js) != 0 {
		t.Errorf("sandbox journals left: %v, %v", js, err)
	}
	dir, err := sandbox.JournalDir()
	if err != nil {
		t.Fatal(err)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "tmp-*")); len(left) != 0 {
		t.Errorf("sandbox temp folders left: %v", left)
	}
	for _, f := range folders {
		sddl, err := sandbox.DACLSDDL(f)
		if err != nil || strings.Contains(sddl, "S-1-15-2-") {
			t.Errorf("container permission left on %s: %q, %v", f, sddl, err)
		}
	}
}

func TestRunSandboxVerbNoneIsTheRunOfBefore(t *testing.T) {
	plain, err := parseRunArgs([]string{"--", "cmd"})
	if err != nil {
		t.Fatal(err)
	}
	none, err := parseRunArgs([]string{"--sandbox", "none", "--", "cmd"})
	if err != nil || !reflect.DeepEqual(plain, none) {
		t.Fatalf("--sandbox none is not the run of before: %+v, %v", none.cfg.Sandbox, err)
	}
	full, err := parseRunArgs([]string{"--sandbox=Strict", "--sandbox-ro", `C:\a`, "--sandbox-ro", `C:\b`, "--sandbox-rw", `C:\c`,
		"--sandbox-net", "--sandbox-max-memory", "64MB", "--sandbox-max-processes", "5", "--sandbox-cpu", "50", "--", "cmd"})
	want := sandbox.Config{Tier: sandbox.TierStrict, ReadOnlyPaths: []string{`C:\a`, `C:\b`}, ReadWritePaths: []string{`C:\c`},
		AllowNetwork: true, MaxMemoryBytes: 64 << 20, MaxProcesses: 5, CPURatePercent: 50}
	if err != nil || !reflect.DeepEqual(full.cfg.Sandbox, want) {
		t.Fatalf("options: %+v, %v", full.cfg.Sandbox, err)
	}
	vm, err := parseRunArgs([]string{"--sandbox=VM", "--sandbox-ro", `C:\a`, "--sandbox-rw", `C:\c`,
		"--sandbox-net", "--sandbox-max-memory", "2GB", "--", "cmd"})
	wantVM := sandbox.Config{Tier: sandbox.TierVM, ReadOnlyPaths: []string{`C:\a`}, ReadWritePaths: []string{`C:\c`},
		AllowNetwork: true, MaxMemoryBytes: 2 << 30}
	if err != nil || !reflect.DeepEqual(vm.cfg.Sandbox, wantVM) || vm.cfg.SandboxHint != "cli" {
		t.Fatalf("vm options: %+v, hint=%q, err=%v", vm.cfg.Sandbox, vm.cfg.SandboxHint, err)
	}

	marker := filepath.Join(t.TempDir(), "made.txt")
	ans, code, _ := runSandboxVerb(t, t.TempDir(), probeArgs([]string{"--sandbox", "none"}, "write", marker)...)
	if code != 0 || ans.Data["status"] != "passed" {
		t.Fatalf("code %d, answer %+v", code, ans)
	}
	for _, key := range []string{"sandboxTier", "sandboxDenied", "sandboxNote"} {
		if _, has := ans.Data[key]; has {
			t.Errorf("a run without a sandbox answers %s", key)
		}
	}
}

func TestRunSandboxVerbRefusesAndStartsNothing(t *testing.T) {
	t.Setenv(sandbox.EnvVMDisable, "1")
	dir := t.TempDir()
	marker, lock := filepath.Join(dir, "ran.txt"), filepath.Join(dir, "run.lock")
	for _, c := range []struct {
		code    int
		options []string
	}{
		{12, []string{"--sandbox", "vm"}},
		{12, []string{"--sandbox", "vm", "--sandbox-ro", dir, "--sandbox-rw", dir, "--sandbox-net", "--sandbox-max-memory", "2048MB"}},
		{12, []string{"--sandbox", "stricter"}},
		{12, []string{"--sandbox", "vm", "--detach"}},
		{12, []string{"--sandbox", "vm", "--lock", lock}},
		{10, []string{"--sandbox", "VM", "--sandbox-rw", dir, "--keep-descendants"}},
		{10, []string{"--sandbox", "vm", "--sandbox-max-processes", "4"}},
		{10, []string{"--sandbox", "vm", "--sandbox-cpu", "50"}},
		{10, []string{"--sandbox", "vm", "--sandbox-max-memory", "512MB"}},
		{10, []string{"--sandbox", "vm", "--sandbox-ro", dir + `\*`}},
		{10, []string{"--sandbox-rw", dir}},
		{10, []string{"--sandbox", "none", "--sandbox-net"}},
		{10, []string{"--sandbox", "light", "--sandbox-net"}},
		{10, []string{"--sandbox", "light", "--keep-descendants"}},
		{10, []string{"--sandbox", "light", "--sandbox-cpu", "101"}},
		{10, []string{"--sandbox", "light", "--sandbox-max-processes", "0"}},
		{10, []string{"--sandbox", "light", "--sandbox-max-memory", "lots"}},
		{10, []string{"--sandbox", "strict", "--sandbox-ro", dir + `\*`}},
		{10, []string{"--sandbox", "strict", "--sandbox-net=1"}},
	} {
		state := t.TempDir()
		ans, code, out := runSandboxVerb(t, state, probeArgs(c.options, "write", marker)...)
		if code != c.code {
			t.Errorf("%v: code %d, want %d: %s", c.options, code, c.code, out)
		}
		if c.code == 12 && (ans.Reason != reasonSandboxUnavailable || ans.Status != "refused" ||
			!strings.Contains(ans.Message, "could not run in this sandbox") || ans.Data["sandboxDenied"] != true) {
			t.Errorf("%v: answer %+v", c.options, ans)
		}
		if c.code == 12 && len(c.options) >= 2 && strings.EqualFold(c.options[1], "vm") && ans.Data["sandboxTier"] != "vm" {
			t.Errorf("%v: sandboxTier = %v, want vm", c.options, ans.Data["sandboxTier"])
		}
		for _, path := range []string{marker, lock} {
			if _, err := os.Stat(path); err == nil {
				t.Errorf("%v: %s exists", c.options, path)
			}
		}
		if left, _ := filepath.Glob(filepath.Join(state, "runs", "*")); len(left) != 0 {
			t.Errorf("%v: a log or a run record was made: %v", c.options, left)
		}
	}
	if _, code, _ := runSandboxVerb(t, t.TempDir(), "status", "1", "--sandbox", "light"); code != 10 {
		t.Errorf("run status with --sandbox: code %d", code)
	}
}

// A grant of a folder that is not there ends the start; it is never dropped.
func TestRunSandboxVerbMissingGrantDoesNotStart(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "ran.txt")
	for _, tier := range []string{"light", "strict"} {
		state := t.TempDir()
		_, code, out := runSandboxVerb(t, state, probeArgs([]string{"--sandbox", tier, "--sandbox-rw", filepath.Join(dir, "no-such")}, "write", marker)...)
		if code != 11 {
			t.Errorf("%s: code %d: %s", tier, code, out)
		}
		if _, err := os.Stat(marker); err == nil {
			t.Errorf("%s: the program ran", tier)
		}
		assertNoSandboxLeft(t, state)
	}
}

// Acceptance 1: the light tier cannot write a protected file and is stopped at its memory cap.
func TestRunSandboxVerbLight(t *testing.T) {
	protected := filepath.Join(t.TempDir(), "protected.txt")
	if err := os.WriteFile(protected, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	state := t.TempDir()
	ans, code, _ := runSandboxVerb(t, state, probeArgs([]string{"--sandbox", "light"}, "write", protected)...)
	note := fmt.Sprint(ans.Data["sandboxNote"])
	if code != 1 || ans.Data["sandboxTier"] != "light" || ans.Data["sandboxDenied"] != true ||
		!strings.Contains(note, "access was denied") ||
		!strings.Contains(note, "--sandbox-rw") || strings.Contains(note, "ReadWritePaths") {
		t.Fatalf("protected write: code %d, answer %+v", code, ans)
	}
	if got, err := os.ReadFile(protected); err != nil || string(got) != "keep" {
		t.Fatalf("the protected file changed: %q, %v", got, err)
	}

	ans, code, _ = runSandboxVerb(t, state, probeArgs([]string{"--sandbox", "light", "--sandbox-max-memory", "64MB"}, "alloc", "256")...)
	if code != 1 || ans.Data["sandboxDenied"] != true || !strings.Contains(fmt.Sprint(ans.Data["sandboxNote"]), "memory limit") {
		t.Fatalf("memory cap: code %d, answer %+v", code, ans)
	}

	_, code, out := runSandboxVerb(t, state, "--sandbox", "light", "--", os.Args[0], "write", protected)
	if code != 1 || !strings.Contains(out, "Sandbox: light") || !strings.Contains(out, "access was denied") ||
		!strings.Contains(out, "--sandbox-rw") || strings.Contains(out, "ReadWritePaths") {
		t.Fatalf("human answer: code %d:\n%s", code, out)
	}
	assertNoSandboxLeft(t, state)
}

// Acceptance 2: the strict tier writes its work folder, reads no sibling and reaches no address.
func TestRunSandboxVerbStrict(t *testing.T) {
	root := t.TempDir()
	work, secret := filepath.Join(root, "work"), filepath.Join(root, "secret")
	for _, d := range []string{work, secret} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	seed := filepath.Join(secret, "seed.txt")
	if err := os.WriteFile(seed, []byte("top-secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	accepted := make(chan struct{}, 8)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			accepted <- struct{}{}
			c.Close()
		}
	}()

	state := t.TempDir()
	strict := []string{"--sandbox", "strict", "--sandbox-rw", work}
	made := filepath.Join(work, "made.txt")
	ans, code, _ := runSandboxVerb(t, state, probeArgs(strict, "write", made)...)
	if code != 0 || ans.Data["sandboxTier"] != "strict" || ans.Data["sandboxDenied"] != false {
		t.Fatalf("workspace write: code %d, answer %+v", code, ans)
	}
	ans, code, out := runSandboxVerb(t, state, probeArgs(strict, "read", seed)...)
	note := fmt.Sprint(ans.Data["sandboxNote"])
	if code != 1 || ans.Data["sandboxDenied"] != true || strings.Contains(out, "top-secret") ||
		!strings.Contains(note, "--sandbox-ro") || !strings.Contains(note, "--sandbox-rw") ||
		strings.Contains(note, "ReadOnlyPaths") || strings.Contains(note, "ReadWritePaths") {
		t.Fatalf("sibling read: code %d, answer %+v", code, ans)
	}
	ans, code, _ = runSandboxVerb(t, state, probeArgs(strict, "dial", "192.0.2.1:9")...)
	netNote := fmt.Sprint(ans.Data["sandboxNote"])
	if code != 1 || ans.Data["sandboxDenied"] != true || !strings.Contains(netNote, "network") ||
		!strings.Contains(netNote, "--sandbox-net") || strings.Contains(netNote, "AllowNetwork") {
		t.Fatalf("outbound with the network off: code %d, answer %+v", code, ans)
	}
	ans, code, _ = runSandboxVerb(t, state, probeArgs(strict, "dial", ln.Addr().String())...)
	if code != 1 || ans.Data["sandboxDenied"] != true {
		t.Fatalf("local address: code %d, answer %+v", code, ans)
	}
	select {
	case <-accepted:
		t.Fatal("the sandboxed program reached a local listener")
	default:
	}
	assertNoSandboxLeft(t, state, work)
}

// Acceptance 4: a run cancelled mid way leaves no process and no permission.
func TestRunSandboxVerbCancelLeavesNothing(t *testing.T) {
	work := t.TempDir()
	pids := filepath.Join(work, "pids.txt")
	state := t.TempDir()
	ans, code, out := runSandboxVerb(t, state, probeArgs([]string{"--sandbox", "strict", "--sandbox-rw", work, "--detach"}, "tree", pids)...)
	if code != 0 || ans.Data["status"] != "running" || ans.Data["sandboxTier"] != "strict" {
		t.Fatalf("start: code %d: %s", code, out)
	}
	id := strconv.Itoa(int(ans.Data["id"].(float64)))
	t.Cleanup(func() {
		runSandboxVerb(t, state, "cancel", id)
		waitForSupervisorExit(state, id)
	})

	var numbers []string
	for deadline := time.Now().Add(10 * time.Second); len(numbers) < 2; time.Sleep(20 * time.Millisecond) {
		data, _ := os.ReadFile(pids)
		numbers = strings.Fields(string(data))
		if time.Now().After(deadline) {
			log, _ := os.ReadFile(filepath.Join(state, "runs", id+".log"))
			t.Fatalf("the program did not report its processes: %s", log)
		}
	}
	var handles []windows.Handle
	for _, n := range numbers {
		pid, _ := strconv.Atoi(n)
		h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
		if err != nil {
			t.Fatalf("process %s: %v", n, err)
		}
		defer windows.CloseHandle(h)
		handles = append(handles, h)
	}

	ans, code, out = runSandboxVerb(t, state, "cancel", id, "--json")
	if code != 0 || ans.Data["status"] != "cancelled" || ans.Data["sandboxTier"] != "strict" {
		t.Fatalf("cancel: code %d: %s", code, out)
	}
	for i, h := range handles {
		if s, _ := windows.WaitForSingleObject(h, 3000); s != windows.WAIT_OBJECT_0 {
			t.Errorf("process %s still runs", numbers[i])
		}
	}
	assertNoSandboxLeft(t, state, work)
}

func TestRunSandboxVerbStrictBatchAndScriptStartWithoutExtraGrant(t *testing.T) {
	dir := t.TempDir()
	okBat := filepath.Join(dir, "ok.bat")
	badBat := filepath.Join(dir, "bad.bat")
	secret := filepath.Join(dir, "secret.txt")
	if err := os.WriteFile(okBat, []byte("@echo BATCH_OK\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(secret, []byte("top-secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(badBat, []byte("@echo off\r\ntype \""+secret+"\"\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	state := t.TempDir()
	ans, code, out := runSandboxVerb(t, state, "--json", "--sandbox", "strict", "--", okBat)
	if code != 0 || ans.Data["sandboxTier"] != "strict" || ans.Data["sandboxDenied"] != false || !strings.Contains(out, "BATCH_OK") {
		t.Fatalf("strict ok.bat: code %d, answer %+v, out %s", code, ans, out)
	}
	assertNoSandboxLeft(t, state, okBat)

	ans, code, out = runSandboxVerb(t, state, "--json", "--sandbox", "strict", "--", badBat)
	note := fmt.Sprint(ans.Data["sandboxNote"])
	if code != 1 || ans.Data["sandboxDenied"] != true || strings.Contains(out, "top-secret") ||
		!strings.Contains(note, "--sandbox-ro") || !strings.Contains(note, "--sandbox-rw") ||
		strings.Contains(note, "ReadOnlyPaths") || strings.Contains(note, "ReadWritePaths") {
		t.Fatalf("strict bad.bat: code %d, answer %+v, out %s", code, ans, out)
	}
	assertNoSandboxLeft(t, state, badBat)

	if pwsh, err := exec.LookPath("pwsh.exe"); err == nil {
		okPS1 := filepath.Join(dir, "ok.ps1")
		if err := os.WriteFile(okPS1, []byte("Write-Output 'PS1_OK'\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		ans, code, out = runSandboxVerb(t, state, "--json", "--sandbox", "strict", "--", pwsh, "-NoProfile", "-File", okPS1)
		if code != 0 || ans.Data["sandboxTier"] != "strict" || ans.Data["sandboxDenied"] != false || !strings.Contains(out, "PS1_OK") {
			t.Fatalf("strict ok.ps1: code %d, answer %+v, out %s", code, ans, out)
		}
		assertNoSandboxLeft(t, state, okPS1)
	}
}

func TestRunSandboxVerbVMLiveE2E(t *testing.T) {
	if os.Getenv("FILEDO_RUN_VM_E2E") != "1" {
		t.Skip("set FILEDO_RUN_VM_E2E=1 to run the live Windows Sandbox E2E test")
	}
	if err := sandbox.CheckVMAvailable(); err != nil {
		t.Fatalf("Windows Sandbox unavailable for live E2E: %v", err)
	}

	root := t.TempDir()
	roDir := filepath.Join(root, "ro")
	rwDir := filepath.Join(root, "rw")
	stateDir := filepath.Join(root, "state")
	for _, d := range []string{roDir, rwDir, stateDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(roDir, "input.txt"), []byte("hello-from-ro\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(roDir, "work.cmd")
	if err := os.WriteFile(script, []byte("@echo off\r\ntype \"%FILEDO_SANDBOX_RO%\\input.txt\"\r\necho vm-result>\"%FILEDO_SANDBOX_RW%\\out.txt\"\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	ans, code, out := runSandboxVerb(t, stateDir, "--json", "--sandbox", "vm", "--sandbox-ro", roDir, "--sandbox-rw", rwDir, "--", script)
	if code != 0 || ans.Data["status"] != "passed" || ans.Data["sandboxTier"] != "vm" || ans.Data["sandboxDenied"] != false {
		t.Fatalf("vm e2e: code %d, answer %+v, out %s", code, ans, out)
	}
	logPath, _ := ans.Data["logPath"].(string)
	logBytes, err := os.ReadFile(logPath)
	if err != nil || !strings.Contains(string(logBytes), "hello-from-ro") {
		t.Fatalf("vm e2e log %q: %q, err=%v", logPath, string(logBytes), err)
	}
	outBytes, err := os.ReadFile(filepath.Join(rwDir, "out.txt"))
	if err != nil || !strings.Contains(string(outBytes), "vm-result") {
		t.Fatalf("vm e2e collected out.txt: %q, err=%v", string(outBytes), err)
	}
	assertNoSandboxLeft(t, stateDir)

	wsbPath, err := sandbox.ResolveWSBPath()
	if err != nil {
		t.Fatalf("ResolveWSBPath: %v", err)
	}
	raw, err := exec.Command(wsbPath, "list", "--raw").Output()
	if err != nil {
		t.Fatalf("wsb list --raw: %v", err)
	}
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}))
	if len(trimmed) == 0 {
		return
	}
	if trimmed[0] == '{' {
		var payload struct {
			WindowsSandboxEnvironments []json.RawMessage `json:"WindowsSandboxEnvironments"`
		}
		if err := json.Unmarshal(trimmed, &payload); err != nil {
			t.Fatalf("parse wsb list JSON: %v (%q)", err, string(trimmed))
		}
		if len(payload.WindowsSandboxEnvironments) != 0 {
			t.Fatalf("leftover Windows Sandbox VMs: %s", string(trimmed))
		}
		return
	}
	if trimmed[0] == '[' {
		var items []json.RawMessage
		if err := json.Unmarshal(trimmed, &items); err != nil {
			t.Fatalf("parse wsb list array: %v (%q)", err, string(trimmed))
		}
		if len(items) != 0 {
			t.Fatalf("leftover Windows Sandbox VMs: %s", string(trimmed))
		}
	}
}
