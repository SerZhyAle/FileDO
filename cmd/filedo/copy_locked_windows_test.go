//go:build windows

package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"filedo/fsx"
	"filedo/servwire"

	"golang.org/x/sys/windows"
)

// shadowService answers locked-file on a pipe of the test's own, as the
// service would: data is what it "reads", nil refuses.
type shadowService struct {
	mu       sync.Mutex
	data     []byte
	size     int64 // announced; more than len(data) is a stream that ends early
	asked    []time.Time
	askedAt  []time.Time
	modified time.Time
}

func startShadowService(t *testing.T, s *shadowService) {
	find := lockFindHoldersFn
	lockFindHoldersFn = func(string) []waitHolder { return nil } // Restart Manager takes about a second a file
	t.Cleanup(func() { lockFindHoldersFn = find })
	t.Helper()
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	var n [8]byte
	rand.Read(n[:])
	name := `\\.\pipe\filedo-shadow-test-` + hex.EncodeToString(n[:])
	l, err := servwire.ListenForTest(name, u.User.Sid.String())
	if err != nil {
		t.Fatal(err)
	}
	server := &servwire.Server{Handle: func(_ context.Context, req *servwire.Request, _ windows.Token) *servwire.Answer {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.asked = append(s.asked, *req.NotBefore)
		s.askedAt = append(s.askedAt, time.Now())
		if s.data == nil {
			return servwire.Refuse(servwire.RefusalNotAllowed)
		}
		return &servwire.Answer{OK: true,
			File: &servwire.LockedFile{Size: max(s.size, int64(len(s.data))), Modified: s.modified, CopiedAt: time.Now()},
			Body: io.NopCloser(bytes.NewReader(s.data))}
	}}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- server.Serve(ctx, l) }()
	client := servwire.NewClientAt(name, func() (uint32, error) { return uint32(os.Getpid()), nil })
	old := askLockedFile
	askLockedFile = client.LockedFile
	t.Cleanup(func() {
		askLockedFile = old
		cancel()
		select {
		case <-done:
		case <-time.After(time.Second):
		}
	})
}

// lockedFile writes a file and holds it without sharing.
func lockedFile(t *testing.T, path string, data []byte) os.FileInfo {
	t.Helper()
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	p, _ := windows.UTF16PtrFromString(fsx.LongPath(path))
	h, err := windows.CreateFile(p, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { windows.CloseHandle(h) })
	return info
}

func wantNothing(t *testing.T, dst string) {
	t.Helper()
	for _, p := range []string{dst, dst + partialSuffix} {
		if _, err := os.Lstat(p); !os.IsNotExist(err) {
			t.Errorf("%s is left behind (%v)", p, err)
		}
	}
}

func TestShadowCopyOfALockedFile(t *testing.T) {
	dir := t.TempDir()
	data := bytes.Repeat([]byte("locked\n"), 40000)
	src, dst := filepath.Join(dir, "in.bin"), filepath.Join(dir, "out.bin")
	info := lockedFile(t, src, data)
	s := &shadowService{data: data, modified: info.ModTime().Add(-time.Hour).Truncate(time.Second)}
	startShadowService(t, s)

	// Without the permission of `copy` nobody asks.
	err := copyOneFile(context.Background(), src, info, dst, fileCopyOptions{})
	if !isLockError(err) || len(s.asked) != 0 {
		t.Fatalf("asked %d times, %v", len(s.asked), err)
	}
	wantNothing(t, dst)

	defer allowShadowRead()()
	defer setActiveLockRetry(setActiveLockRetry(LockRetryOptions{Budget: 150 * time.Millisecond}))
	start := time.Now()
	var written int64
	if err := copyOneFile(context.Background(), src, info, dst, fileCopyOptions{Verify: true,
		OnHash: func(n int64, _ string) { written = n }}); err != nil {
		t.Fatal(err)
	}
	if waited := s.askedAt[0].Sub(start); waited < 150*time.Millisecond {
		t.Errorf("asked after %v, before the retry time was used up", waited)
	}
	got, err := os.ReadFile(dst)
	if err != nil || !bytes.Equal(got, data) || written != int64(len(data)) {
		t.Fatalf("%d bytes, %d reported, %v", len(got), written, err)
	}
	if st, _ := os.Stat(dst); !st.ModTime().Equal(s.modified) {
		t.Errorf("time %v, want that of the shadow copy %v", st.ModTime(), s.modified)
	}
}

