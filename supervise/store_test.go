//go:build windows

package supervise

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"filedo/statedir"
)

func testStore(t *testing.T) string {
	t.Helper()
	t.Setenv(statedir.EnvOverride, t.TempDir())
	dir, err := RunsDir()
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

// record writes a run as a supervisor would leave it.
func record(t *testing.T, dir string, cfg Config, change func(*Record)) Record {
	t.Helper()
	var rec Record
	err := withLock(dir, func() (err error) {
		if rec, err = newRecord(dir, cfg); err != nil {
			return err
		}
		change(&rec)
		return writeRecord(dir, rec)
	})
	if err != nil {
		t.Fatal(err)
	}
	return rec
}

func alive(rec *Record) {
	rec.SupervisorPID = os.Getpid()
	rec.SupervisorCreatedAt, _ = creationTime(os.Getpid())
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func TestRunNumbersAreUniqueAndMonotonic(t *testing.T) {
	dir := testStore(t)
	const n = 24
	got := make([]int, n)
	var wg sync.WaitGroup
	for i := range got {
		wg.Go(func() {
			if err := withLock(dir, func() (err error) {
				got[i], err = nextID(dir)
				return err
			}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	slices.Sort(got)
	for i, id := range got {
		if id != i+1 {
			t.Fatalf("numbers = %v", got)
		}
	}
	// A lost counter does not reuse a number that has a record.
	rec := record(t, dir, Config{Program: "x"}, alive)
	if err := os.Remove(filepath.Join(dir, seqName)); err != nil {
		t.Fatal(err)
	}
	if next := record(t, dir, Config{Program: "x"}, alive); rec.ID != n+1 || next.ID != n+2 {
		t.Fatalf("ids = %d, %d", rec.ID, next.ID)
	}
}

func TestDeadSupervisorEndsTheRun(t *testing.T) {
	dir := testStore(t)
	reused := record(t, dir, Config{Program: "x"}, func(r *Record) { alive(r); r.SupervisorCreatedAt++ })
	never := record(t, dir, Config{Program: "x"}, func(r *Record) { r.CreatedAt = time.Now().Add(-time.Hour) })
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	for _, id := range []int{reused.ID, never.ID} {
		rec, err := WaitRun(ctx, id)
		if err != nil || rec.Status != StatusFailed || rec.Error == "" || rec.FinishedAt.IsZero() {
			t.Fatalf("run %d = %+v, %v", id, rec, err)
		}
	}
	live := record(t, dir, Config{Program: "x"}, alive)
	recs, err := ListRuns()
	if err != nil || len(recs) != 3 || recs[2].ID != live.ID || recs[2].Status != StatusRunning {
		t.Fatalf("list = %+v, %v", recs, err)
	}
	if _, err := LoadRun(99); !errors.Is(err, ErrUnknownRun) {
		t.Fatalf("err = %v", err)
	}
}

func TestDetachedRunWaitCancelList(t *testing.T) {
	dir := testStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()

	t.Setenv(helperEnv, "fail")
	failed, err := StartDetached(Config{Program: os.Args[0]})
	if err != nil {
		t.Fatal(err)
	}
	rec, err := WaitRun(ctx, failed.ID)
	if err != nil || rec.Status != StatusFailed || rec.Result == nil || rec.Result.ExitCode != 3 {
		t.Fatalf("waited = %+v, %v", rec, err)
	}
	if !exists(rec.Config.LogPath) || rec.ExternalLog {
		t.Fatalf("log = %q", rec.Config.LogPath)
	}

	t.Setenv(helperEnv, "hang")
	hung, err := StartDetached(Config{Program: os.Args[0]})
	if err != nil {
		t.Fatal(err)
	}
	// Cancel once the tree is up: the program has said which grandchild it started.
	for {
		if data, _ := os.ReadFile(hung.Config.LogPath); len(data) > 0 {
			break
		}
		if ctx.Err() != nil {
			t.Fatal("the run printed nothing")
		}
		time.Sleep(20 * time.Millisecond)
	}
	rec, err = CancelRun(ctx, hung.ID)
	if err != nil || rec.Status != StatusCancelled || rec.Result == nil || !rec.Result.KilledDescendants {
		t.Fatalf("cancelled = %+v, %v", rec, err)
	}
	assertGone(t, rec.Result.Tail)
	if exists(runFile(dir, hung.ID, ".stop")) {
		t.Error("stop file left behind")
	}
	recs, err := ListRuns()
	if err != nil || len(recs) != 2 || recs[0].ID != 1 || recs[1].ID != 2 {
		t.Fatalf("list = %+v, %v", recs, err)
	}
}

func TestPruneExpired(t *testing.T) {
	dir := testStore(t)
	now := time.Now().UTC()
	external := filepath.Join(t.TempDir(), "mine.log")
	finished := func(age time.Duration) func(*Record) {
		return func(r *Record) { r.Status, r.FinishedAt = StatusPassed, now.Add(-age) }
	}
	old := record(t, dir, Config{Program: "x"}, finished(15*24*time.Hour))
	oldExternal := record(t, dir, Config{Program: "x", LogPath: external}, finished(15*24*time.Hour))
	young := record(t, dir, Config{Program: "x"}, finished(13*24*time.Hour))
	running := record(t, dir, Config{Program: "x"}, func(r *Record) { alive(r); r.CreatedAt = now.Add(-30 * 24 * time.Hour) })
	for _, path := range []string{old.Config.LogPath, runFile(dir, old.ID, ".stop"), external, young.Config.LogPath, running.Config.LogPath} {
		if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	if err := PruneExpired(dir, Retention, now); err != nil {
		t.Fatal(err)
	}
	for _, gone := range []string{
		runFile(dir, old.ID, ".json"), old.Config.LogPath, runFile(dir, old.ID, ".stop"), runFile(dir, oldExternal.ID, ".json"),
	} {
		if exists(gone) {
			t.Errorf("kept: %s", gone)
		}
	}
	for _, kept := range []string{
		external, runFile(dir, young.ID, ".json"), young.Config.LogPath,
		runFile(dir, running.ID, ".json"), running.Config.LogPath,
	} {
		if !exists(kept) {
			t.Errorf("removed: %s", kept)
		}
	}
}
