//go:build windows

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filedo/fdsec"
	"filedo/vdisk"
)

func saveAndRestoreVdRunHooks(t *testing.T) {
	t.Helper()
	saved := vdRunHooks
	t.Cleanup(func() {
		vdRunHooks = saved
	})
}

func TestVDRun_ParseArgs(t *testing.T) {
	o, err := parseVdRunArgs([]string{"work.fdd", "ro", "verify", "as", "M:", "p:pw", "list {root}"})
	if err != nil {
		t.Fatalf("parseVdRunArgs inline failed: %v", err)
	}
	if o.container != "work.fdd" || !o.explicitRO || o.explicitRW || !o.verify || o.letter != "M:" {
		t.Fatalf("unexpected options: %+v", o)
	}
	if o.cred != (credArg{src: "p", val: "pw"}) {
		t.Fatalf("unexpected cred: %+v", o.cred)
	}
	if len(o.chain.inlineStepBuilders) != 1 || o.chain.inlineStepBuilders[0].rawLine != "list {root}" {
		t.Fatalf("unexpected inline builders: %+v", o.chain.inlineStepBuilders)
	}

	// Single unquoted command without quotes.
	oSingle, err := parseVdRunArgs([]string{"work.fdd", "--drive", "N:", "copy", `C:\in`, `{root}\in`})
	if err != nil {
		t.Fatalf("parseVdRunArgs single unquoted command failed: %v", err)
	}
	if oSingle.letter != "N:" || len(oSingle.chain.inlineStepBuilders) != 1 {
		t.Fatalf("expected 1 single-command builder, got %+v", oSingle.chain.inlineStepBuilders)
	}
	if got := strings.Join(oSingle.chain.inlineStepBuilders[0].args, "|"); got != `copy|C:\in|{root}\in` {
		t.Fatalf("unexpected single-command args: %s", got)
	}

	// Repeatable --step / --as / --require.
	oSteps, err := parseVdRunArgs([]string{
		"work.fdd", "--unmount-retry", "2s",
		"--step", `copy C:\in {root}\in`, "--as", "cp",
		"--step", `hash {root}\in\a.txt`, "--require", "done",
	})
	if err != nil {
		t.Fatalf("parseVdRunArgs --step failed: %v", err)
	}
	if oSteps.unmountRetry != 2*time.Second || len(oSteps.chain.inlineStepBuilders) != 2 {
		t.Fatalf("unexpected step builders: %+v", oSteps)
	}
	if oSteps.chain.inlineStepBuilders[0].name != "cp" || len(oSteps.chain.inlineStepBuilders[1].gateExprs) != 1 {
		t.Fatalf("unexpected directives: %+v", oSteps.chain.inlineStepBuilders)
	}

	// Stdin and --file modes.
	oStdin, err := parseVdRunArgs([]string{"work.fdd", "-"})
	if err != nil || oStdin.chain.inputMode != "stdin" {
		t.Fatalf("stdin mode: %+v, err=%v", oStdin.chain, err)
	}
	oFile, err := parseVdRunArgs([]string{"work.fdd", "--file", "steps.json"})
	if err != nil || oFile.chain.inputMode != "file" || oFile.chain.fromFile != "steps.json" {
		t.Fatalf("file mode: %+v, err=%v", oFile.chain, err)
	}

	// Invalid / conflicting forms.
	for _, bad := range [][]string{
		{},
		{"p:secret", "list {root}"},
		{"work.fdd"},
		{"work.fdd", "ro", "rw", "list {root}"},
		{"work.fdd", "verify", "--no-verify", "list {root}"},
		{"work.fdd", "as", "C:", "list {root}"},
		{"work.fdd", "--unknown-flag", "list {root}"},
		{"work.fdd", "-", "--file", "a.json"},
		{"work.fdd", "--as", "x", "--step", "list {root}"},
		{"work.fdd", "p:a", "k:b", "list {root}"},
	} {
		if _, err := parseVdRunArgs(bad); err == nil || vdExitClass(err) != vdisk.ExitUsage {
			t.Errorf("expected usage error for %v, got %v", bad, err)
		}
	}
}

