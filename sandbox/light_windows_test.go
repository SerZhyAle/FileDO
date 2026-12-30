//go:build windows

package sandbox

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestLightHelperProcess(t *testing.T) {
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
		fmt.Fprintln(os.Stderr, "missing helper command")
		os.Exit(2)
	}
	cmd := os.Args[sep+1]
	args := os.Args[sep+2:]

	switch cmd {
	case "inspect-token":
		tok := windows.GetCurrentProcessToken()
		il, err := queryTokenIntegritySID(tok)
		if err != nil {
			fmt.Fprintf(os.Stderr, "query integrity: %v\n", err)
			os.Exit(40)
		}
		adminEnabled, err := isAdminGroupEnabled(tok)
		if err != nil {
			fmt.Fprintf(os.Stderr, "query groups: %v\n", err)
			os.Exit(40)
		}
		fmt.Printf("IL=%s ADMIN_ENABLED=%v\n", il, adminEnabled)
		os.Exit(0)

	case "write-file":
		if len(args) != 1 {
			fmt.Fprintln(os.Stderr, "missing target path")
			os.Exit(2)
		}
		err := os.WriteFile(args[0], []byte("light-write"), 0o600)
		if err != nil {
			if errors.Is(err, fs.ErrPermission) || errors.Is(err, windows.ERROR_ACCESS_DENIED) {
				fmt.Println("ACCESS_DENIED")
				os.Exit(42)
			}
			fmt.Printf("WRITE_ERR=%v\n", err)
			os.Exit(41)
		}
		fmt.Println("WRITTEN")
		os.Exit(0)

	case "alloc-memory":
		if len(args) != 1 {
			fmt.Fprintln(os.Stderr, "missing mib count")
			os.Exit(2)
		}
		mib, err := strconv.Atoi(args[0])
		if err != nil || mib <= 0 {
			fmt.Fprintln(os.Stderr, "invalid mib count")
			os.Exit(2)
		}
		// Allocate via VirtualAlloc directly so the Job Object memory cap
		// surfaces deterministically as ERROR_COMMITMENT_LIMIT without triggering
		// Go's runtime fatal-throw crash handler / WerFault stall.
		addrs := make([]uintptr, 0, mib)
		defer func() {
			for _, a := range addrs {
				_ = windows.VirtualFree(a, 0, windows.MEM_RELEASE)
			}
		}()
		rtlFillMemory := windows.NewLazySystemDLL("kernel32.dll").NewProc("RtlFillMemory")
		for i := 0; i < mib; i++ {
			addr, verr := windows.VirtualAlloc(0, 1<<20, windows.MEM_COMMIT|windows.MEM_RESERVE, windows.PAGE_READWRITE)
			if verr != nil {
				fmt.Printf("MEM_CAP_HIT err=%v\n", verr)
				os.Exit(45)
			}
			// Touch every page via RtlFillMemory so commit charge is realized
			// without converting a uintptr to unsafe.Pointer (keeps go vet clean).
			_, _, _ = rtlFillMemory.Call(addr, 1<<20, uintptr(byte(i+1)))
			addrs = append(addrs, addr)
		}
		fmt.Println("ALLOC_DONE")
		os.Exit(0)

	case "spawn-child":
		child := exec.Command(os.Args[0], "-test.run=^TestLightHelperProcess$", "--", "noop")
		child.Env = append(os.Environ(), "FILEDO_SANDBOX_HELPER=1")
		if err := child.Run(); err != nil {
			fmt.Printf("SPAWN_ERR=%v\n", err)
			os.Exit(43)
		}
		fmt.Println("SPAWN_OK")
		os.Exit(0)

	case "noop":
		os.Exit(0)

	case "spawn-tree":
		c1 := exec.Command(os.Args[0], "-test.run=^TestLightHelperProcess$", "--", "sleep-forever")
		c1.Env = append(os.Environ(), "FILEDO_SANDBOX_HELPER=1")
		// Without the three streams Go opens NUL, which Windows Server refuses to a container.
		c1.Stdin, c1.Stdout, c1.Stderr = os.Stdin, os.Stdout, os.Stderr
		if err := c1.Start(); err != nil {
			fmt.Fprintf(os.Stderr, "start gc1: %v\n", err)
			os.Exit(44)
		}
		c2 := exec.Command(os.Args[0], "-test.run=^TestLightHelperProcess$", "--", "sleep-forever")
		c2.Env = append(os.Environ(), "FILEDO_SANDBOX_HELPER=1")
		c2.Stdin, c2.Stdout, c2.Stderr = os.Stdin, os.Stdout, os.Stderr
		if err := c2.Start(); err != nil {
			fmt.Fprintf(os.Stderr, "start gc2: %v\n", err)
			os.Exit(44)
		}
		fmt.Printf("READY %d %d %d\n", os.Getpid(), c1.Process.Pid, c2.Process.Pid)
		time.Sleep(30 * time.Second)
		os.Exit(0)

	case "sleep-forever":
		time.Sleep(30 * time.Second)
		os.Exit(0)

	default:
		fmt.Fprintf(os.Stderr, "unknown helper cmd %q\n", cmd)
		os.Exit(2)
	}
}

