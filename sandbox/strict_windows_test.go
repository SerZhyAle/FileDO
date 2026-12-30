//go:build windows

package sandbox

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	tokenIsAppContainerClass = 29
	tokenCapabilitiesClass   = 30
)

func TestStrictHelperProcess(t *testing.T) {
	if os.Getenv("FILEDO_SANDBOX_HELPER") != "1" {
		return
	}
	sep := -1
	for i, arg := range os.Args {
		if arg == "--" {
			sep = i
			break
		}
	}
	if sep < 0 || sep+1 >= len(os.Args) {
		return
	}
	cmd := os.Args[sep+1]
	args := os.Args[sep+2:]

	exitOnDenied := func(err error) {
		if errors.Is(err, fs.ErrPermission) || errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			fmt.Println("ACCESS_DENIED")
			os.Exit(42)
		}
		fmt.Printf("ERR=%v\n", err)
		os.Exit(41)
	}

	switch cmd {
	case "read-file":
		data, err := os.ReadFile(args[0])
		if err != nil {
			exitOnDenied(err)
		}
		fmt.Printf("READ=%s\n", data)

	case "write-temp":
		path := filepath.Join(os.Getenv("TEMP"), "scratch.txt")
		if err := os.WriteFile(path, []byte("temp-write"), 0o600); err != nil {
			exitOnDenied(err)
		}
		fmt.Printf("TEMP=%s\nTMP=%s\n", os.Getenv("TEMP"), os.Getenv("TMP"))

	case "inspect":
		var isAC, n uint32
		tok := windows.GetCurrentProcessToken()
		if err := windows.GetTokenInformation(tok, tokenIsAppContainerClass, (*byte)(unsafe.Pointer(&isAC)), 4, &n); err != nil {
			exitOnDenied(err)
		}
		admin, err := isAdminGroupEnabled(tok)
		if err != nil {
			exitOnDenied(err)
		}
		caps, err := tokenCapabilitySIDs(tok)
		if err != nil {
			exitOnDenied(err)
		}
		fmt.Printf("APPCONTAINER=%d ADMIN_ENABLED=%v CAPS=%s\n", isAC, admin, strings.Join(caps, ","))

	case "connect":
		conn, err := net.DialTimeout("tcp", args[0], 700*time.Millisecond)
		if err != nil {
			if errors.Is(err, windows.WSAEACCES) {
				fmt.Println("NET_FORBIDDEN")
				os.Exit(47)
			}
			fmt.Printf("CONNECT_ERR=%v\n", err)
			os.Exit(46)
		}
		_ = conn.Close()
		fmt.Println("CONNECTED")
	}
	os.Exit(0)
}

func tokenCapabilitySIDs(tok windows.Token) ([]string, error) {
	var needed uint32
	_ = windows.GetTokenInformation(tok, tokenCapabilitiesClass, nil, 0, &needed)
	if needed == 0 {
		return nil, errors.New("empty capability buffer size")
	}
	buf := make([]byte, needed)
	if err := windows.GetTokenInformation(tok, tokenCapabilitiesClass, &buf[0], needed, &needed); err != nil {
		return nil, err
	}
	var out []string
	for _, g := range (*windows.Tokengroups)(unsafe.Pointer(&buf[0])).AllGroups() {
		out = append(out, g.Sid.String())
	}
	return out, nil
}

type strictRun struct {
	info *LaunchInfo
	out  *bytes.Buffer
	done chan struct{}
}

// startStrict launches the named test helper of this binary in the strict tier.
func startStrict(t *testing.T, cfg Config, helper string, args ...string) *strictRun {
	t.Helper()
	var r, w windows.Handle
	if err := windows.CreatePipe(&r, &w, nil, 64*1024); err != nil {
		t.Fatalf("CreatePipe: %v", err)
	}
	read := os.NewFile(uintptr(r), "strict-stdout-r")
	info, err := LaunchStrict(cfg, LaunchOptions{
		Program:  os.Args[0],
		Args:     append([]string{"-test.run=^" + helper + "$", "--"}, args...),
		Env:      append(os.Environ(), "FILEDO_SANDBOX_HELPER=1"),
		Stdout:   w,
		Stderr:   w,
		NoWindow: true,
	})
	_ = windows.CloseHandle(w)
	if err != nil {
		_ = read.Close()
		t.Fatalf("LaunchStrict(%v): %v", args, err)
	}
	run := &strictRun{info: info, out: &bytes.Buffer{}, done: make(chan struct{})}
	go func() {
		defer close(run.done)
		defer read.Close()
		_, _ = io.Copy(run.out, read)
	}()
	t.Cleanup(func() { _ = info.Teardown() })
	return run
}

