//go:build windows

package main

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func assertNoUninstallOrDowngradeArgs(t *testing.T, args []string) {
	t.Helper()
	assertNoForbiddenADBSubcommand(t, args)
	for _, tok := range args {
		low := strings.ToLower(strings.TrimSpace(tok))
		if low == "uninstall" || low == "-d" {
			t.Fatalf("forbidden uninstall/downgrade adb argument in %v", args)
		}
		if strings.Contains(low, "pm uninstall") || strings.Contains(low, "pm clear") {
			t.Fatalf("forbidden pm uninstall/clear in %v", args)
		}
	}
}

func TestADBPkg_ListVersionsFilteringAndLimit(t *testing.T) {
	host := remoteHost{Name: "pixel8", Kind: remoteHostKindAndroid, Serial: "SER-1"}
	allResp := strings.Join([]string{
		"__FD_PKG_SEC__:scope",
		"package:com.example.alpha",
		"package:com.example.BetaApp",
		"package:com.android.settings",
		"package:com.example.noversion",
		"__FD_PKG_RC__:0",
		"__FD_PKG_SEC__:system",
		"package:com.android.settings",
		"__FD_PKG_SEC__:versions",
		"Packages:",
		"  Package [com.example.alpha] (1111):",
		"    userId=10101",
		"    versionCode=42 minSdk=24 targetSdk=34",
		"    versionName=1.2.3",
		"    pkgFlags=[ HAS_CODE ALLOW_CLEAR_USER_DATA ]",
		"  Package [com.example.BetaApp] (2222):",
		"    versionCode=100 minSdk=26 targetSdk=35",
		"    versionName=2.0.0-beta 1",
		"    pkgFlags=[ HAS_CODE ]",
		"  Package [com.android.settings] (3333):",
		"    versionCode=34 minSdk=34 targetSdk=34",
		"    versionName=14",
		"    pkgFlags=[ SYSTEM HAS_CODE UPDATED_SYSTEM_APP ]",
		"",
		"Hidden system packages:",
		"  Package [com.android.settings] (dead):",
		"    versionCode=30 minSdk=30 targetSdk=30",
		"    versionName=11-old",
		"    pkgFlags=[ SYSTEM ]",
		"",
	}, "\n")

	var lastScript string
	r := &adbRunner{
		LookPath: func(string) (string, error) { return "adb.exe", nil },
		Sentinel: func() string { return testADBSentinel },
		Exec: func(_ context.Context, _ string, args []string) (adbExecResult, error) {
			assertNoUninstallOrDowngradeArgs(t, args)
			expanded := expandExecOutTestArgs(t, args)
			if len(expanded) >= 6 && expanded[2] == "exec-out" && expanded[3] == "sh" && expanded[4] == "-c" {
				lastScript = unquotePosixTestArg(expanded[5])
				if strings.Contains(lastScript, "pm list packages -3") {
					return wrapSentinel([]byte(strings.Join([]string{
						"__FD_PKG_SEC__:scope",
						"package:com.example.alpha",
						"package:com.example.BetaApp",
						"__FD_PKG_RC__:0",
						"__FD_PKG_SEC__:versions",
						"Packages:",
						"  Package [com.example.alpha] (1111):",
						"    versionCode=42 minSdk=24 targetSdk=34",
						"    versionName=1.2.3",
						"  Package [com.example.BetaApp] (2222):",
						"    versionCode=100 minSdk=26 targetSdk=35",
						"    versionName=2.0.0-beta 1",
					}, "\n")), 0), nil
				}
				if strings.Contains(lastScript, "pm list packages -s") && !strings.Contains(lastScript, "__FD_PKG_SEC__:system") {
					return wrapSentinel([]byte(strings.Join([]string{
						"__FD_PKG_SEC__:scope",
						"package:com.android.settings",
						"__FD_PKG_RC__:0",
						"__FD_PKG_SEC__:versions",
						"Packages:",
						"  Package [com.android.settings] (3333):",
						"    versionCode=34 minSdk=34 targetSdk=34",
						"    versionName=14",
					}, "\n")), 0), nil
				}
				return wrapSentinel([]byte(allResp), 0), nil
			}
			t.Fatalf("unexpected adb call: %v", expanded)
			return adbExecResult{}, nil
		},
	}

	t.Run("all packages preserve live version and system flags", func(t *testing.T) {
		ans := r.packages(context.Background(), host, nil)
		assertJSONEnvelopeHost(t, ans, "pixel8", adbPackagesCommandName)
		if ans.ExitCode != 0 || ans.Verdict != string(VerdictDone) {
			t.Fatalf("unexpected answer: %+v", ans)
		}
		pkgs := ans.Data["packages"].([]androidPackageInfo)
		if len(pkgs) != 4 || ans.Data["count"] != 4 || ans.Data["totalMatched"] != 4 {
			t.Fatalf("got %d packages: %+v", len(pkgs), ans.Data)
		}
		if pkgs[0].Package != "com.android.settings" || pkgs[0].VersionName != "14" || pkgs[0].VersionCode == nil || *pkgs[0].VersionCode != 34 || pkgs[0].System == nil || !*pkgs[0].System {
			t.Fatalf("settings row wrong (hidden package must not overwrite live version): %+v", pkgs[0])
		}
		if pkgs[1].Package != "com.example.BetaApp" || pkgs[1].VersionName != "2.0.0-beta 1" || pkgs[1].VersionCode == nil || *pkgs[1].VersionCode != 100 || pkgs[1].System == nil || *pkgs[1].System {
			t.Fatalf("BetaApp row wrong: %+v", pkgs[1])
		}
		if pkgs[3].Package != "com.example.noversion" || pkgs[3].VersionName != "" || pkgs[3].VersionCode != nil || pkgs[3].System == nil || *pkgs[3].System {
			t.Fatalf("noversion row wrong: %+v", pkgs[3])
		}
	})

	t.Run("third-party filter uses -3 and marks system false", func(t *testing.T) {
		ans := r.packages(context.Background(), host, rawArgs(t, map[string]interface{}{"third-party": true}))
		assertJSONEnvelopeHost(t, ans, "pixel8", adbPackagesCommandName)
		if ans.ExitCode != 0 || ans.Data["scope"] != "third-party" {
			t.Fatalf("unexpected answer: %+v", ans)
		}
		if !strings.Contains(lastScript, "pm list packages -3") {
			t.Fatalf("expected pm list packages -3, got %q", lastScript)
		}
		pkgs := ans.Data["packages"].([]androidPackageInfo)
		if len(pkgs) != 2 || pkgs[0].System == nil || *pkgs[0].System {
			t.Fatalf("unexpected third-party rows: %+v", pkgs)
		}
	})

	t.Run("system filter uses -s and marks system true", func(t *testing.T) {
		ans := r.packages(context.Background(), host, rawArgs(t, map[string]interface{}{"system": true}))
		assertJSONEnvelopeHost(t, ans, "pixel8", adbPackagesCommandName)
		if ans.ExitCode != 0 || ans.Data["scope"] != "system" {
			t.Fatalf("unexpected answer: %+v", ans)
		}
		if !strings.Contains(lastScript, "pm list packages -s") {
			t.Fatalf("expected pm list packages -s, got %q", lastScript)
		}
		pkgs := ans.Data["packages"].([]androidPackageInfo)
		if len(pkgs) != 1 || pkgs[0].Package != "com.android.settings" || pkgs[0].System == nil || !*pkgs[0].System {
			t.Fatalf("unexpected system rows: %+v", pkgs)
		}
	})

	t.Run("name filter is case-insensitive and limit truncates", func(t *testing.T) {
		ans := r.packages(context.Background(), host, rawArgs(t, map[string]interface{}{
			"name":  "BETA",
			"limit": 1,
		}))
		assertJSONEnvelopeHost(t, ans, "pixel8", adbPackagesCommandName)
		pkgs := ans.Data["packages"].([]androidPackageInfo)
		if len(pkgs) != 1 || pkgs[0].Package != "com.example.BetaApp" {
			t.Fatalf("name filter failed: %+v", pkgs)
		}

		limAns := r.packages(context.Background(), host, rawArgs(t, map[string]interface{}{"limit": 2}))
		assertJSONEnvelopeHost(t, limAns, "pixel8", adbPackagesCommandName)
		limPkgs := limAns.Data["packages"].([]androidPackageInfo)
		if len(limPkgs) != 2 || limAns.Data["totalMatched"] != 4 || limAns.Data["truncated"] != true || limAns.Data["dropped"] != 2 {
			t.Fatalf("limit truncation metadata wrong: %+v", limAns.Data)
		}
	})
}