func queryTokenIntegritySID(tok windows.Token) (string, error) {
	var needed uint32
	_ = windows.GetTokenInformation(tok, windows.TokenIntegrityLevel, nil, 0, &needed)
	if needed == 0 {
		return "", errors.New("empty integrity buffer size")
	}
	buf := make([]byte, needed)
	if err := windows.GetTokenInformation(tok, windows.TokenIntegrityLevel, &buf[0], uint32(len(buf)), &needed); err != nil {
		return "", err
	}
	tml := (*windows.Tokenmandatorylabel)(unsafe.Pointer(&buf[0]))
	if tml.Label.Sid == nil {
		return "", errors.New("nil integrity SID")
	}
	return tml.Label.Sid.String(), nil
}

func isAdminGroupEnabled(tok windows.Token) (bool, error) {
	adminSID, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		return false, err
	}
	groups, err := tok.GetTokenGroups()
	if err != nil {
		return false, err
	}
	for _, g := range groups.AllGroups() {
		if g.Sid != nil && g.Sid.Equals(adminSID) {
			if g.Attributes&windows.SE_GROUP_ENABLED != 0 && g.Attributes&windows.SE_GROUP_USE_FOR_DENY_ONLY == 0 {
				return true, nil
			}
		}
	}
	return false, nil
}

func labelWritableTempDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	// Ensure the current user has full control (including WRITE_OWNER) so
	// mandatory integrity labels can be set even when TEMP points to a drive
	// root whose inherited ACL only grants Authenticated Users Modify.
	me, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatalf("GetTokenUser: %v", err)
	}
	if err := GrantSIDMask(dir, me.User.Sid, windows.GENERIC_ALL, windows.SUB_CONTAINERS_AND_OBJECTS_INHERIT); err != nil {
		t.Fatalf("GrantSIDMask owner full control on %s: %v", dir, err)
	}
	return dir
}

