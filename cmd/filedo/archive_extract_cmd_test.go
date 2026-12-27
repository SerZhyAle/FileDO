//go:build windows

package main

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"filedo/statedir"
)

var extractFixtureTime = time.Date(2020, 3, 4, 5, 6, 8, 0, time.UTC)

// writeStoredZip stores the entries uncompressed, so a byte of one can be flipped.
func writeStoredZip(t *testing.T, path string, names []string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	w := zip.NewWriter(f)
	for _, n := range names {
		e, err := w.CreateHeader(&zip.FileHeader{Name: n, Method: zip.Store, Modified: extractFixtureTime})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasSuffix(n, "/") {
			if _, err := e.Write([]byte("content-of:" + n)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
}

func assertExtracted(t *testing.T, dir, name string) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(name))
	b, err := os.ReadFile(p)
	if err != nil || string(b) != "content-of:"+name {
		t.Fatalf("%s = %q, %v", name, b, err)
	}
	if st, _ := os.Stat(p); !st.ModTime().Equal(extractFixtureTime) {
		t.Errorf("%s date = %v, want %v", name, st.ModTime().UTC(), extractFixtureTime)
	}
}

func undoRunOf(t *testing.T, numbers map[string]interface{}) {
	t.Helper()
	id, ok := numbers["runId"].(float64)
	if !ok {
		t.Fatalf("no runId in %v", numbers)
	}
	if _, raw, code := runJSONDispatch(t, "undo", strconv.Itoa(int(id)), "--json"); code != 0 {
		t.Fatalf("undo code=%d raw=%s", code, raw)
	}
}

func TestArchiveExtractManyWholeSelectionAndUndo(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	root := t.TempDir()
	z := filepath.Join(root, "a.zip")
	writeStoredZip(t, z, []string{"one.txt", "sub/", "sub/two.txt", "sub/deep/three.txt", "four.txt"})

	whole := filepath.Join(root, "whole")
	ans, raw, code := runJSONDispatch(t, "archive", "extract", z, "to", whole, "--json")
	if code != 0 || ans.Numbers["writtenFiles"] != float64(4) {
		t.Fatalf("code=%d raw=%s", code, raw)
	}
	for _, n := range []string{"one.txt", "sub/two.txt", "sub/deep/three.txt", "four.txt"} {
		assertExtracted(t, whole, n)
	}
	if st, _ := os.Stat(filepath.Join(whole, "sub")); !st.ModTime().Equal(extractFixtureTime) {
		t.Errorf("folder date = %v", st.ModTime().UTC())
	}

	some := filepath.Join(root, "some")
	writeArchiveFixtureFile(t, filepath.Join(some, "keep.txt"), "mine")
	writeArchiveFixtureFile(t, filepath.Join(some, "one.txt"), "old-one")
	list := filepath.Join(root, "list.txt")
	writeArchiveFixtureFile(t, list, "sub/deep/three.txt\r\nfour.txt\r\n")
	ans, raw, code = runJSONDispatch(t, "archive", "extract", z, "to", some, "--entry", "one.txt", "--entries-from", list, "--json")
	if code != 0 || ans.Numbers["writtenFiles"] != float64(2) || ans.Numbers["skippedFiles"] != float64(1) {
		t.Fatalf("code=%d raw=%s", code, raw)
	}
	assertExtracted(t, some, "sub/deep/three.txt")
	if b, _ := os.ReadFile(filepath.Join(some, "one.txt")); string(b) != "old-one" {
		t.Fatalf("existing file overwritten: %q", b)
	}
	undoRunOf(t, ans.Numbers)
	if left, _ := os.ReadDir(some); len(left) != 2 {
		t.Errorf("after undo the target holds %v", left)
	}
	if _, err := os.Stat(z); err != nil {
		t.Errorf("the archive is gone: %v", err)
	}
}

func TestArchiveExtractManyReplaceRecyclesAndUndoRestores(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	prev := undoRecycle
	undoRecycle = newFakeRecycleBackend(t)
	t.Cleanup(func() { undoRecycle = prev })
	root := t.TempDir()
	z := filepath.Join(root, "a.zip")
	writeStoredZip(t, z, []string{"one.txt"})
	out := filepath.Join(root, "out")
	writeArchiveFixtureFile(t, filepath.Join(out, "one.txt"), "old-one")
	ans, raw, code := runJSONDispatch(t, "archive", "extract", z, "to", out, "--replace", "--json")
	if code != 0 || ans.Numbers["replacedFiles"] != float64(1) {
		t.Fatalf("code=%d raw=%s", code, raw)
	}
	assertExtracted(t, out, "one.txt")
	undoRunOf(t, ans.Numbers)
	if b, _ := os.ReadFile(filepath.Join(out, "one.txt")); string(b) != "old-one" {
		t.Errorf("old file not restored: %q", b)
	}
}

func TestArchiveExtractSingleReplaceRecyclesAndUndoRestores(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	prev := undoRecycle
	undoRecycle = newFakeRecycleBackend(t)
	t.Cleanup(func() { undoRecycle = prev })
	root := t.TempDir()
	z := filepath.Join(root, "a.zip")
	writeStoredZip(t, z, []string{"one.txt"})
	out := filepath.Join(root, "out.txt")
	writeArchiveFixtureFile(t, out, "old-one")
	ans, raw, code := runJSONDispatch(t, "archive", "extract", z, "--entry", "one.txt", "--out", out, "--replace", "--json")
	if code != 0 || ans.Undo == nil || !ans.Undo.Available || ans.Undo.Storage != "recycle-bin" {
		t.Fatalf("code=%d raw=%s", code, raw)
	}
	if b, _ := os.ReadFile(out); string(b) != "content-of:one.txt" {
		t.Fatalf("not replaced: %q", b)
	}
	undoRunOf(t, ans.Numbers)
	if b, _ := os.ReadFile(out); string(b) != "old-one" {
		t.Errorf("old file not restored: %q", b)
	}
}

func TestArchiveExtractNoUndoKeepsNoRecordAndOverwrites(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	root := t.TempDir()
	z := filepath.Join(root, "a.zip")
	writeStoredZip(t, z, []string{"sub/one.txt", "two.txt"})
	out := filepath.Join(root, "out")
	old := filepath.Join(out, "two.txt")
	writeArchiveFixtureFile(t, old, "old-two")
	if err := os.Chmod(old, 0o444); err != nil {
		t.Fatal(err)
	}
	for _, flag := range []string{"--no-undo", "--permanent"} {
		ans, raw, code := runJSONDispatch(t, "archive", "extract", z, "to", out, "--replace", flag, "--json")
		if code != 0 || ans.Numbers["writtenFiles"] != float64(2) {
			t.Fatalf("%s: code=%d raw=%s", flag, code, raw)
		}
		if _, ok := ans.Numbers["runId"]; ok {
			t.Errorf("%s: an undo run was opened: %s", flag, raw)
		}
		if ans.Undo == nil || ans.Undo.Available || ans.Undo.Storage != "none" {
			t.Errorf("%s: undo = %+v", flag, ans.Undo)
		}
		assertExtracted(t, out, "two.txt")
		assertExtracted(t, out, "sub/one.txt")
	}
	one := filepath.Join(root, "one.txt")
	if _, raw, code := runJSONDispatch(t, "archive", "extract", z, "--entry", "two.txt", "--out", one, "--no-undo", "--json"); code != 0 {
		t.Fatalf("--out form: code=%d raw=%s", code, raw)
	}
	if _, raw, code := runJSONDispatch(t, "archive", "list", z, "--no-undo", "--json"); code != 10 {
		t.Errorf("list: code=%d raw=%s", code, raw)
	}
}

func TestArchiveExtractManyRefusesEscapes(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	root := t.TempDir()
	z := filepath.Join(root, "bad.zip")
	writeStoredZip(t, z, []string{"../x", "C:/x", "good.txt"})
	out := filepath.Join(root, "in", "out")
	ans, raw, code := runJSONDispatch(t, "archive", "extract", z, "to", out, "--json")
	if code != 12 || ans.Numbers["refusedEntries"] != float64(2) {
		t.Fatalf("code=%d raw=%s", code, raw)
	}
	assertExtracted(t, out, "good.txt")
	if _, err := os.Stat(filepath.Join(root, "in", "x")); !os.IsNotExist(err) {
		t.Errorf("an entry escaped: %v", err)
	}
	if left, _ := os.ReadDir(out); len(left) != 1 {
		t.Errorf("the target holds %v", left)
	}
}

func TestArchiveTestGoodAndCorrupted(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	root := t.TempDir()
	z := filepath.Join(root, "a.zip")
	writeStoredZip(t, z, []string{"one.txt", "two.txt"})
	if _, raw, code := runJSONDispatch(t, "archive", "test", z, "--json"); code != 0 {
		t.Fatalf("good zip: code=%d raw=%s", code, raw)
	}
	b, _ := os.ReadFile(z)
	b[strings.Index(string(b), "content-of:two.txt")] ^= 1
	if err := os.WriteFile(z, b, 0o644); err != nil {
		t.Fatal(err)
	}
	ans, raw, code := runJSONDispatch(t, "archive", "test", z, "--json")
	if code != 1 || ans.Numbers["brokenEntries"] != float64(1) || !strings.Contains(raw, "two.txt") {
		t.Fatalf("corrupted zip: code=%d raw=%s", code, raw)
	}
}

func TestArchiveListFormattingAndPlural(t *testing.T) {
	empty := formatArchiveList("empty.zip", nil, 0)
	if !strings.HasPrefix(empty, "Archive empty.zip: 0 entries, ") {
		t.Fatalf("empty summary: %q", empty)
	}
	if strings.Contains(empty, "Size") || strings.Contains(empty, "entr(ies)") {
		t.Fatalf("unexpected header or jargon in empty output: %q", empty)
	}

	oneRow := []archiveEntryRow{
		{Path: "notes.txt", UncompressedSize: 1024, CompressedSize: 512, CRC32: "a1b2c3d4"},
	}
	one := formatArchiveList("one.zip", oneRow, 1024)
	lines := strings.Split(strings.TrimSuffix(one, "\n"), "\n")
	if len(lines) != 3 {
		t.Fatalf("want 3 lines for 1 entry, got %d:\n%s", len(lines), one)
	}
	if !strings.HasPrefix(lines[0], "Archive one.zip: 1 entry, ") || !strings.HasSuffix(lines[0], " uncompressed") {
		t.Fatalf("singular summary: %q", lines[0])
	}
	if strings.Index(lines[1], "Name") != strings.Index(lines[2], "notes.txt") ||
		strings.Index(lines[1], "CRC32") != strings.Index(lines[2], "a1b2c3d4") {
		t.Fatalf("header columns not aligned with row:\n%s\n%s", lines[1], lines[2])
	}
	if !strings.Contains(lines[1], "Size") || !strings.Contains(lines[1], "Packed") {
		t.Fatalf("missing Size/Packed header: %q", lines[1])
	}

	twoRows := append(oneRow, archiveEntryRow{Path: "sub/readme.md", UncompressedSize: 200, CompressedSize: 180, CRC32: "0f1e2d3c"})
	two := formatArchiveList("two.zip", twoRows, 1224)
	if !strings.HasPrefix(two, "Archive two.zip: 2 entries, ") || strings.Contains(two, "entr(ies)") {
		t.Fatalf("plural summary: %q", two)
	}
	if gotLines := strings.Split(strings.TrimSuffix(two, "\n"), "\n"); len(gotLines) != 4 {
		t.Fatalf("want 4 lines for 2 entries, got %d:\n%s", len(gotLines), two)
	}
}

func writeZipEntries(t *testing.T, path string, entries map[string][]byte) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	w := zip.NewWriter(f)
	for name, body := range entries {
		e, err := w.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store, Modified: extractFixtureTime})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasSuffix(name, "/") {
			if _, err := e.Write(body); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestArchiveExtractText_ManyAndEntriesFromAndNoFiles(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	root := t.TempDir()
	work := filepath.Join(root, "work")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	prevWD, _ := os.Getwd()
	if err := os.Chdir(work); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(prevWD) })

	z := filepath.Join(root, "docs.zip")
	writeZipEntries(t, z, map[string][]byte{
		"a.txt":     []byte("alpha\r\nsecond\r\n"),
		"dir/":      nil,
		"dir/b.txt": []byte("beta"),
	})
	list := filepath.Join(root, "entries.txt")
	writeArchiveFixtureFile(t, list, "a.txt\r\ndir\\b.txt\r\n")

	ans1, raw1, code1 := runJSONDispatch(t, "archive", "extract", z, "--entry", "a.txt", "--entry", "dir/b.txt", "--text", "--json")
	if code1 != 0 || ans1.Status != "done" {
		t.Fatalf("--entry form: code=%d raw=%s", code1, raw1)
	}
	ans2, raw2, code2 := runJSONDispatch(t, "archive", "extract", z, "--entries-from", list, "--text", "--json")
	if code2 != 0 || ans2.Status != "done" {
		t.Fatalf("--entries-from form: code=%d raw=%s", code2, raw2)
	}
	files1, _ := ans1.Data["files"].([]interface{})
	files2, _ := ans2.Data["files"].([]interface{})
	if len(files1) != 2 || len(files2) != 2 {
		t.Fatalf("got %d / %d files: %s | %s", len(files1), len(files2), raw1, raw2)
	}
	for i, want := range []struct {
		entry string
		text  string
		size  float64
	}{
		{"a.txt", "alpha\nsecond", 15},
		{"dir/b.txt", "beta", 4},
	} {
		r1 := files1[i].(map[string]interface{})
		r2 := files2[i].(map[string]interface{})
		if r1["entry"] != want.entry || r1["text"] != want.text || r1["sizeBytes"] != want.size {
			t.Fatalf("entry %d mismatch: %+v", i, r1)
		}
		enc, _ := r1["encoding"].(map[string]interface{})
		if enc["name"] != "utf-8" || enc["bom"] != false {
			t.Fatalf("entry %d encoding = %+v", i, enc)
		}
		if r2["entry"] != r1["entry"] || r2["text"] != r1["text"] || r2["sizeBytes"] != r1["sizeBytes"] {
			t.Fatalf("--entries-from entry %d differs: %+v vs %+v", i, r2, r1)
		}
	}
	if ans1.Numbers["filesRead"] != float64(2) || ans1.Numbers["filesFailed"] != float64(0) || ans1.Numbers["outputBytes"] != float64(16) {
		t.Fatalf("unexpected numbers: %+v", ans1.Numbers)
	}
	if ans1.Undo != nil {
		t.Fatalf("read-only --text emitted undo metadata: %+v", ans1.Undo)
	}
	if created, _ := os.ReadDir(work); len(created) != 0 {
		t.Fatalf("--text created files: %v", created)
	}
}

