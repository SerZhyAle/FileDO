//go:build windows

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"filedo/statedir"

	"golang.org/x/sys/windows"
)

func writeBatchManifest(t *testing.T, dir string, lines ...string) string {
	t.Helper()
	manifest := filepath.Join(dir, "manifest.jsonl")
	manyWrite(t, manifest, "\ufeff"+strings.Join(lines, "\r\n")+"\r\n\r\n")
	return manifest
}

func writeBatchLine(t *testing.T, path, key, value string) string {
	t.Helper()
	b, err := json.Marshal(map[string]string{"path": path, key: value})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestWriteText_BatchWritesEveryItem(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	dir := t.TempDir()
	a, b, c := filepath.Join(dir, "a.txt"), filepath.Join(dir, "b.txt"), filepath.Join(dir, "c.bin")
	manifest := writeBatchManifest(t, dir,
		writeBatchLine(t, a, "text", "Привет\r\n"),
		writeBatchLine(t, b, "text", ""),
		writeBatchLine(t, c, "base64", "AP8Q"))

	ans, raw, code := runJSONDispatch(t, "write-text", "--writes-from", manifest, "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("batch failed: code=%d raw=%s", code, raw)
	}
	for path, want := range map[string]string{a: "Привет\r\n", b: "", c: "\x00\xff\x10"} {
		if got, err := os.ReadFile(path); err != nil || string(got) != want {
			t.Fatalf("%s = %q (%v), want %q", path, got, err, want)
		}
	}
	origStdin := writeTextStdin
	t.Cleanup(func() { writeTextStdin = origStdin })
	piped := filepath.Join(dir, "piped.txt")
	writeTextStdin = strings.NewReader(writeBatchLine(t, piped, "text", "in") + "\n")
	if _, raw, code := runJSONDispatch(t, "write-text", "--writes-from", "-", "--json"); code != 0 {
		t.Fatalf("manifest from stdin failed: code=%d raw=%s", code, raw)
	}
	if got, err := os.ReadFile(piped); err != nil || string(got) != "in" {
		t.Fatalf("piped manifest wrote %q (%v)", got, err)
	}

	files, _ := ans.Data["files"].([]interface{})
	if len(files) != 3 || ans.Numbers["files"] != float64(3) {
		t.Fatalf("expected 3 files, got %s", raw)
	}
	for _, entry := range files {
		m := entry.(map[string]interface{})
		for _, key := range []string{"path", "bytesWritten", "sha256", "created", "replaced"} {
			if _, ok := m[key]; !ok {
				t.Fatalf("data.files entry has no %q: %s", key, raw)
			}
		}
	}
}

func TestWriteText_BatchRefusesWholeRunOnOneBadItem(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	dir := t.TempDir()
	first := filepath.Join(dir, "first.txt")
	existing := filepath.Join(dir, "existing.txt")
	manyWrite(t, existing, "old")

	for name, bad := range map[string]string{
		"existing":  writeBatchLine(t, existing, "text", "new"),
		"base64":    writeBatchLine(t, filepath.Join(dir, "x.bin"), "base64", "!!"),
		"protected": writeBatchLine(t, `C:\Windows\filedo-batch.txt`, "text", "x"),
		"parent":    writeBatchLine(t, filepath.Join(dir, "none", "x.txt"), "text", "x"),
		"duplicate": writeBatchLine(t, filepath.Join(dir, "FIRST.txt"), "text", "x"),
		"stream":    writeBatchLine(t, existing+":s", "text", "x"),
		"unknown":   `{"path":"u.txt","text":"x","mode":"a"}`,
		"both":      `{"path":"u.txt","text":"x","base64":"AA=="}`,
		"notjson":   `u.txt`,
	} {
		manifest := writeBatchManifest(t, dir, writeBatchLine(t, first, "text", "1"), bad)
		ans, raw, code := runJSONDispatch(t, "write-text", "--writes-from", manifest, "--json")
		if code == 0 || !strings.Contains(raw, "line 2") {
			t.Fatalf("%s: expected a refusal naming line 2, got code=%d status=%s raw=%s", name, code, ans.Status, raw)
		}
		// The CLI and MCP spelling of the way out; never the word manifest, MCP callers sent none.
		if name == "parent" && (!strings.Contains(raw, "create-parents: true") || strings.Contains(raw, "write-text: manifest")) {
			t.Fatalf("parent: the refusal does not name create-parents: %s", raw)
		}
		if _, err := os.Stat(first); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s: the first item was written", name)
		}
		if got, _ := os.ReadFile(existing); string(got) != "old" {
			t.Fatalf("%s: existing file changed to %q", name, got)
		}
	}

	manifest := writeBatchManifest(t, dir, writeBatchLine(t, first, "text", "1"))
	for _, extra := range [][]string{{"out.txt"}, {"--text", "x"}, {"--stdin"}, {"--append"}, {"--at", "0"}, {"--truncate"}, {"--base64"}, {"--atomic"}} {
		args := append([]string{"write-text", "--writes-from", manifest, "--json"}, extra...)
		if _, raw, code := runJSONDispatch(t, args...); code != 10 {
			t.Fatalf("%v: expected exit 10, got %d (%s)", extra, code, raw)
		}
	}
}

