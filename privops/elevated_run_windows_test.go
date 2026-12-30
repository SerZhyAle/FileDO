//go:build windows

package privops

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"filedo/fsx"

	"golang.org/x/sys/windows/registry"
)

func setCategorySwitch(t *testing.T, subKey, sid, valueName string, val uint32) {
	t.Helper()
	k := mustCreateKey(t, registry.CURRENT_USER, subKey+`\Users\`+sid)
	if err := k.SetDWordValue(valueName, val); err != nil {
		t.Fatal(err)
	}
}

func addElevatedEntry(t *testing.T, subKey, sid, name, program, sha string, allowArgs *bool, folders []string, timeoutSec uint32) {
	t.Helper()
	k := mustCreateKey(t, registry.CURRENT_USER, subKey+`\Users\`+sid+`\ElevatedAllowList\`+name)
	if err := k.SetStringValue("Program", program); err != nil {
		t.Fatal(err)
	}
	if sha != "" {
		if err := k.SetStringValue("SHA256", sha); err != nil {
			t.Fatal(err)
		}
	}
	if allowArgs != nil {
		var v uint32
		if *allowArgs {
			v = 1
		}
		if err := k.SetDWordValue("AllowArgs", v); err != nil {
			t.Fatal(err)
		}
	}
	if len(folders) > 0 {
		if err := k.SetStringsValue("Folders", folders); err != nil {
			t.Fatal(err)
		}
	}
	if timeoutSec > 0 {
		if err := k.SetDWordValue("TimeoutSeconds", timeoutSec); err != nil {
			t.Fatal(err)
		}
	}
}

func makeJunction(t *testing.T, linkPath, targetDir string) {
	t.Helper()
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", linkPath, targetDir).CombinedOutput(); err != nil {
		t.Fatalf("mklink /J failed: %v (%s)", err, string(out))
	}
	t.Cleanup(func() { _ = os.Remove(linkPath) })
}

func fileSHA256Hex(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func TestElevatedRunRefusesWhenSwitchOff(t *testing.T) {
	subKey, src := scratchPolicyKey(t)
	sidA := "S-1-5-21-1000-2000-3000-2001"
	sidB := "S-1-5-21-1000-2000-3000-2002"

	dir := t.TempDir()
	exe := filepath.Join(dir, "tool.exe")
	sha := writeTestFileAndSHA(t, exe, []byte("tool-binary"))
	addElevatedEntry(t, subKey, sidA, "tool", exe, sha, nil, nil, 0)

	runner := &fakeProcessRunner{}
	ctrl := &ElevatedRunController{Policy: src, Runner: runner}
	ctx := context.Background()

	// Absent switch -> switched-off.
	if _, err := ctrl.Execute(ctx, sidA, ElevatedRunRequest{Program: exe}); err == nil {
		t.Fatalf("expected switched-off when key absent")
	} else if re, ok := AsRefusal(err); !ok || re.Code != RefusalSwitchedOff || re.Category != CategoryElevatedRun {
		t.Fatalf("unexpected absent-switch refusal: %v", err)
	}

	// Other categories ON while elevated-run stays OFF -> switched-off.
	setCategorySwitch(t, subKey, sidA, "CategoryServices", 1)
	setCategorySwitch(t, subKey, sidA, "CategoryInstaller", 1)
	if _, err := ctrl.Execute(ctx, sidA, ElevatedRunRequest{Program: exe}); err == nil {
		t.Fatalf("expected switched-off when only other categories are ON")
	} else if re, ok := AsRefusal(err); !ok || re.Code != RefusalSwitchedOff || re.Category != CategoryElevatedRun {
		t.Fatalf("unexpected other-categories refusal: %v", err)
	}

	// Enable elevated-run for sidB only; sidA stays refused.
	setCategorySwitch(t, subKey, sidB, "CategoryElevatedRun", 1)
	if _, err := ctrl.Execute(ctx, sidA, ElevatedRunRequest{Program: exe}); err == nil {
		t.Fatalf("expected switched-off for sidA when only sidB is ON")
	} else if re, ok := AsRefusal(err); !ok || re.Code != RefusalSwitchedOff || re.Category != CategoryElevatedRun {
		t.Fatalf("unexpected cross-SID refusal: %v", err)
	}

	// Master NoAdminQueries overrides an enabled elevated-run switch.
	setCategorySwitch(t, subKey, sidA, "CategoryElevatedRun", 1)
	masterSrc := src
	masterSrc.NoAdminQueries = true
	masterCtrl := &ElevatedRunController{Policy: masterSrc, Runner: runner}
	if _, err := masterCtrl.Execute(ctx, sidA, ElevatedRunRequest{Program: exe}); err == nil {
		t.Fatalf("expected switched-off when NoAdminQueries=true")
	} else if re, ok := AsRefusal(err); !ok || re.Code != RefusalSwitchedOff || re.SwitchName != "NoAdminQueries" {
		t.Fatalf("unexpected master-off refusal: %v", err)
	}

	// Invalid SID fails closed.
	if _, err := ctrl.Execute(ctx, `S-1-5-21\..\bad`, ElevatedRunRequest{Program: exe}); err == nil {
		t.Fatalf("expected bad-request for invalid SID")
	} else if re, ok := AsRefusal(err); !ok || re.Code != RefusalBadRequest || re.Category != CategoryElevatedRun {
		t.Fatalf("unexpected invalid-SID refusal: %v", err)
	}

	if runner.calls != 0 {
		t.Fatalf("runner must never be called when switch is off, got %d calls", runner.calls)
	}
}

func TestElevatedRunRefusesUnlistedAndBadPathsBeforeSpawn(t *testing.T) {
	subKey, src := scratchPolicyKey(t)
	sid := "S-1-5-21-1000-2000-3000-2003"
	setCategorySwitch(t, subKey, sid, "CategoryElevatedRun", 1)

	base := t.TempDir()
	allowedDir := filepath.Join(base, "allowed")
	otherDir := filepath.Join(base, "other")
	if err := os.MkdirAll(allowedDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(otherDir, 0o700); err != nil {
		t.Fatal(err)
	}

	allowedExe := filepath.Join(allowedDir, "allowed.exe")
	allowedSHA := writeTestFileAndSHA(t, allowedExe, []byte("allowed-bin"))
	canonicalAllowed, err := fsx.Resolve(allowedExe)
	if err != nil {
		t.Fatal(err)
	}
	otherExe := filepath.Join(otherDir, "other.exe")
	writeTestFileAndSHA(t, otherExe, []byte("other-bin"))

	juncToOther := filepath.Join(base, "junc-other")
	makeJunction(t, juncToOther, otherDir)
	juncToAllowed := filepath.Join(base, "junc-allowed")
	makeJunction(t, juncToAllowed, allowedDir)

	addElevatedEntry(t, subKey, sid, "allowed", allowedExe, allowedSHA, nil, nil, 0)
	addElevatedEntry(t, subKey, sid, "wildcard", filepath.Join(otherDir, "*.exe"), "", nil, nil, 0)

	runner := &fakeProcessRunner{result: ProcessRunResult{ExitCode: 0}}
	ctrl := &ElevatedRunController{Policy: src, Runner: runner}
	ctx := context.Background()

	cases := []struct {
		name     string
		program  string
		wantCode string
	}{
		{"unlisted binary", otherExe, RefusalUnlisted},
		{"unlisted via junction", filepath.Join(juncToOther, "other.exe"), RefusalUnlisted},
		{"wildcard entry never matches", otherExe, RefusalUnlisted},
		{"relative path", `allowed.exe`, RefusalBadRequest},
		{"unc path", `\\server\share\allowed.exe`, RefusalBadRequest},
		{"traversal", allowedDir + `\..\allowed\allowed.exe`, RefusalBadRequest},
		{"wildcard request", filepath.Join(allowedDir, "*.exe"), RefusalBadRequest},
		{"missing file", filepath.Join(allowedDir, "missing.exe"), RefusalBadRequest},
		{"directory", allowedDir, RefusalBadRequest},
	}
	for _, tc := range cases {
		_, err := ctrl.Execute(ctx, sid, ElevatedRunRequest{Program: tc.program})
		re, ok := AsRefusal(err)
		if !ok || re.Code != tc.wantCode || re.Category != CategoryElevatedRun {
			t.Errorf("%s: got err=%v, want code=%q category=elevated-run", tc.name, err, tc.wantCode)
		}
	}
	if runner.calls != 0 {
		t.Fatalf("runner must never be called on unlisted/bad paths, got %d calls", runner.calls)
	}

	// Junction pointing to the allow-listed binary resolves to its canonical path and succeeds.
	res, err := ctrl.Execute(ctx, sid, ElevatedRunRequest{Program: filepath.Join(juncToAllowed, "allowed.exe")})
	if err != nil {
		t.Fatalf("junction to allow-listed binary failed: %v", err)
	}
	if runner.calls != 1 || !strings.EqualFold(runner.last.Program, canonicalAllowed) {
		t.Fatalf("expected canonical program %q, got calls=%d program=%q", canonicalAllowed, runner.calls, runner.last.Program)
	}
	if res.MatchedName != "allowed" || res.SHA256 != allowedSHA {
		t.Fatalf("unexpected result: %+v", res)
	}
}

func TestElevatedRunRefusesTamperedOrMismatchedSHA256BeforeSpawn(t *testing.T) {
	subKey, src := scratchPolicyKey(t)
	sid := "S-1-5-21-1000-2000-3000-2004"
	setCategorySwitch(t, subKey, sid, "CategoryElevatedRun", 1)

	dir := t.TempDir()
	pinnedExe := filepath.Join(dir, "pinned.exe")
	pinnedSHA := writeTestFileAndSHA(t, pinnedExe, []byte("pinned-v1"))
	unpinnedExe := filepath.Join(dir, "unpinned.exe")
	unpinnedSHA := writeTestFileAndSHA(t, unpinnedExe, []byte("unpinned-v1"))

	addElevatedEntry(t, subKey, sid, "pinned", pinnedExe, strings.ToUpper(pinnedSHA), nil, nil, 0)
	addElevatedEntry(t, subKey, sid, "unpinned", unpinnedExe, "", nil, nil, 0)

	runner := &fakeProcessRunner{result: ProcessRunResult{ExitCode: 0}}
	ctrl := &ElevatedRunController{Policy: src, Runner: runner}
	ctx := context.Background()

	// Pinned uppercase SHA matches case-insensitively and returns lowercase SHA.
	res, err := ctrl.Execute(ctx, sid, ElevatedRunRequest{Program: pinnedExe})
	if err != nil {
		t.Fatalf("pinned match failed: %v", err)
	}
	if res.SHA256 != pinnedSHA || runner.calls != 1 {
		t.Fatalf("unexpected pinned result=%+v calls=%d", res, runner.calls)
	}

	// Tamper with pinned binary after pinning -> checksum-mismatch before spawn, returns new actual SHA.
	tamperedSHA := writeTestFileAndSHA(t, pinnedExe, []byte("pinned-TAMPERED"))
	res, err = ctrl.Execute(ctx, sid, ElevatedRunRequest{Program: pinnedExe})
	if re, ok := AsRefusal(err); !ok || re.Code != RefusalChecksumMismatch || re.Category != CategoryElevatedRun {
		t.Fatalf("tampered pinned binary: got err=%v, want checksum-mismatch", err)
	}
	if res.SHA256 != tamperedSHA {
		t.Fatalf("tampered result SHA256 = %q, want actual %q", res.SHA256, tamperedSHA)
	}
	if runner.calls != 1 {
		t.Fatalf("runner must not be called for tampered binary, got %d calls", runner.calls)
	}

	// Unpinned entry with wrong request SHA -> checksum-mismatch before spawn.
	_, err = ctrl.Execute(ctx, sid, ElevatedRunRequest{Program: unpinnedExe, SHA256: strings.Repeat("0", 64)})
	if re, ok := AsRefusal(err); !ok || re.Code != RefusalChecksumMismatch || re.Category != CategoryElevatedRun {
		t.Fatalf("wrong request sha: got err=%v, want checksum-mismatch", err)
	}
	if runner.calls != 1 {
		t.Fatalf("runner must not be called on request sha mismatch, got %d calls", runner.calls)
	}

	// Unpinned entry with malformed request SHA -> bad-request before spawn.
	_, err = ctrl.Execute(ctx, sid, ElevatedRunRequest{Program: unpinnedExe, SHA256: "bad"})
	if re, ok := AsRefusal(err); !ok || re.Code != RefusalBadRequest || re.Category != CategoryElevatedRun {
		t.Fatalf("malformed request sha: got err=%v, want bad-request", err)
	}
	if runner.calls != 1 {
		t.Fatalf("runner must not be called on malformed sha, got %d calls", runner.calls)
	}

	// Unpinned entry with matching uppercase request SHA succeeds.
	res, err = ctrl.Execute(ctx, sid, ElevatedRunRequest{Program: unpinnedExe, SHA256: strings.ToUpper(unpinnedSHA)})
	if err != nil || res.SHA256 != unpinnedSHA || runner.calls != 2 {
		t.Fatalf("matching request sha failed: res=%+v err=%v calls=%d", res, err, runner.calls)
	}

	// Unpinned entry omitting request SHA succeeds and still returns computed SHA for audit.
	res, err = ctrl.Execute(ctx, sid, ElevatedRunRequest{Program: unpinnedExe})
	if err != nil || res.SHA256 != unpinnedSHA || runner.calls != 3 {
		t.Fatalf("omitted request sha failed: res=%+v err=%v calls=%d", res, err, runner.calls)
	}
}

func TestElevatedRunArgsFoldersAndTimeoutEnforcement(t *testing.T) {
	subKey, src := scratchPolicyKey(t)
	sid := "S-1-5-21-1000-2000-3000-2005"
	setCategorySwitch(t, subKey, sid, "CategoryElevatedRun", 1)

	base := t.TempDir()
	allowedWork := filepath.Join(base, "work")
	nestedWork := filepath.Join(allowedWork, "sub")
	outsideWork := filepath.Join(base, "outside")
	for _, d := range []string{nestedWork, outsideWork} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	escapeJunc := filepath.Join(allowedWork, "escape")
	makeJunction(t, escapeJunc, outsideWork)

	noArgsExe := filepath.Join(base, "noargs.exe")
	writeTestFileAndSHA(t, noArgsExe, []byte("noargs"))
	scopedExe := filepath.Join(base, "scoped.exe")
	writeTestFileAndSHA(t, scopedExe, []byte("scoped"))

	allowFalse := false
	allowTrue := true
	addElevatedEntry(t, subKey, sid, "noargs", noArgsExe, "", &allowFalse, nil, 0)
	addElevatedEntry(t, subKey, sid, "scoped", scopedExe, "", &allowTrue, []string{allowedWork}, 30)

	runner := &fakeProcessRunner{result: ProcessRunResult{ExitCode: 0}}
	ctrl := &ElevatedRunController{Policy: src, Runner: runner}
	ctx := context.Background()

	// AllowArgs=false rejects non-empty args before spawn.
	if _, err := ctrl.Execute(ctx, sid, ElevatedRunRequest{Program: noArgsExe, Args: []string{"--x"}}); err == nil {
		t.Fatalf("expected refusal when AllowArgs=false")
	} else if re, ok := AsRefusal(err); !ok || re.Code != RefusalNotAllowed {
		t.Fatalf("unexpected AllowArgs refusal: %v", err)
	}
	if runner.calls != 0 {
		t.Fatalf("runner must not be called when AllowArgs=false")
	}
	if _, err := ctrl.Execute(ctx, sid, ElevatedRunRequest{Program: noArgsExe}); err != nil {
		t.Fatalf("AllowArgs=false with zero args failed: %v", err)
	}

	// Literal args with spaces and shell metacharacters pass verbatim.
	literalArgs := []string{"hello world", `"quoted"`, "a & b | c; %PATH%"}
	if _, err := ctrl.Execute(ctx, sid, ElevatedRunRequest{Program: scopedExe, Args: literalArgs, Cwd: nestedWork}); err != nil {
		t.Fatalf("scoped run inside nested folder failed: %v", err)
	}
	canonicalNested, err := fsx.Resolve(nestedWork)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(runner.last.Args, literalArgs) {
		t.Fatalf("args modified: got %#v, want %#v", runner.last.Args, literalArgs)
	}
	if !strings.EqualFold(runner.last.Dir, canonicalNested) {
		t.Fatalf("dir = %q, want %q", runner.last.Dir, canonicalNested)
	}
	if runner.last.Timeout != 30*time.Second {
		t.Fatalf("default entry timeout = %v, want 30s", runner.last.Timeout)
	}

	// Shorter request timeout is honored.
	if _, err := ctrl.Execute(ctx, sid, ElevatedRunRequest{Program: scopedExe, Cwd: allowedWork, TimeoutSeconds: 15}); err != nil {
		t.Fatalf("shorter timeout failed: %v", err)
	}
	if runner.last.Timeout != 15*time.Second {
		t.Fatalf("request timeout = %v, want 15s", runner.last.Timeout)
	}

	callsBeforeRefusals := runner.calls
	tooManyArgs := make([]string, MaxArgs+1)
	refusalCases := []struct {
		name     string
		req      ElevatedRunRequest
		wantCode string
	}{
		{"arg NUL", ElevatedRunRequest{Program: scopedExe, Cwd: allowedWork, Args: []string{"a\x00b"}}, RefusalBadRequest},
		{"arg newline", ElevatedRunRequest{Program: scopedExe, Cwd: allowedWork, Args: []string{"a\nb"}}, RefusalBadRequest},
		{"too many args", ElevatedRunRequest{Program: scopedExe, Cwd: allowedWork, Args: tooManyArgs}, RefusalBadRequest},
		{"cwd omitted", ElevatedRunRequest{Program: scopedExe}, RefusalOutsideFolder},
		{"cwd outside", ElevatedRunRequest{Program: scopedExe, Cwd: outsideWork}, RefusalOutsideFolder},
		{"cwd junction escape", ElevatedRunRequest{Program: scopedExe, Cwd: escapeJunc}, RefusalOutsideFolder},
		{"timeout exceeds entry", ElevatedRunRequest{Program: scopedExe, Cwd: allowedWork, TimeoutSeconds: 60}, RefusalBadRequest},
		{"timeout negative", ElevatedRunRequest{Program: scopedExe, Cwd: allowedWork, TimeoutSeconds: -1}, RefusalBadRequest},
		{"timeout exceeds hard max", ElevatedRunRequest{Program: scopedExe, Cwd: allowedWork, TimeoutSeconds: MaxElevatedTimeoutSeconds + 1}, RefusalBadRequest},
	}
	for _, tc := range refusalCases {
		_, err := ctrl.Execute(ctx, sid, tc.req)
		re, ok := AsRefusal(err)
		if !ok || re.Code != tc.wantCode || re.Category != CategoryElevatedRun {
			t.Errorf("%s: got err=%v, want code=%q category=elevated-run", tc.name, err, tc.wantCode)
		}
	}
	if runner.calls != callsBeforeRefusals {
		t.Fatalf("runner must not be called on refused args/folders/timeout: before=%d after=%d", callsBeforeRefusals, runner.calls)
	}
}

func TestElevatedRunAuditSummaryMasksSecretsAndWritesAuditLog(t *testing.T) {
	sha := strings.Repeat("ab", 32)
	req := ElevatedRunRequest{
		Program: `C:\Tools\deploy.exe`,
		Cwd:     `C:\Work`,
		Args: []string{
			"--password=hunter2",
			"--token", "tok_super_secret",
			"API_KEY=key_secret_99",
			"--mode=dry-run",
		},
	}
	summary := FormatElevatedRunAuditSummary(req, "deploy-tool", `C:\Tools\deploy.exe`, strings.ToUpper(sha))
	for _, want := range []string{"entry=deploy-tool", "sha256=" + sha, "--mode=dry-run"} {
		if !strings.Contains(summary, want) {
			t.Errorf("summary %q missing %q", summary, want)
		}
	}
	for _, secret := range []string{"hunter2", "tok_super_secret", "key_secret_99"} {
		if strings.Contains(summary, secret) {
			t.Errorf("summary %q leaked raw secret %q", summary, secret)
		}
	}

	auditDir := t.TempDir()
	log, err := OpenAuditLog(auditDir, nil)
	if err != nil {
		t.Fatal(err)
	}
	sid := "S-1-5-21-1000-2000-3000-2006"
	if err := log.WritePre(AuditEntry{
		Category:  CategoryElevatedRun,
		Action:    ElevatedRunActionRun,
		CallerSID: sid,
		Target:    `C:\Tools\deploy.exe`,
		Checksum:  sha,
		Summary:   summary,
	}); err != nil {
		t.Fatal(err)
	}
	if err := log.WritePost(AuditEntry{
		Category:  CategoryElevatedRun,
		Action:    ElevatedRunActionRun,
		CallerSID: sid,
		Target:    `C:\Tools\deploy.exe`,
		Checksum:  sha,
		Summary:   summary,
		Outcome:   OutcomeSucceeded,
	}); err != nil {
		t.Fatal(err)
	}

	entries, damaged, err := ReadAudit(auditDir)
	if err != nil || damaged != 0 || len(entries) != 2 {
		t.Fatalf("ReadAudit = (len=%d, damaged=%d, err=%v), want (2, 0, nil)", len(entries), damaged, err)
	}
	rawFiles, err := filepath.Glob(filepath.Join(auditDir, "*"+AuditExt))
	if err != nil || len(rawFiles) != 1 {
		t.Fatalf("expected 1 audit file, got %v (err=%v)", rawFiles, err)
	}
	rawBytes, err := os.ReadFile(rawFiles[0])
	if err != nil {
		t.Fatal(err)
	}
	raw := string(rawBytes)
	if !strings.Contains(raw, sha) {
		t.Errorf("raw audit log missing verified sha256 %s", sha)
	}
	for _, secret := range []string{"hunter2", "tok_super_secret", "key_secret_99"} {
		if strings.Contains(raw, secret) {
			t.Errorf("raw audit log leaked secret %q", secret)
		}
	}
}

func TestElevatedRunSuperviseRealExecutionAndTimeout(t *testing.T) {
	subKey, src := scratchPolicyKey(t)
	sid := "S-1-5-21-1000-2000-3000-2007"
	setCategorySwitch(t, subKey, sid, "CategoryElevatedRun", 1)

	cmdPath := filepath.Join(windowsSystemRoot(), "System32", "cmd.exe")
	cmdSHA := fileSHA256Hex(t, cmdPath)
	addElevatedEntry(t, subKey, sid, "cmd-tool", cmdPath, cmdSHA, nil, nil, 0)

	ctrl := DefaultElevatedRunController(false)
	ctrl.Policy = src
	ctrl.DefaultTimeout = 5 * time.Second

	t.Run("LiteralArgsWithSpacesAndSpecialChars", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		res, err := ctrl.Execute(ctx, sid, ElevatedRunRequest{
			Program: cmdPath,
			Args:    []string{"/c", "echo", "hello world & friends"},
		})
		if err != nil {
			t.Fatalf("real elevated-run failed: %v", err)
		}
		if res.ExitCode != 0 || res.TimedOut || res.MatchedName != "cmd-tool" || res.SHA256 != cmdSHA {
			t.Fatalf("unexpected real result: %+v", res)
		}
		if !strings.Contains(res.Stdout, "hello world & friends") {
			t.Fatalf("stdout %q missing literal argument output", res.Stdout)
		}
	})

	t.Run("TimeoutEnforcement", func(t *testing.T) {
		timeoutCtrl := DefaultElevatedRunController(false)
		timeoutCtrl.Policy = src
		timeoutCtrl.DefaultTimeout = 250 * time.Millisecond

		start := time.Now()
		res, err := timeoutCtrl.Execute(context.Background(), sid, ElevatedRunRequest{
			Program: cmdPath,
			Args:    []string{"/c", "ping -n 10 127.0.0.1 >nul"},
		})
		elapsed := time.Since(start)
		if err != nil {
			t.Fatalf("timeout run returned unexpected error: %v", err)
		}
		if !res.TimedOut {
			t.Fatalf("expected TimedOut=true, got %+v", res)
		}
		if elapsed > 3*time.Second {
			t.Fatalf("timeout took too long (%v); expected Job Object kill well under 3s", elapsed)
		}
	})
}
