//go:build windows

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"filedo/fsx"
)

func captureStdoutForTest(t *testing.T, fn func()) string {
	t.Helper()
	orig := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	os.Stdout = w
	defer func() { os.Stdout = orig }()

	var buf bytes.Buffer
	done := make(chan struct{})
	go func() {
		_, _ = io.Copy(&buf, r)
		close(done)
	}()

	fn()
	_ = w.Close()
	os.Stdout = orig
	<-done
	_ = r.Close()
	return buf.String()
}

func snapshotCurrentRunForTest() (nums, data map[string]interface{}, arts map[string]string, items []outcomeItem, defects, failures int, notProven bool, failureCode int, undoSet bool, undoCopy outcomeUndo) {
	currentRun.mu.Lock()
	defer currentRun.mu.Unlock()
	if len(currentRun.numbers) > 0 {
		nums = make(map[string]interface{}, len(currentRun.numbers))
		for k, v := range currentRun.numbers {
			nums[k] = v
		}
	}
	if len(currentRun.data) > 0 {
		data = make(map[string]interface{}, len(currentRun.data))
		for k, v := range currentRun.data {
			data[k] = v
		}
	}
	if len(currentRun.artifacts) > 0 {
		arts = make(map[string]string, len(currentRun.artifacts))
		for k, v := range currentRun.artifacts {
			arts[k] = v
		}
	}
	if len(currentRun.items) > 0 {
		items = make([]outcomeItem, len(currentRun.items))
		copy(items, currentRun.items)
	}
	defects = currentRun.defects
	failures = currentRun.failures
	notProven = currentRun.notProven
	failureCode = currentRun.failureCode
	if currentRun.undo != nil {
		undoSet = true
		undoCopy = *currentRun.undo
	}
	return
}

func writeCopyHostTestFile(t *testing.T, path string, data []byte, modTime time.Time, readOnly bool) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("MkdirAll %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("WriteFile %s: %v", path, err)
	}
	if !modTime.IsZero() {
		if err := os.Chtimes(path, modTime, modTime); err != nil {
			t.Fatalf("Chtimes %s: %v", path, err)
		}
	}
	if readOnly {
		if err := os.Chmod(path, 0o444); err != nil {
			t.Fatalf("Chmod %s: %v", path, err)
		}
		t.Cleanup(func() { _ = os.Chmod(path, 0o644) })
	}
}