func runLightHelper(t *testing.T, cfg Config, helperArgs ...string) (exitCode int, output string) {
	t.Helper()
	var r, w windows.Handle
	if err := windows.CreatePipe(&r, &w, nil, 64*1024); err != nil {
		t.Fatalf("CreatePipe: %v", err)
	}
	readFile := os.NewFile(uintptr(r), "helper-stdout-r")
	defer readFile.Close()
	writeClosed := false
	closeWrite := func() {
		if !writeClosed {
			writeClosed = true
			_ = windows.CloseHandle(w)
		}
	}
	defer closeWrite()

	env := append(os.Environ(), "FILEDO_SANDBOX_HELPER=1")
	args := append([]string{"-test.run=^TestLightHelperProcess$", "--"}, helperArgs...)
	info, err := LaunchLight(cfg, LaunchOptions{
		Program:  os.Args[0],
		Args:     args,
		Env:      env,
		Stdout:   w,
		Stderr:   w,
		NoWindow: true,
	})
	closeWrite()
	if err != nil {
		t.Fatalf("LaunchLight(%v): %v", helperArgs, err)
	}
	defer func() {
		if terr := info.Teardown(); terr != nil {
			t.Errorf("Teardown: %v", terr)
		}
	}()

	var buf bytes.Buffer
	doneRead := make(chan struct{})
	go func() {
		defer close(doneRead)
		_, _ = io.Copy(&buf, readFile)
	}()

	event, werr := windows.WaitForSingleObject(info.ProcessHandle, 5000)
	if werr != nil || event != windows.WAIT_OBJECT_0 {
		_ = TerminateJob(info.JobHandle, 1, 2*time.Second)
		<-doneRead
		t.Fatalf("WaitForSingleObject = (%d, %v) out=%q", event, werr, strings.TrimSpace(buf.String()))
	}
	var code uint32
	if err := windows.GetExitCodeProcess(info.ProcessHandle, &code); err != nil {
		t.Fatalf("GetExitCodeProcess: %v", err)
	}
	_ = TerminateJob(info.JobHandle, 1, 3*time.Second)
	<-doneRead
	return int(code), strings.TrimSpace(buf.String())
}

func TestLight_CannotWriteMediumILFileAndDropsAdmin(t *testing.T) {
	t.Setenv("FILEDO_STATE_DIR", t.TempDir())

	code, out := runLightHelper(t, Config{Tier: TierLight}, "inspect-token")
	if code != 0 {
		t.Fatalf("inspect-token exit=%d out=%q", code, out)
	}
	if !strings.Contains(out, "IL=S-1-16-4096") || !strings.Contains(out, "ADMIN_ENABLED=false") {
		t.Fatalf("unexpected token state: %q", out)
	}

	target := filepath.Join(t.TempDir(), "medium-il.txt")
	if err := os.WriteFile(target, []byte("keep"), 0o600); err != nil {
		t.Fatalf("seed target: %v", err)
	}
	code, out = runLightHelper(t, Config{Tier: TierLight}, "write-file", target)
	if code != 42 || !strings.Contains(out, "ACCESS_DENIED") {
		t.Fatalf("write-file to Medium-IL file: exit=%d out=%q, want 42 ACCESS_DENIED", code, out)
	}
	data, err := os.ReadFile(target)
	if err != nil || string(data) != "keep" {
		t.Fatalf("target file modified: (%q, %v)", string(data), err)
	}
}

