//go:build windows

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"filedo/statedir"
)

type fakeADBProbeEntry struct {
	Resolved string
	Exists   bool
	Kind     string
	IsLink   bool
	Err      string
}

func respondCanonicalProbe(args []string, mapFn func(q string) fakeADBProbeEntry) adbExecResult {
	var parts []string
	for _, a := range args {
		q := unquotePosixTestArg(a)
		e := mapFn(q)
		if e.Err != "" {
			parts = append(parts, "ERR", e.Err)
			continue
		}
		resolved := e.Resolved
		if resolved == "" {
			resolved, _ = normalizeAndroidSharedPath(q)
			if resolved == "" {
				resolved = q
			}
		}
		existsStr := "0"
		if e.Exists {
			existsStr = "1"
		}
		kind := e.Kind
		if kind == "" {
			if e.Exists {
				kind = "file"
			} else {
				kind = "none"
			}
		}
		linkStr := "0"
		if e.IsLink {
			linkStr = "1"
		}
		parts = append(parts, "OK", resolved, existsStr, kind, linkStr)
	}
	return wrapSentinel(nulJoin(parts...), 0)
}

func setupTempStateDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv(statedir.EnvOverride, dir)
	savedNoHist := noHistoryFlag
	noHistoryFlag = false
	t.Cleanup(func() { noHistoryFlag = savedNoHist })
	return dir
}

func readTestHistoryEntries(t *testing.T, stateDir string) []HistoryEntry {
	t.Helper()
	histPath := filepath.Join(stateDir, "history.json")
	entries, err := readMergedHistory(histPath)
	if err != nil {
		t.Fatalf("readMergedHistory: %v", err)
	}
	return entries
}

func TestADBWrite_ClassifyEndpoint(t *testing.T) {
	host := "pixel8"
	cases := []struct {
		raw      string
		wantKind adbEndpointKind
		wantErr  bool
	}{
		{"/sdcard/Download/a.txt", adbEndpointAndroid, false},
		{"run-as:com.example.app/files/db.sqlite", adbEndpointAndroid, false},
		{"RUN-AS:com.example.app", adbEndpointAndroid, false},
		{`C:\temp\a.txt`, adbEndpointLocal, false},
		{"C:/temp/a.txt", adbEndpointLocal, false},
		{`\\server\share\a.txt`, adbEndpointLocal, false},
		{`local:sub\file.txt`, adbEndpointLocal, false},
		{"relative/file.txt", adbEndpointInvalid, true},
		{"file.txt", adbEndpointInvalid, true},
		{"./file.txt", adbEndpointInvalid, true},
		{"C:rel.txt", adbEndpointInvalid, true},
		{"local:", adbEndpointInvalid, true},
		{"", adbEndpointInvalid, true},
	}
	for _, tc := range cases {
		ep, err := classifyADBEndpoint(host, tc.raw)
		if tc.wantErr {
			if err == nil {
				t.Errorf("classifyADBEndpoint(%q) succeeded (%+v), want error", tc.raw, ep)
				continue
			}
			if failureExitCode(err) != 10 {
				t.Errorf("classifyADBEndpoint(%q) exitCode=%d, want 10 (err=%v)", tc.raw, failureExitCode(err), err)
			}
			continue
		}
		if err != nil {
			t.Errorf("classifyADBEndpoint(%q) err=%v, want kind=%v", tc.raw, err, tc.wantKind)
			continue
		}
		if ep.Kind != tc.wantKind {
			t.Errorf("classifyADBEndpoint(%q) kind=%v, want %v", tc.raw, ep.Kind, tc.wantKind)
		}
	}
}