func TestCopyPlainFiles_ZeroGlobalReadsWritesAndZeroStdout(t *testing.T) {
	stateDir := t.TempDir()
	t.Setenv("FILEDO_STATE_DIR", stateDir)

	dir := t.TempDir()
	src := filepath.Join(dir, "src.bin")
	dst := filepath.Join(dir, "out", "dst.bin")
	clashSrc := filepath.Join(dir, "clash.bin")
	clashDst := filepath.Join(dir, "clash-dst.bin")

	payload := bytes.Repeat([]byte("FILEDO-2003-ISOLATION-"), 512)
	srcTime := time.Date(2025, 6, 15, 12, 30, 0, 0, time.UTC)
	writeCopyHostTestFile(t, src, payload, srcTime, true)
	writeCopyHostTestFile(t, clashSrc, []byte("new-content"), srcTime, false)
	writeCopyHostTestFile(t, clashDst, []byte("existing-different-content"), srcTime.Add(-time.Hour), false)

	// Poison every copy/run-mode/outcome global and restore on cleanup.
	savedFlags := snapshotCopyFlags()
	savedSharedUndo := sharedCopyUndo
	savedClash := clashKeptCount.Load()
	savedModes := activeModeBits.Load()
	savedAtomic := currentAtomic
	savedReceipt := activeReceipt()
	restoreBench := setBenchKnobsForTest(&benchStrategyKnobs{
		CopyMethod:  benchCopyOS,
		CacheMode:   benchCacheNoBuffering,
		BufferBytes: 128 << 10,
	})
	savedShadowAllowed := shadowReadAllowed.Load()
	sentinelShadow := shadowWrite{size: 99999, modified: srcTime.Add(-24 * time.Hour)}
	shadowKeyDst := shadowKey(dst)
	shadowWritten.Store(shadowKeyDst, sentinelShadow)

	t.Cleanup(func() {
		restoreCopyFlags(savedFlags)
		sharedCopyUndo = savedSharedUndo
		clashKeptCount.Store(savedClash)
		activeModeBits.Store(savedModes)
		currentAtomic = savedAtomic
		setActiveReceipt(savedReceipt)
		restoreBench()
		shadowReadAllowed.Store(savedShadowAllowed)
		shadowWritten.Delete(shadowKeyDst)
	})

	poisonFilter := newCopyExcludeFilter()
	if err := poisonFilter.addFile("--exclude-file", "*"); err != nil {
		t.Fatalf("poisonFilter: %v", err)
	}
	poisonUndo := &copyUndoRecorder{verb: "poison", summary: "poison", disabled: false, held: true}

	copyPrecount = true
	copyResume = true
	copyReset = true
	copyReplace = true
	copyConflictPolicy = ConflictReplace
	copyAllowPermanent = true
	copySkipEmptyDirs = true
	copyKeepFolderDates = true
	copyKeepTree = true
	copyBaseRoot = filepath.Join(dir, "poison-base")
	copyExcludes = poisonFilter
	sharedCopyUndo = poisonUndo
	clashKeptCount.Store(77)
	activeModeBits.Store(modeBitTurbo | modeBitBackground | modeBitVerified)
	currentAtomic = AtomicOptions{Atomic: true, Explicit: true}
	setActiveReceipt(ReceiptOptions{Path: filepath.Join(dir, "poison-receipt.json"), Explicit: true})
	shadowReadAllowed.Store(1)

	beforeNums, beforeData, beforeArts, beforeItems, beforeDefects, beforeFailures, beforeNotProven, beforeFailureCode, beforeUndoSet, beforeUndo := snapshotCurrentRunForTest()

	var res1, res2 copyPlainResult
	var err1, err2 error
	stdout := captureStdoutForTest(t, func() {
		res1, err1 = runCopyPlainFiles([]copyPlainItem{{Src: src, Dst: dst}}, copyCallOptions{
			Verb: "copy",
		})
		res2, err2 = runCopyPlainFiles([]copyPlainItem{{Src: clashSrc, Dst: clashDst}}, copyCallOptions{
			Verb: "copy",
		})
	})

	if stdout != "" {
		t.Fatalf("expected 0 stdout bytes, got %d bytes: %q", len(stdout), stdout)
	}
	if err1 != nil {
		t.Fatalf("clean isolated copy failed: %v", err1)
	}
	if res1.Copied != 1 || res1.CopiedBytes != int64(len(payload)) || res1.UndoRunID <= 0 || !res1.Undoable || res1.UndoStorage != "in-place" {
		t.Fatalf("unexpected res1: %+v", res1)
	}
	got, err := os.ReadFile(dst)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("dst bytes mismatch (err=%v, len=%d)", err, len(got))
	}
	di, err := os.Lstat(dst)
	if err != nil {
		t.Fatalf("stat dst: %v", err)
	}
	if !sameModTime(di.ModTime(), srcTime) {
		t.Fatalf("modtime mismatch: got %v want %v", di.ModTime(), srcTime)
	}
	if di.Mode().Perm()&0o200 != 0 {
		t.Fatalf("expected read-only bit preserved, got mode %o", di.Mode().Perm())
	}
	if _, err := os.Stat(filepath.Join(dir, "poison-receipt.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("poison receipt file must not be written: %v", err)
	}
	if res2.Kept != 1 || err2 == nil {
		t.Fatalf("expected differing target kept (err2=%v, res2=%+v)", err2, res2)
	}
	if res2.Outcome.KeptClashes() != 1 {
		t.Fatalf("expected per-call keptClashes=1, got %d", res2.Outcome.KeptClashes())
	}

	// Assert all poisoned globals remain untouched.
	if !copyPrecount || !copyResume || !copyReset || !copyReplace ||
		copyConflictPolicy != ConflictReplace || !copyAllowPermanent ||
		!copySkipEmptyDirs || !copyKeepFolderDates || !copyKeepTree ||
		copyBaseRoot != filepath.Join(dir, "poison-base") || copyExcludes != poisonFilter {
		t.Fatalf("package copy flags mutated")
	}
	if sharedCopyUndo != poisonUndo {
		t.Fatalf("sharedCopyUndo mutated")
	}
	if gotClash := clashKeptCount.Load(); gotClash != 77 {
		t.Fatalf("clashKeptCount mutated: got %d want 77", gotClash)
	}
	if gotModes := activeModeBits.Load(); gotModes != (modeBitTurbo | modeBitBackground | modeBitVerified) {
		t.Fatalf("activeModeBits mutated: got %d", gotModes)
	}
	if !currentAtomic.Atomic || !currentAtomic.Explicit {
		t.Fatalf("currentAtomic mutated: %+v", currentAtomic)
	}
	if activeReceipt().Path != filepath.Join(dir, "poison-receipt.json") {
		t.Fatalf("pendingReceipt mutated: %+v", activeReceipt())
	}
	if k := activeBenchKnobs(); k == nil || k.CopyMethod != benchCopyOS || k.CacheMode != benchCacheNoBuffering {
		t.Fatalf("benchKnobs mutated: %+v", k)
	}
	if shadowReadAllowed.Load() != 1 {
		t.Fatalf("shadowReadAllowed mutated: %d", shadowReadAllowed.Load())
	}
	if raw, ok := shadowWritten.Load(shadowKeyDst); !ok || raw.(shadowWrite) != sentinelShadow {
		t.Fatalf("global shadowWritten mutated: ok=%v val=%v", ok, raw)
	}
	if poisonUndo.journal != nil || poisonUndo.copiedFiles != 0 {
		t.Fatalf("poisonUndo recorder was touched: %+v", poisonUndo)
	}

	afterNums, afterData, afterArts, afterItems, afterDefects, afterFailures, afterNotProven, afterFailureCode, afterUndoSet, afterUndo := snapshotCurrentRunForTest()
	if !reflect.DeepEqual(beforeNums, afterNums) ||
		!reflect.DeepEqual(beforeData, afterData) ||
		!reflect.DeepEqual(beforeArts, afterArts) ||
		!reflect.DeepEqual(beforeItems, afterItems) ||
		beforeDefects != afterDefects ||
		beforeFailures != afterFailures ||
		beforeNotProven != afterNotProven ||
		beforeFailureCode != afterFailureCode ||
		beforeUndoSet != afterUndoSet ||
		beforeUndo != afterUndo {
		t.Fatalf("global currentRun mutated during isolated runCopyPlainFiles")
	}
}

