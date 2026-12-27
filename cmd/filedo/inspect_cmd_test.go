//go:build windows

package main

import (
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"filedo/fsx"
)

func TestInspect_ParseByteSizeAndAge(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want int64
	}{
		{"0", 0},
		{"512", 512},
		{"512B", 512},
		{"1K", 1024},
		{"2kb", 2048},
		{"1.5MB", 1572864},
		{"500MB", 500 * 1024 * 1024},
		{"2G", 2 * 1024 * 1024 * 1024},
		{"1TiB", 1024 * 1024 * 1024 * 1024},
	} {
		got, err := parseByteSize(tc.in)
		if err != nil || got != tc.want {
			t.Errorf("parseByteSize(%q) = (%d, %v), want (%d, nil)", tc.in, got, err, tc.want)
		}
	}
	for _, bad := range []string{"", "-5", "abc", "MB", "10XB"} {
		if _, err := parseByteSize(bad); err == nil || failureExitCode(err) != 10 {
			t.Errorf("parseByteSize(%q): expected exit-10 error, got %v", bad, err)
		}
	}

	now := time.Date(2026, 12, 13, 18, 0, 0, 0, time.Local)
	got, err := parseAgeOrTime("2h", now)
	if err != nil || !got.Equal(now.Add(-2*time.Hour)) {
		t.Fatalf("parseAgeOrTime(2h) = (%v, %v)", got, err)
	}
	got, err = parseAgeOrTime("1d12h", now)
	if err != nil || !got.Equal(now.Add(-36*time.Hour)) {
		t.Fatalf("parseAgeOrTime(1d12h) = (%v, %v)", got, err)
	}
	got, err = parseAgeOrTime("2026-12-13", now)
	if err != nil || got.Year() != 2026 || got.Month() != 12 || got.Day() != 13 {
		t.Fatalf("parseAgeOrTime(2026-12-13) = (%v, %v)", got, err)
	}
	if _, err := parseAgeOrTime("not-a-time", now); err == nil || failureExitCode(err) != 10 {
		t.Errorf("parseAgeOrTime(bad): expected exit-10 error, got %v", err)
	}
}

