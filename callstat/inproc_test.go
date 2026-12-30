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

func readCallstatLines(t *testing.T, dir string) []string {
	t.Helper()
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
	return lines
}

func TestEngineInprocUsesEngineRoute(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(EnvSwitch, "1")
	t.Setenv(EnvDir, dir)

	BecomeResident("filedo", "test", knownWords)
	EngineInproc([]string{"exists", `C:\private\file.txt`}, time.Now(), 0)
	EndResident()

	lines := readCallstatLines(t, dir)
	if len(lines) != 1 {
		t.Fatalf("lines: got %d, want 1", len(lines))
	}
	if strings.Contains(lines[0], "private") {
		t.Fatalf("path leaked: %s", lines[0])
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &m); err != nil {
		t.Fatal(err)
	}
	if m["route"] != RouteEngine || m["verb"] != "exists" {
		t.Fatalf("unexpected engine line: %s", lines[0])
	}
}

func TestMCPCallstatLinesAndPrivacy(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(EnvSwitch, "1")
	t.Setenv(EnvDir, dir)

	BecomeResident("filedo", "test", knownWords)
	now := time.Now()
	// In-process MCP call carries verb + tool + action + client.
	MCP(MCPCall{
		Tool:          "exists",
		Action:        "check",
		Client:        "claude-code",
		ClientVersion: "2.1.0",
		Args:          []string{"exists", `C:\Private\secret.txt`, "--password=hunter2"},
		Started:       now,
		Exit:          0,
	})
	// Child/server-only MCP call omits verb/options.
	MCP(MCPCall{
		Tool:          "os_query",
		Action:        "ports",
		Client:        "@scope/client",
		ClientVersion: "1.0.0-beta",
		Started:       now,
		Exit:          1,
	})
	// Bad tool name is dropped completely.
	MCP(MCPCall{
		Tool:    `C:\Private\bad.exe`,
		Action:  "run",
		Client:  "claude-code",
		Started: now,
		Exit:    1,
	})
	// Bad action and Windows path / control-char client/version are stripped.
	MCP(MCPCall{
		Tool:          "os_query",
		Action:        `..\secret\bad`,
		Client:        `C:\Users\me\agent.exe`,
		ClientVersion: "1.0\nsecret",
		Started:       now,
		Exit:          1,
	})
	EndResident()

	lines := readCallstatLines(t, dir)
	if len(lines) != 3 {
		t.Fatalf("lines: got %d, want 3: %v", len(lines), lines)
	}
	for _, l := range lines {
		for _, forbidden := range []string{"Private", "secret", "hunter2", "agent.exe"} {
			if strings.Contains(l, forbidden) {
				t.Fatalf("privacy leak (%q) in line: %s", forbidden, l)
			}
		}
	}

	var first, second, third map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &first); err != nil {
		t.Fatal(err)
	}
	if first["route"] != RouteMCP || first["tool"] != "exists" || first["action"] != "check" ||
		first["verb"] != "exists" || first["client"] != "claude-code" || first["clientVersion"] != "2.1.0" || first["exit"] != float64(0) {
		t.Fatalf("first line mismatch: %s", lines[0])
	}

	if err := json.Unmarshal([]byte(lines[1]), &second); err != nil {
		t.Fatal(err)
	}
	if second["route"] != RouteMCP || second["tool"] != "os_query" || second["action"] != "ports" ||
		second["client"] != "@scope/client" || second["clientVersion"] != "1.0.0-beta" || second["exit"] != float64(1) {
		t.Fatalf("second line mismatch: %s", lines[1])
	}
	if _, hasVerb := second["verb"]; hasVerb {
		t.Fatalf("child MCP line must omit verb: %s", lines[1])
	}

	if err := json.Unmarshal([]byte(lines[2]), &third); err != nil {
		t.Fatal(err)
	}
	if third["route"] != RouteMCP || third["tool"] != "os_query" {
		t.Fatalf("third line mismatch: %s", lines[2])
	}
	for _, k := range []string{"action", "client", "clientVersion", "verb"} {
		if _, ok := third[k]; ok {
			t.Fatalf("expected %q stripped in third line: %s", k, lines[2])
		}
	}
}
