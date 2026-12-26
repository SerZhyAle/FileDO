package coordlock

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

const (
	helperLock = "COORDLOCK_HELPER_LOCK"
	rounds     = 5
)

// TestMain doubles as the separate taker process of TestSeparateProcesses.
func TestMain(m *testing.M) {
	if path := os.Getenv(helperLock); path != "" {
		if err := take(path, os.Getpid()); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// take runs rounds of acquire, a section no one else may be in, release.
func take(path string, pid int) error {
	inside := path + ".inside"
	for range rounds {
		rec, err := Acquire(context.Background(), path, Options{OwnerPID: pid, Wait: 30 * time.Second})
		if err != nil {
			return fmt.Errorf("acquire: %w", err)
		}
		f, err := os.OpenFile(inside, os.O_CREATE|os.O_EXCL, 0o644)
		if err != nil {
			return fmt.Errorf("two holders at a time: %w", err)
		}
		f.Close()
		time.Sleep(2 * time.Millisecond)
		if err := os.Remove(inside); err != nil {
			return err
		}
		if _, err := Release(path, Proof{Token: rec.Token}); err != nil {
			return fmt.Errorf("release: %w", err)
		}
	}
	return nil
}

func lockPath(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "job.lock")
}

// onlyFiles fails when the folder of path holds anything else than the names.
func onlyFiles(t *testing.T, path string, names ...string) {
	t.Helper()
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range entries {
		got = append(got, e.Name())
	}
	if strings.Join(got, "|") != strings.Join(names, "|") {
		t.Fatalf("folder holds %v, want %v", got, names)
	}
}

func acquireSelf(path string) (*Record, error) {
	return Acquire(context.Background(), path, Options{OwnerPID: os.Getpid(), Reason: "test"})
}

// plant writes a lock record of this process, changed by edit.
func plant(t *testing.T, path string, edit func(*Record)) []byte {
	t.Helper()
	rec, err := newRecord(Options{OwnerPID: os.Getpid()})
	if err != nil {
		t.Fatal(err)
	}
	rec.AcquiredAt = time.Now().UTC()
	edit(rec)
	data, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return data
}

func unchanged(t *testing.T, path string, want []byte) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("file changed: %q (%v), want %q", got, err, want)
	}
}

func TestManyGoroutines(t *testing.T) {
	path := lockPath(t)
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := take(path, os.Getpid()); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	onlyFiles(t, path)
}

func TestSeparateProcesses(t *testing.T) {
	path := lockPath(t)
	var cmds []*exec.Cmd
	var outputs []*bytes.Buffer
	for range 4 {
		cmd := exec.Command(os.Args[0])
		cmd.Env = append(os.Environ(), helperLock+"="+path)
		out := &bytes.Buffer{}
		cmd.Stderr = out
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		cmds, outputs = append(cmds, cmd), append(outputs, out)
	}
	for i, cmd := range cmds {
		if err := cmd.Wait(); err != nil {
			t.Errorf("taker %d: %v: %s", i, err, outputs[i])
		}
	}
	onlyFiles(t, path)
}

// compete starts many takers without waiting over the planted lock: one wins and
// its record names the former one.
func compete(t *testing.T, edit func(*Record)) {
	t.Helper()
	for range 10 {
		path := lockPath(t)
		plant(t, path, func(r *Record) { r.Token = "former"; r.RecoveredFrom = &Record{Token: "older"}; edit(r) })
		var wins atomic.Int32
		var wg sync.WaitGroup
		for range 8 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				rec, err := acquireSelf(path)
				switch {
				case err == nil:
					wins.Add(1)
					if rec.RecoveredFrom == nil || rec.RecoveredFrom.Token != "former" || rec.RecoveredFrom.RecoveredFrom != nil {
						t.Errorf("recoveredFrom = %+v", rec.RecoveredFrom)
					}
				case !errors.Is(err, ErrHeld):
					t.Error(err)
				}
			}()
		}
		wg.Wait()
		if wins.Load() != 1 {
			t.Fatalf("%d holders", wins.Load())
		}
		info, err := Status(path)
		if err != nil || info.Record == nil || info.Record.RecoveredFrom == nil || info.Record.RecoveredFrom.Token != "former" {
			t.Fatalf("stored record %+v (%v)", info.Record, err)
		}
		onlyFiles(t, path, "job.lock")
	}
}

