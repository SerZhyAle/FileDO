package backupzip

import (
	"archive/zip"
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"filedo/fsx"
)

func TestResume_UnpackSkipsMatchingCRCEntries(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "Src")
	writeTree(t, src, map[string][]byte{
		"keep.txt":    []byte("already extracted cleanly"),
		"extract.txt": []byte("needs extraction"),
		"corrupt.txt": []byte("expected valid content"),
	})

	w, err := Walk(src, WalkOptions{})
	if err != nil {
		t.Fatal(err)
	}
	arc := filepath.Join(dir, "arc.zip")
	if _, err := Pack(arc, w, PackOptions{Level: 0, Name: "Src"}); err != nil {
		t.Fatal(err)
	}

	dst := filepath.Join(dir, "dst")
	if err := os.MkdirAll(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dst, "keep.txt"), []byte("already extracted cleanly"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dst, "corrupt.txt"), []byte("stale wrong bytes"), 0o644); err != nil {
		t.Fatal(err)
	}

	zr, err := zip.OpenReader(arc)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	entries, err := ScreenEntries(zr.File)
	if err != nil {
		t.Fatal(err)
	}

	var resumed []string
	n, _, err := Unpack(dst, entries, UnpackOptions{
		Resume: true,
		OnEntryResumed: func(rel string, _ int64) {
			resumed = append(resumed, rel)
		},
	})
	if err != nil {
		t.Fatalf("Unpack resume failed: %v", err)
	}
	if n != 3 {
		t.Fatalf("files=%d, want 3", n)
	}
	if len(resumed) != 1 || resumed[0] != "keep.txt" {
		t.Fatalf("resumed=%v, want [keep.txt]", resumed)
	}
	got := readTree(t, dst)
	if !bytes.Equal(got["corrupt.txt"], []byte("expected valid content")) {
		t.Fatalf("corrupt.txt was not overwritten: %q", got["corrupt.txt"])
	}
	if !bytes.Equal(got["extract.txt"], []byte("needs extraction")) {
		t.Fatalf("extract.txt missing: %q", got["extract.txt"])
	}
}

func TestResume_PackKeepPartialAndReuseUnchanged(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "PackSrc")
	writeTree(t, src, map[string][]byte{
		"a.txt": bytes.Repeat([]byte("A"), 4096),
		"b.txt": bytes.Repeat([]byte("B"), 4096),
	})
	w, err := Walk(src, WalkOptions{})
	if err != nil {
		t.Fatal(err)
	}

	outZip := filepath.Join(dir, "out.zip")
	var packed atomic.Int64
	stopAfterOne := func() bool { return packed.Load() >= 1 }
	res1, err := Pack(outZip, w, PackOptions{
		Level:             0,
		Name:              "PackSrc",
		Workers:           1,
		Stop:              stopAfterOne,
		KeepPartialOnStop: true,
		OnEntryPacked: func(Entry) {
			packed.Add(1)
		},
	})
	if !errors.Is(err, ErrStopped) {
		t.Fatalf("expected ErrStopped, got %v", err)
	}
	if res1.PartialPath == "" {
		t.Fatal("expected preserved PartialPath")
	}

	priorPath := outZip + ".prior" + fsx.PartialSuffix
	if err := os.Rename(res1.PartialPath, priorPath); err != nil {
		t.Fatal(err)
	}
	res2, err := Pack(outZip, w, PackOptions{
		Level:        0,
		Name:         "PackSrc",
		Workers:      1,
		PriorZipPath: priorPath,
		ReuseEntry:   func(rel string) bool { return rel == "a.txt" },
	})
	if err != nil {
		t.Fatalf("resumed Pack failed: %v", err)
	}
	if res2.ResumedFiles != 1 {
		t.Fatalf("ResumedFiles=%d, want 1", res2.ResumedFiles)
	}
}
