//go:build windows

package supervise

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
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
	externalDir := t.TempDir()
	external := filepath.Join(externalDir, "mine.log")
	externalInput := filepath.Join(externalDir, "keep.input.json")
	externalStop := filepath.Join(externalDir, "keep.stop")
	siblingDir := filepath.Join(filepath.Dir(dir), filepath.Base(dir)+"-sibling")
	if err := os.MkdirAll(siblingDir, 0o700); err != nil {
		t.Fatal(err)
	}
	siblingInput := filepath.Join(siblingDir, "1.input.json")
	escapedInput := filepath.Join(dir, "..", filepath.Base(siblingDir), "escaped.input.json")

	finished := func(age time.Duration) func(*Record) {
		return func(r *Record) { r.Status, r.FinishedAt = StatusPassed, now.Add(-age) }
	}
	old := record(t, dir, Config{Program: "x"}, func(r *Record) {
		finished(15 * 24 * time.Hour)(r)
		r.Config.ErrLogPath = runFile(dir, r.ID, ".err.log")
		r.Config.StopFilePath = runFile(dir, r.ID, ".child.stop")
		r.MCP = &MCPMeta{
			Tool: "copy_batch",
			InputFiles: []string{
				runFile(dir, r.ID, ".input.map.json"),
				externalInput,
				siblingInput,
				escapedInput,
			},
		}
	})
	oldCustomInDir := record(t, dir, Config{Program: "x"}, func(r *Record) {
		finished(15 * 24 * time.Hour)(r)
		r.Config.ErrLogPath = runFile(dir, r.ID, ".custom.err")
		r.Config.StopFilePath = runFile(dir, r.ID, ".custom.stop")
	})
	oldExternal := record(t, dir, Config{Program: "x", LogPath: external, StopFilePath: externalStop}, finished(15*24*time.Hour))
	young := record(t, dir, Config{Program: "x"}, func(r *Record) {
		finished(13 * 24 * time.Hour)(r)
		r.Config.ErrLogPath = runFile(dir, r.ID, ".err.log")
		r.Config.StopFilePath = runFile(dir, r.ID, ".child.stop")
		r.MCP = &MCPMeta{Tool: "copy", InputFiles: []string{runFile(dir, r.ID, ".input.json")}}
	})
	running := record(t, dir, Config{Program: "x"}, func(r *Record) {
		alive(r)
		r.CreatedAt = now.Add(-30 * 24 * time.Hour)
		r.Config.ErrLogPath = runFile(dir, r.ID, ".err.log")
		r.Config.StopFilePath = runFile(dir, r.ID, ".child.stop")
		r.MCP = &MCPMeta{Tool: "copy", InputFiles: []string{runFile(dir, r.ID, ".input.json")}}
	})
	allFiles := []string{
		old.Config.LogPath, old.Config.ErrLogPath, runFile(dir, old.ID, ".stop"), old.Config.StopFilePath,
		runFile(dir, old.ID, ".input.map.json"),
		oldCustomInDir.Config.LogPath, oldCustomInDir.Config.ErrLogPath, oldCustomInDir.Config.StopFilePath,
		external, externalInput, externalStop, siblingInput, escapedInput,
		young.Config.LogPath, young.Config.ErrLogPath, young.Config.StopFilePath, runFile(dir, young.ID, ".input.json"),
		running.Config.LogPath, running.Config.ErrLogPath, running.Config.StopFilePath, runFile(dir, running.ID, ".input.json"),
	}
	for _, path := range allFiles {
		if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	if err := PruneExpired(dir, Retention, now); err != nil {
		t.Fatal(err)
	}
	for _, gone := range []string{
		runFile(dir, old.ID, ".json"), old.Config.LogPath, old.Config.ErrLogPath,
		runFile(dir, old.ID, ".stop"), old.Config.StopFilePath, runFile(dir, old.ID, ".input.map.json"),
		runFile(dir, oldCustomInDir.ID, ".json"), oldCustomInDir.Config.ErrLogPath, oldCustomInDir.Config.StopFilePath,
		runFile(dir, oldExternal.ID, ".json"),
	} {
		if exists(gone) {
			t.Errorf("kept: %s", gone)
		}
	}
	for _, kept := range []string{
		external, externalInput, externalStop, siblingInput, escapedInput,
		runFile(dir, young.ID, ".json"), young.Config.LogPath, young.Config.ErrLogPath, young.Config.StopFilePath, runFile(dir, young.ID, ".input.json"),
		runFile(dir, running.ID, ".json"), running.Config.LogPath, running.Config.ErrLogPath, running.Config.StopFilePath, runFile(dir, running.ID, ".input.json"),
	} {
		if !exists(kept) {
			t.Errorf("removed: %s", kept)
		}
	}
}