func runStrict(t *testing.T, cfg Config, args ...string) (int, string) {
	t.Helper()
	run := startStrict(t, cfg, "TestStrictHelperProcess", args...)
	event, werr := windows.WaitForSingleObject(run.info.ProcessHandle, 5000)
	var code uint32
	if werr == nil && event == windows.WAIT_OBJECT_0 {
		if err := windows.GetExitCodeProcess(run.info.ProcessHandle, &code); err != nil {
			t.Fatalf("GetExitCodeProcess: %v", err)
		}
	}
	if err := run.info.Teardown(); err != nil {
		t.Errorf("Teardown: %v", err)
	}
	<-run.done
	out := strings.TrimSpace(run.out.String())
	if werr != nil || event != windows.WAIT_OBJECT_0 {
		t.Fatalf("WaitForSingleObject(%v) = (%d, %v) out=%q", args, event, werr, out)
	}
	return int(code), out
}

func profileFolder(name string) string {
	return filepath.Join(os.Getenv("LOCALAPPDATA"), "Packages", name)
}

func assertNoRunState(t *testing.T, info *LaunchInfo, paths ...string) {
	t.Helper()
	sid, err := windows.StringToSid(info.ContainerSID)
	if err != nil {
		t.Fatalf("parse container SID: %v", err)
	}
	for _, p := range paths {
		has, err := HasExplicitSID(p, sid)
		if err != nil || has {
			t.Errorf("ACE of the run left on %s: has=%v err=%v", p, has, err)
		}
		sddl, err := DACLSDDL(p)
		if err != nil || strings.Contains(sddl, info.ContainerSID) {
			t.Errorf("SID of the run left in DACL of %s: %q err=%v", p, sddl, err)
		}
	}
	if _, err := os.Stat(info.TempDir); !os.IsNotExist(err) {
		t.Errorf("temp dir left: %v", err)
	}
	if _, err := os.Stat(profileFolder(info.ContainerName)); !os.IsNotExist(err) {
		t.Errorf("AppContainer profile folder left: %v", err)
	}
	if journals, err := ListJournals(); err != nil || len(journals) != 0 {
		t.Errorf("journals left = (%v, %v)", journals, err)
	}
}

func TestStrict_GrantsAndTempWorkSiblingSecretIsDenied(t *testing.T) {
	t.Setenv("FILEDO_STATE_DIR", t.TempDir())
	root := t.TempDir()
	work, docs, secret := filepath.Join(root, "work"), filepath.Join(root, "docs"), filepath.Join(root, "secret")
	for _, d := range []string{work, docs, secret} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "seed.txt"), []byte("seed"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cfg := Config{Tier: TierStrict, ReadOnlyPaths: []string{docs}, ReadWritePaths: []string{work}}

	code, out := runStrict(t, cfg, "inspect")
	if code != 0 || !strings.HasPrefix(out, "APPCONTAINER=1 ADMIN_ENABLED=false CAPS=") {
		t.Fatalf("inspect: exit=%d out=%q", code, out)
	}
	if strings.Contains(out, "S-1-15-3-1") {
		t.Fatalf("network capability without AllowNetwork: %q", out)
	}

	created := filepath.Join(work, "made.txt")
	run := startStrict(t, cfg, "TestLightHelperProcess", "write-file", created)
	if ev, err := windows.WaitForSingleObject(run.info.ProcessHandle, 5000); ev != windows.WAIT_OBJECT_0 {
		t.Fatalf("wait write: %d %v", ev, err)
	}
	if err := run.info.Teardown(); err != nil {
		t.Fatalf("Teardown: %v", err)
	}
	<-run.done
	if data, err := os.ReadFile(created); err != nil || string(data) != "light-write" {
		t.Fatalf("write into readWrite grant failed: %q %v out=%q", data, err, run.out.String())
	}
	assertNoRunState(t, run.info, work, docs, created, os.Args[0])

	if code, out := runStrict(t, cfg, "write-temp"); code != 0 || !strings.Contains(out, `\sandbox\tmp-`) || strings.Count(out, `\sandbox\tmp-`) != 2 {
		t.Fatalf("isolated TEMP: exit=%d out=%q", code, out)
	}
	if code, out := runStrict(t, cfg, "read-file", filepath.Join(docs, "seed.txt")); code != 0 || out != "READ=seed" {
		t.Fatalf("read of readOnly grant: exit=%d out=%q", code, out)
	}
	ro := startStrict(t, cfg, "TestLightHelperProcess", "write-file", filepath.Join(docs, "no.txt"))
	_, _ = windows.WaitForSingleObject(ro.info.ProcessHandle, 5000)
	_ = ro.info.Teardown()
	<-ro.done
	if !strings.Contains(ro.out.String(), "ACCESS_DENIED") {
		t.Fatalf("write into readOnly grant: out=%q", ro.out.String())
	}
	if code, out := runStrict(t, cfg, "read-file", filepath.Join(secret, "seed.txt")); code != 42 {
		t.Fatalf("read of sibling secret: exit=%d out=%q, want 42 ACCESS_DENIED", code, out)
	}
}

