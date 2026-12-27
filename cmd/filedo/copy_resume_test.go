package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filedo/fsx"
)

func seedResumeCheckpointForTest(t *testing.T, src, dst string, confirmed int64) string {
	t.Helper()
	info, err := os.Stat(src)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	if confirmed <= 0 || confirmed > int64(len(data)) {
		t.Fatalf("invalid confirmed=%d for size=%d", confirmed, len(data))
	}
	partial := dst + partialSuffix
	if err := os.MkdirAll(filepath.Dir(partial), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(partial, data[:confirmed], 0o644); err != nil {
		t.Fatal(err)
	}

	headLen := resumeSampleSize
	if int64(headLen) > confirmed {
		headLen = int(confirmed)
	}
	headSum := sha256.Sum256(data[:headLen])

	tailLen := resumeSampleSize
	if int64(tailLen) > confirmed {
		tailLen = int(confirmed)
	}
	tailOffset := confirmed - int64(tailLen)
	tailSum := sha256.Sum256(data[tailOffset:confirmed])

	statePath, canonSrc, canonDst, err := copyResumeStatePath(src, dst)
	if err != nil {
		t.Fatal(err)
	}
	fid, fidErr := fsx.FileIDOf(src)
	st := copyResumeState{
		Schema:            copyResumeSchema,
		Version:           copyResumeVersion,
		SourcePath:        canonSrc,
		TargetPath:        canonDst,
		PartialPath:       partial,
		SourceSize:        info.Size(),
		SourceModUnixNano: info.ModTime().UnixNano(),
		HeadSampleLen:     headLen,
		HeadSHA256:        hex.EncodeToString(headSum[:]),
		ConfirmedBytes:    confirmed,
		TailOffset:        tailOffset,
		TailLen:           tailLen,
		TailSHA256:        hex.EncodeToString(tailSum[:]),
		UpdatedAt:         resumeNow().UTC(),
	}
	if fidErr == nil {
		st.SourceChangeTime = fid.ChangeTime
		st.SourceVolSerial = fid.VolSerial
		st.SourceFileIndex = fid.FileIndex
		st.HasSourceID = true
	}
	if err := saveCopyResumeState(statePath, st); err != nil {
		t.Fatal(err)
	}
	return statePath
}

func TestCopyResume_InterruptAndResumeByteExact(t *testing.T) {
	isolateState(t)
	t.Setenv("FILEDO_COPY_RESUME_MIN_BYTES", "65536")
	t.Setenv("FILEDO_COPY_RESUME_CHUNK_BYTES", "65536")

	dir := t.TempDir()
	src := filepath.Join(dir, "large.bin")
	dst := filepath.Join(dir, "out", "large.bin")
	body := patternBytes(256<<10, 0x42)
	writeFile(t, src, body)
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(src)
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	var moved int64
	err = copyOneFile(ctx, src, info, dst, fileCopyOptions{
		Buffer: make([]byte, 64<<10),
		Resume: true,
		OnBytes: func(n int64) {
			moved += n
			if moved >= 128<<10 {
				cancel()
			}
		},
	})
	if !isStopError(err) {
		t.Fatalf("interrupted copy returned %v, want stop error", err)
	}
	if _, serr := os.Stat(dst); !errors.Is(serr, os.ErrNotExist) {
		t.Fatalf("final destination must not exist after interruption, stat err = %v", serr)
	}
	partial := dst + partialSuffix
	pinfo, perr := os.Stat(partial)
	if perr != nil || pinfo.Size() != 128<<10 {
		t.Fatalf("partial = (%v, %v), want size %d", pinfo, perr, 128<<10)
	}
	statePath, _, _, err := copyResumeStatePath(src, dst)
	if err != nil {
		t.Fatal(err)
	}
	if _, serr := os.Stat(statePath); serr != nil {
		t.Fatalf("checkpoint state missing after interruption: %v", serr)
	}

	var resumedFrom int64
	err = copyOneFile(context.Background(), src, info, dst, fileCopyOptions{
		Buffer: make([]byte, 64<<10),
		Resume: true,
		OnResumed: func(offset int64) {
			resumedFrom = offset
		},
	})
	if err != nil {
		t.Fatalf("resumed copy failed: %v", err)
	}
	if resumedFrom != 128<<10 {
		t.Fatalf("resumedFrom = %d, want %d", resumedFrom, 128<<10)
	}
	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, body) {
		t.Fatalf("resumed file differs from source (%d bytes vs %d)", len(got), len(body))
	}
	if _, serr := os.Stat(partial); !errors.Is(serr, os.ErrNotExist) {
		t.Errorf("partial survived completed resume: %v", serr)
	}
	if _, serr := os.Stat(statePath); !errors.Is(serr, os.ErrNotExist) {
		t.Errorf("checkpoint survived completed resume: %v", serr)
	}
}

