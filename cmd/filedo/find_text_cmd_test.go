//go:build windows

package main

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"filedo/statedir"

	"golang.org/x/sys/windows"
	"golang.org/x/text/encoding/charmap"
)

func encodeUTF16Test(s string, bigEndian, withBOM bool) []byte {
	units := utf16.Encode([]rune(s))
	off := 0
	if withBOM {
		off = 2
	}
	out := make([]byte, off+len(units)*2)
	if withBOM {
		if bigEndian {
			out[0], out[1] = 0xFE, 0xFF
		} else {
			out[0], out[1] = 0xFF, 0xFE
		}
	}
	for i, u := range units {
		if bigEndian {
			binary.BigEndian.PutUint16(out[off+i*2:], u)
		} else {
			binary.LittleEndian.PutUint16(out[off+i*2:], u)
		}
	}
	return out
}

func TestFindText_EncodingsAndAlias(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	dir := t.TempDir()

	needle := "Привет"
	utf8Path := filepath.Join(dir, "u8.txt")
	utf8BOMPath := filepath.Join(dir, "u8bom.txt")
	u16lePath := filepath.Join(dir, "u16le.txt")
	u16bePath := filepath.Join(dir, "u16be.txt")
	cp1251Path := filepath.Join(dir, "cp1251.txt")
	binPath := filepath.Join(dir, "bin.dat")

	if err := os.WriteFile(utf8Path, []byte("first line\nПривет, UTF-8!\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(utf8BOMPath, append([]byte{0xEF, 0xBB, 0xBF}, []byte("Привет, BOM!\n")...), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(u16lePath, encodeUTF16Test("Line 1\r\nПривет, UTF-16LE!\r\n", false, true), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(u16bePath, encodeUTF16Test("Привет, UTF-16BE!\n", true, true), 0o644); err != nil {
		t.Fatal(err)
	}
	cp1251Bytes, err := charmap.Windows1251.NewEncoder().Bytes([]byte("Вторая строка\r\nПривет, Windows-1251!\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cp1251Path, cp1251Bytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(binPath, []byte{0x00, 0x01, 0x02, 0x03, 'P', 'R', 'I', 'V'}, 0o644); err != nil {
		t.Fatal(err)
	}

	ans, raw, code := runJSONDispatch(t, "search-text", dir, "--pattern", needle, "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("find-text failed: code=%d raw=%s", code, raw)
	}
	if ans.Numbers["matchedFiles"] != float64(5) || ans.Numbers["matchCount"] != float64(5) {
		t.Fatalf("expected 5 matched files/hits, got numbers=%v raw=%s", ans.Numbers, raw)
	}
	if ans.Numbers["skippedBinary"] != float64(1) {
		t.Fatalf("expected skippedBinary=1, got %v", ans.Numbers["skippedBinary"])
	}

	// Explicit --encoding utf-16le searches BOM-less UTF-16LE files.
	u16NoBOMDir := t.TempDir()
	u16NoBOM := filepath.Join(u16NoBOMDir, "nobom.txt")
	if err := os.WriteFile(u16NoBOM, encodeUTF16Test("Alpha\r\nNeedleHere\r\n", false, false), 0o644); err != nil {
		t.Fatal(err)
	}
	ans2, raw2, code2 := runJSONDispatch(t, "find-text", u16NoBOMDir, "--pattern", "NeedleHere", "--encoding", "utf-16le", "--json")
	if code2 != 0 || ans2.Numbers["matchCount"] != float64(1) {
		t.Fatalf("explicit utf-16le search failed: code=%d raw=%s", code2, raw2)
	}
}

func TestFindText_RegexIgnoreCaseMaxMatchesAndFilesOnly(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	dir := t.TempDir()

	f1 := filepath.Join(dir, "a.txt")
	f2 := filepath.Join(dir, "b.txt")
	if err := os.WriteFile(f1, []byte("hello world\nHELLO again\nitem-123\nitem-456\nпривет МИР\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f2, []byte("Hello there\nitem-789\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	ans, raw, code := runJSONDispatch(t, "find-text", dir, "--pattern", "привет мир", "--ignore-case", "--json")
	if code != 0 || ans.Numbers["matchCount"] != float64(1) {
		t.Fatalf("ignore-case cyrillic failed: code=%d raw=%s", code, raw)
	}

	ans, raw, code = runJSONDispatch(t, "find-text", dir, "--pattern", `item-\d+`, "--regex", "--json")
	if code != 0 || ans.Numbers["matchCount"] != float64(3) || ans.Numbers["matchedFiles"] != float64(2) {
		t.Fatalf("regex failed: code=%d raw=%s", code, raw)
	}

	ans, raw, code = runJSONDispatch(t, "find-text", dir, "--pattern", "hello", "--ignore-case", "--max-matches", "2", "--json")
	if code != 0 || ans.Numbers["matchCount"] != float64(2) || ans.Data["truncated"] != true {
		t.Fatalf("max-matches failed: code=%d raw=%s", code, raw)
	}

	ans, raw, code = runJSONDispatch(t, "find-text", dir, "--pattern", "hello", "--ignore-case", "--files-only", "--json")
	if code != 0 || ans.Numbers["matchedFiles"] != float64(2) || ans.Numbers["matchCount"] != float64(2) {
		t.Fatalf("files-only failed: code=%d raw=%s", code, raw)
	}
	if _, hasMatches := ans.Data["matches"]; hasMatches {
		t.Fatalf("files-only should omit matches array: %s", raw)
	}
}

func TestFindText_Filters(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	dir := t.TempDir()
	sub := filepath.Join(dir, "sub")
	skipDir := filepath.Join(dir, "node_modules")
	gitDir := filepath.Join(dir, ".git")
	for _, d := range []string{sub, skipDir, gitDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	oldFile := filepath.Join(dir, "old.txt")
	newFile := filepath.Join(dir, "new.txt")
	logFile := filepath.Join(dir, "skip.log")
	deepFile := filepath.Join(sub, "deep.txt")
	ignoredDirFile := filepath.Join(skipDir, "pkg.txt")
	gitFile := filepath.Join(gitDir, "config")
	bigFile := filepath.Join(dir, "big.txt")

	for p, content := range map[string]string{
		oldFile:        "needle\n",
		newFile:        "needle\n",
		logFile:        "needle\n",
		deepFile:       "needle\n",
		ignoredDirFile: "needle\n",
		gitFile:        "needle\n",
		bigFile:        "needle " + strings.Repeat("x", 2048) + "\n",
	} {
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	oldTime := time.Now().Add(-72 * time.Hour)
	if err := os.Chtimes(oldFile, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}

	ans, raw, code := runJSONDispatch(t, "find-text", dir, "--pattern", "needle",
		"--name", "*.txt", "--exclude", "node_modules", "--exclude", "big.txt",
		"--depth", "1", "--newer", "24h", "--json")
	if code != 0 || ans.Numbers["matchedFiles"] != float64(1) {
		t.Fatalf("combined filters expected 1 file (new.txt), got code=%d raw=%s", code, raw)
	}
	files, _ := ans.Data["files"].([]interface{})
	if len(files) != 1 || files[0] != newFile {
		t.Fatalf("expected [%s], got %v", newFile, files)
	}

	ans, raw, code = runJSONDispatch(t, "find-text", dir, "--pattern", "needle", "--min-size", "1K", "--json")
	if code != 0 || ans.Numbers["matchedFiles"] != float64(1) {
		t.Fatalf("--min-size failed: code=%d raw=%s", code, raw)
	}

	ans, raw, code = runJSONDispatch(t, "find-text", dir, "--pattern", "needle", "--older", "24h", "--json")
	if code != 0 || ans.Numbers["matchedFiles"] != float64(1) {
		t.Fatalf("--older failed: code=%d raw=%s", code, raw)
	}

	ans, raw, code = runJSONDispatch(t, "find-text", dir, "--pattern", "needle", "--name", "config", "--include-git", "--json")
	if code != 0 || ans.Numbers["matchedFiles"] != float64(1) {
		t.Fatalf("--include-git failed: code=%d raw=%s", code, raw)
	}
}

func TestFindText_StreamingEvents(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	dir := t.TempDir()
	evFile := filepath.Join(t.TempDir(), "events.jsonl")

	f := filepath.Join(dir, "sample.txt")
	if err := os.WriteFile(f, []byte("one\ntwo target here\nthree target\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	savedEM := globalEventManager
	savedInterval := jobProgressInterval
	jobProgressInterval = 0
	em, err := InitEventManager(evFile)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		em.Close()
		globalEventManager = savedEM
		jobProgressInterval = savedInterval
	}()

	ans, raw, code := runJSONDispatch(t, "find-text", dir, "--pattern", "target", "--json")
	if code != 0 || ans.Numbers["matchCount"] != float64(2) {
		t.Fatalf("find-text with events failed: code=%d raw=%s", code, raw)
	}
	em.Close()

	evBytes, err := os.ReadFile(evFile)
	if err != nil {
		t.Fatal(err)
	}
	var gotProgress, gotMatch, gotResult int
	for _, line := range strings.Split(strings.TrimSpace(string(evBytes)), "\n") {
		if line == "" {
			continue
		}
		var ev Event
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("invalid event json %q: %v", line, err)
		}
		switch ev.Kind {
		case EventKindProgress:
			gotProgress++
		case EventKindFinding:
			if ev.Data["type"] == "match" {
				gotMatch++
			}
		case EventKindResult:
			gotResult++
		}
	}
	if gotProgress < 1 || gotMatch != 2 || gotResult != 1 {
		t.Fatalf("unexpected events: progress=%d match=%d result=%d\n%s", gotProgress, gotMatch, gotResult, string(evBytes))
	}
}

func TestFindText_StopInterrupt(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	dir := t.TempDir()
	f := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(f, []byte("alpha\nbeta\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	savedIH := globalInterruptHandler
	defer func() {
		globalInterruptHandler = savedIH
		resetRunOutcome()
	}()

	ih := newInterruptHandlerNoSignals()
	ih.Interrupt()
	globalInterruptHandler = ih
	resetRunOutcome()
	savedNoHist := noHistoryFlag
	defer func() { noHistoryFlag = savedNoHist }()
	noHistoryFlag = true
	savedMode := jsonOutputMode
	jsonOutputMode = true
	defer func() { jsonOutputMode = savedMode }()

	out := captureStdout(t, func() {
		_ = dispatchLine([]string{"find-text", dir, "--pattern", "alpha"}, NewHistoryLogger(nil), false)
		finishRun()
	})
	if globalExitCode != 16 {
		t.Fatalf("expected exit 16 on pre-stopped run, got %d out=%s", globalExitCode, out)
	}

	// Mid-file cooperative stop stops promptly.
	bigText := strings.Repeat("match line\n", 1000)
	hits, _, stopped := findLiteralMatchesInText(f, "a.txt", "utf-8", bigText, "match", false, false, -1, func() bool { return true }, nil)
	if !stopped || len(hits) != 0 {
		t.Fatalf("expected immediate cooperative stop, got stopped=%v hits=%d", stopped, len(hits))
	}
}

func TestFindText_UnreadableCountingAndListOut(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	dir := t.TempDir()
	listOut := filepath.Join(t.TempDir(), "found.txt")

	good := filepath.Join(dir, "good.txt")
	locked := filepath.Join(dir, "locked.txt")
	if err := os.WriteFile(good, []byte("needle ok\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(locked, []byte("needle locked\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	savedOpen := inspectOpen
	inspectOpen = func(name string) (*os.File, error) {
		if strings.EqualFold(filepath.Clean(name), filepath.Clean(locked)) {
			return nil, os.ErrPermission
		}
		return savedOpen(name)
	}
	defer func() { inspectOpen = savedOpen }()

	ans, raw, code := runJSONDispatch(t, "find-text", dir, "--pattern", "needle", "--list-out", listOut, "--json")
	if code != 12 {
		t.Fatalf("expected exit 12 (permission/incomplete), got %d raw=%s", code, raw)
	}
	if ans.Numbers["unreadableCount"] != float64(1) || ans.Numbers["matchedFiles"] != float64(1) || ans.Data["incomplete"] != true {
		t.Fatalf("expected unreadableCount=1 matchedFiles=1 incomplete=true, got %s", raw)
	}

	// --list-out is UTF-8 no-BOM LF and readable by readItemsFile.
	data, err := os.ReadFile(listOut)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.HasPrefix(data, []byte{0xEF, 0xBB, 0xBF}) {
		t.Fatalf("--list-out must not write a BOM")
	}
	items, err := readItemsFile(listOut)
	if err != nil || len(items) != 1 || items[0] != good {
		t.Fatalf("readItemsFile(%s) = %v, %v; want [%s]", listOut, items, err, good)
	}

	// Refuses silent overwrite; allows explicit --overwrite.
	inspectOpen = savedOpen
	_, raw2, code2 := runJSONDispatch(t, "find-text", good, "--pattern", "needle", "--list-out", listOut, "--json")
	if code2 == 0 {
		t.Fatalf("expected refusal when overwriting existing --list-out without --overwrite: %s", raw2)
	}
	_, raw3, code3 := runJSONDispatch(t, "find-text", good, "--pattern", "needle", "--list-out", listOut, "--overwrite", "--json")
	if code3 != 0 {
		t.Fatalf("expected --overwrite to succeed: code=%d raw=%s", code3, raw3)
	}
}

func TestFindText_ArgValidationAndReadOnlyGuards(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	dir := t.TempDir()
	f := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(f, []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cases := [][]string{
		{"find-text"},
		{"find-text", dir},
		{"find-text", dir, "--pattern", "a", "--bogus"},
		{"find-text", dir, "--pattern", "a", "--min-size", "100", "--max-size", "10"},
		{"find-text", dir, "--pattern", "a", "--overwrite"},
		{"find-text", f, "--pattern", "a", "--atomic"},
		{"find-text", f, "--pattern", "a", "--dry-run"},
		{"find-text", f, "--pattern", "a", "--plan-out", filepath.Join(dir, "p.json")},
		{"find-text", f, "--pattern", "a", "--max-files", "1"},
	}
	for _, tc := range cases {
		args := append(append([]string(nil), tc...), "--json")
		_, raw, code := runJSONDispatch(t, args...)
		if code != 10 {
			t.Fatalf("%v expected exit 10, got %d (%s)", tc, code, raw)
		}
	}

	_, raw, code := runJSONDispatch(t, "find-text", filepath.Join(dir, "missing"), "--pattern", "a", "--json")
	if code != 11 {
		t.Fatalf("missing target expected exit 11, got %d (%s)", code, raw)
	}

	ans, raw, code := runJSONDispatch(t, "chain", "--step", fmt.Sprintf("find-text %q --pattern hello", f), "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("chain find-text failed: code=%d raw=%s", code, raw)
	}
}

func TestFindText_ManyPatternsAndContext(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	dir := t.TempDir()
	body := "l1\nalpha\nl3\nalpha\nl5\nl6\nl7\nbeta\nl9\n"
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}

	ans, raw, code := runJSONDispatch(t, "find-text", dir, "--pattern", "alpha", "--pattern", "beta", "--pattern", "nothing", "--context", "1", "--json")
	results, _ := ans.Data["results"].([]interface{})
	if code != 0 || len(results) != 3 || ans.Numbers["matchCount"] != float64(3) {
		t.Fatalf("multi failed: code=%d raw=%s", code, raw)
	}
	first := results[0].(map[string]interface{})
	blocks := first["blocks"].([]interface{})
	if first["matchCount"] != float64(2) || len(blocks) != 1 {
		t.Fatalf("overlapping blocks not merged: %s", raw)
	}
	b := blocks[0].(map[string]interface{})
	if b["startLine"] != float64(1) || b["endLine"] != float64(5) || len(b["lines"].([]interface{})) != 5 {
		t.Fatalf("wrong block bounds: %s", raw)
	}
	if none := results[2].(map[string]interface{}); none["matchCount"] != float64(0) || len(none["blocks"].([]interface{})) != 0 {
		t.Fatalf("empty answer wrong: %s", raw)
	}

	// --max-matches is per pattern.
	ans, raw, code = runJSONDispatch(t, "find-text", dir, "--pattern", "alpha", "--pattern", "beta", "--max-matches", "1", "--json")
	if code != 0 || ans.Numbers["matchCount"] != float64(2) || ans.Data["truncated"] != true {
		t.Fatalf("per-pattern limit failed: code=%d raw=%s", code, raw)
	}

	// One pattern and no context keeps the earlier answer shape.
	ans, raw, code = runJSONDispatch(t, "find-text", dir, "--pattern", "alpha", "--json")
	for _, key := range []string{"results", "patterns", "blocks", "contextTruncated"} {
		if _, ok := ans.Data[key]; ok {
			t.Fatalf("unexpected %q: %s", key, raw)
		}
	}
	if code != 0 || ans.Data["pattern"] != "alpha" {
		t.Fatalf("single failed: code=%d raw=%s", code, raw)
	}

	cut, was := limitFindTextBlocks([]findTextBlock{{StartLine: 1, EndLine: 3, MatchLines: []int{3}, Lines: []string{"aaaa", "bbbb", "cccc"}}}, 11)
	if !was || len(cut) != 1 || !cut[0].Cut || cut[0].EndLine != 2 || len(cut[0].MatchLines) != 0 {
		t.Fatalf("cut mark wrong: %v %+v", was, cut)
	}

	if _, raw, code = runJSONDispatch(t, "find-text", dir, "--pattern", "a", "--context", "2", "--files-only", "--json"); code != 10 {
		t.Fatalf("context with files-only: code=%d raw=%s", code, raw)
	}
}

// Nothing found is an empty list, an empty match is still a match, and the line end
// at the end of a file starts no further line.
func TestFindTextCLI_NothingFoundAndEmptyMatches(t *testing.T) {
	dir := t.TempDir()
	for name, text := range map[string]string{"a.txt": "a\n\nb\n", "crlf.txt": "a\r\n\r\nb\r\n", "none.txt": "a\nb\n", "open.txt": "a\n\nb", "empty.txt": ""} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ans, raw, code := runJSONDispatch(t, "find-text", dir, "--pattern", "^$", "--regex", "--json")
	matches := ans.Data["matches"].([]interface{})
	if code != 0 || len(matches) != 3 {
		t.Fatalf("want one empty line in a.txt, crlf.txt and open.txt: code=%d raw=%s", code, raw)
	}
	for _, m := range matches {
		m := m.(map[string]interface{})
		if m["line"] != float64(2) || m["match"] != "" || m["snippet"] != "" {
			t.Fatalf("wrong empty match %v", m)
		}
	}
	for _, args := range [][]string{{"--pattern", "zz"}, {"--pattern", "zz", "--files-only"}, {"--pattern", "zz", "--pattern", "yy"}} {
		_, raw, code := runJSONDispatch(t, append([]string{"find-text", dir, "--json"}, args...)...)
		if code != 0 || strings.Contains(raw, "null") {
			t.Fatalf("%v: code=%d raw=%s", args, code, raw)
		}
	}
}

func TestFindText_BinaryBytes(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	dir := t.TempDir()
	bin := filepath.Join(dir, "a.exe")
	if err := os.WriteFile(bin, []byte("MZ\x00\x01<longPathAware>\x00\xffLONGPATHAWARE\x00"), 0o644); err != nil {
		t.Fatal(err)
	}

	ans, raw, code := runJSONDispatch(t, "find-text", dir, "--pattern", "longPathAware", "--json")
	if code != 0 || ans.Numbers["matchCount"] != float64(0) || ans.Numbers["skippedBinary"] != float64(1) {
		t.Fatalf("default must skip binary: code=%d raw=%s", code, raw)
	}

	ans, raw, code = runJSONDispatch(t, "find-text", dir, "--pattern", "longPathAware", "--binary", "--json")
	if code != 0 || ans.Numbers["matchCount"] != float64(1) || ans.Numbers["skippedBinary"] != float64(0) || !strings.Contains(raw, `"offset":5`) {
		t.Fatalf("binary search failed: code=%d raw=%s", code, raw)
	}

	ans, raw, code = runJSONDispatch(t, "find-text", dir, "--pattern", "longpathaware", "--binary", "--ignore-case", "--json")
	if code != 0 || ans.Numbers["matchCount"] != float64(2) {
		t.Fatalf("binary ignore-case failed: code=%d raw=%s", code, raw)
	}

	for _, extra := range [][]string{{"--regex"}, {"--context", "1"}, {"--encoding", "utf-8"}} {
		args := append([]string{"find-text", dir, "--pattern", "a", "--binary", "--json"}, extra...)
		if _, raw, code = runJSONDispatch(t, args...); code != 10 {
			t.Fatalf("--binary with %v: code=%d raw=%s", extra, code, raw)
		}
	}
	if _, raw, code = runJSONDispatch(t, "find-text", dir, "--pattern", "é", "--binary", "--json"); code != 10 {
		t.Fatalf("non-ASCII pattern: code=%d raw=%s", code, raw)
	}
}

func TestFindText_ShareDeleteReadsPastHeadProbe(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	dir := t.TempDir()
	target := filepath.Join(dir, "large-shared.txt")
	// Put the needle past binaryHeadProbeBytes so the full-body read path is exercised.
	content := strings.Repeat("padding line\n", binaryHeadProbeBytes/10) + "shared-needle\n"
	if err := os.WriteFile(target, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	ptr, err := windows.UTF16PtrFromString(target)
	if err != nil {
		t.Fatal(err)
	}
	const shareAll = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE
	h, err := windows.CreateFile(ptr, windows.GENERIC_READ|windows.DELETE, shareAll, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_DELETE_ON_CLOSE, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)

	for _, scope := range []string{target, dir} {
		ans, raw, code := runJSONDispatch(t, "find-text", scope, "--pattern", "shared-needle", "--json")
		if code != 0 || ans.Numbers["matchCount"] != float64(1) || ans.Numbers["matchedFiles"] != float64(1) {
			t.Fatalf("find-text %s while DeleteOnClose held: code=%d raw=%s", scope, code, raw)
		}
	}
}

func TestFindText_AsymmetricContextAndMultiline(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	dir := t.TempDir()
	f := filepath.Join(dir, "sample.txt")
	body := "l1\nl2\nSTART " + strings.Repeat("a", 40) + "\r\nmid\r\n" + strings.Repeat("b", 40) + " END\r\nl6\r\nl7\r\n"
	if err := os.WriteFile(f, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	oldFile := filepath.Join(dir, "old.txt")
	if err := os.WriteFile(oldFile, []byte("legacy-age-hit\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-72 * time.Hour)
	if err := os.Chtimes(oldFile, past, past); err != nil {
		t.Fatal(err)
	}

	// Parser precedence: --context sets both sides, explicit --before/--after override in any order.
	now := time.Now()
	for _, tc := range []struct {
		args       []string
		wantBefore int
		wantAfter  int
		wantOlder  bool
	}{
		{[]string{f, "--pattern", "x", "--context", "2", "--after", "5"}, 2, 5, false},
		{[]string{f, "--pattern", "x", "--after", "5", "--context", "2"}, 2, 5, false},
		{[]string{f, "--pattern", "x", "--before", "3"}, 3, 0, false},
		{[]string{f, "--pattern", "x", "-B", "4", "-A", "1"}, 4, 1, false},
		{[]string{f, "--pattern", "x", "--context", "2", "--after", "0"}, 2, 0, false},
		{[]string{f, "--pattern", "x", "--before", "24h"}, 0, 0, true},
	} {
		o, err := parseFindTextArgs(tc.args, now)
		if err != nil {
			t.Fatalf("%v: %v", tc.args, err)
		}
		if o.before != tc.wantBefore || o.after != tc.wantAfter || o.hasOlder != tc.wantOlder {
			t.Fatalf("%v: got before=%d after=%d hasOlder=%v, want %d/%d/%v",
				tc.args, o.before, o.after, o.hasOlder, tc.wantBefore, tc.wantAfter, tc.wantOlder)
		}
	}

	// Asymmetric context blocks on live CLI output.
	ans, raw, code := runJSONDispatch(t, "find-text", f, "--pattern", "mid", "-B", "1", "-A", "2", "--json")
	if code != 0 {
		t.Fatalf("-B 1 -A 2 failed: code=%d raw=%s", code, raw)
	}
	b := ans.Data["blocks"].([]interface{})[0].(map[string]interface{})
	if b["startLine"] != float64(3) || b["endLine"] != float64(6) {
		t.Fatalf("asymmetric bounds want 3..6, got %s", raw)
	}

	// Legacy --before <dur> still filters older files.
	ans, raw, code = runJSONDispatch(t, "find-text", dir, "--pattern", "legacy-age-hit", "--before", "24h", "--json")
	if code != 0 || ans.Numbers["matchedFiles"] != float64(1) {
		t.Fatalf("legacy --before 24h failed: code=%d raw=%s", code, raw)
	}

	// --regex --multiline enables dotall while preserving ^/$ line anchors, and keeps full span under small --max-line-chars.
	ans, raw, code = runJSONDispatch(t, "find-text", f, "--pattern", `^START.*END$`, "--regex", "-U", "--max-line-chars", "12", "--before", "1", "--after", "1", "--compact", "--json")
	if code != 0 || ans.Numbers["matchCount"] != float64(1) {
		t.Fatalf("regex multiline failed: code=%d raw=%s", code, raw)
	}
	cFile := ans.Data["files"].([]interface{})[0].(map[string]interface{})
	cb := cFile["blocks"].([]interface{})[0].(map[string]interface{})
	if cb["startLine"] != float64(2) || cb["endLine"] != float64(6) {
		t.Fatalf("multiline span truncated: want 2..6, got %s", raw)
	}
	if len(cb["lines"].([]interface{})) != 5 {
		t.Fatalf("multiline block lines want 5, got %s", raw)
	}

	// Case-insensitive multiline literal matching works across CRLF with full span preserved.
	ans, raw, code = runJSONDispatch(t, "find-text", f, "--pattern", "start "+strings.Repeat("A", 40)+"\nMID\n"+strings.Repeat("B", 40)+" end", "-i", "--max-line-chars", "10", "--after", "1", "--json")
	if code != 0 || ans.Numbers["matchCount"] != float64(1) {
		t.Fatalf("case-insensitive multiline literal failed: code=%d raw=%s", code, raw)
	}
	lb := ans.Data["blocks"].([]interface{})[0].(map[string]interface{})
	if lb["startLine"] != float64(3) || lb["endLine"] != float64(6) {
		t.Fatalf("literal multiline span want 3..6, got %s", raw)
	}

	// Refusals: context with --files-only, --binary, --in-archive; --multiline with --binary, --in-archive.
	zipPath := filepath.Join(dir, "a.zip")
	if err := os.WriteFile(zipPath, []byte("PK\x05\x06"+strings.Repeat("\x00", 18)), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, tc := range [][]string{
		{"find-text", f, "--pattern", "x", "--before", "1", "--files-only"},
		{"find-text", f, "--pattern", "x", "--after", "1", "--files-only"},
		{"find-text", f, "--pattern", "x", "--before", "1", "--binary"},
		{"find-text", f, "--pattern", "x", "--after", "1", "--binary"},
		{"find-text", f, "--pattern", "x", "--multiline", "--binary"},
		{"find-text", zipPath, "--pattern", "x", "--before", "1", "--in-archive"},
		{"find-text", zipPath, "--pattern", "x", "--after", "1", "--in-archive"},
		{"find-text", zipPath, "--pattern", "x", "--multiline", "--in-archive"},
		{"find-text", f, "--pattern", "x", "--before", "1001"},
		{"find-text", f, "--pattern", "x", "--before", "-1"},
		{"find-text", f, "--pattern", "x", "--after", "1001"},
	} {
		if _, raw, code = runJSONDispatch(t, append(tc, "--json")...); code != 10 {
			t.Fatalf("%v: want exit 10, got %d raw=%s", tc, code, raw)
		}
	}

	// Remote forwarding: --before, --after, --multiline.
	rArgs, _, err := remoteBuildFindTextArgs("find-text", "Box1", []string{"a", "--pattern", "x", "--before", "2", "--after", "3", "--multiline=false"})
	if err != nil {
		t.Fatal(err)
	}
	if string(rArgs["before"]) != "2" || string(rArgs["after"]) != "3" || string(rArgs["multiline"]) != "false" {
		t.Fatalf("remote args unexpected: %v", rArgs)
	}
}

func TestFindText_CountOnlyMatchingAndOffset(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	dir := t.TempDir()
	fA := filepath.Join(dir, "a.txt")
	fB := filepath.Join(dir, "b.txt")
	fC := filepath.Join(dir, "c.txt")
	binPath := filepath.Join(dir, "bin.dat")
	zipPath := filepath.Join(dir, "pkg.zip")

	if err := os.WriteFile(fA, []byte("prefix needle one\nother line\nmid\nNEEDLE two\nend line\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fB, []byte("alpha needle beta\ngamma\nline three needle delta\neps\nneedle five\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fC, []byte("start\nonly needle here\ntail\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(binPath, []byte("MZ\x00\x01xxneedle yyneedle\x00"), 0o644); err != nil {
		t.Fatal(err)
	}
	var zbuf bytes.Buffer
	zw := zip.NewWriter(&zbuf)
	for _, e := range []struct {
		name string
		data []byte
	}{
		{"one.txt", []byte("needle first needle second")},
		{"two.bin", append([]byte{0, 1}, wideBytes("needle")...)},
	} {
		w, err := zw.Create(e.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(e.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(zipPath, zbuf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}

	// Capture events helper.
	captureEvents := func(args ...string) (machineAnswer, string, int, []Event) {
		evFile := filepath.Join(t.TempDir(), "events.jsonl")
		savedEM := globalEventManager
		savedInterval := jobProgressInterval
		jobProgressInterval = 0
		em, err := InitEventManager(evFile)
		if err != nil {
			t.Fatal(err)
		}
		ans, raw, code := runJSONDispatch(t, args...)
		em.Close()
		globalEventManager = savedEM
		jobProgressInterval = savedInterval
		data, err := os.ReadFile(evFile)
		if err != nil {
			t.Fatal(err)
		}
		var evs []Event
		for _, ln := range strings.Split(strings.TrimSpace(string(data)), "\n") {
			if ln == "" {
				continue
			}
			var ev Event
			if err := json.Unmarshal([]byte(ln), &ev); err != nil {
				t.Fatalf("bad event %q: %v", ln, err)
			}
			evs = append(evs, ev)
		}
		return ans, raw, code, evs
	}

	// 1. --count: single-pattern non-compact, no match objects/events, human text format.
	ans, raw, code, evs := captureEvents("find-text", dir, "--pattern", "needle", "-i", "-c", "--name", "*.txt", "--json")
	if code != 0 || ans.Data["countOnly"] != true || ans.Numbers["matchCount"] != float64(6) || ans.Numbers["matchedFiles"] != float64(3) {
		t.Fatalf("--count failed: code=%d numbers=%v raw=%s", code, ans.Numbers, raw)
	}
	if _, hasMatches := ans.Data["matches"]; hasMatches {
		t.Fatalf("--count must omit data.matches: %s", raw)
	}
	for _, ev := range evs {
		if ev.Kind == EventKindFinding && ev.Data["type"] == "match" {
			t.Fatalf("--count must not emit match events: %+v", ev)
		}
	}
	counts := ans.Data["counts"].([]interface{})
	if len(counts) != 3 {
		t.Fatalf("--count expected 3 rows, got %s", raw)
	}
	wantCounts := []struct {
		path  string
		count float64
	}{{fA, 2}, {fB, 3}, {fC, 1}}
	for i, w := range wantCounts {
		row := counts[i].(map[string]interface{})
		if row["path"] != w.path || row["count"] != w.count {
			t.Fatalf("count row %d = %v, want %+v", i, row, w)
		}
	}
	// Human text output for --count.
	savedMode := jsonOutputMode
	savedNoHist := noHistoryFlag
	jsonOutputMode = false
	noHistoryFlag = true
	humanCount := captureStdout(t, func() {
		resetRunOutcome()
		if err := dispatchLine([]string{"find-text", fA, "--pattern", "needle", "-i", "--count"}, NewHistoryLogger(nil), false); err != nil {
			t.Fatalf("human --count error: %v", err)
		}
	})
	jsonOutputMode = savedMode
	noHistoryFlag = savedNoHist
	if !strings.Contains(humanCount, fA+": 2") {
		t.Fatalf("human --count missing %q: %s", fA+": 2", humanCount)
	}

	// --count with --regex, --multiline, multi-pattern, and --compact.
	ans, raw, code = runJSONDispatch(t, "find-text", fA, "--pattern", `prefix.*NEEDLE`, "--regex", "--multiline", "--count", "--json")
	if code != 0 || ans.Numbers["matchCount"] != float64(1) {
		t.Fatalf("--count --regex --multiline failed: code=%d raw=%s", code, raw)
	}
	ans, raw, code = runJSONDispatch(t, "find-text", dir, "--pattern", "needle", "--pattern", "alpha", "-i", "--count", "--name", "*.txt", "--json")
	if code != 0 || ans.Data["countOnly"] != true || ans.Numbers["matchCount"] != float64(7) {
		t.Fatalf("multi-pattern --count failed: code=%d raw=%s", code, raw)
	}
	if _, hasTopCounts := ans.Data["counts"]; hasTopCounts {
		t.Fatalf("multi-pattern --count should place counts inside results: %s", raw)
	}
	if res := ans.Data["results"].([]interface{}); len(res) != 2 || res[0].(map[string]interface{})["counts"] == nil || res[0].(map[string]interface{})["matches"] != nil {
		t.Fatalf("multi-pattern --count results invalid: %s", raw)
	}
	ans, raw, code = runJSONDispatch(t, "find-text", dir, "--pattern", "needle", "-i", "--count", "--compact", "--name", "*.txt", "--json")
	if code != 0 || len(ans.Data["files"].([]interface{})) != 3 {
		t.Fatalf("--count --compact failed: code=%d raw=%s", code, raw)
	}
	if cf := ans.Data["files"].([]interface{})[1].(map[string]interface{}); cf["path"] != fB || cf["count"] != float64(3) {
		t.Fatalf("--count --compact row mismatch: %s", raw)
	}
	if _, hasCountOnly := ans.Data["countOnly"]; hasCountOnly {
		t.Fatalf("--compact should omit countOnly echo: %s", raw)
	}

	// --count with --binary and --in-archive (including compact archive path!entry).
	ans, raw, code = runJSONDispatch(t, "find-text", binPath, "--pattern", "needle", "--binary", "--count", "--json")
	if code != 0 || ans.Numbers["matchCount"] != float64(2) || ans.Data["counts"].([]interface{})[0].(map[string]interface{})["count"] != float64(2) {
		t.Fatalf("--binary --count failed: code=%d raw=%s", code, raw)
	}
	ans, raw, code = runJSONDispatch(t, "find-text", zipPath, "--pattern", "needle", "--in-archive", "--count", "--json")
	if code != 0 || ans.Numbers["matchCount"] != float64(3) || ans.Numbers["matchedFiles"] != float64(2) {
		t.Fatalf("--in-archive --count failed: code=%d raw=%s", code, raw)
	}
	if e0 := ans.Data["counts"].([]interface{})[0].(map[string]interface{}); e0["entry"] != "one.txt" || e0["count"] != float64(2) {
		t.Fatalf("--in-archive --count entry 0 mismatch: %s", raw)
	}
	ans, raw, code = runJSONDispatch(t, "find-text", zipPath, "--pattern", "needle", "--in-archive", "--count", "--compact", "--json")
	if code != 0 {
		t.Fatalf("--in-archive --count --compact failed: code=%d raw=%s", code, raw)
	}
	if e1 := ans.Data["files"].([]interface{})[1].(map[string]interface{}); e1["path"] != zipPath+"!two.bin" || e1["count"] != float64(1) {
		t.Fatalf("--in-archive --count --compact entry 1 mismatch: %s", raw)
	}

	// 2. --only-matching: JSON omits snippet, human/compact/event show match only, --max-line-chars bounds match.
	ans, raw, code, evs = captureEvents("find-text", fA, "--pattern", "needle", "-i", "-o", "--json")
	if code != 0 || ans.Data["onlyMatching"] != true || ans.Numbers["matchCount"] != float64(2) {
		t.Fatalf("--only-matching failed: code=%d raw=%s", code, raw)
	}
	if strings.Contains(raw, `"snippet"`) {
		t.Fatalf("--only-matching JSON must omit snippet: %s", raw)
	}
	if m0 := ans.Data["matches"].([]interface{})[0].(map[string]interface{}); m0["match"] != "needle" {
		t.Fatalf("--only-matching match mismatch: %s", raw)
	}
	for _, ev := range evs {
		if ev.Kind == EventKindFinding && ev.Data["type"] == "match" {
			details, _ := ev.Data["details"].(map[string]interface{})
			if _, hasSnip := details["snippet"]; hasSnip {
				t.Fatalf("--only-matching event must omit snippet: %+v", ev)
			}
			msg, _ := ev.Data["message"].(string)
			if !strings.HasSuffix(msg, ": needle") && !strings.HasSuffix(msg, ": NEEDLE") {
				t.Fatalf("--only-matching event message wrong: %q", msg)
			}
		}
	}
	ans, raw, code = runJSONDispatch(t, "find-text", fA, "--pattern", "prefix needle", "--only-matching", "--max-line-chars", "6", "--compact", "--json")
	if code != 0 {
		t.Fatalf("--only-matching --max-line-chars --compact failed: code=%d raw=%s", code, raw)
	}
	if hit := ans.Data["files"].([]interface{})[0].(map[string]interface{})["hits"].([]interface{})[0]; hit != "1:1: prefix" {
		t.Fatalf("--only-matching --compact hit = %v, want 1:1: prefix (%s)", hit, raw)
	}
	ans, raw, code = runJSONDispatch(t, "find-text", binPath, "--pattern", "needle", "--binary", "-o", "--compact", "--json")
	if code != 0 {
		t.Fatalf("--binary -o --compact failed: code=%d raw=%s", code, raw)
	}
	if hit := ans.Data["files"].([]interface{})[0].(map[string]interface{})["hits"].([]interface{})[0]; hit != "@6: needle" {
		t.Fatalf("--binary -o --compact hit = %v, want @6: needle (%s)", hit, raw)
	}
	ans, raw, code = runJSONDispatch(t, "find-text", zipPath, "--pattern", "needle", "--in-archive", "-o", "--compact", "--json")
	if code != 0 {
		t.Fatalf("--in-archive -o --compact failed: code=%d raw=%s", code, raw)
	}
	if hit := ans.Data["files"].([]interface{})[0].(map[string]interface{})["hits"].([]interface{})[0]; hit != "@0: needle" {
		t.Fatalf("--in-archive -o --compact hit = %v, want @0: needle (%s)", hit, raw)
	}
	jsonOutputMode = false
	noHistoryFlag = true
	humanOM := captureStdout(t, func() {
		resetRunOutcome()
		if err := dispatchLine([]string{"find-text", fA, "--pattern", "needle", "--only-matching"}, NewHistoryLogger(nil), false); err != nil {
			t.Fatalf("human --only-matching error: %v", err)
		}
	})
	humanBinOM := captureStdout(t, func() {
		resetRunOutcome()
		if err := dispatchLine([]string{"find-text", binPath, "--pattern", "needle", "--binary", "-o"}, NewHistoryLogger(nil), false); err != nil {
			t.Fatalf("human --binary -o error: %v", err)
		}
	})
	jsonOutputMode = savedMode
	noHistoryFlag = savedNoHist
	if !strings.Contains(humanOM, fA+":1:8: needle") || strings.Contains(humanOM, "prefix needle one") {
		t.Fatalf("human --only-matching unexpected: %s", humanOM)
	}
	if !strings.Contains(humanBinOM, binPath+":@6: needle") || strings.Contains(humanBinOM, "xxneedle") {
		t.Fatalf("human --binary -o unexpected: %s", humanBinOM)
	}

	// 3. Deterministic --offset paging across all modes.
	// Default matches (total 6: a:1, a:4, b:1, b:3, b:5, c:2).
	ans, raw, code, evs = captureEvents("find-text", dir, "--pattern", "needle", "-i", "--name", "*.txt", "--offset", "2", "--max-matches", "2", "--json")
	if code != 0 || ans.Data["offset"] != float64(2) || ans.Data["truncated"] != true ||
		ans.Numbers["matchCount"] != float64(2) || ans.Numbers["totalMatches"] != float64(6) || ans.Numbers["matchedFiles"] != float64(1) {
		t.Fatalf("default --offset paging failed: code=%d numbers=%v raw=%s", code, ans.Numbers, raw)
	}
	ms := ans.Data["matches"].([]interface{})
	if ms[0].(map[string]interface{})["path"] != fB || ms[0].(map[string]interface{})["line"] != float64(1) ||
		ms[1].(map[string]interface{})["path"] != fB || ms[1].(map[string]interface{})["line"] != float64(3) {
		t.Fatalf("default --offset slice mismatch: %s", raw)
	}
	evCount := 0
	for _, ev := range evs {
		if ev.Kind == EventKindFinding && ev.Data["type"] == "match" {
			evCount++
		}
	}
	if evCount != 2 {
		t.Fatalf("deferred match events = %d, want 2", evCount)
	}

	// --offset 0 is the first page of the sorted whole, counted in the unit of the mode (FILEDO-1888):
	// files with --files-only, blocks with context, matches otherwise. Without --offset the limit counts matches.
	for _, tc := range []struct {
		mode         []string
		files, total float64
	}{{nil, 1, 6}, {[]string{"--files-only"}, 2, 3}, {[]string{"--context", "1"}, 2, 6}, {[]string{"--count"}, 2, 6}} {
		line := append([]string{"find-text", dir, "--pattern", "needle", "-i", "--name", "*.txt", "--offset", "0", "--max-matches", "2", "--json"}, tc.mode...)
		ans, raw, code = runJSONDispatch(t, line...)
		fl, _ := ans.Data["files"].([]interface{})
		if code != 0 || ans.Data["offset"] != float64(0) || ans.Data["truncated"] != true || ans.Numbers["totalMatches"] != tc.total ||
			ans.Numbers["matchedFiles"] != tc.files || len(fl) == 0 || fl[0] != fA {
			t.Fatalf("--offset 0 %v failed: code=%d numbers=%v raw=%s", tc.mode, code, ans.Numbers, raw)
		}
	}

	// Exact tail page: offset 4 + max-matches 2 on 6 total => truncated false.
	ans, raw, code = runJSONDispatch(t, "find-text", dir, "--pattern", "needle", "-i", "--name", "*.txt", "--offset", "4", "--max-matches", "2", "--compact", "--json")
	if code != 0 || ans.Data["offset"] != float64(4) || ans.Data["truncated"] != nil || ans.Numbers["matchCount"] != float64(2) || ans.Numbers["totalMatches"] != float64(6) {
		t.Fatalf("tail --offset --compact failed: code=%d numbers=%v raw=%s", code, ans.Numbers, raw)
	}

	// Offset past end => empty slice, not null, truncated false.
	ans, raw, code = runJSONDispatch(t, "find-text", dir, "--pattern", "needle", "-i", "--name", "*.txt", "--offset", "99", "--max-matches", "2", "--json")
	if code != 0 || ans.Data["truncated"] != false || ans.Numbers["matchCount"] != float64(0) || ans.Numbers["totalMatches"] != float64(6) || strings.Contains(raw, "null") {
		t.Fatalf("past-end --offset failed: code=%d numbers=%v raw=%s", code, ans.Numbers, raw)
	}

	// Context blocks paging: with --context 1, a.txt merges touching blocks 1-2 and 3-5 into 1-5;
	// b.txt merges into 1-5; c.txt is 1-3 (3 blocks total).
	ans, raw, code = runJSONDispatch(t, "find-text", dir, "--pattern", "needle", "-i", "--name", "*.txt", "--context", "1", "-offset", "1", "--max-matches", "1", "--json")
	if code != 0 || ans.Data["offset"] != float64(1) || ans.Data["truncated"] != true ||
		ans.Numbers["totalMatches"] != float64(6) || ans.Numbers["matchCount"] != float64(3) || ans.Numbers["matchedFiles"] != float64(1) {
		t.Fatalf("--context --offset failed: code=%d numbers=%v raw=%s", code, ans.Numbers, raw)
	}
	if bl := ans.Data["blocks"].([]interface{}); len(bl) != 1 || bl[0].(map[string]interface{})["path"] != fB {
		t.Fatalf("--context --offset block mismatch: %s", raw)
	}
	ans, raw, code = runJSONDispatch(t, "find-text", dir, "--pattern", "needle", "-i", "--name", "*.txt", "--context", "1", "-offset", "1", "--max-matches", "2", "--json")
	if code != 0 || ans.Data["offset"] != float64(1) || ans.Data["truncated"] != false ||
		ans.Numbers["totalMatches"] != float64(6) || ans.Numbers["matchCount"] != float64(4) || ans.Numbers["matchedFiles"] != float64(2) {
		t.Fatalf("--context --offset tail failed: code=%d numbers=%v raw=%s", code, ans.Numbers, raw)
	}
	if bl := ans.Data["blocks"].([]interface{}); len(bl) != 2 || bl[0].(map[string]interface{})["path"] != fB || bl[1].(map[string]interface{})["path"] != fC {
		t.Fatalf("--context --offset tail blocks mismatch: %s", raw)
	}

	// --files-only paging: [fA, fB, fC], offset 1 max 1 => [fB], truncated true.
	ans, raw, code = runJSONDispatch(t, "find-text", dir, "--pattern", "needle", "-i", "--name", "*.txt", "--files-only", "--offset", "1", "--max-matches", "1", "--json")
	if code != 0 || ans.Data["truncated"] != true || ans.Numbers["matchCount"] != float64(1) || ans.Numbers["matchedFiles"] != float64(1) || ans.Numbers["totalMatches"] != float64(3) {
		t.Fatalf("--files-only --offset failed: code=%d numbers=%v raw=%s", code, ans.Numbers, raw)
	}
	if fl := ans.Data["files"].([]interface{}); len(fl) != 1 || fl[0] != fB {
		t.Fatalf("--files-only --offset files mismatch: %s", raw)
	}

	// --count paging: rows [(fA,2), (fB,3), (fC,1)], offset 1 max 1 => [(fB,3)], matchCount=3, totalMatches=6, truncated=true.
	ans, raw, code = runJSONDispatch(t, "find-text", dir, "--pattern", "needle", "-i", "--name", "*.txt", "--count", "--offset", "1", "--max-matches", "1", "--json")
	if code != 0 || ans.Data["truncated"] != true || ans.Numbers["matchCount"] != float64(3) || ans.Numbers["matchedFiles"] != float64(1) || ans.Numbers["totalMatches"] != float64(6) {
		t.Fatalf("--count --offset failed: code=%d numbers=%v raw=%s", code, ans.Numbers, raw)
	}
	if cs := ans.Data["counts"].([]interface{}); len(cs) != 1 || cs[0].(map[string]interface{})["path"] != fB || cs[0].(map[string]interface{})["count"] != float64(3) {
		t.Fatalf("--count --offset counts mismatch: %s", raw)
	}
	// --count with --max-matches 2 and offset 0 still computes full counts per file and sets totalMatches.
	ans, raw, code = runJSONDispatch(t, "find-text", dir, "--pattern", "needle", "-i", "--name", "*.txt", "--count", "--max-matches", "2", "--json")
	if code != 0 || ans.Data["truncated"] != true || ans.Numbers["matchCount"] != float64(5) || ans.Numbers["totalMatches"] != float64(6) || ans.Numbers["matchedFiles"] != float64(2) {
		t.Fatalf("--count --max-matches failed: code=%d numbers=%v raw=%s", code, ans.Numbers, raw)
	}

	// 4. Refusals (exit 10).
	for _, tc := range [][]string{
		{"find-text", fA, "--pattern", "x", "--count", "--files-only"},
		{"find-text", fA, "--pattern", "x", "--count", "--only-matching"},
		{"find-text", fA, "--pattern", "x", "--count", "--context", "1"},
		{"find-text", fA, "--pattern", "x", "--count", "--before", "1"},
		{"find-text", fA, "--pattern", "x", "--count", "--after", "1"},
		{"find-text", fA, "--pattern", "x", "--only-matching", "--files-only"},
		{"find-text", fA, "--pattern", "x", "--only-matching", "--context", "1"},
		{"find-text", fA, "--pattern", "x", "--only-matching", "--before", "1"},
		{"find-text", fA, "--pattern", "x", "--only-matching", "--after", "1"},
		{"find-text", fA, "--pattern", "x", "--offset", "-1"},
		{"find-text", fA, "--pattern", "x", "--offset", "abc"},
		{"find-text", fA, "--pattern", "x", "--count=maybe"},
		{"find-text", fA, "--pattern", "x", "--only-matching=maybe"},
	} {
		if _, raw, code = runJSONDispatch(t, append(tc, "--json")...); code != 10 {
			t.Fatalf("%v: want exit 10, got %d raw=%s", tc, code, raw)
		}
	}

	// 5. Remote forwarding and MCP tool line + snake_case alias.
	rArgs, _, err := remoteBuildFindTextArgs("find-text", "Box1", []string{"a", "--pattern", "x", "-c", "-o", "--offset", "5"})
	if err != nil {
		t.Fatal(err)
	}
	if string(rArgs["count"]) != "true" || string(rArgs["only-matching"]) != "true" || string(rArgs["offset"]) != "5" {
		t.Fatalf("remote args unexpected: %v", rArgs)
	}
	rArgs2, _, err := remoteBuildFindTextArgs("find-text", "Box1", []string{"a", "--pattern", "x", "--count=false", "--only-matching=false", "-offset=0"})
	if err != nil {
		t.Fatal(err)
	}
	if string(rArgs2["count"]) != "false" || string(rArgs2["only-matching"]) != "false" || string(rArgs2["offset"]) != "0" {
		t.Fatalf("remote args2 unexpected: %v", rArgs2)
	}
	line, err := mcpTestLine(t, "find_text", map[string]interface{}{"paths": []string{fA}, "pattern": "needle", "only_matching": true, "offset": 2})
	if err != nil {
		t.Fatal(err)
	}
	wantLine := []string{"find-text", fA, "--pattern=needle", "--offset=2", "--only-matching", "--max-matches=250", "--max-answer-bytes=49152", "nohist"}
	if strings.Join(line, "\x00") != strings.Join(wantLine, "\x00") {
		t.Fatalf("mcp find_text line = %q, want %q", line, wantLine)
	}
	lineC, err := mcpTestLine(t, "find_text", map[string]interface{}{"paths": []string{fA}, "pattern": "needle", "count": true})
	if err != nil {
		t.Fatal(err)
	}
	wantLineC := []string{"find-text", fA, "--pattern=needle", "--count", "--max-matches=250", "--max-answer-bytes=49152", "nohist"}
	if strings.Join(lineC, "\x00") != strings.Join(wantLineC, "\x00") {
		t.Fatalf("mcp find_text count line = %q, want %q", lineC, wantLineC)
	}
	if _, err := mcpTestLine(t, "find_text", map[string]interface{}{"paths": []string{fA}, "pattern": "needle", "only_matching": true, "only-matching": true}); err == nil || !strings.Contains(err.Error(), "conflicting") {
		t.Fatalf("expected conflict error for only_matching + only-matching, got %v", err)
	}
}

func TestFindText_MissingTargetContinuesOthers(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	dir := t.TempDir()
	hitDir := filepath.Join(dir, "sub")
	if err := os.MkdirAll(hitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	hitFile := filepath.Join(hitDir, "hit.txt")
	missFile := filepath.Join(dir, "no_match.txt")
	missingA := filepath.Join(dir, "missing_a.md")
	missingB := filepath.Join(dir, "missing_b.md")
	if err := os.WriteFile(hitFile, []byte("filedo run --lock temp/build.filedo.lock\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(missFile, []byte("nothing relevant here\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Existing file + missing path (--compact): returns hit, marks incomplete, exits 11 target-missing.
	ans, raw, code := runJSONDispatch(t, "find-text", hitFile, missingA, "--pattern", "filedo run --lock", "--compact", "--json", "nohist")
	if code != 11 || ans.Status != "not-proven" || ans.Reason != "target-missing" {
		t.Fatalf("existing+missing compact: code=%d status=%q reason=%q raw=%s", code, ans.Status, ans.Reason, raw)
	}
	if ans.Data["incomplete"] != true || ans.Numbers["unreadableCount"] != float64(1) || ans.Numbers["matchCount"] != float64(1) || ans.Numbers["matchedFiles"] != float64(1) {
		t.Fatalf("existing+missing compact numbers/flags unexpected: %s", raw)
	}
	files, _ := ans.Data["files"].([]interface{})
	if len(files) != 1 || files[0].(map[string]interface{})["path"] != hitFile {
		t.Fatalf("existing+missing compact files unexpected: %s", raw)
	}
	unreadable, _ := ans.Data["unreadable"].([]interface{})
	if len(unreadable) != 1 {
		t.Fatalf("existing+missing compact unreadable unexpected: %s", raw)
	}
	u0 := unreadable[0].(map[string]interface{})
	if u0["path"] != missingA || !strings.Contains(fmt.Sprint(u0["reason"]), "cannot be opened") {
		t.Fatalf("existing+missing compact unreadable[0] unexpected: %v", u0)
	}

	// 2. Reversed order (missing path first, existing file second), default JSON shape.
	ans, raw, code = runJSONDispatch(t, "find-text", missingA, hitFile, "--pattern", "filedo run --lock", "--json", "nohist")
	if code != 11 || ans.Status != "not-proven" || ans.Reason != "target-missing" || ans.Data["incomplete"] != true || ans.Numbers["unreadableCount"] != float64(1) || ans.Numbers["matchCount"] != float64(1) {
		t.Fatalf("missing+existing default unexpected: code=%d raw=%s", code, raw)
	}
	matches, _ := ans.Data["matches"].([]interface{})
	if len(matches) != 1 || matches[0].(map[string]interface{})["path"] != hitFile {
		t.Fatalf("missing+existing default matches unexpected: %s", raw)
	}

	// 3. Existing folder + missing path.
	ans, raw, code = runJSONDispatch(t, "find-text", hitDir, missingA, "--pattern", "filedo run --lock", "--json", "nohist")
	if code != 11 || ans.Data["incomplete"] != true || ans.Numbers["unreadableCount"] != float64(1) || ans.Numbers["matchCount"] != float64(1) || ans.Numbers["matchedFiles"] != float64(1) {
		t.Fatalf("folder+missing unexpected: code=%d raw=%s", code, raw)
	}

	// 4. Existing file with no matches + missing path: zero hits is still incomplete and exits 11.
	ans, raw, code = runJSONDispatch(t, "find-text", missFile, missingA, "--pattern", "filedo run --lock", "--compact", "--json", "nohist")
	if code != 11 || ans.Status != "not-proven" || ans.Reason != "target-missing" || ans.Data["incomplete"] != true || ans.Numbers["unreadableCount"] != float64(1) || ans.Numbers["matchCount"] != float64(0) || ans.Numbers["matchedFiles"] != float64(0) {
		t.Fatalf("nomatch+missing unexpected: code=%d raw=%s", code, raw)
	}
	if strings.Contains(raw, `"files":null`) {
		t.Fatalf("nomatch+missing must return empty files list, not null: %s", raw)
	}

	// 5. Two missing paths: both named under unreadable, files is empty list, exits 11.
	ans, raw, code = runJSONDispatch(t, "find-text", missingB, missingA, "--pattern", "filedo run --lock", "--compact", "--json", "nohist")
	if code != 11 || ans.Status != "not-proven" || ans.Reason != "target-missing" || ans.Data["incomplete"] != true || ans.Numbers["unreadableCount"] != float64(2) || ans.Numbers["matchCount"] != float64(0) {
		t.Fatalf("two missing unexpected: code=%d raw=%s", code, raw)
	}
	unreadable, _ = ans.Data["unreadable"].([]interface{})
	if len(unreadable) != 2 || unreadable[0].(map[string]interface{})["path"] != missingA || unreadable[1].(map[string]interface{})["path"] != missingB {
		t.Fatalf("two missing unreadable list unexpected: %s", raw)
	}
	if strings.Contains(raw, `"files":null`) {
		t.Fatalf("two missing must return empty files list, not null: %s", raw)
	}

	// 6. Single missing path preserves existing refusal shape.
	ans, raw, code = runJSONDispatch(t, "find-text", missingA, "--pattern", "filedo run --lock", "--json", "nohist")
	if code != 11 || ans.Status != "not-proven" || ans.Reason != "target-missing" || !strings.Contains(ans.Message, "cannot be opened") {
		t.Fatalf("single missing unexpected: code=%d raw=%s", code, raw)
	}
	if ans.Data["incomplete"] != nil || ans.Data["unreadable"] != nil {
		t.Fatalf("single missing should keep refusal shape without incomplete/unreadable: %s", raw)
	}
}

func TestFindText_MaxAnswerBytesAndPaging(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	dir := t.TempDir()

	// 1. Bad flag values exit 10; 0 stays uncapped.
	sample := filepath.Join(dir, "sample.txt")
	if err := os.WriteFile(sample, []byte("patA patB\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"-1", "abc", ""} {
		if _, raw, code := runJSONDispatch(t, "find-text", sample, "--pattern", "patA", "--max-answer-bytes", bad, "--json", "nohist"); code != 10 {
			t.Fatalf("--max-answer-bytes %q: want exit 10, got %d raw=%s", bad, code, raw)
		}
	}
	ans, raw, code := runJSONDispatch(t, "find-text", sample, "--pattern", "patA", "--max-answer-bytes", "0", "--json", "nohist")
	if code != 0 || ans.Data["truncated"] != false || ans.Data["offset"] != nil || ans.Data["nextOffset"] != nil || ans.Numbers["totalMatches"] != nil {
		t.Fatalf("--max-answer-bytes 0 unexpected: code=%d numbers=%v raw=%s", code, ans.Numbers, raw)
	}

	// 2. Small untruncated unpaged call with MCP-like caps preserves CLI parity (no offset/nextOffset/totalMatches).
	ans, raw, code = runJSONDispatch(t, "find-text", sample, "--pattern", "patA", "--max-matches", "250", "--max-answer-bytes", "49152", "--json", "nohist")
	if code != 0 || ans.Data["truncated"] != false || ans.Data["offset"] != nil || ans.Data["nextOffset"] != nil || ans.Numbers["totalMatches"] != nil {
		t.Fatalf("small capped call leaked paging fields: code=%d numbers=%v raw=%s", code, ans.Numbers, raw)
	}

	// 3. Synthetic multi-pattern tree (60 files x 5 patterns, non-compact --count with tight 4096B cap).
	tree := filepath.Join(dir, "tree")
	if err := os.MkdirAll(tree, 0o755); err != nil {
		t.Fatal(err)
	}
	patterns := []string{"patOne", "patTwo", "patThree", "patFour", "patFive"}
	wantCountTotal := 0
	wantRows := make(map[string]int)
	for i := 0; i < 60; i++ {
		name := fmt.Sprintf("doc_%03d_long_descriptive_filename_for_answer_cap.md", i)
		p := filepath.Join(tree, name)
		var b strings.Builder
		for pi, pat := range patterns {
			reps := (i+pi)%3 + 1
			for r := 0; r < reps; r++ {
				fmt.Fprintf(&b, "line %s %03d %d padding text for realistic match snippet length\n", pat, i, r)
				wantCountTotal++
			}
			wantRows[pat+"\x00"+p] = reps
		}
		if err := os.WriteFile(p, []byte(b.String()), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	baseArgs := []string{"find-text", tree}
	for _, pat := range patterns {
		baseArgs = append(baseArgs, "--pattern", pat)
	}
	seenRows := make(map[string]int)
	offset := 0
	pages := 0
	for {
		args := append([]string{}, baseArgs...)
		args = append(args, "--count", "--max-answer-bytes", "4096", "--json", "nohist")
		if pages > 0 {
			args = append(args, "--offset", strconv.Itoa(offset))
		}
		ans, raw, code = runJSONDispatch(t, args...)
		if code != 0 {
			t.Fatalf("count page %d (offset %d) failed: code=%d raw=%s", pages, offset, code, raw)
		}
		if len(raw) > 4096 {
			t.Fatalf("count page %d exceeded 4096 bytes: got %d", pages, len(raw))
		}
		if ans.Numbers["totalMatches"] != float64(wantCountTotal) {
			t.Fatalf("count page %d totalMatches=%v, want %d", pages, ans.Numbers["totalMatches"], wantCountTotal)
		}
		results, _ := ans.Data["results"].([]interface{})
		for _, r := range results {
			rm := r.(map[string]interface{})
			pat := rm["pattern"].(string)
			counts, _ := rm["counts"].([]interface{})
			for _, c := range counts {
				cm := c.(map[string]interface{})
				key := pat + "\x00" + cm["path"].(string)
				if _, dup := seenRows[key]; dup {
					t.Fatalf("duplicate count row on page %d: %q", pages, key)
				}
				seenRows[key] = int(cm["count"].(float64))
			}
		}
		pages++
		trunc, _ := ans.Data["truncated"].(bool)
		if !trunc {
			if ans.Data["nextOffset"] != nil {
				t.Fatalf("final count page must omit nextOffset: %v", ans.Data["nextOffset"])
			}
			break
		}
		if pages == 1 && ans.Data["offset"] != float64(0) {
			t.Fatalf("first truncated count page must emit offset 0, got %v", ans.Data["offset"])
		}
		nextF, ok := ans.Data["nextOffset"].(float64)
		if !ok || int(nextF) <= offset {
			t.Fatalf("count page %d invalid nextOffset=%v (offset=%d)", pages, ans.Data["nextOffset"], offset)
		}
		offset = int(nextF)
		if pages > 200 {
			t.Fatalf("count paging did not converge after %d pages", pages)
		}
	}
	if pages < 2 {
		t.Fatalf("expected multi-page count result, got %d page(s)", pages)
	}
	if len(seenRows) != len(wantRows) {
		t.Fatalf("count paging saw %d rows, want %d", len(seenRows), len(wantRows))
	}
	for k, w := range wantRows {
		if seenRows[k] != w {
			t.Fatalf("count row %q got %d, want %d", k, seenRows[k], w)
		}
	}

	// 4. Default matches, --only-matching, --files-only, --compact, and --context 2 all page cleanly.
	for _, tc := range []struct {
		name  string
		extra []string
		cap   int
	}{
		{"default", nil, 4096},
		{"only-matching", []string{"--only-matching"}, 4096},
		{"files-only", []string{"--files-only"}, 3072},
		{"compact", []string{"--compact"}, 3072},
		{"context-2", []string{"--context", "2"}, 4096},
	} {
		t.Run(tc.name, func(t *testing.T) {
			off := 0
			pCount := 0
			for {
				args := []string{"find-text", tree, "--pattern", "patOne", "--max-answer-bytes", strconv.Itoa(tc.cap), "--json", "nohist"}
				args = append(args, tc.extra...)
				if pCount > 0 {
					args = append(args, "--offset", strconv.Itoa(off))
				}
				ans, raw, code := runJSONDispatch(t, args...)
				if code != 0 {
					t.Fatalf("page %d failed: code=%d raw=%s", pCount, code, raw)
				}
				if len(raw) > tc.cap {
					t.Fatalf("page %d exceeded cap %d: got %d", pCount, tc.cap, len(raw))
				}
				pCount++
				trunc, _ := ans.Data["truncated"].(bool)
				if !trunc {
					if ans.Data["nextOffset"] != nil {
						t.Fatalf("final page must omit nextOffset: %v", ans.Data["nextOffset"])
					}
					break
				}
				nextF, ok := ans.Data["nextOffset"].(float64)
				if !ok || int(nextF) <= off {
					t.Fatalf("page %d invalid nextOffset=%v (off=%d)", pCount, ans.Data["nextOffset"], off)
				}
				off = int(nextF)
				if pCount > 200 {
					t.Fatalf("paging did not converge after %d pages", pCount)
				}
			}
			if pCount < 2 {
				t.Fatalf("expected >= 2 pages, got %d", pCount)
			}
		})
	}

	// 5. Giant single context block (step == 1 exceeds cap) still makes forward progress and sets contextTruncated.
	bigCtxFile := filepath.Join(dir, "big_context.txt")
	var big strings.Builder
	for i := 0; i < 200; i++ {
		if i == 60 {
			big.WriteString("needleBigCtx line content padded for large context block measurement 0123456789\n")
		} else if i == 195 {
			big.WriteString("needleBigCtx second match at the end\n")
		} else {
			fmt.Fprintf(&big, "context line %03d padded with extra characters to make one block exceed cap\n", i)
		}
	}
	if err := os.WriteFile(bigCtxFile, []byte(big.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	ans, raw, code = runJSONDispatch(t, "find-text", bigCtxFile, "--pattern", "needleBigCtx", "--context", "55", "--max-answer-bytes", "4096", "--json", "nohist")
	if code != 0 {
		t.Fatalf("big context page 0 failed: code=%d raw=%s", code, raw)
	}
	if ans.Data["contextTruncated"] != true {
		t.Fatalf("expected contextTruncated=true for giant single block, got %v", ans.Data["contextTruncated"])
	}
	if ans.Data["truncated"] != true || ans.Data["nextOffset"] != float64(1) {
		t.Fatalf("expected truncated=true nextOffset=1 for giant context block, got truncated=%v nextOffset=%v", ans.Data["truncated"], ans.Data["nextOffset"])
	}
	ans2, raw2, code2 := runJSONDispatch(t, "find-text", bigCtxFile, "--pattern", "needleBigCtx", "--context", "55", "--offset", "1", "--max-answer-bytes", "4096", "--json", "nohist")
	if code2 != 0 || ans2.Data["truncated"] != false || ans2.Data["nextOffset"] != nil {
		t.Fatalf("big context page 1 failed: code=%d raw=%s", code2, raw2)
	}
}