func TestArchiveExtractText_PartialFailuresAndEncoding(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	root := t.TempDir()
	z := filepath.Join(root, "mixed.zip")
	writeZipEntries(t, z, map[string][]byte{
		"ok.txt":     []byte("good"),
		"dir/":       nil,
		"bin.bin":    {0x89, 'P', 'N', 'G', '\r', '\n', 0x1A, '\n', 0x00, 0x01},
		"broken.txt": []byte("content-of:broken.txt"),
	})
	rawZip, err := os.ReadFile(z)
	if err != nil {
		t.Fatal(err)
	}
	idx := strings.Index(string(rawZip), "content-of:broken.txt")
	if idx < 0 {
		t.Fatal("fixture payload not found")
	}
	rawZip[idx] ^= 1
	if err := os.WriteFile(z, rawZip, 0o644); err != nil {
		t.Fatal(err)
	}

	ans, raw, code := runJSONDispatch(t, "archive", "extract", z,
		"--entry", "ok.txt", "--entry", "missing.txt", "--entry", "dir/",
		"--entry", "bin.bin", "--entry", "broken.txt", "--text", "--json")
	if code != 1 {
		t.Fatalf("expected exit 1 with broken entry, got code=%d raw=%s", code, raw)
	}
	files, _ := ans.Data["files"].([]interface{})
	if len(files) != 5 {
		t.Fatalf("expected 5 rows, got %d: %s", len(files), raw)
	}
	if r := files[0].(map[string]interface{}); r["entry"] != "ok.txt" || r["text"] != "good" {
		t.Fatalf("good entry lost: %+v", r)
	}
	for i, wantReason := range map[int]string{1: reasonEntryMissing, 2: reasonBadArgument, 3: reasonBinaryFile, 4: "corrupt-entry"} {
		r := files[i].(map[string]interface{})
		if r["error"] == "" || r["error"] == nil || r["reason"] != wantReason {
			t.Fatalf("row %d: got %+v, want reason %q and non-empty error", i, r, wantReason)
		}
	}
	if ans.Numbers["filesRead"] != float64(1) || ans.Numbers["filesFailed"] != float64(4) {
		t.Fatalf("unexpected counts: %+v", ans.Numbers)
	}

	// Explicit --encoding decodes legacy bytes cleanly.
	zEnc := filepath.Join(root, "enc.zip")
	writeZipEntries(t, zEnc, map[string][]byte{
		"cp1251.txt": {0xCF, 0xF0, 0xE8, 0xE2, 0xE5, 0xF2}, // "Привет" in windows-1251
	})
	ansEnc, rawEnc, codeEnc := runJSONDispatch(t, "archive", "extract", zEnc, "--entry", "cp1251.txt", "--text", "--encoding", "windows-1251", "--json")
	if codeEnc != 0 {
		t.Fatalf("--encoding failed: code=%d raw=%s", codeEnc, rawEnc)
	}
	row := ansEnc.Data["files"].([]interface{})[0].(map[string]interface{})
	enc := row["encoding"].(map[string]interface{})
	if row["text"] != "Привет" || enc["name"] != "windows-1251" || row["encodingDetected"] != false {
		t.Fatalf("unexpected decoded row: %+v", row)
	}
}

