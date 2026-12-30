//go:build windows

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows/registry"
)

// testMCPProgramKey points the program policy reader at a scratch HKCU key and cleans it up afterwards.
func testMCPProgramKey(t *testing.T, mode string) registry.Key {
	t.Helper()
	path := fmt.Sprintf(`Software\FileDO-test-mcp-prog-%d-%d`, os.Getpid(), time.Now().UnixNano())
	k, _, err := registry.CreateKey(registry.CURRENT_USER, path, registry.ALL_ACCESS)
	if err != nil {
		t.Fatal(err)
	}
	oldHive, oldPath := mcpProgramHive, mcpProgramKeyPath
	mcpProgramHive, mcpProgramKeyPath = registry.CURRENT_USER, path
	t.Cleanup(func() {
		mcpProgramHive, mcpProgramKeyPath = oldHive, oldPath
		deleteTestKeyTree(k)
		k.Close()
		_ = registry.DeleteKey(registry.CURRENT_USER, path)
	})
	if mode != "" {
		if err := k.SetStringValue("Mode", mode); err != nil {
			t.Fatal(err)
		}
	}
	return k
}

func deleteTestKeyTree(k registry.Key) {
	names, err := k.ReadSubKeyNames(-1)
	if err != nil {
		return
	}
	for _, name := range names {
		sub, err := registry.OpenKey(k, name, registry.ALL_ACCESS)
		if err == nil {
			deleteTestKeyTree(sub)
			sub.Close()
		}
		_ = registry.DeleteKey(k, name)
	}
}

func testMCPProgramAddRule(t *testing.T, root registry.Key, name, effect, program string, order uint32, allowArgs bool, folders []string, timeoutSec uint32) {
	t.Helper()
	rules, _, err := registry.CreateKey(root, "Rules", registry.ALL_ACCESS)
	if err != nil {
		t.Fatal(err)
	}
	defer rules.Close()
	rk, _, err := registry.CreateKey(rules, name, registry.ALL_ACCESS)
	if err != nil {
		t.Fatal(err)
	}
	defer rk.Close()
	allowVal := uint32(0)
	if allowArgs {
		allowVal = 1
	}
	errs := []error{
		rk.SetStringValue("Effect", effect),
		rk.SetStringValue("Program", program),
		rk.SetDWordValue("Order", order),
		rk.SetDWordValue("AllowArgs", allowVal),
	}
	if len(folders) > 0 {
		errs = append(errs, rk.SetStringsValue("Folders", folders))
	}
	if timeoutSec > 0 {
		errs = append(errs, rk.SetDWordValue("TimeoutSeconds", timeoutSec))
	}
	for _, e := range errs {
		if e != nil {
			t.Fatal(e)
		}
	}
}

func assertMCPProgramRefusal(t *testing.T, err error, wantCode int, wantReason string, wantContains ...string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected refusal (%d, %s), got nil", wantCode, wantReason)
	}
	if got := failureExitCode(err); got != wantCode {
		t.Errorf("exit code = %d, want %d (err: %v)", got, wantCode, err)
	}
	if got := jsonRefusalReason(err); got != wantReason {
		t.Errorf("reason = %q, want %q (err: %v)", got, wantReason, err)
	}
	msg := err.Error()
	for _, sub := range wantContains {
		if !strings.Contains(msg, sub) {
			t.Errorf("error %q does not contain %q", msg, sub)
		}
	}
}

