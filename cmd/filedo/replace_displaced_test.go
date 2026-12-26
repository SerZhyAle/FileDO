package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// A source held open without delete sharing cannot be renamed: the command must
// fail and leave the destination where it was, with and without undo.
func TestReplaceMove_FailedRenameKeepsDestination(t *testing.T) {
	for _, extra := range [][]string{{"--permanent"}, nil} {
		work, _ := setupUndoTestEnv(t)
		src := filepath.Join(work, "new.tmp")
		dst := filepath.Join(work, "ledger.jsonl")
		if err := os.WriteFile(src, []byte("new"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dst, []byte("old"), 0o644); err != nil {
			t.Fatal(err)
		}
		held, err := os.Open(src)
		if err != nil {
			t.Fatal(err)
		}
		args := append([]string{"move", src, dst, "--replace", "--yes", "--json"}, extra...)
		_, raw, code := runJSONDispatch(t, args...)
		_ = held.Close()
		if code == 0 {
			t.Fatalf("%v: move of a held source succeeded: %s", extra, raw)
		}
		if data, err := os.ReadFile(dst); err != nil || string(data) != "old" {
			t.Fatalf("%v: dst=%q err=%v, want old; %s", extra, data, err, raw)
		}
		if !fileExists(src) {
			t.Fatalf("%v: source is gone", extra)
		}
	}
}

// FILEDO-1081: a source that vanishes before the rename must not take the
// destination with it.
func TestReplaceMove_VanishedSourceKeepsDestination(t *testing.T) {
	work := t.TempDir()
	dst := filepath.Join(work, "ledger.jsonl")
	if err := os.WriteFile(dst, []byte("old"), 0o444); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(dst, 0o644) }()

	var s *dupUndoSession // the permanent path
	if err := s.replaceMoveFile(context.Background(), filepath.Join(work, "gone.tmp"), dst, 3); err == nil {
		t.Fatal("expected an error for a missing source")
	}
	if data, err := os.ReadFile(dst); err != nil || string(data) != "old" {
		t.Fatalf("dst=%q err=%v, want old", data, err)
	}
	if info, err := os.Stat(dst); err != nil || info.Mode().Perm()&0o200 != 0 {
		t.Fatalf("dst lost its read-only attribute: %v %v", info, err)
	}

	src := filepath.Join(work, "new.tmp")
	if err := os.WriteFile(src, []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := s.replaceMoveFile(context.Background(), src, dst, 3); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(dst); string(data) != "new" || fileExists(src) {
		t.Fatalf("dst=%q srcExists=%v, want new and no source", data, fileExists(src))
	}
}