func TestCopyResume_UnconfirmedTailTruncatedOnResume(t *testing.T) {
	isolateState(t)
	t.Setenv("FILEDO_COPY_RESUME_MIN_BYTES", "65536")
	t.Setenv("FILEDO_COPY_RESUME_CHUNK_BYTES", "65536")

	dir := t.TempDir()
	src := filepath.Join(dir, "video.bin")
	dst := filepath.Join(dir, "out", "video.bin")
	body := patternBytes(256<<10, 0x19)
	writeFile(t, src, body)

	seedResumeCheckpointForTest(t, src, dst, 128<<10)
	// Append unconfirmed trailing bytes past the durable checkpoint.
	f, err := os.OpenFile(dst+partialSuffix, os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	_, werr := f.Write([]byte("CORRUPT_UNCONFIRMED_TAIL_DATA"))
	f.Close()
	if werr != nil {
		t.Fatal(werr)
	}

	info, err := os.Stat(src)
	if err != nil {
		t.Fatal(err)
	}
	var resumedFrom int64
	err = copyOneFile(context.Background(), src, info, dst, fileCopyOptions{
		Buffer:    make([]byte, 64<<10),
		Resume:    true,
		OnResumed: func(offset int64) { resumedFrom = offset },
	})
	if err != nil {
		t.Fatalf("resume failed: %v", err)
	}
	if resumedFrom != 128<<10 {
		t.Fatalf("resumedFrom = %d, want %d", resumedFrom, 128<<10)
	}
	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, body) {
		t.Fatalf("final file contains stale/junk bytes")
	}
}

func TestCopyResume_SourceModifiedDiscardsPartialAndCopiesFresh(t *testing.T) {
	cases := []struct {
		name      string
		mutateSrc func(t *testing.T, src string, orig []byte, origTime time.Time) []byte
	}{
		{
			name: "size and mtime changed",
			mutateSrc: func(t *testing.T, src string, orig []byte, _ time.Time) []byte {
				updated := patternBytes(300<<10, 0x77)
				writeFile(t, src, updated)
				return updated
			},
		},
		{
			name: "same size and mtime but content changed",
			mutateSrc: func(t *testing.T, src string, orig []byte, origTime time.Time) []byte {
				updated := append([]byte(nil), orig...)
				updated[(128<<10)-10] ^= 0xFF
				writeFile(t, src, updated)
				if err := os.Chtimes(src, origTime, origTime); err != nil {
					t.Fatal(err)
				}
				return updated
			},
		},
		{
			name: "same size and mtime but middle content changed (change time)",
			mutateSrc: func(t *testing.T, src string, orig []byte, origTime time.Time) []byte {
				updated := append([]byte(nil), orig...)
				// Write at offset 65536 (past head sample) with size and mtime restored.
				updated[resumeSampleSize] ^= 0xAA
				f, err := os.OpenFile(src, os.O_WRONLY, 0)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := f.WriteAt([]byte{updated[resumeSampleSize]}, int64(resumeSampleSize)); err != nil {
					f.Close()
					t.Fatal(err)
				}
				if err := f.Close(); err != nil {
					t.Fatal(err)
				}
				if err := os.Chtimes(src, origTime, origTime); err != nil {
					t.Fatal(err)
				}
				return updated
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			isolateState(t)
			t.Setenv("FILEDO_COPY_RESUME_MIN_BYTES", "65536")
			t.Setenv("FILEDO_COPY_RESUME_CHUNK_BYTES", "65536")

			dir := t.TempDir()
			src := filepath.Join(dir, "image.bin")
			dst := filepath.Join(dir, "out", "image.bin")
			orig := patternBytes(256<<10, 0x25)
			writeFile(t, src, orig)
			origInfo, err := os.Stat(src)
			if err != nil {
				t.Fatal(err)
			}

			statePath := seedResumeCheckpointForTest(t, src, dst, 128<<10)
			updated := tc.mutateSrc(t, src, orig, origInfo.ModTime())
			newInfo, err := os.Stat(src)
			if err != nil {
				t.Fatal(err)
			}

			resumed := false
			err = copyOneFile(context.Background(), src, newInfo, dst, fileCopyOptions{
				Buffer:    make([]byte, 64<<10),
				Resume:    true,
				OnResumed: func(int64) { resumed = true },
			})
			if err != nil {
				t.Fatalf("fresh fallback copy failed: %v", err)
			}
			if resumed {
				t.Fatalf("expected stale partial to be discarded, but copy resumed")
			}
			got, err := os.ReadFile(dst)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, updated) {
				t.Fatalf("destination bytes do not match updated source")
			}
			if _, serr := os.Stat(statePath); !errors.Is(serr, os.ErrNotExist) {
				t.Errorf("stale checkpoint should be deleted, stat err = %v", serr)
			}
		})
	}
}

