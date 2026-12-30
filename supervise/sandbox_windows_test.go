//go:build windows

package supervise

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"filedo/sandbox"
	"filedo/statedir"
)

func runSandboxTestHelper(mode string) bool {
	switch mode {
	case "sandbox-write":
		if len(os.Args) < 2 {
			fmt.Fprintln(os.Stderr, "sandbox-write requires path")
			os.Exit(2)
		}
		if err := os.WriteFile(os.Args[1], []byte("sandbox-ok"), 0o600); err != nil {
			fmt.Fprintf(os.Stderr, "write failed: %v\n", err)
			if errors.Is(err, fs.ErrPermission) || errors.Is(err, windows.ERROR_ACCESS_DENIED) {
				os.Exit(42)
			}
			os.Exit(41)
		}
		fmt.Println("WRITTEN")
		return true

	case "sandbox-read":
		if len(os.Args) < 2 {
			fmt.Fprintln(os.Stderr, "sandbox-read requires path")
			os.Exit(2)
		}
		data, err := os.ReadFile(os.Args[1])
		if err != nil {
			fmt.Fprintf(os.Stderr, "read failed: %v\n", err)
			if errors.Is(err, fs.ErrPermission) || errors.Is(err, windows.ERROR_ACCESS_DENIED) {
				os.Exit(42)
			}
			os.Exit(41)
		}
		fmt.Print(string(data))
		return true

	case "sandbox-alloc":
		if len(os.Args) < 2 {
			fmt.Fprintln(os.Stderr, "sandbox-alloc requires mib")
			os.Exit(2)
		}
		mib, err := strconv.Atoi(os.Args[1])
		if err != nil || mib <= 0 {
			fmt.Fprintln(os.Stderr, "invalid mib")
			os.Exit(2)
		}
		addrs := make([]uintptr, 0, mib)
		defer func() {
			for _, a := range addrs {
				_ = windows.VirtualFree(a, 0, windows.MEM_RELEASE)
			}
		}()
		rtlFillMemory := windows.NewLazySystemDLL("kernel32.dll").NewProc("RtlFillMemory")
		for i := 0; i < mib; i++ {
			addr, verr := windows.VirtualAlloc(0, 1<<20, windows.MEM_COMMIT|windows.MEM_RESERVE, windows.PAGE_READWRITE)
			if verr != nil {
				fmt.Fprintf(os.Stderr, "MEM_CAP_HIT err=%v\n", verr)
				os.Exit(45)
			}
			_, _, _ = rtlFillMemory.Call(addr, 1<<20, uintptr(byte(i+1)))
			addrs = append(addrs, addr)
		}
		fmt.Println("ALLOC_DONE")
		return true

	case "sandbox-connect":
		if len(os.Args) < 2 {
			fmt.Fprintln(os.Stderr, "sandbox-connect requires address")
			os.Exit(2)
		}
		conn, err := net.DialTimeout("tcp", os.Args[1], 300*time.Millisecond)
		if err != nil {
			fmt.Fprintf(os.Stderr, "dial tcp %s: %v\n", os.Args[1], err)
			if errors.Is(err, windows.WSAEACCES) {
				os.Exit(47)
			}
			os.Exit(46)
		}
		_ = conn.Close()
		fmt.Println("CONNECTED")
		return true

	case "sandbox-hang-tree":
		startGrandchild()
		_ = os.Stdout.Sync()
		time.Sleep(30 * time.Second)
		return true

	default:
		return false
	}
}

func labelWritableTempDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	me, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatalf("GetTokenUser: %v", err)
	}
	if err := sandbox.GrantSIDMask(dir, me.User.Sid, windows.GENERIC_ALL, windows.SUB_CONTAINERS_AND_OBJECTS_INHERIT); err != nil {
		t.Fatalf("GrantSIDMask owner full control on %s: %v", dir, err)
	}
	return dir
}

func normalizeDACL(sddl string) string {
	return strings.Replace(sddl, "D:AI(", "D:(", 1)
}

func assertNoSandboxTempDirs(t *testing.T) {
	t.Helper()
	jdir, err := sandbox.JournalDir()
	if err != nil {
		t.Fatalf("JournalDir: %v", err)
	}
	entries, err := os.ReadDir(jdir)
	if err != nil {
		t.Fatalf("ReadDir(%s): %v", jdir, err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "tmp-") {
			t.Errorf("leftover sandbox temp dir: %s", filepath.Join(jdir, e.Name()))
		}
	}
}

