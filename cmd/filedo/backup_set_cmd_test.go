package main

import (
	"archive/zip"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
)

func writeSetFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func setZipNames(t *testing.T, path string) []string {
	t.Helper()
	zr, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	var names []string
	for _, f := range zr.File {
		if !strings.HasSuffix(f.Name, "/") {
			names = append(names, f.Name)
		}
	}
	sort.Strings(names)
	return names
}

// TestBackupSetCLI proves the three owner criteria of FILEDO-0953 on the built
// program: three folders from two roots in one command and one archive, an
// exact-place exclusion, and a restore into another user's profile.
func TestBackupSetCLI(t *testing.T) {
	dir := t.TempDir()
	// The second root lies beside the package: another drive than TEMP on a
	// machine that has two.
	here, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	other, err := os.MkdirTemp(here, "set-root-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(other) })

	oldUser := filepath.Join(dir, "Users", "old")
	newUser := filepath.Join(dir, "Users", "new")
	docs := filepath.Join(oldUser, "Docs")
	conf := filepath.Join(oldUser, "AppData", "Roaming", "tool")
	work := filepath.Join(other, "work")
	writeSetFile(t, filepath.Join(docs, "a.txt"), "alpha")
	writeSetFile(t, filepath.Join(docs, ".env"), "TOKEN=1")
	writeSetFile(t, filepath.Join(conf, "c.ini"), "conf")
	writeSetFile(t, filepath.Join(work, "state", "gone.bin"), "gone")
	writeSetFile(t, filepath.Join(work, "sub", "state", "kept.bin"), "kept")
	if err := os.MkdirAll(newUser, 0o755); err != nil {
		t.Fatal(err)
	}
	env := []string{
		"USERPROFILE=" + oldUser,
		"APPDATA=" + filepath.Join(oldUser, "AppData", "Roaming"),
		"LOCALAPPDATA=" + filepath.Join(oldUser, "AppData", "Local"),
	}
	filedo := func(want int, args ...string) string {
		t.Helper()
		out, code := runWithEnv(t, dir, env, append([]string{"backup", "set"}, args...)...)
		if code != want {
			t.Fatalf("backup set %q exit %d, want %d:\n%s", args, code, want, out)
		}
		return out
	}

	filedo(0, "create", "moving", "--add", docs, "--add", conf, "--add", work, "--exclude-path", "state")
	filedo(10, "create", "moving")
	filedo(10, "add", "moving", docs)
	filedo(11, "show", "no-such-set")
	if out := filedo(0, "list"); !strings.Contains(out, "moving  (3 item(s))") {
		t.Fatalf("list:\n%s", out)
	}

	archive := filepath.Join(dir, "moving.zip")
	filedo(0, "run", "moving", "to", archive, "--dry-run")
	if _, err := os.Stat(archive); err == nil {
		t.Fatal("a dry run wrote the archive")
	}
	if out := filedo(0, "run", "moving", "to", archive, "level", "1"); !strings.Contains(out, "looks like a secret") {
		t.Fatalf("no secret warning:\n%s", out)
	}
	want := []string{"01_Docs/a.txt", "02_tool/c.ini", "03_work/sub/state/kept.bin", "filedo-backup-set.json"}
	if got := setZipNames(t, archive); !reflect.DeepEqual(got, want) {
		t.Fatalf("archive holds %q, want %q", got, want)
	}

	filedo(0, "map", archive, "--remap-user="+newUser)
	// The third item is not under a profile; send it elsewhere too.
	moved := filepath.Join(dir, "moved-work")
	filedo(0, "restore", archive, "--remap-user", newUser, "--remap", work+"="+moved)
	for path, content := range map[string]string{
		filepath.Join(newUser, "Docs", "a.txt"):                       "alpha",
		filepath.Join(newUser, "AppData", "Roaming", "tool", "c.ini"): "conf",
		filepath.Join(moved, "sub", "state", "kept.bin"):              "kept",
	} {
		if b, err := os.ReadFile(path); err != nil || string(b) != content {
			t.Fatalf("%s = %q, %v; want %q", path, b, err, content)
		}
	}

	// A differing file is never overwritten without a decision.
	changed := filepath.Join(newUser, "Docs", "a.txt")
	writeSetFile(t, changed, "edited since")
	if out := filedo(10, "restore", archive, "--remap-user", newUser, "--only", "01_Docs", "--json"); !strings.Contains(out, `"conflict"`) || !strings.Contains(out, `"conflicts"`) {
		t.Fatalf("no structured conflict list:\n%s", out)
	}
	if b, _ := os.ReadFile(changed); string(b) != "edited since" {
		t.Fatalf("a refused restore changed the file: %q", b)
	}
	filedo(0, "restore", archive, "--remap-user", newUser, "--only", "01_Docs", "--on-conflict", "replace", "--permanent")
	if b, _ := os.ReadFile(changed); string(b) != "alpha" {
		t.Fatalf("replace left %q", b)
	}

	// A sealed set opens in the sandbox and leaves nothing behind.
	sealed := filepath.Join(dir, "sealed.fd-sec")
	filedo(0, "run", "moving", "to", sealed, "sec", "level", "0", "p:set-secret")
	filedo(0, "map", sealed, "p:set-secret")
	filedo(20, "map", sealed, "p:wrong")
	if entries, err := os.ReadDir(revealRoot(dir)); err == nil && len(entries) != 0 {
		t.Fatalf("sandbox left %d entries", len(entries))
	}

	filedo(0, "delete", "moving", "y")
	filedo(11, "show", "moving")
}

// A folder named `set` is still backed up by the words it always was.
func TestBackupSetDispatchAndRedaction(t *testing.T) {
	for _, args := range [][]string{{"set"}, {"set", "to", `E:\x`}, {"set", "sec"}} {
		if isBackupSetLine(args) {
			t.Errorf("%q was taken for a set command", args)
		}
	}
	for _, c := range []struct{ in, want []string }{
		{[]string{"backup", "set", "create", "s", "--add", `D:\a`}, []string{"backup", "set", "create", "s", "--add", `D:\a`}},
		{[]string{"backup", "set", "run", "s", "to", `E:\b`, "sec", "hunter2"}, []string{"backup", "set", "run", "s", "to", `E:\b`, "sec", "***"}},
		{[]string{"backup", "set", "restore", "a.zip", "--remap-user", "bob", "p:hunter2"}, []string{"backup", "set", "restore", "a.zip", "--remap-user", "bob", "p:***"}},
	} {
		if got := redactCredentialArgs(c.in); !reflect.DeepEqual(got, c.want) {
			t.Errorf("redact %q = %q, want %q", c.in, got, c.want)
		}
	}
}

// A restore that replaced something offers its undo, also where a file took the
// place of a folder and a folder the place of a file; one that replaced nothing
// leaves no run (FILEDO-1381).
func TestBackupSetRestore_OffersUndoOfWhatItReplaced(t *testing.T) {
	t.Setenv("FILEDO_STATE_DIR", t.TempDir())
	newFakeRecycleBackend(t)
	root, out := t.TempDir(), t.TempDir()
	at := func(rel string) string { return filepath.Join(root, "src", rel) }
	writeSetFile(t, at("same.txt"), "archive")
	writeSetFile(t, at("wasfile"), "archive file")
	writeSetFile(t, at("wasdir/in/a.txt"), "archive a")
	for _, args := range [][]string{{"create", "u", "--add", filepath.Join(root, "src")}, {"run", "u", "to", out, "--yes"}} {
		if _, raw, code := runJSONDispatch(t, append([]string{"backup", "set"}, append(args, "--json")...)...); code != 0 {
			t.Fatalf("%v: code=%d %s", args, code, raw)
		}
	}
	zips, _ := filepath.Glob(filepath.Join(out, "*.zip"))
	if len(zips) != 1 {
		t.Fatalf("archives: %v", zips)
	}
	ans, raw, code := runJSONDispatch(t, "backup", "set", "restore", zips[0], "--on-conflict", "replace", "--json")
	if code != 0 || ans.Undo != nil {
		t.Fatalf("nothing to replace: code=%d %s", code, raw)
	}
	writeSetFile(t, at("same.txt"), "mine")
	for _, p := range []string{"wasfile", "wasdir"} {
		if err := os.RemoveAll(at(p)); err != nil {
			t.Fatal(err)
		}
	}
	writeSetFile(t, at("wasfile/mine.txt"), "mine in a folder")
	writeSetFile(t, at("wasdir"), "mine as a file")

	if _, raw, code = runJSONDispatch(t, "backup", "set", "restore", zips[0], "--on-conflict", "replace", "--permanent", "--json"); code != 10 {
		t.Fatalf("a folder with files and --permanent: code=%d %s", code, raw)
	}
	ans, raw, code = runJSONDispatch(t, "backup", "set", "restore", zips[0], "--on-conflict", "replace", "--json")
	if code != 0 || ans.Undo == nil || !ans.Undo.Available || ans.Undo.RunID != 1 {
		t.Fatalf("restore: code=%d %s", code, raw)
	}
	if got, _ := os.ReadFile(at("wasdir/in/a.txt")); string(got) != "archive a" {
		t.Fatalf("the archive did not come back: %q", got)
	}
	if _, raw, code = runJSONDispatch(t, "undo", "1", "--json"); code != 0 {
		t.Fatalf("undo: code=%d %s", code, raw)
	}
	for rel, want := range map[string]string{"same.txt": "mine", "wasfile/mine.txt": "mine in a folder", "wasdir": "mine as a file"} {
		if got, _ := os.ReadFile(at(rel)); string(got) != want {
			t.Errorf("%s after undo: %q, want %q", rel, got, want)
		}
	}
	for args, want := range map[string]int{"--only=nope": 10, "": 1} {
		z := zips[0]
		if args == "" {
			z = filepath.Join(out, "bad.zip")
			writeSetFile(t, z, "not a zip")
			args = "--on-conflict=keep"
		}
		if _, raw, code = runJSONDispatch(t, "backup", "set", "restore", z, args, "--json"); code != want {
			t.Errorf("%s %s: code=%d, want %d: %s", z, args, code, want, raw)
		}
	}
}