func TestCopyResume_StateBackwardCompatibleWithOldShape(t *testing.T) {
	isolateState(t)
	dir := t.TempDir()
	src := filepath.Join(dir, "compat.bin")
	dst := filepath.Join(dir, "out", "compat.bin")
	writeFile(t, src, patternBytes(256<<10, 0x31))

	statePath := seedResumeCheckpointForTest(t, src, dst, 128<<10)
	data, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatal(err)
	}

	// Simulate an older build's struct without SourceChangeTime.
	type oldCopyResumeState struct {
		Schema            string    `json:"schema"`
		Version           int       `json:"version"`
		SourcePath        string    `json:"sourcePath"`
		TargetPath        string    `json:"targetPath"`
		PartialPath       string    `json:"partialPath"`
		SourceSize        int64     `json:"sourceSize"`
		SourceModUnixNano int64     `json:"sourceModUnixNano"`
		SourceVolSerial   uint32    `json:"sourceVolSerial,omitempty"`
		SourceFileIndex   uint64    `json:"sourceFileIndex,omitempty"`
		HasSourceID       bool      `json:"hasSourceId,omitempty"`
		HeadSampleLen     int       `json:"headSampleLen"`
		HeadSHA256        string    `json:"headSha256"`
		ConfirmedBytes    int64     `json:"confirmedBytes"`
		TailOffset        int64     `json:"tailOffset"`
		TailLen           int       `json:"tailLen"`
		TailSHA256        string    `json:"tailSha256"`
		UpdatedAt         time.Time `json:"updatedAt"`
	}
	var old oldCopyResumeState
	if err := json.Unmarshal(data, &old); err != nil {
		t.Fatalf("old shape failed to unmarshal new state: %v", err)
	}
	if old.Version != 1 {
		t.Fatalf("Version = %d, want 1", old.Version)
	}
	if old.Schema != copyResumeSchema {
		t.Fatalf("Schema = %q, want %q", old.Schema, copyResumeSchema)
	}
	if old.ConfirmedBytes != 128<<10 {
		t.Fatalf("ConfirmedBytes = %d, want %d", old.ConfirmedBytes, 128<<10)
	}
}