func TestRunSandboxNoneUnchanged(t *testing.T) {
	for _, tc := range []struct {
		name string
		sb   sandbox.Config
	}{
		{name: "zero", sb: sandbox.Config{}},
		{name: "explicit-none", sb: sandbox.Config{Tier: sandbox.TierNone}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			target := filepath.Join(t.TempDir(), "out.txt")
			cfg := helper(t, "sandbox-write")
			cfg.Args = []string{target}
			cfg.Sandbox = tc.sb
			res, err := Run(context.Background(), cfg)
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if res.Status != StatusPassed || res.ExitCode != 0 {
				t.Fatalf("res = %+v", res)
			}
			if res.SandboxTier != "" || res.SandboxDenied || res.SandboxNote != "" {
				t.Fatalf("unexpected sandbox result fields: %+v", res)
			}
			data, err := os.ReadFile(target)
			if err != nil || string(data) != "sandbox-ok" {
				t.Fatalf("target = (%q, %v)", string(data), err)
			}
			rawRes, err := json.Marshal(res)
			if err != nil {
				t.Fatal(err)
			}
			for _, k := range []string{`"sandboxTier"`, `"sandboxDenied"`, `"sandboxNote"`} {
				if strings.Contains(string(rawRes), k) {
					t.Errorf("result JSON unexpectedly contains %s: %s", k, rawRes)
				}
			}
			rawCfg, err := json.Marshal(cfg)
			if err != nil {
				t.Fatal(err)
			}
			if tc.name == "zero" && strings.Contains(string(rawCfg), `"sandbox"`) {
				t.Errorf("config JSON unexpectedly contains sandbox: %s", rawCfg)
			}
		})
	}

	// KeepDescendants continues to work with explicit TierNone.
	cfg := helper(t, "leave")
	cfg.KeepDescendants = true
	cfg.Sandbox = sandbox.Config{Tier: sandbox.TierNone}
	res, err := Run(context.Background(), cfg)
	if err != nil || res.Status != StatusPassed {
		t.Fatalf("KeepDescendants with TierNone: %+v, %v", res, err)
	}
	for _, line := range res.Tail {
		fields := strings.Fields(line)
		if len(fields) == 2 && fields[0] == "grandchild" {
			if pid, perr := strconv.Atoi(fields[1]); perr == nil {
				if p, ferr := os.FindProcess(pid); ferr == nil {
					_ = p.Kill()
				}
			}
		}
	}
}

func TestRunSandboxPreLaunchRefusal(t *testing.T) {
	t.Run("vm-unavailable", func(t *testing.T) {
		t.Setenv(sandbox.EnvVMDisable, "1")
		marker := filepath.Join(t.TempDir(), "must-not-exist.txt")
		cfg := helper(t, "sandbox-write")
		cfg.Args = []string{marker}
		cfg.Sandbox = sandbox.Config{Tier: sandbox.TierVM}
		const sentinel = "keep-existing-log\n"
		if err := os.WriteFile(cfg.LogPath, []byte(sentinel), 0o600); err != nil {
			t.Fatal(err)
		}

		res, err := Run(context.Background(), cfg)
		if !errors.Is(err, ErrDidNotStart) || !errors.Is(err, ErrSandboxUnavailable) || !errors.Is(err, sandbox.ErrTierUnavailable) {
			t.Fatalf("err = %v, want wrapped ErrDidNotStart + ErrSandboxUnavailable", err)
		}
		if res.Status != StatusDidNotStart || res.SandboxTier != "vm" || !res.SandboxDenied || !strings.Contains(strings.ToLower(res.SandboxNote), "vm") {
			t.Fatalf("res = %+v", res)
		}
		if exists(marker) {
			t.Fatalf("vm refusal executed on host and created %s", marker)
		}
		if got, rerr := os.ReadFile(cfg.LogPath); rerr != nil || string(got) != sentinel {
			t.Fatalf("vm refusal modified pre-existing log: %q, %v", got, rerr)
		}
	})

	for _, tier := range []sandbox.Tier{sandbox.TierLight, sandbox.TierStrict, sandbox.TierVM} {
		t.Run("keep-descendants-"+string(tier), func(t *testing.T) {
			marker := filepath.Join(t.TempDir(), "must-not-exist.txt")
			cfg := helper(t, "sandbox-write")
			cfg.Args = []string{marker}
			cfg.KeepDescendants = true
			cfg.Sandbox = sandbox.Config{Tier: tier}

			res, err := Run(context.Background(), cfg)
			if !errors.Is(err, ErrDidNotStart) || !errors.Is(err, sandbox.ErrInvalidConfig) {
				t.Fatalf("tier %s err = %v, want ErrDidNotStart + ErrInvalidConfig", tier, err)
			}
			if res.Status != StatusDidNotStart || !res.SandboxDenied || res.SandboxTier != string(tier) {
				t.Fatalf("tier %s res = %+v", tier, res)
			}
			if exists(marker) {
				t.Fatalf("KeepDescendants refusal executed on host for %s", tier)
			}
		})
	}

	t.Run("invalid-configs", func(t *testing.T) {
		for _, sb := range []sandbox.Config{
			{Tier: sandbox.TierLight, AllowNetwork: true},
			{Tier: sandbox.Tier("bogus")},
		} {
			cfg := helper(t, "live")
			cfg.Sandbox = sb
			res, err := Run(context.Background(), cfg)
			if !errors.Is(err, ErrDidNotStart) || !errors.Is(err, sandbox.ErrInvalidConfig) {
				t.Fatalf("sb=%+v err=%v", sb, err)
			}
			if res.Status != StatusDidNotStart || !res.SandboxDenied {
				t.Fatalf("sb=%+v res=%+v", sb, res)
			}
		}
	})
}