func TestStrict_NetworkOffByDefault(t *testing.T) {
	t.Setenv("FILEDO_STATE_DIR", t.TempDir())
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()

	// Windows blocks loopback for every AppContainer, so the listener stays
	// unreachable with the network switch in either position.
	for _, allow := range []bool{false, true} {
		code, out := runStrict(t, Config{Tier: TierStrict, AllowNetwork: allow}, "connect", ln.Addr().String())
		if code != 46 && code != 47 {
			t.Fatalf("loopback with allowNetwork=%v: exit=%d out=%q, want a failed connect", allow, code, out)
		}
	}

	// 192.0.2.1 is a documentation address that nothing routes to. Without a
	// capability the socket layer refuses the attempt itself; with it the
	// attempt is made and only the network fails it.
	const unrouted = "192.0.2.1:9"
	if code, out := runStrict(t, Config{Tier: TierStrict}, "connect", unrouted); code != 47 {
		t.Fatalf("outbound with network off: exit=%d out=%q, want 47 NET_FORBIDDEN", code, out)
	}
	if code, out := runStrict(t, Config{Tier: TierStrict, AllowNetwork: true}, "connect", unrouted); code == 47 {
		t.Fatalf("outbound with network on was still forbidden: %q", out)
	}

	code, out := runStrict(t, Config{Tier: TierStrict, AllowNetwork: true}, "inspect")
	if code != 0 || !strings.Contains(out, "S-1-15-3-1") || !strings.Contains(out, "S-1-15-3-3") {
		t.Fatalf("capabilities with AllowNetwork: exit=%d out=%q", code, out)
	}
}

