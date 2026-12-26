package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func benchTestClass(layout string) benchClass {
	return benchClass{Name: "tiny-few-" + layout, Size: "tiny", Count: "few", Layout: layout, Files: 12, MinBytes: 1, MaxBytes: 700}
}

func TestStrategyBenchGeneratorIsDeterministic(t *testing.T) {
	ctx := context.Background()
	for _, layout := range []string{benchLayoutFlat, benchLayoutDeep} {
		var digests []string
		for _, seed := range []uint64{7, 7, 8} {
			root := filepath.Join(t.TempDir(), "tree")
			written, err := generateBenchTree(ctx, root, seed, benchTestClass(layout))
			if err != nil {
				t.Fatal(err)
			}
			read, err := readBenchTree(ctx, root)
			if err != nil {
				t.Fatal(err)
			}
			if d := diffBenchManifests(written, read); d != "" || len(read) != 12 {
				t.Fatalf("%s: disk differs from the manifest: %q, %d files", layout, d, len(read))
			}
			digests = append(digests, read.digest())
		}
		if digests[0] != digests[1] {
			t.Errorf("%s: the same seed gave two different trees", layout)
		}
		if digests[0] == digests[2] {
			t.Errorf("%s: another seed gave the same tree", layout)
		}
	}
}

// benchFake does what the verbs do, in process.
func benchFake(failVerb string) benchExec {
	return benchFakeTimed(failVerb, nil)
}

// benchFakeTimed does what the verbs do in process, with optional controlled
// wall-time injection per (verb, strategy, repeat) and env capture.
func benchFakeTimed(failVerb string, wallFn func(verb, strategy string, env []string) time.Duration) benchExec {
	binned := ""
	return func(ctx context.Context, dir string, env []string, args ...string) (benchChild, error) {
		if args[0] == failVerb {
			return benchChild{}, errors.New("forced failure")
		}
		var err error
		var out []byte
		copyTo := func(src, dst string) error {
			m, err := readBenchTree(ctx, src)
			for rel := range m {
				data, rerr := os.ReadFile(filepath.Join(src, rel))
				path := filepath.Join(dst, rel)
				err = errors.Join(err, rerr, os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, data, 0o644))
			}
			return err
		}
		switch args[0] {
		case "copy":
			err = copyTo(args[1], args[2])
		case "move":
			err = os.Rename(args[1], filepath.Join(args[2], filepath.Base(args[1])))
		case "delete":
			// The fake bin is a sibling folder that `undo` moves back.
			binned = args[1]
			err = os.Rename(binned, binned+".bin")
			out = []byte(`{"undo":{"available":true,"storage":"recycle-bin","runId":1}}`)
		case "undo":
			err = os.Rename(binned+".bin", binned)
		case "hash":
			m, rerr := readBenchTree(ctx, args[1])
			var list strings.Builder
			for rel, e := range m {
				fmt.Fprintf(&list, "%s  %s\n", e.SHA256, rel)
			}
			err = errors.Join(rerr, os.WriteFile(args[3], []byte(list.String()), 0o644))
		}
		var wall time.Duration
		if wallFn != nil {
			wall = wallFn(args[0], "", env)
		}
		return benchChild{wall: wall, stdout: out}, err
	}
}

func TestStrategyBenchCleanupAndReport(t *testing.T) {
	for _, failVerb := range []string{"", "move"} {
		base := t.TempDir()
		source, target := filepath.Join(base, "src"), filepath.Join(base, "dst")
		if err := os.Mkdir(target, 0o755); err != nil {
			t.Fatal(err)
		}
		space, err := newBenchSpace(source, target)
		if err != nil {
			t.Fatal(err)
		}
		o := benchOptions{seed: 3, repeat: 2, profile: "smoke", classes: []benchClass{benchTestClass(benchLayoutDeep)}}
		report, code := runStrategyBench(context.Background(), o, space, benchFake(failVerb))

		entries, err := os.ReadDir(target)
		if err != nil || len(entries) != 0 {
			t.Errorf("fail=%q: target not left empty: %v %v", failVerb, entries, err)
		}
		if _, err := os.Stat(source); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("fail=%q: the source folder the bench created is still there", failVerb)
		}
		wantCode, wantRows, wantStatus := 0, 10, benchStatusCompleted
		if failVerb != "" {
			wantCode, wantRows, wantStatus = 2, 3, benchStatusFailed
		}
		if code != wantCode || len(report.Runs) != wantRows || report.Status != wantStatus {
			t.Errorf("fail=%q: code %d rows %d status %s (%s)", failVerb, code, len(report.Runs), report.Status, report.Error)
		}
		if len(report.Warnings) != 0 {
			t.Errorf("fail=%q: warnings %v", failVerb, report.Warnings)
		}
		if report.OSCache != benchCacheBypassLabel {
			t.Errorf("fail=%q: osCache = %q, want %q", failVerb, report.OSCache, benchCacheBypassLabel)
		}
		for _, row := range report.Runs {
			if row.ByteCheck != benchCheckOK {
				t.Errorf("%s %s: %s %s", row.Verb, row.Class, row.ByteCheck, row.Detail)
			}
		}
		path := filepath.Join(base, "report.json")
		if err := report.write(path); err != nil {
			t.Fatal(err)
		}
		validateBenchReport(t, path)
	}
}