func TestADBPkg_ArgValidationAndForbiddenOptions(t *testing.T) {
	host := remoteHost{Name: "pixel8", Kind: remoteHostKindAndroid, Serial: "SER-1"}
	execCalled := false
	r := &adbRunner{
		LookPath: func(string) (string, error) { return "adb.exe", nil },
		Exec: func(context.Context, string, []string) (adbExecResult, error) {
			execCalled = true
			return adbExecResult{}, nil
		},
	}

	cases := []struct {
		name     string
		args     map[string]interface{}
		wantCode int
	}{
		{"uninstall refused", map[string]interface{}{"uninstall": "com.example.app"}, 10},
		{"uninstall false refused", map[string]interface{}{"uninstall": false}, 10},
		{"clear-data refused", map[string]interface{}{"clear-data": "com.example.app"}, 10},
		{"clearData refused", map[string]interface{}{"clearData": true}, 10},
		{"clear refused", map[string]interface{}{"clear": true}, 10},
		{"downgrade refused", map[string]interface{}{"downgrade": true}, 10},
		{"third-party and system together", map[string]interface{}{"third-party": true, "system": true}, 10},
		{"limit zero", map[string]interface{}{"limit": 0}, 10},
		{"limit negative", map[string]interface{}{"limit": -3}, 10},
		{"install with name", map[string]interface{}{"install": `C:\tmp\app.apk`, "name": "foo"}, 10},
		{"install with limit", map[string]interface{}{"install": `C:\tmp\app.apk`, "limit": 5}, 10},
		{"install empty", map[string]interface{}{"install": "   "}, 10},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ans := r.packages(context.Background(), host, rawArgs(t, tc.args))
			assertJSONEnvelopeHost(t, ans, "pixel8", adbPackagesCommandName)
			if ans.ExitCode != tc.wantCode {
				t.Fatalf("got exitCode=%d, want %d: %+v", ans.ExitCode, tc.wantCode, ans)
			}
			if execCalled {
				t.Fatal("adb Exec must not be called for invalid or forbidden arguments")
			}
		})
	}

	// Non-Android host rejected.
	sshAns := r.packages(context.Background(), remoteHost{Name: "winbox", Kind: "ssh"}, nil)
	assertJSONEnvelopeHost(t, sshAns, "winbox", adbPackagesCommandName)
	if sshAns.ExitCode != 10 {
		t.Fatalf("expected exit 10 for ssh host, got %+v", sshAns)
	}
}

