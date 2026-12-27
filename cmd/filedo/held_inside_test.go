package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"

	"filedo/vdisk"
)

// A folder with an open file in it was refused as "access denied" or with a
// bare shell code, and the file was not named (FILEDO-0996).
func TestFolderWithAnOpenFileNamesTheFile(t *testing.T) {
	for _, share := range []uint32{0, windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE} {
		wd := t.TempDir()
		src, held := filepath.Join(wd, "src"), filepath.Join(wd, "src", "sub", "held.txt")
		if err := os.MkdirAll(filepath.Dir(held), 0o755); err != nil {
			t.Fatal(err)
		}
		for _, f := range []string{held, filepath.Join(src, "a.txt")} {
			if err := os.WriteFile(f, []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		p, _ := windows.UTF16PtrFromString(held)
		h, err := windows.CreateFile(p, windows.GENERIC_READ|windows.GENERIC_WRITE, share, nil, windows.OPEN_EXISTING, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, args := range [][]string{
			{"move", src, filepath.Join(wd, "new"), "--yes"},
			{"delete", src, "--yes"},
		} {
			out, code := run(t, wd, append(args, "--json", "nohist")...)
			if code != 2 || !strings.Contains(out, `"reason":"file-in-use"`) || !strings.Contains(out, `held.txt`) {
				t.Errorf("%s with sharing %d: exit %d, want 2 and the file named\n%s", args[0], share, code, out)
			}
		}
		windows.CloseHandle(h)
		if out, code := run(t, wd, "move", src, filepath.Join(wd, "new"), "--yes", "--json", "nohist"); code != 0 {
			t.Errorf("the closed file still blocks the move: exit %d\n%s", code, out)
		}
	}
}

func TestFirstHeldInsideIsEmptyWhenNothingIsOpen(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("x"), 0o444); err != nil {
		t.Fatal(err)
	}
	if got := firstHeldInside(dir); got != "" {
		t.Errorf("%s is said to be open", got)
	}
}

// A damaged zip was reported as missing by `archive`, and a zip another
// program held was reported as damaged by `restore` (FILEDO-0995).
func TestZipThatDoesNotOpenIsJudgedByItsBytes(t *testing.T) {
	wd := t.TempDir()
	good, bad := filepath.Join(wd, "good.zip"), filepath.Join(wd, "bad.zip")
	if err := os.WriteFile(filepath.Join(wd, "f.txt"), []byte("some text"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, code := run(t, wd, "archive", "f.txt", "to", good); code != 0 {
		t.Fatalf("archive: exit %d\n%s", code, out)
	}
	b, err := os.ReadFile(good)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bad, b[:len(b)/2], 0o644); err != nil {
		t.Fatal(err)
	}
	verbs := func(zip string) [][]string {
		return [][]string{
			{"archive", "test", zip}, {"archive", "list", zip},
			{"archive", "extract", zip, "to", filepath.Join(wd, "x")}, {"restore", zip, "to", filepath.Join(wd, "r"), "y"},
		}
	}
	check := func(zip string, code int, reason string) {
		t.Helper()
		for _, args := range verbs(zip) {
			out, got := run(t, wd, append(args, "--json", "nohist")...)
			reason := reason
			if reason == "target-missing" && len(args) > 1 && args[1] == "extract" {
				reason = reasonArchiveMissing
			}
			if got != code || !strings.Contains(out, `"reason":"`+reason+`"`) || !strings.Contains(out, `"hint"`) {
				t.Errorf("%s %s of %s: exit %d, want %d, %s and a hint\n%s", args[0], args[1], filepath.Base(zip), got, code, reason, out)
			}
		}
	}
	check(bad, 1, "defect")
	check(filepath.Join(wd, "none.zip"), 11, "target-missing")

	p, _ := windows.UTF16PtrFromString(good)
	h, err := windows.CreateFile(p, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	check(good, 11, "file-in-use")
	windows.CloseHandle(h)
}

// A container list that does not parse said only that a character was invalid
// (FILEDO-0997). `vd add` starts a new one and keeps the old beside it.
func TestDamagedContainerListIsKeptAndReplacedByAdd(t *testing.T) {
	state, dir := t.TempDir(), t.TempDir()
	t.Setenv("FILEDO_STATE_DIR", state)
	path, list := filepath.Join(dir, "work.fdd"), filepath.Join(state, vdRegistryFile)
	c, err := vdisk.Create(context.Background(), vdisk.CreateOptions{Path: path, LogicalSize: 1 << 20, ClusterShift: 16})
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	if err := os.WriteFile(list, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := vdList(); err == nil || !strings.Contains(err.Error(), "filedo vd add") {
		t.Errorf("the list answers %v, want the next step", err)
	}
	if b, _ := os.ReadFile(list); string(b) != "{broken" {
		t.Errorf("reading changed the list to %q", b)
	}
	if err := vdAdd([]string{path}); err != nil {
		t.Fatal(err)
	}
	if got := vdResolve("work"); got != path {
		t.Errorf("work resolves to %q", got)
	}
	kept, _ := filepath.Glob(list + ".corrupt-*")
	if len(kept) != 1 {
		t.Fatalf("kept %v, want one file", kept)
	}
	if b, _ := os.ReadFile(kept[0]); string(b) != "{broken" {
		t.Errorf("the kept list holds %q", b)
	}
}

// A search ended by --max-matches now and then called itself stopped, exit 2:
// the walk reports every early end as a stop.
func TestFindTextEndedByItsLimitIsDone(t *testing.T) {
	dir := t.TempDir()
	for i := 0; i < 12; i++ {
		sub := filepath.Join(dir, "d"+string(rune('a'+i)))
		if err := os.Mkdir(sub, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(sub, "f.txt"), []byte("word\nword\nword\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 100; i++ {
		if ans, raw, code := runJSONDispatch(t, "find-text", dir, "--pattern", "word", "--max-matches", "2", "--json"); code != 0 || ans.Data["truncated"] != true {
			t.Fatalf("run %d: exit %d, want 0 and truncated\n%s", i, code, raw)
		}
	}
}
