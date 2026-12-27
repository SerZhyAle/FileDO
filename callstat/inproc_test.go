//go:build windows

package callstat

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// FILEDO-1682: the answers a resident server gives inside its own process are
// lines of their own: a route, no process fields, no path.

func knownWords(w string) bool { return w == "exists" || w == "read-text" }

func TestInprocLinesHaveRouteAndNoProcessFields(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(EnvSwitch, "1")
	t.Setenv(EnvDir, dir)

	BecomeResident("filedo", "test", knownWords)
	const n = 100
	for range n {
		Inproc([]string{"exists", `C:\private\secret.txt`, "--password=hunter2"}, time.Now(), 0)
	}
	EndResident()

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), "calls-") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		for _, l := range strings.Split(strings.TrimSpace(string(data)), "\n") {
			if l != "" {
				lines = append(lines, l)
			}
		}
	}
	if len(lines) != n {
		t.Fatalf("lines: got %d, want %d", len(lines), n)
	}
	for _, l := range lines {
		if strings.Contains(l, "private") || strings.Contains(l, "hunter2") {
			t.Fatalf("a path or an argument reached the line: %s", l)
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatal(err)
		}
		if m["route"] != RouteInproc || m["verb"] != "exists" {
			t.Fatalf("route or verb: %s", l)
		}
		for _, k := range []string{"startMs", "pid", "parent", "process"} {
			if _, ok := m[k]; ok {
				t.Fatalf("process field %q in an in-process line: %s", k, l)
			}
		}
	}
}

func TestFullQueueDropsWithoutBlocking(t *testing.T) {
	s := &sink{ch: make(chan inprocItem, 1), stop: make(chan struct{}), done: make(chan struct{}),
		dir: t.TempDir(), program: "filedo", version: "test", known: knownWords}
	inproc.Store(s)
	t.Cleanup(func() { inproc.Store(nil) })

	finished := make(chan struct{})
	go func() {
		for range 10 {
			Inproc([]string{"exists"}, time.Now(), 0)
		}
		close(finished)
	}()
	select {
	case <-finished:
	case <-time.After(2 * time.Second):
		t.Fatal("Inproc blocked on a full queue")
	}
	if got := len(s.ch); got != 1 {
		t.Fatalf("queue holds %d lines, want 1; the rest must be dropped", got)
	}
}
