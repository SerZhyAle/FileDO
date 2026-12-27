//go:build windows

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// FILEDO-1733: --fingerprint emits a versioned fp1: SHA-256 over sorted rows,
// omits it on incomplete listings, marks it weak on FAT/exFAT/network roots,
// honours --exclude-path and --summary-only, and delegates out of session/index.
func TestListFingerprint(t *testing.T) {
	oldWeak := listRootWeaknessFn
	listRootWeaknessFn = func(string) string { return "" }
	defer func() { listRootWeaknessFn = oldWeak }()

	fpRe := regexp.MustCompile(`^fp1:[0-9a-f]{64}$`)
	root := t.TempDir()
	absRoot, err := normalizeInspectTarget(root)
	if err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(root, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	fileA := filepath.Join(root, "a.txt")
	fileB := filepath.Join(sub, "b.txt")
	if err := os.WriteFile(fileA, []byte("abc"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fileB, []byte("defg"), 0o644); err != nil {
		t.Fatal(err)
	}
	t0 := time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)
	if err := os.Chtimes(fileA, t0, t0); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(fileB, t0, t0); err != nil {
		t.Fatal(err)
	}

	run := func(args ...string) (machineAnswer, int) {
		t.Helper()
		ans, _, code := runJSONDispatch(t, append([]string{"list"}, append(args, "--json")...)...)
		return ans, code
	}

	// Deterministic formula check for plain form.
	infoA, err := os.Stat(fileA)
	if err != nil {
		t.Fatal(err)
	}
	infoB, err := os.Stat(fileB)
	if err != nil {
		t.Fatal(err)
	}
	lines := []string{
		fmt.Sprintf("%s\ta.txt\t%d\t%d", absRoot, infoA.Size(), utcTicks(infoA.ModTime())),
		fmt.Sprintf("%s\tsub/b.txt\t%d\t%d", absRoot, infoB.Size(), utcTicks(infoB.ModTime())),
	}
	sort.Strings(lines)
	h := sha256.New()
	for _, l := range lines {
		h.Write([]byte(l + "\n"))
	}
	wantPlain := "fp1:" + hex.EncodeToString(h.Sum(nil))

	ans1, code := run(root, "--fingerprint")
	if code != 0 {
		t.Fatalf("run1 exit %d: %#v", code, ans1.Data)
	}
	fp1, _ := ans1.Data["fingerprint"].(string)
	if !fpRe.MatchString(fp1) || fp1 != wantPlain {
		t.Fatalf("fp1=%q want %q", fp1, wantPlain)
	}
	if _, weak := ans1.Data["fingerprintWeak"]; weak {
		t.Errorf("unexpected fingerprintWeak on clean root: %#v", ans1.Data)
	}

	// Same value twice, independent of --sort, --limit, and --summary-only.
	ans2, code := run(root, "--fingerprint", "--sort", "size", "--desc")
	if code != 0 || ans2.Data["fingerprint"] != fp1 {
		t.Fatalf("sort changed fp: exit %d, %#v", code, ans2.Data)
	}
	ansSum, code := run(root, "--fingerprint", "--summary-only")
	if code != 0 || ansSum.Data["fingerprint"] != fp1 || ansSum.Data["summaryOnly"] != true {
		t.Fatalf("summary-only: exit %d, %#v", code, ansSum.Data)
	}
	if _, hasFiles := ansSum.Data["files"]; hasFiles {
		t.Errorf("summary-only emitted files: %#v", ansSum.Data)
	}
	ansLim, code := run(root, "--fingerprint", "--limit", "1")
	if code != 0 || ansLim.Data["fingerprint"] != fp1 || ansLim.Data["truncated"] != true {
		t.Fatalf("limit: exit %d, %#v", code, ansLim.Data)
	}
	if files, _ := ansLim.Data["files"].([]interface{}); len(files) != 1 {
		t.Errorf("limit 1 returned %d rows", len(files))
	}

	// --exclude-path changes the fingerprint.
	ansEx, code := run(root, "--fingerprint", "--exclude-path", "sub")
	if code != 0 || ansEx.Data["fingerprint"] == fp1 || !fpRe.MatchString(ansEx.Data["fingerprint"].(string)) {
		t.Fatalf("exclude-path: exit %d, %#v", code, ansEx.Data)
	}

	// --hash form matches sorted root\trel\thash and works with --summary-only.
	sumHex := func(s string) string {
		sum := sha256.Sum256([]byte(s))
		return hex.EncodeToString(sum[:])
	}
	hLines := []string{
		absRoot + "\ta.txt\t" + sumHex("abc"),
		absRoot + "\tsub/b.txt\t" + sumHex("defg"),
	}
	sort.Strings(hLines)
	hh := sha256.New()
	for _, l := range hLines {
		hh.Write([]byte(l + "\n"))
	}
	wantHash := "fp1:" + hex.EncodeToString(hh.Sum(nil))
	ansHash, code := run(root, "--fingerprint", "--hash", "--summary-only")
	if code != 0 || ansHash.Data["fingerprint"] != wantHash || ansHash.Data["algorithm"] != "sha256" {
		t.Fatalf("hash+summary-only: exit %d, got %v want %s, data %#v", code, ansHash.Data["fingerprint"], wantHash, ansHash.Data)
	}

	// Plain listing without --fingerprint has no fingerprint field.
	ansPlain, code := run(root)
	if code != 0 {
		t.Fatalf("plain exit %d", code)
	}
	if _, has := ansPlain.Data["fingerprint"]; has {
		t.Errorf("plain listing emitted fingerprint: %#v", ansPlain.Data)
	}

	// Weak marking on FAT/exFAT/network roots for plain form, not for --hash.
	for _, token := range []string{"fat32", "exfat", "network"} {
		listRootWeaknessFn = func(string) string { return token }
		ansW, code := run(root, "--fingerprint")
		if code != 0 || ansW.Data["fingerprintWeak"] != true {
			t.Fatalf("weak %s: exit %d, %#v", token, code, ansW.Data)
		}
		reasons, _ := ansW.Data["fingerprintWeakReasons"].([]interface{})
		if len(reasons) != 1 || reasons[0] != token {
			t.Errorf("weak %s reasons: %#v", token, reasons)
		}
		ansWH, code := run(root, "--fingerprint", "--hash")
		if code != 0 {
			t.Fatalf("weak+hash %s: exit %d", token, code)
		}
		if _, has := ansWH.Data["fingerprintWeak"]; has {
			t.Errorf("weak+hash %s should not be marked weak: %#v", token, ansWH.Data)
		}
	}
	listRootWeaknessFn = func(string) string { return "" }

	// Time change changes the fingerprint.
	t1 := t0.Add(2 * time.Second)
	if err := os.Chtimes(fileA, t1, t1); err != nil {
		t.Fatal(err)
	}
	ansTime, code := run(root, "--fingerprint")
	if code != 0 || ansTime.Data["fingerprint"] == fp1 {
		t.Fatalf("mtime change kept fp1: exit %d, %#v", code, ansTime.Data)
	}

	// Size change changes the fingerprint (with mtime restored to t0).
	if err := os.WriteFile(fileA, []byte("abcd"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(fileA, t0, t0); err != nil {
		t.Fatal(err)
	}
	ansSize, code := run(root, "--fingerprint")
	if code != 0 || ansSize.Data["fingerprint"] == fp1 {
		t.Fatalf("size change kept fp1: exit %d, %#v", code, ansSize.Data)
	}

	// Resident session and index bypass.
	if _, answered, _ := sessionList([]string{root, "--fingerprint"}, "", nil); answered {
		t.Error("sessionList handled --fingerprint instead of delegating to child")
	}
	opts, err := parseListArgs([]string{root, "--fingerprint"}, inspectNow())
	if err != nil {
		t.Fatal(err)
	}
	if indexCanList(opts) {
		t.Error("indexCanList returned true for --fingerprint")
	}

	// Incomplete listing (missing root in --items-from) omits fingerprint.
	listFile := filepath.Join(t.TempDir(), "roots.txt")
	missing := filepath.Join(t.TempDir(), "does-not-exist")
	if err := os.WriteFile(listFile, []byte(root+"\r\n"+missing+"\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ansInc, code := run("--items-from", listFile, "--fingerprint")
	if code == 0 || ansInc.Data["incomplete"] != true {
		t.Fatalf("incomplete items-from: exit %d, %#v", code, ansInc.Data)
	}
	if _, has := ansInc.Data["fingerprint"]; has {
		t.Errorf("incomplete items-from emitted fingerprint: %#v", ansInc.Data)
	}

	// Incomplete listing (locked file with --hash) omits fingerprint.
	name, err := windows.UTF16PtrFromString(fileA)
	if err != nil {
		t.Fatal(err)
	}
	hLock, err := windows.CreateFile(name, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(hLock)
	ansLock, code := run(root, "--fingerprint", "--hash")
	if code == 0 || ansLock.Data["incomplete"] != true {
		t.Fatalf("locked file: exit %d, %#v", code, ansLock.Data)
	}
	if _, has := ansLock.Data["fingerprint"]; has {
		t.Errorf("locked file emitted fingerprint: %#v", ansLock.Data)
	}
}
