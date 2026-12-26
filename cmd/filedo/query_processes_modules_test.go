//go:build windows

package main

import (
	"context"
	"os"
	"strconv"
	"strings"
	"testing"
)

func TestQueryProcessesModules(t *testing.T) {
	pid := strconv.Itoa(os.Getpid())
	data, lines, err := queryProcesses(context.Background(), []string{"--pid", pid, "--modules"})
	if err != nil {
		t.Fatalf("queryProcesses --modules: %v", err)
	}
	items := data["processes"].([]queryProcess)
	if len(items) != 1 || len(items[0].Modules) == 0 {
		t.Fatalf("want one process with modules, got %+v", items)
	}
	for _, m := range items[0].Modules {
		if strings.EqualFold(m.Name, "kernel32.dll") {
			if m.Path == "" || m.FileVersion == "" {
				t.Errorf("kernel32.dll without path or version: %+v", m)
			}
			if !strings.Contains(strings.Join(lines, "\n"), m.Path) {
				t.Errorf("the text answer leaves out %s", m.Path)
			}
			return
		}
	}
	t.Error("kernel32.dll is not among the modules")
}

func TestQueryProcessesModulesRefused(t *testing.T) {
	// Process 4 is the Windows kernel: nobody reads its memory.
	data, _, err := queryProcesses(context.Background(), []string{"--pid", "4", "--modules"})
	if err == nil {
		t.Fatal("want an error for process 4")
	}
	if code := failureExitCode(err); code != 12 {
		t.Errorf("exit class %d, want 12 (%v)", code, err)
	}
	items := data["processes"].([]queryProcess)
	if len(items) != 1 || items[0].Modules != nil || items[0].Unverified["modules"] == "" {
		t.Errorf("want one process with a stated reason and no list, got %+v", items)
	}
}

func TestQueryProcessesModulesUsage(t *testing.T) {
	for _, args := range [][]string{
		{"--modules"},
		{"--name", "a.exe", "--modules"},
		{"--pid", "4", "--modules", "--tree"},
		{"--top", "memory", "--modules"},
		{"--pid", "4", "--modules=1"},
	} {
		if _, _, err := queryProcesses(context.Background(), args); err == nil || failureExitCode(err) != 10 {
			t.Errorf("%v: %v, want a usage error", args, err)
		}
	}
}