func TestRunSandboxLightWriteBlockAndMemoryCap(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())

	// 1. Write to ungranted Medium-IL file is blocked with readable denial hint.
	blocked := filepath.Join(t.TempDir(), "protected.txt")
	if err := os.WriteFile(blocked, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := helper(t, "sandbox-write")
	cfg.Args = []string{blocked}
	cfg.Sandbox = sandbox.Config{Tier: sandbox.TierLight}
	res, err := Run(context.Background(), cfg)
	if err != nil {
		t.Fatalf("light blocked write err = %v", err)
	}
	if res.Status != StatusFailed || res.SandboxTier != "light" || !res.SandboxDenied {
		t.Fatalf("light blocked write res = %+v", res)
	}
	lowerNote := strings.ToLower(res.SandboxNote)
	if !strings.Contains(lowerNote, "light") || !strings.Contains(lowerNote, "access") {
		t.Fatalf("unexpected light access denial note: %q", res.SandboxNote)
	}
	if got, rerr := os.ReadFile(blocked); rerr != nil || string(got) != "keep" {
		t.Fatalf("protected file changed: %q, %v", got, rerr)
	}

	// 2. Write to explicitly granted ReadWritePaths succeeds and label reverts.
	rwDir := labelWritableTempDir(t)
	beforeLabel, err := sandbox.ReadExplicitLabelSDDL(rwDir)
	if err != nil {
		t.Fatalf("ReadExplicitLabelSDDL before: %v", err)
	}
	allowed := filepath.Join(rwDir, "allowed.txt")
	cfg = helper(t, "sandbox-write")
	cfg.Args = []string{allowed}
	cfg.Sandbox = sandbox.Config{Tier: sandbox.TierLight, ReadWritePaths: []string{rwDir}}
	res, err = Run(context.Background(), cfg)
	if err != nil || res.Status != StatusPassed || res.SandboxTier != "light" || res.SandboxDenied {
		t.Fatalf("light allowed write: res=%+v err=%v", res, err)
	}
	if got, rerr := os.ReadFile(allowed); rerr != nil || string(got) != "sandbox-ok" {
		t.Fatalf("allowed file = %q, %v", got, rerr)
	}
	afterLabel, err := sandbox.ReadExplicitLabelSDDL(rwDir)
	if err != nil || afterLabel != beforeLabel {
		t.Fatalf("label not reverted: before=%q after=%q err=%v", beforeLabel, afterLabel, err)
	}
	if js, jerr := sandbox.ListJournals(); jerr != nil || len(js) != 0 {
		t.Fatalf("journals left after light run: %v, %v", js, jerr)
	}

	// 3. Memory cap stops process with readable memory-limit SandboxNote.
	cfg = helper(t, "sandbox-alloc")
	cfg.Args = []string{"256"}
	cfg.Sandbox = sandbox.Config{Tier: sandbox.TierLight, MaxMemoryBytes: 64 << 20}
	res, err = Run(context.Background(), cfg)
	if err != nil {
		t.Fatalf("light memory cap err = %v", err)
	}
	if res.Status != StatusFailed || res.SandboxTier != "light" || !res.SandboxDenied {
		t.Fatalf("light memory cap res = %+v", res)
	}
	lowerNote = strings.ToLower(res.SandboxNote)
	if !strings.Contains(lowerNote, "light") || !strings.Contains(lowerNote, "memory") {
		t.Fatalf("unexpected light memory denial note: %q", res.SandboxNote)
	}
}