func TestADBWrite_SharedStorageBoundaryAndSymlinkEscape(t *testing.T) {
	stateDir := setupTempStateDir(t)
	_ = stateDir
	host := makeTestADBHost()

	refusedTargets := []string{
		"/sdcard",
		"/sdcard/",
		"/storage/emulated/0",
		"/storage/emulated/0/",
		"/storage/self/primary",
		"/storage/ABCD-1234",
		"/",
		"/system",
		"/system/app/foo.apk",
		"/vendor/lib/a.so",
		"/data",
		"/data/local/tmp/x",
		"/proc/meminfo",
		"/sys/class",
		"/etc/hosts",
		"/mnt/media_rw",
		"/storage",
		"/storage/emulated",
		"/storage/self",
		"/sdcard/../system/build.prop",
		"/sdcard/a/..",
		"run-as:com.example.app/files/a.json",
		"run-as:com.example.app",
	}

	execCalled := false
	r := &adbRunner{
		LookPath: func(string) (string, error) { return "adb.exe", nil },
		Sentinel: func() string { return testADBSentinel },
		Exec: func(_ context.Context, _ string, args []string) (adbExecResult, error) {
			assertNoForbiddenADBSubcommand(t, args)
			execCalled = true
			return wrapSentinel(nil, 0), nil
		},
	}

	for _, target := range refusedTargets {
		execCalled = false
		ans, handled := dispatchADBWriteTool(context.Background(), r, host, "delete", rawArgs(t, map[string]interface{}{
			"paths": []string{target},
			"yes":   true,
		}), adbWriteOptions{NoHistory: true})
		if !handled {
			t.Fatal("delete not handled")
		}
		if ans.ExitCode != 10 || ans.Reason != reasonProtectedTarget {
			t.Errorf("delete(%q): got exit=%d reason=%q msg=%q, want exit=10 reason=%q", target, ans.ExitCode, ans.Reason, ans.Message, reasonProtectedTarget)
		}
		if execCalled {
			t.Errorf("delete(%q): invoked adb before lexical refusal", target)
		}
	}

	// External volume path strictly inside /storage/<vol-id>/... is allowed.
	mutated := false
	rExt := &adbRunner{
		LookPath: func(string) (string, error) { return "adb.exe", nil },
		Sentinel: func() string { return testADBSentinel },
		Exec: func(_ context.Context, _ string, args []string) (adbExecResult, error) {
			assertNoForbiddenADBSubcommand(t, args)
			args = expandExecOutTestArgs(t, args)
			script := unquotePosixTestArg(args[5])
			if strings.Contains(script, "__resolve_existing") {
				return respondCanonicalProbe(args[7:], func(q string) fakeADBProbeEntry {
					return fakeADBProbeEntry{Resolved: q, Exists: true, Kind: "file"}
				}), nil
			}
			if strings.Contains(script, "rm -rf --") {
				mutated = true
				return wrapSentinel(nil, 0), nil
			}
			t.Fatalf("unexpected script: %s", script)
			return adbExecResult{}, nil
		},
	}
	ansExt := rExt.adbDelete(context.Background(), host, rawArgs(t, map[string]interface{}{
		"paths": []string{"/storage/ABCD-1234/Download/old.tmp"},
		"yes":   true,
	}), adbWriteOptions{NoHistory: true})
	if ansExt.ExitCode != 0 || !mutated {
		t.Fatalf("external volume delete failed: exit=%d msg=%q mutated=%v", ansExt.ExitCode, ansExt.Message, mutated)
	}

	// Symlink inside shared storage escaping to /data or to storage root is refused.
	for _, escape := range []string{"/data/local/tmp/victim", "/storage/emulated/0"} {
		mutated = false
		rEsc := &adbRunner{
			LookPath: func(string) (string, error) { return "adb.exe", nil },
			Sentinel: func() string { return testADBSentinel },
			Exec: func(_ context.Context, _ string, args []string) (adbExecResult, error) {
				assertNoForbiddenADBSubcommand(t, args)
				args = expandExecOutTestArgs(t, args)
				script := unquotePosixTestArg(args[5])
				if strings.Contains(script, "__resolve_existing") {
					return respondCanonicalProbe(args[7:], func(string) fakeADBProbeEntry {
						return fakeADBProbeEntry{Resolved: escape, Exists: true, Kind: "dir", IsLink: true}
					}), nil
				}
				mutated = true
				return wrapSentinel(nil, 0), nil
			},
		}
		ans := rEsc.adbDelete(context.Background(), host, rawArgs(t, map[string]interface{}{
			"paths": []string{"/sdcard/link"},
			"yes":   true,
		}), adbWriteOptions{NoHistory: true})
		if ans.ExitCode != 10 || ans.Reason != reasonProtectedTarget || mutated {
			t.Fatalf("symlink escape to %q: got exit=%d reason=%q mutated=%v msg=%q", escape, ans.ExitCode, ans.Reason, mutated, ans.Message)
		}
	}

	// Copy PC -> Android into run-as: is refused unconditionally.
	localFile := filepath.Join(t.TempDir(), "a.txt")
	if err := os.WriteFile(localFile, []byte("hi"), 0o600); err != nil {
		t.Fatal(err)
	}
	ansRunAsDst := r.adbCopy(context.Background(), host, rawArgs(t, map[string]interface{}{
		"sources": []string{"local:" + localFile},
		"to":      "run-as:com.example.app/files/a.txt",
	}), adbWriteOptions{NoHistory: true})
	if ansRunAsDst.ExitCode != 10 || ansRunAsDst.Reason != reasonProtectedTarget {
		t.Fatalf("copy into run-as: got exit=%d reason=%q msg=%q", ansRunAsDst.ExitCode, ansRunAsDst.Reason, ansRunAsDst.Message)
	}
}

