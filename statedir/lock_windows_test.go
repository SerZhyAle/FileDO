package statedir

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

const lockHolderEnv = "FILEDO_TEST_LOCK_HOLDER"

// TestLockHolderProcess is not a test: TestLockGoesWithAKilledHolder runs it as
// another process that takes the lock and waits to be killed.
func TestLockHolderProcess(t *testing.T) {
	path := os.Getenv(lockHolderEnv)
	if path == "" {
		t.Skip("runs only as the lock holder of another test")
	}
	if _, err := Lock(path, 0); err != nil {
		t.Fatal(err)
	}
	fmt.Println("held")
	time.Sleep(time.Minute)
}

func TestLockGoesWithAKilledHolder(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.json")
	holder := exec.Command(os.Args[0], "-test.run=^TestLockHolderProcess$")
	holder.Env = append(os.Environ(), lockHolderEnv+"="+path)
	out, err := holder.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := holder.Start(); err != nil {
		t.Fatal(err)
	}
	defer holder.Process.Kill()
	if line, err := bufio.NewReader(out).ReadString('\n'); line != "held\n" {
		t.Fatalf("the holder said %q, %v", line, err)
	}
	if _, err := Lock(path, 50*time.Millisecond); err == nil {
		t.Fatal("a lock held by a live process was given out")
	}
	_ = holder.Process.Kill()
	_ = holder.Wait()
	unlock, err := Lock(path, time.Second)
	if err != nil {
		t.Fatalf("the lock of a killed process is still in the way: %v", err)
	}
	unlock()
	if _, err := os.Stat(path + ".lock"); !os.IsNotExist(err) {
		t.Fatalf("the lock file stayed behind: %v", err)
	}
}

// A lock taken by an older FileDO is a plain file: a fresh one is waited for, one
// older than staleLockAge is taken over. A held one is never taken over, however old.
func TestLockAgainstOlderLockFiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.json")
	lockPath := path + ".lock"
	if err := os.WriteFile(lockPath, []byte("1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Lock(path, 50*time.Millisecond); err == nil {
		t.Fatal("a fresh lock file of an older FileDO was ignored")
	}
	old := time.Now().Add(-2 * staleLockAge)
	if err := os.Chtimes(lockPath, old, old); err != nil {
		t.Fatal(err)
	}
	unlock, err := Lock(path, 50*time.Millisecond)
	if err != nil {
		t.Fatalf("a stale lock file was not taken over: %v", err)
	}
	defer unlock()
	_ = os.Chtimes(lockPath, old, old) // refused while held, which is just as good
	if _, err := Lock(path, 50*time.Millisecond); err == nil {
		t.Fatal("a held lock was taken over")
	}
}

func TestLockLetsOneInAtATime(t *testing.T) {
	path := filepath.Join(t.TempDir(), "counter")
	var wg sync.WaitGroup
	inside, count := 0, 0
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 10 {
				unlock, err := Lock(path, 20*time.Second)
				if err != nil {
					t.Error(err)
					return
				}
				if inside++; inside != 1 {
					t.Errorf("%d holders at once", inside)
				}
				count++
				inside--
				unlock()
			}
		}()
	}
	wg.Wait()
	if count != 80 {
		t.Fatalf("%d of 80 turns", count)
	}
}