func TestWriteText_BatchLockedTargetKeepsWrittenFiles(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	dir := t.TempDir()
	first, locked, last := filepath.Join(dir, "first.txt"), filepath.Join(dir, "locked.txt"), filepath.Join(dir, "last.txt")
	manyWrite(t, locked, "old")
	name, err := windows.UTF16PtrFromString(locked)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)

	manifest := writeBatchManifest(t, dir,
		writeBatchLine(t, first, "text", "1"),
		writeBatchLine(t, locked, "text", "2"),
		writeBatchLine(t, last, "text", "3"))
	ans, raw, code := runJSONDispatch(t, "write-text", "--writes-from", manifest, "--replace", "--json")
	if code == 0 {
		t.Fatalf("expected a failure, got %s", raw)
	}
	if got, err := os.ReadFile(first); err != nil || string(got) != "1" {
		t.Fatalf("first file = %q (%v)", got, err)
	}
	if _, err := os.Stat(last); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the item after the failed one was written")
	}
	files, _ := ans.Data["files"].([]interface{})
	if len(files) != 2 {
		t.Fatalf("expected the written and the failed item, got %s", raw)
	}
	failed := files[1].(map[string]interface{})
	if failed["path"] != locked || failed["error"] == nil {
		t.Fatalf("failed item not named: %s", raw)
	}
}

