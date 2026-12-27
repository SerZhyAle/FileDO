//go:build windows

package main

import (
	"os"
	"path/filepath"
	"testing"
)

// TestReadTextIfExists (FILEDO-1603): a missing file is a row with exit 0 only
// with --if-exists; --include-stat adds modTime and kind; every other failure of
// a part stays a failure.
func TestReadTextIfExists(t *testing.T) {
	dir := t.TempDir()
	there := filepath.Join(dir, "there.txt")
	if err := os.WriteFile(there, []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gone := filepath.Join(dir, "no", "gone.txt")

	if _, raw, code := runJSONDispatch(t, "read-text", gone, "--json"); code != 11 {
		t.Fatalf("without the flag: exit %d\n%s", code, raw)
	}
	for _, flag := range []string{"--if-exists", "--allow-missing"} {
		ans, raw, code := runJSONDispatch(t, "read-text", gone, flag, "--json")
		if code != 0 || ans.Data["exists"] != false || ans.Data["status"] != "missing" {
			t.Fatalf("%s: exit %d\n%s", flag, code, raw)
		}
	}

	ans, raw, code := runJSONDispatch(t, "read-text", there, "--include-stat", "--if-exists", "--json")
	if code != 0 || ans.Data["exists"] != true || ans.Data["kind"] != "file" || ans.Data["modTime"] == nil {
		t.Fatalf("present: exit %d\n%s", code, raw)
	}

	ans, raw, code = runJSONDispatch(t, "read-text", there, gone, "--if-exists", "--json")
	parts, _ := ans.Data["parts"].([]interface{})
	if code != 0 || len(parts) != 2 || parts[1].(map[string]interface{})["status"] != "missing" {
		t.Fatalf("two files: exit %d\n%s", code, raw)
	}

	// A folder is there and cannot be read: still a failure.
	if _, raw, code = runJSONDispatch(t, "read-text", dir, gone, "--if-exists", "--json"); code != 10 {
		t.Fatalf("folder: exit %d\n%s", code, raw)
	}
}
