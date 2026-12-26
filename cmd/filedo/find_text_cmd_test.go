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
	hits, _, stopped := findLiteralMatchesInText(f, "a.txt", "utf-8", bigText, "match", false, false, -1, func() bool { return true })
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
