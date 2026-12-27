//go:build windows

package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestList_RootUnreadableAndReasonCode(t *testing.T) {
	t.Setenv("FILEDO_STATE_DIR", t.TempDir())
	root := t.TempDir()
	child := filepath.Join(root, "locked")
	if err := os.MkdirAll(child, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "ok.txt"), []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Clean listing reports rootUnreadable = false.
	clean, rawClean, codeClean := runJSONDispatch(t, "list", root, "--full-walk", "nohist", "--json")
	if codeClean != 0 || clean.Data["incomplete"] != false || clean.Data["rootUnreadable"] != false {
		t.Fatalf("clean list: code=%d raw=%s", codeClean, rawClean)
	}

	savedReadDir := inspectReadDir
	t.Cleanup(func() { inspectReadDir = savedReadDir })

	// Denied child keeps rootUnreadable = false and reports reasonCode = "permission".
	inspectReadDir = func(name string) ([]fs.DirEntry, error) {
		if filepath.Clean(name) == filepath.Clean(child) {
			return nil, &os.PathError{Op: "open", Path: name, Err: syscall.ERROR_ACCESS_DENIED}
		}
		return os.ReadDir(name)
	}
	childAns, childRaw, childCode := runJSONDispatch(t, "list", root, "--full-walk", "nohist", "--json")
	if childCode != 12 || childAns.Data["incomplete"] != true || childAns.Data["rootUnreadable"] != false {
		t.Fatalf("child denied: code=%d raw=%s", childCode, childRaw)
	}
	unrChild := childAns.Data["unreadable"].([]interface{})
	if len(unrChild) != 1 || unrChild[0].(map[string]interface{})["reasonCode"] != "permission" {
		t.Errorf("child denied unreadable = %v, want single permission entry", unrChild)
	}

	// Denied root sets rootUnreadable = true and reports reasonCode = "permission".
	inspectReadDir = func(name string) ([]fs.DirEntry, error) {
		if filepath.Clean(name) == filepath.Clean(root) {
			return nil, &os.PathError{Op: "open", Path: name, Err: syscall.ERROR_ACCESS_DENIED}
		}
		return os.ReadDir(name)
	}
	rootAns, rootRaw, rootCode := runJSONDispatch(t, "list", root, "--full-walk", "nohist", "--json")
	if rootCode != 12 || rootAns.Data["incomplete"] != true || rootAns.Data["rootUnreadable"] != true {
		t.Fatalf("root denied: code=%d raw=%s", rootCode, rootRaw)
	}
	unrRoot := rootAns.Data["unreadable"].([]interface{})
	if len(unrRoot) != 1 || unrRoot[0].(map[string]interface{})["reasonCode"] != "permission" {
		t.Errorf("root denied unreadable = %v, want single permission entry", unrRoot)
	}

	// Network failure on root sets rootUnreadable = true, reasonCode = "network", exit 15.
	inspectReadDir = func(name string) ([]fs.DirEntry, error) {
		if filepath.Clean(name) == filepath.Clean(root) {
			return nil, &os.PathError{Op: "open", Path: name, Err: errBadNetPath}
		}
		return os.ReadDir(name)
	}
	netAns, netRaw, netCode := runJSONDispatch(t, "list", root, "--full-walk", "nohist", "--json")
	if netCode != 15 || netAns.Data["incomplete"] != true || netAns.Data["rootUnreadable"] != true {
		t.Fatalf("root network error: code=%d raw=%s", netCode, netRaw)
	}
	unrNet := netAns.Data["unreadable"].([]interface{})
	if len(unrNet) != 1 || unrNet[0].(map[string]interface{})["reasonCode"] != "network" {
		t.Errorf("root network unreadable = %v, want single network entry", unrNet)
	}

	// Multi-root listing where only a child folder is denied keeps rootUnreadable = false.
	other := t.TempDir()
	inspectReadDir = func(name string) ([]fs.DirEntry, error) {
		if filepath.Clean(name) == filepath.Clean(child) {
			return nil, &os.PathError{Op: "open", Path: name, Err: syscall.ERROR_ACCESS_DENIED}
		}
		return os.ReadDir(name)
	}
	manyAns, manyRaw, manyCode := runJSONDispatch(t, "list", root, other, "--full-walk", "nohist", "--json")
	if manyCode != 12 || manyAns.Data["incomplete"] != true || manyAns.Data["rootUnreadable"] != false {
		t.Fatalf("multi-root child denied: code=%d raw=%s", manyCode, manyRaw)
	}
}