func TestRunSandboxStrictWorkspaceSecretNetworkAndCancel(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())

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
	beforeDACL, err := sandbox.DACLSDDL(work)
	if err != nil {
		t.Fatalf("DACLSDDL before: %v", err)
	}

	// 1. Write inside granted workspace succeeds and cleans up ACLs/journals.
	made := filepath.Join(work, "made.txt")
	cfg := helper(t, "sandbox-write")
	cfg.Args = []string{made}
	cfg.Sandbox = sandbox.Config{Tier: sandbox.TierStrict, ReadWritePaths: []string{work}}
	res, err := Run(context.Background(), cfg)
	if err != nil || res.Status != StatusPassed || res.SandboxTier != "strict" || res.SandboxDenied {
		t.Fatalf("strict workspace write: res=%+v err=%v", res, err)
	}
	if got, rerr := os.ReadFile(made); rerr != nil || string(got) != "sandbox-ok" {
		t.Fatalf("made file = %q, %v", got, rerr)
	}
	afterDACL, err := sandbox.DACLSDDL(work)
	if err != nil || normalizeDACL(afterDACL) != normalizeDACL(beforeDACL) || strings.Contains(afterDACL, "S-1-15-2-") {
		t.Fatalf("work DACL leaked after strict write: before=%q after=%q err=%v", beforeDACL, afterDACL, err)
	}

	// 2. Sibling secret folder read is denied with readable strict access note.
	cfg = helper(t, "sandbox-read")
	cfg.Args = []string{seed}
	cfg.Sandbox = sandbox.Config{Tier: sandbox.TierStrict, ReadWritePaths: []string{work}}
	res, err = Run(context.Background(), cfg)
	if err != nil || res.Status != StatusFailed || res.SandboxTier != "strict" || !res.SandboxDenied {
		t.Fatalf("strict sibling read: res=%+v err=%v", res, err)
	}
	lowerNote := strings.ToLower(res.SandboxNote)
	if !strings.Contains(lowerNote, "strict") || !strings.Contains(lowerNote, "access") {
		t.Fatalf("unexpected strict access denial note: %q", res.SandboxNote)
	}

	// 3. Outbound network off is blocked and blames network disabled.
	cfg = helper(t, "sandbox-connect")
	cfg.Args = []string{"192.0.2.1:9"}
	cfg.Sandbox = sandbox.Config{Tier: sandbox.TierStrict, AllowNetwork: false}
	res, err = Run(context.Background(), cfg)
	if err != nil || res.Status != StatusFailed || res.SandboxTier != "strict" || !res.SandboxDenied {
		t.Fatalf("strict outbound net-off: res=%+v err=%v", res, err)
	}
	lowerNote = strings.ToLower(res.SandboxNote)
	if !strings.Contains(lowerNote, "strict") || !strings.Contains(lowerNote, "network") {
		t.Fatalf("unexpected strict network denial note: %q", res.SandboxNote)
	}

	// 4. Loopback failure never blames AllowNetwork (inherited from FILEDO-1973).
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, aerr := ln.Accept()
			if aerr != nil {
				return
			}
			_ = c.Close()
		}
	}()
	for _, allow := range []bool{false, true} {
		cfg = helper(t, "sandbox-connect")
		cfg.Args = []string{ln.Addr().String()}
		cfg.Sandbox = sandbox.Config{Tier: sandbox.TierStrict, AllowNetwork: allow}
		res, err = Run(context.Background(), cfg)
		if err != nil || res.Status != StatusFailed || res.SandboxTier != "strict" || !res.SandboxDenied {
			t.Fatalf("strict loopback (allow=%v): res=%+v err=%v", allow, res, err)
		}
		note := strings.ToLower(res.SandboxNote)
		if !strings.Contains(note, "loopback") && !strings.Contains(note, "same computer") {
			t.Fatalf("loopback note (allow=%v) missing loopback/same-computer explanation: %q", allow, res.SandboxNote)
		}
		if strings.Contains(note, "allownetwork") || strings.Contains(note, "network is disabled") {
			t.Fatalf("loopback note (allow=%v) must not blame network switch: %q", allow, res.SandboxNote)
		}
	}

	// 5. Mid-run cancel kills process tree and leaves zero ACLs, journals, or temp dirs.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cfg = helper(t, "sandbox-hang-tree")
	cfg.Sandbox = sandbox.Config{Tier: sandbox.TierStrict, ReadWritePaths: []string{work}}
	done := make(chan struct{})
	var cancelRes Result
	var cancelErr error
	go func() {
		defer close(done)
		cancelRes, cancelErr = Run(ctx, cfg)
	}()

	waitDeadline := time.Now().Add(4 * time.Second)
	for {
		if data, _ := os.ReadFile(cfg.LogPath); strings.Contains(string(data), "grandchild ") {
			break
		}
		if time.Now().After(waitDeadline) {
			cancel()
			<-done
			t.Fatalf("sandbox-hang-tree did not announce grandchild: res=%+v err=%v", cancelRes, cancelErr)
		}
		time.Sleep(15 * time.Millisecond)
	}
	cancel()
	<-done
	if cancelErr != nil || cancelRes.Status != StatusCancelled || !cancelRes.KilledDescendants || cancelRes.SandboxTier != "strict" {
		t.Fatalf("strict cancel: res=%+v err=%v", cancelRes, cancelErr)
	}
	assertGone(t, cancelRes.Tail)
	afterDACL, err = sandbox.DACLSDDL(work)
	if err != nil || normalizeDACL(afterDACL) != normalizeDACL(beforeDACL) || strings.Contains(afterDACL, "S-1-15-2-") {
		t.Fatalf("work DACL leaked after strict cancel: before=%q after=%q err=%v", beforeDACL, afterDACL, err)
	}
	if js, jerr := sandbox.ListJournals(); jerr != nil || len(js) != 0 {
		t.Fatalf("journals left after strict cancel: %v, %v", js, jerr)
	}
	assertNoSandboxTempDirs(t)
}

