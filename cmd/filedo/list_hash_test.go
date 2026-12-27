//go:build windows

package main

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

// FILEDO-1732: --hash gives a checksum on every file row, names a locked file as
// unreadable and leaves the answer without it unchanged.
func TestListHashPerFile(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a.txt", filepath.Join("sub", "b.txt")} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("abc"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	list1 := filepath.Join(t.TempDir(), "list.txt")
	if err := os.WriteFile(list1, []byte(root+"\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	const abc = "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"

	rows := func(data map[string]interface{}) []interface{} {
		files, _ := data["files"].([]interface{})
		return files
	}
	for _, args := range [][]string{{root, "--hash"}, {"--items-from", list1, "--hash=SHA-256"},
		{filepath.Join(root, "a.txt"), "--hash"}} {
		ans, _, code := runJSONDispatch(t, append([]string{"list"}, append(args, "--json")...)...)
		files := rows(ans.Data)
		if code != 0 || ans.Data["algorithm"] != "sha256" || len(files) == 0 {
			t.Fatalf("%v: exit %d, data %#v", args, code, ans.Data)
		}
		for _, f := range files {
			if f.(map[string]interface{})["hash"] != abc {
				t.Errorf("%v: row %#v", args, f)
			}
		}
	}

	ans, _, code := runJSONDispatch(t, "list", root, "--json")
	if code != 0 || ans.Data["algorithm"] != nil || rows(ans.Data)[0].(map[string]interface{})["hash"] != nil {
		t.Fatalf("plain listing changed: %#v", ans.Data)
	}
	if _, err := parseListArgs([]string{root, "--hash", "--summary-only"}, inspectNow()); err == nil {
		t.Error("--hash with --summary-only was accepted")
	}
	if _, answered, _ := sessionList([]string{root, "--hash"}, "", nil); answered {
		t.Error("a resident process hashed")
	}

	name, err := windows.UTF16PtrFromString(filepath.Join(root, "a.txt"))
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)
	ans, _, code = runJSONDispatch(t, "list", root, "--hash=md5", "--json")
	unreadable, _ := ans.Data["unreadable"].([]interface{})
	if code == 0 || ans.Data["incomplete"] != true || ans.Data["truncated"] != false ||
		len(unreadable) != 1 || len(rows(ans.Data)) != 1 {
		t.Fatalf("locked file: exit %d, data %#v", code, ans.Data)
	}
}