func TestShadowCopyFailuresLeaveNothing(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "in.bin"), filepath.Join(dir, "out.bin")
	info := lockedFile(t, src, []byte("0123456789"))
	defer allowShadowRead()()
	for name, s := range map[string]*shadowService{
		"refused": {},
		"short":   {data: []byte("01234"), size: 10},
	} {
		startShadowService(t, s)
		err := copyOneFile(context.Background(), src, info, dst, fileCopyOptions{})
		if !isLockError(err) || len(s.asked) != 1 {
			t.Errorf("%s: asked %d times, %v", name, len(s.asked), err)
		}
		wantNothing(t, dst)
	}

	askLockedFile = func(context.Context, servwire.Request) (*servwire.Answer, io.ReadCloser, error) {
		a := &servwire.Answer{File: &servwire.LockedFile{Size: 10}}
		return a, io.NopCloser(io.MultiReader(strings.NewReader("0123456789"), errorReader{servwire.ErrChecksum})), nil
	}
	if err := copyOneFile(context.Background(), src, info, dst, fileCopyOptions{}); !isLockError(err) {
		t.Errorf("checksum: %v", err)
	}
	wantNothing(t, dst)

	askLockedFile = func(context.Context, servwire.Request) (*servwire.Answer, io.ReadCloser, error) {
		return nil, nil, errors.New("no service")
	}
	var conflict *lockConflictError
	if err := copyOneFile(context.Background(), src, info, dst, fileCopyOptions{}); !errors.As(err, &conflict) {
		t.Errorf("no service: %v", err)
	}
	wantNothing(t, dst)
}

type errorReader struct{ err error }

func (r errorReader) Read([]byte) (int, error) { return 0, r.err }

func TestShadowCopySendsOneNotBefore(t *testing.T) {
	dir := t.TempDir()
	s := &shadowService{data: []byte("x")}
	startShadowService(t, s)
	defer allowShadowRead()()
	for i := range 20 {
		src := filepath.Join(dir, "in"+string(rune('a'+i)))
		info := lockedFile(t, src, []byte("x"))
		if err := copyOneFile(context.Background(), src, info, src+".out", fileCopyOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	if len(s.asked) != 20 {
		t.Fatalf("asked %d times", len(s.asked))
	}
	for _, at := range s.asked {
		if !at.Equal(s.asked[0]) {
			t.Fatalf("notBefore differs: %v and %v", at, s.asked[0])
		}
	}
}

// Without the service the verb keeps its error and says what would help.
func TestShadowCopyWithoutServiceSaysWhy(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	src, dst := filepath.Join(work, "in.bin"), filepath.Join(work, "out.bin")
	lockedFile(t, src, []byte("held"))
	startShadowService(t, &shadowService{})
	askLockedFile = func(context.Context, servwire.Request) (*servwire.Answer, io.ReadCloser, error) {
		return nil, nil, errors.New("no service")
	}

	_, raw, code := runJSONDispatch(t, "copy", src, dst, "--json")
	if code != 2 || !strings.Contains(raw, `"note":"Locked files were not read: administrator rights needed`) {
		t.Errorf("code %d: %s", code, raw)
	}
}

// Only the `copy` verb may ask: move, delete, wipe, the mirroring verbs and
// backup reach the copy code without this permission.
func TestShadowReadIsAllowedOnlyByCopy(t *testing.T) {
	names, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	var callers []string
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") || name == "copy_locked_windows.go" {
			continue
		}
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for range strings.Count(string(src), "allowShadowRead()") {
			callers = append(callers, name)
		}
	}
	if want := []string{"copy_handler.go", "dispatch.go", "map_from.go"}; !slices.Equal(callers, want) {
		t.Fatalf("allowShadowRead is called from %v, want %v", callers, want)
	}
}

// The whole verb: a locked file inside a folder is copied, named in the
// result, and `undo` takes the copy away again.
func TestShadowCopyVerbInFolderAndUndo(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	src, dst := filepath.Join(work, "src"), filepath.Join(work, "dst")
	if err := os.MkdirAll(filepath.Join(src, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	data := []byte("held by somebody")
	lockedFile(t, filepath.Join(src, "sub", "in.bin"), data)
	startShadowService(t, &shadowService{data: data, modified: time.Now().Add(-time.Hour).Truncate(time.Second)})

	ans, raw, code := runJSONDispatch(t, "copy", src, dst, "--json")
	out := filepath.Join(dst, "sub", "in.bin")
	got, err := os.ReadFile(out)
	if code != 0 || err != nil || !bytes.Equal(got, data) {
		t.Fatalf("code %d, %v: %s", code, err, raw)
	}
	if !strings.Contains(raw, `"shadowRead":{"count":1,`) || strings.Contains(raw, `"kind":"locked"`) {
		t.Errorf("result: %s", raw)
	}
	runID, ok := ans.Numbers["runId"].(float64)
	if !ok {
		t.Fatalf("no run to undo: %s", raw)
	}
	if _, raw, code = runJSONDispatch(t, "undo", strconv.FormatInt(int64(runID), 10), "--json"); code != 0 {
		t.Fatalf("undo: code %d: %s", code, raw)
	}
	if _, err := os.Lstat(out); !os.IsNotExist(err) {
		t.Errorf("undo left the copy (%v): %s", err, raw)
	}
}

// refuseLockedFileService keeps the service installed on this PC out of the tests
// (FILEDO-1101): a locked file is unreadable unless a test gives an answer itself.
func refuseLockedFileService() {
	askLockedFile = func(context.Context, servwire.Request) (*servwire.Answer, io.ReadCloser, error) {
		return nil, nil, errors.New("no service")
	}
}
