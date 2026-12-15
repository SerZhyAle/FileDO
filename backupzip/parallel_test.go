package backupzip

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sync/atomic"
	"testing"
	"time"
)

func TestWalkParallelEquivalenceAndStop(t *testing.T) {
	src := filepath.Join(t.TempDir(), "Tree")
	files := map[string][]byte{
		"a.txt":                []byte("alpha"),
		"sub/b.bin":            noise(16 << 10),
		"sub/deeper/cyr-ё.txt": []byte("cyrillic"),
		"sub/deeper/empty.bin": {},
		"other/c.dat":          bytes.Repeat([]byte("z"), 4096),
	}
	writeTree(t, src, files)
	if err := os.MkdirAll(filepath.Join(src, "empty-dir"), 0o755); err != nil {
		t.Fatal(err)
	}

	seq, err := Walk(src, WalkOptions{Workers: 1})
	if err != nil {
		t.Fatal(err)
	}
	par, err := Walk(src, WalkOptions{Workers: 4})
	if err != nil {
		t.Fatal(err)
	}
	if seq.Files != par.Files || seq.Bytes != par.Bytes || !reflect.DeepEqual(seq.Entries, par.Entries) {
		t.Fatalf("Walk parallel mismatch:\nseq=%+v\npar=%+v", seq, par)
	}

	if _, err := Walk(src, WalkOptions{Workers: 4, Stop: func() bool { return true }}); !errors.Is(err, ErrStopped) {
		t.Fatalf("expected ErrStopped, got %v", err)
	}
}

func TestPackParallelRoundTripLevelsAndLargeFile(t *testing.T) {
	src := filepath.Join(t.TempDir(), "Photos")
	files := map[string][]byte{
		"small1.txt":            bytes.Repeat([]byte("text compresses well "), 500),
		"sub/small2.bin":        noise(128 << 10),
		"sub/deeper/файл-ё.txt": []byte("unicode entry"),
		"empty.dat":             {},
		"large.bin":             bytes.Repeat([]byte("0123456789abcdef"), (5<<20)/16), // > 4 MiB fallback path
		"tail.txt":              []byte("after large file"),
	}
	writeTree(t, src, files)
	mt := time.Date(2026, 3, 14, 9, 26, 54, 0, time.UTC)
	for rel := range files {
		_ = os.Chtimes(filepath.Join(src, filepath.FromSlash(rel)), mt, mt)
	}

	w, err := Walk(src, WalkOptions{Workers: 4})
	if err != nil {
		t.Fatal(err)
	}

	for _, level := range []int{0, 6} {
		dst := filepath.Join(t.TempDir(), fmt.Sprintf("out-L%d.zip", level))
		res, err := Pack(dst, w, PackOptions{
			Level:       level,
			Name:        "Photos",
			Workers:     4,
			ReadWorkers: 2,
		})
		if err != nil {
			t.Fatalf("Pack level %d failed: %v", level, err)
		}
		if res.Files != w.Files || res.Bytes != w.Bytes {
			t.Fatalf("Pack level %d counts = %+v, want files=%d bytes=%d", level, res, w.Files, w.Bytes)
		}

		if err := VerifyParallel(dst, res.Files, res.Bytes, 4, nil); err != nil {
			t.Fatalf("VerifyParallel level %d failed: %v", level, err)
		}

		var prevFiles, prevBytes int64
		var progCalls atomic.Int64
		vr, err := VerifyArchive(dst, VerifyArchiveOptions{
			Workers: 4,
			Progress: func(f, b int64) {
				progCalls.Add(1)
				if f < prevFiles || b < prevBytes {
					t.Errorf("non-monotonic progress: (%d,%d) after (%d,%d)", f, b, prevFiles, prevBytes)
				}
				prevFiles, prevBytes = f, b
			},
		})
		if err != nil {
			t.Fatalf("VerifyArchive level %d failed: %v", level, err)
		}
		if vr.Files != w.Files || vr.Bytes != w.Bytes || vr.SourceName != "Photos" {
			t.Fatalf("VerifyArchive result = %+v", vr)
		}
		if progCalls.Load() == 0 {
			t.Errorf("expected Progress calls for level %d", level)
		}

		zr, err := zip.OpenReader(dst)
		if err != nil {
			t.Fatal(err)
		}
		entries, err := ScreenEntries(zr.File)
		if err != nil {
			zr.Close()
			t.Fatal(err)
		}
		back := filepath.Join(t.TempDir(), fmt.Sprintf("back-L%d", level))
		if err := os.MkdirAll(back, 0o755); err != nil {
			zr.Close()
			t.Fatal(err)
		}
		if _, _, err := Unpack(back, entries, UnpackOptions{}); err != nil {
			zr.Close()
			t.Fatal(err)
		}
		zr.Close()

		got := readTree(t, back)
		for rel, want := range files {
			if !bytes.Equal(got[rel], want) {
				t.Errorf("level %d restored %s differs", level, rel)
			}
		}
	}
}

func TestPackAndVerifyParallelStopAndErrors(t *testing.T) {
	src := filepath.Join(t.TempDir(), "Docs")
	writeTree(t, src, map[string][]byte{
		"a.txt": bytes.Repeat([]byte("alpha "), 2000),
		"b.txt": bytes.Repeat([]byte("beta "), 2000),
		"c.txt": noise(32 << 10),
	})
	w, err := Walk(src, WalkOptions{Workers: 2})
	if err != nil {
		t.Fatal(err)
	}

	// Stop during parallel Pack leaves no final zip.
	stopDst := filepath.Join(t.TempDir(), "stopped.zip")
	if _, err := Pack(stopDst, w, PackOptions{
		Level:   6,
		Name:    "Docs",
		Workers: 4,
		Stop:    func() bool { return true },
	}); !errors.Is(err, ErrStopped) {
		t.Fatalf("expected ErrStopped from Pack, got %v", err)
	}
	if _, err := os.Stat(stopDst); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stopped Pack left %s", stopDst)
	}

	// Corrupted stored archive fails VerifyParallel and VerifyArchive with workers > 1.
	dst := filepath.Join(t.TempDir(), "stored.zip")
	res, err := Pack(dst, w, PackOptions{Level: 0, Name: "Docs", Workers: 4})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	at := bytes.Index(raw, []byte("alpha alpha alpha"))
	if at < 0 {
		t.Fatal("stored marker missing")
	}
	raw[at+2] ^= 0xFF
	bad := filepath.Join(t.TempDir(), "bad.zip")
	if err := os.WriteFile(bad, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := VerifyParallel(bad, res.Files, res.Bytes, 4, nil); !errors.Is(err, ErrVerify) {
		t.Fatalf("VerifyParallel corrupted = %v, want ErrVerify", err)
	}
	if _, err := VerifyArchive(bad, VerifyArchiveOptions{Workers: 4}); !errors.Is(err, ErrChecksum) {
		t.Fatalf("VerifyArchive corrupted = %v, want ErrChecksum", err)
	}
	if err := VerifyParallel(dst, res.Files, res.Bytes, 4, func() bool { return true }); !errors.Is(err, ErrStopped) {
		t.Fatalf("VerifyParallel stopped = %v, want ErrStopped", err)
	}
}