func TestCopyPlainFiles_ParityWithCLICopyFile(t *testing.T) {
	cases := []struct {
		name      string
		readOnly  bool
		setupDst  func(t *testing.T, dst string, srcTime time.Time)
		wantErr   bool
		wantCount string
	}{
		{
			name:     "regular",
			readOnly: false,
		},
		{
			name:     "readonly",
			readOnly: true,
		},
		{
			name: "empty_target_replace",
			setupDst: func(t *testing.T, dst string, srcTime time.Time) {
				writeCopyHostTestFile(t, dst, nil, srcTime.Add(-time.Minute), false)
			},
		},
		{
			name: "already_copied_skip",
			setupDst: func(t *testing.T, dst string, srcTime time.Time) {
				writeCopyHostTestFile(t, dst, bytes.Repeat([]byte("PARITY-DATA-"), 256), srcTime, false)
			},
		},
		{
			name: "differing_target_kept",
			setupDst: func(t *testing.T, dst string, srcTime time.Time) {
				writeCopyHostTestFile(t, dst, []byte("different"), srcTime.Add(-time.Hour), false)
			},
			wantErr: true,
		},
	}

	payload := bytes.Repeat([]byte("PARITY-DATA-"), 256)
	srcTime := time.Date(2025, 3, 10, 8, 15, 0, 0, time.UTC)

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cliState := t.TempDir()
			isoState := t.TempDir()
			cliDir := t.TempDir()
			isoDir := t.TempDir()

			cliSrc := filepath.Join(cliDir, "sample.dat")
			cliDst := filepath.Join(cliDir, "sub", "sample.dat")
			isoSrc := filepath.Join(isoDir, "sample.dat")
			isoDst := filepath.Join(isoDir, "sub", "sample.dat")

			writeCopyHostTestFile(t, cliSrc, payload, srcTime, tc.readOnly)
			writeCopyHostTestFile(t, isoSrc, payload, srcTime, tc.readOnly)
			if tc.setupDst != nil {
				tc.setupDst(t, cliDst, srcTime)
				tc.setupDst(t, isoDst, srcTime)
			}

			// Run CLI copyFile in clean state dir and clean globals.
			t.Setenv("FILEDO_STATE_DIR", cliState)
			savedFlags := snapshotCopyFlags()
			savedModes := activeModeBits.Load()
			savedAtomic := currentAtomic
			savedRun := currentRun
			savedClash := clashKeptCount.Load()
			savedShared := sharedCopyUndo
			t.Cleanup(func() {
				restoreCopyFlags(savedFlags)
				activeModeBits.Store(savedModes)
				currentAtomic = savedAtomic
				currentRun = savedRun
				clashKeptCount.Store(savedClash)
				sharedCopyUndo = savedShared
			})

			copyPrecount, copyResume, copyReset, copyReplace = false, false, false, false
			copyConflictPolicy, copyAllowPermanent, copySkipEmptyDirs = ConflictDefault, false, false
			copyKeepFolderDates, copyKeepTree, copyBaseRoot, copyExcludes = false, false, "", nil
			activeModeBits.Store(0)
			currentAtomic = AtomicOptions{}
			sharedCopyUndo = nil
			currentRun = &runOutcome{numbers: make(map[string]interface{})}

			var cliErr error
			_ = captureStdoutForTest(t, func() {
				cliErr = copyFile("copy", cliSrc, cliDst, nil)
			})
			cliNums, _, _, _, _, _, _, _, _, _ := snapshotCurrentRunForTest()
			var cliRunID int64
			if id, ok := cliNums["runId"].(int64); ok {
				cliRunID = id
			}
			var cliJournal *undoRunState
			if cliRunID > 0 {
				var lerr error
				cliJournal, lerr = loadUndoRun(cliRunID)
				if lerr != nil {
					t.Fatalf("load cli undo run %d: %v", cliRunID, lerr)
				}
			}

			// Run isolated runCopyPlainFiles in separate state dir.
			t.Setenv("FILEDO_STATE_DIR", isoState)
			var isoRes copyPlainResult
			var isoErr error
			stdout := captureStdoutForTest(t, func() {
				isoRes, isoErr = runCopyPlainFiles([]copyPlainItem{{Src: isoSrc, Dst: isoDst}}, copyCallOptions{
					Verb: "copy",
				})
			})
			if stdout != "" {
				t.Fatalf("expected silent isolated copy, got stdout: %q", stdout)
			}

			if (cliErr != nil) != tc.wantErr {
				t.Fatalf("cliErr=%v wantErr=%v", cliErr, tc.wantErr)
			}
			if (isoErr != nil) != tc.wantErr {
				t.Fatalf("isoErr=%v wantErr=%v", isoErr, tc.wantErr)
			}

			// Compare on-disk bytes, modtime, and read-only attribute.
			cliBytes, err := os.ReadFile(cliDst)
			if err != nil {
				t.Fatalf("read cliDst: %v", err)
			}
			isoBytes, err := os.ReadFile(isoDst)
			if err != nil {
				t.Fatalf("read isoDst: %v", err)
			}
			if !bytes.Equal(cliBytes, isoBytes) {
				t.Fatalf("bytes mismatch")
			}
			cliInfo, _ := os.Lstat(cliDst)
			isoInfo, _ := os.Lstat(isoDst)
			if !sameModTime(cliInfo.ModTime(), isoInfo.ModTime()) {
				t.Fatalf("modtime mismatch: cli=%v iso=%v", cliInfo.ModTime(), isoInfo.ModTime())
			}
			if (cliInfo.Mode().Perm() & 0o200) != (isoInfo.Mode().Perm() & 0o200) {
				t.Fatalf("read-only bit mismatch: cli=%o iso=%o", cliInfo.Mode().Perm(), isoInfo.Mode().Perm())
			}

			// Compare counts.
			isoNums := isoRes.Outcome.Numbers()
			for _, k := range []string{"copiedFiles", "copiedBytes", "alreadyThereFiles", "keptFiles", "uncheckedFiles", "failedFiles"} {
				if !reflect.DeepEqual(cliNums[k], isoNums[k]) {
					t.Fatalf("count %s mismatch: cli=%v iso=%v", k, cliNums[k], isoNums[k])
				}
			}

			// Compare undo journal presence, header, entries, and finish counts.
			if (cliRunID > 0) != (isoRes.UndoRunID > 0) {
				t.Fatalf("undo run presence mismatch: cli=%d iso=%d", cliRunID, isoRes.UndoRunID)
			}
			if cliRunID > 0 {
				isoJournal, lerr := loadUndoRun(isoRes.UndoRunID)
				if lerr != nil {
					t.Fatalf("load iso undo run %d: %v", isoRes.UndoRunID, lerr)
				}
				if cliJournal.Header.Operation != isoJournal.Header.Operation ||
					cliJournal.Header.Undoable != isoJournal.Header.Undoable ||
					cliJournal.Header.Storage != isoJournal.Header.Storage {
					t.Fatalf("undo header mismatch: cli=%+v iso=%+v", cliJournal.Header, isoJournal.Header)
				}
				if len(cliJournal.Entries) != len(isoJournal.Entries) {
					t.Fatalf("undo entry count mismatch: cli=%d iso=%d", len(cliJournal.Entries), len(isoJournal.Entries))
				}
				for i := range cliJournal.Entries {
					ce, ie := cliJournal.Entries[i], isoJournal.Entries[i]
					if ce.Op != ie.Op || ce.Phase != ie.Phase || ce.IsDir != ie.IsDir ||
						ce.Size != ie.Size || ce.NewSize != ie.NewSize || ce.NewSha256 != ie.NewSha256 ||
						ce.EmptyMtime.IsZero() != ie.EmptyMtime.IsZero() {
						t.Fatalf("undo entry[%d] mismatch: cli=%+v iso=%+v", i, ce, ie)
					}
				}
				if cliJournal.Finished == nil || isoJournal.Finished == nil ||
					cliJournal.Finished.Status != isoJournal.Finished.Status ||
					cliJournal.Finished.AffectedFiles != isoJournal.Finished.AffectedFiles ||
					cliJournal.Finished.AffectedBytes != isoJournal.Finished.AffectedBytes {
					t.Fatalf("undo finish mismatch: cli=%+v iso=%+v", cliJournal.Finished, isoJournal.Finished)
				}
			}
		})
	}
}