func TestVDRun_TokenBinding(t *testing.T) {
	sess := vdRunSessionContext{
		ContainerPath: `D:\Vaults\work space.fdd`,
		ContainerID:   "D0B665D8-08F3-4BE1-A376-6977FC74A9E1",
		DriveLetter:   "M:",
		MountPath:     `M:\`,
	}
	step := chainStepSpec{
		Index: 2,
		Args: []string{
			`{root}\sub folder\a.txt`,
			`{root}`,
			`{vd.root}`,
			`{drive}`,
			`{vd.letter}`,
			`{vd.path}`,
			`{vd.id}`,
			`{{root}}`,
			`\\?\Volume{12345678-1234-1234-1234-1234567890ab}\`,
			`{prev.archive}`,
		},
	}
	completed := map[int]chainStepRecord{
		1: {
			Step: batchStepResult{
				Step:      1,
				Artifacts: map[string]string{"archive": `M:\out\spaced archive.zip`},
			},
			HistArtifacts: map[string]string{"archive": `M:\out\spaced archive.zip`},
		},
	}
	resolved, hidden, err := resolveVdRunStepArgs(step, sess, completed, map[string]int{})
	if err != nil {
		t.Fatalf("resolveVdRunStepArgs failed: %v", err)
	}
	if len(hidden) != 0 {
		t.Fatalf("unexpected hidden paths: %v", hidden)
	}
	want := []string{
		`M:\sub folder\a.txt`,
		`M:\`,
		`M:\`,
		`M:`,
		`M:`,
		`D:\Vaults\work space.fdd`,
		`D0B665D8-08F3-4BE1-A376-6977FC74A9E1`,
		`{root}`,
		`\\?\Volume{12345678-1234-1234-1234-1234567890ab}\`,
		`M:\out\spaced archive.zip`,
	}
	if len(resolved) != len(want) {
		t.Fatalf("len(resolved)=%d, want %d", len(resolved), len(want))
	}
	for i := range want {
		if resolved[i] != want[i] {
			t.Errorf("arg[%d] = %q, want %q", i, resolved[i], want[i])
		}
	}
}

func TestVDRun_AutoReadOnlyDetection(t *testing.T) {
	mountedBefore := vdisk.Info{Profile: vdisk.ProfilePlain, MountCount: 1}
	neverMounted := vdisk.Info{Profile: vdisk.ProfilePlain, MountCount: 0}
	sealed := vdisk.Info{Profile: vdisk.ProfileSealed, MountCount: 1}

	parseLoaded := func(t *testing.T, args ...string) vdRunOptions {
		t.Helper()
		o, err := parseVdRunArgs(args)
		if err != nil {
			t.Fatalf("parse %v: %v", args, err)
		}
		if err := loadChainSteps(&o.chain); err != nil {
			t.Fatalf("load %v: %v", args, err)
		}
		return o
	}

	// Read-only steps select ro=true on previously mounted container.
	roOpts := parseLoaded(t, "w.fdd", "--step", "list {root}", "--step", "hash {root}\\a.txt")
	if ro, err := preflightVdRunSteps(&roOpts, mountedBefore, "w.fdd"); err != nil || !ro {
		t.Fatalf("expected auto RO=true, got ro=%v err=%v", ro, err)
	}

	// Copy out of container to host destination is read-only.
	copyOutOpts := parseLoaded(t, "w.fdd", "--step", `copy {root}\logs D:\host-logs`)
	if ro, err := preflightVdRunSteps(&copyOutOpts, mountedBefore, "w.fdd"); err != nil || !ro {
		t.Fatalf("expected copy-out auto RO=true, got ro=%v err=%v", ro, err)
	}

	// Copy into container requires read-write.
	copyInOpts := parseLoaded(t, "w.fdd", "--step", `copy D:\host-logs {root}\logs`)
	if ro, err := preflightVdRunSteps(&copyInOpts, mountedBefore, "w.fdd"); err != nil || ro {
		t.Fatalf("expected copy-in auto RO=false, got ro=%v err=%v", ro, err)
	}

	// Never-mounted container stays RW on first mount unless ro is explicit.
	if ro, err := preflightVdRunSteps(&roOpts, neverMounted, "w.fdd"); err != nil || ro {
		t.Fatalf("expected never-mounted container to default RO=false, got ro=%v err=%v", ro, err)
	}

	// Explicit ro refuses mutating step.
	explicitRoMut := parseLoaded(t, "w.fdd", "ro", "--step", `delete {root}\old.txt --yes`)
	if _, err := preflightVdRunSteps(&explicitRoMut, mountedBefore, "w.fdd"); err == nil || vdExitClass(err) != vdisk.ExitUsage {
		t.Fatalf("expected explicit ro + write step refusal, got %v", err)
	}

	// Sealed container forces RO and refuses explicit rw or mutating steps.
	if ro, err := preflightVdRunSteps(&roOpts, sealed, "w.fdd"); err != nil || !ro {
		t.Fatalf("expected sealed RO=true, got ro=%v err=%v", ro, err)
	}
	sealedRW := parseLoaded(t, "w.fdd", "rw", "--step", "list {root}")
	if _, err := preflightVdRunSteps(&sealedRW, sealed, "w.fdd"); err == nil || vdExitClass(err) != vdisk.ExitUsage {
		t.Fatalf("expected sealed + rw refusal, got %v", err)
	}
}

func TestVDRun_PreflightRefusals(t *testing.T) {
	dir := vdTestEnv(t)
	fdd := filepath.Join(dir, "guard.fdd")
	vdTestContainer(t, fdd, 1<<20, vdisk.ProfilePlain, "")

	for _, args := range [][]string{
		{"vd", "run", fdd, "--step", "powershell.exe -Command dir", "--json"},
		{"vd", "run", fdd, "--step", "delete {root} --yes", "--json"},
		{"vd", "run", fdd, "--step", "{drive} wipe --force", "--json"},
		{"vd", "run", fdd, "--step", "vd unmount {drive}", "--json"},
		{"vd", "run", fdd, "--step", "vd run other.fdd \"list {root}\"", "--json"},
		{"vd", "run", fdd, "--step", "vd stop", "--json"},
		{"vd", "run", fdd, "--atomic", "--step", "list {root}", "--json"},
		{"vd", "run", fdd, "hunter2", "list {root}", "--json"},
	} {
		// A drive root is a guardrail refusal, class 12 (CLI-EVENT-STREAM 0.19
		// rule 11); everything else here is a usage error, class 10.
		want, reason := 10, ""
		if args[4] == "delete {root} --yes" {
			want, reason = 12, reasonProtectedTarget
		}
		ans, raw, code := runJSONDispatch(t, args...)
		if code != want || ans.Status != "refused" || (reason != "" && ans.Reason != reason) {
			t.Errorf("%v: exit=%d status=%s raw=%s, want refused exit %d %s", args, code, ans.Status, raw, want, reason)
		}
	}

	// Packaged Store build refuses vd run with class 22 (ExitUnsupported).
	was := vdPackaged
	vdPackaged = func() bool { return true }
	defer func() { vdPackaged = was }()
	ans, raw, code := runJSONDispatch(t, "vd", "run", fdd, "--step", "list {root}", "--json")
	if code != vdisk.ExitUnsupported {
		t.Fatalf("packaged vd run: code=%d status=%s raw=%s, want %d", code, ans.Status, raw, vdisk.ExitUnsupported)
	}
}

func TestVDRun_HappyPathWithSaveUnmountVerify(t *testing.T) {
	saveAndRestoreVdRunHooks(t)
	dir := vdTestEnv(t)
	fdd := filepath.Join(dir, "ram.fdd")
	vdTestContainer(t, fdd, 1<<20, vdisk.ProfileRAM, "")

	srcDir := filepath.Join(dir, "src")
	mountDir := filepath.Join(dir, "mnt")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(mountDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "secret.txt"), []byte("scoped vd run payload"), 0o600); err != nil {
		t.Fatal(err)
	}

	var mountCalled, saveCalled, unmountCalled, unmountNosave bool
	vdRunHooks.isElevated = func() bool { return true }
	vdRunHooks.letterFree = func(string) bool { return true }
	vdRunHooks.mount = func(path string, info vdisk.Info, letter string, ro bool, cred []byte, credSrc credArg, batch bool) (vdRunMountResult, error) {
		mountCalled = true
		if ro {
			t.Errorf("expected rw mount for copy into container")
		}
		return vdRunMountResult{
			Row: vdMountRow{
				ContainerID: info.ContainerID,
				Path:        path,
				Letter:      "M:",
				MountPath:   mountDir,
				ReadOnly:    ro,
				Profile:     info.Profile.String(),
			},
		}, nil
	}
	vdRunHooks.save = func(row vdMountRow, batch bool) (vdRunSaveResult, error) {
		saveCalled = true
		return vdRunSaveResult{Saved: true, CacheFlushed: true, DirtyBytesFlushed: 4096}, nil
	}
	vdRunHooks.unmount = func(row vdMountRow, force, nosave, batch bool) (bool, string, vdResult, error) {
		unmountCalled = true
		unmountNosave = nosave
		return true, "clean", vdResult{OK: true}, nil
	}

	step1 := fmt.Sprintf(`copy %q "{root}\copied"`, srcDir)
	step2 := `hash "{root}\copied\secret.txt"`
	ans, raw, code := runJSONDispatch(t, "vd", "run", fdd, "verify", "--step", step1, "--step", step2, "--require", "done", "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("vd run happy path: code=%d status=%s raw=%s", code, ans.Status, raw)
	}
	if !mountCalled || !saveCalled || !unmountCalled || unmountNosave {
		t.Fatalf("lifecycle mismatch: mount=%v save=%v unmount=%v nosave=%v", mountCalled, saveCalled, unmountCalled, unmountNosave)
	}
	if _, err := os.Stat(filepath.Join(mountDir, "copied", "secret.txt")); err != nil {
		t.Fatalf("copied file missing in mount root: %v", err)
	}
	if ans.Data["saved"] != true || ans.Data["unmounted"] != true || ans.Data["verified"] != true {
		t.Fatalf("unexpected data flags: %v", ans.Data)
	}
	if ans.Data["driveLetter"] != "M:" {
		t.Fatalf("driveLetter=%v, want M:", ans.Data["driveLetter"])
	}
	steps := decodeBatchSteps(t, ans.Data)
	if len(steps) != 2 || steps[0].ExitCode != 0 || steps[1].ExitCode != 0 {
		t.Fatalf("unexpected inner steps: %+v", steps)
	}
}

func TestVDRun_RAMRollbackOnInnerFailure(t *testing.T) {
	saveAndRestoreVdRunHooks(t)
	dir := vdTestEnv(t)
	fdd := filepath.Join(dir, "ram_fail.fdd")
	vdTestContainer(t, fdd, 1<<20, vdisk.ProfileRAM, "")

	srcDir := filepath.Join(dir, "src")
	mountDir := filepath.Join(dir, "mnt")
	_ = os.MkdirAll(srcDir, 0o755)
	_ = os.MkdirAll(mountDir, 0o755)
	_ = os.WriteFile(filepath.Join(srcDir, "a.txt"), []byte("hello"), 0o600)

	saveCalled := false
	verifyCalled := false
	unmountNosave := false
	vdRunHooks.isElevated = func() bool { return true }
	vdRunHooks.mount = func(path string, info vdisk.Info, letter string, ro bool, cred []byte, credSrc credArg, batch bool) (vdRunMountResult, error) {
		return vdRunMountResult{Row: vdMountRow{ContainerID: info.ContainerID, Path: path, Letter: "M:", MountPath: mountDir, Profile: info.Profile.String()}}, nil
	}
	vdRunHooks.save = func(row vdMountRow, batch bool) (vdRunSaveResult, error) {
		saveCalled = true
		return vdRunSaveResult{}, nil
	}
	vdRunHooks.unmount = func(row vdMountRow, force, nosave, batch bool) (bool, string, vdResult, error) {
		unmountNosave = nosave
		return true, "nosave", vdResult{OK: true, Unclean: true}, nil
	}
	vdRunHooks.verify = func(path string, cred fdsec.Credential, credSrc credArg) (vdRunVerifyResult, error) {
		verifyCalled = true
		return vdRunVerifyResult{}, nil
	}

	missing := filepath.Join(dir, "does-not-exist")
	ans, raw, code := runJSONDispatch(t, "vd", "run", fdd, "verify",
		"--step", fmt.Sprintf(`copy %q "{root}\ok"`, srcDir),
		"--step", fmt.Sprintf(`copy %q "{root}\bad"`, missing),
		"--step", `list "{root}"`,
		"--json",
	)
	if code != 11 {
		t.Fatalf("RAM rollback exit=%d, want 11 (raw=%s)", code, raw)
	}
	if saveCalled || verifyCalled || !unmountNosave {
		t.Fatalf("unexpected rollback lifecycle: save=%v verify=%v nosave=%v", saveCalled, verifyCalled, unmountNosave)
	}
	if ans.Data["ramRollback"] != true || ans.Data["unmounted"] != true || ans.Data["verifySkipped"] != true || ans.Data["saved"] != false {
		t.Fatalf("unexpected rollback flags: %v", ans.Data)
	}
	steps := decodeBatchSteps(t, ans.Data)
	if len(steps) != 3 || steps[2].Status != "skipped" {
		t.Fatalf("expected step 3 skipped, got %+v", steps)
	}
}

func TestVDRun_GateFailureTriggersRAMRollback(t *testing.T) {
	saveAndRestoreVdRunHooks(t)
	dir := vdTestEnv(t)
	fdd := filepath.Join(dir, "ram_gate.fdd")
	vdTestContainer(t, fdd, 1<<20, vdisk.ProfileRAM, "")

	mountDir := filepath.Join(dir, "mnt")
	emptyDir := filepath.Join(mountDir, "empty")
	_ = os.MkdirAll(emptyDir, 0o755)

	unmountNosave := false
	vdRunHooks.isElevated = func() bool { return true }
	vdRunHooks.mount = func(path string, info vdisk.Info, letter string, ro bool, cred []byte, credSrc credArg, batch bool) (vdRunMountResult, error) {
		return vdRunMountResult{Row: vdMountRow{ContainerID: info.ContainerID, Path: path, Letter: "M:", MountPath: mountDir, Profile: info.Profile.String()}}, nil
	}
	vdRunHooks.save = func(row vdMountRow, batch bool) (vdRunSaveResult, error) {
		t.Fatal("save must not be called when gate stops session")
		return vdRunSaveResult{}, nil
	}
	vdRunHooks.unmount = func(row vdMountRow, force, nosave, batch bool) (bool, string, vdResult, error) {
		unmountNosave = nosave
		return true, "nosave", vdResult{OK: true}, nil
	}

	ans, raw, code := runJSONDispatch(t, "vd", "run", fdd, "rw",
		"--step", `list "{root}\empty"`,
		"--step", `delete "{root}\empty" --yes`, "--require", "nonempty",
		"--json",
	)
	if code != 10 || ans.Reason != reasonGateNotMet {
		t.Fatalf("expected gate-not-met (exit 10), got code=%d reason=%q raw=%s", code, ans.Reason, raw)
	}
	if !unmountNosave || ans.Data["ramRollback"] != true {
		t.Fatalf("expected RAM nosave rollback on gate failure, got nosave=%v data=%v", unmountNosave, ans.Data)
	}
}

func TestVDRun_UnmountRetryAndHolderDiagnostics(t *testing.T) {
	saveAndRestoreVdRunHooks(t)
	dir := vdTestEnv(t)
	fdd := filepath.Join(dir, "busy.fdd")
	vdTestContainer(t, fdd, 1<<20, vdisk.ProfilePlain, "")
	mountDir := filepath.Join(dir, "mnt")
	_ = os.MkdirAll(mountDir, 0o755)

	// 1) Transient busy clears on retry.
	var fakeNow time.Time
	attempts := 0
	vdRunHooks.isElevated = func() bool { return true }
	vdRunHooks.now = func() time.Time { return fakeNow }
	vdRunHooks.sleep = func(d time.Duration) { fakeNow = fakeNow.Add(d) }
	vdRunHooks.mount = func(path string, info vdisk.Info, letter string, ro bool, cred []byte, credSrc credArg, batch bool) (vdRunMountResult, error) {
		return vdRunMountResult{Row: vdMountRow{ContainerID: info.ContainerID, Path: path, Letter: "M:", MountPath: mountDir, Profile: info.Profile.String()}}, nil
	}
	vdRunHooks.unmount = func(row vdMountRow, force, nosave, batch bool) (bool, string, vdResult, error) {
		attempts++
		if attempts < 3 {
			return true, "", vdResult{}, errBusy("a file on the volume is open")
		}
		return true, "clean", vdResult{OK: true}, nil
	}

	ans, raw, code := runJSONDispatch(t, "vd", "run", fdd, "--unmount-retry", "2s", "--step", `list "{root}"`, "--json")
	if code != 0 || ans.Data["unmounted"] != true {
		t.Fatalf("transient busy should clear: code=%d raw=%s", code, raw)
	}
	if retries, _ := ans.Data["unmountRetries"].(float64); int(retries) != 2 {
		t.Fatalf("expected 2 unmount retries, got %v", ans.Data["unmountRetries"])
	}

	// 2) Persistent busy reports Restart Manager holder and ExitBusy (24).
	fakeNow = time.Time{}
	vdRunHooks.unmount = func(row vdMountRow, force, nosave, batch bool) (bool, string, vdResult, error) {
		return true, "", vdResult{Holder: "Code.exe (process 4242)"}, errBusy("a file on the volume is open")
	}
	vdRunHooks.findHolders = func(string) []waitHolder {
		return []waitHolder{{PID: 4242, Name: "Code.exe"}}
	}

	ans2, raw2, code2 := runJSONDispatch(t, "vd", "run", fdd, "--unmount-retry", "500ms", "--step", `list "{root}"`, "--json")
	if code2 != vdisk.ExitBusy {
		t.Fatalf("persistent busy exit=%d, want %d (raw=%s)", code2, vdisk.ExitBusy, raw2)
	}
	if ans2.Data["unmounted"] != false || !strings.Contains(raw2, "Code.exe") || !strings.Contains(raw2, "4242") {
		t.Fatalf("expected holder diagnostics in %s", raw2)
	}
}

func TestVDRun_DryRun(t *testing.T) {
	saveAndRestoreVdRunHooks(t)
	dir := vdTestEnv(t)
	fdd := filepath.Join(dir, "dry.fdd")
	vdTestContainer(t, fdd, 1<<20, vdisk.ProfilePlain, "")

	vdRunHooks.mount = func(string, vdisk.Info, string, bool, []byte, credArg, bool) (vdRunMountResult, error) {
		t.Fatal("dry-run must never mount")
		return vdRunMountResult{}, nil
	}
	vdRunHooks.verify = func(string, fdsec.Credential, credArg) (vdRunVerifyResult, error) {
		t.Fatal("dry-run must never verify")
		return vdRunVerifyResult{}, nil
	}

	ans, raw, code := runJSONDispatch(t, "vd", "run", fdd, "verify", "--dry-run", "--step", `list "{root}"`, "--json")
	if code != 0 || ans.Data["dryRun"] != true || ans.Data["verifyRequested"] != true {
		t.Fatalf("dry-run unexpected: code=%d data=%v raw=%s", code, ans.Data, raw)
	}
}

func TestVDRun_Redaction(t *testing.T) {
	cases := []struct {
		in   []string
		want []string
	}{
		{
			in:   []string{"vd", "run", `C:\v.fdd`, "p:outerSecret", "--step", `a.txt secure p:innerSecret`, "--step", `list {root}`},
			want: []string{"vd", "run", `C:\v.fdd`, "p:***", "--step", "a.txt secure p:***", "--step", "list {root}"},
		},
		{
			in:   []string{`C:\v.fdd`, "run", "pf:C:\\pw.txt", "ro", "verify", "copy", `{root}\logs`, `D:\out`},
			want: []string{`C:\v.fdd`, "run", "pf:C:\\pw.txt", "ro", "verify", "copy", `{root}\logs`, `D:\out`},
		},
		{
			in:   []string{"vd", "run", "work", "pe:FILEDO_PW", "k:C:\\k.bin", "as", "M:", "a.txt", "secure", "p:stepSecret"},
			want: []string{"vd", "run", "work", "pe:FILEDO_PW", "k:C:\\k.bin", "as", "M:", "a.txt", "secure", "p:***"},
		},
	}
	for _, tc := range cases {
		got := redactCredentialArgs(tc.in)
		if strings.Join(got, "|") != strings.Join(tc.want, "|") {
			t.Errorf("redactCredentialArgs(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	credentialValues.Lock()
	savedCreds := append([]string(nil), credentialValues.v...)
	credentialValues.Unlock()
	defer func() {
		credentialValues.Lock()
		credentialValues.v = savedCreds
		credentialValues.Unlock()
	}()

	rememberCredentialValues([]string{"vd", "run", `C:\v.fdd`, "p:OuterPass123", "--step", `a.txt secure p:InnerPass456`})
	scrubbed := redactCredentialText("failed with OuterPass123 and InnerPass456")
	if strings.Contains(scrubbed, "OuterPass123") || strings.Contains(scrubbed, "InnerPass456") {
		t.Fatalf("rememberCredentialValues leaked password in %q", scrubbed)
	}
}