func TestInspect_NormalizeTarget(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want string
	}{
		{"d", `D:\`},
		{"D:", `D:\`},
		{"d:/", `D:\`},
		{`\\server\share`, `\\server\share`},
		{`//server/share/sub`, `\\server\share\sub`},
		{`\\?\UNC\server\share\dir`, `\\?\UNC\server\share\dir`},
	} {
		got, err := normalizeInspectTarget(tc.in)
		if err != nil || got != tc.want {
			t.Errorf("normalizeInspectTarget(%q) = (%q, %v), want (%q, nil)", tc.in, got, err, tc.want)
		}
	}

	tmp := t.TempDir()
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(tmp); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })

	for _, dirName := range []string{"a", "c"} {
		if err := os.Mkdir(filepath.Join(tmp, dirName), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(tmp, "b"), []byte("file"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, "a", "hello.txt"), []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		in   string
		want string
	}{
		{"a", filepath.Join(tmp, "a")},
		{"c", filepath.Join(tmp, "c")},
		{"b", filepath.Join(tmp, "b")},
		{"a:", `A:\`},
		{"c:", `C:\`},
		{"z", `Z:\`},
	} {
		got, err := normalizeInspectTarget(tc.in)
		if err != nil || got != tc.want {
			t.Errorf("with local entries, normalizeInspectTarget(%q) = (%q, %v), want (%q, nil)", tc.in, got, err, tc.want)
		}
	}

	ans, raw, code := runJSONDispatch(t, "list", "a", "--json")
	if code != 0 || ans.Status != "done" || ans.Verdict != string(VerdictDone) {
		t.Fatalf("list a --json: code=%d status=%s raw=%s", code, ans.Status, raw)
	}
	if gotRoot, _ := ans.Data["root"].(string); !strings.EqualFold(gotRoot, filepath.Join(tmp, "a")) {
		t.Errorf("list a root = %q, want %q", gotRoot, filepath.Join(tmp, "a"))
	}
	files, _ := ans.Data["files"].([]interface{})
	if len(files) != 1 || files[0].(map[string]interface{})["path"] != "hello.txt" {
		t.Errorf("list a files = %v, want [hello.txt]", files)
	}
}

func TestList_FiltersSortLimitAndTotals(t *testing.T) {
	tmp := t.TempDir()
	sub := filepath.Join(tmp, "logs")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.Local)
	savedNow := inspectNow
	inspectNow = func() time.Time { return now }
	defer func() { inspectNow = savedNow }()

	writeWithTime := func(rel string, size int, age time.Duration) {
		full := filepath.Join(tmp, filepath.FromSlash(rel))
		if err := os.WriteFile(full, make([]byte, size), 0o644); err != nil {
			t.Fatal(err)
		}
		mt := now.Add(-age)
		if err := os.Chtimes(full, mt, mt); err != nil {
			t.Fatal(err)
		}
	}

	writeWithTime("a.txt", 100, 30*time.Minute)
	writeWithTime("logs/recent1.log", 2000, 10*time.Minute)
	writeWithTime("logs/recent2.log", 5000, 45*time.Minute)
	writeWithTime("logs/recent3.log", 1500, 20*time.Minute)
	writeWithTime("logs/old.log", 9000, 5*time.Hour)

	// Filter by name + newer 1h + sort by size (desc) + limit 2:
	// 3 files match (5000 + 2000 + 1500 = 8500 B), only 2 shown, totals reflect all 3!
	ans, raw, code := runJSONDispatch(t, "list", tmp, "--name", "*.log", "--newer", "1h", "--sort", "size", "--limit", "2", "--json")
	if code != 0 || ans.Status != "done" || ans.Verdict != string(VerdictDone) {
		t.Fatalf("list filtered: code=%d status=%s raw=%s", code, ans.Status, raw)
	}
	if got := int(ans.Numbers["matchedFiles"].(float64)); got != 3 {
		t.Errorf("matchedFiles=%d, want 3 (%s)", got, raw)
	}
	if got := int64(ans.Numbers["matchedBytes"].(float64)); got != 8500 {
		t.Errorf("matchedBytes=%d, want 8500 (%s)", got, raw)
	}
	if got := int(ans.Numbers["shownFiles"].(float64)); got != 2 {
		t.Errorf("shownFiles=%d, want 2 (%s)", got, raw)
	}
	if ans.Data["truncated"] != true {
		t.Errorf("expected truncated=true, got %v", ans.Data["truncated"])
	}
	files := ans.Data["files"].([]interface{})
	if len(files) != 2 {
		t.Fatalf("expected 2 shown files, got %d", len(files))
	}
	first := files[0].(map[string]interface{})
	second := files[1].(map[string]interface{})
	if first["path"] != "logs/recent2.log" || second["path"] != "logs/recent1.log" {
		t.Errorf("unexpected size-desc order: %v, %v", first["path"], second["path"])
	}

	// Filter by min-size 4000 via alias `ls` and sort by mtime (newest first):
	ans2, raw2, code2 := runJSONDispatch(t, "ls", tmp, "--min-size", "4000", "--sort", "mtime", "--json")
	if code2 != 0 || int(ans2.Numbers["matchedFiles"].(float64)) != 2 {
		t.Fatalf("ls min-size: code=%d raw=%s", code2, raw2)
	}
	files2 := ans2.Data["files"].([]interface{})
	if files2[0].(map[string]interface{})["path"] != "logs/recent2.log" {
		t.Errorf("expected newest large file first, got %v", files2[0])
	}

	// Depth 1 only sees a.txt in root:
	ans3, raw3, code3 := runJSONDispatch(t, "list", tmp, "--depth", "1", "--json")
	if code3 != 0 || int(ans3.Numbers["matchedFiles"].(float64)) != 1 {
		t.Fatalf("list --depth 1: code=%d raw=%s", code3, raw3)
	}

	// Unknown option refused with exit 10:
	ansBad, _, codeBad := runJSONDispatch(t, "list", tmp, "--bogus", "--json")
	if codeBad != 10 || ansBad.Status != "refused" || ansBad.Reason != reasonBadArgument {
		t.Fatalf("list --bogus: code=%d status=%s reason=%s", codeBad, ansBad.Status, ansBad.Reason)
	}
}

func TestSizes_LargestFirstTotalsAndDepth(t *testing.T) {
	tmp := t.TempDir()
	for _, d := range []string{"small", "big/nested", "medium"} {
		if err := os.MkdirAll(filepath.Join(tmp, filepath.FromSlash(d)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.WriteFile(filepath.Join(tmp, "root.dat"), make([]byte, 50), 0o644)
	_ = os.WriteFile(filepath.Join(tmp, "small", "s.bin"), make([]byte, 100), 0o644)
	_ = os.WriteFile(filepath.Join(tmp, "medium", "m1.bin"), make([]byte, 400), 0o644)
	_ = os.WriteFile(filepath.Join(tmp, "medium", "m2.bin"), make([]byte, 200), 0o644)
	_ = os.WriteFile(filepath.Join(tmp, "big", "b1.bin"), make([]byte, 1000), 0o644)
	_ = os.WriteFile(filepath.Join(tmp, "big", "nested", "b2.bin"), make([]byte, 2500), 0o644)

	// Default depth 1: big (3500), medium (600), small (100); rootFiles=50; grand total=4250 B, 6 files, 4 folders.
	ans, raw, code := runJSONDispatch(t, "sizes", tmp, "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("sizes: code=%d raw=%s", code, raw)
	}
	if got := int64(ans.Numbers["totalBytes"].(float64)); got != 4250 {
		t.Errorf("totalBytes=%d, want 4250 (%s)", got, raw)
	}
	if got := int64(ans.Numbers["totalFiles"].(float64)); got != 6 {
		t.Errorf("totalFiles=%d, want 6 (%s)", got, raw)
	}
	if got := int64(ans.Numbers["rootFilesBytes"].(float64)); got != 50 {
		t.Errorf("rootFilesBytes=%d, want 50 (%s)", got, raw)
	}
	folders := ans.Data["folders"].([]interface{})
	if len(folders) != 3 {
		t.Fatalf("expected 3 top-level subfolders, got %d (%s)", len(folders), raw)
	}
	wantOrder := []struct {
		path  string
		bytes int64
		files int64
	}{
		{"big", 3500, 2},
		{"medium", 600, 2},
		{"small", 100, 1},
	}
	for i, w := range wantOrder {
		got := folders[i].(map[string]interface{})
		if got["path"] != w.path || int64(got["sizeBytes"].(float64)) != w.bytes || int64(got["fileCount"].(float64)) != w.files {
			t.Errorf("folder[%d] = %v, want %+v", i, got, w)
		}
	}

	// Alias `du` with --limit 1 still reports full grand total:
	ansLim, rawLim, codeLim := runJSONDispatch(t, "du", tmp, "--limit", "1", "--json")
	if codeLim != 0 || int(ansLim.Numbers["shownFolders"].(float64)) != 1 || int64(ansLim.Numbers["totalBytes"].(float64)) != 4250 {
		t.Fatalf("du --limit 1: code=%d raw=%s", codeLim, rawLim)
	}

	// --depth 2 includes big/nested (2500) right after big (3500):
	ansD2, rawD2, codeD2 := runJSONDispatch(t, "size", tmp, "--depth", "2", "--json")
	if codeD2 != 0 || int(ansD2.Numbers["subfolderCount"].(float64)) != 4 {
		t.Fatalf("size --depth 2: code=%d raw=%s", codeD2, rawD2)
	}
	f2 := ansD2.Data["folders"].([]interface{})
	if f2[0].(map[string]interface{})["path"] != "big" || f2[1].(map[string]interface{})["path"] != "big/nested" {
		t.Errorf("depth 2 order wrong: %v, %v", f2[0], f2[1])
	}
}

func TestSizes_SingularAndPluralFileLabel(t *testing.T) {
	tmp := t.TempDir()
	for _, d := range []string{"one", "two"} {
		if err := os.MkdirAll(filepath.Join(tmp, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.WriteFile(filepath.Join(tmp, "root.bin"), make([]byte, 16), 0o644)
	_ = os.WriteFile(filepath.Join(tmp, "one", "a.bin"), make([]byte, 160), 0o644)
	_ = os.WriteFile(filepath.Join(tmp, "two", "a.bin"), make([]byte, 100), 0o644)
	_ = os.WriteFile(filepath.Join(tmp, "two", "b.bin"), make([]byte, 100), 0o644)

	opts, err := parseSizesArgs([]string{tmp})
	if err != nil {
		t.Fatalf("parseSizesArgs: %v", err)
	}
	var runErr error
	out := captureStdout(t, func() {
		runErr = runSizes(opts, nil)
	})
	if runErr != nil {
		t.Fatalf("runSizes: %v", runErr)
	}
	if !strings.Contains(out, " 1 file   one") {
		t.Errorf("expected singular label for 1-file subfolder, got:\n%s", out)
	}
	if !strings.Contains(out, " 2 files  two") {
		t.Errorf("expected plural label for 2-file subfolder, got:\n%s", out)
	}
	if !strings.Contains(out, " 1 file   (files in root)") {
		t.Errorf("expected singular label for 1 file in root, got:\n%s", out)
	}
	if strings.Contains(out, " 1 files") {
		t.Errorf("unexpected plural '1 files' in output:\n%s", out)
	}
}

func TestHash_AlgorithmsAndExpect(t *testing.T) {
	tmp := t.TempDir()
	f := filepath.Join(tmp, "download.bin")
	payload := []byte("FileDO checksum test payload 12345")
	if err := os.WriteFile(f, payload, 0o644); err != nil {
		t.Fatal(err)
	}

	sha256Sum := sha256.Sum256(payload)
	wantSHA256 := hex.EncodeToString(sha256Sum[:])
	sha1Sum := sha1.Sum(payload)
	wantSHA1 := hex.EncodeToString(sha1Sum[:])
	md5Sum := md5.Sum(payload)
	wantMD5 := hex.EncodeToString(md5Sum[:])
	wantCRC32 := fmt.Sprintf("%08X", crc32.ChecksumIEEE(payload))

	// Default SHA-256 compute:
	ans, raw, code := runJSONDispatch(t, "hash", f, "--json")
	if code != 0 || ans.Data["algorithm"] != "sha256" || ans.Data["hash"] != wantSHA256 {
		t.Fatalf("hash default sha256: code=%d raw=%s", code, raw)
	}

	// MD5 compute:
	ansMD5, rawMD5, codeMD5 := runJSONDispatch(t, "checksum", f, "--algo", "md5", "--json")
	if codeMD5 != 0 || ansMD5.Data["algorithm"] != "md5" || ansMD5.Data["hash"] != wantMD5 {
		t.Fatalf("hash md5: code=%d raw=%s", codeMD5, rawMD5)
	}

	// SHA-1 compute via shorthand --sha1:
	ansSHA1, rawSHA1, codeSHA1 := runJSONDispatch(t, "hash", f, "--sha1", "--json")
	if codeSHA1 != 0 || ansSHA1.Data["algorithm"] != "sha1" || ansSHA1.Data["hash"] != wantSHA1 {
		t.Fatalf("hash sha1: code=%d raw=%s", codeSHA1, rawSHA1)
	}

	// CRC32 compute via --algo crc32 and shorthand --crc32 (uppercase 8-hex IEEE):
	ansCRC, rawCRC, codeCRC := runJSONDispatch(t, "hash", f, "--algo", "crc32", "--json")
	if codeCRC != 0 || ansCRC.Data["algorithm"] != "crc32" || ansCRC.Data["hash"] != wantCRC32 {
		t.Fatalf("hash --algo crc32: code=%d raw=%s want=%s", codeCRC, rawCRC, wantCRC32)
	}
	ansCRCFlag, rawCRCFlag, codeCRCFlag := runJSONDispatch(t, "hash", f, "--crc32", "--json")
	if codeCRCFlag != 0 || ansCRCFlag.Data["algorithm"] != "crc32" || ansCRCFlag.Data["hash"] != wantCRC32 {
		t.Fatalf("hash --crc32: code=%d raw=%s want=%s", codeCRCFlag, rawCRCFlag, wantCRC32)
	}

	// Standard IEEE CRC32 vectors: "123456789" -> CBF43926, empty -> 00000000.
	vecFile := filepath.Join(tmp, "vector.bin")
	if err := os.WriteFile(vecFile, []byte("123456789"), 0o644); err != nil {
		t.Fatal(err)
	}
	ansVec1, rawVec1, codeVec1 := runJSONDispatch(t, "hash", vecFile, "--algo", "crc32", "--json")
	if codeVec1 != 0 || ansVec1.Data["algorithm"] != "crc32" || ansVec1.Data["hash"] != "CBF43926" {
		t.Fatalf("hash crc32 vector --algo: code=%d raw=%s", codeVec1, rawVec1)
	}
	ansVec2, rawVec2, codeVec2 := runJSONDispatch(t, "hash", vecFile, "--crc32", "--json")
	if codeVec2 != 0 || ansVec2.Data["algorithm"] != "crc32" || ansVec2.Data["hash"] != "CBF43926" {
		t.Fatalf("hash crc32 vector --crc32: code=%d raw=%s", codeVec2, rawVec2)
	}
	emptyFile := filepath.Join(tmp, "empty.bin")
	if err := os.WriteFile(emptyFile, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	ansEmpty, rawEmpty, codeEmpty := runJSONDispatch(t, "hash", emptyFile, "--crc32", "--json")
	if codeEmpty != 0 || ansEmpty.Data["algorithm"] != "crc32" || ansEmpty.Data["hash"] != "00000000" {
		t.Fatalf("hash crc32 empty: code=%d raw=%s", codeEmpty, rawEmpty)
	}

	// CRC32 --expect matches case-insensitively and reports canonical uppercase hex:
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"lowercase", []string{"hash", vecFile, "--crc32", "--expect", "cbf43926", "--json"}},
		{"uppercase", []string{"hash", vecFile, "--algo", "crc32", "--expect", "CBF43926", "--json"}},
		{"prefixed", []string{"hash", vecFile, "--expect", "crc32:cbf43926", "--json"}},
	} {
		ansExp, rawExp, codeExp := runJSONDispatch(t, tc.args...)
		if codeExp != 0 || ansExp.Verdict != string(VerdictPassed) || ansExp.Data["match"] != true ||
			ansExp.Data["expected"] != "CBF43926" || ansExp.Data["actual"] != "CBF43926" {
			t.Fatalf("hash crc32 --expect %s: code=%d raw=%s", tc.name, codeExp, rawExp)
		}
	}

	// CRC32 --expect mismatch (exit 1, checksum-mismatch):
	ansCRCDiff, rawCRCDiff, codeCRCDiff := runJSONDispatch(t, "hash", vecFile, "--crc32", "--expect", "00000000", "--json")
	if codeCRCDiff != 1 || ansCRCDiff.Status != "defect" || ansCRCDiff.Verdict != string(VerdictFailed) ||
		ansCRCDiff.Reason != "checksum-mismatch" || ansCRCDiff.Data["match"] != false {
		t.Fatalf("hash crc32 --expect mismatch: code=%d raw=%s", codeCRCDiff, rawCRCDiff)
	}

	// 8-hex --expect without --algo suggests --algo crc32:
	ansCRCHint, rawCRCHint, codeCRCHint := runJSONDispatch(t, "hash", vecFile, "--expect", "CBF43926", "--json")
	if codeCRCHint != 10 || ansCRCHint.Status != "refused" || !strings.Contains(ansCRCHint.Message, "--algo crc32") {
		t.Fatalf("hash crc32 length hint: code=%d msg=%q raw=%s", codeCRCHint, ansCRCHint.Message, rawCRCHint)
	}

	// Invalid algorithm error lists sha256, sha384, sha512, sha1, md5, crc32:
	ansBadAlgo, rawBadAlgo, codeBadAlgo := runJSONDispatch(t, "hash", vecFile, "--algo", "bogus", "--json")
	if codeBadAlgo != 10 || ansBadAlgo.Status != "refused" || !strings.Contains(ansBadAlgo.Message, "sha256, sha384, sha512, sha1, md5, crc32") {
		t.Fatalf("hash invalid algo: code=%d msg=%q raw=%s", codeBadAlgo, ansBadAlgo.Message, rawBadAlgo)
	}

	// --expect match (uppercase + sha256: prefix):
	ansMatch, rawMatch, codeMatch := runJSONDispatch(t, "hash", f, "--expect", "SHA256:"+strings.ToUpper(wantSHA256), "--json")
	if codeMatch != 0 || ansMatch.Verdict != string(VerdictPassed) || ansMatch.Data["match"] != true {
		t.Fatalf("hash --expect match: code=%d raw=%s", codeMatch, rawMatch)
	}

	// Change 1 byte -> --expect differs (exit 1, Failed, checksum-mismatch):
	payload[len(payload)-1] ^= 0x01
	if err := os.WriteFile(f, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	ansDiff, rawDiff, codeDiff := runJSONDispatch(t, "hash", f, "--expect", wantSHA256, "--json")
	if codeDiff != 1 || ansDiff.Status != "defect" || ansDiff.Verdict != string(VerdictFailed) || ansDiff.Reason != "checksum-mismatch" || ansDiff.Data["match"] != false {
		t.Fatalf("hash --expect differ: code=%d status=%s reason=%s raw=%s", codeDiff, ansDiff.Status, ansDiff.Reason, rawDiff)
	}

	// Wrong length without --algo gives exit 10 with --algo hint:
	ansHint, rawHint, codeHint := runJSONDispatch(t, "hash", f, "--expect", wantMD5, "--json")
	if codeHint != 10 || ansHint.Status != "refused" || !strings.Contains(ansHint.Message, "--algo md5") {
		t.Fatalf("hash --expect md5 length hint: code=%d msg=%q raw=%s", codeHint, ansHint.Message, rawHint)
	}
}

func TestHash_WriteAndCheckManifest(t *testing.T) {
	tmp := t.TempDir()
	root := filepath.Join(tmp, "tree")
	if err := os.MkdirAll(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	f1 := filepath.Join(root, "keep.txt")
	f2 := filepath.Join(root, "delete-me.txt")
	f3 := filepath.Join(root, "sub", "modify-me.txt")
	_ = os.WriteFile(f1, []byte("keep content"), 0o644)
	_ = os.WriteFile(f2, []byte("will be deleted"), 0o644)
	_ = os.WriteFile(f3, []byte("original bytes"), 0o644)

	manifest := filepath.Join(root, "SHA256SUMS.txt") // deliberately inside root to verify self-exclusion

	// Write manifest:
	ansW, rawW, codeW := runJSONDispatch(t, "hash", root, "--write", manifest, "--json")
	if codeW != 0 || ansW.Status != "done" || int(ansW.Numbers["hashedFiles"].(float64)) != 3 {
		t.Fatalf("hash --write: code=%d raw=%s", codeW, rawW)
	}

	// Re-writing without --force refuses (exit 10):
	ansNoForce, _, codeNoForce := runJSONDispatch(t, "hash", root, "--write", manifest, "--json")
	if codeNoForce != 10 || ansNoForce.Status != "refused" || !strings.Contains(ansNoForce.Message, "--force") {
		t.Fatalf("hash --write overwrite without --force: code=%d msg=%q", codeNoForce, ansNoForce.Message)
	}

	// Re-writing with --force succeeds:
	_, rawForce, codeForce := runJSONDispatch(t, "hash", root, "--write", manifest, "--force", "--json")
	if codeForce != 0 {
		t.Fatalf("hash --write --force: code=%d raw=%s", codeForce, rawForce)
	}

	// Check untouched tree -> Passed (exit 0):
	ansOK, rawOK, codeOK := runJSONDispatch(t, "hash", root, "--check", manifest, "--json")
	if codeOK != 0 || ansOK.Verdict != string(VerdictPassed) || int(ansOK.Numbers["matchedFiles"].(float64)) != 3 {
		t.Fatalf("hash --check untouched: code=%d raw=%s", codeOK, rawOK)
	}

	// Delete one file, modify one file, add one new file:
	_ = os.Remove(f2)
	_ = os.WriteFile(f3, []byte("tampered bytes"), 0o644)
	_ = os.WriteFile(filepath.Join(root, "added.txt"), []byte("brand new"), 0o644)

	ansCh, rawCh, codeCh := runJSONDispatch(t, "hash", root, "--check", manifest, "--json")
	if codeCh != 1 || ansCh.Status != "defect" || ansCh.Verdict != string(VerdictFailed) {
		t.Fatalf("hash --check mutated: code=%d status=%s raw=%s", codeCh, ansCh.Status, rawCh)
	}
	if int(ansCh.Numbers["matchedFiles"].(float64)) != 1 ||
		int(ansCh.Numbers["differedFiles"].(float64)) != 1 ||
		int(ansCh.Numbers["missingFiles"].(float64)) != 1 ||
		int(ansCh.Numbers["newFiles"].(float64)) != 1 {
		t.Fatalf("unexpected check counts: %v (raw=%s)", ansCh.Numbers, rawCh)
	}
	diffList := ansCh.Data["differed"].([]interface{})
	missList := ansCh.Data["missing"].([]interface{})
	newList := ansCh.Data["new"].([]interface{})
	if diffList[0].(map[string]interface{})["path"] != "sub/modify-me.txt" {
		t.Errorf("differed = %v, want sub/modify-me.txt", diffList)
	}
	if missList[0] != "delete-me.txt" {
		t.Errorf("missing = %v, want delete-me.txt", missList)
	}
	if newList[0] != "added.txt" {
		t.Errorf("new = %v, want added.txt", newList)
	}

	// MD5 manifest written with --md5 and checked WITHOUT --algo (auto-detected):
	md5Manifest := filepath.Join(tmp, "sums.md5")
	_, _, codeM1 := runJSONDispatch(t, "hash", root, "--md5", "--write", md5Manifest, "--json")
	if codeM1 != 0 {
		t.Fatalf("hash --md5 --write exit %d", codeM1)
	}
	ansM2, rawM2, codeM2 := runJSONDispatch(t, "hash", root, "--check", md5Manifest, "--json")
	if codeM2 != 0 || ansM2.Data["algorithm"] != "md5" {
		t.Fatalf("hash --check md5 auto-detect: code=%d raw=%s", codeM2, rawM2)
	}

	// CRC32 manifest written with --crc32 (uppercase 8-hex) and checked WITHOUT --algo:
	crcManifest := filepath.Join(tmp, "sums.crc32")
	_, rawC1, codeC1 := runJSONDispatch(t, "hash", root, "--crc32", "--write", crcManifest, "--json")
	if codeC1 != 0 {
		t.Fatalf("hash --crc32 --write: code=%d raw=%s", codeC1, rawC1)
	}
	crcBytes, err := os.ReadFile(crcManifest)
	if err != nil {
		t.Fatal(err)
	}
	var lowerLines []string
	for _, line := range strings.Split(strings.TrimSpace(string(crcBytes)), "\n") {
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "  ", 2)
		if len(parts) != 2 || len(parts[0]) != 8 || parts[0] != strings.ToUpper(parts[0]) {
			t.Fatalf("crc32 manifest line not uppercase 8-hex: %q", line)
		}
		lowerLines = append(lowerLines, strings.ToLower(parts[0])+"  "+parts[1])
	}
	if len(lowerLines) == 0 {
		t.Fatal("crc32 manifest is empty")
	}
	ansC2, rawC2, codeC2 := runJSONDispatch(t, "hash", root, "--check", crcManifest, "--json")
	if codeC2 != 0 || ansC2.Data["algorithm"] != "crc32" || ansC2.Verdict != string(VerdictPassed) {
		t.Fatalf("hash --check crc32 auto-detect: code=%d raw=%s", codeC2, rawC2)
	}
	crcLowerManifest := filepath.Join(tmp, "sums-lower.crc32")
	if err := os.WriteFile(crcLowerManifest, []byte(strings.Join(lowerLines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ansC3, rawC3, codeC3 := runJSONDispatch(t, "hash", root, "--check", crcLowerManifest, "--json")
	if codeC3 != 0 || ansC3.Data["algorithm"] != "crc32" || ansC3.Verdict != string(VerdictPassed) {
		t.Fatalf("hash --check lowercase crc32 manifest: code=%d raw=%s", codeC3, rawC3)
	}

	// Path traversal inside manifest is refused with exit 10:
	badManifest := filepath.Join(tmp, "evil.sha256")
	_ = os.WriteFile(badManifest, []byte(strings.Repeat("a", 64)+"  ../escape.txt\n"), 0o644)
	ansEvil, _, codeEvil := runJSONDispatch(t, "hash", root, "--check", badManifest, "--json")
	if codeEvil != 10 || ansEvil.Status != "refused" {
		t.Fatalf("manifest traversal: code=%d status=%s", codeEvil, ansEvil.Status)
	}
}

func TestInspect_UnreadableFolderMarksIncomplete(t *testing.T) {
	tmp := t.TempDir()
	okDir := filepath.Join(tmp, "readable")
	lockedDir := filepath.Join(tmp, "locked")
	_ = os.MkdirAll(okDir, 0o755)
	_ = os.MkdirAll(lockedDir, 0o755)
	_ = os.WriteFile(filepath.Join(okDir, "ok.txt"), []byte("hello"), 0o644)

	savedReadDir := inspectReadDir
	inspectReadDir = func(name string) ([]fs.DirEntry, error) {
		if strings.EqualFold(filepath.Clean(name), filepath.Clean(lockedDir)) {
			return nil, &os.PathError{Op: "open", Path: name, Err: syscall.ERROR_ACCESS_DENIED}
		}
		return os.ReadDir(name)
	}
	defer func() { inspectReadDir = savedReadDir }()

	// 1. list names "locked", sets incomplete=true, exits 12 (permission), still reports ok.txt:
	ansL, rawL, codeL := runJSONDispatch(t, "list", tmp, "--json")
	if codeL != 12 || ansL.Status != "refused" || ansL.Data["incomplete"] != true {
		t.Fatalf("list unreadable: code=%d status=%s raw=%s", codeL, ansL.Status, rawL)
	}
	if int(ansL.Numbers["matchedFiles"].(float64)) != 1 || int(ansL.Numbers["unreadableEntries"].(float64)) != 1 {
		t.Fatalf("list unreadable numbers: %v", ansL.Numbers)
	}
	unrL := ansL.Data["unreadable"].([]interface{})
	if len(unrL) != 1 || unrL[0].(map[string]interface{})["path"] != "locked" {
		t.Fatalf("list unreadable list = %v, want locked", unrL)
	}
	if unrL[0].(map[string]interface{})["reasonCode"] != "permission" || unrL[0].(map[string]interface{})["reason"] == "" {
		t.Errorf("list unreadable[0] = %v, want reasonCode=permission and non-empty reason", unrL[0])
	}
	if len(ansL.Items) != 1 || ansL.Items[0].ReasonCode != "permission" || ansL.Items[0].Reason == "" {
		t.Errorf("list items = %+v, want reasonCode=permission and non-empty reason", ansL.Items)
	}

	// 2. sizes names "locked", marks both overall and folder entry incomplete, exits 12:
	ansS, rawS, codeS := runJSONDispatch(t, "sizes", tmp, "--json")
	if codeS != 12 || ansS.Data["incomplete"] != true {
		t.Fatalf("sizes unreadable: code=%d raw=%s", codeS, rawS)
	}
	unrS := ansS.Data["unreadable"].([]interface{})
	if len(unrS) != 1 || unrS[0].(map[string]interface{})["reasonCode"] != "permission" || unrS[0].(map[string]interface{})["reason"] == "" {
		t.Errorf("sizes unreadable[0] = %v, want reasonCode=permission and non-empty reason", unrS)
	}
	foundLocked := false
	for _, rawF := range ansS.Data["folders"].([]interface{}) {
		fm := rawF.(map[string]interface{})
		if fm["path"] == "locked" && fm["incomplete"] == true {
			foundLocked = true
		}
	}
	if !foundLocked {
		t.Errorf("sizes did not mark locked folder entry incomplete: %s", rawS)
	}

	// 3. hash names "locked", marks incomplete=true, exits 12, still hashes ok.txt:
	ansH, rawH, codeH := runJSONDispatch(t, "hash", tmp, "--json")
	if codeH != 12 || ansH.Data["incomplete"] != true || int(ansH.Numbers["hashedFiles"].(float64)) != 1 {
		t.Fatalf("hash unreadable: code=%d raw=%s", codeH, rawH)
	}
}

func TestInspect_HelpAndManifestAndBatch(t *testing.T) {
	// Help cross-references hash and rehash cleanly:
	if !strings.Contains(shortUsage, "list") || !strings.Contains(shortUsage, "sizes") || !strings.Contains(shortUsage, "hash") {
		t.Errorf("shortUsage missing list/sizes/hash")
	}
	if !strings.Contains(fullUsageText(), "use 'filedo hash'") || !strings.Contains(fullUsageText(), "use 'filedo rehash'") {
		t.Errorf("usage missing hash <-> rehash cross-reference")
	}

	// Manifest lists list, sizes, hash:
	var m appCmdManifest
	if err := json.Unmarshal(appCmdManifestBytes(), &m); err != nil {
		t.Fatalf("unmarshal embedded manifest: %v", err)
	}
	seen := map[string]appCmdFamilyOp{}
	for _, fam := range m.Families {
		for _, op := range fam.Operations {
			seen[op.Name] = op
		}
	}
	for _, name := range []string{"list", "sizes", "hash"} {
		op, ok := seen[name]
		if !ok || !op.SupportsJSON || len(op.Options) == 0 {
			t.Errorf("embedded manifest missing or incomplete for %q: %+v", name, op)
		}
	}

	// Verify verbOf mappings:
	for alias, want := range map[string]string{
		"list": "list", "ls": "list",
		"sizes": "sizes", "size": "sizes", "du": "sizes",
		"hash": "hash", "checksum": "hash",
	} {
		if got := verbOf(alias); got != want {
			t.Errorf("verbOf(%q) = %q, want %q", alias, got, want)
		}
	}

	// Verify errRunStopped check helper doesn't crash with nil handler:
	_ = errors.Is(errRunStopped, errRunStopped)
}

// FILEDO-1279: a name may end in a space; blanks after a name in a list written by hand are still no part of it.
func TestHash_ListKeepsANameEndingInASpace(t *testing.T) {
	root, list := t.TempDir(), filepath.Join(t.TempDir(), "sums.txt")
	for _, name := range []string{"plain", "blank "} {
		if err := os.WriteFile(fsx.Child(root, name), []byte(name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _, raw, code := runJSONDispatch(t, "hash", root, "--write", list, "--json"); code != 0 {
		t.Fatalf("write: code=%d raw=%s", code, raw)
	}
	if _, raw, code := runJSONDispatch(t, "hash", root, "--check", list, "--json"); code != 0 {
		t.Fatalf("check: code=%d raw=%s", code, raw)
	}
	data, err := os.ReadFile(list)
	if err != nil {
		t.Fatal(err)
	}
	byHand := strings.Replace(string(data), "  plain", "  plain  ", 1)
	if byHand == string(data) {
		t.Fatalf("no such line in %q", data)
	}
	if err := os.WriteFile(list, []byte(byHand), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, raw, code := runJSONDispatch(t, "hash", root, "--check", list, "--json"); code != 0 {
		t.Fatalf("blanks at the end of a line: code=%d raw=%s", code, raw)
	}
	if _, raw, code := runJSONDispatch(t, "hash", filepath.Join(root, "plain"), "--check", list, "--json"); code != 0 {
		t.Fatalf("one file: code=%d raw=%s", code, raw)
	}
}

func TestInspect_InvalidPathSyntaxVsMissingTarget(t *testing.T) {
	t.Setenv("FILEDO_STATE_DIR", t.TempDir())
	tmp := t.TempDir()
	missing := filepath.Join(tmp, "nonexistent-dir-99999")

	// 1. Well-formed missing directory stays exit 11, not-proven, target-missing.
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"list", []string{"list", missing, "--depth", "1", "--type", "file", "--json", "nohist"}},
		{"sizes", []string{"sizes", missing, "--depth", "1", "--json", "nohist"}},
	} {
		ans, raw, code := runJSONDispatch(t, tc.args...)
		if code != 11 || ans.Status != "not-proven" || ans.Verdict != string(VerdictNotProven) || ans.Reason != "target-missing" {
			t.Errorf("%s missing: code=%d status=%q verdict=%q reason=%q raw=%s", tc.name, code, ans.Status, ans.Verdict, ans.Reason, raw)
		}
	}

	// 2. Syntactically invalid Windows paths return exit 10, refused, bad-argument.
	for _, bad := range []string{
		filepath.Join(tmp, "bad|name"),
		filepath.Join(tmp, "bad<name"),
		filepath.Join(tmp, "bad\x00name"),
	} {
		for _, tc := range []struct {
			name string
			args []string
		}{
			{"list", []string{"list", bad, "--depth", "1", "--type", "file", "--json", "nohist"}},
			{"sizes", []string{"sizes", bad, "--depth", "1", "--json", "nohist"}},
		} {
			ans, raw, code := runJSONDispatch(t, tc.args...)
			if code != 10 || ans.Status != "refused" || ans.Verdict != string(VerdictNotProven) || ans.Reason != reasonBadArgument {
				t.Errorf("%s bad=%q: code=%d status=%q verdict=%q reason=%q raw=%s", tc.name, bad, code, ans.Status, ans.Verdict, ans.Reason, raw)
			}
		}
	}

	// 3. Multi-target list with an invalid-syntax path returns exit 10, refused, bad-argument.
	badMany := filepath.Join(tmp, "bad|name")
	ansMany, rawMany, codeMany := runJSONDispatch(t, "list", tmp, badMany, "--depth", "1", "--json", "nohist")
	if codeMany != 10 || ansMany.Status != "refused" || ansMany.Reason != reasonBadArgument {
		t.Fatalf("list many bad path: code=%d status=%q reason=%q raw=%s", codeMany, ansMany.Status, ansMany.Reason, rawMany)
	}
	roots, ok := ansMany.Data["roots"].([]interface{})
	if !ok || len(roots) != 2 {
		t.Fatalf("list many roots = %#v, want 2 entries (%s)", ansMany.Data["roots"], rawMany)
	}
	if roots[0].(map[string]interface{})["status"] != "listed" || roots[1].(map[string]interface{})["status"] != "unreadable" {
		t.Errorf("list many root statuses = [%v, %v], want [listed, unreadable]",
			roots[0].(map[string]interface{})["status"], roots[1].(map[string]interface{})["status"])
	}
	badRoot := roots[1].(map[string]interface{})
	if badRoot["reasonCode"] != reasonBadArgument || badRoot["reason"] == "" {
		t.Errorf("list many bad root = %v, want reasonCode=%q and non-empty reason", badRoot, reasonBadArgument)
	}
	unrMany := ansMany.Data["unreadable"].([]interface{})
	if len(unrMany) != 1 || unrMany[0].(map[string]interface{})["reasonCode"] != reasonBadArgument || unrMany[0].(map[string]interface{})["reason"] == "" {
		t.Errorf("list many unreadable = %v, want reasonCode=%q and non-empty reason", unrMany, reasonBadArgument)
	}
	if len(ansMany.Items) != 1 || ansMany.Items[0].ReasonCode != reasonBadArgument || ansMany.Items[0].Reason == "" {
		t.Errorf("list many items = %+v, want reasonCode=%q and non-empty reason", ansMany.Items, reasonBadArgument)
	}
}