func TestADBPkg_LocalAPKValidation(t *testing.T) {
	host := remoteHost{Name: "pixel8", Kind: remoteHostKindAndroid, Serial: "SER-1"}
	dir := t.TempDir()
	txtFile := filepath.Join(dir, "app.txt")
	if err := os.WriteFile(txtFile, []byte("not apk"), 0o600); err != nil {
		t.Fatal(err)
	}
	subDir := filepath.Join(dir, "folder.apk")
	if err := os.Mkdir(subDir, 0o700); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(dir, "missing.apk")

	execCalled := false
	r := &adbRunner{
		LookPath: func(string) (string, error) { return "adb.exe", nil },
		Exec: func(context.Context, string, []string) (adbExecResult, error) {
			execCalled = true
			return adbExecResult{}, nil
		},
	}

	cases := []struct {
		name     string
		path     string
		wantCode int
	}{
		{"missing apk", missing, 11},
		{"directory named apk", subDir, 10},
		{"non-apk extension", txtFile, 10},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ans := r.packages(context.Background(), host, rawArgs(t, map[string]interface{}{"install": tc.path}))
			assertJSONEnvelopeHost(t, ans, "pixel8", adbPackagesCommandName)
			if ans.ExitCode != tc.wantCode {
				t.Fatalf("got exitCode=%d, want %d: %+v", ans.ExitCode, tc.wantCode, ans)
			}
			if execCalled {
				t.Fatal("adb Exec must not be called for invalid local APK path")
			}
		})
	}
}

