//go:build windows

package fmsworker

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"filedo/sysfolders"

	winio "github.com/Microsoft/go-winio"
)

const (
	testPID     = 4242
	otherPID    = 777
	testSelfSID = "S-1-5-21-1-2-3-1001"
	testService = `C:\Program Files\FastMediaSorter_Server\companion\fms-share-worker.exe`
)

// fakeIdentity builds identityOps over a table of processes.
type fakeProc struct {
	sid, image string
	noSID      bool
}

func fakeIdentity(servicePID uint32, procs map[uint32]fakeProc) identityOps {
	return identityOps{
		pipePID:    func(net.Conn) (uint32, error) { return testPID, nil },
		servicePID: func() (uint32, error) { return servicePID, nil },
		userSID: func(pid uint32) (string, error) {
			p, ok := procs[pid]
			if !ok || p.noSID {
				return "", errors.New("access denied")
			}
			return p.sid, nil
		},
		selfSID: func() (string, error) { return testSelfSID, nil },
		image: func(pid uint32) (string, error) {
			p, ok := procs[pid]
			if !ok {
				return "", errors.New("no such process")
			}
			return p.image, nil
		},
		serviceImage: func() (string, error) { return "", errors.New("no service entry") },
		programFiles: func() []string { return []string{`C:\Program Files`, `C:\Program Files (x86)`} },
		protected: func(img string) error {
			if strings.HasPrefix(img, `C:\Locked\`) {
				return nil
			}
			return errors.New("an account can change it")
		},
	}
}

func TestCheckPipeServerTable(t *testing.T) {
	user := `C:\Users\me\AppData\Local\Programs\FastMediaSorter_LITE\companion\fms-share-worker.exe`
	cases := []struct {
		name       string
		servicePID uint32
		proc       fakeProc
		credential bool
		wantErr    string // "" = accepted
	}{
		{"service, no credential", testPID, fakeProc{noSID: true, image: testService}, false, ""},
		{"service, credential", testPID, fakeProc{noSID: true, image: testService}, true, ""},
		{"service image outside Program Files", testPID, fakeProc{noSID: true, image: `C:\Users\me\fms-share-worker.exe`}, true, "Program Files"},
		{"service image in a protected folder", testPID, fakeProc{noSID: true, image: `C:\Locked\fms-share-worker.exe`}, true, ""},
		{"another program in a protected folder", testPID, fakeProc{noSID: true, image: `C:\Locked\evil.exe`}, true, "not the FMS worker"},
		{"service image is not the worker", testPID, fakeProc{noSID: true, image: `C:\Program Files\Other\evil.exe`}, true, "not the FMS worker"},
		{"service pid belongs to another process", otherPID, fakeProc{sid: "S-1-5-18", image: testService}, true, "another account"},
		{"squatter of another account", 0, fakeProc{sid: "S-1-5-21-9-9-9-1002", image: user}, false, "another account"},
		{"squatter running as SYSTEM that is not the service", 0, fakeProc{noSID: true, image: testService}, true, "account of the pipe's server process could not be read"},
		{"session worker of the same account", 0, fakeProc{sid: testSelfSID, image: user}, true, ""},
		{"same account, image is not the worker", 0, fakeProc{sid: testSelfSID, image: `C:\Users\me\evil.exe`}, true, "not the FMS worker"},
		{"same account, no credential, any image", 0, fakeProc{sid: testSelfSID, image: `C:\Users\me\evil.exe`}, false, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ops := fakeIdentity(tc.servicePID, map[uint32]fakeProc{testPID: tc.proc, otherPID: tc.proc})
			err := checkPipeServer(nil, tc.credential, ops)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("refused: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want it to mention %q", err, tc.wantErr)
			}
			if !errors.Is(err, ErrUntrustedServer) || !errors.Is(err, ErrWorkerUnavailable) {
				t.Fatalf("refusal %v is not ErrUntrustedServer and ErrWorkerUnavailable", err)
			}
		})
	}
}

// The process of the service cannot be opened by an ordinary caller; its entry in the service manager names the
// program (FILEDO-1234). The entry never speaks for a process that is not the service.
func TestCheckPipeServerReadsTheServiceEntry(t *testing.T) {
	for _, c := range []struct {
		name, entry string
		servicePID  uint32
		wantErr     string
	}{
		{"worker in Program Files", testService, testPID, ""},
		{"worker elsewhere", `C:\ProgramData\X\bin\fms-share-worker.exe`, testPID, "Program Files"},
		{"another program", `C:\Program Files\X\other.exe`, testPID, "not the FMS worker"},
		{"no entry", "", testPID, "could not be read"},
		{"not the service", testService, otherPID, "could not be read"},
	} {
		t.Run(c.name, func(t *testing.T) {
			ops := fakeIdentity(c.servicePID, map[uint32]fakeProc{testPID: {sid: testSelfSID}})
			ops.image = func(uint32) (string, error) { return "", errors.New("access denied") }
			if c.entry != "" {
				ops.serviceImage = func() (string, error) { return c.entry, nil }
			}
			err := checkPipeServer(nil, true, ops)
			if c.wantErr == "" && err != nil || c.wantErr != "" && (err == nil || !strings.Contains(err.Error(), c.wantErr)) {
				t.Fatalf("err = %v, want %q", err, c.wantErr)
			}
		})
	}
}

// The real service manager, asked often enough to meet every place of the buffer. EventLog is on every Windows;
// its entry starts with %SystemRoot%, which is no full path.
func TestServiceProgramReadsTheServiceManager(t *testing.T) {
	for range 50 {
		if p, err := serviceProgram("EventLog"); p == "" && (err == nil || !strings.Contains(err.Error(), "no full program path")) {
			t.Fatal(p, err)
		}
	}
	if p, err := serviceProgram("FileDoNoSuchService"); err == nil {
		t.Fatal(p)
	}
}

func TestCommandProgram(t *testing.T) {
	for line, want := range map[string]string{
		`"C:\Program Files\X\w.exe" --service --datadir "C:\D D"`: `C:\Program Files\X\w.exe`,
		`C:\X\w.exe --service`:               `C:\X\w.exe`,
		`C:\Program Files\X\w.exe --service`: `C:\Program`,
		`w.exe`:                              "",
		``:                                   "",
	} {
		if got, err := commandProgram(line); got != want || (err == nil) != (want != "") {
			t.Errorf("commandProgram(%q) = %q, %v; want %q", line, got, err, want)
		}
	}
}

func TestCheckPipeServerFailsClosedWhenTheServerCannotBeRead(t *testing.T) {
	ops := fakeIdentity(0, nil)
	ops.pipePID = func(net.Conn) (uint32, error) { return 0, errors.New("no handle") }
	if err := checkPipeServer(nil, false, ops); !errors.Is(err, ErrUntrustedServer) {
		t.Fatalf("err = %v", err)
	}
	ops = fakeIdentity(0, map[uint32]fakeProc{testPID: {sid: testSelfSID}})
	ops.selfSID = func() (string, error) { return "", errors.New("no token") }
	if err := checkPipeServer(nil, false, ops); !errors.Is(err, ErrUntrustedServer) {
		t.Fatalf("err = %v", err)
	}
}

func TestUnderAnyIsADirectoryTest(t *testing.T) {
	roots := []string{`C:\Program Files`}
	for p, want := range map[string]bool{
		`C:\Program Files\X\w.exe`:      true,
		`c:\program files\x\w.exe`:      true,
		`C:\Program Files Evil\w.exe`:   false,
		`C:\Program Files`:              false,
		`D:\Program Files\X\w.exe`:      false,
		`C:\Users\me\Program Files\w.x`: false,
	} {
		if underAny(p, roots) != want {
			t.Errorf("underAny(%q) = %v", p, !want)
		}
	}
	if underAny(`C:\x\w.exe`, []string{""}) {
		t.Error("an empty root matched")
	}
}

// TestClientRefusesForeignPipeServer is AUD-86-F3 / AUD-84-F5: a listener that is not the worker
// answers GetStatus as a capable one; the password must never reach it.
func TestClientRefusesForeignPipeServer(t *testing.T) {
	name := uniquePipe()
	l, err := winio.ListenPipe(name, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer closeListener(t, l)
	var bytesRead atomic.Int64
	go func() {
		for {
			conn, e := l.Accept()
			if e != nil {
				return
			}
			// Answer GetStatus like a worker; count whatever else is written.
			var req map[string]any
			dec := json.NewDecoder(conn)
			if dec.Decode(&req) == nil && req["type"] == "GetStatus" {
				json.NewEncoder(conn).Encode(capableStatus)
				conn.Close()
				continue
			}
			n, _ := io.Copy(io.Discard, io.MultiReader(dec.Buffered(), conn))
			bytesRead.Add(n)
			conn.Close()
		}
	}()
	c := NewClient(name, winio.DialPipeContext)
	c.retryDelay = time.Millisecond
	var verified atomic.Int32
	c.SetServerVerifier(func(_ net.Conn, credential bool) error {
		verified.Add(1)
		if credential {
			return untrusted("the pipe's server is not the FMS worker")
		}
		return nil // discovery carries no secret
	})
	if e := c.Connect(context.Background()); e != nil {
		t.Fatal(e)
	}
	e := c.SetAutostart(`C:\d.fdd`, true, []byte("hunter2"))
	if !errors.Is(e, ErrUntrustedServer) || !errors.Is(e, ErrWorkerUnavailable) {
		t.Fatalf("SetAutostart err = %v", e)
	}
	e = c.OpenDisk(`C:\d.fdd`, "hunter2")
	if !errors.Is(e, ErrUntrustedServer) {
		t.Fatalf("OpenDisk err = %v", e)
	}
	time.Sleep(50 * time.Millisecond)
	if n := bytesRead.Load(); n != 0 {
		t.Fatalf("the foreign server read %d bytes after the refusal", n)
	}
	if verified.Load() < 3 {
		t.Fatalf("verifier ran %d times, want one per connection", verified.Load())
	}
}

// TestRealPipeServerIsVerifiedByProcess drives the production check against a listener in this very
// process: it is the same account (so discovery passes), and the test binary is not the worker image
// (so a password is refused).
func TestRealPipeServerIsVerifiedByProcess(t *testing.T) {
	name := uniquePipe()
	l, err := winio.ListenPipe(name, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer closeListener(t, l)
	go func() {
		for {
			conn, e := l.Accept()
			if e != nil {
				return
			}
			var req map[string]any
			if json.NewDecoder(conn).Decode(&req) == nil {
				json.NewEncoder(conn).Encode(capableStatus)
			}
			conn.Close()
		}
	}()
	c := NewClient(name, winio.DialPipeContext)
	c.retryDelay = time.Millisecond
	c.SetServerVerifier(verifyPipeServer)
	if e := c.Connect(context.Background()); e != nil {
		t.Fatalf("discovery against a same-account server: %v", e)
	}
	e := c.SetAutostart(`C:\d.fdd`, true, []byte("x"))
	if !errors.Is(e, ErrUntrustedServer) || !strings.Contains(e.Error(), "not the FMS worker") {
		t.Fatalf("a password to a server that is not the worker: %v", e)
	}
}

func TestProbeClientDoesNotRetryAnAbsentPipe(t *testing.T) {
	c := NewProbeClient()
	c.pipePath = uniquePipe() // nothing listens
	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _, e := c.Probe(ctx)
	if !errors.Is(e, ErrWorkerUnavailable) {
		t.Fatalf("err = %v", e)
	}
	if d := time.Since(start); d > 400*time.Millisecond {
		t.Fatalf("an absent pipe took %s; the retry pauses are still in the probe", d)
	}
}

func TestProbeReturnsModeAndList(t *testing.T) {
	c := exchangeClient(t, func(req map[string]any) any {
		if req["type"] == "GetStatus" {
			return capableStatus
		}
		return map[string]any{"schemaVersion": 2, "ok": true, "disks": []map[string]any{{"containerId": "id", "containerPath": `C:\d.fdd`, "rootName": "R", "state": "open", "holder": "service", "openHandles": 2}}}
	})
	mode, disks, e := c.Probe(context.Background())
	if e != nil || mode != WorkerModeService || len(disks) != 1 || disks[0].OpenHandles != 2 {
		t.Fatalf("mode %v disks %+v err %v", mode, disks, e)
	}
}

func TestProgramFilesRootsIgnoresEnvironmentAndDoesNotGrantTrust(t *testing.T) {
	scratch := t.TempDir()
	t.Setenv("ProgramFiles", scratch)
	t.Setenv("ProgramFiles(x86)", scratch)
	t.Setenv("ProgramW6432", scratch)

	roots := programFilesRoots()
	if underAny(filepath.Join(scratch, "fms-share-worker.exe"), roots) {
		t.Fatalf("programFilesRoots() trusted env scratch folder %q: %v", scratch, roots)
	}

	protectedCalled := false
	fakeImg := filepath.Join(scratch, "fms-share-worker.exe")
	ops := fakeIdentity(testPID, map[uint32]fakeProc{
		testPID: {noSID: true, image: fakeImg},
	})
	ops.programFiles = programFilesRoots
	ops.protected = func(img string) error {
		protectedCalled = true
		return errors.New("not protected")
	}
	err := checkPipeServer(nil, true, ops)
	if !protectedCalled {
		t.Fatal("ops.protected was skipped because of environment ProgramFiles")
	}
	if !errors.Is(err, ErrUntrustedServer) {
		t.Fatalf("err = %v, want ErrUntrustedServer", err)
	}

	t.Setenv("ProgramFiles", "")
	t.Setenv("ProgramFiles(x86)", "")
	t.Setenv("ProgramW6432", "")
	realPF := sysfolders.AuthoritativeProgramFiles()
	if len(realPF) == 0 {
		t.Fatal("AuthoritativeProgramFiles returned empty")
	}
	roots = programFilesRoots()
	if len(roots) == 0 {
		t.Fatal("programFilesRoots returned empty with stripped env")
	}
	ops.image = func(uint32) (string, error) {
		return filepath.Join(realPF[0], "FastMediaSorter_Server", "companion", "fms-share-worker.exe"), nil
	}
	ops.protected = func(string) error {
		return errors.New("should not need fallback for real Program Files")
	}
	if err := checkPipeServer(nil, true, ops); err != nil {
		t.Fatalf("real Program Files service refused with stripped env: %v", err)
	}
}