// startTree starts a child that spawns two grandchildren and waits until all
// three are in the job.
func startTree(t *testing.T, cfg Config) *strictRun {
	t.Helper()
	run := startStrict(t, cfg, "TestLightHelperProcess", "spawn-tree")
	deadline := time.Now().Add(3 * time.Second)
	for {
		pids, err := JobProcessIDs(run.info.JobHandle)
		if err != nil {
			t.Fatalf("JobProcessIDs: %v", err)
		}
		if len(pids) >= 3 {
			return run
		}
		if time.Now().After(deadline) {
			_ = run.info.Teardown()
			<-run.done
			t.Fatalf("tree did not start: pids=%v out=%q", pids, run.out.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestStrict_TeardownMidRunLeavesNothing(t *testing.T) {
	t.Setenv("FILEDO_STATE_DIR", t.TempDir())
	work := t.TempDir()
	run := startTree(t, Config{Tier: TierStrict, ReadWritePaths: []string{work}})
	sid, err := windows.StringToSid(run.info.ContainerSID)
	if err != nil {
		t.Fatal(err)
	}
	if has, err := HasExplicitSID(work, sid); err != nil || !has {
		t.Fatalf("grant not applied during run: %v %v", has, err)
	}
	if _, err := os.Stat(profileFolder(run.info.ContainerName)); err != nil {
		t.Fatalf("profile folder missing during run: %v", err)
	}
	pids, _ := JobProcessIDs(run.info.JobHandle)
	if err := run.info.Teardown(); err != nil {
		t.Fatalf("Teardown: %v", err)
	}
	if err := run.info.Teardown(); err != nil {
		t.Fatalf("second Teardown: %v", err)
	}
	for _, pid := range pids {
		if _, alive := processCreationTime(int(pid)); alive {
			t.Errorf("leftover process %d", pid)
		}
	}
	assertNoRunState(t, run.info, work, os.Args[0])
}

func TestStrict_SweepStaleCleansKilledOwner(t *testing.T) {
	t.Setenv("FILEDO_STATE_DIR", t.TempDir())
	work := t.TempDir()
	run := startTree(t, Config{Tier: TierStrict, ReadWritePaths: []string{work}})
	pids, _ := JobProcessIDs(run.info.JobHandle)

	// A dead owner: its job handle is gone and its journal names no live process.
	if err := windows.CloseHandle(run.info.JobHandle); err != nil {
		t.Fatal(err)
	}
	run.info.JobHandle = 0
	select {
	case <-run.done:
	case <-time.After(3 * time.Second):
		t.Fatal("processes survived the job handle")
	}
	entry, err := ReadJournal(run.info.JournalID)
	if err != nil {
		t.Fatal(err)
	}
	entry.OwnerPID, entry.OwnerCreatedAt = 99999999, 1
	if _, err := WriteJournal(entry); err != nil {
		t.Fatal(err)
	}
	report, err := SweepStale()
	if err != nil || report.Swept != 1 {
		t.Fatalf("SweepStale: %+v %v", report, err)
	}
	for _, pid := range pids {
		if _, alive := processCreationTime(int(pid)); alive {
			t.Errorf("leftover process %d", pid)
		}
	}
	assertNoRunState(t, run.info, work, os.Args[0])
}

func makeJunction(t *testing.T, link, target string) {
	t.Helper()
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
		t.Fatalf("mklink /J: %v %s", err, out)
	}
}

func TestStrict_JunctionNeitherWidensGrantNorDeletesTarget(t *testing.T) {
	t.Setenv("FILEDO_STATE_DIR", t.TempDir())
	root := t.TempDir()
	work, secret := filepath.Join(root, "work"), filepath.Join(root, "secret")
	for _, d := range []string{work, secret} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	seed := filepath.Join(secret, "seed.txt")
	if err := os.WriteFile(seed, []byte("seed"), 0o600); err != nil {
		t.Fatal(err)
	}
	makeJunction(t, filepath.Join(work, "link"), secret)
	cfg := Config{Tier: TierStrict, ReadWritePaths: []string{work}}

	if code, out := runStrict(t, cfg, "read-file", filepath.Join(work, "link", "seed.txt")); code != 42 {
		t.Fatalf("read through a junction out of the grant: exit=%d out=%q, want 42", code, out)
	}

	// A junction left inside the run folder must be removed, not followed.
	run := startTree(t, cfg)
	makeJunction(t, filepath.Join(run.info.TempDir, "link"), secret)
	if err := run.info.Teardown(); err != nil {
		t.Fatalf("Teardown: %v", err)
	}
	if data, err := os.ReadFile(seed); err != nil || string(data) != "seed" {
		t.Fatalf("junction target damaged: %q %v", data, err)
	}
	assertNoRunState(t, run.info, work, secret, seed)
}

func TestStrict_SweepOfRunThatNeverCreatedItsProfile(t *testing.T) {
	t.Setenv("FILEDO_STATE_DIR", t.TempDir())
	if _, err := WriteJournal(JournalEntry{
		ID:             "early-1",
		Tier:           TierStrict,
		OwnerPID:       99999999,
		OwnerCreatedAt: 1,
		ContainerName:  appContainerNamePrefix + "never.created",
	}); err != nil {
		t.Fatal(err)
	}
	report, err := SweepStale()
	if err != nil || report.RemovedRecords != 1 {
		t.Fatalf("SweepStale: %+v %v", report, err)
	}
}

func TestStrict_SystemFolderNeedsNoReadGrant(t *testing.T) {
	system := os.Getenv("SystemRoot")
	grants, err := strictGrants(Config{ReadOnlyPaths: []string{system}}, filepath.Join(system, "System32", "cmd.exe"))
	if err != nil || len(grants) != 0 {
		t.Fatalf("grants = %v, %v, want none", grants, err)
	}
}

func TestStrict_RefusesOtherTiersAndMissingGrant(t *testing.T) {
	t.Setenv("FILEDO_STATE_DIR", t.TempDir())
	if _, err := LaunchStrict(Config{Tier: TierLight}, LaunchOptions{Program: os.Args[0]}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("light config: %v", err)
	}
	missing := filepath.Join(t.TempDir(), "absent")
	if _, err := LaunchStrict(Config{Tier: TierStrict, ReadWritePaths: []string{missing}}, LaunchOptions{Program: os.Args[0]}); err == nil {
		t.Fatal("missing grant path must fail closed")
	}
	if err := deleteAppContainerProfile("Contoso.App"); err == nil {
		t.Fatal("foreign profile name must be refused")
	}
	if journals, err := ListJournals(); err != nil || len(journals) != 0 {
		t.Fatalf("journals after refusals = (%v, %v)", journals, err)
	}
}