func TestCopyPlainFiles_ConcurrentIsolationAndCancellation(t *testing.T) {
	t.Setenv("FILEDO_STATE_DIR", t.TempDir())

	dirA := t.TempDir()
	dirB := t.TempDir()
	dstA := filepath.Join(dirA, "dst")
	dstB := filepath.Join(dirB, "dst")

	itemsA := make([]copyPlainItem, 8)
	itemsB := make([]copyPlainItem, 8)
	for i := 0; i < 8; i++ {
		srcA := filepath.Join(dirA, "src", fmt.Sprintf("a_%02d.dat", i))
		dataA := bytes.Repeat([]byte(fmt.Sprintf("A-%02d-", i)), 1024)
		writeCopyHostTestFile(t, srcA, dataA, time.Date(2025, 1, 1+i, 10, 0, 0, 0, time.UTC), i%2 == 0)
		itemsA[i] = copyPlainItem{Src: srcA, Dst: filepath.Join(dstA, fmt.Sprintf("a_%02d.dat", i))}

		srcB := filepath.Join(dirB, "src", fmt.Sprintf("b_%02d.dat", i))
		dataB := bytes.Repeat([]byte(fmt.Sprintf("B-%02d-", i)), 1024)
		writeCopyHostTestFile(t, srcB, dataB, time.Date(2025, 2, 1+i, 10, 0, 0, 0, time.UTC), false)
		itemsB[i] = copyPlainItem{Src: srcB, Dst: filepath.Join(dstB, fmt.Sprintf("b_%02d.dat", i))}
	}

	ctxB, cancelB := context.WithCancel(context.Background())
	defer cancelB()

	aStarted := make(chan struct{})
	var aStartedOnce sync.Once
	var bCommits atomic.Int32
	bCancelled := make(chan struct{})
	var bCancelledOnce sync.Once

	var wg sync.WaitGroup
	var resA, resB copyPlainResult
	var errA, errB error

	wg.Add(2)
	go func() {
		defer wg.Done()
		resA, errA = runCopyPlainFiles(itemsA, copyCallOptions{
			Verb:  "copy",
			Modes: RunModes{Verified: true},
			BeforeCommit: func(dst string) error {
				aStartedOnce.Do(func() { close(aStarted) })
				<-bCancelled
				return nil
			},
		})
	}()
	go func() {
		defer wg.Done()
		<-aStarted
		resB, errB = runCopyPlainFiles(itemsB, copyCallOptions{
			Verb:    "copy",
			Context: ctxB,
			Flags:   copyFlags{AllowPermanent: true},
			BeforeCommit: func(dst string) error {
				if bCommits.Add(1) == 2 {
					cancelB()
					bCancelledOnce.Do(func() { close(bCancelled) })
					return errRunStopped
				}
				return nil
			},
		})
		bCancelledOnce.Do(func() { close(bCancelled) })
	}()
	wg.Wait()

	if errA != nil {
		t.Fatalf("call A failed: %v", errA)
	}
	if resA.Copied != 8 || resA.Verified != 8 || resA.Stopped || resA.UndoRunID <= 0 {
		t.Fatalf("unexpected resA: %+v", resA)
	}
	journalA, err := loadUndoRun(resA.UndoRunID)
	if err != nil {
		t.Fatalf("load call A undo journal: %v", err)
	}
	createEntries := 0
	for _, e := range journalA.Entries {
		if e.Op == undoOpCreate {
			createEntries++
			if !strings.HasPrefix(strings.ToLower(e.Dst), strings.ToLower(dstA)) {
				t.Fatalf("call A journal leaked foreign entry: %s", e.Dst)
			}
		}
	}
	if createEntries != 8 {
		t.Fatalf("expected 8 create entries in call A journal, got %d", createEntries)
	}

	if !errors.Is(errB, errRunStopped) || !resB.Stopped || resB.UndoRunID != 0 {
		t.Fatalf("expected call B stopped with no undo run (errB=%v, resB=%+v)", errB, resB)
	}
	if resB.Copied >= 8 {
		t.Fatalf("expected call B to stop before copying all 8 files, copied=%d", resB.Copied)
	}
	entriesB, _ := os.ReadDir(dstB)
	for _, e := range entriesB {
		if strings.HasSuffix(strings.ToLower(e.Name()), strings.ToLower(partialSuffix)) {
			t.Fatalf("leftover partial in dirB: %s", e.Name())
		}
	}
}

