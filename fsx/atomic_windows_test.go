package fsx

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestOpenPartialForResume_TruncatesAndCommitsAtomically(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "movie.bin")
	partial := dst + PartialSuffix

	confirmed := []byte("0123456789ABCDEF")
	junk := []byte("UNCONFIRMED_TRAILING_BYTES")
	if err := os.WriteFile(partial, append(append([]byte{}, confirmed...), junk...), 0o644); err != nil {
		t.Fatal(err)
	}

	pf, err := OpenPartialForResume(dst, int64(len(confirmed)))
	if err != nil {
		t.Fatalf("OpenPartialForResume: %v", err)
	}
	remainder := []byte("GHIJKLMNOP")
	if _, err := pf.Write(remainder); err != nil {
		pf.Abort()
		t.Fatalf("Write remainder: %v", err)
	}
	wantTime := time.Date(2026, 12, 13, 10, 30, 0, 0, time.UTC)
	if err := pf.Commit(wantTime, false); err != nil {
		t.Fatalf("Commit: %v", err)
	}

	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatalf("ReadFile dst: %v", err)
	}
	want := append(append([]byte{}, confirmed...), remainder...)
	if !bytes.Equal(got, want) {
		t.Fatalf("final file content = %q, want %q", got, want)
	}
	if _, err := os.Stat(partial); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("partial still exists after Commit: %v", err)
	}
}

func TestOpenPartialForResume_RefusesInvalidCasesAndPreservesExistingDst(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "archive.bin")
	partial := dst + PartialSuffix

	if _, err := OpenPartialForResume(dst, -1); err == nil {
		t.Error("expected error for negative offset")
	}
	if _, err := OpenPartialForResume(dst, 0); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("missing partial error = %v, want os.ErrNotExist", err)
	}

	if err := os.WriteFile(partial, []byte("short"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenPartialForResume(dst, 100); err == nil {
		t.Error("expected error when partial is shorter than confirmedBytes")
	}

	// Verify no-replace Commit refuses to overwrite an existing destination.
	existing := []byte("existing user data")
	if err := os.WriteFile(dst, existing, 0o644); err != nil {
		t.Fatal(err)
	}
	pf, err := OpenPartialForResume(dst, 5)
	if err != nil {
		t.Fatalf("OpenPartialForResume: %v", err)
	}
	if _, err := pf.Write([]byte("-rest")); err != nil {
		pf.Abort()
		t.Fatal(err)
	}
	err = pf.Commit(time.Now(), false)
	if !errors.Is(err, ErrDestinationExists) {
		t.Fatalf("Commit no-replace error = %v, want ErrDestinationExists", err)
	}
	got, rerr := os.ReadFile(dst)
	if rerr != nil || !bytes.Equal(got, existing) {
		t.Fatalf("existing destination was modified: %q, err=%v", got, rerr)
	}
}

func TestPartialFile_CloseKeepPreservesPartialOnDisk(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "big.iso")
	partial := dst + PartialSuffix

	pf, err := CreatePartial(dst)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pf.Write([]byte("checkpointed")); err != nil {
		pf.Abort()
		t.Fatal(err)
	}
	if err := pf.CloseKeep(); err != nil {
		t.Fatalf("CloseKeep: %v", err)
	}
	// A subsequent Abort after CloseKeep must be a no-op.
	pf.Abort()

	got, err := os.ReadFile(partial)
	if err != nil {
		t.Fatalf("partial missing after CloseKeep: %v", err)
	}
	if string(got) != "checkpointed" {
		t.Fatalf("partial content = %q, want checkpointed", got)
	}
	if _, err := os.Stat(dst); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("final dst should not exist, stat err = %v", err)
	}
}

func TestFiletimeConversionAndCopyKeepExtremeDates(t *testing.T) {
	cases := []time.Time{
		time.Date(1601, 1, 2, 3, 4, 5, 678900000, time.UTC),
		time.Date(1677, 9, 20, 0, 0, 0, 0, time.UTC),
		time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC),
		time.Date(2263, 5, 6, 7, 8, 9, 100000000, time.UTC),
	}
	for _, want := range cases {
		ft := FiletimeFromTime(want)
		got := TimeFromFiletime(ft).UTC()
		if !got.Equal(want) {
			t.Errorf("round-trip %s: got %s (ft=%+v)", want.Format(time.RFC3339Nano), got.Format(time.RFC3339Nano), ft)
		}
	}
	if ft := FiletimeFromTime(time.Date(1599, 12, 31, 23, 59, 59, 0, time.UTC)); ft.LowDateTime != 0 || ft.HighDateTime != 0 {
		t.Errorf("pre-1601 date did not clamp to 0: %+v", ft)
	}
	if ft := FiletimeFromTime(time.Date(65000, 1, 1, 0, 0, 0, 0, time.UTC)); ft.LowDateTime != 0xffffffff || ft.HighDateTime != 0xffffffff {
		t.Errorf("far-future date did not clamp to MaxUint64: %+v", ft)
	}

	dir := t.TempDir()
	src := filepath.Join(dir, "old.txt")
	dst := filepath.Join(dir, "old-copy.txt")
	wantOld := time.Date(1601, 1, 2, 0, 0, 0, 0, time.UTC)
	if err := os.WriteFile(src, []byte("ancient"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := SetFileTimes(src, wantOld, wantOld); err != nil {
		t.Fatalf("SetFileTimes(src): %v", err)
	}
	fi, err := os.Stat(src)
	if err != nil {
		t.Fatal(err)
	}
	if got := ModTimeOf(fi).UTC(); !got.Equal(wantOld) {
		t.Fatalf("ModTimeOf(src) = %s, want %s", got.Format(time.RFC3339), wantOld.Format(time.RFC3339))
	}
	fid, err := FileIDOf(src)
	if err != nil {
		t.Fatal(err)
	}
	if got := fid.ModTime.UTC(); !got.Equal(wantOld) {
		t.Fatalf("FileIDOf(src).ModTime = %s, want %s", got.Format(time.RFC3339), wantOld.Format(time.RFC3339))
	}
	if err := CopyFile(t.Context(), src, dst, CopyOptions{}); err != nil {
		t.Fatalf("CopyFile: %v", err)
	}
	dstInfo, err := os.Stat(dst)
	if err != nil {
		t.Fatal(err)
	}
	if got := ModTimeOf(dstInfo).UTC(); !got.Equal(wantOld) {
		t.Fatalf("ModTimeOf(dst) = %s, want %s", got.Format(time.RFC3339), wantOld.Format(time.RFC3339))
	}
}
