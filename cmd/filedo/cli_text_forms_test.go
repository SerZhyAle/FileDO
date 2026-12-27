//go:build windows

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"

	"filedo/statedir"
)

func TestForgivingReplaceTextInlineOldNew(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	newFakeRecycleBackend(t)

	dir := t.TempDir()
	t.Chdir(dir)

	// Happy path with CRLF + UTF-8 BOM preservation.
	target := filepath.Join(dir, "doc.txt")
	bom := []byte{0xEF, 0xBB, 0xBF}
	orig := append(append([]byte{}, bom...), []byte("alpha = OLD\r\nbeta = keep\r\n")...)
	if err := os.WriteFile(target, orig, 0o644); err != nil {
		t.Fatal(err)
	}
	ans, raw, code := runJSONDispatch(t, "replace-text", target, "--old", "OLD", "--new", "NEW", "--json")
	if code != 0 || ans.Command != "replace-text" || ans.Numbers["replacements"] != float64(1) {
		t.Fatalf("inline --old/--new failed: code=%d cmd=%q raw=%s", code, ans.Command, raw)
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	want := append(append([]byte{}, bom...), []byte("alpha = NEW\r\nbeta = keep\r\n")...)
	if !bytes.Equal(got, want) {
		t.Fatalf("bytes mismatch:\ngot : %q\nwant: %q", got, want)
	}

	// Alias `replace` and `--old=`/`--new=` syntax.
	ans, raw, code = runJSONDispatch(t, "replace", target, "--old=NEW", "--new=FINAL", "--json")
	if code != 0 || ans.Command != "replace-text" {
		t.Fatalf("replace --old=/--new= failed: code=%d cmd=%q raw=%s", code, ans.Command, raw)
	}
	got, _ = os.ReadFile(target)
	if !strings.Contains(string(got), "alpha = FINAL\r\n") {
		t.Fatalf("expected FINAL, got %q", got)
	}

	// Values matching existing filenames in CWD stay literal inline text.
	literalTarget := filepath.Join(dir, "lit.txt")
	if err := os.WriteFile(filepath.Join(dir, "old.txt"), []byte("FILE_OLD_CONTENT"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "new.txt"), []byte("FILE_NEW_CONTENT"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(literalTarget, []byte("name is old.txt here\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ans, raw, code = runJSONDispatch(t, "replace-text", literalTarget, "--old", "old.txt", "--new", "new.txt", "--json")
	if code != 0 || ans.Command != "replace-text" {
		t.Fatalf("literal filename replacement failed: code=%d raw=%s", code, raw)
	}
	got, _ = os.ReadFile(literalTarget)
	if string(got) != "name is new.txt here\n" {
		t.Fatalf("expected literal replacement, got %q", got)
	}

	// Mixed forms: --old + --new-file, --old-file + --new, --insert-after + --new, --append + --new, --regex.
	mixTarget := filepath.Join(dir, "mix.txt")
	newValFile := filepath.Join(dir, "newval.txt")
	oldValFile := filepath.Join(dir, "oldval.txt")
	if err := os.WriteFile(mixTarget, []byte("one\ntwo\nnum-42\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newValFile, []byte("ONE"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(oldValFile, []byte("two"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, raw, code := runJSONDispatch(t, "replace-text", mixTarget, "--old", "one", "--new-file", newValFile, "--json"); code != 0 {
		t.Fatalf("--old + --new-file failed: code=%d raw=%s", code, raw)
	}
	if _, raw, code := runJSONDispatch(t, "replace-text", mixTarget, "--old-file", oldValFile, "--new", "TWO", "--json"); code != 0 {
		t.Fatalf("--old-file + --new failed: code=%d raw=%s", code, raw)
	}
	if _, raw, code := runJSONDispatch(t, "replace-text", mixTarget, "--insert-after", "ONE", "--new", "MID", "--json"); code != 0 {
		t.Fatalf("--insert-after + --new failed: code=%d raw=%s", code, raw)
	}
	if _, raw, code := runJSONDispatch(t, "replace-text", mixTarget, "--append", "--new", "END", "--json"); code != 0 {
		t.Fatalf("--append + --new failed: code=%d raw=%s", code, raw)
	}
	if _, raw, code := runJSONDispatch(t, "replace-text", mixTarget, "--old", `num-\d+`, "--new", "NUM", "--regex", "--json"); code != 0 {
		t.Fatalf("--regex inline failed: code=%d raw=%s", code, raw)
	}
	got, _ = os.ReadFile(mixTarget)
	if string(got) != "ONE\nMID\nTWO\nNUM\nEND\n" {
		t.Fatalf("mixed forms result = %q, want %q", got, "ONE\nMID\nTWO\nNUM\nEND\n")
	}

	// Empty --new "" deletes text, respecting shrink and empty guards.
	delTarget := filepath.Join(dir, "del.txt")
	longBody := strings.Repeat("x", 80)
	if err := os.WriteFile(delTarget, []byte(longBody), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, raw, code := runJSONDispatch(t, "replace-text", delTarget, "--old", longBody, "--new", "", "--json"); code == 0 {
		t.Fatalf("expected empty-result guard refusal, got code=0 raw=%s", raw)
	}
	if got, _ = os.ReadFile(delTarget); string(got) != longBody {
		t.Fatalf("file modified despite empty-result refusal: %q", got)
	}
	if _, raw, code := runJSONDispatch(t, "replace-text", delTarget, "--old", longBody, "--new", "", "--allow-empty", "--allow-shrink", "--json"); code != 0 {
		t.Fatalf("empty replacement with --allow-empty --allow-shrink failed: code=%d raw=%s", code, raw)
	}
	if got, _ = os.ReadFile(delTarget); len(got) != 0 {
		t.Fatalf("expected empty file, got %q", got)
	}

	// Shrink guard without --allow-shrink.
	shrinkTarget := filepath.Join(dir, "shrink.txt")
	big := "KEEP" + strings.Repeat("A", 80)
	if err := os.WriteFile(shrinkTarget, []byte(big), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, raw, code := runJSONDispatch(t, "replace-text", shrinkTarget, "--old", strings.Repeat("A", 80), "--new", "", "--json"); code == 0 {
		t.Fatalf("expected shrink guard refusal, got code=0 raw=%s", raw)
	}

	// --expect mismatch leaves file untouched.
	expectTarget := filepath.Join(dir, "exp.txt")
	if err := os.WriteFile(expectTarget, []byte("dup dup\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, raw, code := runJSONDispatch(t, "replace-text", expectTarget, "--old", "dup", "--new", "one", "--expect", "5", "--json"); code != 10 {
		t.Fatalf("expected exit 10 on --expect mismatch, got code=%d raw=%s", code, raw)
	}
	if got, _ = os.ReadFile(expectTarget); string(got) != "dup dup\n" {
		t.Fatalf("file modified despite --expect mismatch: %q", got)
	}

	// Binary file guard unchanged.
	binTarget := filepath.Join(dir, "bin.dat")
	if err := os.WriteFile(binTarget, []byte{0x00, 0x01, 'A', 'B', 'C'}, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, raw, code := runJSONDispatch(t, "replace-text", binTarget, "--old", "ABC", "--new", "XYZ", "--json"); code == 0 {
		t.Fatalf("expected binary guard refusal, got code=0 raw=%s", raw)
	}

	// Conflicting and invalid inline combinations return exit 10.
	for _, bad := range [][]string{
		{"replace-text", expectTarget, "--old", "dup", "--old-file", oldValFile, "--new", "x", "--json"},
		{"replace-text", expectTarget, "--old", "dup", "--new", "x", "--new-file", newValFile, "--json"},
		{"replace-text", expectTarget, "--old", "", "--new", "x", "--json"},
		{"replace-text", expectTarget, "--append", "--new", "", "--json"},
		{"replace-text", expectTarget, "--insert-after", "dup", "--new", "", "--json"},
	} {
		if _, raw, code := runJSONDispatch(t, bad...); code != 10 {
			t.Errorf("%v: exit %d, want 10 (raw=%s)", bad, code, raw)
		}
	}
}

func TestForgivingReplaceTextInlinePairs(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	newFakeRecycleBackend(t)

	dir := t.TempDir()
	t.Chdir(dir)

	// Canonical file vs inline JSON array parity.
	fCanon := filepath.Join(dir, "canon.txt")
	fInline := filepath.Join(dir, "inline.txt")
	initial := "foo = 1\r\nbar = 2\r\n"
	pairsJSON := `[{"old":"foo","new":"FOO"},{"old":"bar","new":"BAR"}]`
	pairsPath := filepath.Join(dir, "pairs.json")
	if err := os.WriteFile(fCanon, []byte(initial), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fInline, []byte(initial), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pairsPath, []byte(pairsJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	canonAns, canonRaw, code := runJSONDispatch(t, "replace-text", fCanon, "--pairs", pairsPath, "--no-undo", "--json")
	if code != 0 || canonAns.Command != "replace-text" {
		t.Fatalf("canonical --pairs file failed: code=%d raw=%s", code, canonRaw)
	}
	inlineAns, inlineRaw, code := runJSONDispatch(t, "replace-text", fInline, "--pairs", pairsJSON, "--no-undo", "--json")
	if code != 0 || inlineAns.Command != "replace-text" {
		t.Fatalf("inline --pairs array failed: code=%d raw=%s", code, inlineRaw)
	}
	if !reflect.DeepEqual(inlineAns.Numbers, canonAns.Numbers) {
		t.Errorf("numbers differ: inline=%v canon=%v", inlineAns.Numbers, canonAns.Numbers)
	}
	gotCanon, _ := os.ReadFile(fCanon)
	gotInline, _ := os.ReadFile(fInline)
	if !bytes.Equal(gotInline, gotCanon) || string(gotInline) != "FOO = 1\r\nBAR = 2\r\n" {
		t.Fatalf("bytes differ: inline=%q canon=%q", gotInline, gotCanon)
	}

	// Wrapper object {"pairs":[...]}.
	fWrap := filepath.Join(dir, "wrap.txt")
	if err := os.WriteFile(fWrap, []byte("alpha beta\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, raw, code := runJSONDispatch(t, "replace-text", fWrap, "--pairs", `{"pairs":[{"old":"alpha","new":"ALPHA"}]}`, "--no-undo", "--json"); code != 0 {
		t.Fatalf("wrapper inline --pairs failed: code=%d raw=%s", code, raw)
	}
	if got, _ := os.ReadFile(fWrap); string(got) != "ALPHA beta\r\n" {
		t.Fatalf("wrapper result = %q", got)
	}

	// Single pair object {"old":...,"new":...}.
	fSingle := filepath.Join(dir, "single.txt")
	if err := os.WriteFile(fSingle, []byte("hello world\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, raw, code := runJSONDispatch(t, "replace-text", fSingle, "--pairs", `{"old":"hello","new":"hi"}`, "--no-undo", "--json"); code != 0 {
		t.Fatalf("single-object inline --pairs failed: code=%d raw=%s", code, raw)
	}
	if got, _ := os.ReadFile(fSingle); string(got) != "hi world\n" {
		t.Fatalf("single-object result = %q", got)
	}

	// Real file whose name starts with `[` still takes precedence over inline JSON.
	bracketName := filepath.Join(dir, "[pairs].json")
	if err := os.WriteFile(bracketName, []byte(`[{"old":"hi","new":"HELLO"}]`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, raw, code := runJSONDispatch(t, "replace-text", fSingle, "--pairs", bracketName, "--no-undo", "--json"); code != 0 {
		t.Fatalf("bracket-named file --pairs failed: code=%d raw=%s", code, raw)
	}
	if got, _ := os.ReadFile(fSingle); string(got) != "HELLO world\n" {
		t.Fatalf("bracket-named file result = %q", got)
	}

	// Malformed inline JSON returns exit 10 naming both possibilities and leaves target untouched.
	for _, badJSON := range []string{
		`[{"old":`,
		`{"bad":`,
		`{}`,
		`{"foo":"bar"}`,
		`[]`,
	} {
		_, raw, code := runJSONDispatch(t, "replace-text", fSingle, "--pairs", badJSON, "--no-undo", "--json")
		if code != 10 {
			t.Errorf("bad inline %q: exit %d, want 10 (raw=%s)", badJSON, code, raw)
		}
		if !strings.Contains(raw, "inline") {
			t.Errorf("bad inline %q: refusal should mention inline JSON: %s", badJSON, raw)
		}
	}
	if got, _ := os.ReadFile(fSingle); string(got) != "HELLO world\n" {
		t.Fatalf("file modified despite malformed inline JSON: %q", got)
	}

	// Missing non-JSON pairs path returns exit 11 naming both possibilities.
	_, raw, code := runJSONDispatch(t, "replace-text", fSingle, "--pairs", filepath.Join(dir, "missing.json"), "--no-undo", "--json")
	if code != 11 || !strings.Contains(raw, "neither an existing file nor inline JSON") {
		t.Fatalf("missing pairs file: code=%d raw=%s", code, raw)
	}

	// Safety guards unchanged with inline --pairs.
	fGuard := filepath.Join(dir, "guard.txt")
	longBody := strings.Repeat("Z", 80)
	if err := os.WriteFile(fGuard, []byte("x"+longBody), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, raw, code := runJSONDispatch(t, "replace-text", fGuard, "--pairs", `[{"old":"x","new":"y","expect":3}]`, "--no-undo", "--json"); code != 10 {
		t.Fatalf("inline --pairs per-pair expect mismatch: code=%d raw=%s", code, raw)
	}
	if _, raw, code := runJSONDispatch(t, "replace-text", fGuard, "--pairs", `[{"old":"x","new":"y"}]`, "--expect", "2", "--no-undo", "--json"); code != 10 {
		t.Fatalf("inline --pairs CLI --expect mismatch: code=%d raw=%s", code, raw)
	}
	if _, raw, code := runJSONDispatch(t, "replace-text", fGuard, "--pairs", `[{"old":"`+longBody+`","new":""}]`, "--no-undo", "--json"); code == 0 {
		t.Fatalf("inline --pairs shrink guard failed: code=%d raw=%s", code, raw)
	}
	binFile := filepath.Join(dir, "bin.dat")
	if err := os.WriteFile(binFile, []byte{0x00, 0x01, 'A', 'B'}, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, raw, code := runJSONDispatch(t, "replace-text", binFile, "--pairs", `[{"old":"AB","new":"CD"}]`, "--no-undo", "--json"); code == 0 {
		t.Fatalf("inline --pairs binary guard failed: code=%d raw=%s", code, raw)
	}
}

func TestForgivingFindTextPositionalPattern(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	dir1 := t.TempDir()
	dir2 := t.TempDir()
	f1 := filepath.Join(dir1, "a.txt")
	if err := os.WriteFile(f1, []byte("hello NeedleToken\nitem-42\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir2, "b.txt"), []byte("second needletoken\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	canon, rawCanon, code := runJSONDispatch(t, "find-text", dir1, "--pattern", "NeedleToken", "--json")
	if code != 0 || canon.Command != "find-text" {
		t.Fatalf("canonical find-text failed: code=%d raw=%s", code, rawCanon)
	}

	pos, rawPos, code := runJSONDispatch(t, "find-text", dir1, "NeedleToken", "--json")
	if code != 0 || pos.Command != "find-text" {
		t.Fatalf("positional find-text failed: code=%d raw=%s", code, rawPos)
	}
	if pos.Numbers["matchCount"] != canon.Numbers["matchCount"] ||
		pos.Numbers["matchedFiles"] != canon.Numbers["matchedFiles"] ||
		pos.Data["pattern"] != canon.Data["pattern"] ||
		!reflect.DeepEqual(pos.Data["matches"], canon.Data["matches"]) {
		t.Fatalf("positional output differs from canonical:\npos  =%s\ncanon=%s", rawPos, rawCanon)
	}

	// Single file target and aliases.
	for _, verb := range []string{"find-text", "find", "search"} {
		ans, raw, code := runJSONDispatch(t, verb, f1, "NeedleToken", "--json")
		if code != 0 || ans.Command != "find-text" || ans.Numbers["matchCount"] != float64(1) {
			t.Errorf("%s <file> <pattern>: code=%d cmd=%q raw=%s", verb, code, ans.Command, raw)
		}
	}

	// Multi-path with trailing positional pattern and flags.
	ans, raw, code := runJSONDispatch(t, "find-text", dir1, dir2, "needletoken", "--ignore-case", "--json")
	if code != 0 || ans.Numbers["matchCount"] != float64(2) || ans.Numbers["matchedFiles"] != float64(2) {
		t.Fatalf("multi-path positional --ignore-case failed: code=%d raw=%s", code, raw)
	}
	ans, raw, code = runJSONDispatch(t, "find-text", dir1, `item-\d+`, "--regex", "--json")
	if code != 0 || ans.Numbers["matchCount"] != float64(1) {
		t.Fatalf("positional --regex failed: code=%d raw=%s", code, raw)
	}

	// Ambiguous/invalid cases stay exit 10.
	missingDir := filepath.Join(dir1, "does-not-exist")
	for _, bad := range [][]string{
		{"find-text", dir1, dir2, "--json"},
		{"find-text", missingDir, "NeedleToken", "--json"},
		{"find-text", dir1, "", "--json"},
		{"find-text", dir1, `\\.\PhysicalDrive99`, "--json"},
	} {
		_, raw, code := runJSONDispatch(t, bad...)
		if code != 10 {
			t.Errorf("%v: exit %d, want 10 (raw=%s)", bad, code, raw)
		}
	}
}

func TestForgivingListSingleFile(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	dir := t.TempDir()
	filePath := filepath.Join(dir, "sample.txt")
	body := []byte("hello world")
	if err := os.WriteFile(filePath, body, 0o644); err != nil {
		t.Fatal(err)
	}
	hiddenPath := filepath.Join(dir, "hidden.txt")
	if err := os.WriteFile(hiddenPath, []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	namePtr, err := syscall.UTF16PtrFromString(hiddenPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.SetFileAttributes(namePtr, syscall.FILE_ATTRIBUTE_HIDDEN); err != nil {
		t.Fatal(err)
	}

	for _, verb := range []string{"list", "ls", "dir"} {
		ans, raw, code := runJSONDispatch(t, verb, filePath, "--json")
		if code != 0 || ans.Command != "list" {
			t.Fatalf("%s <file> failed: code=%d cmd=%q raw=%s", verb, code, ans.Command, raw)
		}
		if ans.Numbers["matchedFiles"] != float64(1) ||
			ans.Numbers["shownFiles"] != float64(1) ||
			ans.Numbers["scannedFiles"] != float64(1) ||
			ans.Numbers["scannedFolders"] != float64(0) ||
			ans.Numbers["matchedBytes"] != float64(len(body)) {
			t.Errorf("%s <file> unexpected numbers: %v", verb, ans.Numbers)
		}
		gotRoot, _ := ans.Data["root"].(string)
		if gotRoot != dir {
			t.Errorf("%s <file> root=%q, want %q", verb, gotRoot, dir)
		}
		files, ok := ans.Data["files"].([]interface{})
		if !ok || len(files) != 1 {
			t.Fatalf("%s <file> files=%v, want 1 entry", verb, ans.Data["files"])
		}
		entry := files[0].(map[string]interface{})
		if entry["path"] != "sample.txt" || filepath.Join(gotRoot, entry["path"].(string)) != filePath {
			t.Errorf("%s <file> entry=%v, want sample.txt under %q", verb, entry, dir)
		}
	}

	// --type all places the entry under data.entries.
	ans, raw, code := runJSONDispatch(t, "list", filePath, "--type", "all", "--json")
	if code != 0 || ans.Numbers["matchedFiles"] != float64(1) {
		t.Fatalf("--type all on file failed: code=%d raw=%s", code, raw)
	}
	if entries, ok := ans.Data["entries"].([]interface{}); !ok || len(entries) != 1 {
		t.Fatalf("--type all entries=%v, want 1 entry", ans.Data["entries"])
	}

	// Compatible filters match or filter out the single file cleanly.
	if ans, raw, code := runJSONDispatch(t, "list", filePath, "--name", "*.txt", "--min-size", "5", "--json"); code != 0 || ans.Numbers["matchedFiles"] != float64(1) {
		t.Errorf("matching filter failed: code=%d raw=%s", code, raw)
	}
	if ans, raw, code := runJSONDispatch(t, "list", filePath, "--name", "*.log", "--json"); code != 0 || ans.Numbers["matchedFiles"] != float64(0) {
		t.Errorf("non-matching --name failed: code=%d raw=%s", code, raw)
	}
	if ans, raw, code := runJSONDispatch(t, "list", filePath, "--min-size", "100", "--json"); code != 0 || ans.Numbers["matchedFiles"] != float64(0) {
		t.Errorf("non-matching --min-size failed: code=%d raw=%s", code, raw)
	}
	if ans, raw, code := runJSONDispatch(t, "list", hiddenPath, "--exclude-hidden", "--json"); code != 0 || ans.Numbers["matchedFiles"] != float64(0) {
		t.Errorf("--exclude-hidden on hidden file failed: code=%d raw=%s", code, raw)
	}

	// Directory-only options refuse with exit 10.
	for _, bad := range [][]string{
		{"list", filePath, "--dirs", "--json"},
		{"list", filePath, "--type", "dir", "--json"},
		{"list", filePath, "--depth", "1", "--json"},
		{"list", filePath, "--exclude-dir", "foo", "--json"},
		{"list", filePath, "--exclude-file", "*.txt", "--json"},
		{"list", filePath, "--keep-dir", "foo", "--json"},
	} {
		if _, raw, code := runJSONDispatch(t, bad...); code != 10 {
			t.Errorf("%v: exit %d, want 10 (raw=%s)", bad, code, raw)
		}
	}

	// Folder listing, missing target (exit 11), and raw device (exit 10) unchanged.
	if ans, raw, code := runJSONDispatch(t, "list", dir, "--full-walk", "--json"); code != 0 || ans.Numbers["matchedFiles"] != float64(2) {
		t.Errorf("folder list failed: code=%d raw=%s", code, raw)
	}
	if _, raw, code := runJSONDispatch(t, "list", filepath.Join(dir, "missing.txt"), "--json"); code != 11 {
		t.Errorf("missing file: exit %d, want 11 (raw=%s)", code, raw)
	}
	if _, raw, code := runJSONDispatch(t, "list", `\\.\PhysicalDrive99`, "--json"); code != 10 {
		t.Errorf("raw device: exit %d, want 10 (raw=%s)", code, raw)
	}
}