func TestADBWrite_ReadOnlyGuardAllRulesAndFlags(t *testing.T) {
	setupTempStateDir(t)

	// Add settings readOnly matched by serial even when host is addressed as adb:<serial>.
	cfg := remoteHostsConfig{
		Hosts: []remoteHost{
			{
				Name:     "myphone",
				Kind:     remoteHostKindAndroid,
				Serial:   "SER-1",
				ReadOnly: []string{"/sdcard/DCIM", "/sdcard/Work/Keys"},
			},
		},
	}
	host := remoteHost{Name: "adb:SER-1", Kind: remoteHostKindAndroid, Serial: "SER-1"}

	newGuardRunner := func(probe func(q string) fakeADBProbeEntry) (*adbRunner, *bool) {
		mutated := false
		r := &adbRunner{
			Config:   cfg,
			LookPath: func(string) (string, error) { return "adb.exe", nil },
			Sentinel: func() string { return testADBSentinel },
			Exec: func(_ context.Context, _ string, args []string) (adbExecResult, error) {
				assertNoForbiddenADBSubcommand(t, args)
				args = expandExecOutTestArgs(t, args)
				script := unquotePosixTestArg(args[5])
				if strings.Contains(script, "__resolve_existing") {
					return respondCanonicalProbe(args[7:], probe), nil
				}
				mutated = true
				return wrapSentinel(nil, 0), nil
			},
		}
		return r, &mutated
	}

	assertReadOnly := func(name string, ans machineAnswer, mutated bool, wantRO string) {
		t.Helper()
		if ans.ExitCode != 10 || ans.Reason != reasonRemoteReadOnly {
			t.Errorf("%s: got exit=%d reason=%q msg=%q, want exit=10 reason=read-only", name, ans.ExitCode, ans.Reason, ans.Message)
		}
		if mutated {
			t.Errorf("%s: mutating adb command ran despite read-only guard", name)
		}
		for _, want := range []string{wantRO, host.Name} {
			if !strings.Contains(ans.Message, want) {
				t.Errorf("%s: message %q missing %q", name, ans.Message, want)
			}
		}
	}

	// Alias + case-insensitivity + slash collapse + dot-dot + dry-run/yes/allow-missing.
	refusalCases := []struct {
		name   string
		path   string
		wantRO string
		flags  map[string]interface{}
		probe  func(q string) fakeADBProbeEntry
	}{
		{
			name:   "alias /storage/emulated/0 case-insensitive",
			path:   "/storage/emulated/0/dcim/photo.jpg",
			wantRO: "/sdcard/DCIM",
			flags:  map[string]interface{}{"yes": true, "dry-run": true, "allow-missing": true},
		},
		{
			name:   "alias /storage/self/primary with // and ..",
			path:   "/storage/self/primary//Download/../DCIM/sub",
			wantRO: "/sdcard/DCIM",
			flags:  map[string]interface{}{"yes": true},
		},
		{
			name:   "parent-contains on delete",
			path:   "/sdcard/Work",
			wantRO: "/sdcard/Work/Keys",
			flags:  map[string]interface{}{"yes": true},
		},
		{
			name:   "wildcard * hits read-only",
			path:   "/sdcard/Work/*",
			wantRO: "/sdcard/Work/Keys",
			flags:  map[string]interface{}{"yes": true},
		},
		{
			name:   "wildcard ? hits read-only",
			path:   "/sdcard/Work/K?ys",
			wantRO: "/sdcard/Work/Keys",
			flags:  map[string]interface{}{"yes": true},
		},
		{
			name:   "symlink pointing into read-only folder",
			path:   "/sdcard/alias_to_dcim/a.jpg",
			wantRO: "/sdcard/DCIM",
			flags:  map[string]interface{}{"yes": true},
			probe: func(q string) fakeADBProbeEntry {
				if strings.Contains(strings.ToLower(q), "alias_to_dcim") {
					return fakeADBProbeEntry{Resolved: "/storage/emulated/0/DCIM/a.jpg", Exists: true, Kind: "file", IsLink: true}
				}
				return fakeADBProbeEntry{Resolved: q, Exists: true, Kind: "dir"}
			},
		},
	}

	for _, tc := range refusalCases {
		probe := tc.probe
		if probe == nil {
			probe = func(q string) fakeADBProbeEntry { return fakeADBProbeEntry{Resolved: q, Exists: true, Kind: "dir"} }
		}
		r, mutated := newGuardRunner(probe)
		args := map[string]interface{}{"paths": []string{tc.path}}
		for k, v := range tc.flags {
			args[k] = v
		}
		ans := r.adbDelete(context.Background(), host, rawArgs(t, args), adbWriteOptions{NoHistory: true})
		assertReadOnly(tc.name, ans, *mutated, tc.wantRO)
	}

	// Unconditional across copy replace/dry-run/create-parents on joined folder target.
	localKeysDir := filepath.Join(t.TempDir(), "Keys")
	if err := os.MkdirAll(localKeysDir, 0o755); err != nil {
		t.Fatal(err)
	}
	rCopy, mutated := newGuardRunner(func(q string) fakeADBProbeEntry {
		return fakeADBProbeEntry{Resolved: q, Exists: true, Kind: "dir"}
	})
	ansCopy := rCopy.adbCopy(context.Background(), host, rawArgs(t, map[string]interface{}{
		"sources":     []string{"local:" + localKeysDir},
		"destination": "/sdcard/Work",
		"replace":     true,
		"dry-run":     true,
	}), adbWriteOptions{NoHistory: true})
	assertReadOnly("copy folder merge into read-only child", ansCopy, *mutated, "/sdcard/Work/Keys")

	// Move source parent-contains read-only folder is refused even with yes+replace.
	rMove, mutated := newGuardRunner(func(q string) fakeADBProbeEntry {
		return fakeADBProbeEntry{Resolved: q, Exists: true, Kind: "dir"}
	})
	ansMove := rMove.adbMove(context.Background(), host, rawArgs(t, map[string]interface{}{
		"sources": []string{"/sdcard/Work"},
		"to":      "/sdcard/MovedWork",
		"yes":     true,
		"replace": true,
	}), adbWriteOptions{NoHistory: true})
	assertReadOnly("move parent containing read-only", ansMove, *mutated, "/sdcard/Work/Keys")

	// Fail-closed when canonical probe errors or returns dangling symlink.
	rFail, mutated := newGuardRunner(func(q string) fakeADBProbeEntry {
		return fakeADBProbeEntry{Err: "dangling symlink: " + q}
	})
	ansFail := rFail.adbDelete(context.Background(), host, rawArgs(t, map[string]interface{}{
		"paths": []string{"/sdcard/Safe/tmp.txt"},
		"yes":   true,
	}), adbWriteOptions{NoHistory: true})
	if ansFail.ExitCode == 0 || *mutated {
		t.Fatalf("expected fail-closed refusal on probe error, got exit=%d msg=%q mutated=%v", ansFail.ExitCode, ansFail.Message, *mutated)
	}

	// Copy OUT from a read-only Android folder to PC is allowed (source is read-only).
	outDir := t.TempDir()
	rPull, _ := newGuardRunner(nil)
	rPull.Exec = func(_ context.Context, _ string, args []string) (adbExecResult, error) {
		assertNoForbiddenADBSubcommand(t, args)
		if args[2] == "pull" {
			return adbExecResult{}, os.WriteFile(args[4], []byte("photo-bytes"), 0o600)
		}
		return wrapSentinel(nulJoin("S", "ok", "file", "11 1735300000 644", "", "0"), 0), nil
	}
	ansPull := rPull.adbCopy(context.Background(), host, rawArgs(t, map[string]interface{}{
		"sources":     []string{"/sdcard/DCIM/photo.jpg"},
		"destination": "local:" + outDir,
	}), adbWriteOptions{NoHistory: true})
	if ansPull.ExitCode != 0 {
		t.Fatalf("copy out of readOnly failed: exit=%d msg=%q", ansPull.ExitCode, ansPull.Message)
	}
}