func TestCopyResume_ExistingDifferentDestinationPreserved(t *testing.T) {
	isolateState(t)
	t.Setenv("FILEDO_COPY_RESUME_MIN_BYTES", "65536")
	t.Setenv("FILEDO_COPY_RESUME_CHUNK_BYTES", "65536")

	dir := t.TempDir()
	src := filepath.Join(dir, "archive.bin")
	dst := filepath.Join(dir, "out", "archive.bin")
	writeFile(t, src, patternBytes(256<<10, 0x51))
	seedResumeCheckpointForTest(t, src, dst, 128<<10)

	existing := []byte("user existing destination content")
	writeFile(t, dst, existing)

	prev := copyResume
	copyResume = true
	t.Cleanup(func() { copyResume = prev })

	err := copyFile("copy", src, dst, nil)
	if err == nil {
		t.Fatalf("expected error preserving existing destination, got nil")
	}
	got, rerr := os.ReadFile(dst)
	if rerr != nil || !bytes.Equal(got, existing) {
		t.Fatalf("existing destination was modified: %q, err=%v", got, rerr)
	}
}

func TestCopyResume_SevenDayRetentionSweepsExpiredPartial(t *testing.T) {
	isolateState(t)
	t.Setenv("FILEDO_COPY_RESUME_MIN_BYTES", "65536")

	baseNow := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	prevNow := resumeNow
	resumeNow = func() time.Time { return baseNow }
	t.Cleanup(func() { resumeNow = prevNow })

	dir := t.TempDir()
	src := filepath.Join(dir, "iso.bin")
	dst := filepath.Join(dir, "out", "iso.bin")
	writeFile(t, src, patternBytes(256<<10, 0x63))
	statePath := seedResumeCheckpointForTest(t, src, dst, 128<<10)
	partial := dst + partialSuffix

	// Advance past 7-day retention.
	resumeNow = func() time.Time { return baseNow.Add(7*24*time.Hour + time.Minute) }
	info, err := os.Stat(src)
	if err != nil {
		t.Fatal(err)
	}
	plan := prepareCopyResume(src, info, dst)
	if plan.resumed {
		t.Fatalf("expired checkpoint must not resume")
	}
	if _, serr := os.Stat(partial); !errors.Is(serr, os.ErrNotExist) {
		t.Errorf("expired partial still exists after prepareCopyResume: %v", serr)
	}
	if _, serr := os.Stat(statePath); !errors.Is(serr, os.ErrNotExist) {
		t.Errorf("expired checkpoint still exists after prepareCopyResume: %v", serr)
	}

	// Re-seed and verify sweepExpiredCopyResumeStates cleans up abandoned partials.
	resumeNow = func() time.Time { return baseNow }
	statePath = seedResumeCheckpointForTest(t, src, dst, 128<<10)
	resumeNow = func() time.Time { return baseNow.Add(7*24*time.Hour + time.Minute) }
	sweepExpiredCopyResumeStates()
	if _, serr := os.Stat(partial); !errors.Is(serr, os.ErrNotExist) {
		t.Errorf("expired partial still exists after sweep: %v", serr)
	}
	if _, serr := os.Stat(statePath); !errors.Is(serr, os.ErrNotExist) {
		t.Errorf("expired checkpoint still exists after sweep: %v", serr)
	}
}

func TestCopyResume_SmallFileCreatesNoResumeState(t *testing.T) {
	stateDir := isolateState(t)
	t.Setenv("FILEDO_COPY_RESUME_MIN_BYTES", "1048576")

	dir := t.TempDir()
	src := filepath.Join(dir, "small.bin")
	dst := filepath.Join(dir, "out", "small.bin")
	body := patternBytes(128<<10, 0x33)
	writeFile(t, src, body)
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(src)
	if err != nil {
		t.Fatal(err)
	}

	err = copyOneFile(context.Background(), src, info, dst, fileCopyOptions{
		Buffer: make([]byte, 64<<10),
		Resume: true,
	})
	if err != nil {
		t.Fatalf("copyOneFile small: %v", err)
	}
	resumeDir := filepath.Join(stateDir, copyResumeDirName)
	if entries, rerr := os.ReadDir(resumeDir); rerr == nil && len(entries) > 0 {
		t.Fatalf("small file created %d resume state files, want 0", len(entries))
	}
}

