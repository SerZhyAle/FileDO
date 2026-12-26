//go:build windows

package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"

	"filedo/statedir"
)

func encodeUTF16Bytes(s string, bom bool, bigEndian bool) []byte {
	units := utf16.Encode([]rune(s))
	offset := 0
	if bom {
		offset = 2
	}
	out := make([]byte, offset+len(units)*2)
	if bom {
		if bigEndian {
			out[0], out[1] = 0xFE, 0xFF
		} else {
			out[0], out[1] = 0xFF, 0xFE
		}
	}
	for i, u := range units {
		if bigEndian {
			binary.BigEndian.PutUint16(out[offset+i*2:], u)
		} else {
			binary.LittleEndian.PutUint16(out[offset+i*2:], u)
		}
	}
	return out
}

// TestText_ReplaceRefusesSplattedNohist (FILEDO-0488): PowerShell passes a string splatted with @name one
// character per argument. The trailing one-letter targets must be refused as usage (exit 10) and not read
// as drive letters, while the bare word, a drive list and a two-letter pair still parse as before.
func TestText_ReplaceRefusesSplattedNohist(t *testing.T) {
	base := []string{"friction.txt", "--old-file", "before.txt", "--new-file", "after.txt", "--expect", "1", "--dry-run"}
	with := func(extra ...string) []string {
		return append(append([]string{}, base...), extra...)
	}

	for _, splat := range [][]string{
		with("n", "o", "h", "i", "s", "t"),
		with("n", "o", "_", "h", "i", "s", "t", "o", "r", "y"),
	} {
		_, err := parseReplaceTextArgs(splat)
		if err == nil {
			t.Fatalf("splatted word %v was accepted; the letters would be read as drives", splat[len(base):])
		}
		if code := failureExitCode(err); code != 10 {
			t.Fatalf("splatted word %v: exit code %d, want 10 (usage): %v", splat[len(base):], code, err)
		}
		if !strings.Contains(err.Error(), `"n" "o"`) {
			t.Fatalf("splatted word %v: message does not name the letters: %v", splat[len(base):], err)
		}
	}

	for _, tc := range []struct {
		name    string
		args    []string
		targets []string
	}{
		{"bare word", with("nohist"), []string{"friction.txt"}},
		{"drive list", with("c", "d"), []string{"friction.txt", "c", "d"}},
		{"two letters", with("n", "o"), []string{"friction.txt", "n", "o"}},
	} {
		opts, err := parseReplaceTextArgs(tc.args)
		if err != nil {
			t.Fatalf("%s: refused: %v", tc.name, err)
		}
		if strings.Join(opts.targets, "|") != strings.Join(tc.targets, "|") {
			t.Fatalf("%s: targets %q, want %q", tc.name, opts.targets, tc.targets)
		}
	}
}

