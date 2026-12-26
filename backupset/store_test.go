package backupset

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filedo/statedir"
)

func TestStoreCRUDAndCaseInsensitive(t *testing.T) {
	stateRoot := t.TempDir()
	t.Setenv(statedir.EnvOverride, stateRoot)

	store := NewStore()
	wantDir := filepath.Join(stateRoot, "backup-sets")
	gotDir, err := store.Dir()
	if err != nil {
		t.Fatalf("Dir() error: %v", err)
	}
	if gotDir != wantDir {
		t.Fatalf("Dir() = %q, want %q", gotDir, wantDir)
	}

	// Missing directory behaves cleanly.
	if exists, err := store.Exists("Work"); err != nil || exists {
		t.Fatalf("Exists on empty store = (%v, %v), want (false, nil)", exists, err)
	}
	if list, err := store.List(); err != nil || len(list) != 0 {
		t.Fatalf("List on empty store = (%d, %v), want (0, nil)", len(list), err)
	}
	if _, err := store.Load("Work"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Load missing = %v, want ErrNotFound", err)
	}

	now := time.Date(2026, 12, 23, 14, 0, 0, 0, time.UTC)
	srcDir := t.TempDir()
	set, err := NewSet("Work", now)
	if err != nil {
		t.Fatal(err)
	}
	set.Items = []Item{{Kind: ItemKindDir, Path: srcDir, Label: "projects"}}
	set.Excludes = []ExcludeRule{{Kind: ExcludeKindPath, Pattern: "state"}}
	set.SecretIncludes = []string{".env"}

	if err := store.Save(set); err != nil {
		t.Fatalf("Save error: %v", err)
	}

	// Expected file location honors FILEDO_STATE_DIR.
	wantFile := filepath.Join(stateRoot, "backup-sets", "Work.json")
	if _, err := os.Stat(wantFile); err != nil {
		t.Fatalf("expected file %q to exist: %v", wantFile, err)
	}

	// Case-insensitive Exists and Load.
	if exists, err := store.Exists("wOrK"); err != nil || !exists {
		t.Fatalf("Exists(wOrK) = (%v, %v), want (true, nil)", exists, err)
	}
	loaded, err := store.Load("WORK")
	if err != nil {
		t.Fatalf("Load(WORK) error: %v", err)
	}
	if loaded.Name != "Work" || len(loaded.Items) != 1 || loaded.Items[0].Path != srcDir {
		t.Fatalf("unexpected loaded set: %+v", loaded)
	}

	// Overwrite with different casing replaces in place without creating duplicates.
	set2 := *set
	set2.Name = "work"
	set2.UpdatedAt = now.Add(time.Minute)
	if err := store.Save(&set2); err != nil {
		t.Fatalf("Save(work) error: %v", err)
	}
	entries, err := os.ReadDir(wantDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("expected 1 file after case-variant save, got %d", len(entries))
	}

	// Save a second set and confirm sorted List().
	alpha, err := NewSet("alpha", now)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Save(alpha); err != nil {
		t.Fatal(err)
	}
	list, err := store.List()
	if err != nil {
		t.Fatalf("List error: %v", err)
	}
	if len(list) != 2 || list[0].Name != "alpha" || list[1].Name != "work" {
		t.Fatalf("unexpected List result: %+v", list)
	}

	// No stray temp files remain.
	entries, err = os.ReadDir(wantDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, de := range entries {
		if strings.Contains(de.Name(), ".tmp-") {
			t.Fatalf("stray temp file left in store: %s", de.Name())
		}
	}

	// Case-insensitive Delete.
	if err := store.Delete("WORK"); err != nil {
		t.Fatalf("Delete(WORK) error: %v", err)
	}
	if exists, err := store.Exists("work"); err != nil || exists {
		t.Fatalf("Exists after Delete = (%v, %v), want (false, nil)", exists, err)
	}
	if err := store.Delete("work"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second Delete = %v, want ErrNotFound", err)
	}
}

func TestStoreRejectsCorruptAndWrongSchema(t *testing.T) {
	dir := t.TempDir()
	store := NewStoreAt(dir)

	if err := os.WriteFile(filepath.Join(dir, "bad.json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Load("bad"); err == nil {
		t.Fatalf("expected error loading corrupt json")
	}

	if err := os.WriteFile(filepath.Join(dir, "old.json"), []byte(`{"schemaVersion":2,"name":"old","items":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Load("old"); err == nil {
		t.Fatalf("expected error loading wrong schemaVersion")
	}

	if err := os.WriteFile(filepath.Join(dir, "mismatch.json"), []byte(`{"schemaVersion":1,"name":"other","items":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Load("mismatch"); err == nil {
		t.Fatalf("expected error loading mismatched internal name")
	}
}