func TestArchiveExtractText_MaxBytesAndRefusals(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	root := t.TempDir()
	z := filepath.Join(root, "cap.zip")
	writeZipEntries(t, z, map[string][]byte{
		"one.txt":   []byte("123456"),
		"two.txt":   []byte("abcdef"),
		"three.txt": []byte("xy"),
	})
	ans, raw, code := runJSONDispatch(t, "archive", "extract", z,
		"--entry", "one.txt", "--entry", "two.txt", "--entry", "three.txt",
		"--text", "--max-bytes", "8", "--json")
	if code != 10 {
		t.Fatalf("expected exit 10 when --max-bytes exceeded, got code=%d raw=%s", code, raw)
	}
	files := ans.Data["files"].([]interface{})
	if files[0].(map[string]interface{})["text"] != "123456" {
		t.Fatalf("first entry missing: %+v", files[0])
	}
	if files[1].(map[string]interface{})["reason"] != reasonFileTooLarge {
		t.Fatalf("second entry should exceed remaining budget: %+v", files[1])
	}
	if files[2].(map[string]interface{})["text"] != "xy" {
		t.Fatalf("third entry fitting in remaining budget should arrive: %+v", files[2])
	}

	outDir := filepath.Join(root, "dir")
	outFile := filepath.Join(root, "one.txt")
	for _, bad := range [][]string{
		{"archive", "extract", z, "--entry", "one.txt", "--text", "to", outDir, "--json"},
		{"archive", "extract", z, "--entry", "one.txt", "--text", "--out", outFile, "--json"},
		{"archive", "extract", z, "--entry", "one.txt", "--text", "--replace", "--json"},
		{"archive", "extract", z, "--entry", "one.txt", "--text", "--no-undo", "--json"},
		{"archive", "extract", z, "--entry", "one.txt", "--text", "--permanent", "--json"},
		{"archive", "extract", z, "--entry", "one.txt", "--text", "--dry-run", "--json"},
		{"archive", "extract", z, "--text", "--json"},
		{"archive", "extract", z, "--entry", "one.txt", "--out", outFile, "--encoding", "utf-8", "--json"},
		{"archive", "list", z, "--text", "--json"},
		{"archive", "test", z, "--text", "--json"},
	} {
		_, r, c := runJSONDispatch(t, bad...)
		if c != 10 {
			t.Errorf("%v: got exit %d, want 10 (raw=%s)", bad, c, r)
		}
	}
}