func TestDetachedSandboxPersistenceAndCancelCleanup(t *testing.T) {
	testStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// 1. VM tier fails closed pre-launch and creates no run record.
	t.Setenv(sandbox.EnvVMDisable, "1")
	t.Setenv(helperEnv, "sandbox-write")
	if _, err := StartDetached(Config{Program: os.Args[0], Sandbox: sandbox.Config{Tier: sandbox.TierVM}}); !errors.Is(err, ErrDidNotStart) || !errors.Is(err, ErrSandboxUnavailable) {
		t.Fatalf("StartDetached vm err = %v", err)
	}
	if recs, err := ListRuns(); err != nil || len(recs) != 0 {
		t.Fatalf("ListRuns after vm refusal = (%+v, %v)", recs, err)
	}

	// 2. Strict detached run persists Sandbox config and cleans up on completion.
	work := t.TempDir()
	beforeDACL, err := sandbox.DACLSDDL(work)
	if err != nil {
		t.Fatalf("DACLSDDL before: %v", err)
	}
	outFile := filepath.Join(work, "detached.txt")
	t.Setenv(helperEnv, "sandbox-write")
	started, err := StartDetached(Config{
		Program: os.Args[0],
		Args:    []string{outFile},
		Sandbox: sandbox.Config{Tier: sandbox.TierStrict, ReadWritePaths: []string{work}},
	})
	if err != nil {
		t.Fatalf("StartDetached strict: %v", err)
	}
	reloaded, err := LoadRun(started.ID)
	if err != nil {
		t.Fatalf("LoadRun: %v", err)
	}
	if reloaded.Config.Sandbox.Tier != sandbox.TierStrict || len(reloaded.Config.Sandbox.ReadWritePaths) != 1 {
		t.Fatalf("persisted sandbox config missing: %+v", reloaded.Config.Sandbox)
	}
	if reloaded.Config.Dir != "" {
		t.Fatalf("expected empty Dir for detached strict run, got %q", reloaded.Config.Dir)
	}
	waited, err := WaitRun(ctx, started.ID)
	if err != nil || waited.Status != StatusPassed || waited.Result == nil || waited.Result.SandboxTier != "strict" {
		t.Fatalf("WaitRun strict: %+v, result %+v, %v", waited, waited.Result, err)
	}
	if got, rerr := os.ReadFile(outFile); rerr != nil || string(got) != "sandbox-ok" {
		t.Fatalf("detached output file = %q, %v", got, rerr)
	}
	afterDACL, err := sandbox.DACLSDDL(work)
	if err != nil || normalizeDACL(afterDACL) != normalizeDACL(beforeDACL) || strings.Contains(afterDACL, "S-1-15-2-") {
		t.Fatalf("work DACL leaked after detached strict run: before=%q after=%q err=%v", beforeDACL, afterDACL, err)
	}
	if js, jerr := sandbox.ListJournals(); jerr != nil || len(js) != 0 {
		t.Fatalf("journals left after detached strict run: %v, %v", js, jerr)
	}

	// 3. Detached strict run cancelled mid-way leaves zero processes, ACLs, journals, or temp dirs.
	t.Setenv(helperEnv, "sandbox-hang-tree")
	hung, err := StartDetached(Config{
		Program: os.Args[0],
		Sandbox: sandbox.Config{Tier: sandbox.TierStrict, ReadWritePaths: []string{work}},
	})
	if err != nil {
		t.Fatalf("StartDetached strict hang: %v", err)
	}
	for {
		if data, _ := os.ReadFile(hung.Config.LogPath); strings.Contains(string(data), "grandchild ") {
			break
		}
		if ctx.Err() != nil {
			t.Fatal("detached sandbox-hang-tree printed no grandchild")
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancelled, err := CancelRun(ctx, hung.ID)
	if err != nil || cancelled.Status != StatusCancelled || cancelled.Result == nil || !cancelled.Result.KilledDescendants || cancelled.Result.SandboxTier != "strict" {
		t.Fatalf("CancelRun strict: %+v, %v", cancelled, err)
	}
	assertGone(t, cancelled.Result.Tail)
	afterDACL, err = sandbox.DACLSDDL(work)
	if err != nil || normalizeDACL(afterDACL) != normalizeDACL(beforeDACL) || strings.Contains(afterDACL, "S-1-15-2-") {
		t.Fatalf("work DACL leaked after detached cancel: before=%q after=%q err=%v", beforeDACL, afterDACL, err)
	}
	if js, jerr := sandbox.ListJournals(); jerr != nil || len(js) != 0 {
		t.Fatalf("journals left after detached cancel: %v, %v", js, jerr)
	}
	assertNoSandboxTempDirs(t)
}

func TestAnnotateSandboxOutcomeUnit(t *testing.T) {
	t.Run("non-sandbox-error-not-marked-denied", func(t *testing.T) {
		res := Result{Status: StatusFailed, ExitCode: 1, Tail: []string{"syntax error near token"}}
		annotateSandboxOutcome(&res, sandbox.Config{Tier: sandbox.TierStrict}, SandboxHintAPI)
		if res.SandboxTier != "strict" || res.SandboxDenied || res.SandboxNote != "" {
			t.Fatalf("unexpected denial annotation: %+v", res)
		}
	})

	t.Run("denied-message-wrapped-by-powershell", func(t *testing.T) {
		res := Result{Status: StatusFailed, ExitCode: 1, Tail: []string{"     | \"Access to the path", "\x1b[36;1m     | \x1b[31;1m'C:\\a\\protected.txt' is\x1b[0m", "\x1b[31;1m\x1b[36;1m     | \x1b[31;1mdenied.\"\x1b[0m"}}
		annotateSandboxOutcome(&res, sandbox.Config{Tier: sandbox.TierLight}, SandboxHintAPI)
		if !res.SandboxDenied || !strings.Contains(res.SandboxNote, "access was denied") {
			t.Fatalf("expected an access note: %+v", res)
		}
	})

	t.Run("peak-memory-near-cap", func(t *testing.T) {
		res := Result{Status: StatusFailed, ExitCode: 2, PeakMemoryBytes: 90 << 20}
		annotateSandboxOutcome(&res, sandbox.Config{Tier: sandbox.TierLight, MaxMemoryBytes: 100 << 20}, SandboxHintAPI)
		if !res.SandboxDenied || !strings.Contains(strings.ToLower(res.SandboxNote), "memory") || !strings.Contains(strings.ToLower(res.SandboxNote), "light") {
			t.Fatalf("expected near-cap memory note: %+v", res)
		}
	})

	t.Run("process-limit-quota", func(t *testing.T) {
		res := Result{Status: StatusFailed, ExitCode: 1, Tail: []string{"fork/exec: Not enough quota is available to process this command."}}
		annotateSandboxOutcome(&res, sandbox.Config{Tier: sandbox.TierLight, MaxProcesses: 2}, SandboxHintAPI)
		if !res.SandboxDenied || !strings.Contains(strings.ToLower(res.SandboxNote), "process") || !strings.Contains(strings.ToLower(res.SandboxNote), "light") {
			t.Fatalf("expected process-limit note: %+v", res)
		}
	})

	t.Run("loopback-never-blames-network-switch", func(t *testing.T) {
		for _, style := range []SandboxHintStyle{SandboxHintAPI, SandboxHintCLI, SandboxHintMCPScript} {
			res := Result{Status: StatusFailed, ExitCode: 46, Tail: []string{"dial tcp 127.0.0.1:8080: i/o timeout"}}
			annotateSandboxOutcome(&res, sandbox.Config{Tier: sandbox.TierStrict, AllowNetwork: false}, style)
			note := strings.ToLower(res.SandboxNote)
			if !res.SandboxDenied || !strings.Contains(note, "loopback") ||
				strings.Contains(note, "allownetwork") || strings.Contains(note, "--sandbox-net") ||
				strings.Contains(note, "sandboxnet") || strings.Contains(note, "network is disabled") {
				t.Fatalf("style=%q unexpected loopback note: %+v", style, res)
			}
		}
	})

	t.Run("vm-non-sandbox-error-not-marked-denied", func(t *testing.T) {
		res := Result{Status: StatusFailed, ExitCode: 1, Tail: []string{"syntax error near token"}}
		annotateSandboxOutcome(&res, sandbox.Config{Tier: sandbox.TierVM}, SandboxHintAPI)
		if res.SandboxTier != "vm" || res.SandboxDenied || res.SandboxNote != "" {
			t.Fatalf("unexpected vm denial annotation: %+v", res)
		}
	})

	t.Run("vm-loopback-never-blames-network-switch", func(t *testing.T) {
		for _, style := range []SandboxHintStyle{SandboxHintAPI, SandboxHintCLI, SandboxHintMCPScript} {
			res := Result{Status: StatusFailed, ExitCode: 1, Tail: []string{"dial tcp 127.0.0.1:8080: connection refused"}}
			annotateSandboxOutcome(&res, sandbox.Config{Tier: sandbox.TierVM, AllowNetwork: false}, style)
			note := strings.ToLower(res.SandboxNote)
			if !res.SandboxDenied || !strings.Contains(note, "sandbox (vm)") || !strings.Contains(note, "loopback") ||
				strings.Contains(note, "allownetwork") || strings.Contains(note, "--sandbox-net") ||
				strings.Contains(note, "sandboxnet") || strings.Contains(note, "networking is disabled") {
				t.Fatalf("style=%q unexpected vm loopback note: %+v", style, res)
			}
		}
	})

	t.Run("vm-memory-cap-2gib", func(t *testing.T) {
		res := Result{Status: StatusFailed, ExitCode: 1, Tail: []string{"out of memory"}}
		annotateSandboxOutcome(&res, sandbox.Config{Tier: sandbox.TierVM, MaxMemoryBytes: 2 << 30}, SandboxHintAPI)
		if !res.SandboxDenied || !strings.Contains(res.SandboxNote, "sandbox (vm)") || !strings.Contains(res.SandboxNote, "2 GiB") {
			t.Fatalf("unexpected vm memory note: %+v", res)
		}
	})

	t.Run("hint-names-match-caller-style", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			style  SandboxHintStyle
			cfg    sandbox.Config
			tail   string
			want   []string
			forbid []string
		}{
			{
				name:   "api-vm-access",
				style:  SandboxHintAPI,
				cfg:    sandbox.Config{Tier: sandbox.TierVM},
				tail:   "access is denied",
				want:   []string{"sandbox (vm)", "ReadOnlyPaths", "ReadWritePaths"},
				forbid: []string{"--sandbox-ro", "--sandbox-rw", "SandboxReadOnly", "SandboxReadWrite"},
			},
			{
				name:   "cli-vm-access",
				style:  SandboxHintCLI,
				cfg:    sandbox.Config{Tier: sandbox.TierVM},
				tail:   "write protected",
				want:   []string{"sandbox (vm)", "--sandbox-ro", "--sandbox-rw"},
				forbid: []string{"ReadOnlyPaths", "ReadWritePaths", "SandboxReadOnly", "SandboxReadWrite"},
			},
			{
				name:   "mcp-vm-access",
				style:  SandboxHintMCPScript,
				cfg:    sandbox.Config{Tier: sandbox.TierVM},
				tail:   "read-only file system",
				want:   []string{"sandbox (vm)", "SandboxReadOnly", "SandboxReadWrite"},
				forbid: []string{"ReadOnlyPaths", "ReadWritePaths", "--sandbox-ro", "--sandbox-rw"},
			},
			{
				name:   "api-vm-net-off",
				style:  SandboxHintAPI,
				cfg:    sandbox.Config{Tier: sandbox.TierVM, AllowNetwork: false},
				tail:   "getaddrinfo: no such host",
				want:   []string{"sandbox (vm)", "AllowNetwork"},
				forbid: []string{"--sandbox-net", "SandboxNet"},
			},
			{
				name:   "cli-vm-net-off",
				style:  SandboxHintCLI,
				cfg:    sandbox.Config{Tier: sandbox.TierVM, AllowNetwork: false},
				tail:   "dial tcp example.com:443: host is unreachable",
				want:   []string{"sandbox (vm)", "--sandbox-net"},
				forbid: []string{"AllowNetwork", "SandboxNet"},
			},
			{
				name:   "mcp-vm-net-off",
				style:  SandboxHintMCPScript,
				cfg:    sandbox.Config{Tier: sandbox.TierVM, AllowNetwork: false},
				tail:   "unable to resolve host",
				want:   []string{"sandbox (vm)", "SandboxNet"},
				forbid: []string{"AllowNetwork", "--sandbox-net"},
			},
			{
				name:   "api-light-access",
				style:  SandboxHintAPI,
				cfg:    sandbox.Config{Tier: sandbox.TierLight},
				tail:   "access is denied",
				want:   []string{"ReadWritePaths"},
				forbid: []string{"--sandbox-rw", "SandboxReadWrite"},
			},
			{
				name:   "cli-light-access",
				style:  SandboxHintCLI,
				cfg:    sandbox.Config{Tier: sandbox.TierLight},
				tail:   "access is denied",
				want:   []string{"--sandbox-rw"},
				forbid: []string{"ReadWritePaths", "SandboxReadWrite"},
			},
			{
				name:   "mcp-light-access",
				style:  SandboxHintMCPScript,
				cfg:    sandbox.Config{Tier: sandbox.TierLight},
				tail:   "access is denied",
				want:   []string{"SandboxReadWrite"},
				forbid: []string{"ReadWritePaths", "--sandbox-rw"},
			},
			{
				name:   "api-strict-access",
				style:  SandboxHintAPI,
				cfg:    sandbox.Config{Tier: sandbox.TierStrict},
				tail:   "access is denied",
				want:   []string{"ReadOnlyPaths", "ReadWritePaths"},
				forbid: []string{"--sandbox-ro", "--sandbox-rw", "SandboxReadOnly", "SandboxReadWrite"},
			},
			{
				name:   "cli-strict-access",
				style:  SandboxHintCLI,
				cfg:    sandbox.Config{Tier: sandbox.TierStrict},
				tail:   "access is denied",
				want:   []string{"--sandbox-ro", "--sandbox-rw"},
				forbid: []string{"ReadOnlyPaths", "ReadWritePaths", "SandboxReadOnly", "SandboxReadWrite"},
			},
			{
				name:   "mcp-strict-access",
				style:  SandboxHintMCPScript,
				cfg:    sandbox.Config{Tier: sandbox.TierStrict},
				tail:   "access is denied",
				want:   []string{"SandboxReadOnly", "SandboxReadWrite"},
				forbid: []string{"ReadOnlyPaths", "ReadWritePaths", "--sandbox-ro", "--sandbox-rw"},
			},
			{
				name:   "api-strict-net",
				style:  SandboxHintAPI,
				cfg:    sandbox.Config{Tier: sandbox.TierStrict, AllowNetwork: false},
				tail:   "dial tcp 192.0.2.1:9: wsaeacces",
				want:   []string{"AllowNetwork"},
				forbid: []string{"--sandbox-net", "SandboxNet"},
			},
			{
				name:   "cli-strict-net",
				style:  SandboxHintCLI,
				cfg:    sandbox.Config{Tier: sandbox.TierStrict, AllowNetwork: false},
				tail:   "dial tcp 192.0.2.1:9: wsaeacces",
				want:   []string{"--sandbox-net"},
				forbid: []string{"AllowNetwork", "SandboxNet"},
			},
			{
				name:   "mcp-strict-net",
				style:  SandboxHintMCPScript,
				cfg:    sandbox.Config{Tier: sandbox.TierStrict, AllowNetwork: false},
				tail:   "dial tcp 192.0.2.1:9: wsaeacces",
				want:   []string{"SandboxNet"},
				forbid: []string{"AllowNetwork", "--sandbox-net"},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				res := Result{Status: StatusFailed, ExitCode: 1, Tail: []string{tc.tail}}
				annotateSandboxOutcome(&res, tc.cfg, tc.style)
				if !res.SandboxDenied {
					t.Fatalf("expected SandboxDenied=true: %+v", res)
				}
				for _, w := range tc.want {
					if !strings.Contains(res.SandboxNote, w) {
						t.Errorf("note %q missing %q", res.SandboxNote, w)
					}
				}
				for _, f := range tc.forbid {
					if strings.Contains(res.SandboxNote, f) {
						t.Errorf("note %q must not contain %q", res.SandboxNote, f)
					}
				}
			})
		}
	})
}