func TestADBPkg_InstallUpdateSuccessAndHistory(t *testing.T) {
	stateDir := setupTempStateDir(t)
	host := remoteHost{Name: "pixel8", Kind: remoteHostKindAndroid, Serial: "SER-1"}
	apkPath := filepath.Join(t.TempDir(), "demo.apk")
	if err := os.WriteFile(apkPath, []byte("PK\x03\x04dummy"), 0o600); err != nil {
		t.Fatal(err)
	}

	var calls [][]string
	r := &adbRunner{
		LookPath: func(string) (string, error) { return "adb.exe", nil },
		Exec: func(_ context.Context, _ string, args []string) (adbExecResult, error) {
			assertNoUninstallOrDowngradeArgs(t, args)
			calls = append(calls, slices.Clone(args))
			return adbExecResult{
				Stdout:   []byte("Performing Streamed Install\nSuccess\n"),
				ExitCode: 0,
			}, nil
		},
	}

	ans := r.packages(context.Background(), host, rawArgs(t, map[string]interface{}{"install": apkPath}))
	assertJSONEnvelopeHost(t, ans, "pixel8", adbPackagesCommandName)
	if ans.ExitCode != 0 || ans.Verdict != string(VerdictDone) || ans.Status != "done" {
		t.Fatalf("unexpected success answer: %+v", ans)
	}
	if ans.Data["installed"] != true || ans.Data["dataPreserved"] != true || ans.Data["apk"] != apkPath {
		t.Fatalf("unexpected success data: %+v", ans.Data)
	}
	if len(calls) != 1 || !slices.Equal(calls[0], []string{"-s", "SER-1", "install", "-r", apkPath}) {
		t.Fatalf("expected strictly [ -s SER-1 install -r <apk> ], got %v", calls)
	}

	entries := readTestHistoryEntries(t, stateDir)
	if len(entries) != 1 {
		t.Fatalf("expected 1 history entry, got %d: %+v", len(entries), entries)
	}
	if entries[0].Host != "pixel8" || entries[0].Target != apkPath || entries[0].Operation != "install" || entries[0].ExitCode != 0 {
		t.Fatalf("unexpected history entry: %+v", entries[0])
	}

	// Respect adbWriteOptions.NoHistory.
	noHistAns := r.packages(context.Background(), host, rawArgs(t, map[string]interface{}{"install": apkPath}), adbWriteOptions{NoHistory: true})
	if noHistAns.ExitCode != 0 {
		t.Fatalf("noHistory install failed: %+v", noHistAns)
	}
	if after := readTestHistoryEntries(t, stateDir); len(after) != 1 {
		t.Fatalf("adbWriteOptions.NoHistory wrote history: got %d entries", len(after))
	}

	// Respect global noHistoryFlag.
	noHistoryFlag = true
	globNoHistAns := r.packages(context.Background(), host, rawArgs(t, map[string]interface{}{"install": apkPath}))
	if globNoHistAns.ExitCode != 0 {
		t.Fatalf("global noHistoryFlag install failed: %+v", globNoHistAns)
	}
	if after := readTestHistoryEntries(t, stateDir); len(after) != 1 {
		t.Fatalf("global noHistoryFlag wrote history: got %d entries", len(after))
	}
}

