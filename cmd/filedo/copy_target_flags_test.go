package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCopyTargetFlagsIntoAndTo(t *testing.T) {
	wd := manyIsolate(t)
	srcFile := filepath.Join(wd, "src", "note.txt")
	manyWrite(t, srcFile, "hello-target")
	srcDir := filepath.Join(wd, "src", "folder")
	manyWrite(t, filepath.Join(srcDir, "sub", "item.txt"), "inside-folder")
	existingFile := filepath.Join(wd, "existing.txt")
	manyWrite(t, existingFile, "existing")
	existingDir := filepath.Join(wd, "existing-dir")
	if err := os.MkdirAll(existingDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// --into --dry-run does not create folder and previews <dir>\note.txt.
	intoDry := filepath.Join(wd, "into-dry")
	ans, code := manyDispatch(t, "copy", srcFile, intoDry, "--into", "--dry-run")
	if code != 0 {
		t.Fatalf("copy --into --dry-run exit %d: %+v", code, ans)
	}
	if _, err := os.Stat(intoDry); !os.IsNotExist(err) {
		t.Fatalf("--dry-run created %s", intoDry)
	}
	rawAns, _ := json.Marshal(ans.Data)
	wantDryDst := filepath.Join(intoDry, "note.txt")
	if !strings.Contains(string(rawAns), strings.ReplaceAll(wantDryDst, `\`, `\\`)) {
		t.Fatalf("expected preview destination %s in %s", wantDryDst, string(rawAns))
	}

	// --into real run creates folder and writes <dir>\note.txt.
	if ans, code = manyDispatch(t, "copy", srcFile, intoDry, "--into"); code != 0 {
		t.Fatalf("copy --into exit %d: %+v", code, ans)
	}
	if got := manyRead(t, wantDryDst); got != "hello-target" {
		t.Fatalf("copied = %q", got)
	}

	// <src> --into <folder2> and <src> --into=<folder3>.
	into2 := filepath.Join(wd, "into-2")
	if ans, code = manyDispatch(t, "copy", srcFile, "--into", into2); code != 0 {
		t.Fatalf("copy --into <dir> exit %d: %+v", code, ans)
	}
	if got := manyRead(t, filepath.Join(into2, "note.txt")); got != "hello-target" {
		t.Fatalf("into2 copied = %q", got)
	}

	into3 := filepath.Join(wd, "into-3")
	if ans, code = manyDispatch(t, "copy", srcFile, "--into="+into3); code != 0 {
		t.Fatalf("copy --into=<dir> exit %d: %+v", code, ans)
	}
	if got := manyRead(t, filepath.Join(into3, "note.txt")); got != "hello-target" {
		t.Fatalf("into3 copied = %q", got)
	}

	// Folder source with --into nests under its own basename.
	intoDir := filepath.Join(wd, "into-dir")
	if ans, code = manyDispatch(t, "copy", srcDir, intoDir, "--into"); code != 0 {
		t.Fatalf("copy dir --into exit %d: %+v", code, ans)
	}
	if got := manyRead(t, filepath.Join(intoDir, "folder", "sub", "item.txt")); got != "inside-folder" {
		t.Fatalf("nested folder copy = %q", got)
	}

	// --to exact path forms.
	to1 := filepath.Join(wd, "exact-1.txt")
	if ans, code = manyDispatch(t, "copy", srcFile, to1, "--to"); code != 0 {
		t.Fatalf("copy --to exit %d: %+v", code, ans)
	}
	if got := manyRead(t, to1); got != "hello-target" {
		t.Fatalf("to1 = %q", got)
	}

	to2 := filepath.Join(wd, "exact-2.txt")
	if ans, code = manyDispatch(t, "copy", srcFile, "--to", to2); code != 0 {
		t.Fatalf("copy --to <path> exit %d: %+v", code, ans)
	}
	if got := manyRead(t, to2); got != "hello-target" {
		t.Fatalf("to2 = %q", got)
	}

	to3 := filepath.Join(wd, "exact-3.txt")
	if ans, code = manyDispatch(t, "copy", srcFile, "--to="+to3); code != 0 {
		t.Fatalf("copy --to=<path> exit %d: %+v", code, ans)
	}
	if got := manyRead(t, to3); got != "hello-target" {
		t.Fatalf("to3 = %q", got)
	}

	// --map-from refusal with --into / --to.
	manifest := filepath.Join(wd, "map.jsonl")
	row, _ := json.Marshal(map[string]string{"src": srcFile, "dst": filepath.Join(wd, "m.txt")})
	manyWrite(t, manifest, string(row)+"\n")

	refusals := []struct {
		name string
		args []string
		want string
	}{
		{"into+to", []string{"copy", srcFile, intoDry, "--into", "--to"}, "--to"},
		{"into-existing-file", []string{"copy", srcFile, existingFile, "--into"}, "--to"},
		{"to-existing-folder", []string{"copy", srcFile, existingDir, "--to"}, "--into"},
		{"to-trailing-slash", []string{"copy", srcFile, to1 + `\`, "--to"}, "--into"},
		{"to-drive-root", []string{"copy", srcFile, `D:\`, "--to"}, "--into"},
		{"to-multi-source", []string{"copy", srcFile, existingFile, to1, "--to"}, "--into"},
		{"to-wildcard", []string{"copy", filepath.Join(wd, "src", "*.txt"), to1, "--to"}, "--into"},
		{"into-map-from", []string{"copy", "--map-from", manifest, "--into"}, "--map-from"},
		{"to-map-from", []string{"copy", "--map-from", manifest, "--to"}, "--map-from"},
	}
	for _, tc := range refusals {
		ans, code := manyDispatch(t, tc.args...)
		if code != 10 {
			t.Errorf("%s: exit=%d, want 10 (ans=%+v)", tc.name, code, ans)
			continue
		}
		if !strings.Contains(ans.Message, tc.want) {
			t.Errorf("%s: message=%q missing %q", tc.name, ans.Message, tc.want)
		}
	}
}