func TestLight_CanWriteGrantedReadWritePathAndRevertsOnTeardown(t *testing.T) {
	t.Setenv("FILEDO_STATE_DIR", t.TempDir())

	rwDir := labelWritableTempDir(t)
	beforeLabel, err := ReadExplicitLabelSDDL(rwDir)
	if err != nil {
		t.Fatalf("ReadExplicitLabelSDDL before: %v", err)
	}
	outFile := filepath.Join(rwDir, "allowed.txt")

	var r, w windows.Handle
	if err := windows.CreatePipe(&r, &w, nil, 64*1024); err != nil {
		t.Fatalf("CreatePipe: %v", err)
	}
	readFile := os.NewFile(uintptr(r), "rw-r")
	defer readFile.Close()

	info, err := LaunchLight(Config{
		Tier:           TierLight,
		ReadWritePaths: []string{rwDir},
	}, LaunchOptions{
		Program:  os.Args[0],
		Args:     []string{"-test.run=^TestLightHelperProcess$", "--", "write-file", outFile},
		Env:      append(os.Environ(), "FILEDO_SANDBOX_HELPER=1"),
		Stdout:   w,
		Stderr:   w,
		NoWindow: true,
	})
	_ = windows.CloseHandle(w)
	if err != nil {
		t.Fatalf("LaunchLight(rwDir): %v", err)
	}

	// Journal must exist while active.
	if info.JournalID == "" {
		t.Fatalf("expected non-empty JournalID")
	}
	if _, err := ReadJournal(info.JournalID); err != nil {
		t.Fatalf("ReadJournal during run: %v", err)
	}

	out, _ := io.ReadAll(readFile)
	event, werr := windows.WaitForSingleObject(info.ProcessHandle, 10000)
	if werr != nil || event != windows.WAIT_OBJECT_0 {
		t.Fatalf("WaitForSingleObject = (%d, %v)", event, werr)
	}
	var code uint32
	if err := windows.GetExitCodeProcess(info.ProcessHandle, &code); err != nil {
		t.Fatalf("GetExitCodeProcess: %v", err)
	}
	if err := info.Teardown(); err != nil {
		t.Fatalf("Teardown: %v", err)
	}
	// Second Teardown must be idempotent.
	if err := info.Teardown(); err != nil {
		t.Fatalf("Teardown (second call): %v", err)
	}

	if code != 0 || !strings.Contains(string(out), "WRITTEN") {
		t.Fatalf("granted write failed: exit=%d out=%q", code, string(out))
	}
	if data, err := os.ReadFile(outFile); err != nil || string(data) != "light-write" {
		t.Fatalf("allowed.txt = (%q, %v), want light-write", string(data), err)
	}

	// Journal must be removed on clean teardown.
	journals, err := ListJournals()
	if err != nil || len(journals) != 0 {
		t.Fatalf("remaining journals after teardown = (%v, %v), want empty", journals, err)
	}

	// Mandatory label must be reverted.
	afterLabel, err := ReadExplicitLabelSDDL(rwDir)
	if err != nil {
		t.Fatalf("ReadExplicitLabelSDDL after: %v", err)
	}
	if afterLabel != beforeLabel {
		t.Fatalf("label not reverted: before=%q after=%q", beforeLabel, afterLabel)
	}

	// A follow-up ungranted light run must be denied writing to the same folder.
	blockedFile := filepath.Join(rwDir, "blocked.txt")
	blockedCode, outStr := runLightHelper(t, Config{Tier: TierLight}, "write-file", blockedFile)
	if blockedCode != 42 || !strings.Contains(outStr, "ACCESS_DENIED") {
		t.Fatalf("post-teardown ungranted write: exit=%d out=%q, want 42 ACCESS_DENIED", blockedCode, outStr)
	}
}

func TestLight_MemoryCapStopsProcess(t *testing.T) {
	t.Setenv("FILEDO_STATE_DIR", t.TempDir())

	code, out := runLightHelper(t, Config{
		Tier:           TierLight,
		MaxMemoryBytes: 64 << 20,
	}, "alloc-memory", "256")
	if code != 45 || !strings.Contains(out, "MEM_CAP_HIT") || strings.Contains(out, "ALLOC_DONE") {
		t.Fatalf("memory cap did not stop process: exit=%d out=%q, want 45 MEM_CAP_HIT", code, out)
	}
}

func TestLight_MaxProcessesBlocksExtraSpawn(t *testing.T) {
	t.Setenv("FILEDO_STATE_DIR", t.TempDir())

	code, out := runLightHelper(t, Config{
		Tier:         TierLight,
		MaxProcesses: 1,
	}, "spawn-child")
	if code != 43 || !strings.Contains(out, "SPAWN_ERR=") {
		t.Fatalf("MaxProcesses=1 did not block spawn: exit=%d out=%q", code, out)
	}
}