func TestADBWrite_CopyPCToAndroidStagedAndReplace(t *testing.T) {
	stateDir := setupTempStateDir(t)
	host := makeTestADBHost()

	localFile := filepath.Join(t.TempDir(), "hello world.txt")
	payload := []byte("payload-123")
	if err := os.WriteFile(localFile, payload, 0o600); err != nil {
		t.Fatal(err)
	}

	var calls [][]string
	targetExists := false
	pushFail := false
	var tmpPushed string
	r := &adbRunner{
		LookPath: func(string) (string, error) { return "adb.exe", nil },
		Sentinel: func() string { return testADBSentinel },
		Exec: func(_ context.Context, _ string, args []string) (adbExecResult, error) {
			assertNoForbiddenADBSubcommand(t, args)
			args = expandExecOutTestArgs(t, args)
			calls = append(calls, slices.Clone(args))
			if args[2] == "push" {
				tmpPushed = args[4]
				if pushFail {
					return adbExecResult{Stderr: []byte("no space left"), ExitCode: 1}, nil
				}
				return adbExecResult{ExitCode: 0}, nil
			}
			script := unquotePosixTestArg(args[5])
			if strings.Contains(script, "__resolve_existing") {
				return respondCanonicalProbe(args[7:], func(q string) fakeADBProbeEntry {
					if strings.HasSuffix(q, "/Download") {
						return fakeADBProbeEntry{Resolved: q, Exists: true, Kind: "dir"}
					}
					return fakeADBProbeEntry{Resolved: q, Exists: targetExists, Kind: map[bool]string{true: "file", false: "none"}[targetExists]}
				}), nil
			}
			if strings.Contains(script, "mv ") {
				return wrapSentinel(nil, 0), nil
			}
			if strings.Contains(script, "rm -f --") {
				return wrapSentinel(nil, 0), nil
			}
			t.Fatalf("unexpected script: %s", script)
			return adbExecResult{}, nil
		},
	}

	// 1. Staged push: adb push writes to .filedo-partial-* in target dir, then mv commits.
	ans := r.adbCopy(context.Background(), host, rawArgs(t, map[string]interface{}{
		"sources":     []string{"local:" + localFile},
		"destination": "/sdcard/Download",
	}), adbWriteOptions{})
	assertJSONEnvelopeHost(t, ans, host.Name, "copy")
	if ans.ExitCode != 0 {
		t.Fatalf("copy PC->Android failed: exit=%d msg=%q", ans.ExitCode, ans.Message)
	}
	if !strings.Contains(tmpPushed, "/storage/emulated/0/Download/.hello world.txt.filedo-partial-") {
		t.Fatalf("push did not stage in target dir: %q", tmpPushed)
	}
	sawMv := false
	for _, c := range calls {
		if len(c) > 5 && strings.Contains(unquotePosixTestArg(c[5]), "mv -- ") {
			sawMv = true
		}
	}
	if !sawMv {
		t.Fatalf("expected staged mv commit, calls=%q", calls)
	}
	entries := readTestHistoryEntries(t, stateDir)
	if len(entries) != 1 || entries[0].Host != host.Name || entries[0].Command != "copy" || entries[0].ExitCode != 0 {
		t.Fatalf("unexpected history entries: %+v", entries)
	}

	// 2. Collision without replace refused with exit 10 needs-confirmation.
	targetExists = true
	calls = nil
	ansCol := r.adbCopy(context.Background(), host, rawArgs(t, map[string]interface{}{
		"sources": []string{"local:" + localFile},
		"to":      "/sdcard/Download/hello world.txt",
	}), adbWriteOptions{NoHistory: true})
	if ansCol.ExitCode != 10 || ansCol.Reason != reasonNeedsConfirmation {
		t.Fatalf("collision without replace: exit=%d reason=%q msg=%q", ansCol.ExitCode, ansCol.Reason, ansCol.Message)
	}

	// 3. Dry-run with replace makes zero push/mv calls.
	calls = nil
	ansDry := r.adbCopy(context.Background(), host, rawArgs(t, map[string]interface{}{
		"sources": []string{"local:" + localFile},
		"to":      "/sdcard/Download/hello world.txt",
		"replace": true,
		"dry-run": true,
	}), adbWriteOptions{NoHistory: true})
	if ansDry.ExitCode != 0 || ansDry.Data["dryRun"] != true {
		t.Fatalf("dry-run copy failed: exit=%d data=%+v", ansDry.ExitCode, ansDry.Data)
	}
	for _, c := range calls {
		if c[2] == "push" {
			t.Fatalf("dry-run invoked adb push: %q", c)
		}
	}

	// 4. Push failure cleans up staged temp file on device.
	pushFail = true
	calls = nil
	ansFail := r.adbCopy(context.Background(), host, rawArgs(t, map[string]interface{}{
		"sources": []string{"local:" + localFile},
		"to":      "/sdcard/Download/hello world.txt",
		"replace": true,
	}), adbWriteOptions{NoHistory: true})
	if ansFail.ExitCode == 0 {
		t.Fatal("expected push failure")
	}
	sawRm := false
	for _, c := range calls {
		if len(c) > 5 && strings.Contains(unquotePosixTestArg(c[5]), "rm -f --") {
			sawRm = true
		}
	}
	if !sawRm {
		t.Fatalf("expected temp cleanup rm -f after push failure, calls=%q", calls)
	}
}