func TestADBPkg_InstallSignatureMismatchDowngradeAndUnknownDrop(t *testing.T) {
	stateDir := setupTempStateDir(t)
	host := remoteHost{Name: "pixel8", Kind: remoteHostKindAndroid, Serial: "SER-1"}
	apkPath := filepath.Join(t.TempDir(), "update.apk")
	if err := os.WriteFile(apkPath, []byte("PK\x03\x04dummy"), 0o600); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name       string
		stdout     string
		stderr     string
		exitCode   int
		execErr    error
		wantExit   int
		wantStatus string
		wantReason string
		wantPhrase string
		wantDrop   bool
	}{
		{
			name:       "update incompatible exit 0",
			stdout:     "Performing Streamed Install\nFailure [INSTALL_FAILED_UPDATE_INCOMPATIBLE: Signatures do not match previously installed version; ignoring!]\n",
			exitCode:   0,
			wantExit:   1,
			wantStatus: "defect",
			wantReason: reasonADBSignatureMismatch,
			wantPhrase: "never uninstalls or clears app data",
		},
		{
			name:       "shared user incompatible",
			stderr:     "adb: failed to install update.apk: Failure [INSTALL_FAILED_SHARED_USER_INCOMPATIBLE: Package couldn't be installed]",
			exitCode:   1,
			wantExit:   1,
			wantStatus: "defect",
			wantReason: reasonADBSignatureMismatch,
			wantPhrase: "signature mismatch",
		},
		{
			name:       "inconsistent certificates",
			stderr:     "adb: failed to install update.apk: Failure [INSTALL_PARSE_FAILED_INCONSISTENT_CERTIFICATES: mismatch]",
			exitCode:   1,
			wantExit:   1,
			wantStatus: "defect",
			wantReason: reasonADBSignatureMismatch,
			wantPhrase: "signature mismatch",
		},
		{
			name:       "version downgrade",
			stderr:     "adb: failed to install update.apk: Failure [INSTALL_FAILED_VERSION_DOWNGRADE: Package downgrade detected]",
			exitCode:   1,
			wantExit:   1,
			wantStatus: "defect",
			wantReason: reasonADBVersionDowngrade,
			wantPhrase: "version downgrade",
		},
		{
			name:       "mid-install drop via runner error",
			execErr:    &adbError{Kind: adbErrTransportDrop, Serial: "SER-1", Message: "lost connection"},
			wantExit:   15,
			wantStatus: "unknown",
			wantReason: reasonRemoteConnectionLost,
			wantDrop:   true,
		},
		{
			name:       "mid-install drop via stderr exit 1",
			stderr:     "adb: failed to install update.apk: error: closed",
			exitCode:   1,
			wantExit:   15,
			wantStatus: "unknown",
			wantReason: reasonRemoteConnectionLost,
			wantDrop:   true,
		},
		{
			name:       "exit 0 without Success",
			stdout:     "Performing Streamed Install\n",
			exitCode:   0,
			wantExit:   2,
			wantStatus: "not-proven",
			wantReason: reasonADBInstallUnconfirm,
			wantPhrase: "without reporting Success",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			execCalls := 0
			r := &adbRunner{
				LookPath: func(string) (string, error) { return "adb.exe", nil },
				Exec: func(_ context.Context, _ string, args []string) (adbExecResult, error) {
					execCalls++
					assertNoUninstallOrDowngradeArgs(t, args)
					return adbExecResult{
						Stdout:   []byte(tc.stdout),
						Stderr:   []byte(tc.stderr),
						ExitCode: tc.exitCode,
					}, tc.execErr
				},
			}

			ans := r.packages(context.Background(), host, rawArgs(t, map[string]interface{}{"install": apkPath}))
			assertJSONEnvelopeHost(t, ans, "pixel8", adbPackagesCommandName)
			if execCalls != 1 {
				t.Fatalf("expected exactly 1 adb call (no uninstall, no retry), got %d", execCalls)
			}
			if ans.ExitCode != tc.wantExit || ans.Status != tc.wantStatus || ans.Reason != tc.wantReason {
				t.Fatalf("got (exit=%d status=%q reason=%q), want (exit=%d status=%q reason=%q); msg=%q",
					ans.ExitCode, ans.Status, ans.Reason, tc.wantExit, tc.wantStatus, tc.wantReason, ans.Message)
			}
			if tc.wantDrop {
				if ans.Data["retried"] != false || ans.Data["remoteState"] != remoteStateUnknown {
					t.Fatalf("unknown drop metadata wrong: %+v", ans.Data)
				}
				if ans.Next == nil || ans.Next.Retryable {
					t.Fatalf("unknown drop must not be retryable: %+v", ans.Next)
				}
			} else if !strings.Contains(strings.ToLower(ans.Message), strings.ToLower(tc.wantPhrase)) {
				t.Fatalf("message %q missing %q", ans.Message, tc.wantPhrase)
			}
		})
	}

	// All 7 install outcomes recorded local history with host attribution.
	entries := readTestHistoryEntries(t, stateDir)
	if len(entries) != len(cases) {
		t.Fatalf("expected %d history entries, got %d", len(cases), len(entries))
	}
	for i, e := range entries {
		if e.Host != "pixel8" || e.Operation != "install" || e.Target != apkPath {
			t.Fatalf("history[%d] missing host/target attribution: %+v", i, e)
		}
	}
}

func TestADBPkg_DefenseInDepthUninstallRefused(t *testing.T) {
	cases := [][]string{
		{"uninstall", "com.example.app"},
		{"UNINSTALL", "com.example.app"},
		{"-s", "emulator-5554", "uninstall", "com.example.app"},
		{"-P", "5037", "--", "uninstall", "com.example.app"},
	}
	for _, args := range cases {
		if err := adbCheckAllowedArgs(args); !isADBErrorKind(err, adbErrCommandFailed) {
			t.Fatalf("adbCheckAllowedArgs(%v) = %v, want adbErrCommandFailed", args, err)
		} else if !strings.Contains(strings.ToLower(err.Error()), "never uninstalls") {
			t.Fatalf("adbCheckAllowedArgs(%v) message %q missing rationale", args, err.Error())
		}

		execCalled := false
		r := &adbRunner{
			LookPath: func(string) (string, error) { return "adb.exe", nil },
			Exec: func(context.Context, string, []string) (adbExecResult, error) {
				execCalled = true
				return adbExecResult{}, nil
			},
		}
		if _, err := r.exec(context.Background(), args); !isADBErrorKind(err, adbErrCommandFailed) {
			t.Fatalf("r.exec(%v) = %v, want adbErrCommandFailed", args, err)
		}
		if execCalled {
			t.Fatalf("r.exec(%v) invoked Exec instead of refusing uninstall", args)
		}
	}
}