func TestCopyResume_DefaultCopyWithoutFlagLeavesNoPartial(t *testing.T) {
	stateDir := isolateState(t)
	t.Setenv("FILEDO_COPY_RESUME_MIN_BYTES", "65536")
	t.Setenv("FILEDO_COPY_RESUME_CHUNK_BYTES", "65536")

	dir := t.TempDir()
	src := filepath.Join(dir, "plain.bin")
	dst := filepath.Join(dir, "out", "plain.bin")
	writeFile(t, src, patternBytes(256<<10, 0x44))
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(src)
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	err = copyOneFile(ctx, src, info, dst, fileCopyOptions{
		Buffer: make([]byte, 64<<10),
		Resume: false,
		OnBytes: func(int64) {
			cancel()
		},
	})
	if !isStopError(err) {
		t.Fatalf("expected stop error, got %v", err)
	}
	if _, serr := os.Stat(dst + partialSuffix); !errors.Is(serr, os.ErrNotExist) {
		t.Errorf("non-resume copy left partial behind: %v", serr)
	}
	resumeDir := filepath.Join(stateDir, copyResumeDirName)
	if entries, rerr := os.ReadDir(resumeDir); rerr == nil && len(entries) > 0 {
		t.Fatalf("non-resume copy created %d resume state files, want 0", len(entries))
	}
}

func TestCopyResume_DiskFullAndReadOnlyReportClearOutcome(t *testing.T) {
	if !isReadOnlyOrAccessTargetError(errWriteProtect) {
		t.Error("expected errWriteProtect to be classified as read-only/access target error")
	}
	if !isReadOnlyOrAccessTargetError(errAccessDenied) {
		t.Error("expected errAccessDenied to be classified as read-only/access target error")
	}
	if isReadOnlyOrAccessTargetError(os.ErrNotExist) {
		t.Error("os.ErrNotExist should not be classified as read-only/access target error")
	}

	capture := func(fn func()) string {
		old := os.Stdout
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		os.Stdout = w
		fn()
		w.Close()
		os.Stdout = old
		var buf bytes.Buffer
		io.Copy(&buf, r)
		r.Close()
		return buf.String()
	}

	outDiskFullKept := capture(func() {
		reportResumeInterruption(fmt.Errorf("write failed: %w", errDiskFull), `D:\dst\big.iso`, 64<<20, 128<<20, true)
	})
	if !strings.Contains(outDiskFullKept, "ran out of space") || !strings.Contains(outDiskFullKept, "kept partial progress") {
		t.Errorf("unexpected disk-full kept output: %q", outDiskFullKept)
	}

	outReadOnlyCleaned := capture(func() {
		reportResumeInterruption(fmt.Errorf("write failed: %w", errWriteProtect), `D:\dst\big.iso`, 0, 128<<20, false)
	})
	if !strings.Contains(outReadOnlyCleaned, "read-only") || !strings.Contains(outReadOnlyCleaned, "cleaned up") {
		t.Errorf("unexpected read-only cleaned output: %q", outReadOnlyCleaned)
	}
}