func TestADBWrite_CopyAndroidToPCAndRunAs(t *testing.T) {
	setupTempStateDir(t)
	host := makeTestADBHost()

	// 1. POSIX /sdcard pull stages via local temp file and renames atomically.
	dstDir := t.TempDir()
	wantPOSIX := []byte("posix-file-data")
	var pulledTo string
	rPOSIX := &adbRunner{
		LookPath: func(string) (string, error) { return "adb.exe", nil },
		Sentinel: func() string { return testADBSentinel },
		Exec: func(_ context.Context, _ string, args []string) (adbExecResult, error) {
			assertNoForbiddenADBSubcommand(t, args)
			if args[2] == "pull" {
				pulledTo = args[4]
				return adbExecResult{}, os.WriteFile(pulledTo, wantPOSIX, 0o600)
			}
			return wrapSentinel(nulJoin("S", "ok", "file", "15 1735300000 644", "", "0"), 0), nil
		},
	}
	dstFile := filepath.Join(dstDir, "doc.txt")
	ansPOSIX := rPOSIX.adbCopy(context.Background(), host, rawArgs(t, map[string]interface{}{
		"sources": []string{"/sdcard/Download/doc.txt"},
		"to":      dstFile,
	}), adbWriteOptions{NoHistory: true})
	if ansPOSIX.ExitCode != 0 {
		t.Fatalf("POSIX pull failed: exit=%d msg=%q", ansPOSIX.ExitCode, ansPOSIX.Message)
	}
	if !strings.Contains(pulledTo, ".doc.txt.filedo-partial-") {
		t.Fatalf("pull did not stage to temp file: %q", pulledTo)
	}
	got, err := os.ReadFile(dstFile)
	if err != nil || string(got) != string(wantPOSIX) {
		t.Fatalf("pulled content=%q err=%v, want %q", got, err, wantPOSIX)
	}
	if _, err := os.Lstat(pulledTo); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("staging file left behind: %q", pulledTo)
	}

	// 2. run-as:<pkg>/... pull uses binary-clean exec-out run-as <pkg> cat.
	wantBinary := []byte{0x00, 0x01, '\r', '\n', 0xFF, 0xFE, 'o', 'k'}
	sawExecOutRunAs := false
	rApp := &adbRunner{
		LookPath: func(string) (string, error) { return "adb.exe", nil },
		Sentinel: func() string { return testADBSentinel },
		Exec: func(_ context.Context, _ string, args []string) (adbExecResult, error) {
			assertNoForbiddenADBSubcommand(t, args)
			args = expandExecOutTestArgs(t, args)
			if len(args) >= 6 && args[2] == "exec-out" && args[3] == "run-as" && args[5] == "cat" {
				sawExecOutRunAs = true
				return adbExecResult{Stdout: wantBinary, ExitCode: 0}, nil
			}
			if args[2] == "pull" {
				t.Fatalf("must not use adb pull for run-as path: %q", args)
			}
			return wrapSentinel(nulJoin("S", "ok", "file", "8 1735300000 600", "", "0"), 0), nil
		},
	}
	appOut := filepath.Join(dstDir, "state.bin")
	ansApp := rApp.adbCopy(context.Background(), host, rawArgs(t, map[string]interface{}{
		"sources": []string{"run-as:com.example.debug/files/state.bin"},
		"to":      appOut,
	}), adbWriteOptions{NoHistory: true})
	if ansApp.ExitCode != 0 || !sawExecOutRunAs {
		t.Fatalf("run-as pull failed: exit=%d msg=%q sawExecOutRunAs=%v", ansApp.ExitCode, ansApp.Message, sawExecOutRunAs)
	}
	gotBin, err := os.ReadFile(appOut)
	if err != nil || string(gotBin) != string(wantBinary) {
		t.Fatalf("run-as bytes=%x err=%v, want %x", gotBin, err, wantBinary)
	}
}