func TestWriteText_BatchNoFlushCreatesReplacesAndRefusesBad(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a.txt"), filepath.Join(dir, "b.txt")

	// 1. Batch create with --no-flush.
	manifest := writeBatchManifest(t, dir,
		writeBatchLine(t, a, "text", "alpha"),
		writeBatchLine(t, b, "base64", "eA=="))
	ans, raw, code := runJSONDispatch(t, "write-text", "--writes-from", manifest, "--no-flush", "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("batch --no-flush create failed: code=%d raw=%s", code, raw)
	}
	if got, err := os.ReadFile(a); err != nil || string(got) != "alpha" {
		t.Fatalf("a = %q (%v), want alpha", got, err)
	}
	if got, err := os.ReadFile(b); err != nil || string(got) != "x" {
		t.Fatalf("b = %q (%v), want x", got, err)
	}
	files, _ := ans.Data["files"].([]interface{})
	if len(files) != 2 || ans.Numbers["files"] != float64(2) {
		t.Fatalf("expected 2 files, got %s", raw)
	}
	first := files[0].(map[string]interface{})
	if first["created"] != true || first["replaced"] != false || first["sha256"] == "" {
		t.Fatalf("unexpected create entry: %s", raw)
	}

	// 2. Batch replace with --no-flush.
	manifest2 := writeBatchManifest(t, dir,
		writeBatchLine(t, a, "text", "beta"),
		writeBatchLine(t, b, "text", "y"))
	ans, raw, code = runJSONDispatch(t, "write-text", "--writes-from", manifest2, "--replace", "--no-flush", "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("batch --no-flush replace failed: code=%d raw=%s", code, raw)
	}
	if got, err := os.ReadFile(a); err != nil || string(got) != "beta" {
		t.Fatalf("a after replace = %q (%v), want beta", got, err)
	}
	files, _ = ans.Data["files"].([]interface{})
	first = files[0].(map[string]interface{})
	if first["created"] != false || first["replaced"] != true {
		t.Fatalf("unexpected replace entry: %s", raw)
	}

	// 3. --no-flush rejects inline value.
	if _, raw, code := runJSONDispatch(t, "write-text", "--writes-from", manifest2, "--no-flush=1", "--json"); code != 10 {
		t.Fatalf("--no-flush=1: expected exit 10, got %d (%s)", code, raw)
	}

	// 4. All-checked-before-first-write still holds with --no-flush.
	c := filepath.Join(dir, "c.txt")
	badManifest := writeBatchManifest(t, dir,
		writeBatchLine(t, c, "text", "should-not-exist"),
		writeBatchLine(t, a, "text", "refused-without-replace"))
	if _, raw, code := runJSONDispatch(t, "write-text", "--writes-from", badManifest, "--no-flush", "--json"); code == 0 {
		t.Fatalf("expected refusal without --replace, got %s", raw)
	}
	if _, err := os.Stat(c); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("first item %s was written despite later refusal", c)
	}

	// 5. Single-file --no-flush works on create and replace.
	single := filepath.Join(dir, "single.txt")
	if _, raw, code := runJSONDispatch(t, "write-text", single, "--text", "one", "--no-flush", "--json"); code != 0 {
		t.Fatalf("single --no-flush create failed: code=%d raw=%s", code, raw)
	}
	if _, raw, code := runJSONDispatch(t, "write-text", single, "--text", "two", "--replace", "--no-flush", "--json"); code != 0 {
		t.Fatalf("single --no-flush replace failed: code=%d raw=%s", code, raw)
	}
	if got, err := os.ReadFile(single); err != nil || string(got) != "two" {
		t.Fatalf("single = %q (%v), want two", got, err)
	}
}

func TestWriteText_BatchEditTurnTimeout(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a.txt"), filepath.Join(dir, "b.txt")
	manyWrite(t, a, "before-a")
	manyWrite(t, b, "before-b")

	manifest := writeBatchManifest(t, dir,
		writeBatchLine(t, a, "text", "after-a"),
		writeBatchLine(t, b, "text", "after-b"))

	rel, err := acquireEditTurns(context.Background(), []string{b})
	if err != nil {
		t.Fatal(err)
	}
	defer rel()

	prevWait := editTurnWaitOverride
	editTurnWaitOverride = 120 * time.Millisecond
	t.Cleanup(func() { editTurnWaitOverride = prevWait })

	ans, raw, code := runJSONDispatch(t, "write-text", "--writes-from", manifest, "--replace", "--json")
	if code != 12 || ans.Status != "refused" || ans.Reason != reasonFileInUse {
		t.Fatalf("expected exit 12 refused %s, got code=%d status=%q reason=%q raw=%s", reasonFileInUse, code, ans.Status, ans.Reason, raw)
	}
	if !strings.Contains(ans.Message, "still being edited by another FileDO command") {
		t.Fatalf("unexpected timeout message: %q", ans.Message)
	}
	if gotA, err := os.ReadFile(a); err != nil || string(gotA) != "before-a" {
		t.Fatalf("first item a changed despite lock timeout on b: got %q (%v)", gotA, err)
	}
	if gotB, err := os.ReadFile(b); err != nil || string(gotB) != "before-b" {
		t.Fatalf("second item b changed despite lock timeout: got %q (%v)", gotB, err)
	}
}