func TestMcpProgramPolicyOffByDefaultAndDisabled(t *testing.T) {
	// Missing key fails closed.
	oldHive, oldPath := mcpProgramHive, mcpProgramKeyPath
	mcpProgramHive = registry.CURRENT_USER
	mcpProgramKeyPath = fmt.Sprintf(`Software\FileDO-test-mcp-missing-%d-%d`, os.Getpid(), time.Now().UnixNano())
	t.Cleanup(func() { mcpProgramHive, mcpProgramKeyPath = oldHive, oldPath })

	if mcpProgramEnabled() {
		t.Fatal("missing policy key must report disabled")
	}
	_, err := evaluateMCPProgramRequest(mcpProgramRequest{Program: "git"})
	assertMCPProgramRefusal(t, err, 12, reasonSwitchOff,
		`HKLM\`+mcpProgramKeyPath, "disabled", "approved-list", "rules", "full-local")

	// Empty Mode value fails closed.
	testMCPProgramKey(t, "")
	if mcpProgramEnabled() {
		t.Fatal("absent Mode value must report disabled")
	}
	_, err = evaluateMCPProgramRequest(mcpProgramRequest{Program: "git"})
	assertMCPProgramRefusal(t, err, 12, reasonSwitchOff, "disabled", "approved-list", "rules", "full-local")

	// Explicit disabled mode.
	testMCPProgramKey(t, "disabled")
	if mcpProgramEnabled() {
		t.Fatal("explicit disabled mode must report disabled")
	}
	_, err = evaluateMCPProgramRequest(mcpProgramRequest{Program: "git"})
	assertMCPProgramRefusal(t, err, 12, reasonSwitchOff, `HKLM\`+mcpProgramKeyPath, "disabled", "approved-list", "rules", "full-local")

	// Invalid mode value fails closed.
	testMCPProgramKey(t, "bogus-mode")
	if mcpProgramEnabled() {
		t.Fatal("invalid Mode value must fail closed as disabled")
	}
	_, err = evaluateMCPProgramRequest(mcpProgramRequest{Program: "git"})
	assertMCPProgramRefusal(t, err, 12, reasonSwitchOff, "full-local")
}

func TestMcpProgramPolicyApprovedList(t *testing.T) {
	work := t.TempDir()
	other := t.TempDir()
	makeJunction(t, filepath.Join(work, "escape"), other)
	toolExe := filepath.Join(work, "mytool.exe")

	k := testMCPProgramKey(t, "approved-list")
	if !mcpProgramEnabled() {
		t.Fatal("approved-list mode must report enabled")
	}
	testMCPProgramAddRule(t, k, "git-ok", "allow", "git", 10, true, []string{work}, 45)
	testMCPProgramAddRule(t, k, "exact-exe", "allow", toolExe, 20, false, []string{work}, 0)
	testMCPProgramAddRule(t, k, "wild-ignored", "allow", "go*", 30, true, nil, 0)
	testMCPProgramAddRule(t, k, "deny-cmd", "deny", "cmd.exe", 5, true, nil, 0)

	// Allowed bare name (case-insensitive, with/without .exe), clamps default timeout to rule limit.
	dec, err := evaluateMCPProgramRequest(mcpProgramRequest{Program: "GIT.EXE", Args: []string{"status"}, Cwd: work})
	if err != nil {
		t.Fatalf("expected allow, got %v", err)
	}
	if dec.MatchedRule != "git-ok" || dec.Mode != mcpProgramModeApprovedList || dec.Timeout != 45*time.Second {
		t.Fatalf("unexpected decision: %+v", dec)
	}

	// Explicit timeout above rule limit is refused.
	_, err = evaluateMCPProgramRequest(mcpProgramRequest{Program: "git", Cwd: work, Timeout: "2m"})
	assertMCPProgramRefusal(t, err, 10, reasonBadArgument, "git-ok")

	// AllowArgs=0 accepts zero args and refuses any args.
	if _, err := evaluateMCPProgramRequest(mcpProgramRequest{Program: toolExe, Cwd: work}); err != nil {
		t.Fatalf("expected zero-arg allow, got %v", err)
	}
	_, err = evaluateMCPProgramRequest(mcpProgramRequest{Program: toolExe, Args: []string{"--flag"}, Cwd: work})
	assertMCPProgramRefusal(t, err, 12, reasonPolicyDenied, "does not allow caller arguments")

	// Junction escape is caught by fsx.Within -> outside-folder.
	_, err = evaluateMCPProgramRequest(mcpProgramRequest{Program: "git", Cwd: filepath.Join(work, "escape")})
	assertMCPProgramRefusal(t, err, 12, reasonOutsideFolder, "git-ok")

	// Direct outside folder -> outside-folder.
	_, err = evaluateMCPProgramRequest(mcpProgramRequest{Program: "git", Cwd: other})
	assertMCPProgramRefusal(t, err, 12, reasonOutsideFolder, "git-ok")

	// Wildcard allow rule is ignored in approved-list mode.
	_, err = evaluateMCPProgramRequest(mcpProgramRequest{Program: "gofmt.exe", Cwd: work})
	assertMCPProgramRefusal(t, err, 12, reasonPolicyDenied, "not approved")

	// Unlisted program is denied.
	_, err = evaluateMCPProgramRequest(mcpProgramRequest{Program: "notepad.exe", Cwd: work})
	assertMCPProgramRefusal(t, err, 12, reasonPolicyDenied, "not approved")

	// Explicit deny rule always wins in approved-list mode.
	_, err = evaluateMCPProgramRequest(mcpProgramRequest{Program: "cmd", Cwd: work})
	assertMCPProgramRefusal(t, err, 12, reasonPolicyDenied, "deny-cmd")
}

func TestMcpProgramPolicyRulesOrderAndFolders(t *testing.T) {
	allowedRoot := t.TempDir()
	subWork := filepath.Join(allowedRoot, "repo")
	if err := os.MkdirAll(subWork, 0o700); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	makeJunction(t, filepath.Join(allowedRoot, "link-out"), outside)

	// Fake executable and symlink/junction alias pointing to a denied executable name.
	denyDir := t.TempDir()
	realBad := filepath.Join(denyDir, "badtool.exe")
	if err := os.WriteFile(realBad, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	makeJunction(t, filepath.Join(allowedRoot, "alias-dir"), denyDir)

	k := testMCPProgramKey(t, "rules")
	if err := k.SetStringsValue("AllowedFolders", []string{allowedRoot}); err != nil {
		t.Fatal(err)
	}
	// Tie-break test: order 10 "a-deny" beats order 10 "z-allow".
	testMCPProgramAddRule(t, k, "z-allow", "allow", "alpha.exe", 10, true, nil, 0)
	testMCPProgramAddRule(t, k, "a-deny", "deny", "alpha.exe", 10, true, nil, 0)
	// Earlier allow beats later deny.
	testMCPProgramAddRule(t, k, "allow-first", "allow", "beta*", 20, true, []string{allowedRoot}, 0)
	testMCPProgramAddRule(t, k, "deny-later", "deny", "beta*", 30, true, nil, 0)
	// Folder-scoped deny inside subWork only.
	testMCPProgramAddRule(t, k, "deny-in-sub", "deny", "gamma.exe", 40, true, []string{subWork}, 0)
	testMCPProgramAddRule(t, k, "allow-gamma", "allow", "gamma.exe", 50, true, []string{allowedRoot}, 0)
	// Rule-level and root AllowedFolders junction escape checks without a shadowing deny rule.
	testMCPProgramAddRule(t, k, "allow-delta", "allow", "delta.exe", 45, true, []string{allowedRoot}, 0)
	testMCPProgramAddRule(t, k, "allow-epsilon", "allow", "epsilon.exe", 46, true, nil, 0)
	// Deny by real basename catches alias resolved through junction.
	testMCPProgramAddRule(t, k, "deny-bad", "deny", "badtool.exe", 60, true, nil, 0)
	testMCPProgramAddRule(t, k, "allow-all-exe", "allow", "*.exe", 70, true, []string{allowedRoot}, 0)

	// Tie-break deny beats allow.
	_, err := evaluateMCPProgramRequest(mcpProgramRequest{Program: "alpha.exe", Cwd: allowedRoot})
	assertMCPProgramRefusal(t, err, 12, reasonPolicyDenied, "a-deny")

	// Earlier allow wins over later deny.
	dec, err := evaluateMCPProgramRequest(mcpProgramRequest{Program: "beta-runner.exe", Cwd: subWork})
	if err != nil || dec.MatchedRule != "allow-first" {
		t.Fatalf("expected allow-first, got dec=%+v err=%v", dec, err)
	}

	// Folder-scoped deny blocks subWork but allows sibling allowedRoot.
	_, err = evaluateMCPProgramRequest(mcpProgramRequest{Program: "gamma.exe", Cwd: subWork})
	assertMCPProgramRefusal(t, err, 12, reasonPolicyDenied, "deny-in-sub")
	dec, err = evaluateMCPProgramRequest(mcpProgramRequest{Program: "gamma.exe", Cwd: allowedRoot})
	if err != nil || dec.MatchedRule != "allow-gamma" {
		t.Fatalf("expected allow-gamma, got dec=%+v err=%v", dec, err)
	}

	// Outside allow-first's folder, beta.exe falls through to deny-later.
	_, err = evaluateMCPProgramRequest(mcpProgramRequest{Program: "beta.exe", Cwd: filepath.Join(allowedRoot, "link-out")})
	assertMCPProgramRefusal(t, err, 12, reasonPolicyDenied, "deny-later")

	// Junction escape from rule Folders and root AllowedFolders is rejected as outside-folder via fsx.Within.
	_, err = evaluateMCPProgramRequest(mcpProgramRequest{Program: "delta.exe", Cwd: filepath.Join(allowedRoot, "link-out")})
	assertMCPProgramRefusal(t, err, 12, reasonOutsideFolder, "allow-delta")
	_, err = evaluateMCPProgramRequest(mcpProgramRequest{Program: "epsilon.exe", Cwd: filepath.Join(allowedRoot, "link-out")})
	assertMCPProgramRefusal(t, err, 12, reasonOutsideFolder, "AllowedFolders")

	// Program accessed via junction resolving to denied basename is denied.
	_, err = evaluateMCPProgramRequest(mcpProgramRequest{Program: filepath.Join(allowedRoot, "alias-dir", "badtool.exe"), Cwd: allowedRoot})
	assertMCPProgramRefusal(t, err, 12, reasonPolicyDenied, "deny-bad")

	// Default deny when no rule matches.
	_, err = evaluateMCPProgramRequest(mcpProgramRequest{Program: "unmatched.com", Cwd: allowedRoot})
	assertMCPProgramRefusal(t, err, 12, reasonPolicyDenied, "default")
}

func TestMcpProgramPolicyFullLocal(t *testing.T) {
	allowedRoot := t.TempDir()
	outside := t.TempDir()
	makeJunction(t, filepath.Join(allowedRoot, "escape"), outside)

	k := testMCPProgramKey(t, "full-local")
	testMCPProgramAddRule(t, k, "deny-format", "deny", "format.com", 10, true, nil, 0)

	// Without root AllowedFolders, any program/folder succeeds unless explicitly denied.
	dec, err := evaluateMCPProgramRequest(mcpProgramRequest{Program: "arbitrary.exe", Args: []string{"-a"}, Cwd: outside})
	if err != nil || dec.Mode != mcpProgramModeFullLocal {
		t.Fatalf("expected full-local allow, got dec=%+v err=%v", dec, err)
	}

	// Explicit deny rule still applies in full-local.
	_, err = evaluateMCPProgramRequest(mcpProgramRequest{Program: "format.com", Cwd: outside})
	assertMCPProgramRefusal(t, err, 12, reasonPolicyDenied, "deny-format")

	// Root AllowedFolders is enforced when configured, including junction escapes.
	if err := k.SetStringsValue("AllowedFolders", []string{allowedRoot}); err != nil {
		t.Fatal(err)
	}
	if _, err := evaluateMCPProgramRequest(mcpProgramRequest{Program: "arbitrary.exe", Cwd: allowedRoot}); err != nil {
		t.Fatalf("expected allow in root, got %v", err)
	}
	_, err = evaluateMCPProgramRequest(mcpProgramRequest{Program: "arbitrary.exe", Cwd: filepath.Join(allowedRoot, "escape")})
	assertMCPProgramRefusal(t, err, 12, reasonOutsideFolder, "AllowedFolders")
}

func TestMcpProgramPolicyInputValidation(t *testing.T) {
	cwd := t.TempDir()
	testMCPProgramKey(t, "full-local")

	// Literal spaces and shell special characters are accepted verbatim.
	specialArgs := []string{
		"two words with spaces",
		`& | < > ; $ ` + "`" + ` " ' ( ) { } % ^ * ? !`,
		`C:\Program Files\My App\data.json`,
	}
	dec, err := evaluateMCPProgramRequest(mcpProgramRequest{
		Program:        "echo.exe",
		Args:           specialArgs,
		Cwd:            cwd,
		Env:            map[string]string{"FOO_BAR": "hello world", "WITH_TAB": "a\tb"},
		SecretEnv:      []string{"API_TOKEN", "DB_PASS"},
		Timeout:        "30s",
		SilenceTimeout: "10s",
	})
	if err != nil {
		t.Fatalf("expected valid request, got %v", err)
	}
	if len(dec.Args) != len(specialArgs) || dec.Args[1] != specialArgs[1] {
		t.Fatalf("args were altered: %q", dec.Args)
	}
	if dec.Timeout != 30*time.Second || dec.SilenceTimeout != 10*time.Second {
		t.Fatalf("unexpected timeouts: %v / %v", dec.Timeout, dec.SilenceTimeout)
	}

	// Program rejections.
	for _, bad := range []string{"", "   ", "bad\x00prog", "bad\nprog", "bad\rprog", string([]byte{0xff}), strings.Repeat("a", mcpProgramMaxProgramChars+1)} {
		_, err := evaluateMCPProgramRequest(mcpProgramRequest{Program: bad, Cwd: cwd})
		assertMCPProgramRefusal(t, err, 10, reasonBadArgument)
	}

	// Argument rejections: NUL, control chars, invalid UTF-8, count, single length, total length.
	for _, bad := range []string{"a\x00b", "a\nb", "a\rb", "a\x07b", "a\x1bb", string([]byte{0xff}), strings.Repeat("x", mcpProgramMaxArgChars+1)} {
		_, err := evaluateMCPProgramRequest(mcpProgramRequest{Program: "ok.exe", Args: []string{bad}, Cwd: cwd})
		assertMCPProgramRefusal(t, err, 10, reasonBadArgument)
	}
	tooMany := make([]string, mcpProgramMaxArgs+1)
	_, err = evaluateMCPProgramRequest(mcpProgramRequest{Program: "ok.exe", Args: tooMany, Cwd: cwd})
	assertMCPProgramRefusal(t, err, 10, reasonBadArgument)

	bigChunk := strings.Repeat("z", mcpProgramMaxArgChars)
	_, err = evaluateMCPProgramRequest(mcpProgramRequest{Program: "ok.exe", Args: []string{bigChunk, bigChunk, bigChunk, bigChunk, "z"}, Cwd: cwd})
	assertMCPProgramRefusal(t, err, 10, reasonBadArgument)

	// Cwd rejections.
	for _, bad := range []string{`relative\dir`, cwd + "\x00x", cwd + "\nx"} {
		_, err := evaluateMCPProgramRequest(mcpProgramRequest{Program: "ok.exe", Cwd: bad})
		assertMCPProgramRefusal(t, err, 10, reasonBadArgument)
	}

	// Env rejections.
	for _, badEnv := range []map[string]string{
		{"BAD=KEY": "1"},
		{"BAD KEY": "1"},
		{"": "1"},
		{"FOO": "1", "foo": "2"},
		{"OK": "bad\x00val"},
		{"OK": "bad\nval"},
	} {
		_, err := evaluateMCPProgramRequest(mcpProgramRequest{Program: "ok.exe", Cwd: cwd, Env: badEnv})
		assertMCPProgramRefusal(t, err, 10, reasonBadArgument)
	}

	// SecretEnv rejections: KEY=VALUE, invalid name, duplicate, overlap with env.
	for _, badSec := range [][]string{
		{"TOKEN=secretvalue"},
		{"BAD NAME"},
		{"DUP", "dup"},
	} {
		_, err := evaluateMCPProgramRequest(mcpProgramRequest{Program: "ok.exe", Cwd: cwd, SecretEnv: badSec})
		assertMCPProgramRefusal(t, err, 10, reasonBadArgument)
	}
	_, err = evaluateMCPProgramRequest(mcpProgramRequest{
		Program:   "ok.exe",
		Cwd:       cwd,
		Env:       map[string]string{"SHARED": "public"},
		SecretEnv: []string{"shared"},
	})
	assertMCPProgramRefusal(t, err, 10, reasonBadArgument, "both env and secretEnv")

	// Duration rejections.
	for _, req := range []mcpProgramRequest{
		{Program: "ok.exe", Cwd: cwd, Timeout: "notaduration"},
		{Program: "ok.exe", Cwd: cwd, Timeout: "0s"},
		{Program: "ok.exe", Cwd: cwd, Timeout: "2h"},
		{Program: "ok.exe", Cwd: cwd, TimeoutDur: -time.Second},
		{Program: "ok.exe", Cwd: cwd, Timeout: "10s", SilenceTimeout: "20s"},
		{Program: "ok.exe", Cwd: cwd, SilenceTimeout: "2h"},
	} {
		_, err := evaluateMCPProgramRequest(req)
		assertMCPProgramRefusal(t, err, 10, reasonBadArgument)
	}
}

func TestMcpProgramPolicyNoRegistryWritesOrEagerInit(t *testing.T) {
	data, err := os.ReadFile("mcp_program_policy.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(data)
	for _, forbidden := range []string{
		"CreateKey",
		"SetStringValue",
		"SetStringsValue",
		"SetDWordValue",
		"DeleteKey",
		"DeleteValue",
		"func init(",
		"regexp.MustCompile",
	} {
		if strings.Contains(src, forbidden) {
			t.Errorf("mcp_program_policy.go must not contain %q", forbidden)
		}
	}
}
