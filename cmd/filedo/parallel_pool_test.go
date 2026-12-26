//go:build windows

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"filedo/statedir"
)

func pinDriveKindForTest(t *testing.T, kind OpDriveKind) {
	t.Helper()
	saved := detectOpDriveKindFn
	detectOpDriveKindFn = func(string) OpDriveKind { return kind }
	t.Cleanup(func() { detectOpDriveKindFn = saved })
}

func TestDriveKindWorkerSizingMatrix(t *testing.T) {
	allKinds := []OpDriveKind{
		OpDriveUnknown,
		OpDriveNVMe,
		OpDriveSSD,
		OpDriveRAM,
		OpDriveNetwork,
		OpDriveHDD,
		OpDriveRemovable,
		OpDriveOptical,
	}
	ioWorkloads := []OpWorkload{
		WorkloadCPURead,
		WorkloadMetadataWalk,
		WorkloadWriteModify,
	}

	for _, kind := range allKinds {
		for _, wl := range ioWorkloads {
			got := workersForDriveKind(kind, wl, 8)
			switch kind {
			case OpDriveHDD, OpDriveRemovable, OpDriveOptical:
				if got != 1 {
					t.Errorf("%s/%d: got %d workers, want 1 so slow/seek drives are never slowed down", kind, wl, got)
				}
			case OpDriveNVMe, OpDriveSSD, OpDriveRAM, OpDriveNetwork:
				if got <= 1 {
					t.Errorf("%s/%d: got %d workers, want > 1", kind, wl, got)
				}
			}
		}
		bcpu := workersForDriveKind(kind, WorkloadBackupCPU, 8)
		if bcpu < 2 {
			t.Errorf("%s/WorkloadBackupCPU: got %d workers, want >= 2", kind, bcpu)
		}
	}

	saved := detectOpDriveKindFn
	defer func() { detectOpDriveKindFn = saved }()
	detectOpDriveKindFn = func(p string) OpDriveKind {
		if len(p) > 0 && (p[0] == 'H' || p[0] == 'h') {
			return OpDriveHDD
		}
		return OpDriveNVMe
	}
	if w := workersForPaths(WorkloadCPURead, `N:\fast`, `H:\slow`); w != 1 {
		t.Fatalf("workersForPaths mixed NVMe+HDD = %d, want 1", w)
	}
	if w := workersForPaths(WorkloadCPURead, `N:\fast1`, `N:\fast2`); w <= 1 {
		t.Fatalf("workersForPaths NVMe+NVMe = %d, want > 1", w)
	}
}

func TestParallelForEachOrderAndStop(t *testing.T) {
	items := make([]int, 50)
	for i := range items {
		items[i] = i * 3
	}
	seqOut := make([]int, len(items))
	parallelForEach(1, items, nil, func(idx, v int) { seqOut[idx] = v + 1 })

	parOut := make([]int, len(items))
	parallelForEach(4, items, nil, func(idx, v int) { parOut[idx] = v + 1 })

	if !reflect.DeepEqual(seqOut, parOut) {
		t.Fatalf("parallelForEach mismatch: got %v, want %v", parOut, seqOut)
	}

	var stop atomic.Bool
	var seen atomic.Int64
	parallelForEach(4, items, stop.Load, func(idx, v int) {
		if seen.Add(1) >= 3 {
			stop.Store(true)
		}
	})
	if seen.Load() >= int64(len(items)) {
		t.Fatalf("expected early stop, processed %d of %d", seen.Load(), len(items))
	}
}