func TestWriteText_BatchOverlappingReversedTargetsNoDeadlock(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a.txt"), filepath.Join(dir, "b.txt")
	manyWrite(t, a, "init")
	manyWrite(t, b, "init")

	prevWait := editTurnWaitOverride
	editTurnWaitOverride = 5 * time.Second
	t.Cleanup(func() { editTurnWaitOverride = prevWait })

	for r := range 10 {
		valAB := fmt.Sprintf("AB-%02d", r)
		valBA := fmt.Sprintf("BA-%02d", r)
		manifestAB := writeBatchManifest(t, dir,
			writeBatchLine(t, a, "text", valAB),
			writeBatchLine(t, b, "text", valAB))
		manifestBA := writeBatchManifest(t, dir,
			writeBatchLine(t, b, "text", valBA),
			writeBatchLine(t, a, "text", valBA))

		oAB, err := parseWriteTextArgs([]string{"--writes-from", manifestAB, "--replace"})
		if err != nil {
			t.Fatal(err)
		}
		oBA, err := parseWriteTextArgs([]string{"--writes-from", manifestBA, "--replace"})
		if err != nil {
			t.Fatal(err)
		}

		var wg sync.WaitGroup
		errs := make(chan error, 2)
		wg.Add(2)
		go func() {
			defer wg.Done()
			if err := runWriteTextBatch(oAB, maxWriteTextBytes); err != nil {
				errs <- fmt.Errorf("round %d AB: %w", r, err)
			}
		}()
		go func() {
			defer wg.Done()
			if err := runWriteTextBatch(oBA, maxWriteTextBytes); err != nil {
				errs <- fmt.Errorf("round %d BA: %w", r, err)
			}
		}()
		wg.Wait()
		close(errs)
		for err := range errs {
			t.Fatalf("overlapping reversed batch failed: %v", err)
		}

		gotA, err := os.ReadFile(a)
		if err != nil {
			t.Fatal(err)
		}
		gotB, err := os.ReadFile(b)
		if err != nil {
			t.Fatal(err)
		}
		if (string(gotA) != valAB || string(gotB) != valAB) && (string(gotA) != valBA || string(gotB) != valBA) {
			t.Fatalf("round %d: mismatched batch outputs a=%q b=%q (want both %q or both %q)", r, gotA, gotB, valAB, valBA)
		}
		if left, _ := filepath.Glob(filepath.Join(dir, "*.filedo-partial")); len(left) > 0 {
			t.Fatalf("round %d: partial files left: %v", r, left)
		}
	}
	resetRunOutcome()
}