func TestStrategyBenchStopCleansUp(t *testing.T) {
	base := t.TempDir()
	space, err := newBenchSpace(filepath.Join(base, "src"), filepath.Join(base, "dst"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	fake := benchFake("")
	// The stop arrives while the move runs, with trees on both sides.
	run := func(c context.Context, dir string, env []string, args ...string) (benchChild, error) {
		res, err := fake(c, dir, env, args...)
		if args[0] == "move" {
			stop()
		}
		return res, err
	}
	o := benchOptions{seed: 3, repeat: 1, profile: "smoke", classes: []benchClass{benchTestClass(benchLayoutFlat)}}
	report, code := runStrategyBench(ctx, o, space, run)
	if code != 16 || report.Status != benchStatusStopped {
		t.Errorf("code %d status %s", code, report.Status)
	}
	if left, err := os.ReadDir(base); err != nil || len(left) != 0 {
		t.Errorf("left behind: %v %v", left, err)
	}
}

func TestStrategyBenchRefusesForeignFolders(t *testing.T) {
	base := t.TempDir()
	full := filepath.Join(base, "full")
	keep := filepath.Join(full, "keep.txt")
	if err := errors.Join(os.Mkdir(full, 0o755), os.WriteFile(keep, []byte("x"), 0o644)); err != nil {
		t.Fatal(err)
	}
	if _, err := newBenchSpace(filepath.Join(base, "new"), full); err == nil {
		t.Fatal("a folder with files was accepted")
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatal("the refusal touched the folder:", err)
	}
	if _, err := os.Stat(filepath.Join(base, "new")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the refusal left a folder behind")
	}
	if _, err := newBenchSpace(filepath.Join(base, "a"), filepath.Join(base, "a", "b")); err == nil {
		t.Fatal("overlapping folders were accepted")
	}
}

func TestStrategyBenchDefaultsUnchangedWhenUnset(t *testing.T) {
	restore := setBenchKnobsForTest(nil)
	defer restore()

	if activeBenchKnobs() != nil {
		t.Fatal("expected nil activeBenchKnobs when unset")
	}
	if benchWantsOSCopy() || benchWantsNoBufferingRead() || benchWantsWriteThrough() || benchWantsSizeSplit() || benchWantsFeedback() {
		t.Fatal("expected all bench feature predicates false when unset")
	}

	// Copy: SSD -> SSD, HDD -> HDD, SSD -> USB keep today's exact strategy.
	ssd := &DriveInfo{DriveType: DriveTypeSSD, ClusterSize: 4096}
	hdd := &DriveInfo{DriveType: DriveTypeHDD, ClusterSize: 4096}
	usb := &DriveInfo{DriveType: DriveTypeUSB, ClusterSize: 4096}

	optSSD := GetOptimalCopyConfig(ssd, ssd)
	cfgSSD := optimalFastCopyConfig(&optSSD)
	if cfgSSD.MaxConcurrentFiles != optSSD.OptimalThreadCount || cfgSSD.SmallFileBatchSize != 25 || cfgSSD.DirectIO || cfgSSD.ForceFlush {
		t.Errorf("SSD->SSD default drifted: %+v", cfgSSD)
	}

	optHDD := GetOptimalCopyConfig(hdd, hdd)
	cfgHDD := optimalFastCopyConfig(&optHDD)
	if cfgHDD.MaxConcurrentFiles != optHDD.OptimalThreadCount || !cfgHDD.DirectIO || cfgHDD.ForceFlush || cfgHDD.SmallFileBatchSize != 25 {
		t.Errorf("HDD->HDD default drifted: %+v", cfgHDD)
	}

	optUSB := GetOptimalCopyConfig(ssd, usb)
	cfgUSB := optimalFastCopyConfig(&optUSB)
	if cfgUSB.MaxConcurrentFiles != optUSB.OptimalThreadCount || cfgUSB.DirectIO || !cfgUSB.ForceFlush || cfgUSB.SmallFileBatchSize != 25 {
		t.Errorf("SSD->USB default drifted: %+v", cfgUSB)
	}

	eng := newCopyEngine("copy", NewFastCopyConfig(), nil, NewInterruptHandler())
	defer eng.close()
	if eng.config.MaxConcurrentFiles != 8 || eng.config.SmallFileBatchSize != 25 || eng.largeSem != nil || eng.feedback != nil {
		t.Errorf("copyEngine default drifted: workers=%d batch=%d largeSem=%v feedback=%v",
			eng.config.MaxConcurrentFiles, eng.config.SmallFileBatchSize, eng.largeSem != nil, eng.feedback != nil)
	}

	// Move / Delete / Hash / Compare worker and buffer defaults.
	dir := t.TempDir()
	kind := detectOpDriveKind(dir)
	cpus := runtime.NumCPU()
	for _, wl := range []OpWorkload{WorkloadWriteModify, WorkloadCPURead, WorkloadMetadataWalk} {
		want := workersForDriveKind(kind, wl, cpus)
		if got := workersForPaths(wl, dir); got != want {
			t.Errorf("workersForPaths(%v) = %d, want %d", wl, got, want)
		}
	}
	if got := scaledBufferSize(256<<10, 1<<20, 64<<10); got != 256<<10 {
		t.Errorf("scaledBufferSize default = %d, want %d", got, 256<<10)
	}
	if got := scaledBufferSize(512<<10, 4<<20, 128<<10); got != 512<<10 {
		t.Errorf("move scaledBufferSize default = %d, want %d", got, 512<<10)
	}
	if got := deleteRecycleWaveSize(4, true); got != recycleBatchWaveSize {
		t.Errorf("deleteRecycleWaveSize default = %d, want %d", got, recycleBatchWaveSize)
	}
}

func TestStrategyBenchKnobsReachEngines(t *testing.T) {
	t.Run("env-roundtrip-and-validation", func(t *testing.T) {
		k := benchStrategyKnobs{
			Workers:         6,
			BufferBytes:     2 << 20,
			BatchSmallFiles: boolPtr(true),
			BatchSize:       40,
			CopyMethod:      benchCopyOS,
			CacheMode:       benchCacheWriteThrough,
			PerSizeClass:    benchSizeSplit,
			Scheduler:       benchSchedFeedback,
		}
		raw, err := encodeBenchStrategyKnobs(k)
		if err != nil {
			t.Fatal(err)
		}
		parsed, err := parseBenchStrategyKnobs(raw)
		if err != nil || parsed == nil {
			t.Fatalf("parse failed: %v %v", parsed, err)
		}
		if parsed.Workers != 6 || parsed.BufferBytes != 2<<20 || parsed.BatchSmallFiles == nil || !*parsed.BatchSmallFiles ||
			parsed.BatchSize != 40 || parsed.CopyMethod != benchCopyOS || parsed.CacheMode != benchCacheWriteThrough ||
			parsed.PerSizeClass != benchSizeSplit || parsed.Scheduler != benchSchedFeedback {
			t.Fatalf("roundtrip mismatch: %+v", parsed)
		}
		for _, bad := range []string{
			`{"workers":-1}`,
			`{"copyMethod":"magic"}`,
			`{"cacheMode":"ram"}`,
			`{"perSizeClass":"random"}`,
			`{"scheduler":"oracle"}`,
			`not-json`,
		} {
			if _, err := parseBenchStrategyKnobs(bad); err == nil {
				t.Errorf("expected error for invalid payload %s", bad)
			}
		}
	})

	dir := t.TempDir()
	ssd := &DriveInfo{DriveType: DriveTypeSSD, ClusterSize: 4096}
	optSSD := GetOptimalCopyConfig(ssd, ssd)

	t.Run("workers", func(t *testing.T) {
		defer setBenchKnobsForTest(&benchStrategyKnobs{Workers: 5})()
		cfg := optimalFastCopyConfig(&optSSD)
		if cfg.MaxConcurrentFiles != 5 {
			t.Fatalf("optimalFastCopyConfig workers = %d, want 5", cfg.MaxConcurrentFiles)
		}
		eng := newCopyEngine("copy", NewFastCopyConfig(), nil, NewInterruptHandler())
		defer eng.close()
		if eng.config.MaxConcurrentFiles != 5 {
			t.Fatalf("copyEngine workers = %d, want 5", eng.config.MaxConcurrentFiles)
		}
		for _, wl := range []OpWorkload{WorkloadWriteModify, WorkloadCPURead, WorkloadMetadataWalk} {
			if got := workersForPaths(wl, dir); got != 5 {
				t.Fatalf("workersForPaths(%v) = %d, want 5", wl, got)
			}
		}
	})

	t.Run("bufferBytes", func(t *testing.T) {
		defer setBenchKnobsForTest(&benchStrategyKnobs{BufferBytes: 2 << 20})()
		cfg := optimalFastCopyConfig(&optSSD)
		if cfg.MinBufferSize != 2<<20 || cfg.MaxBufferSize != 2<<20 {
			t.Fatalf("optimalFastCopyConfig buffer = %d..%d, want 2MiB", cfg.MinBufferSize, cfg.MaxBufferSize)
		}
		eng := newCopyEngine("copy", NewFastCopyConfig(), nil, NewInterruptHandler())
		defer eng.close()
		if eng.bufLimit != 2<<20 {
			t.Fatalf("copyEngine bufLimit = %d, want 2MiB", eng.bufLimit)
		}
		if got := scaledBufferSize(256<<10, 1<<20, 64<<10); got != 2<<20 {
			t.Fatalf("scaledBufferSize = %d, want 2MiB", got)
		}
	})

	t.Run("batchSmallFiles-off", func(t *testing.T) {
		defer setBenchKnobsForTest(&benchStrategyKnobs{BatchSmallFiles: boolPtr(false)})()
		cfg := optimalFastCopyConfig(&optSSD)
		if cfg.SmallFileBatchSize != 1 {
			t.Fatalf("SmallFileBatchSize = %d, want 1", cfg.SmallFileBatchSize)
		}
		eng := newCopyEngine("copy", NewFastCopyConfig(), nil, NewInterruptHandler())
		defer eng.close()
		if eng.config.SmallFileBatchSize != 1 {
			t.Fatalf("copyEngine SmallFileBatchSize = %d, want 1", eng.config.SmallFileBatchSize)
		}
		if got := deleteRecycleWaveSize(4, true); got != 1 {
			t.Fatalf("deleteRecycleWaveSize batch-off = %d, want 1", got)
		}
	})

	t.Run("batchSmallFiles-on-and-size", func(t *testing.T) {
		defer setBenchKnobsForTest(&benchStrategyKnobs{BatchSmallFiles: boolPtr(true), BatchSize: 42})()
		cfg := optimalFastCopyConfig(&optSSD)
		if cfg.SmallFileBatchSize != 42 {
			t.Fatalf("SmallFileBatchSize = %d, want 42", cfg.SmallFileBatchSize)
		}
		eng := newCopyEngine("copy", NewFastCopyConfig(), nil, NewInterruptHandler())
		defer eng.close()
		if eng.config.SmallFileBatchSize != 42 {
			t.Fatalf("copyEngine SmallFileBatchSize = %d, want 42", eng.config.SmallFileBatchSize)
		}
		if got := deleteRecycleWaveSize(4, true); got != 42 {
			t.Fatalf("deleteRecycleWaveSize batchSize=42 = %d, want 42", got)
		}
	})

	t.Run("copyMethod-os", func(t *testing.T) {
		resetBenchCountersForTest()
		defer setBenchKnobsForTest(&benchStrategyKnobs{CopyMethod: benchCopyOS})()

		tmp := t.TempDir()
		src := filepath.Join(tmp, "src.bin")
		dst := filepath.Join(tmp, "dst.bin")
		moveDst := filepath.Join(tmp, "moved.bin")
		payload := bytes.Repeat([]byte("filedo-os-copy-test!"), 512)
		if err := os.WriteFile(src, payload, 0o644); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(src)
		if err != nil {
			t.Fatal(err)
		}
		if err := copyOneFile(context.Background(), src, info, dst, fileCopyOptions{}); err != nil {
			t.Fatalf("copyOneFile with os copy failed: %v", err)
		}
		partial, shaHex, err := copyFileStageVerifiedWithBuf(src, moveDst, info, make([]byte, 4096))
		if err != nil {
			t.Fatalf("copyFileStageVerifiedWithBuf with os copy failed: %v", err)
		}
		if err := partial.Commit(info.ModTime(), false); err != nil {
			t.Fatalf("stage commit failed: %v", err)
		}
		wantSum := sha256.Sum256(payload)
		if shaHex != hex.EncodeToString(wantSum[:]) {
			t.Fatalf("stage sha mismatch: %s", shaHex)
		}
		if benchOSCopyCalls.Load() != 2 {
			t.Fatalf("benchOSCopyCalls = %d, want 2 (copy + move stage)", benchOSCopyCalls.Load())
		}
		got, err := os.ReadFile(dst)
		if err != nil || !bytes.Equal(got, payload) {
			t.Fatalf("os copy payload mismatch: err=%v len=%d", err, len(got))
		}
		gotMove, err := os.ReadFile(moveDst)
		if err != nil || !bytes.Equal(gotMove, payload) {
			t.Fatalf("os move-stage payload mismatch: err=%v len=%d", err, len(gotMove))
		}
	})

	t.Run("cacheMode-write-through", func(t *testing.T) {
		resetBenchCountersForTest()
		defer setBenchKnobsForTest(&benchStrategyKnobs{CacheMode: benchCacheWriteThrough})()

		cfg := optimalFastCopyConfig(&optSSD)
		if !cfg.DirectIO || !cfg.ForceFlush {
			t.Fatalf("write-through config = %+v, want DirectIO+ForceFlush", cfg)
		}
		tmp := t.TempDir()
		src := filepath.Join(tmp, "src.bin")
		dst := filepath.Join(tmp, "dst.bin")
		payload := bytes.Repeat([]byte("wt-data-"), 200)
		if err := os.WriteFile(src, payload, 0o644); err != nil {
			t.Fatal(err)
		}
		info, _ := os.Stat(src)
		if err := copyOneFile(context.Background(), src, info, dst, fileCopyOptions{}); err != nil {
			t.Fatalf("copyOneFile write-through failed: %v", err)
		}
		if benchWriteThroughCreates.Load() != 1 {
			t.Fatalf("benchWriteThroughCreates = %d, want 1", benchWriteThroughCreates.Load())
		}
		got, err := os.ReadFile(dst)
		if err != nil || !bytes.Equal(got, payload) {
			t.Fatalf("write-through payload mismatch: err=%v", err)
		}
	})

	t.Run("cacheMode-no-buffering", func(t *testing.T) {
		resetBenchCountersForTest()
		defer setBenchKnobsForTest(&benchStrategyKnobs{CacheMode: benchCacheNoBuffering})()

		tmp := t.TempDir()
		src := filepath.Join(tmp, "src.bin")
		dst := filepath.Join(tmp, "dst.bin")
		payload := bytes.Repeat([]byte("nobuf-"), 1500) // non-sector-aligned length
		if err := os.WriteFile(src, payload, 0o644); err != nil {
			t.Fatal(err)
		}
		info, _ := os.Stat(src)
		if err := copyOneFile(context.Background(), src, info, dst, fileCopyOptions{}); err != nil {
			t.Fatalf("copyOneFile no-buffering failed: %v", err)
		}
		wantSum := sha256.Sum256(payload)
		wantHex := hex.EncodeToString(wantSum[:])

		gotHex, nbytes, err := computeFileChecksum(src, "sha256", make([]byte, 4096))
		if err != nil || gotHex != wantHex || nbytes != int64(len(payload)) {
			t.Fatalf("computeFileChecksum no-buffering: err=%v hex=%s want=%s n=%d", err, gotHex, wantHex, nbytes)
		}
		gotBytes, err := hashFileSHA256(src)
		if err != nil || hex.EncodeToString(gotBytes) != wantHex {
			t.Fatalf("hashFileSHA256 no-buffering: err=%v hex=%x", err, gotBytes)
		}
		if benchNoBufOpens.Load() < 3 {
			t.Fatalf("benchNoBufOpens = %d, want >= 3 (copy + hash + compare)", benchNoBufOpens.Load())
		}
		if benchWriteThroughCreates.Load() < 1 {
			t.Fatalf("benchWriteThroughCreates = %d, want >= 1", benchWriteThroughCreates.Load())
		}
	})

	t.Run("perSizeClass-sequential", func(t *testing.T) {
		defer setBenchKnobsForTest(&benchStrategyKnobs{Workers: 8, PerSizeClass: benchSizeSequential})()
		cfg := optimalFastCopyConfig(&optSSD)
		if cfg.MaxConcurrentFiles != 1 {
			t.Fatalf("sequential optimalFastCopyConfig workers = %d, want 1", cfg.MaxConcurrentFiles)
		}
		if got := workersForPaths(WorkloadCPURead, dir); got != 1 {
			t.Fatalf("sequential workersForPaths = %d, want 1", got)
		}
	})

	t.Run("perSizeClass-split", func(t *testing.T) {
		resetBenchCountersForTest()
		oldThresh := benchSizeSplitThreshold
		benchSizeSplitThreshold = 512
		defer func() { benchSizeSplitThreshold = oldThresh }()
		defer setBenchKnobsForTest(&benchStrategyKnobs{Workers: 4, PerSizeClass: benchSizeSplit})()

		tmp := t.TempDir()
		srcDir := filepath.Join(tmp, "src")
		dstDir := filepath.Join(tmp, "dst")
		if err := os.MkdirAll(srcDir, 0o755); err != nil {
			t.Fatal(err)
		}
		// 2 small files (<512 B) + 3 large files (>=512 B)
		for i := 0; i < 2; i++ {
			if err := os.WriteFile(filepath.Join(srcDir, fmt.Sprintf("small_%d.bin", i)), make([]byte, 100), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		for i := 0; i < 3; i++ {
			if err := os.WriteFile(filepath.Join(srcDir, fmt.Sprintf("large_%d.bin", i)), bytes.Repeat([]byte("L"), 1024), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		eng := newCopyEngine("copy", NewFastCopyConfig(), nil, NewInterruptHandler())
		defer eng.close()
		if eng.largeSem == nil {
			t.Fatal("expected largeSem to be initialized for perSizeClass=split")
		}
		if err := eng.copyTree(srcDir, dstDir); err != nil {
			t.Fatalf("copyTree split failed: %v", err)
		}
		if got := benchSizeSplitSerials.Load(); got != 3 {
			t.Fatalf("benchSizeSplitSerials = %d, want 3 (large files only)", got)
		}
	})

	t.Run("scheduler-feedback", func(t *testing.T) {
		resetBenchCountersForTest()
		defer setBenchKnobsForTest(&benchStrategyKnobs{Workers: 8, Scheduler: benchSchedFeedback})()

		eng := newCopyEngine("copy", NewFastCopyConfig(), nil, NewInterruptHandler())
		defer eng.close()
		if eng.feedback == nil {
			t.Fatal("expected feedback controller on copyEngine")
		}

		// Exercise parallelForEach feedback path.
		items := make([]int, 16)
		seen := make([]bool, len(items))
		parallelForEach(4, items, nil, func(idx int, _ int) {
			seen[idx] = true
		})
		for i, ok := range seen {
			if !ok {
				t.Fatalf("item %d missed in feedback parallelForEach", i)
			}
		}
		if benchFeedbackRuns.Load() < 2 {
			t.Fatalf("benchFeedbackRuns = %d, want >= 2", benchFeedbackRuns.Load())
		}

		// Deterministic hill-climbing + backoff check.
		fb := newBenchFeedbackController(8)
		initial := fb.limit
		up1 := fb.stepRateLocked(100)
		if up1 != initial+1 {
			t.Fatalf("first feedback step = %d, want %d", up1, initial+1)
		}
		up2 := fb.stepRateLocked(120) // >5% improvement -> keep increasing
		if up2 != up1+1 {
			t.Fatalf("improving step = %d, want %d", up2, up1+1)
		}
		down := fb.stepRateLocked(90) // >10% drop -> reverse and back off
		if down != up2-1 {
			t.Fatalf("regression backoff step = %d, want %d", down, up2-1)
		}
	})
}

func TestStrategyBenchMatrixNoiseBandAndWinners(t *testing.T) {
	base := t.TempDir()
	space, err := newBenchSpace(filepath.Join(base, "src"), filepath.Join(base, "dst"))
	if err != nil {
		t.Fatal(err)
	}
	classDecisive := benchClass{Name: "tiny-few-flat", Size: "tiny", Count: "few", Layout: benchLayoutFlat, Files: 4, MinBytes: 64, MaxBytes: 128}
	classNoisy := benchClass{Name: "small-few-flat", Size: "small", Count: "few", Layout: benchLayoutFlat, Files: 4, MinBytes: 128, MaxBytes: 256}
	strats, err := selectBenchStrategies(benchModeMatrix, "baseline,par-w8,os-copy")
	if err != nil {
		t.Fatal(err)
	}

	// Deterministic timings:
	// - tiny-few-flat copy: par-w8 [50,52,54] (median 52, band 4/52=0.0769) beats os-copy [80,82,84] & baseline [100,102,104] -> decisive winner: par-w8
	// - small-few-flat copy: par-w8 [98,100,108] (median 100, band 0.10) vs baseline [100,105,110] (median 105, margin 0.05 <= band 0.10) -> no winner (within noise)
	timings := map[string][]int{
		"tiny-few-flat|baseline":  {100, 102, 104},
		"tiny-few-flat|par-w8":    {50, 52, 54},
		"tiny-few-flat|os-copy":   {80, 82, 84},
		"small-few-flat|baseline": {100, 105, 110},
		"small-few-flat|par-w8":   {98, 100, 108},
		"small-few-flat|os-copy":  {140, 145, 150},
	}
	counts := map[string]int{}
	seenEnvs := map[string]string{}
	fake := benchFake("")
	run := func(ctx context.Context, dir string, env []string, args ...string) (benchChild, error) {
		res, err := fake(ctx, dir, env, args...)
		if err != nil {
			return res, err
		}
		// Identify class from path and strategy from env.
		class := "tiny-few-flat"
		if len(args) > 1 && strings.Contains(args[1], "small-few-flat") {
			class = "small-few-flat"
		}
		strat := benchBaseline
		for _, e := range env {
			if strings.HasPrefix(e, benchStrategyEnv+"=") {
				raw := strings.TrimPrefix(e, benchStrategyEnv+"=")
				k, perr := parseBenchStrategyKnobs(raw)
				if perr != nil {
					t.Errorf("invalid bench env %q: %v", raw, perr)
				}
				switch {
				case k != nil && k.Workers == 8:
					strat = "par-w8"
				case k != nil && k.CopyMethod == benchCopyOS:
					strat = "os-copy"
				}
				seenEnvs[strat] = raw
			}
		}
		key := class + "|" + strat
		seq := timings[key]
		idx := counts[key] % len(seq)
		counts[key]++
		res.wall = time.Duration(seq[idx]) * time.Millisecond
		return res, nil
	}

	o := benchOptions{
		seed:       9,
		repeat:     3,
		profile:    "smoke",
		mode:       benchModeMatrix,
		cache:      "bypass",
		classes:    []benchClass{classDecisive, classNoisy},
		strategies: strats,
		verbs:      []string{"copy"},
	}
	report, code := runStrategyBench(context.Background(), o, space, run)
	if code != 0 || report.Status != benchStatusCompleted {
		t.Fatalf("code=%d status=%s err=%s", code, report.Status, report.Error)
	}
	if report.OSCache != benchCacheBypassLabel {
		t.Fatalf("osCache = %q, want %q", report.OSCache, benchCacheBypassLabel)
	}
	if len(report.Runs) != 18 {
		t.Fatalf("got %d runs, want 18 (2 classes x 3 strategies x 3 repeats)", len(report.Runs))
	}
	for _, s := range []string{"baseline", "par-w8", "os-copy"} {
		if seenEnvs[s] == "" {
			t.Errorf("strategy %s did not receive %s env var", s, benchStrategyEnv)
		}
	}

	// Verify noise band calculation on tiny-few-flat / par-w8.
	foundCell := false
	for _, c := range report.Cells {
		if c.Class == "tiny-few-flat" && c.Strategy == "par-w8" && c.Verb == "copy" {
			foundCell = true
			wantBand := (54.0 - 50.0) / 52.0
			if !c.Valid || c.MinMs != 50 || c.MedianMs != 52 || c.MaxMs != 54 || math.Abs(c.NoiseBand-wantBand) > 1e-6 {
				t.Errorf("unexpected cell stats: %+v (want min=50 med=52 max=54 band=%f)", c, wantBand)
			}
		}
	}
	if !foundCell {
		t.Fatal("missing cell summary for tiny-few-flat/par-w8/copy")
	}

	// Verify decisive winner vs within-noise verdict.
	byClass := map[string]benchClassWinner{}
	for _, w := range report.Winners {
		byClass[w.Class] = w
	}
	if w := byClass["tiny-few-flat"]; w.Winner != "par-w8" || w.Verdict != "par-w8" {
		t.Errorf("tiny-few-flat winner = %+v, want par-w8", w)
	}
	if w := byClass["small-few-flat"]; w.Winner != "" || w.Verdict != benchNoWinnerWithinNoise {
		t.Errorf("small-few-flat winner = %+v, want %q", w, benchNoWinnerWithinNoise)
	}

	reportPath := filepath.Join(base, "matrix-report.json")
	if err := report.write(reportPath); err != nil {
		t.Fatal(err)
	}
	validateBenchReport(t, reportPath)
}

func TestStrategyBenchBaselineComparison(t *testing.T) {
	base := t.TempDir()
	prev := &benchReport{
		SchemaVersion: benchReportSchemaVersion,
		Seed:          11,
		Cells: []benchCellSummary{
			{Verb: "copy", Class: "tiny-few-flat", Strategy: "baseline", Repeats: 3, ValidRepeats: 3, Valid: true, MinMs: 98, MedianMs: 100, MaxMs: 103, NoiseBand: 0.05},
			{Verb: "copy", Class: "tiny-few-flat", Strategy: "par-w8", Repeats: 3, ValidRepeats: 3, Valid: true, MinMs: 95, MedianMs: 100, MaxMs: 105, NoiseBand: 0.10},
			{Verb: "copy", Class: "tiny-few-flat", Strategy: "os-copy", Repeats: 3, ValidRepeats: 3, Valid: true, MinMs: 98, MedianMs: 100, MaxMs: 102, NoiseBand: 0.04},
		},
	}
	prevPath := filepath.Join(base, "prev.json")
	if err := prev.write(prevPath); err != nil {
		t.Fatal(err)
	}
	loadedPrev, err := loadBenchReport(prevPath)
	if err != nil {
		t.Fatal(err)
	}

	space, err := newBenchSpace(filepath.Join(base, "src"), filepath.Join(base, "dst"))
	if err != nil {
		t.Fatal(err)
	}
	strats, err := selectBenchStrategies(benchModeMatrix, "baseline,par-w8,os-copy")
	if err != nil {
		t.Fatal(err)
	}

	// baseline: 130 ms vs 100 ms (band 0.05) -> slower (ratio 1.30 > 1.05)
	// par-w8:   105 ms vs 100 ms (band 0.10) -> within-noise (ratio 1.05 <= 1.10)
	// os-copy:   70 ms vs 100 ms (band 0.04) -> faster (ratio 0.70 < 1/1.04)
	fake := benchFake("")
	run := func(ctx context.Context, dir string, env []string, args ...string) (benchChild, error) {
		res, err := fake(ctx, dir, env, args...)
		if err != nil {
			return res, err
		}
		ms := 130
		for _, e := range env {
			if strings.HasPrefix(e, benchStrategyEnv+"=") {
				k, _ := parseBenchStrategyKnobs(strings.TrimPrefix(e, benchStrategyEnv+"="))
				if k != nil && k.Workers == 8 {
					ms = 105
				} else if k != nil && k.CopyMethod == benchCopyOS {
					ms = 70
				}
			}
		}
		res.wall = time.Duration(ms) * time.Millisecond
		return res, nil
	}

	o := benchOptions{
		seed:       11,
		repeat:     3,
		profile:    "smoke",
		mode:       benchModeMatrix,
		cache:      "bypass",
		classes:    []benchClass{{Name: "tiny-few-flat", Size: "tiny", Count: "few", Layout: benchLayoutFlat, Files: 3, MinBytes: 32, MaxBytes: 64}},
		strategies: strats,
		verbs:      []string{"copy"},
	}
	report, code := runStrategyBenchWithBaseline(context.Background(), o, space, run, loadedPrev, prevPath)
	if code != 0 || report.Comparison == nil {
		t.Fatalf("code=%d comparison=%v", code, report.Comparison)
	}
	comp := report.Comparison
	if comp.ComparedCells != 3 || comp.SlowerCells != 1 || comp.FasterCells != 1 {
		t.Fatalf("unexpected comparison counts: %+v", comp)
	}
	statusByStrat := map[string]string{}
	for _, c := range comp.Cells {
		statusByStrat[c.Strategy] = c.Status
	}
	if statusByStrat["baseline"] != benchCompareSlower ||
		statusByStrat["par-w8"] != benchCompareWithinNoise ||
		statusByStrat["os-copy"] != benchCompareFaster {
		t.Fatalf("unexpected cell statuses: %+v", statusByStrat)
	}
	outPath := filepath.Join(base, "cur.json")
	if err := report.write(outPath); err != nil {
		t.Fatal(err)
	}
	validateBenchReport(t, outPath)
}

func TestStrategyBenchSameSeedSameWinner(t *testing.T) {
	strats, err := selectBenchStrategies(benchModeMatrix, "baseline,seq-w1,par-w8")
	if err != nil {
		t.Fatal(err)
	}
	classes := []benchClass{
		{Name: "tiny-few-flat", Size: "tiny", Count: "few", Layout: benchLayoutFlat, Files: 4, MinBytes: 32, MaxBytes: 64},
		{Name: "small-few-deep", Size: "small", Count: "few", Layout: benchLayoutDeep, Files: 4, MinBytes: 128, MaxBytes: 256},
	}

	runOnce := func() *benchReport {
		base := t.TempDir()
		space, err := newBenchSpace(filepath.Join(base, "src"), filepath.Join(base, "dst"))
		if err != nil {
			t.Fatal(err)
		}
		fake := benchFake("")
		execFn := func(ctx context.Context, dir string, env []string, args ...string) (benchChild, error) {
			res, err := fake(ctx, dir, env, args...)
			if err != nil {
				return res, err
			}
			ms := 90
			for _, e := range env {
				if strings.HasPrefix(e, benchStrategyEnv+"=") {
					k, _ := parseBenchStrategyKnobs(strings.TrimPrefix(e, benchStrategyEnv+"="))
					switch {
					case k != nil && k.Workers == 8:
						ms = 40
					case k != nil && k.Workers == 1:
						ms = 140
					}
				}
			}
			res.wall = time.Duration(ms) * time.Millisecond
			return res, nil
		}
		o := benchOptions{
			seed:       42,
			repeat:     3,
			profile:    "smoke",
			mode:       benchModeMatrix,
			cache:      "bypass",
			classes:    classes,
			strategies: strats,
			verbs:      []string{"copy", "hash"},
		}
		rep, code := runStrategyBench(context.Background(), o, space, execFn)
		if code != 0 {
			t.Fatalf("bench run failed with code %d: %s", code, rep.Error)
		}
		return rep
	}

	r1 := runOnce()
	r2 := runOnce()

	if len(r1.Classes) != len(r2.Classes) || len(r1.Winners) != len(r2.Winners) || len(r1.Winners) == 0 {
		t.Fatalf("run shapes differ: classes %d/%d winners %d/%d", len(r1.Classes), len(r2.Classes), len(r1.Winners), len(r2.Winners))
	}
	for i := range r1.Classes {
		if r1.Classes[i].TreeSHA256 != r2.Classes[i].TreeSHA256 {
			t.Errorf("class %s digest mismatch across runs", r1.Classes[i].Name)
		}
	}
	for i := range r1.Winners {
		w1, w2 := r1.Winners[i], r2.Winners[i]
		if w1.Class != w2.Class || w1.Verb != w2.Verb || w1.Winner != w2.Winner || w1.Verdict != w2.Verdict {
			t.Errorf("winner mismatch at %d: %+v vs %+v", i, w1, w2)
		}
		if w1.Winner != "par-w8" {
			t.Errorf("expected par-w8 winner for %s/%s, got %+v", w1.Class, w1.Verb, w1)
		}
	}
}

func TestStrategyBenchKnobsNotInUserCatalog(t *testing.T) {
	forbidden := []string{
		"strategy-bench",
		benchStrategyEnv,
		"batchSmallFiles",
		"perSizeClass",
		"copyMethod",
		"cacheMode",
		"bufferBytes",
		"--strategies",
	}
	for _, path := range []string{filepath.Join("..", "..", "docs", "cli-commands.json"), "command_catalog_gen.go"} {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		text := string(data)
		for _, tok := range forbidden {
			if strings.Contains(text, tok) {
				t.Errorf("bench-only token %q leaked into %s", tok, path)
			}
		}
	}
}

// validateBenchReport checks the subset of JSON Schema the checked-in file uses.
func validateBenchReport(t *testing.T, path string) {
	t.Helper()
	var schema, doc map[string]any
	for file, out := range map[string]*map[string]any{"strategy_bench_report.schema.json": &schema, path: &doc} {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(data, out); err != nil {
			t.Fatal(file, err)
		}
	}
	var check func(at string, s map[string]any, v any)
	check = func(at string, s map[string]any, v any) {
		if ref, ok := s["$ref"].(string); ok {
			s = schema["$defs"].(map[string]any)[strings.TrimPrefix(ref, "#/$defs/")].(map[string]any)
		}
		if enum, ok := s["enum"].([]any); ok {
			found := false
			for _, e := range enum {
				found = found || e == v
			}
			if !found {
				t.Errorf("%s: %v is not one of %v", at, v, enum)
			}
		}
		if kind, ok := s["type"]; ok {
			got := "null"
			switch x := v.(type) {
			case map[string]any:
				got = "object"
			case []any:
				got = "array"
			case string:
				got = "string"
			case bool:
				got = "boolean"
			case float64:
				got = "number"
				if x == float64(int64(x)) && kind == "integer" {
					got = "integer"
				}
			}
			if !strings.Contains(fmt.Sprint(kind), got) {
				t.Errorf("%s: %s, schema says %v", at, got, kind)
				return
			}
		}
		if obj, ok := v.(map[string]any); ok {
			props, _ := s["properties"].(map[string]any)
			if req, ok := s["required"].([]any); ok {
				for _, r := range req {
					if _, ok := obj[r.(string)]; !ok {
						t.Errorf("%s: %s is missing", at, r)
					}
				}
			}
			for name, child := range obj {
				p, ok := props[name].(map[string]any)
				if !ok {
					t.Errorf("%s: %s is not in the schema", at, name)
					continue
				}
				check(at+"."+name, p, child)
			}
		}
		if list, ok := v.([]any); ok {
			for i, item := range list {
				check(fmt.Sprintf("%s[%d]", at, i), s["items"].(map[string]any), item)
			}
		}
	}
	check("report", schema, doc)
}

func TestOSCopyProgressCallbackReportsDeltasAndCancels(t *testing.T) {
	var reported []int64
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	st := &osCopyProgressState{
		ctx: ctx,
		onBytes: func(n int64) {
			reported = append(reported, n)
		},
	}
	id := osCopyProgressNextID.Add(1)
	osCopyProgressStates.Store(id, st)
	defer osCopyProgressStates.Delete(id)

	if rc := osCopyProgressCallback(100, 0, 100, 0, 1, 1, 0, 0, id); rc != copyProgressContinue {
		t.Fatalf("expected continue on stream switch, got %d", rc)
	}
	if rc := osCopyProgressCallback(100, 40, 100, 40, 1, 0, 0, 0, id); rc != copyProgressContinue {
		t.Fatalf("expected continue on first chunk, got %d", rc)
	}
	// Duplicate totalBytesTransferred must not double-count.
	if rc := osCopyProgressCallback(100, 40, 100, 40, 1, 0, 0, 0, id); rc != copyProgressContinue {
		t.Fatalf("expected continue on duplicate progress, got %d", rc)
	}
	if rc := osCopyProgressCallback(100, 100, 100, 100, 1, 0, 0, 0, id); rc != copyProgressContinue {
		t.Fatalf("expected continue on final chunk, got %d", rc)
	}
	if len(reported) != 2 || reported[0] != 40 || reported[1] != 60 {
		t.Fatalf("unexpected deltas: %v", reported)
	}
	if got := st.lastTransferred.Load(); got != 100 {
		t.Fatalf("lastTransferred=%d, want 100", got)
	}

	// Cancel via context returns PROGRESS_CANCEL.
	cancel()
	if rc := osCopyProgressCallback(100, 100, 100, 100, 1, 0, 0, 0, id); rc != copyProgressCancel {
		t.Fatalf("expected cancel after ctx.Done, got %d", rc)
	}

	// Cancel via cancelFlag returns PROGRESS_CANCEL.
	st2 := &osCopyProgressState{ctx: context.Background()}
	st2.cancelFlag.Store(1)
	id2 := osCopyProgressNextID.Add(1)
	osCopyProgressStates.Store(id2, st2)
	defer osCopyProgressStates.Delete(id2)
	if rc := osCopyProgressCallback(100, 10, 100, 10, 1, 0, 0, 0, id2); rc != copyProgressCancel {
		t.Fatalf("expected cancel when cancelFlag is set, got %d", rc)
	}
}

func TestCopyFileViaOSReportsProgressAndCleansUp(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("windows only")
	}
	dir := t.TempDir()
	src := filepath.Join(dir, "src.bin")
	dst := filepath.Join(dir, "dst.bin")
	data := bytes.Repeat([]byte("A"), 2<<20) // 2 MiB
	if err := os.WriteFile(src, data, 0o644); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(src)
	if err != nil {
		t.Fatal(err)
	}

	var total int64
	var calls int
	err = copyFileViaOS(context.Background(), src, info, dst, fileCopyOptions{
		NoProgress: 5 * time.Second,
		OnBytes: func(n int64) {
			total += n
			calls++
		},
	}, "")
	if err != nil {
		t.Fatalf("copyFileViaOS failed: %v", err)
	}
	if total != int64(len(data)) {
		t.Fatalf("OnBytes total=%d, want %d (calls=%d)", total, len(data), calls)
	}
	if calls < 1 {
		t.Fatalf("expected at least 1 OnBytes call, got %d", calls)
	}
	if _, err := os.Stat(dst + partialSuffix); !os.IsNotExist(err) {
		t.Fatalf("partial file left behind: %v", err)
	}
	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, data) {
		t.Fatalf("copied data mismatch")
	}
}