func TestWalkDirParallelEquivalenceAndStop(t *testing.T) {
	root := t.TempDir()
	for d := 0; d < 6; d++ {
		sub := filepath.Join(root, fmt.Sprintf("dir-%02d", d), "nested")
		if err := os.MkdirAll(sub, 0o755); err != nil {
			t.Fatal(err)
		}
		for f := 0; f < 5; f++ {
			p := filepath.Join(sub, fmt.Sprintf("f-%02d.txt", f))
			if err := os.WriteFile(p, []byte("abc"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}

	collect := func(workers int) []string {
		var mu sync.Mutex
		var out []string
		err := walkDirParallel(workers, walkDirTask{dir: root, rel: ""}, nil, os.ReadDir, func(task walkDirTask, des []os.DirEntry, rerr error) ([]walkDirTask, error) {
			if rerr != nil {
				return nil, rerr
			}
			var subs []walkDirTask
			var local []string
			for _, de := range des {
				itemRel := de.Name()
				if task.rel != "" {
					itemRel = filepath.Join(task.rel, de.Name())
				}
				full := filepath.Join(task.dir, de.Name())
				if de.IsDir() {
					subs = append(subs, walkDirTask{dir: full, rel: itemRel})
				} else {
					local = append(local, filepath.ToSlash(itemRel))
				}
			}
			if len(local) > 0 {
				mu.Lock()
				out = append(out, local...)
				mu.Unlock()
			}
			return subs, nil
		})
		if err != nil {
			t.Fatalf("walkDirParallel(%d) failed: %v", workers, err)
		}
		sort.Strings(out)
		return out
	}

	seq := collect(1)
	par := collect(4)
	if !reflect.DeepEqual(seq, par) || len(seq) != 30 {
		t.Fatalf("walkDirParallel mismatch: seq=%d par=%d", len(seq), len(par))
	}

	err := walkDirParallel(4, walkDirTask{dir: root}, func() bool { return true }, os.ReadDir, func(task walkDirTask, des []os.DirEntry, rerr error) ([]walkDirTask, error) {
		return nil, nil
	})
	if !errors.Is(err, errRunStopped) {
		t.Fatalf("expected errRunStopped, got %v", err)
	}
}

func TestByteSemaphoreBudgetAndCancel(t *testing.T) {
	sem := newByteSemaphore(100)
	if !sem.acquire(60, nil) {
		t.Fatal("first acquire(60) failed")
	}
	// An item larger than the budget waits while anything is in flight, and is
	// admitted alone once the last holder releases.
	big := make(chan bool, 1)
	go func() { big <- sem.acquire(150, nil) }()
	select {
	case <-big:
		t.Fatal("acquire(150) must wait while 60 of 100 are in flight")
	case <-time.After(50 * time.Millisecond):
	}
	sem.release(60)
	select {
	case ok := <-big:
		if !ok {
			t.Fatal("the waiting oversized acquire should succeed once the pool is empty")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("release did not wake the waiting oversized acquire")
	}
	sem.release(150)
	if !sem.acquire(60, nil) {
		t.Fatal("acquire(60) on the emptied pool failed")
	}
	// Oversized single item is allowed when used == 0.
	sem2 := newByteSemaphore(100)
	if !sem2.acquire(250, nil) {
		t.Fatal("oversized acquire when empty should succeed")
	}
	sem2.release(250)

	// Cancel wakes waiting acquire.
	done := make(chan bool, 1)
	go func() {
		done <- sem.acquire(60, nil)
	}()
	time.Sleep(10 * time.Millisecond)
	sem.cancel()
	if got := <-done; got {
		t.Fatal("cancelled acquire should return false")
	}
}

func createSampleTreeForParallelTests(t *testing.T, root string) {
	t.Helper()
	for d := 0; d < 4; d++ {
		sub := filepath.Join(root, fmt.Sprintf("sub%02d", d))
		if err := os.MkdirAll(sub, 0o755); err != nil {
			t.Fatal(err)
		}
		for f := 0; f < 5; f++ {
			name := fmt.Sprintf("item_%02d.txt", f)
			content := fmt.Sprintf("line1 value-%d-%d\r\nline2 common\r\n", d, f)
			p := filepath.Join(sub, name)
			if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
			mt := time.Date(2026, 5, 1, 10, d, f, 0, time.UTC)
			_ = os.Chtimes(p, mt, mt)
		}
	}
}

func TestParallelEquivalence_ReadOnlyOps(t *testing.T) {
	tmp := t.TempDir()
	tree := filepath.Join(tmp, "tree")
	createSampleTreeForParallelTests(t, tree)

	runAll := func(kind OpDriveKind) (listFiles []interface{}, sizesFolders []interface{}, hashManifest string, infoTotals infoTreeTotals) {
		pinDriveKindForTest(t, kind)

		ansList, rawList, codeList := runJSONDispatch(t, "list", tree, "--sort", "size", "--limit", "7", "--json")
		if codeList != 0 || ansList.Status != "done" {
			t.Fatalf("%s list failed: code=%d raw=%s", kind, codeList, rawList)
		}
		if got := int(ansList.Numbers["matchedFiles"].(float64)); got != 20 {
			t.Fatalf("%s list matchedFiles=%d, want 20", kind, got)
		}
		listFiles = ansList.Data["files"].([]interface{})

		// nohist: a kept look would add change fields to the second run.
		ansSizes, rawSizes, codeSizes := runJSONDispatch(t, "sizes", tree, "--depth", "2", "--json", "nohist")
		if codeSizes != 0 || ansSizes.Status != "done" {
			t.Fatalf("%s sizes failed: code=%d raw=%s", kind, codeSizes, rawSizes)
		}
		sizesFolders = ansSizes.Data["folders"].([]interface{})

		manifest := filepath.Join(tmp, fmt.Sprintf("sums-%s.txt", kind))
		_, rawHash, codeHash := runJSONDispatch(t, "hash", tree, "--write", manifest, "--force", "--json")
		if codeHash != 0 {
			t.Fatalf("%s hash --write failed: code=%d raw=%s", kind, codeHash, rawHash)
		}
		b, err := os.ReadFile(manifest)
		if err != nil {
			t.Fatal(err)
		}
		hashManifest = string(b)

		_, rawChk, codeChk := runJSONDispatch(t, "hash", tree, "--check", manifest, "--json")
		if codeChk != 0 {
			t.Fatalf("%s hash --check failed: code=%d raw=%s", kind, codeChk, rawChk)
		}

		totals, err := walkInfoTree(tree, true)
		if err != nil {
			t.Fatalf("%s walkInfoTree failed: %v", kind, err)
		}
		infoTotals = totals
		return
	}

	lSeq, sSeq, hSeq, iSeq := runAll(OpDriveHDD)
	lPar, sPar, hPar, iPar := runAll(OpDriveNVMe)

	if !reflect.DeepEqual(lSeq, lPar) {
		t.Errorf("list --limit equivalence mismatch:\nseq=%v\npar=%v", lSeq, lPar)
	}
	if !reflect.DeepEqual(sSeq, sPar) {
		t.Errorf("sizes equivalence mismatch:\nseq=%v\npar=%v", sSeq, sPar)
	}
	if hSeq != hPar {
		t.Errorf("hash manifest equivalence mismatch:\nseq=%s\npar=%s", hSeq, hPar)
	}
	if iSeq != iPar {
		t.Errorf("walkInfoTree equivalence mismatch: seq=%+v par=%+v", iSeq, iPar)
	}
}

func TestParallelEquivalence_TextAndRehashAndCompare(t *testing.T) {
	// rehash keeps the list it replaces in the Recycle Bin; a test never uses
	// the person's own bin.
	_ = newFakeRecycleBackend(t)
	tmp := t.TempDir()
	a := filepath.Join(tmp, "a")
	b := filepath.Join(tmp, "b")
	createSampleTreeForParallelTests(t, a)
	createSampleTreeForParallelTests(t, b)

	pinDriveKindForTest(t, OpDriveNVMe)

	// text-info on parallel tree
	ansTI, rawTI, codeTI := runJSONDispatch(t, "text-info", a, "--json")
	if codeTI != 0 || int(ansTI.Numbers["textFiles"].(float64)) != 20 {
		t.Fatalf("text-info failed: code=%d raw=%s", codeTI, rawTI)
	}

	// replace-text across all 20 files in parallel
	oldF := filepath.Join(tmp, "old.txt")
	newF := filepath.Join(tmp, "new.txt")
	if err := os.WriteFile(oldF, []byte("line2 common"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newF, []byte("line2 updated"), 0o644); err != nil {
		t.Fatal(err)
	}
	globTarget := filepath.Join(a, "sub*", "*.txt")
	ansRT, rawRT, codeRT := runJSONDispatch(t, "replace-text", globTarget, "--old-file", oldF, "--new-file", newF, "--no-undo", "--json")
	if codeRT != 0 || int(ansRT.Numbers["filesChanged"].(float64)) != 20 {
		t.Fatalf("replace-text failed: code=%d raw=%s", codeRT, rawRT)
	}

	// compare --strict --by-hash detects all 20 differing files
	ansCmp, rawCmp, codeCmp := runJSONDispatch(t, "compare", a, b, "--strict", "--by-hash", "--json")
	if codeCmp != 1 || int(ansCmp.Numbers["differentFiles"].(float64)) != 20 {
		t.Fatalf("compare --strict --by-hash: code=%d raw=%s", codeCmp, rawCmp)
	}

	// rehash on a JSON tree in parallel
	rhDir := filepath.Join(tmp, "rehash")
	if err := os.MkdirAll(rhDir, 0o755); err != nil {
		t.Fatal(err)
	}
	beforeHashes := make(map[string][sha256.Size]byte)
	for i := 0; i < 8; i++ {
		p := filepath.Join(rhDir, fmt.Sprintf("doc_%02d.json", i))
		data := []byte(fmt.Sprintf("{\"id\":%d}\n", i))
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
		beforeHashes[p] = sha256.Sum256(data)
	}
	ansRH, rawRH, codeRH := runJSONDispatch(t, "rehash", rhDir, "--json")
	if codeRH != 0 || int(ansRH.Numbers["processedFiles"].(float64)) != 8 {
		t.Fatalf("rehash failed: code=%d raw=%s", codeRH, rawRH)
	}
	for p, prev := range beforeHashes {
		got, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Equal(prev[:], hexDecodeOrNil(hex.EncodeToString(func() []byte { s := sha256.Sum256(got); return s[:] }()))) {
			t.Errorf("rehash did not change %s", p)
		}
	}
}

func hexDecodeOrNil(s string) []byte {
	b, _ := hex.DecodeString(s)
	return b
}

func TestParallelUndoDeleteMoveWipeAndInterruptedJournal(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	pinDriveKindForTest(t, OpDriveNVMe)

	// 1. Multi-file delete + undo
	delDir := filepath.Join(work, "delset")
	if err := os.MkdirAll(delDir, 0o755); err != nil {
		t.Fatal(err)
	}
	var delTargets []string
	for i := 0; i < 10; i++ {
		p := filepath.Join(delDir, fmt.Sprintf("f%02d.txt", i))
		if err := os.WriteFile(p, []byte(fmt.Sprintf("payload-%d", i)), 0o644); err != nil {
			t.Fatal(err)
		}
		delTargets = append(delTargets, p)
	}
	args := append([]string{"delete"}, delTargets...)
	args = append(args, "--yes", "--json")
	ansDel, rawDel, codeDel := runJSONDispatch(t, args...)
	if codeDel != 0 || int(ansDel.Numbers["deletedFiles"].(float64)) != 10 {
		t.Fatalf("parallel delete failed: code=%d raw=%s", codeDel, rawDel)
	}
	delRunID := int64(ansDel.Numbers["runId"].(float64))

	ansUndoDel, rawUndoDel, codeUndoDel := runJSONDispatch(t, "undo", fmt.Sprintf("%d", delRunID), "--json")
	if codeUndoDel != 0 || int(ansUndoDel.Numbers["restoredCount"].(float64)) != 10 {
		t.Fatalf("parallel undo delete failed: code=%d raw=%s", codeUndoDel, rawUndoDel)
	}
	for i, p := range delTargets {
		b, err := os.ReadFile(p)
		if err != nil || string(b) != fmt.Sprintf("payload-%d", i) {
			t.Fatalf("restored %s mismatch: %q err=%v", p, b, err)
		}
	}

	// 2. Multi-file move + undo
	dstDir := filepath.Join(work, "moved")
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		t.Fatal(err)
	}
	moveArgs := append([]string{"move"}, delTargets...)
	moveArgs = append(moveArgs, dstDir, "--yes", "--json")
	ansMov, rawMov, codeMov := runJSONDispatch(t, moveArgs...)
	if codeMov != 0 || int(ansMov.Numbers["movedFiles"].(float64)) != 10 {
		t.Fatalf("parallel move failed: code=%d raw=%s", codeMov, rawMov)
	}
	movRunID := int64(ansMov.Numbers["runId"].(float64))

	ansUndoMov, rawUndoMov, codeUndoMov := runJSONDispatch(t, "undo", fmt.Sprintf("%d", movRunID), "--json")
	if codeUndoMov != 0 || int(ansUndoMov.Numbers["restoredCount"].(float64)) != 10 {
		t.Fatalf("parallel undo move failed: code=%d raw=%s", codeUndoMov, rawUndoMov)
	}
	for _, p := range delTargets {
		if !fileExists(p) {
			t.Fatalf("moved file not restored to %s", p)
		}
	}

	// 3. Parallel wipe keeps folder itself and removes nested tree
	wipeDir := filepath.Join(work, "wipe-tree")
	createSampleTreeForParallelTests(t, wipeDir)
	_, rawWipe, codeWipe := runJSONDispatch(t, "folder", wipeDir, "wipe", "--force", "--json")
	if codeWipe != 0 {
		t.Fatalf("parallel wipe failed: code=%d raw=%s", codeWipe, rawWipe)
	}
	left, err := os.ReadDir(wipeDir)
	if err != nil || len(left) != 0 {
		t.Fatalf("wipe left %d entries (err=%v)", len(left), err)
	}

	// 4. Interrupted batched journal stays undoable after reconciliation
	jDir, err := undoJournalDir()
	if err != nil {
		t.Fatal(err)
	}
	_ = jDir
	fInt := filepath.Join(work, "interrupted.txt")
	if err := os.WriteFile(fInt, []byte("crash-safe"), 0o644); err != nil {
		t.Fatal(err)
	}
	j, err := openUndoJournal(undoRunHeader{
		Operation:    "delete",
		Summary:      fInt,
		Undoable:     true,
		Storage:      "recycle-bin",
		PlannedFiles: 1,
		PlannedBytes: 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := j.recordEntries([]undoJournalLine{{
		Seq:       1,
		Op:        undoOpDelete,
		Phase:     undoPhaseIntent,
		Src:       fInt,
		Size:      10,
		FileCount: 1,
	}}); err != nil {
		t.Fatal(err)
	}
	if _, err := undoRecycle.Recycle(fInt); err != nil {
		t.Fatal(err)
	}
	// Simulate crash before writing done or closing finish; reset active PID to dead PID 999999.
	_ = j.file.Close()
	j.file = nil
	_ = statedir.WriteFileAtomic(j.activePath, []byte("999999\n"), 0o600)

	ansRec, rawRec, codeRec := runJSONDispatch(t, "undo", fmt.Sprintf("%d", j.runID), "--json")
	if codeRec != 0 || int(ansRec.Numbers["restoredCount"].(float64)) != 1 {
		t.Fatalf("interrupted run undo failed: code=%d raw=%s", codeRec, rawRec)
	}
	if b, err := os.ReadFile(fInt); err != nil || string(b) != "crash-safe" {
		t.Fatalf("interrupted file not restored: %q err=%v", b, err)
	}
}