func TestArchiveExtractBase64_BinaryAndMultipleEntries(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	root := t.TempDir()
	z := filepath.Join(root, "pack.zip")
	binBytes := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1A, '\n', 0x00, 0x01, 0xFE, 0xFF}
	txtBytes := []byte("hello world\n")
	writeZipEntries(t, z, map[string][]byte{
		"art/icon.png": binBytes,
		"meta.txt":     txtBytes,
	})
	listFile := filepath.Join(root, "entries.txt")
	if err := os.WriteFile(listFile, []byte("meta.txt\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	ans, raw, code := runJSONDispatch(t, "archive", "extract", z,
		"--entry", "art/icon.png", "--entries-from", listFile, "--base64", "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("archive extract --base64 failed: code=%d raw=%s", code, raw)
	}
	files, _ := ans.Data["files"].([]interface{})
	if len(files) != 2 {
		t.Fatalf("expected 2 entries, got %d: %s", len(files), raw)
	}
	row0 := files[0].(map[string]interface{})
	gotBin, err := base64.StdEncoding.DecodeString(row0["base64"].(string))
	if err != nil || string(gotBin) != string(binBytes) {
		t.Fatalf("binary entry mismatch: err=%v got=%x want=%x", err, gotBin, binBytes)
	}
	wantSum := sha256.Sum256(binBytes)
	if row0["sha256"] != hex.EncodeToString(wantSum[:]) || row0["sizeBytes"] != float64(len(binBytes)) {
		t.Fatalf("unexpected row0 metadata: %+v", row0)
	}
	row1 := files[1].(map[string]interface{})
	gotTxt, err := base64.StdEncoding.DecodeString(row1["base64"].(string))
	if err != nil || string(gotTxt) != string(txtBytes) {
		t.Fatalf("text entry mismatch: err=%v got=%q want=%q", err, gotTxt, txtBytes)
	}
	if ans.Numbers["filesRead"] != float64(2) || ans.Numbers["filesFailed"] != float64(0) {
		t.Fatalf("unexpected counts: %+v", ans.Numbers)
	}
}