func TestSandboxLaunchProgramAndStartedFileGrant(t *testing.T) {
	dir := t.TempDir()
	bat := filepath.Join(dir, "run.bat")
	cmdScript := filepath.Join(dir, "run.cmd")
	ps1 := filepath.Join(dir, "run.ps1")
	for _, p := range []string{bat, cmdScript, ps1} {
		if err := os.WriteFile(p, []byte("echo ok\r\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// Relative .bat resolved against dir becomes absolute cmd.exe /c call <absBat> with startedFile=<absBat>.
	prog, args, started := sandboxLaunchProgram(`.\run.bat`, []string{"arg1"}, dir)
	if !strings.EqualFold(filepath.Base(prog), "cmd.exe") || len(args) != 4 || args[0] != "/c" || args[1] != "call" || !strings.EqualFold(args[2], bat) || args[3] != "arg1" || !strings.EqualFold(started, bat) {
		t.Fatalf("bat launch = (%q, %v, %q)", prog, args, started)
	}
	// .cmd resolves the same way.
	prog, args, started = sandboxLaunchProgram(cmdScript, nil, "")
	if !strings.EqualFold(filepath.Base(prog), "cmd.exe") || len(args) != 3 || args[0] != "/c" || args[1] != "call" || !strings.EqualFold(args[2], cmdScript) || !strings.EqualFold(started, cmdScript) {
		t.Fatalf("cmd launch = (%q, %v, %q)", prog, args, started)
	}
	// pwsh -NoProfile -File <rel.ps1> grants the script and resolves it when dir is empty.
	prog, args, started = sandboxLaunchProgram("pwsh.exe", []string{"-NoProfile", "-File", ps1, "-Arg", "v"}, "")
	if prog != "pwsh.exe" || !strings.EqualFold(started, ps1) || len(args) != 5 {
		t.Fatalf("ps1 launch = (%q, %v, %q)", prog, args, started)
	}
	// pwsh -Command does not auto-grant anything.
	_, _, started = sandboxLaunchProgram("pwsh.exe", []string{"-NoProfile", "-Command", "Write-Host ok"}, "")
	if started != "" {
		t.Fatalf("pwsh -Command should not yield started file, got %q", started)
	}
	// pwsh -File after -WorkingDirectory skips the switch value properly.
	_, _, started = sandboxLaunchProgram("pwsh", []string{"-WorkingDirectory", dir, "-f", "run.ps1"}, dir)
	if !strings.EqualFold(started, ps1) {
		t.Fatalf("pwsh -WorkingDirectory -f = %q, want %q", started, ps1)
	}
	// withStrictStartedFileGrant adds once under strict, skips covered paths, and leaves light untouched.
	base := sandbox.Config{Tier: sandbox.TierStrict}
	got := withStrictStartedFileGrant(base, bat)
	if len(got.ReadOnlyPaths) != 1 || got.ReadOnlyPaths[0] != bat || len(base.ReadOnlyPaths) != 0 {
		t.Fatalf("strict grant = %+v (base mutated: %+v)", got, base)
	}
	coveredRO := sandbox.Config{Tier: sandbox.TierStrict, ReadOnlyPaths: []string{dir}}
	if out := withStrictStartedFileGrant(coveredRO, bat); len(out.ReadOnlyPaths) != 1 || out.ReadOnlyPaths[0] != dir {
		t.Fatalf("covered ro duplicated: %+v", out)
	}
	coveredRW := sandbox.Config{Tier: sandbox.TierStrict, ReadWritePaths: []string{dir}}
	if out := withStrictStartedFileGrant(coveredRW, bat); len(out.ReadOnlyPaths) != 0 {
		t.Fatalf("covered rw duplicated: %+v", out)
	}
	exact := sandbox.Config{Tier: sandbox.TierStrict, ReadOnlyPaths: []string{bat}}
	if out := withStrictStartedFileGrant(exact, bat); len(out.ReadOnlyPaths) != 1 {
		t.Fatalf("exact ro duplicated: %+v", out)
	}
	light := sandbox.Config{Tier: sandbox.TierLight}
	if out := withStrictStartedFileGrant(light, bat); len(out.ReadOnlyPaths) != 0 {
		t.Fatalf("light tier should not get auto grant: %+v", out)
	}
}

func TestRunSandboxStrictBatchFileStartsWithoutExtraGrant(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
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

	res, err := Run(context.Background(), Config{
		Program: okBat,
		LogPath: filepath.Join(t.TempDir(), "ok.log"),
		Sandbox: sandbox.Config{Tier: sandbox.TierStrict},
	})
	if err != nil || res.Status != StatusPassed || res.SandboxTier != "strict" || res.SandboxDenied {
		t.Fatalf("strict ok.bat: res=%+v err=%v", res, err)
	}
	if !strings.Contains(strings.Join(res.Tail, "\n"), "BATCH_OK") {
		t.Fatalf("strict ok.bat tail missing BATCH_OK: %v", res.Tail)
	}
	if sddl, derr := sandbox.DACLSDDL(okBat); derr != nil || strings.Contains(sddl, "S-1-15-2-") {
		t.Fatalf("ok.bat DACL leaked: %q, %v", sddl, derr)
	}

	res, err = Run(context.Background(), Config{
		Program:     badBat,
		LogPath:     filepath.Join(t.TempDir(), "bad.log"),
		Sandbox:     sandbox.Config{Tier: sandbox.TierStrict},
		SandboxHint: SandboxHintCLI,
	})
	if err != nil || res.Status != StatusFailed || !res.SandboxDenied {
		t.Fatalf("strict bad.bat: res=%+v err=%v", res, err)
	}
	if strings.Contains(strings.Join(res.Tail, "\n"), "top-secret") {
		t.Fatalf("strict bad.bat leaked secret: %v", res.Tail)
	}
	if !strings.Contains(res.SandboxNote, "--sandbox-ro") || !strings.Contains(res.SandboxNote, "--sandbox-rw") ||
		strings.Contains(res.SandboxNote, "ReadOnlyPaths") || strings.Contains(res.SandboxNote, "ReadWritePaths") {
		t.Fatalf("strict bad.bat unexpected note: %q", res.SandboxNote)
	}
	if sddl, derr := sandbox.DACLSDDL(badBat); derr != nil || strings.Contains(sddl, "S-1-15-2-") {
		t.Fatalf("bad.bat DACL leaked: %q, %v", sddl, derr)
	}
	if js, jerr := sandbox.ListJournals(); jerr != nil || len(js) != 0 {
		t.Fatalf("journals left: %v, %v", js, jerr)
	}
	assertNoSandboxTempDirs(t)
}