func TestText_ReplaceCRLFAndCyrillicByteExact(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	newFakeRecycleBackend(t)

	dir := t.TempDir()
	target := filepath.Join(dir, "notes.txt")
	oldFile := filepath.Join(dir, "old.txt")
	newFile := filepath.Join(dir, "new.txt")

	orig := "Привет, мир!\r\nСтрока два: старое значение\r\nСтрока три — не трогать\r\n"
	want := "Привет, мир!\r\nСтрока два: новое значение\r\nСтрока три — не трогать\r\n"
	if err := os.WriteFile(target, []byte(orig), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(oldFile, []byte("Строка два: старое значение"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newFile, []byte("Строка два: новое значение"), 0o644); err != nil {
		t.Fatal(err)
	}

	ans, raw, code := runJSONDispatch(t, "replace-text", target, "--old-file", oldFile, "--new-file", newFile, "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("code=%d status=%s raw=%s", code, ans.Status, raw)
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, []byte(want)) {
		t.Fatalf("bytes differ:\ngot : %q\nwant: %q", string(got), want)
	}
}

func TestText_ReplacePreservesBOMAndUTF16(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	newFakeRecycleBackend(t)

	dir := t.TempDir()
	oldFile := filepath.Join(dir, "old.txt")
	newFile := filepath.Join(dir, "new.txt")
	// Put a UTF-8 BOM on --old-file and --new-file to ensure input BOMs are stripped cleanly.
	if err := os.WriteFile(oldFile, append([]byte{0xEF, 0xBB, 0xBF}, []byte("старое")...), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newFile, append([]byte{0xEF, 0xBB, 0xBF}, []byte("новое")...), 0o644); err != nil {
		t.Fatal(err)
	}

	utf8BOMFile := filepath.Join(dir, "u8bom.txt")
	if err := os.WriteFile(utf8BOMFile, append([]byte{0xEF, 0xBB, 0xBF}, []byte("A\r\nстарое\r\nB")...), 0o644); err != nil {
		t.Fatal(err)
	}
	utf16LEFile := filepath.Join(dir, "u16le.txt")
	if err := os.WriteFile(utf16LEFile, encodeUTF16Bytes("A\r\nстарое\r\nB", true, false), 0o644); err != nil {
		t.Fatal(err)
	}
	utf16BEFile := filepath.Join(dir, "u16be.txt")
	if err := os.WriteFile(utf16BEFile, encodeUTF16Bytes("A\r\nстарое\r\nB", true, true), 0o644); err != nil {
		t.Fatal(err)
	}

	ans, raw, code := runJSONDispatch(t, "replace-text", utf8BOMFile, utf16LEFile, utf16BEFile, "--old-file", oldFile, "--new-file", newFile, "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("code=%d status=%s raw=%s", code, ans.Status, raw)
	}

	gotU8, _ := os.ReadFile(utf8BOMFile)
	wantU8 := append([]byte{0xEF, 0xBB, 0xBF}, []byte("A\r\nновое\r\nB")...)
	if !bytes.Equal(gotU8, wantU8) {
		t.Fatalf("UTF-8 BOM mismatch: got %x want %x", gotU8, wantU8)
	}

	got16LE, _ := os.ReadFile(utf16LEFile)
	want16LE := encodeUTF16Bytes("A\r\nновое\r\nB", true, false)
	if !bytes.Equal(got16LE, want16LE) {
		t.Fatalf("UTF-16LE mismatch: got %x want %x", got16LE, want16LE)
	}

	got16BE, _ := os.ReadFile(utf16BEFile)
	want16BE := encodeUTF16Bytes("A\r\nновое\r\nB", true, true)
	if !bytes.Equal(got16BE, want16BE) {
		t.Fatalf("UTF-16BE mismatch: got %x want %x", got16BE, want16BE)
	}
}

func TestText_ReplaceCrossEOLMatchingAndMixedPreservation(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	newFakeRecycleBackend(t)

	dir := t.TempDir()
	// LF old/new applied to a CRLF file preserves CRLF and no trailing newline.
	crlfTarget := filepath.Join(dir, "crlf.txt")
	if err := os.WriteFile(crlfTarget, []byte("head\r\nline1\r\nline2\r\ntail"), 0o644); err != nil {
		t.Fatal(err)
	}
	oldLF := filepath.Join(dir, "old_lf.txt")
	newLF := filepath.Join(dir, "new_lf.txt")
	if err := os.WriteFile(oldLF, []byte("line1\nline2"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newLF, []byte("LINE1\nLINE2"), 0o644); err != nil {
		t.Fatal(err)
	}
	ans, raw, code := runJSONDispatch(t, "replace-text", crlfTarget, "--old-file", oldLF, "--new-file", newLF, "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("crlf replace failed: %s", raw)
	}
	gotCRLF, _ := os.ReadFile(crlfTarget)
	if string(gotCRLF) != "head\r\nLINE1\r\nLINE2\r\ntail" {
		t.Fatalf("got %q", string(gotCRLF))
	}

	// Untouched lines in a mixed-EOL file keep their exact original line endings.
	mixedTarget := filepath.Join(dir, "mixed.txt")
	if err := os.WriteFile(mixedTarget, []byte("keep-crlf\r\nedit-me\nkeep-lf\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	oldSingle := filepath.Join(dir, "old_single.txt")
	newSingle := filepath.Join(dir, "new_single.txt")
	if err := os.WriteFile(oldSingle, []byte("edit-me"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newSingle, []byte("edited"), 0o644); err != nil {
		t.Fatal(err)
	}
	ans, raw, code = runJSONDispatch(t, "replace-text", mixedTarget, "--old-file", oldSingle, "--new-file", newSingle, "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("mixed replace failed: %s", raw)
	}
	gotMixed, _ := os.ReadFile(mixedTarget)
	if string(gotMixed) != "keep-crlf\r\nedited\nkeep-lf\n" {
		t.Fatalf("mixed EOLs corrupted: got %q", string(gotMixed))
	}
}

func TestText_ReplaceCountMismatchRefusesAndNamesLines(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	newFakeRecycleBackend(t)

	dir := t.TempDir()
	dupTarget := filepath.Join(dir, "dup.txt")
	orig := "alpha\ntarget\nbeta\ngamma\ntarget\nomega\n"
	if err := os.WriteFile(dupTarget, []byte(orig), 0o644); err != nil {
		t.Fatal(err)
	}
	oldFile := filepath.Join(dir, "old.txt")
	newFile := filepath.Join(dir, "new.txt")
	if err := os.WriteFile(oldFile, []byte("target"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newFile, []byte("UPDATED"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Default expect 1 refuses when found twice and names lines 2 and 5.
	ans, raw, code := runJSONDispatch(t, "replace-text", dupTarget, "--old-file", oldFile, "--new-file", newFile, "--json")
	if code != 10 || ans.Status != "refused" || ans.Reason != reasonCountMismatch {
		t.Fatalf("want refused count-mismatch exit 10, got code=%d status=%s reason=%s raw=%s", code, ans.Status, ans.Reason, raw)
	}
	if !strings.Contains(ans.Message, "2, 5") {
		t.Fatalf("message did not name lines 2 and 5: %q", ans.Message)
	}
	gotAfterRefuse, _ := os.ReadFile(dupTarget)
	if string(gotAfterRefuse) != orig {
		t.Fatal("refused replace-text modified the file")
	}

	// --expect 3 also refuses when found 2 times.
	ans, raw, code = runJSONDispatch(t, "replace-text", dupTarget, "--old-file", oldFile, "--new-file", newFile, "--expect", "3", "--json")
	if code != 10 || ans.Reason != reasonCountMismatch {
		t.Fatalf("expect 3: got code=%d raw=%s", code, raw)
	}

	// --expect all with missing text refuses (0 matches).
	missingOld := filepath.Join(dir, "missing.txt")
	if err := os.WriteFile(missingOld, []byte("not-present"), 0o644); err != nil {
		t.Fatal(err)
	}
	ans, raw, code = runJSONDispatch(t, "replace-text", dupTarget, "--old-file", missingOld, "--new-file", newFile, "--expect", "all", "--json")
	if code != 10 || ans.Reason != reasonCountMismatch {
		t.Fatalf("expect all missing: got code=%d raw=%s", code, raw)
	}

	// --expect all succeeds when present 2 times.
	ans, raw, code = runJSONDispatch(t, "replace-text", dupTarget, "--old-file", oldFile, "--new-file", newFile, "--expect", "all", "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("expect all failed: %s", raw)
	}
	gotUpdated, _ := os.ReadFile(dupTarget)
	if string(gotUpdated) != "alpha\nUPDATED\nbeta\ngamma\nUPDATED\nomega\n" {
		t.Fatalf("unexpected content: %q", string(gotUpdated))
	}
}

func TestText_ReplaceTenFilesAtomicAllOrNothing(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	newFakeRecycleBackend(t)

	dir := t.TempDir()
	var targets []string
	originals := make(map[string][]byte)
	for i := 1; i <= 10; i++ {
		p := filepath.Join(dir, fmt.Sprintf("f%02d.txt", i))
		content := fmt.Sprintf("header-%02d\r\nfirst-token\r\nsecond-token\r\n", i)
		if i == 10 {
			// File 10 lacks second-token so the entire 10-file batch must abort untouched.
			content = fmt.Sprintf("header-%02d\r\nfirst-token\r\nother-line\r\n", i)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		targets = append(targets, p)
		originals[p] = []byte(content)
	}

	pairsFile := filepath.Join(dir, "pairs.json")
	pairsJSON := `[{"old":"first-token","new":"FIRST-OK"},{"old":"second-token","new":"SECOND-OK"}]`
	if err := os.WriteFile(pairsFile, []byte(pairsJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	args := append([]string{"replace-text"}, targets...)
	args = append(args, "--pairs", pairsFile, "--json")
	ans, raw, code := runJSONDispatch(t, args...)
	if code != 10 || ans.Status != "refused" || ans.Reason != reasonCountMismatch {
		t.Fatalf("expected atomic refusal, got code=%d raw=%s", code, raw)
	}

	for _, p := range targets {
		got, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, originals[p]) {
			t.Fatalf("file %s changed despite atomic refusal: got %q want %q", p, string(got), string(originals[p]))
		}
		if _, perr := os.Lstat(p + ".filedo-partial"); perr == nil {
			t.Fatalf("leftover partial beside %s", p)
		}
	}
}

func TestText_ReplacePairsFormatsAndSequentialOrder(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	newFakeRecycleBackend(t)

	dir := t.TempDir()
	target := filepath.Join(dir, "seq.txt")
	if err := os.WriteFile(target, []byte("stepA\nstepC\nstepC\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	oldPart := filepath.Join(dir, "p_old.txt")
	newPart := filepath.Join(dir, "p_new.txt")
	if err := os.WriteFile(oldPart, []byte("stepB"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newPart, []byte("stepB-done"), 0o644); err != nil {
		t.Fatal(err)
	}

	pairsFile := filepath.Join(dir, "pairs_obj.json")
	// Include UTF-8 BOM, wrapper object {"pairs":...}, sequential chain stepA->stepB->stepB-done, and per-pair expect 2.
	body := `{"pairs":[{"old":"stepA","new":"stepB"},{"oldFile":"p_old.txt","newFile":"p_new.txt"},{"old":"stepC","new":"stepC-done","expect":2}]}`
	if err := os.WriteFile(pairsFile, append([]byte{0xEF, 0xBB, 0xBF}, []byte(body)...), 0o644); err != nil {
		t.Fatal(err)
	}

	ans, raw, code := runJSONDispatch(t, "replace-text", target, "--pairs", pairsFile, "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("pairs object failed: %s", raw)
	}
	got, _ := os.ReadFile(target)
	if string(got) != "stepB-done\nstepC-done\nstepC-done\n" {
		t.Fatalf("got %q", string(got))
	}
}

func TestText_ReplaceDryRunWritesNothing(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	newFakeRecycleBackend(t)

	dir := t.TempDir()
	target := filepath.Join(dir, "cfg.ini")
	orig := "mode=old\r\nport=8080\r\n"
	if err := os.WriteFile(target, []byte(orig), 0o644); err != nil {
		t.Fatal(err)
	}
	oldFile := filepath.Join(dir, "old.txt")
	newFile := filepath.Join(dir, "new.txt")
	if err := os.WriteFile(oldFile, []byte("mode=old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newFile, []byte("mode=new"), 0o644); err != nil {
		t.Fatal(err)
	}

	ans, raw, code := runJSONDispatch(t, "replace-text", target, "--old-file", oldFile, "--new-file", newFile, "--dry-run", "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("dry-run failed: %s", raw)
	}
	if ans.Data["dryRun"] != true {
		t.Fatalf("expected dryRun=true in %s", raw)
	}
	filesJSON, _ := json.Marshal(ans.Data["files"])
	if !strings.Contains(string(filesJSON), "mode=old") || !strings.Contains(string(filesJSON), "mode=new") {
		t.Fatalf("dry-run preview missing before/after lines: %s", string(filesJSON))
	}
	got, _ := os.ReadFile(target)
	if string(got) != orig {
		t.Fatal("dry-run modified file on disk")
	}
}

func TestText_ReplaceEmptyAndShrinkRefusals(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	newFakeRecycleBackend(t)

	dir := t.TempDir()
	emptyNew := filepath.Join(dir, "empty_new.txt")
	if err := os.WriteFile(emptyNew, nil, 0o644); err != nil {
		t.Fatal(err)
	}

	// Emptying a non-empty file is refused unless --allow-empty is passed.
	fEmpty := filepath.Join(dir, "to_empty.txt")
	if err := os.WriteFile(fEmpty, []byte("whole-content"), 0o644); err != nil {
		t.Fatal(err)
	}
	oldAll := filepath.Join(dir, "old_all.txt")
	if err := os.WriteFile(oldAll, []byte("whole-content"), 0o644); err != nil {
		t.Fatal(err)
	}
	ans, raw, code := runJSONDispatch(t, "replace-text", fEmpty, "--old-file", oldAll, "--new-file", emptyNew, "--json")
	if code != 10 || ans.Reason != reasonEmptyResultRefused {
		t.Fatalf("expected empty-result-refused, got code=%d raw=%s", code, raw)
	}
	got, _ := os.ReadFile(fEmpty)
	if string(got) != "whole-content" {
		t.Fatal("file changed on empty refusal")
	}
	ans, raw, code = runJSONDispatch(t, "replace-text", fEmpty, "--old-file", oldAll, "--new-file", emptyNew, "--allow-empty", "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("--allow-empty failed: %s", raw)
	}
	got, _ = os.ReadFile(fEmpty)
	if len(got) != 0 {
		t.Fatalf("expected empty file, got %q", string(got))
	}

	// Shrinking a >=32 B file by >50% is refused unless --allow-shrink or higher --max-shrink is passed.
	fShrink := filepath.Join(dir, "shrink.txt")
	bigBlock := strings.Repeat("abcdefghij", 6) // 60 bytes
	if err := os.WriteFile(fShrink, []byte("keep\n"+bigBlock), 0o644); err != nil {
		t.Fatal(err)
	}
	oldBig := filepath.Join(dir, "old_big.txt")
	newSmall := filepath.Join(dir, "new_small.txt")
	if err := os.WriteFile(oldBig, []byte(bigBlock), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newSmall, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	ans, raw, code = runJSONDispatch(t, "replace-text", fShrink, "--old-file", oldBig, "--new-file", newSmall, "--json")
	if code != 10 || ans.Reason != reasonShrinkRefused {
		t.Fatalf("expected shrink-refused, got code=%d raw=%s", code, raw)
	}
	ans, raw, code = runJSONDispatch(t, "replace-text", fShrink, "--old-file", oldBig, "--new-file", newSmall, "--allow-shrink", "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("--allow-shrink failed: %s", raw)
	}
	got, _ = os.ReadFile(fShrink)
	if string(got) != "keep\nx" {
		t.Fatalf("got %q", string(got))
	}
}

func TestText_ReplaceRefusesBinaryDocumentsPicturesAndInvalidUTF8(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	newFakeRecycleBackend(t)

	dir := t.TempDir()
	oldFile := filepath.Join(dir, "old.txt")
	newFile := filepath.Join(dir, "new.txt")
	if err := os.WriteFile(oldFile, []byte("PDF"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newFile, []byte("TXT"), 0o644); err != nil {
		t.Fatal(err)
	}

	pdfFile := filepath.Join(dir, "doc.dat")
	if err := os.WriteFile(pdfFile, []byte("%PDF-1.7\nPDF body\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	pngFile := filepath.Join(dir, "img.png")
	if err := os.WriteFile(pngFile, []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1A, '\n', 'P', 'D', 'F'}, 0o644); err != nil {
		t.Fatal(err)
	}
	nulFile := filepath.Join(dir, "nul.txt")
	if err := os.WriteFile(nulFile, []byte("PDF\x00rest"), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, bf := range []string{pdfFile, pngFile, nulFile} {
		ans, raw, code := runJSONDispatch(t, "replace-text", bf, "--old-file", oldFile, "--new-file", newFile, "--json")
		if code != 10 || ans.Reason != reasonBinaryFile {
			t.Fatalf("%s: expected binary-file exit 10, got code=%d raw=%s", bf, code, raw)
		}
	}

	// Invalid UTF-8 bytes without --encoding are refused cleanly.
	cp1251File := filepath.Join(dir, "cp1251.txt")
	// "Привет мир" in Windows-1251: CF F0 E8 E2 E5 F2 20 EC E8 F0
	cp1251Orig := []byte{0xCF, 0xF0, 0xE8, 0xE2, 0xE5, 0xF2, ' ', 0xEC, 0xE8, 0xF0, '\r', '\n'}
	if err := os.WriteFile(cp1251File, cp1251Orig, 0o644); err != nil {
		t.Fatal(err)
	}
	oldCyr := filepath.Join(dir, "old_cyr.txt")
	newCyr := filepath.Join(dir, "new_cyr.txt")
	if err := os.WriteFile(oldCyr, []byte("мир"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newCyr, []byte("Одесса"), 0o644); err != nil {
		t.Fatal(err)
	}
	ans, raw, code := runJSONDispatch(t, "replace-text", cp1251File, "--old-file", oldCyr, "--new-file", newCyr, "--json")
	if code != 10 || ans.Reason != reasonEncodingRefused {
		t.Fatalf("expected encoding-refused without --encoding, got code=%d raw=%s", code, raw)
	}

	// Unencodable emoji in windows-1251 is refused without modifying the file.
	emojiNew := filepath.Join(dir, "emoji_new.txt")
	if err := os.WriteFile(emojiNew, []byte("🚀"), 0o644); err != nil {
		t.Fatal(err)
	}
	ans, raw, code = runJSONDispatch(t, "replace-text", cp1251File, "--old-file", oldCyr, "--new-file", emojiNew, "--encoding", "windows-1251", "--json")
	if code != 10 || ans.Reason != reasonEncodingRefused {
		t.Fatalf("expected encoding-refused for unencodable rune, got code=%d raw=%s", code, raw)
	}

	// Note: oldCyr/newCyr are UTF-8, while --encoding sets target encoding; write cp1251 old/new or verify with matching encoding.
	// When --encoding is passed, decodeInputTextFile also uses --encoding; write CP1251 inputs for explicit --encoding test.
	oldCyr1251 := []byte{0xEC, 0xE8, 0xF0}                         // "мир"
	newCyr1251 := []byte{0xCE, 0xE4, 0xE5, 0xF1, 0xF1, 0xE0}       // "Одесса"
	if err := os.WriteFile(oldCyr, oldCyr1251, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newCyr, newCyr1251, 0o644); err != nil {
		t.Fatal(err)
	}
	ans, raw, code = runJSONDispatch(t, "replace-text", cp1251File, "--old-file", oldCyr, "--new-file", newCyr, "--encoding", "windows-1251", "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("explicit windows-1251 replace failed: %s", raw)
	}
	gotCP1251, _ := os.ReadFile(cp1251File)
	wantCP1251 := []byte{0xCF, 0xF0, 0xE8, 0xE2, 0xE5, 0xF2, ' ', 0xCE, 0xE4, 0xE5, 0xF1, 0xF1, 0xE0, '\r', '\n'}
	if !bytes.Equal(gotCP1251, wantCP1251) {
		t.Fatalf("cp1251 mismatch: got %x want %x", gotCP1251, wantCP1251)
	}
}

func TestText_ReplaceUndoIntegrationAndNoUndo(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	newFakeRecycleBackend(t)

	dir := t.TempDir()
	f1 := filepath.Join(dir, "one.txt")
	f2 := filepath.Join(dir, "two.txt")
	if err := os.WriteFile(f1, []byte("v1\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f2, []byte("v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	oldFile := filepath.Join(dir, "old.txt")
	newFile := filepath.Join(dir, "new.txt")
	if err := os.WriteFile(oldFile, []byte("v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newFile, []byte("v2"), 0o644); err != nil {
		t.Fatal(err)
	}

	ans, raw, code := runJSONDispatch(t, "replace-text", f1, f2, "--old-file", oldFile, "--new-file", newFile, "--json")
	if code != 0 || ans.Status != "done" || ans.Data["undoable"] != true {
		t.Fatalf("undoable replace failed: %s", raw)
	}
	runID := fmt.Sprintf("%.0f", ans.Numbers["runId"].(float64))

	ans, raw, code = runJSONDispatch(t, "undo", runID, "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("undo %s failed: %s", runID, raw)
	}
	b1, _ := os.ReadFile(f1)
	b2, _ := os.ReadFile(f2)
	if string(b1) != "v1\r\n" || string(b2) != "v1\n" {
		t.Fatalf("undo did not restore original bytes: f1=%q f2=%q", string(b1), string(b2))
	}

	// --no-undo writes via ReplaceOriginal and marks undoable=false.
	ans, raw, code = runJSONDispatch(t, "replace-text", f1, "--old-file", oldFile, "--new-file", newFile, "--no-undo", "--json")
	if code != 0 || ans.Data["undoable"] != false {
		t.Fatalf("--no-undo failed: %s", raw)
	}
	b1, _ = os.ReadFile(f1)
	if string(b1) != "v2\r\n" {
		t.Fatalf("got %q", string(b1))
	}

	// Read-only file refused with exit 12.
	roFile := filepath.Join(dir, "ro.txt")
	if err := os.WriteFile(roFile, []byte("v1\n"), 0o444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(roFile, 0o644) })
	_, raw, code = runJSONDispatch(t, "replace-text", roFile, "--old-file", oldFile, "--new-file", newFile, "--json")
	if code != 12 {
		t.Fatalf("read-only expected exit 12, got %d (%s)", code, raw)
	}

	// Directory target refused with exit 10.
	_, raw, code = runJSONDispatch(t, "replace-text", dir, "--old-file", oldFile, "--new-file", newFile, "--json")
	if code != 10 {
		t.Fatalf("directory expected exit 10, got %d (%s)", code, raw)
	}
}

func TestText_TextInfoFileAndFolderMixedAndBroken(t *testing.T) {
	dir := t.TempDir()
	crlf := filepath.Join(dir, "win.txt")
	lf := filepath.Join(dir, "unix.txt")
	mixed := filepath.Join(dir, "mixed.go")
	bom := filepath.Join(dir, "bom.txt")
	u16 := filepath.Join(dir, "u16.txt")
	badUTF8 := filepath.Join(dir, "bad_utf8.txt")
	brokenChars := filepath.Join(dir, "broken_chars.txt")
	bin := filepath.Join(dir, "pic.png")
	gitDir := filepath.Join(dir, ".git")
	if err := os.MkdirAll(gitDir, 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(crlf, []byte("a\r\nb\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(lf, []byte("a\nb\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mixed, []byte("a\r\nb\nc\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bom, append([]byte{0xEF, 0xBB, 0xBF}, []byte("hello")...), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(u16, encodeUTF16Bytes("hi\r\nthere", true, false), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(badUTF8, []byte{'o', 'k', '\n', 0xFF, 0xFE, '\n'}, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(brokenChars, []byte("bad\x07ctrl\r\n\uFFFDrep\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1A, '\n', 0, 1}, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gitDir, "HEAD"), []byte("ref: refs/heads/main\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Single-file inspection.
	ans, raw, code := runJSONDispatch(t, "text-info", mixed, "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("single text-info failed: %s", raw)
	}
	if ans.Numbers["mixedFiles"] != float64(1) {
		t.Fatalf("single file mixedFiles=%v, want 1", ans.Numbers["mixedFiles"])
	}

	// Folder inspection with --only-mixed (skips .git by default).
	ans, raw, code = runJSONDispatch(t, "text-info", dir, "--only-mixed", "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("folder --only-mixed failed: %s", raw)
	}
	if ans.Numbers["scannedFiles"] != float64(8) {
		t.Fatalf("scannedFiles=%v, want 8 (.git skipped)", ans.Numbers["scannedFiles"])
	}
	if ans.Numbers["mixedFiles"] != float64(1) || ans.Numbers["binaryFiles"] != float64(1) || ans.Numbers["brokenFiles"] != float64(2) {
		t.Fatalf("unexpected counts: %v", ans.Numbers)
	}
	mixedJSON, _ := json.Marshal(ans.Data["mixedPaths"])
	if !strings.Contains(string(mixedJSON), "mixed.go") {
		t.Fatalf("mixedPaths missing mixed.go: %s", string(mixedJSON))
	}
	brokenJSON, _ := json.Marshal(ans.Data["brokenPaths"])
	if !strings.Contains(string(brokenJSON), "bad_utf8.txt") || !strings.Contains(string(brokenJSON), "broken_chars.txt") {
		t.Fatalf("brokenPaths missing expected files: %s", string(brokenJSON))
	}

	// --include-git includes .git/HEAD.
	ans, raw, code = runJSONDispatch(t, "text-info", dir, "--include-git", "--json")
	if code != 0 || ans.Numbers["scannedFiles"] != float64(9) {
		t.Fatalf("--include-git scannedFiles=%v, want 9 (%s)", ans.Numbers["scannedFiles"], raw)
	}

	// Unreadable folder marks incomplete and exits non-zero.
	savedReadDir := inspectReadDir
	inspectReadDir = func(p string) ([]os.DirEntry, error) {
		if strings.EqualFold(filepath.Base(p), "locked") {
			return nil, os.ErrPermission
		}
		return os.ReadDir(p)
	}
	t.Cleanup(func() { inspectReadDir = savedReadDir })
	if err := os.MkdirAll(filepath.Join(dir, "locked"), 0o755); err != nil {
		t.Fatal(err)
	}
	ans, raw, code = runJSONDispatch(t, "text-info", dir, "--json")
	if code != 12 || ans.Data["incomplete"] != true {
		t.Fatalf("unreadable expected code 12 + incomplete=true, got code=%d raw=%s", code, raw)
	}
}