func TestGoneOwnerReclaimedOnce(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pid := cmd.Process.Pid
	created, gone, err := queryProcess(pid)
	if err != nil || gone {
		t.Skipf("the child ended before it could be read: %v", err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	compete(t, func(r *Record) { r.PID, r.Created = pid, created })
}

func TestRecycledProcessNumberReclaimed(t *testing.T) {
	compete(t, func(r *Record) { r.Created-- })
}

func TestNeverReclaimed(t *testing.T) {
	old := time.Now().Add(-1000 * time.Hour)
	for name, c := range map[string]struct {
		edit  func(*Record)
		query func(int) (int64, bool, error)
		owner OwnerState
	}{
		"live owner, old lock": {edit: func(r *Record) { r.AcquiredAt = old }, owner: OwnerAlive},
		"another computer":     {edit: func(r *Record) { r.Computer += "-other"; r.Created--; r.AcquiredAt = old }, owner: OwnerUnknown},
		"may not be queried": {
			edit: func(r *Record) { r.PID = 1234567; r.AcquiredAt = old },
			query: func(pid int) (int64, bool, error) {
				if pid == 1234567 {
					return 0, false, windows.ERROR_ACCESS_DENIED
				}
				return queryLiveProcess(pid)
			},
			owner: OwnerUnknown,
		},
	} {
		t.Run(name, func(t *testing.T) {
			path := lockPath(t)
			data := plant(t, path, c.edit)
			if c.query != nil {
				queryProcess = c.query
				defer func() { queryProcess = queryLiveProcess }()
			}
			_, err := Acquire(context.Background(), path, Options{OwnerPID: os.Getpid(), Wait: 100 * time.Millisecond})
			var held *HeldError
			if !errors.Is(err, ErrHeld) || !errors.As(err, &held) || held.Owner != c.owner {
				t.Fatalf("err = %v", err)
			}
			unchanged(t, path, data)
			onlyFiles(t, path, "job.lock")
		})
	}
}

func TestRelease(t *testing.T) {
	path := lockPath(t)
	if _, err := Release(path, Proof{Token: "x"}); !errors.Is(err, ErrNotHeld) {
		t.Fatalf("absent lock: %v", err)
	}
	rec, err := acquireSelf(path)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	for _, proof := range []Proof{{}, {Token: "wrong"}, {Token: "wrong", OwnerPID: os.Getpid()}, {OwnerPID: os.Getppid()}} {
		if _, err := Release(path, proof); !errors.Is(err, ErrRefused) {
			t.Fatalf("%+v: %v", proof, err)
		}
		unchanged(t, path, data)
	}
	if _, err := Release(path, Proof{Token: rec.Token}); err != nil {
		t.Fatal(err)
	}
	if _, err := acquireSelf(path); err != nil {
		t.Fatal(err)
	}
	if _, err := Release(path, Proof{OwnerPID: os.Getpid()}); err != nil {
		t.Fatal(err)
	}
	onlyFiles(t, path)
}

func TestNotALockLeftAlone(t *testing.T) {
	for name, content := range map[string]string{
		"empty":         "",
		"text":          "my notes\r\n",
		"other JSON":    `{"pid":1}`,
		"newer version": `{"format":"filedo-lock","version":2,"pid":1,"processCreated":1,"computer":"c","token":"t"}`,
		"too big":       strings.Repeat(" ", maxRecordSize+1),
	} {
		t.Run(name, func(t *testing.T) {
			path := lockPath(t)
			if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, err := acquireSelf(path); !errors.Is(err, ErrNotLock) {
				t.Fatalf("acquire: %v", err)
			}
			if _, err := Release(path, Proof{Token: "t", OwnerPID: 1}); !errors.Is(err, ErrNotLock) {
				t.Fatalf("release: %v", err)
			}
			if info, err := Status(path); err != nil || info.State != StateNotLock {
				t.Fatalf("status: %+v %v", info, err)
			}
			unchanged(t, path, []byte(content))
			onlyFiles(t, path, "job.lock")
		})
	}
	t.Run("folder", func(t *testing.T) {
		path := lockPath(t)
		if err := os.Mkdir(path, 0o755); err != nil {
			t.Fatal(err)
		}
		if _, err := acquireSelf(path); !errors.Is(err, ErrNotLock) {
			t.Fatalf("acquire: %v", err)
		}
		onlyFiles(t, path, "job.lock")
	})
}

func TestDeadOwnerRefused(t *testing.T) {
	path := lockPath(t)
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	_, err := Acquire(context.Background(), path, Options{OwnerPID: cmd.Process.Pid})
	if !errors.Is(err, ErrOwnerNotAlive) {
		t.Fatalf("err = %v", err)
	}
	onlyFiles(t, path)
}

func TestWaitStops(t *testing.T) {
	path := lockPath(t)
	if _, err := acquireSelf(path); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := Acquire(ctx, path, Options{OwnerPID: os.Getpid(), Wait: time.Hour})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
}