func TestArchiveExtractBase64_FailuresLimitsAndRefusals(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	root := t.TempDir()
	z := filepath.Join(root, "mixed.zip")
	writeZipEntries(t, z, map[string][]byte{
		"ok.bin":     []byte("123456"),
		"over.bin":   []byte("abcdef"),
		"tiny.bin":   []byte("xy"),
		"dir/":       nil,
		"broken.bin": []byte("content-of:broken.bin"),
	})
	rawZip, err := os.ReadFile(z)
	if err != nil {
		t.Fatal(err)
	}
	idx := strings.Index(string(rawZip), "content-of:broken.bin")
	if idx < 0 {
		t.Fatal("fixture payload not found")
	}
	rawZip[idx] ^= 1
	if err := os.WriteFile(z, rawZip, 0o644); err != nil {
		t.Fatal(err)
	}

	ans, raw, code := runJSONDispatch(t, "archive", "extract", z,
		"--entry", "ok.bin", "--entry", "missing.bin", "--entry", "dir/",
		"--entry", "broken.bin", "--base64", "--json")
	if code != 1 {
		t.Fatalf("expected exit 1 with broken entry, got code=%d raw=%s", code, raw)
	}
	files := ans.Data["files"].([]interface{})
	for i, wantReason := range map[int]string{1: reasonEntryMissing, 2: reasonBadArgument, 3: "corrupt-entry"} {
		r := files[i].(map[string]interface{})
		if r["reason"] != wantReason {
			t.Fatalf("row %d: got %+v, want reason %q", i, r, wantReason)
		}
	}

	// --max-bytes budget caps raw entry bytes across multiple entries.
	ansCap, rawCap, codeCap := runJSONDispatch(t, "archive", "extract", z,
		"--entry", "ok.bin", "--entry", "over.bin", "--entry", "tiny.bin",
		"--base64", "--max-bytes", "8", "--json")
	if codeCap != 10 {
		t.Fatalf("expected exit 10 when --max-bytes exceeded, got code=%d raw=%s", codeCap, rawCap)
	}
	capFiles := ansCap.Data["files"].([]interface{})
	if capFiles[0].(map[string]interface{})["base64"] != base64.StdEncoding.EncodeToString([]byte("123456")) {
		t.Fatalf("first entry missing: %+v", capFiles[0])
	}
	if capFiles[1].(map[string]interface{})["reason"] != reasonFileTooLarge {
		t.Fatalf("second entry should exceed remaining budget: %+v", capFiles[1])
	}
	if capFiles[2].(map[string]interface{})["base64"] != base64.StdEncoding.EncodeToString([]byte("xy")) {
		t.Fatalf("third entry fitting in budget should arrive: %+v", capFiles[2])
	}

	outDir := filepath.Join(root, "dir")
	outFile := filepath.Join(root, "one.bin")
	for _, bad := range [][]string{
		{"archive", "extract", z, "--entry", "ok.bin", "--base64", "to", outDir, "--json"},
		{"archive", "extract", z, "--entry", "ok.bin", "--base64", "--out", outFile, "--json"},
		{"archive", "extract", z, "--entry", "ok.bin", "--base64", "--replace", "--json"},
		{"archive", "extract", z, "--entry", "ok.bin", "--base64", "--no-undo", "--json"},
		{"archive", "extract", z, "--entry", "ok.bin", "--base64", "--permanent", "--json"},
		{"archive", "extract", z, "--entry", "ok.bin", "--base64", "--text", "--json"},
		{"archive", "extract", z, "--entry", "ok.bin", "--base64", "--encoding", "utf-8", "--json"},
		{"archive", "extract", z, "--entry", "ok.bin", "--base64", "--dry-run", "--json"},
		{"archive", "extract", z, "--base64", "--json"},
		{"archive", "list", z, "--base64", "--json"},
		{"archive", "test", z, "--base64", "--json"},
	} {
		_, r, c := runJSONDispatch(t, bad...)
		if c != 10 {
			t.Errorf("%v: got exit %d, want 10 (raw=%s)", bad, c, r)
		}
	}
}
