//go:build windows

package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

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