func TestCopyPlainFiles_BoundsAndBeforeCommit(t *testing.T) {
	t.Setenv("FILEDO_STATE_DIR", t.TempDir())
	dir := t.TempDir()

	// 0 items refused.
	if _, err := runCopyPlainFiles(nil, copyCallOptions{}); err == nil {
		t.Fatalf("expected error for 0 items")
	}

	// 17 items refused without touching disk.
	tooMany := make([]copyPlainItem, copyCallMaxItems+1)
	dstTooMany := filepath.Join(dir, "too-many")
	for i := range tooMany {
		s := filepath.Join(dir, "src17", fmt.Sprintf("f_%02d.txt", i))
		writeCopyHostTestFile(t, s, []byte("x"), time.Now(), false)
		tooMany[i] = copyPlainItem{Src: s, Dst: filepath.Join(dstTooMany, fmt.Sprintf("f_%02d.txt", i))}
	}
	if _, err := runCopyPlainFiles(tooMany, copyCallOptions{}); err == nil {
		t.Fatalf("expected error for %d items", len(tooMany))
	}
	if _, err := os.Lstat(dstTooMany); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected %s not created on 17-item refusal, got err=%v", dstTooMany, err)
	}

	// Total bytes over cap refused.
	origCap := copyCallMaxBytes
	copyCallMaxBytes = 100
	t.Cleanup(func() { copyCallMaxBytes = origCap })
	bigSrc := filepath.Join(dir, "big.bin")
	bigDst := filepath.Join(dir, "big-dst.bin")
	writeCopyHostTestFile(t, bigSrc, bytes.Repeat([]byte("Z"), 101), time.Now(), false)
	if _, err := runCopyPlainFiles([]copyPlainItem{{Src: bigSrc, Dst: bigDst}}, copyCallOptions{}); err == nil {
		t.Fatalf("expected error for total bytes over cap")
	}
	if _, err := os.Lstat(bigDst); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected %s not created on byte-cap refusal", bigDst)
	}
	copyCallMaxBytes = origCap

	// Directory source refused.
	subDir := filepath.Join(dir, "a-folder")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if _, err := runCopyPlainFiles([]copyPlainItem{{Src: subDir, Dst: filepath.Join(dir, "out-folder")}}, copyCallOptions{}); err == nil {
		t.Fatalf("expected error for directory source")
	}

	// BeforeCommit refusal leaves zero final file and zero partial.
	bcSrc := filepath.Join(dir, "bc-src.txt")
	bcDst := filepath.Join(dir, "bc-dst.txt")
	writeCopyHostTestFile(t, bcSrc, []byte("secret-payload"), time.Now(), false)
	hookErr := protectedTargetError(bcDst, "swapped for link")
	var called bool
	res, err := runCopyPlainFiles([]copyPlainItem{{Src: bcSrc, Dst: bcDst}}, copyCallOptions{
		BeforeCommit: func(dst string) error {
			called = true
			return hookErr
		},
	})
	if !called {
		t.Fatalf("BeforeCommit hook was not called")
	}
	if err == nil || !errors.Is(err, hookErr) || res.Failed != 1 {
		t.Fatalf("expected protectedTargetError refusal (err=%v, res=%+v)", err, res)
	}
	if _, serr := os.Lstat(bcDst); !errors.Is(serr, os.ErrNotExist) {
		t.Fatalf("final file must not exist after BeforeCommit refusal: %v", serr)
	}
	if _, serr := os.Lstat(fsx.PartialName(bcDst)); !errors.Is(serr, os.ErrNotExist) {
		t.Fatalf("partial file must not exist after BeforeCommit refusal: %v", serr)
	}
}