func TestWriteText_BatchExpectVersionGuard(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	dir := t.TempDir()
	first := filepath.Join(dir, "first.txt")
	second := filepath.Join(dir, "second.txt")
	newDir := filepath.Join(dir, "created-sub")
	newFile := filepath.Join(newDir, "third.txt")
	manyWrite(t, first, "f1")
	manyWrite(t, second, "s1")
	verF1 := fileVersionFromBytes([]byte("f1"))
	verS1 := fileVersionFromBytes([]byte("s1"))

	// Combining --writes-from with --expect-version is refused with exit 10.
	manifest := writeBatchManifest(t, dir, writeBatchLine(t, first, "text", "f2"))
	if _, raw, code := runJSONDispatch(t, "write-text", "--writes-from", manifest, "--expect-version", verF1, "--json"); code != 10 {
		t.Fatalf("--writes-from + --expect-version: code=%d raw=%s", code, raw)
	}

	// Invalid expectVersion token in manifest row is refused with exit 10 bad-argument.
	badManifest := writeBatchManifest(t, dir, fmt.Sprintf(`{"path":%q,"text":"x","expectVersion":"bogus"}`, first))
	if ans, raw, code := runJSONDispatch(t, "write-text", "--writes-from", badManifest, "--replace", "--json"); code != 10 || ans.Reason != reasonBadArgument {
		t.Fatalf("bad manifest expectVersion: code=%d reason=%q raw=%s", code, ans.Reason, raw)
	}

	// Mismatch on item 2 (modified, deleted, created) aborts the entire batch with ZERO writes or folders created.
	for _, tc := range []struct {
		name     string
		item2    string
		wantKind string
		wantAct  string
	}{
		{
			name:     "modified",
			item2:    fmt.Sprintf(`{"path":%q,"text":"s2","mode":"replace","expectVersion":%q}`, second, fileVersionFromBytes([]byte("stale"))),
			wantKind: versionChangeModified,
			wantAct:  verS1,
		},
		{
			name:     "deleted",
			item2:    fmt.Sprintf(`{"path":%q,"text":"s2","mode":"replace","expectVersion":%q}`, filepath.Join(dir, "gone.txt"), verS1),
			wantKind: versionChangeDeleted,
			wantAct:  versionTokenMissing,
		},
		{
			name:     "created",
			item2:    fmt.Sprintf(`{"path":%q,"text":"s2","expectVersion":"missing"}`, second),
			wantKind: versionChangeCreated,
			wantAct:  verS1,
		},
	} {
		m := writeBatchManifest(t, dir,
			fmt.Sprintf(`{"path":%q,"text":"f2","mode":"replace","expectVersion":%q}`, first, verF1),
			tc.item2,
			fmt.Sprintf(`{"path":%q,"text":"t1"}`, newFile),
		)
		ans, raw, code := runJSONDispatch(t, "write-text", "--writes-from", m, "--create-parents", "--json")
		if code != 12 || ans.Reason != reasonSourceChanged || ans.Data["changeKind"] != tc.wantKind || ans.Data["actualVersion"] != tc.wantAct {
			t.Fatalf("%s: code=%d reason=%q data=%+v raw=%s", tc.name, code, ans.Reason, ans.Data, raw)
		}
		if got, _ := os.ReadFile(first); string(got) != "f1" {
			t.Fatalf("%s: item 1 was modified (%q)", tc.name, got)
		}
		if _, err := os.Stat(newDir); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s: parent folder was created before mismatch refusal", tc.name)
		}
	}

	// Matching versions succeed across replace, append, and --if-changed, emitting files[].version.
	appendFile := filepath.Join(dir, "app.txt")
	manyWrite(t, appendFile, "head-")
	verApp := fileVersionFromBytes([]byte("head-"))
	okManifest := writeBatchManifest(t, dir,
		fmt.Sprintf(`{"path":%q,"text":"f2","mode":"replace","expectVersion":%q}`, first, verF1),
		fmt.Sprintf(`{"path":%q,"text":"s1","mode":"replace","expectVersion":%q}`, second, verS1),
		fmt.Sprintf(`{"path":%q,"text":"tail","mode":"append","expectVersion":%q}`, appendFile, verApp),
	)
	ans, raw, code := runJSONDispatch(t, "write-text", "--writes-from", okManifest, "--json")
	if code != 0 {
		t.Fatalf("matching batch failed: code=%d raw=%s", code, raw)
	}
	files := ans.Data["files"].([]interface{})
	wantVers := []string{
		fileVersionFromBytes([]byte("f2")),
		fileVersionFromBytes([]byte("s1")),
		fileVersionFromBytes([]byte("head-tail")),
	}
	for i, want := range wantVers {
		if got := files[i].(map[string]interface{})["version"]; got != want {
			t.Errorf("files[%d].version = %#v, want %q", i, got, want)
		}
	}

	// Matching batch with --if-changed emits version on skipped-unchanged entry.
	verF2 := fileVersionFromBytes([]byte("f2"))
	skipManifest := writeBatchManifest(t, dir,
		fmt.Sprintf(`{"path":%q,"text":"f2","expectVersion":%q}`, first, verF2),
	)
	ans, raw, code = runJSONDispatch(t, "write-text", "--writes-from", skipManifest, "--if-changed", "--json")
	if code != 0 {
		t.Fatalf("if-changed guarded batch failed: code=%d raw=%s", code, raw)
	}
	f0 := ans.Data["files"].([]interface{})[0].(map[string]interface{})
	if f0["status"] != writeSkippedUnchanged || f0["version"] != verF2 {
		t.Fatalf("unexpected skipped entry: %+v", f0)
	}
}
