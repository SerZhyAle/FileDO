//go:build windows

package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"filedo/statedir"
)

func TestWriteText_BatchModesParentsAndDirs(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	dir := t.TempDir()
	old := filepath.Join(dir, "old.txt")
	manyWrite(t, old, "a")
	deep := filepath.Join(dir, "x", "y", "new.txt")
	empty := filepath.Join(dir, "x", "empty")
	wide := filepath.Join(dir, "wide.txt")
	row := func(m map[string]interface{}) string { return jsonLine(t, m) }
	manifest := writeBatchManifest(t, dir,
		row(map[string]interface{}{"path": old, "text": "b", "mode": "append"}),
		row(map[string]interface{}{"path": deep, "text": "n", "mode": "create"}),
		row(map[string]interface{}{"path": empty, "kind": "dir"}),
		row(map[string]interface{}{"path": wide, "text": "A", "encoding": "utf-16le", "bom": true}))

	if _, raw, code := runJSONDispatch(t, "write-text", "--writes-from", manifest, "--json"); code == 0 {
		t.Fatalf("a missing parent was taken without --create-parents: %s", raw)
	}
	if got, _ := os.ReadFile(old); string(got) != "a" {
		t.Fatalf("a refused run appended: %q", got)
	}

	ans, raw, code := runJSONDispatch(t, "write-text", "--writes-from", manifest, "-p", "--json")
	if code != 0 {
		t.Fatalf("code=%d raw=%s", code, raw)
	}
	for path, want := range map[string]string{old: "ab", deep: "n", wide: "\xff\xfeA\x00"} {
		if got, err := os.ReadFile(path); err != nil || string(got) != want {
			t.Fatalf("%s = %q (%v), want %q", path, got, err, want)
		}
	}
	if info, err := os.Stat(empty); err != nil || !info.IsDir() {
		t.Fatalf("no folder %s: %v", empty, err)
	}
	if made, _ := ans.Data["createdFolders"].([]interface{}); len(made) != 3 {
		t.Fatalf("createdFolders: %s", raw)
	}
}

func TestWriteText_IfChangedKeepsAnIdenticalFile(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	dir := t.TempDir()
	same := filepath.Join(dir, "same.txt")
	manyWrite(t, same, "v")
	stamp := time.Now().Add(-48 * time.Hour).Truncate(time.Second)
	if err := os.Chtimes(same, stamp, stamp); err != nil {
		t.Fatal(err)
	}

	ans, raw, code := runJSONDispatch(t, "write-text", same, "--text", "v", "--if-changed", "--json")
	if code != 0 || ans.Data["status"] != writeSkippedUnchanged {
		t.Fatalf("code=%d raw=%s", code, raw)
	}
	manifest := writeBatchManifest(t, dir, writeBatchLine(t, same, "text", "v"))
	if _, raw, code := runJSONDispatch(t, "write-text", "--writes-from", manifest, "--if-changed", "--json"); code != 0 {
		t.Fatalf("batch: code=%d raw=%s", code, raw)
	}
	if info, err := os.Stat(same); err != nil || !info.ModTime().Equal(stamp) {
		t.Fatalf("the time changed: %v", err)
	}
	if _, raw, code := runJSONDispatch(t, "write-text", same, "--text", "w", "--if-changed", "--json"); code == 0 {
		t.Fatalf("other content was written without --replace: %s", raw)
	}
}

func TestWriteText_FileWhereAFolderIsNeededWritesNothing(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	dir := t.TempDir()
	first := filepath.Join(dir, "n", "f")
	manifest := writeBatchManifest(t, dir,
		writeBatchLine(t, first, "text", "1"),
		writeBatchLine(t, filepath.Join(first, "g"), "text", "2"))
	if _, raw, code := runJSONDispatch(t, "write-text", "--writes-from", manifest, "--create-parents", "--json"); code != 10 {
		t.Fatalf("code=%d raw=%s", code, raw)
	}
	if _, err := os.Stat(filepath.Join(dir, "n")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a refused run made a folder: %v", err)
	}
}

func TestMcpWriteTextSingleAndBatch(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	dir := t.TempDir()
	t.Chdir(dir)
	if _, raw, code := mcpTestRun(t, "write_text", map[string]interface{}{"path": `a\b.txt`, "text": "q \"r\"\n--replace", "create_parents": true}); code != 0 {
		t.Fatalf("code=%d raw=%s", code, raw)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "a", "b.txt")); string(got) != "q \"r\"\n--replace" {
		t.Fatalf("got %q", got)
	}
	if _, raw, code := mcpTestRun(t, "write_text", map[string]interface{}{"writes": []map[string]interface{}{
		{"path": `a\b.txt`, "text": "z", "mode": "replace"}, {"path": "d", "kind": "dir"}}}); code != 0 {
		t.Fatalf("batch: code=%d raw=%s", code, raw)
	}
	if _, err := mcpTestLine(t, "write_text", map[string]interface{}{"path": "a", "writes": []map[string]string{{"path": "b", "text": ""}}}); err == nil {
		t.Fatal("path and writes were both taken")
	}
}

func jsonLine(t *testing.T, value map[string]interface{}) string {
	t.Helper()
	b, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
