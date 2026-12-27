//go:build windows

package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func pipeItems(t *testing.T, content string) {
	t.Helper()
	saved := itemsStdin
	t.Cleanup(func() { itemsStdin = saved })
	itemsStdin = strings.NewReader(content)
}

func TestItemsFromStdin_EveryVerb(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	a := filepath.Join(work, "a.txt")
	if err := os.WriteFile(a, []byte("alpha\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(work, "made")
	copied := filepath.Join(work, "copied")
	moved := filepath.Join(work, "moved")
	for _, d := range []string{copied, moved} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	run := func(list string, args ...string) machineAnswer {
		t.Helper()
		pipeItems(t, list)
		ans, raw, code := runJSONDispatch(t, args...)
		if code != 0 {
			t.Fatalf("%v: code=%d raw=%s", args, code, raw)
		}
		return ans
	}

	mk := run("\xEF\xBB\xBF"+dir+"\r\n\r\n", "mkdir", "--items-from", "-", "--json")
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		t.Fatalf("mkdir did not create %s: %v", dir, err)
	}
	if mk.Undo == nil || !mk.Undo.Available {
		t.Fatalf("mkdir from stdin recorded no undo run")
	}
	run(a+"\n", "exists", "--items-from=-", "--json")
	run(work+"\n", "list", "--items-from", "-", "--json")
	run(a+"\n", "read-text", "--items-from", "-", "--json")
	run(a+"\n", "hash", "--items-from", "-", "--json")
	run(a+"\n", "copy", "--items-from", "-", copied, "--json")
	in := filepath.Join(copied, "a.txt")
	if _, err := os.Stat(in); err != nil {
		t.Fatalf("copy from stdin: %v", err)
	}
	run(in+"\n", "move", "--items-from", "-", moved, "--yes", "--json")
	out := filepath.Join(moved, "a.txt")
	if _, err := os.Stat(out); err != nil {
		t.Fatalf("move from stdin: %v", err)
	}
	del := run(out+"\n", "delete", "--items-from", "-", "--yes", "--json")
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Fatalf("delete from stdin left %s: %v", out, err)
	}
	if del.Undo == nil || !del.Undo.Available {
		t.Fatalf("delete from stdin recorded no undo run")
	}
}

func TestItemsFromStdin_Refusals(t *testing.T) {
	setupUndoTestEnv(t)
	for name, content := range map[string]string{
		"empty":   "",
		"utf16":   "\xFF\xFEa\x00",
		"invalid": "a\x80b\n",
		"nul":     "a\x00b\n",
		"toobig":  strings.Repeat("x", itemsFileMaxBytes+1),
	} {
		pipeItems(t, content)
		_, raw, code := runJSONDispatch(t, "exists", "--items-from", "-", "--json")
		if code != 10 {
			t.Errorf("%s: code=%d, want 10; raw=%.400s", name, code, raw)
		}
	}

	savedIn, savedTTY := itemsStdin, itemsStdinIsTerminal
	t.Cleanup(func() { itemsStdin, itemsStdinIsTerminal = savedIn, savedTTY })
	itemsStdin = io.Reader(os.Stdin)
	itemsStdinIsTerminal = func() bool { return true }
	_, raw, code := runJSONDispatch(t, "exists", "--items-from", "-", "--json")
	if code != 10 || !strings.Contains(raw, "interactive console") {
		t.Errorf("terminal stdin: code=%d, want 10; raw=%s", code, raw)
	}
}

func TestItemsFromStdin_ChainPreflightLeavesStdin(t *testing.T) {
	pipeItems(t, "unread")
	orig := []string{"delete", "--items-from", "-"}
	_, synth, placeholder, err := expandChainStepItems(1, orig, orig, make([]bool, len(orig)))
	if err != nil {
		t.Fatal(err)
	}
	if len(synth) != 2 || synth[1] != chainPlaceholderArg || !placeholder[1] {
		t.Fatalf("synth=%v placeholder=%v", synth, placeholder)
	}
	if left, _ := io.ReadAll(itemsStdin); string(left) != "unread" {
		t.Fatalf("preflight read standard input; left %q", left)
	}
}