func TestCopyResume_CLIEndToEndAndBatchIsolation(t *testing.T) {
	wd := t.TempDir()
	env := []string{
		"FILEDO_COPY_RESUME_MIN_BYTES=65536",
		"FILEDO_COPY_RESUME_CHUNK_BYTES=65536",
	}

	srcDir := filepath.Join(wd, "src")
	body := patternBytes(256<<10, 0x88)
	srcFile := filepath.Join(srcDir, "big.bin")
	writeFile(t, srcFile, body)

	// 1. CLI single-file resume via `copy src dst --resume`.
	dstDir1 := filepath.Join(wd, "dst1")
	dstFile1 := filepath.Join(dstDir1, "big.bin")
	t.Setenv("FILEDO_STATE_DIR", wd)
	statePath1 := seedResumeCheckpointForTest(t, srcFile, dstFile1, 128<<10)

	out, code := runWithEnv(t, wd, env, "copy", srcFile, dstFile1, "--resume")
	if code != 0 {
		t.Fatalf("CLI copy --resume exited %d, want 0\n%s", code, out)
	}
	if !strings.Contains(out, "Resuming from 50.0%") {
		t.Errorf("expected resume percentage output, got:\n%s", out)
	}
	got1, err := os.ReadFile(dstFile1)
	if err != nil || !bytes.Equal(got1, body) {
		t.Fatalf("CLI resumed file mismatch (err=%v)", err)
	}
	if _, serr := os.Stat(dstFile1 + partialSuffix); !errors.Is(serr, os.ErrNotExist) {
		t.Errorf("partial survived CLI resume: %v", serr)
	}
	if _, serr := os.Stat(statePath1); !errors.Is(serr, os.ErrNotExist) {
		t.Errorf("checkpoint survived CLI resume: %v", serr)
	}

	// 2. Existing different destination file is never overwritten under --resume.
	dstFile2 := filepath.Join(wd, "dst2", "big.bin")
	seedResumeCheckpointForTest(t, srcFile, dstFile2, 128<<10)
	existing := []byte("keep existing destination")
	writeFile(t, dstFile2, existing)
	out, code = runWithEnv(t, wd, env, "copy", srcFile, dstFile2, "--resume")
	if code != 2 {
		t.Fatalf("CLI copy --resume over existing target exited %d, want 2\n%s", code, out)
	}
	got2, rerr := os.ReadFile(dstFile2)
	if rerr != nil || !bytes.Equal(got2, existing) {
		t.Fatalf("existing destination was overwritten: %q, err=%v", got2, rerr)
	}

	// 2a. The target-first form `<src> copy <dst>` resumes like the others.
	dstFile3 := filepath.Join(wd, "dst3", "big.bin")
	seedResumeCheckpointForTest(t, srcFile, dstFile3, 128<<10)
	out, code = runWithEnv(t, wd, env, srcFile, "copy", dstFile3, "--resume")
	if code != 0 || !strings.Contains(out, "Resuming from 50.0%") {
		t.Fatalf("target-first copy --resume exited %d, want 0 with a resume\n%s", code, out)
	}
	if got3, rerr := os.ReadFile(dstFile3); rerr != nil || !bytes.Equal(got3, body) {
		t.Fatalf("target-first resumed file mismatch (err=%v)", rerr)
	}

	// 2b. An operation that cannot resume still refuses the flag in that form.
	out, code = runWithEnv(t, wd, env, srcDir, "info", "--resume")
	if code != 10 || !strings.Contains(out, "info does not support --resume") {
		t.Fatalf("target-first info --resume exited %d, want 10 with the reason\n%s", code, out)
	}

	// 3. Batch isolation: --resume on line 1 must not leak onto line 2.
	batchDst1 := filepath.Join(wd, "batch1")
	batchDst2 := filepath.Join(wd, "batch2")
	seedResumeCheckpointForTest(t, srcFile, filepath.Join(batchDst1, "big.bin"), 128<<10)
	seedResumeCheckpointForTest(t, srcFile, filepath.Join(batchDst2, "big.bin"), 128<<10)

	lst := strings.Join([]string{
		"folder " + srcDir + " copy " + batchDst1 + " --resume",
		"folder " + srcDir + " copy " + batchDst2,
	}, "\r\n")
	writeFile(t, filepath.Join(wd, "resume.lst"), []byte(lst))

	out, code = runWithEnv(t, wd, env, "from", "resume.lst")
	if code != 0 {
		t.Fatalf("batch copy exited %d, want 0\n%s", code, out)
	}
	if n := strings.Count(out, "Resuming from 50.0%"); n != 1 {
		t.Errorf("expected exactly 1 line to resume in batch, got %d\n%s", n, out)
	}
	for _, d := range []string{batchDst1, batchDst2} {
		got, err := os.ReadFile(filepath.Join(d, "big.bin"))
		if err != nil || !bytes.Equal(got, body) {
			t.Fatalf("batch output %s mismatch (err=%v)", d, err)
		}
	}
}
