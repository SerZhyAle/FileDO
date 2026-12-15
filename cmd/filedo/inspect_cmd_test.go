//go:build windows

package main

import (
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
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

	// 2. sizes names "locked", marks both overall and folder entry incomplete, exits 12:
	ansS, rawS, codeS := runJSONDispatch(t, "sizes", tmp, "--json")
	if codeS != 12 || ansS.Data["incomplete"] != true {
		t.Fatalf("sizes unreadable: code=%d raw=%s", codeS, rawS)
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
	if err := json.Unmarshal(appCmdManifestBytes, &m); err != nil {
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