func TestADBWrite_CopyAndroidToAndroidAndCopyBatch(t *testing.T) {
	setupTempStateDir(t)
	host := makeTestADBHost()

	var scripts []string
	r := &adbRunner{
		LookPath: func(string) (string, error) { return "adb.exe", nil },
		Sentinel: func() string { return testADBSentinel },
		Exec: func(_ context.Context, _ string, args []string) (adbExecResult, error) {
			assertNoForbiddenADBSubcommand(t, args)
			args = expandExecOutTestArgs(t, args)
			if args[2] == "push" {
				return adbExecResult{ExitCode: 0}, nil
			}
			script := unquotePosixTestArg(args[5])
			scripts = append(scripts, script)
			if strings.Contains(script, "__resolve_existing") {
				return respondCanonicalProbe(args[7:], func(q string) fakeADBProbeEntry {
					if strings.HasSuffix(q, "/Archive") {
						return fakeADBProbeEntry{Resolved: q, Exists: true, Kind: "dir"}
					}
					return fakeADBProbeEntry{Resolved: q, Exists: false, Kind: "none"}
				}), nil
			}
			if strings.Contains(script, "stat -c") || strings.Contains(script, "__islink") {
				return wrapSentinel(nulJoin("S", "ok", "file", "12 1735300000 644", "", "0"), 0), nil
			}
			return wrapSentinel(nil, 0), nil
		},
	}

	// Android -> Android single file copy uses staged cp -p + mv.
	ansA2A := r.adbCopy(context.Background(), host, rawArgs(t, map[string]interface{}{
		"sources": []string{"/sdcard/Download/a.txt"},
		"to":      "/sdcard/Archive/a.txt",
	}), adbWriteOptions{NoHistory: true})
	if ansA2A.ExitCode != 0 {
		t.Fatalf("Android->Android copy failed: exit=%d msg=%q", ansA2A.ExitCode, ansA2A.Message)
	}
	sawCP := false
	for _, s := range scripts {
		if strings.Contains(s, "cp -p --") {
			sawCP = true
		}
	}
	if !sawCP {
		t.Fatalf("expected cp -p for Android->Android file copy, scripts=%q", scripts)
	}

	// copy_batch validates all pairs before first write: one read-only pair blocks the valid pair too.
	localSrc := filepath.Join(t.TempDir(), "b.txt")
	content := []byte("batch-ok")
	if err := os.WriteFile(localSrc, content, 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(content)
	goodSHA := hex.EncodeToString(sum[:])

	roHost := host
	roHost.ReadOnly = []string{"/sdcard/DCIM"}
	pushCount := 0
	r.Exec = func(_ context.Context, _ string, args []string) (adbExecResult, error) {
		assertNoForbiddenADBSubcommand(t, args)
		args = expandExecOutTestArgs(t, args)
		if args[2] == "push" {
			pushCount++
			return adbExecResult{ExitCode: 0}, nil
		}
		script := unquotePosixTestArg(args[5])
		if strings.Contains(script, "__resolve_existing") {
			return respondCanonicalProbe(args[7:], func(q string) fakeADBProbeEntry {
				return fakeADBProbeEntry{Resolved: q, Exists: false, Kind: "none"}
			}), nil
		}
		if strings.Contains(script, "sha256sum") {
			return wrapSentinel(nulJoin("OK", "8", goodSHA+"  file"), 0), nil
		}
		return wrapSentinel(nil, 0), nil
	}
	ansBlocked := r.adbCopyBatch(context.Background(), roHost, rawArgs(t, map[string]interface{}{
		"items": []map[string]string{
			{"src": "local:" + localSrc, "dst": "/sdcard/Safe/b.txt"},
			{"src": "local:" + localSrc, "dst": "/sdcard/DCIM/blocked.txt"},
		},
	}), adbWriteOptions{NoHistory: true})
	if ansBlocked.ExitCode != 10 || ansBlocked.Reason != reasonRemoteReadOnly || pushCount != 0 {
		t.Fatalf("copy_batch should refuse before first write: exit=%d reason=%q pushCount=%d", ansBlocked.ExitCode, ansBlocked.Reason, pushCount)
	}

	// Valid copy_batch with create-parents + verify-sha256 + expectSha256 succeeds.
	ansBatch := r.adbCopyBatch(context.Background(), roHost, rawArgs(t, map[string]interface{}{
		"items": []map[string]string{
			{"src": "local:" + localSrc, "dst": "/sdcard/Safe/b.txt", "expectSha256": goodSHA},
		},
		"create-parents": true,
		"verify-sha256":  true,
	}), adbWriteOptions{NoHistory: true})
	if ansBatch.ExitCode != 0 || pushCount != 1 {
		t.Fatalf("copy_batch failed: exit=%d msg=%q pushCount=%d", ansBatch.ExitCode, ansBatch.Message, pushCount)
	}
	rows := ansBatch.Data["files"].([]mapFromResult)
	if len(rows) != 1 || rows[0].Status != "copied" || rows[0].Sha256 != goodSHA {
		t.Fatalf("unexpected copy_batch rows: %+v", rows)
	}
}

func TestADBWrite_DeleteMoveMoveBatchAndConfirmation(t *testing.T) {
	stateDir := setupTempStateDir(t)
	host := makeTestADBHost()

	var mutCmds []string
	r := &adbRunner{
		LookPath: func(string) (string, error) { return "adb.exe", nil },
		Sentinel: func() string { return testADBSentinel },
		Exec: func(_ context.Context, _ string, args []string) (adbExecResult, error) {
			assertNoForbiddenADBSubcommand(t, args)
			args = expandExecOutTestArgs(t, args)
			script := unquotePosixTestArg(args[5])
			if strings.Contains(script, "__resolve_existing") {
				return respondCanonicalProbe(args[7:], func(q string) fakeADBProbeEntry {
					if strings.HasSuffix(q, "/missing.txt") {
						return fakeADBProbeEntry{Resolved: q, Exists: false, Kind: "none"}
					}
					if strings.HasSuffix(q, "/Archive") || strings.HasSuffix(q, "/Download") {
						return fakeADBProbeEntry{Resolved: q, Exists: true, Kind: "dir"}
					}
					return fakeADBProbeEntry{Resolved: q, Exists: true, Kind: "file"}
				}), nil
			}
			if strings.Contains(script, "rm -rf --") {
				mutCmds = append(mutCmds, "rm")
				return wrapSentinel(nil, 0), nil
			}
			if strings.Contains(script, "mv ") {
				mutCmds = append(mutCmds, "mv")
				return wrapSentinel(nil, 0), nil
			}
			return wrapSentinel(nil, 0), nil
		},
	}

	// delete without yes asks for confirmation and mutates nothing.
	ansAsk := r.adbDelete(context.Background(), host, rawArgs(t, map[string]interface{}{
		"paths": []string{"/sdcard/Download/a.txt"},
	}), adbWriteOptions{NoHistory: true})
	if ansAsk.ExitCode != 10 || ansAsk.Reason != reasonNeedsConfirmation || ansAsk.Data["requiresConfirmation"] != true || len(mutCmds) != 0 {
		t.Fatalf("delete without yes: exit=%d reason=%q data=%+v mutCmds=%v", ansAsk.ExitCode, ansAsk.Reason, ansAsk.Data, mutCmds)
	}

	// delete allow-missing skips missing path cleanly.
	ansSkip := r.adbDelete(context.Background(), host, rawArgs(t, map[string]interface{}{
		"paths":         []string{"/sdcard/Download/missing.txt"},
		"yes":           true,
		"allow-missing": true,
	}), adbWriteOptions{NoHistory: true})
	if ansSkip.ExitCode != 0 || len(mutCmds) != 0 {
		t.Fatalf("delete allow-missing failed: exit=%d msg=%q mutCmds=%v", ansSkip.ExitCode, ansSkip.Message, mutCmds)
	}

	// delete missing without allow-missing returns exit 11.
	ansMiss := r.adbDelete(context.Background(), host, rawArgs(t, map[string]interface{}{
		"paths": []string{"/sdcard/Download/missing.txt"},
		"yes":   true,
	}), adbWriteOptions{NoHistory: true})
	if ansMiss.ExitCode != 11 {
		t.Fatalf("delete missing: exit=%d, want 11", ansMiss.ExitCode)
	}

	// move without yes asks for confirmation.
	ansMoveAsk := r.adbMove(context.Background(), host, rawArgs(t, map[string]interface{}{
		"sources": []string{"/sdcard/Download/a.txt"},
		"to":      "/sdcard/Archive/b.txt",
	}), adbWriteOptions{NoHistory: true})
	if ansMoveAsk.ExitCode != 10 || ansMoveAsk.Reason != reasonNeedsConfirmation {
		t.Fatalf("move without yes: exit=%d reason=%q", ansMoveAsk.ExitCode, ansMoveAsk.Reason)
	}

	// move_batch with yes + replace succeeds and records one local history entry.
	ansMB := r.adbMoveBatch(context.Background(), host, rawArgs(t, map[string]interface{}{
		"items": []map[string]string{
			{"src": "/sdcard/Download/a.txt", "dst": "/sdcard/Archive/a.txt"},
		},
		"yes":     true,
		"replace": true,
	}), adbWriteOptions{})
	if ansMB.ExitCode != 0 || len(mutCmds) != 1 || mutCmds[0] != "mv" {
		t.Fatalf("move_batch failed: exit=%d msg=%q mutCmds=%v", ansMB.ExitCode, ansMB.Message, mutCmds)
	}
	hist := readTestHistoryEntries(t, stateDir)
	if len(hist) != 1 || hist[0].Host != host.Name || hist[0].Command != "move" {
		t.Fatalf("unexpected move_batch history: %+v", hist)
	}
}

func TestADBWrite_UnknownTransportDropNeverRetries(t *testing.T) {
	stateDir := setupTempStateDir(t)
	host := makeTestADBHost()

	rmAttempts := 0
	r := &adbRunner{
		LookPath: func(string) (string, error) { return "adb.exe", nil },
		Sentinel: func() string { return testADBSentinel },
		Exec: func(_ context.Context, _ string, args []string) (adbExecResult, error) {
			assertNoForbiddenADBSubcommand(t, args)
			args = expandExecOutTestArgs(t, args)
			script := unquotePosixTestArg(args[5])
			if strings.Contains(script, "__resolve_existing") {
				return respondCanonicalProbe(args[7:], func(q string) fakeADBProbeEntry {
					return fakeADBProbeEntry{Resolved: q, Exists: true, Kind: "file"}
				}), nil
			}
			rmAttempts++
			return adbExecResult{Stderr: []byte("error: closed"), ExitCode: 1}, &adbError{
				Kind:    adbErrTransportDrop,
				Serial:  host.Serial,
				Message: "connection lost during rm",
			}
		},
	}

	ans := r.adbDelete(context.Background(), host, rawArgs(t, map[string]interface{}{
		"paths": []string{"/sdcard/Download/drop.txt"},
		"yes":   true,
	}), adbWriteOptions{})
	assertJSONEnvelopeHost(t, ans, host.Name, "delete")
	if ans.Status != "unknown" || ans.ExitCode != 15 || ans.Reason != reasonRemoteConnectionLost {
		t.Fatalf("unexpected unknown-drop answer: status=%q exit=%d reason=%q msg=%q", ans.Status, ans.ExitCode, ans.Reason, ans.Message)
	}
	if ans.Data["retried"] != false || ans.Data["remoteState"] != "unknown" {
		t.Fatalf("unexpected unknown-drop data: %+v", ans.Data)
	}
	if rmAttempts != 1 {
		t.Fatalf("mutating rm was retried %d times, want 1", rmAttempts)
	}
	hist := readTestHistoryEntries(t, stateDir)
	if len(hist) != 1 || hist[0].ExitCode != 15 || hist[0].Reason != reasonRemoteConnectionLost || hist[0].Host != host.Name {
		t.Fatalf("unexpected unknown-drop history: %+v", hist)
	}

	// move_batch mid-change transport drop stops immediately and marks remaining pair not-run.
	mvAttempts := 0
	rMoveDrop := &adbRunner{
		LookPath: func(string) (string, error) { return "adb.exe", nil },
		Sentinel: func() string { return testADBSentinel },
		Exec: func(_ context.Context, _ string, args []string) (adbExecResult, error) {
			assertNoForbiddenADBSubcommand(t, args)
			args = expandExecOutTestArgs(t, args)
			script := unquotePosixTestArg(args[5])
			if strings.Contains(script, "__resolve_existing") {
				return respondCanonicalProbe(args[7:], func(q string) fakeADBProbeEntry {
					if strings.Contains(q, "/Archive/") {
						return fakeADBProbeEntry{Resolved: q, Exists: false, Kind: "none"}
					}
					return fakeADBProbeEntry{Resolved: q, Exists: true, Kind: "file"}
				}), nil
			}
			mvAttempts++
			return adbExecResult{Stderr: []byte("protocol fault"), ExitCode: 1}, &adbError{
				Kind:    adbErrTransportDrop,
				Serial:  host.Serial,
				Message: "connection dropped during mv",
			}
		},
	}
	ansMDrop := rMoveDrop.adbMoveBatch(context.Background(), host, rawArgs(t, map[string]interface{}{
		"items": []map[string]string{
			{"src": "/sdcard/Download/1.txt", "dst": "/sdcard/Archive/1.txt"},
			{"src": "/sdcard/Download/2.txt", "dst": "/sdcard/Archive/2.txt"},
		},
		"yes": true,
	}), adbWriteOptions{NoHistory: true})
	if ansMDrop.Status != "unknown" || ansMDrop.ExitCode != 15 || ansMDrop.Data["retried"] != false || mvAttempts != 1 {
		t.Fatalf("move_batch drop: status=%q exit=%d retried=%v attempts=%d", ansMDrop.Status, ansMDrop.ExitCode, ansMDrop.Data["retried"], mvAttempts)
	}
	rows := ansMDrop.Data["files"].([]mapFromResult)
	if len(rows) != 2 || rows[1].Status != "not-run" {
		t.Fatalf("expected second pair not-run after drop, got %+v", rows)
	}

	// adb push mid-change transport drop also returns unknown state without retrying.
	localFile := filepath.Join(t.TempDir(), "u.bin")
	if err := os.WriteFile(localFile, []byte("abc"), 0o600); err != nil {
		t.Fatal(err)
	}
	pushAttempts := 0
	rPushDrop := &adbRunner{
		LookPath: func(string) (string, error) { return "adb.exe", nil },
		Sentinel: func() string { return testADBSentinel },
		Exec: func(_ context.Context, _ string, args []string) (adbExecResult, error) {
			assertNoForbiddenADBSubcommand(t, args)
			args = expandExecOutTestArgs(t, args)
			if args[2] == "push" {
				pushAttempts++
				return adbExecResult{Stderr: []byte("connection reset"), ExitCode: 1}, &adbError{
					Kind:    adbErrTransportDrop,
					Serial:  host.Serial,
					Message: "connection reset during push",
				}
			}
			return respondCanonicalProbe(args[7:], func(q string) fakeADBProbeEntry {
				return fakeADBProbeEntry{Resolved: q, Exists: false, Kind: "none"}
			}), nil
		},
	}
	ansPDrop := rPushDrop.adbCopy(context.Background(), host, rawArgs(t, map[string]interface{}{
		"sources": []string{"local:" + localFile},
		"to":      "/sdcard/Download/u.bin",
	}), adbWriteOptions{NoHistory: true})
	if ansPDrop.Status != "unknown" || ansPDrop.ExitCode != 15 || ansPDrop.Data["retried"] != false || pushAttempts != 1 {
		t.Fatalf("push drop: status=%q exit=%d retried=%v attempts=%d", ansPDrop.Status, ansPDrop.ExitCode, ansPDrop.Data["retried"], pushAttempts)
	}
}

func TestADBWrite_DeleteWildcardExpansionMoveSelfAndVerifyMismatch(t *testing.T) {
	setupTempStateDir(t)
	host := makeTestADBHost()

	// 1. Go-side wildcard expansion deletes only matching files, leaves non-matching untouched.
	var deletedArgs []string
	rWild := &adbRunner{
		LookPath: func(string) (string, error) { return "adb.exe", nil },
		Sentinel: func() string { return testADBSentinel },
		Exec: func(_ context.Context, _ string, args []string) (adbExecResult, error) {
			assertNoForbiddenADBSubcommand(t, args)
			args = expandExecOutTestArgs(t, args)
			script := unquotePosixTestArg(args[5])
			if strings.Contains(script, "__resolve_existing") {
				return respondCanonicalProbe(args[7:], func(q string) fakeADBProbeEntry {
					if strings.HasSuffix(q, "/Download") {
						return fakeADBProbeEntry{Resolved: q, Exists: true, Kind: "dir"}
					}
					return fakeADBProbeEntry{Resolved: q, Exists: true, Kind: "file"}
				}), nil
			}
			if strings.Contains(script, "__maxd=$2") {
				return wrapSentinel(nulJoin(
					"H", "dir", "4096 1735300000 755", "",
					"F", "a.tmp", "10 1735300000 644", "",
					"F", "keep.txt", "10 1735300000 644", "",
					"F", "b [1].tmp", "10 1735300000 644", "",
				), 0), nil
			}
			if strings.Contains(script, "rm -rf --") {
				for _, a := range args[7:] {
					deletedArgs = append(deletedArgs, unquotePosixTestArg(a))
				}
				return wrapSentinel(nil, 0), nil
			}
			t.Fatalf("unexpected script: %s", script)
			return adbExecResult{}, nil
		},
	}
	ansWild := rWild.adbDelete(context.Background(), host, rawArgs(t, map[string]interface{}{
		"paths": []string{"/sdcard/Download/*.tmp"},
		"yes":   true,
	}), adbWriteOptions{NoHistory: true})
	if ansWild.ExitCode != 0 {
		t.Fatalf("wildcard delete failed: exit=%d msg=%q", ansWild.ExitCode, ansWild.Message)
	}
	wantDel := []string{"/storage/emulated/0/Download/a.tmp", "/storage/emulated/0/Download/b [1].tmp"}
	if !slices.Equal(deletedArgs, wantDel) {
		t.Fatalf("deleted=%q, want %q", deletedArgs, wantDel)
	}

	// Verify empty missing slice marshals as JSON [] (never null).
	rawAns, err := json.Marshal(ansWild)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawAns), `"missing":null`) {
		t.Fatalf("empty missing slice marshaled as null: %s", rawAns)
	}

	// 2. Moving a folder into its own descendant is refused with exit 10.
	rSelf := &adbRunner{
		LookPath: func(string) (string, error) { return "adb.exe", nil },
		Sentinel: func() string { return testADBSentinel },
		Exec: func(_ context.Context, _ string, args []string) (adbExecResult, error) {
			args = expandExecOutTestArgs(t, args)
			return respondCanonicalProbe(args[7:], func(q string) fakeADBProbeEntry {
				return fakeADBProbeEntry{Resolved: q, Exists: true, Kind: "dir"}
			}), nil
		},
	}
	ansSelf := rSelf.adbMove(context.Background(), host, rawArgs(t, map[string]interface{}{
		"sources": []string{"/sdcard/DirA"},
		"to":      "/sdcard/DirA/Sub",
		"yes":     true,
	}), adbWriteOptions{NoHistory: true})
	if ansSelf.ExitCode != 10 {
		t.Fatalf("self-move: exit=%d msg=%q, want 10", ansSelf.ExitCode, ansSelf.Message)
	}

	// 3. copy_batch verify-sha256 mismatch deletes staged remote temp file.
	localSrc := filepath.Join(t.TempDir(), "v.txt")
	if err := os.WriteFile(localSrc, []byte("real"), 0o600); err != nil {
		t.Fatal(err)
	}
	cleanedTmp := false
	rMis := &adbRunner{
		LookPath: func(string) (string, error) { return "adb.exe", nil },
		Sentinel: func() string { return testADBSentinel },
		Exec: func(_ context.Context, _ string, args []string) (adbExecResult, error) {
			args = expandExecOutTestArgs(t, args)
			if args[2] == "push" {
				return adbExecResult{ExitCode: 0}, nil
			}
			script := unquotePosixTestArg(args[5])
			if strings.Contains(script, "__resolve_existing") {
				return respondCanonicalProbe(args[7:], func(q string) fakeADBProbeEntry {
					return fakeADBProbeEntry{Resolved: q, Exists: false, Kind: "none"}
				}), nil
			}
			if strings.Contains(script, "sha256sum") {
				return wrapSentinel(nulJoin("OK", "4", strings.Repeat("0", 64)+"  tmp"), 0), nil
			}
			if strings.Contains(script, "rm -f --") {
				cleanedTmp = true
				return wrapSentinel(nil, 0), nil
			}
			return wrapSentinel(nil, 0), nil
		},
	}
	ansMis := rMis.adbCopyBatch(context.Background(), host, rawArgs(t, map[string]interface{}{
		"items":         []map[string]string{{"src": "local:" + localSrc, "dst": "/sdcard/Safe/v.txt"}},
		"verify-sha256": true,
	}), adbWriteOptions{NoHistory: true})
	if ansMis.ExitCode != 14 || ansMis.Reason != reasonVerifyMismatch || !cleanedTmp {
		t.Fatalf("verify mismatch: exit=%d reason=%q cleanedTmp=%v msg=%q", ansMis.ExitCode, ansMis.Reason, cleanedTmp, ansMis.Message)
	}

	// 4. Honor global noHistoryFlag when recording Android writes.
	noHistoryFlag = true
	stateDir := setupTempStateDir(t)
	noHistoryFlag = true
	_ = rWild.adbDelete(context.Background(), host, rawArgs(t, map[string]interface{}{
		"paths": []string{"/sdcard/Download/a.tmp"},
		"yes":   true,
	}), adbWriteOptions{})
	if got := readTestHistoryEntries(t, stateDir); len(got) != 0 {
		t.Fatalf("noHistoryFlag=true still wrote history: %+v", got)
	}
}
