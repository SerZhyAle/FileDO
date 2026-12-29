//go:build windows

package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const mcpJobHelperEnv = "FILEDO_TEST_MCP_JOB_HELPER"

func TestCreateMcpJobSetsBreakawayAndKillOnClose(t *testing.T) {
	job, err := createMcpJob()
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(job)

	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	if err := windows.QueryInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)), nil); err != nil {
		t.Fatalf("query job limits: %v", err)
	}
	want := uint32(windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE | windows.JOB_OBJECT_LIMIT_BREAKAWAY_OK)
	if info.BasicLimitInformation.LimitFlags != want {
		t.Fatalf("LimitFlags = %#x, want %#x", info.BasicLimitInformation.LimitFlags, want)
	}
}

func TestMcpJobHelper(t *testing.T) {
	switch os.Getenv(mcpJobHelperEnv) {
	case "":
		return
	case "sleep":
		time.Sleep(30 * time.Second)
	case "parent":
		if err := mcpJoinJob(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		normal := exec.Command(os.Args[0], "-test.run=^TestMcpJobHelper$")
		normal.Env = append(os.Environ(), mcpJobHelperEnv+"=sleep")
		if err := normal.Start(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(3)
		}
		res := struct {
			NormalPID    int    `json:"normalPid"`
			DetachedPID  int    `json:"detachedPid"`
			BreakawayErr string `json:"breakawayErr,omitempty"`
		}{NormalPID: normal.Process.Pid}
		detached := exec.Command(os.Args[0], "-test.run=^TestMcpJobHelper$")
		detached.Env = append(os.Environ(), mcpJobHelperEnv+"=sleep")
		detached.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP | windows.CREATE_BREAKAWAY_FROM_JOB}
		if err := detached.Start(); err != nil {
			res.BreakawayErr = err.Error()
			if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
				res.BreakawayErr = "access-denied: " + err.Error()
			}
		} else {
			res.DetachedPID = detached.Process.Pid
			_ = detached.Process.Release()
		}
		_ = normal.Process.Release()
		b, _ := json.Marshal(res)
		fmt.Println(string(b))
	}
	os.Exit(0)
}

func TestMcpJobKillsNormalChildAndAllowsBreakaway(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^TestMcpJobHelper$")
	cmd.Env = append(os.Environ(), mcpJobHelperEnv+"=parent")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("parent failed: %v", err)
	}
	var line string
	sc := bufio.NewScanner(strings.NewReader(string(out)))
	for sc.Scan() {
		if strings.HasPrefix(sc.Text(), "{") {
			line = sc.Text()
		}
	}
	var res struct {
		NormalPID    int    `json:"normalPid"`
		DetachedPID  int    `json:"detachedPid"`
		BreakawayErr string `json:"breakawayErr"`
	}
	if err := json.Unmarshal([]byte(line), &res); err != nil {
		t.Fatalf("parse helper output %q: %v", string(out), err)
	}

	// Normal child must terminate when the parent exits and closes the job handle.
	if h, err := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_TERMINATE, false, uint32(res.NormalPID)); err == nil {
		defer windows.CloseHandle(h)
		if s, _ := windows.WaitForSingleObject(h, 2000); s != windows.WAIT_OBJECT_0 {
			_ = windows.TerminateProcess(h, 1)
			t.Errorf("normal child %d survived mcpJoinJob exit", res.NormalPID)
		}
	}

	if res.BreakawayErr != "" {
		if strings.HasPrefix(res.BreakawayErr, "access-denied:") {
			t.Logf("outer host job forbids nested breakaway (%s); LimitFlags verified separately", res.BreakawayErr)
			return
		}
		t.Fatalf("detached breakaway child failed unexpectedly: %s", res.BreakawayErr)
	}

	h, err := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_TERMINATE, false, uint32(res.DetachedPID))
	if err != nil {
		t.Fatalf("detached child %d did not survive mcpJoinJob exit: %v", res.DetachedPID, err)
	}
	defer windows.CloseHandle(h)
	defer windows.TerminateProcess(h, 1)
	if s, _ := windows.WaitForSingleObject(h, 200); s == windows.WAIT_OBJECT_0 {
		t.Fatalf("detached child %d exited when mcpJoinJob closed", res.DetachedPID)
	}
}