func TestCopyPlainFiles_BatchUpTo16Files(t *testing.T) {
	t.Setenv("FILEDO_STATE_DIR", t.TempDir())
	dir := t.TempDir()
	dstDir := filepath.Join(dir, "batch-dst")

	items := make([]copyPlainItem, copyCallMaxItems)
	for i := range items {
		src := filepath.Join(dir, "batch-src", fmt.Sprintf("item_%02d.bin", i))
		data := bytes.Repeat([]byte{byte(i + 1)}, 1024+i*13)
		writeCopyHostTestFile(t, src, data, time.Date(2025, 5, 1+i, 9, 0, 0, 0, time.UTC), false)
		items[i] = copyPlainItem{Src: src, Dst: filepath.Join(dstDir, fmt.Sprintf("item_%02d.bin", i))}
	}

	var res copyPlainResult
	var err error
	stdout := captureStdoutForTest(t, func() {
		res, err = runCopyPlainFiles(items, copyCallOptions{Verb: "copy"})
	})
	if stdout != "" {
		t.Fatalf("expected 0 stdout bytes, got %q", stdout)
	}
	if err != nil {
		t.Fatalf("batch copy failed: %v", err)
	}
	if res.Copied != copyCallMaxItems || res.UndoRunID <= 0 || !res.Undoable {
		t.Fatalf("unexpected batch result: %+v", res)
	}
	journal, err := loadUndoRun(res.UndoRunID)
	if err != nil {
		t.Fatalf("loadUndoRun: %v", err)
	}
	creates := 0
	for _, e := range journal.Entries {
		if e.Op == undoOpCreate {
			creates++
		}
	}
	if creates != copyCallMaxItems {
		t.Fatalf("expected %d create entries in single undo journal, got %d", copyCallMaxItems, creates)
	}
}
