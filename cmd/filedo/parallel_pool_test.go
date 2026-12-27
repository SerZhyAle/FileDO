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

func TestWalkDirParallelLazyEquivalenceAndStop(t *testing.T) {
	flat := t.TempDir()
	for i := 0; i < 3; i++ {
		if err := os.WriteFile(filepath.Join(flat, fmt.Sprintf("f%d.txt", i)), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	tree := t.TempDir()
	createSampleTreeForParallelTests(t, tree)

	collectLazy := func(dir string, workers int) ([]string, int) {
		var mu sync.Mutex
		var out []string
		probes := 0
		err := walkDirParallelLazy(func() int {
			probes++
			return workers
		}, walkDirTask{dir: dir, rel: ""}, nil, os.ReadDir, func(task walkDirTask, des []os.DirEntry, rerr error) ([]walkDirTask, error) {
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
			t.Fatalf("walkDirParallelLazy(%s, %d): %v", dir, workers, err)
		}
		sort.Strings(out)
		return out, probes
	}

	flatOut, flatProbes := collectLazy(flat, 4)
	if flatProbes != 0 || len(flatOut) != 3 {
		t.Fatalf("flat lazy walk: probes=%d files=%d, want 0 and 3", flatProbes, len(flatOut))
	}

	seqOut, seqProbes := collectLazy(tree, 1)
	parOut, parProbes := collectLazy(tree, 4)
	if seqProbes != 1 || parProbes != 1 {
		t.Fatalf("tree lazy walk probes: seq=%d par=%d, want 1 and 1", seqProbes, parProbes)
	}
	if !reflect.DeepEqual(seqOut, parOut) || len(seqOut) != 20 {
		t.Fatalf("tree lazy walk mismatch: seq=%d par=%d", len(seqOut), len(parOut))
	}

	// Stop before root read: no probe.
	probes := 0
	err := walkDirParallelLazy(func() int {
		probes++
		return 4
	}, walkDirTask{dir: tree}, func() bool { return true }, os.ReadDir, func(walkDirTask, []os.DirEntry, error) ([]walkDirTask, error) {
		return nil, nil
	})
	if !errors.Is(err, errRunStopped) || probes != 0 {
		t.Fatalf("pre-stopped lazy walk: err=%v probes=%d, want errRunStopped and 0", err, probes)
	}

	// Stop flipping true right after root read/visit even when subfolders exist: no probe.
	var stopAfterRoot atomic.Bool
	probes = 0
	err = walkDirParallelLazy(func() int {
		probes++
		return 4
	}, walkDirTask{dir: tree}, stopAfterRoot.Load, os.ReadDir, func(task walkDirTask, des []os.DirEntry, rerr error) ([]walkDirTask, error) {
		stopAfterRoot.Store(true)
		return []walkDirTask{{dir: filepath.Join(tree, "sub00"), rel: "sub00"}}, nil
	})
	if !errors.Is(err, errRunStopped) || probes != 0 {
		t.Fatalf("post-root-stopped lazy walk: err=%v probes=%d, want errRunStopped and 0", err, probes)
	}
}

func TestFlatWalksSkipDriveKindProbe(t *testing.T) {
	saved := detectOpDriveKindFn
	t.Cleanup(func() { detectOpDriveKindFn = saved })

	var probes atomic.Int64
	activeKind := OpDriveNVMe
	detectOpDriveKindFn = func(string) OpDriveKind {
		probes.Add(1)
		return activeKind
	}

	flat := t.TempDir()
	singleFile := filepath.Join(flat, "needle.txt")
	if err := os.WriteFile(singleFile, []byte("hello needle\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(flat, "other.txt"), []byte("other\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tree := t.TempDir()
	createSampleTreeForParallelTests(t, tree)

	// 1. list: depth 1 (flat and tree) and deep flat ask 0 times; deep tree asks once.
	for _, tc := range []struct {
		name  string
		dir   string
		depth int
		want  int64
	}{
		{"list-depth1-flat", flat, 1, 0},
		{"list-depth1-tree", tree, 1, 0},
		{"list-deep-flat", flat, 0, 0},
		{"list-deep-tree", tree, 0, 1},
	} {
		probes.Store(0)
		if _, err := gatherList(&listOpts{target: tc.dir, kind: "file", sortBy: "name", maxDepth: tc.depth}, tc.dir); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if got := probes.Load(); got != tc.want {
			t.Errorf("%s probes = %d, want %d", tc.name, got, tc.want)
		}
	}

	// Golden order equivalence: HDD (1 worker) vs NVMe (lazy parallel).
	listPaths := func(kind OpDriveKind) []string {
		activeKind = kind
		res, err := gatherList(&listOpts{target: tree, kind: "file", sortBy: "name", maxDepth: 0}, tree)
		if err != nil {
			t.Fatalf("gatherList(%s): %v", kind, err)
		}
		sort.Slice(res.shown, func(i, j int) bool { return res.shown[i].Path < res.shown[j].Path })
		out := make([]string, len(res.shown))
		for i, e := range res.shown {
			out[i] = e.Path
		}
		return out
	}
	hddList := listPaths(OpDriveHDD)
	nvmeList := listPaths(OpDriveNVMe)
	if !reflect.DeepEqual(hddList, nvmeList) || len(hddList) != 20 {
		t.Fatalf("list golden mismatch: hdd=%d nvme=%d", len(hddList), len(nvmeList))
	}

	// 2. sizes: flat asks 0 times, tree asks once (sizes depth 1 still descends to sum subfolders).
	probes.Store(0)
	if _, err := gatherSizes(&sizesOpts{target: flat, maxDepth: 1}, flat); err != nil {
		t.Fatalf("sizes flat: %v", err)
	}
	if got := probes.Load(); got != 0 {
		t.Errorf("sizes flat probes = %d, want 0", got)
	}
	probes.Store(0)
	if _, err := gatherSizes(&sizesOpts{target: tree, maxDepth: 1}, tree); err != nil {
		t.Fatalf("sizes tree: %v", err)
	}
	if got := probes.Load(); got != 1 {
		t.Errorf("sizes tree probes = %d, want 1", got)
	}

	// 3. select: flat asks 0 times, tree asks once.
	probes.Store(0)
	if _, err := scanSelectFiles(&selectOpts{target: flat, sortBy: "name"}, nil); err != nil {
		t.Fatalf("select flat: %v", err)
	}
	if got := probes.Load(); got != 0 {
		t.Errorf("select flat probes = %d, want 0", got)
	}
	probes.Store(0)
	if _, err := scanSelectFiles(&selectOpts{target: tree, sortBy: "name"}, nil); err != nil {
		t.Fatalf("select tree: %v", err)
	}
	if got := probes.Load(); got != 1 {
		t.Errorf("select tree probes = %d, want 1", got)
	}

	// 4. find-text and text-info: single file asks 0 times; folder asks once (not twice).
	for _, tc := range []struct {
		name string
		args []string
		want int64
	}{
		{"find-text-file", []string{"find-text", singleFile, "needle", "--json"}, 0},
		{"find-text-dir", []string{"find-text", flat, "needle", "--json"}, 1},
		{"text-info-file", []string{"text-info", singleFile, "--json"}, 0},
		{"text-info-dir", []string{"text-info", flat, "--json"}, 1},
	} {
		probes.Store(0)
		_, raw, code := runJSONDispatch(t, tc.args...)
		if code != 0 {
			t.Fatalf("%s failed: code=%d raw=%s", tc.name, code, raw)
		}
		if got := probes.Load(); got != tc.want {
			t.Errorf("%s probes = %d, want %d", tc.name, got, tc.want)
		}
	}

	// 5. workersPairForPaths probes each path once and takes the conservative minimum per workload.
	detectOpDriveKindFn = func(p string) OpDriveKind {
		probes.Add(1)
		if len(p) > 0 && (p[0] == 'H' || p[0] == 'h') {
			return OpDriveHDD
		}
		return OpDriveNVMe
	}
	probes.Store(0)
	wWalk, wRead := workersPairForPaths(WorkloadMetadataWalk, WorkloadCPURead, `N:\fast`, `H:\slow`)
	if got := probes.Load(); got != 2 {
		t.Errorf("workersPairForPaths probes = %d, want 2", got)
	}
	if wWalk != 1 || wRead != 1 {
		t.Errorf("workersPairForPaths mixed NVMe+HDD = (%d, %d), want (1, 1)", wWalk, wRead)
	}
}

func TestCachedVolumePathName(t *testing.T) {
	savedFn := volumePathNameFn
	t.Cleanup(func() { volumePathNameFn = savedFn })
	opVolPathCache.Lock()
	savedMap := opVolPathCache.byPath
	opVolPathCache.byPath = nil
	opVolPathCache.Unlock()
	t.Cleanup(func() {
		opVolPathCache.Lock()
		opVolPathCache.byPath = savedMap
		opVolPathCache.Unlock()
	})

	calls := 0
	failNext := false
	volumePathNameFn = func(p string) (string, error) {
		calls++
		if failNext {
			return "", errors.New("transient error")
		}
		return `Z:\`, nil
	}

	p := `Z:\filedo-vol-cache-test\folder`
	v1, err := cachedVolumePathName(p)
	if err != nil || v1 != `Z:\` || calls != 1 {
		t.Fatalf("first call: vol=%q err=%v calls=%d", v1, err, calls)
	}
	v2, err := cachedVolumePathName(filepath.Join(`z:\FILEDO-VOL-CACHE-TEST`, "folder"))
	if err != nil || v2 != `Z:\` || calls != 1 {
		t.Fatalf("second cached call: vol=%q err=%v calls=%d, want Z:\\, nil, 1", v2, err, calls)
	}

	failNext = true
	pErr := `Z:\filedo-vol-cache-test\err`
	if _, err := cachedVolumePathName(pErr); err == nil {
		t.Fatal("expected transient error")
	}
	failNext = false
	if v3, err := cachedVolumePathName(pErr); err != nil || v3 != `Z:\` || calls != 3 {
		t.Fatalf("retry after uncached error: vol=%q err=%v calls=%d, want Z:\\, nil, 3", v3, err, calls)
	}

	// detectOpDriveKindReal reuses opVolPathCache without re-asking volumePathNameFn.
	opDriveKindCache.Store(`Z:\`, OpDriveSSD)
	t.Cleanup(func() { opDriveKindCache.Delete(`Z:\`) })
	calls = 0
	if got := detectOpDriveKindReal(p); got != OpDriveSSD || calls != 0 {
		t.Fatalf("detectOpDriveKindReal cached path: kind=%s calls=%d, want SSD and 0", got, calls)
	}
}