func TestLight_ZeroLeftoverProcessesAfterStop(t *testing.T) {
	t.Setenv("FILEDO_STATE_DIR", t.TempDir())

	var r, w windows.Handle
	if err := windows.CreatePipe(&r, &w, nil, 64*1024); err != nil {
		t.Fatalf("CreatePipe: %v", err)
	}
	readFile := os.NewFile(uintptr(r), "tree-r")
	defer readFile.Close()

	info, err := LaunchLight(Config{
		Tier:         TierLight,
		MaxProcesses: 8,
	}, LaunchOptions{
		Program:  os.Args[0],
		Args:     []string{"-test.run=^TestLightHelperProcess$", "--", "spawn-tree"},
		Env:      append(os.Environ(), "FILEDO_SANDBOX_HELPER=1"),
		Stdout:   w,
		Stderr:   w,
		NoWindow: true,
	})
	_ = windows.CloseHandle(w)
	if err != nil {
		t.Fatalf("LaunchLight(spawn-tree): %v", err)
	}
	defer func() {
		_ = info.Teardown()
	}()

	lineCh := make(chan string, 1)
	go func() {
		line, _ := bufio.NewReader(readFile).ReadString('\n')
		lineCh <- strings.TrimSpace(line)
	}()

	var line string
	select {
	case line = <-lineCh:
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for READY from spawn-tree")
	}
	fields := strings.Fields(line)
	if len(fields) != 4 || fields[0] != "READY" {
		t.Fatalf("unexpected READY line: %q", line)
	}
	pidsToCheck := make([]int, 0, 3)
	for _, f := range fields[1:] {
		p, err := strconv.Atoi(f)
		if err != nil {
			t.Fatalf("parse pid %q: %v", f, err)
		}
		pidsToCheck = append(pidsToCheck, p)
	}

	active, err := JobProcessIDs(info.JobHandle)
	if err != nil {
		t.Fatalf("JobProcessIDs before stop: %v", err)
	}
	if len(active) < 3 {
		t.Fatalf("expected >= 3 active processes in job, got %d (%v)", len(active), active)
	}

	if err := TerminateJob(info.JobHandle, 1, 5*time.Second); err != nil {
		t.Fatalf("TerminateJob: %v", err)
	}
	after, err := JobProcessIDs(info.JobHandle)
	if err != nil || len(after) != 0 {
		t.Fatalf("JobProcessIDs after stop = (%v, %v), want empty", after, err)
	}
	if err := info.Teardown(); err != nil {
		t.Fatalf("Teardown: %v", err)
	}

	for _, pid := range pidsToCheck {
		if _, alive := processCreationTime(pid); alive {
			t.Fatalf("leftover process pid=%d still alive after stop", pid)
		}
	}
}

func TestLight_SweepStaleRestoresLabelOnDeadOwner(t *testing.T) {
	t.Setenv("FILEDO_STATE_DIR", t.TempDir())
	dir := labelWritableTempDir(t)
	before, err := ReadExplicitLabelSDDL(dir)
	if err != nil {
		t.Fatalf("ReadExplicitLabelSDDL before: %v", err)
	}
	if err := SetLowIntegrityLabel(dir); err != nil {
		t.Fatalf("SetLowIntegrityLabel: %v", err)
	}
	during, err := ReadExplicitLabelSDDL(dir)
	if err != nil || !strings.Contains(during, "LW") {
		t.Fatalf("expected Low-IL label on dir, got (%q, %v)", during, err)
	}
	if _, err := WriteJournal(JournalEntry{
		ID:             "light-dead-1",
		Tier:           TierLight,
		OwnerPID:       99999999,
		OwnerCreatedAt: 1,
		GrantedPaths: []JournalGrant{{
			Path:          dir,
			Mode:          AccessReadWrite.String(),
			LabelModified: true,
			OriginalLabel: before,
		}},
	}); err != nil {
		t.Fatalf("WriteJournal: %v", err)
	}

	report, err := SweepStale()
	if err != nil {
		t.Fatalf("SweepStale: %v (report=%+v)", err, report)
	}
	if report.Swept != 1 || report.RevokedPaths != 1 || report.RemovedRecords != 1 {
		t.Fatalf("unexpected SweepStale report: %+v", report)
	}
	after, err := ReadExplicitLabelSDDL(dir)
	if err != nil {
		t.Fatalf("ReadExplicitLabelSDDL after: %v", err)
	}
	if after != before {
		t.Fatalf("label not restored by SweepStale: before=%q after=%q", before, after)
	}
}
