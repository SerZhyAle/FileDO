package statedir

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPathOverrideSkipsLegacyByDefault(t *testing.T) {
	stateDir := t.TempDir()
	legacyDir := t.TempDir()
	t.Setenv(EnvOverride, stateDir)

	legacyFile := filepath.Join(legacyDir, "legacy.txt")
	if err := os.WriteFile(legacyFile, []byte("legacy data"), 0o644); err != nil {
		t.Fatal(err)
	}

	targetName := "file.txt"
	gotPath, err := Path(targetName, legacyFile)
	if err != nil {
		t.Fatalf("Path returned error: %v", err)
	}
	expectedPath := filepath.Join(stateDir, targetName)
	if gotPath != expectedPath {
		t.Fatalf("got path %q, want %q", gotPath, expectedPath)
	}
	if _, err := os.Stat(gotPath); !os.IsNotExist(err) {
		t.Fatalf("target file %q should not exist on disk, err: %v", gotPath, err)
	}
	if data, err := os.ReadFile(legacyFile); err != nil || string(data) != "legacy data" {
		t.Fatalf("legacy file was modified or unreadable: %v, %s", err, string(data))
	}
}

func TestPathOverrideImportsLegacyWhenOptedIn(t *testing.T) {
	stateDir := t.TempDir()
	legacyDir := t.TempDir()
	t.Setenv(EnvOverride, stateDir)
	t.Setenv(EnvLegacy, "1")

	legacyFile := filepath.Join(legacyDir, "legacy.txt")
	if err := os.WriteFile(legacyFile, []byte("legacy data"), 0o644); err != nil {
		t.Fatal(err)
	}

	targetName := "file.txt"
	gotPath, err := Path(targetName, legacyFile)
	if err != nil {
		t.Fatalf("Path returned error: %v", err)
	}
	expectedPath := filepath.Join(stateDir, targetName)
	if gotPath != expectedPath {
		t.Fatalf("got path %q, want %q", gotPath, expectedPath)
	}
	importedData, err := os.ReadFile(gotPath)
	if err != nil {
		t.Fatalf("target file %q was not created: %v", gotPath, err)
	}
	if string(importedData) != "legacy data" {
		t.Fatalf("imported data %q != want %q", string(importedData), "legacy data")
	}
	if data, err := os.ReadFile(legacyFile); err != nil || string(data) != "legacy data" {
		t.Fatalf("legacy file was modified or unreadable: %v, %s", err, string(data))
	}
}

// A carried copy (SIBLING-INVOCATION 0.3 rule 7) points FILEDO_STATE_DIR at its host's data folder:
// state then lands there only, and nothing is written under %LOCALAPPDATA%\FileDO (FILEDO-0573).
func TestOverrideWritesNothingUnderLocalAppData(t *testing.T) {
	local := t.TempDir()
	stateDir := filepath.Join(t.TempDir(), "host", "filedo-state")
	t.Setenv("LOCALAPPDATA", local)
	t.Setenv(EnvOverride, stateDir)
	t.Setenv(EnvLegacy, "")

	legacy := filepath.Join(t.TempDir(), "history.json")
	if err := os.WriteFile(legacy, []byte("[]"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"history.json", "skip_files.list", "check_files.list"} {
		p, err := Path(name, legacy)
		if err != nil {
			t.Fatalf("Path(%q): %v", name, err)
		}
		if filepath.Dir(p) != stateDir {
			t.Fatalf("Path(%q) = %q, want it under %q", name, p, stateDir)
		}
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(filepath.Join(local, "FileDO")); !os.IsNotExist(err) {
		t.Fatalf("%%LOCALAPPDATA%%\\FileDO must not exist under the override, stat err = %v", err)
	}
}
