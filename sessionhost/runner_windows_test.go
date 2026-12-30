//go:build windows

package sessionhost

import (
	"bufio"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestProcessRunner_EnvStripAllowAndLineage(t *testing.T) {
	prof := helperProfile("env-dump", ProtocolRawStdio)
	baseEnv := []string{
		"KEEP_INHERITED=hello-user",
		"STRIP_ME=should-be-removed",
		"strip_me=case-insensitive-remove",
		"LOG_LEVEL=info",
		"FILEDO_SESSION_ID=stale-parent",
		"FILEDO_SESSION_DEPTH=9",
	}
	overrides := map[string]string{
		helperEnvVar:       "env-dump",
		"ALLOWED_OVERRIDE": "from-override",
		"LOG_LEVEL":        "debug",
		"NOT_ALLOWED":      "must-be-dropped",
	}
	env := BuildProcessEnv(baseEnv, prof, overrides, "sess-child-1", 2)

	runner, err := StartProcess(ProcessConfig{
		Program: os.Args[0],
		Args:    prof.Args,
		Env:     env,
	})
	if err != nil {
		t.Fatalf("StartProcess: %v", err)
	}
	defer runner.Close()

	got := map[string]string{}
	sc := bufio.NewScanner(runner.Stdout())
	for sc.Scan() {
		line := sc.Text()
		eq := strings.IndexByte(line, '=')
		if eq <= 0 {
			continue
		}
		got[line[:eq]] = line[eq+1:]
	}

	select {
	case <-runner.Done():
	case <-time.After(3 * time.Second):
		_ = runner.TerminateTree(1, time.Second)
		t.Fatal("env-dump did not exit in time")
	}

	code, exited, err := runner.ExitStatus()
	if !exited || err != nil || code != 0 {
		t.Fatalf("unexpected exit: exited=%v code=%d err=%v", exited, code, err)
	}
	if got["KEEP_INHERITED"] != "hello-user" {
		t.Fatalf("expected KEEP_INHERITED=hello-user, got %q", got["KEEP_INHERITED"])
	}
	if _, exists := got["STRIP_ME"]; exists {
		t.Fatalf("expected STRIP_ME to be stripped, got %q", got["STRIP_ME"])
	}
	if _, exists := got["strip_me"]; exists {
		t.Fatalf("expected strip_me to be stripped, got %q", got["strip_me"])
	}
	if got["ALLOWED_OVERRIDE"] != "from-override" {
		t.Fatalf("expected ALLOWED_OVERRIDE=from-override, got %q", got["ALLOWED_OVERRIDE"])
	}
	if got["LOG_LEVEL"] != "debug" {
		t.Fatalf("expected LOG_LEVEL=debug, got %q", got["LOG_LEVEL"])
	}
	if _, exists := got["NOT_ALLOWED"]; exists {
		t.Fatalf("expected NOT_ALLOWED to be dropped, got %q", got["NOT_ALLOWED"])
	}
	if got[EnvSessionID] != "sess-child-1" {
		t.Fatalf("expected %s=sess-child-1, got %q", EnvSessionID, got[EnvSessionID])
	}
	if got[EnvSessionDepth] != "2" {
		t.Fatalf("expected %s=2, got %q", EnvSessionDepth, got[EnvSessionDepth])
	}
}

func TestProcessRunner_TerminateTreeKillsGrandchildLeavesSiblingAlive(t *testing.T) {
	targetProf := helperProfile("spawn-grandchild", ProtocolRawStdio)
	targetEnv := append(os.Environ(), helperEnvVar+"=spawn-grandchild")
	target, err := StartProcess(ProcessConfig{
		Program: os.Args[0],
		Args:    targetProf.Args,
		Env:     targetEnv,
	})
	if err != nil {
		t.Fatalf("StartProcess target: %v", err)
	}
	defer target.Close()

	siblingProf := helperProfile("sibling-polite", ProtocolRawStdio)
	siblingEnv := append(os.Environ(), helperEnvVar+"=sibling-polite")
	sibling, err := StartProcess(ProcessConfig{
		Program: os.Args[0],
		Args:    siblingProf.Args,
		Env:     siblingEnv,
	})
	if err != nil {
		_ = target.TerminateTree(1, time.Second)
		t.Fatalf("StartProcess sibling: %v", err)
	}
	defer sibling.Close()

	var childPID, grandchildPID uint32
	tsc := bufio.NewScanner(target.Stdout())
	for tsc.Scan() {
		line := tsc.Text()
		if after, ok := strings.CutPrefix(line, "CHILD_PID="); ok {
			v, _ := strconv.ParseUint(after, 10, 32)
			childPID = uint32(v)
		} else if after, ok := strings.CutPrefix(line, "GRANDCHILD_PID="); ok {
			v, _ := strconv.ParseUint(after, 10, 32)
			grandchildPID = uint32(v)
		}
		if childPID > 0 && grandchildPID > 0 {
			break
		}
	}
	if childPID == 0 || grandchildPID == 0 {
		_ = target.TerminateTree(1, time.Second)
		_ = sibling.TerminateTree(1, time.Second)
		t.Fatalf("failed to read child/grandchild PIDs: child=%d grandchild=%d", childPID, grandchildPID)
	}

	ssc := bufio.NewScanner(sibling.Stdout())
	if !ssc.Scan() || !strings.HasPrefix(ssc.Text(), "SIBLING_PID=") {
		_ = target.TerminateTree(1, time.Second)
		_ = sibling.TerminateTree(1, time.Second)
		t.Fatal("sibling did not emit SIBLING_PID")
	}
	siblingPID := uint32(sibling.PID())

	if !isProcessAlive(childPID) || !isProcessAlive(grandchildPID) || !isProcessAlive(siblingPID) {
		_ = target.TerminateTree(1, time.Second)
		_ = sibling.TerminateTree(1, time.Second)
		t.Fatalf("expected all processes alive before kill: child=%v grandchild=%v sibling=%v",
			isProcessAlive(childPID), isProcessAlive(grandchildPID), isProcessAlive(siblingPID))
	}

	if err := target.TerminateTree(1, 2*time.Second); err != nil {
		t.Fatalf("TerminateTree: %v", err)
	}
	if !waitProcessDead(childPID, 2*time.Second) {
		t.Fatalf("child PID %d still alive after TerminateTree", childPID)
	}
	if !waitProcessDead(grandchildPID, 2*time.Second) {
		t.Fatalf("grandchild PID %d still alive after TerminateTree", grandchildPID)
	}
	if !isProcessAlive(siblingPID) {
		t.Fatalf("sibling PID %d was killed unexpectedly", siblingPID)
	}

	// Prove sibling remains responsive and exits cleanly on stdin EOF.
	if _, err := sibling.Stdin().Write([]byte("ping\n")); err != nil {
		t.Fatalf("write sibling stdin: %v", err)
	}
	if !ssc.Scan() || ssc.Text() != "SIBLING_ECHO:ping" {
		t.Fatalf("unexpected sibling echo: %q", ssc.Text())
	}
	_ = sibling.CloseStdin()
	select {
	case <-sibling.Done():
	case <-time.After(2 * time.Second):
		_ = sibling.TerminateTree(1, time.Second)
		t.Fatal("sibling did not exit cleanly after CloseStdin")
	}
}