func TestLegacyRecordBackwardCompatibility(t *testing.T) {
	dir := testStore(t)
	created := time.Now().UTC().Add(-time.Minute).Round(time.Second)
	finished := created.Add(5 * time.Second)
	legacy := `{
  "id": 1,
  "status": "passed",
  "config": {
    "Program": "cmd.exe",
    "Args": ["/c", "echo", "hi"],
    "Dir": "C:\\",
    "LogPath": "C:\\runs\\1.log",
    "Timeout": 0,
    "SilenceTimeout": 0,
    "MaxLogBytes": 0,
    "TailLines": 0,
    "MaxErrorLines": 0,
    "ErrorPatterns": null
  },
  "externalLog": false,
  "supervisorPid": 123,
  "supervisorCreatedAt": 456,
  "createdAt": "` + created.Format(time.RFC3339) + `",
  "finishedAt": "` + finished.Format(time.RFC3339) + `"
}`
	if err := os.WriteFile(runFile(dir, 1, ".json"), []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	rec, err := LoadRun(1)
	if err != nil {
		t.Fatalf("LoadRun legacy: %v", err)
	}
	if rec.ID != 1 || rec.Status != StatusPassed || rec.MCP != nil || rec.Config.StopFilePath != "" || rec.Config.StopGrace != 0 || rec.Config.ErrLogPath != "" {
		t.Fatalf("legacy rec = %+v", rec)
	}
	recs, err := ListRuns()
	if err != nil || len(recs) != 1 || recs[0].ID != 1 {
		t.Fatalf("ListRuns legacy = %+v, %v", recs, err)
	}
	data, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	s := string(data)
	for _, omitted := range []string{`"mcp"`, `"ErrLogPath"`, `"StopFilePath"`, `"StopGrace"`} {
		if strings.Contains(s, omitted) {
			t.Errorf("marshaled legacy record unexpectedly contains %s: %s", omitted, s)
		}
	}
}

func TestStartDetachedMCPAndGracefulCancel(t *testing.T) {
	dir := testStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Setup error cleans up run-owned input files and writes no record.
	var failedInput string
	boom := errors.New("setup failed")
	if _, err := StartDetachedMCP(MCPMeta{Tool: "copy_batch"}, func(id int, runsDir string) (Config, []string, error) {
		failedInput = filepath.Join(runsDir, fmt.Sprintf("%d.input.json", id))
		if err := os.WriteFile(failedInput, []byte("[]"), 0o600); err != nil {
			t.Fatal(err)
		}
		return Config{Program: os.Args[0]}, []string{failedInput}, boom
	}); !errors.Is(err, boom) {
		t.Fatalf("setup err = %v, want %v", err, boom)
	}
	if exists(failedInput) {
		t.Errorf("failed setup input file left behind: %s", failedInput)
	}
	if ids, err := runIDs(dir); err != nil || len(ids) != 0 {
		t.Fatalf("unexpected records after failed setup: %v, %v", ids, err)
	}

	t.Setenv(helperEnv, "graceful")
	var allocatedID int
	var inputPath string
	started, err := StartDetachedMCP(MCPMeta{Tool: "copy_batch"}, func(id int, runsDir string) (Config, []string, error) {
		allocatedID = id
		inputPath = filepath.Join(runsDir, fmt.Sprintf("%d.input.map.json", id))
		if err := os.WriteFile(inputPath, []byte(`[{"src":"a","dst":"b"}]`), 0o600); err != nil {
			return Config{}, nil, err
		}
		stopPath := filepath.Join(runsDir, fmt.Sprintf("%d.child.stop", id))
		return Config{
			Program:   os.Args[0],
			Args:      []string{stopPath},
			StopGrace: 3 * time.Second,
		}, []string{inputPath}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if started.ID != allocatedID || started.ExternalLog {
		t.Fatalf("started = %+v", started)
	}
	if !samePath(started.Config.LogPath, runFile(dir, started.ID, ".log")) ||
		!samePath(started.Config.ErrLogPath, runFile(dir, started.ID, ".err.log")) ||
		!samePath(started.Config.StopFilePath, runFile(dir, started.ID, ".child.stop")) {
		t.Fatalf("paths = log:%q err:%q stop:%q", started.Config.LogPath, started.Config.ErrLogPath, started.Config.StopFilePath)
	}
	if started.MCP == nil || started.MCP.Tool != "copy_batch" || len(started.MCP.InputFiles) != 1 || !samePath(started.MCP.InputFiles[0], inputPath) || started.MCP.Command == "" {
		t.Fatalf("mcp meta = %+v", started.MCP)
	}

	for {
		if data, _ := os.ReadFile(started.Config.ErrLogPath); len(data) > 0 {
			break
		}
		if ctx.Err() != nil {
			t.Fatal("graceful helper did not write ready signal to stderr")
		}
		time.Sleep(20 * time.Millisecond)
	}
	rec, err := CancelRun(ctx, started.ID)
	if err != nil {
		t.Fatal(err)
	}
	// ExitCode 16 (not TerminateJobObject's 1) and finishing well before StopGrace prove graceful stop-file exit.
	// A detached CREATE_NO_WINDOW supervisor can leave Windows's transient conhost.exe in the job at teardown, so
	// KilledCount is not required to be 0 here (TestRunGracefulStopFile checks KilledCount == 0 directly).
	if rec.Status != StatusCancelled || rec.Result == nil || rec.Result.ExitCode != 16 || rec.Result.DurationMs >= 2500 {
		t.Fatalf("cancelled = %+v (result=%+v)", rec, rec.Result)
	}
	stdoutData, err := os.ReadFile(rec.Config.LogPath)
	if err != nil {
		t.Fatal(err)
	}
	var payload map[string]bool
	if err := json.Unmarshal(stdoutData, &payload); err != nil || !payload["ok"] {
		t.Fatalf("stdout log not pure JSON: %q (err=%v)", string(stdoutData), err)
	}
	stderrData, err := os.ReadFile(rec.Config.ErrLogPath)
	if err != nil || !strings.Contains(string(stderrData), "stderr-note") {
		t.Fatalf("stderr log = %q, err=%v", string(stderrData), err)
	}
	if exists(runFile(dir, started.ID, ".stop")) {
		t.Error(".stop file left behind")
	}
	if !exists(started.Config.StopFilePath) {
		t.Error(".child.stop file was not written")
	}
}

func TestStartDetachedMCPStdinAndCleanup(t *testing.T) {
	dir := testStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Detached StdinData is staged into <id>.stdin, tracked in MCP.InputFiles, piped with EOF, and deleted on completion.
	want := bytes.Repeat([]byte("detached-stdin-line\n"), 20000) // ~400 KiB > pipe buffer
	env, _, err := MergeEnv(nil, map[string]string{helperEnv: "stdin-echo"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var stdinPath string
	started, err := StartDetachedMCP(MCPMeta{Tool: "run_program"}, func(id int, runsDir string) (Config, []string, error) {
		stdinPath = runFile(dir, id, ".stdin")
		return Config{
			Program:   os.Args[0],
			Env:       env,
			StdinData: want,
		}, nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !samePath(started.Config.StdinPath, stdinPath) {
		t.Fatalf("StdinPath = %q, want %q", started.Config.StdinPath, stdinPath)
	}
	foundTracked := false
	for _, p := range started.MCP.InputFiles {
		if samePath(p, stdinPath) {
			foundTracked = true
		}
	}
	if !foundTracked {
		t.Fatalf("staged .stdin not recorded in MCP.InputFiles: %+v", started.MCP.InputFiles)
	}
	rawJSON, err := os.ReadFile(runFile(dir, started.ID, ".json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawJSON), "detached-stdin-line") || strings.Contains(string(rawJSON), `"StdinData"`) {
		t.Fatalf("record JSON leaked StdinData: %s", string(rawJSON))
	}

	rec, err := WaitRun(ctx, started.ID)
	if err != nil || rec.Status != StatusPassed || rec.Result == nil || rec.Result.ExitCode != 0 {
		t.Fatalf("detached stdin run = %+v, err = %v", rec, err)
	}
	got, err := os.ReadFile(rec.Config.LogPath)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("detached stdin output mismatch: got %d, want %d, err=%v", len(got), len(want), err)
	}
	if exists(stdinPath) {
		t.Fatalf("staged stdin file was not cleaned up on completion: %s", stdinPath)
	}

	// External StdinPath is never deleted on completion.
	extDir := t.TempDir()
	extStdin := filepath.Join(extDir, "keep.stdin")
	extWant := []byte("external-stdin-kept\n")
	if err := os.WriteFile(extStdin, extWant, 0o600); err != nil {
		t.Fatal(err)
	}
	extStarted, err := StartDetachedMCP(MCPMeta{Tool: "run_program"}, func(id int, runsDir string) (Config, []string, error) {
		return Config{
			Program:   os.Args[0],
			Env:       env,
			StdinPath: extStdin,
		}, nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	extRec, err := WaitRun(ctx, extStarted.ID)
	if err != nil || extRec.Status != StatusPassed {
		t.Fatalf("external stdin run = %+v, err = %v", extRec, err)
	}
	if !exists(extStdin) {
		t.Fatalf("external stdin file was deleted: %s", extStdin)
	}

	// PruneExpired removes stale in-store <id>.stdin files left behind by crashed runs.
	now := time.Now().UTC()
	stale := record(t, dir, Config{Program: "x"}, func(r *Record) {
		r.Status, r.FinishedAt = StatusPassed, now.Add(-15*24*time.Hour)
		r.Config.StdinPath = runFile(dir, r.ID, ".stdin")
	})
	if err := os.WriteFile(stale.Config.StdinPath, []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := PruneExpired(dir, Retention, now); err != nil {
		t.Fatal(err)
	}
	if exists(stale.Config.StdinPath) {
		t.Fatalf("PruneExpired kept stale stdin file: %s", stale.Config.StdinPath)
	}
}

func TestStartDetachedMCPSecretSafeEnvHandoff(t *testing.T) {
	dir := testStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	const secretName = "FILEDO_TEST_SUPERVISE_SECRET"
	const secretVal = "s3cr3t-tok3n-value-98765"
	const overrideName = "FILEDO_TEST_SUPERVISE_OVERRIDE"
	const overrideVal = "plain-override-123"
	t.Setenv(secretName, secretVal)

	// Error cases on MergeEnv.
	if _, _, err := MergeEnv(nil, nil, []string{"FILEDO_DEFINITELY_MISSING_SECRET_XYZ"}); !errors.Is(err, ErrMissingSecretEnv) {
		t.Fatalf("missing secret err = %v", err)
	}
	if _, _, err := MergeEnv(nil, map[string]string{"BAD=KEY": "v"}, nil); !errors.Is(err, ErrInvalidEnvName) {
		t.Fatalf("invalid key err = %v", err)
	}
	if _, _, err := MergeEnv(nil, map[string]string{secretName: "x"}, []string{strings.ToLower(secretName)}); !errors.Is(err, ErrInvalidEnvName) {
		t.Fatalf("collision err = %v", err)
	}

	env, secretVals, err := MergeEnv(nil, map[string]string{
		helperEnv:    "env-dump",
		overrideName: overrideVal,
	}, []string{secretName})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(secretVals, []string{secretVal}) {
		t.Fatalf("secretVals = %q", secretVals)
	}

	started, err := StartDetachedMCP(MCPMeta{Tool: "run_program"}, func(id int, runsDir string) (Config, []string, error) {
		return Config{
			Program: os.Args[0],
			Args:    []string{overrideName, secretName},
			Env:     env,
		}, nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// Verify record JSON written at start has zero secret value, zero override value, and zero Env field.
	initialJSON, err := os.ReadFile(runFile(dir, started.ID, ".json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{secretVal, overrideVal, `"Env"`} {
		if strings.Contains(string(initialJSON), forbidden) {
			t.Fatalf("initial record JSON leaked %q: %s", forbidden, string(initialJSON))
		}
	}

	rec, err := WaitRun(ctx, started.ID)
	if err != nil || rec.Status != StatusPassed {
		t.Fatalf("env run = %+v, err = %v", rec, err)
	}

	// Verify child received both override and secret via process environment inheritance.
	out, err := os.ReadFile(rec.Config.LogPath)
	if err != nil {
		t.Fatal(err)
	}
	gotOut := strings.ReplaceAll(string(out), "\r\n", "\n")
	if !strings.Contains(gotOut, overrideName+"="+overrideVal+"\n") || !strings.Contains(gotOut, secretName+"="+secretVal+"\n") {
		t.Fatalf("child env output missing expected values: %q", gotOut)
	}

	// Verify finished record's config/mcp sections still persist zero secret value and zero Env field.
	// (result.tail intentionally reflects stdout, which env-dump printed here.)
	rawJSON, err := os.ReadFile(runFile(dir, started.ID, ".json"))
	if err != nil {
		t.Fatal(err)
	}
	var parsed map[string]json.RawMessage
	if err := json.Unmarshal(rawJSON, &parsed); err != nil {
		t.Fatal(err)
	}
	for _, section := range []string{"config", "mcp"} {
		text := string(parsed[section])
		for _, forbidden := range []string{secretVal, overrideVal, `"Env"`} {
			if strings.Contains(text, forbidden) {
				t.Fatalf("record JSON %s leaked %q: %s", section, forbidden, text)
			}
		}
	}
	if rec.Config.Env != nil {
		t.Fatalf("loaded record retained Config.Env: %+v", rec.Config.Env)
	}
}

func TestDetachedStopAndTimeoutZeroLingeringGrandchildren(t *testing.T) {
	testStore(t)

	t.Run("stop", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		env, _, err := MergeEnv(nil, map[string]string{helperEnv: "hang"}, nil)
		if err != nil {
			t.Fatal(err)
		}
		started, err := StartDetachedMCP(MCPMeta{Tool: "run_program"}, func(id int, runsDir string) (Config, []string, error) {
			return Config{Program: os.Args[0], Env: env, StopGrace: 100 * time.Millisecond}, nil, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		for {
			chunk, err := ReadOutputChunk(started.ID, "stdout", 0, 1024)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(chunk.Chunk, "grandchild ") {
				break
			}
			if ctx.Err() != nil {
				t.Fatal("grandchild line never appeared")
			}
			time.Sleep(20 * time.Millisecond)
		}
		rec, err := CancelRun(ctx, started.ID)
		if err != nil || rec.Status != StatusCancelled || rec.Result == nil || !rec.Result.KilledDescendants {
			t.Fatalf("cancelled = %+v, err = %v", rec, err)
		}
		assertGone(t, rec.Result.Tail)
	})

	t.Run("timeout", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		env, _, err := MergeEnv(nil, map[string]string{helperEnv: "hang"}, nil)
		if err != nil {
			t.Fatal(err)
		}
		started, err := StartDetachedMCP(MCPMeta{Tool: "run_program"}, func(id int, runsDir string) (Config, []string, error) {
			return Config{Program: os.Args[0], Env: env, Timeout: 500 * time.Millisecond}, nil, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		rec, err := WaitRun(ctx, started.ID)
		if err != nil || rec.Status != StatusTimedOut || rec.Result == nil || !rec.Result.KilledDescendants {
			t.Fatalf("timed out = %+v, err = %v", rec, err)
		}
		assertGone(t, rec.Result.Tail)
	})
}
