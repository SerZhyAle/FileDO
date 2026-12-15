//go:build windows

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filedo/statedir"
)

func TestText_RegexGroupCyrillicCRLFExactBytes(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	newFakeRecycleBackend(t)

	dir := t.TempDir()
	var origLines, wantLines []string
	origLines = append(origLines, "Заголовок: не менять")
	wantLines = append(wantLines, "Заголовок: не менять")
	for i := 1; i <= 10; i++ {
		origLines = append(origLines, fmt.Sprintf("Запись_%02d = значение-%d", i, i*10))
		wantLines = append(wantLines, fmt.Sprintf("[значение-%d] <= Запись_%02d", i*10, i))
	}
	origLines = append(origLines, "Хвост: байты сохраняются — 100%")
	wantLines = append(wantLines, "Хвост: байты сохраняются — 100%")

	orig := strings.Join(origLines, "\r\n") + "\r\n"
	want := strings.Join(wantLines, "\r\n") + "\r\n"

	target := filepath.Join(dir, "cyr_regex.txt")
	patFile := filepath.Join(dir, "pat.txt")
	repFile := filepath.Join(dir, "rep.txt")
	if err := os.WriteFile(target, []byte(orig), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(patFile, []byte(`^(Запись_\d+)\s*=\s*(значение-\d+)$`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(repFile, []byte(`[$2] <= $1`), 0o644); err != nil {
		t.Fatal(err)
	}

	ans, raw, code := runJSONDispatch(t, "replace-text", target, "--old-file", patFile, "--new-file", repFile, "--regex", "--expect", "10", "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("code=%d status=%s raw=%s", code, ans.Status, raw)
	}
	if ans.Numbers["replacements"] != float64(10) {
		t.Fatalf("replacements=%v, want 10", ans.Numbers["replacements"])
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, []byte(want)) {
		t.Fatalf("bytes differ:\ngot : %q\nwant: %q", string(got), want)
	}

	// Verify UTF-8 BOM and UTF-16LE BOM preservation in --regex mode.
	u8bom := filepath.Join(dir, "u8bom.txt")
	u16le := filepath.Join(dir, "u16le.txt")
	if err := os.WriteFile(u8bom, append([]byte{0xEF, 0xBB, 0xBF}, []byte("ключ=старое\r\n")...), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(u16le, encodeUTF16Bytes("ключ=старое\r\n", true, false), 0o644); err != nil {
		t.Fatal(err)
	}
	patBOM := filepath.Join(dir, "pat_bom.txt")
	repBOM := filepath.Join(dir, "rep_bom.txt")
	if err := os.WriteFile(patBOM, []byte(`^(ключ)=старое$`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(repBOM, []byte(`$1=новое`), 0o644); err != nil {
		t.Fatal(err)
	}
	ans, raw, code = runJSONDispatch(t, "replace-text", u8bom, u16le, "--old-file", patBOM, "--new-file", repBOM, "--regex", "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("BOM regex failed: %s", raw)
	}
	gotU8, _ := os.ReadFile(u8bom)
	if !bytes.Equal(gotU8, append([]byte{0xEF, 0xBB, 0xBF}, []byte("ключ=новое\r\n")...)) {
		t.Fatalf("UTF-8 BOM mismatch: %x", gotU8)
	}
	gotU16, _ := os.ReadFile(u16le)
	if !bytes.Equal(gotU16, encodeUTF16Bytes("ключ=новое\r\n", true, false)) {
		t.Fatalf("UTF-16LE mismatch: %x", gotU16)
	}
}

func TestText_RegexDotNetDialectFeatures(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	newFakeRecycleBackend(t)

	dir := t.TempDir()
	target := filepath.Join(dir, "dotnet.txt")
	orig := strings.Join([]string{
		"key=42",
		"foo1",
		"foobar",
		"dup=dup",
		"name=Alice age=30",
		"Cost",
	}, "\n") + "\n"
	if err := os.WriteFile(target, []byte(orig), 0o644); err != nil {
		t.Fatal(err)
	}

	pairsFile := filepath.Join(dir, "dotnet_pairs.json")
	pairs := []map[string]any{
		{"mode": "regex", "old": `(?<=key=)\d+`, "new": `99`},
		{"mode": "regex", "old": `foo(?!bar)\d+`, "new": `[$&]`},
		{"mode": "regex", "old": `(\w+)=\1`, "new": `$1=OK`},
		{"mode": "regex", "old": `name=(?<k>\w+) age=(?<v>\d+)`, "new": `${k}:${v}`},
		{"mode": "regex", "old": `(?i)cost`, "new": `$$100`},
	}
	rawPairs, err := json.Marshal(pairs)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pairsFile, rawPairs, 0o644); err != nil {
		t.Fatal(err)
	}

	ans, raw, code := runJSONDispatch(t, "replace-text", target, "--pairs", pairsFile, "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("dotnet features failed: code=%d raw=%s", code, raw)
	}
	got, _ := os.ReadFile(target)
	want := "key=99\n[foo1]\nfoobar\ndup=OK\nAlice:30\n$100\n"
	if string(got) != want {
		t.Fatalf("got:\n%q\nwant:\n%q", string(got), want)
	}
}

func TestText_RegexCountMismatchNamesThreeLines(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	newFakeRecycleBackend(t)

	dir := t.TempDir()
	target := filepath.Join(dir, "three.txt")
	orig := "keep\r\nport=8080\r\nhost=a\r\nport=9090\r\nhost=b\r\nport=7070\r\n"
	if err := os.WriteFile(target, []byte(orig), 0o644); err != nil {
		t.Fatal(err)
	}
	pat := filepath.Join(dir, "pat.txt")
	rep := filepath.Join(dir, "rep.txt")
	if err := os.WriteFile(pat, []byte(`^port=(\d+)$`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rep, []byte(`port=$1_new`), 0o644); err != nil {
		t.Fatal(err)
	}

	ans, raw, code := runJSONDispatch(t, "replace-text", target, "--old-file", pat, "--new-file", rep, "--regex", "--json")
	if code != 10 || ans.Status != "refused" || ans.Reason != reasonCountMismatch {
		t.Fatalf("want refused count-mismatch exit 10, got code=%d status=%s reason=%s raw=%s", code, ans.Status, ans.Reason, raw)
	}
	if !strings.Contains(ans.Message, "2, 4, 6") {
		t.Fatalf("expected lines 2, 4, 6 in message, got %q", ans.Message)
	}
	got, _ := os.ReadFile(target)
	if string(got) != orig {
		t.Fatal("refused regex replacement modified file on disk")
	}
}

func TestText_RegexRunTwiceOnFolderReportsNoMatchPerFile(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	newFakeRecycleBackend(t)

	dir := t.TempDir()
	sub := filepath.Join(dir, "folder")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	names := []string{"a.txt", "b.txt", "c.txt"}
	for _, n := range names {
		p := filepath.Join(sub, n)
		if err := os.WriteFile(p, []byte("header\r\nver=1.0\r\nfooter\r\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	pat := filepath.Join(dir, "pat.txt")
	rep := filepath.Join(dir, "rep.txt")
	if err := os.WriteFile(pat, []byte(`^ver=(\d+\.\d+)$`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rep, []byte(`ver=2.0 ($1)`), 0o644); err != nil {
		t.Fatal(err)
	}

	glob := filepath.Join(sub, "*.txt")
	ans, raw, code := runJSONDispatch(t, "replace-text", glob, "--old-file", pat, "--new-file", rep, "--regex", "--json")
	if code != 0 || ans.Status != "done" || ans.Numbers["filesChanged"] != float64(3) {
		t.Fatalf("first folder run failed: code=%d raw=%s", code, raw)
	}

	// Second run on the same wildcard reports no match for each file and modifies nothing.
	ans, raw, code = runJSONDispatch(t, "replace-text", glob, "--old-file", pat, "--new-file", rep, "--regex", "--json")
	if code != 10 || ans.Status != "refused" || ans.Reason != reasonCountMismatch {
		t.Fatalf("second folder run want count-mismatch exit 10, got code=%d raw=%s", code, raw)
	}
	if len(ans.Items) != 3 {
		t.Fatalf("expected 3 refused items (one per file), got %d (%s)", len(ans.Items), raw)
	}
	for _, it := range ans.Items {
		if !strings.Contains(strings.ToLower(it.Reason), "no match") {
			t.Fatalf("item for %s missing 'no match': %+v", it.Path, it)
		}
	}

	// Also verify via `select <folder> --name "*.txt" --then replace-text --regex`.
	ans, raw, code = runJSONDispatch(t, "select", sub, "--name", "*.txt", "--yes", "--then", "replace-text", "--old-file", pat, "--new-file", rep, "--regex", "--json")
	if code != 10 || ans.Reason != reasonCountMismatch {
		t.Fatalf("select second run expected count-mismatch exit 10, got code=%d raw=%s", code, raw)
	}
	for _, n := range names {
		got, _ := os.ReadFile(filepath.Join(sub, n))
		if string(got) != "header\r\nver=2.0 (1.0)\r\nfooter\r\n" {
			t.Fatalf("%s modified unexpectedly: %q", n, string(got))
		}
	}
}

func TestText_RegexDryRunAndUndo(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	newFakeRecycleBackend(t)

	dir := t.TempDir()
	target := filepath.Join(dir, "app.conf")
	orig := "host=localhost\r\nport=5000\r\n"
	if err := os.WriteFile(target, []byte(orig), 0o644); err != nil {
		t.Fatal(err)
	}
	pat := filepath.Join(dir, "pat.txt")
	rep := filepath.Join(dir, "rep.txt")
	if err := os.WriteFile(pat, []byte(`^port=(\d+)$`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rep, []byte(`port=$1_tls`), 0o644); err != nil {
		t.Fatal(err)
	}

	ans, raw, code := runJSONDispatch(t, "replace-text", target, "--old-file", pat, "--new-file", rep, "--regex", "--dry-run", "--json")
	if code != 0 || ans.Data["dryRun"] != true {
		t.Fatalf("dry-run failed: %s", raw)
	}
	filesJSON, _ := json.Marshal(ans.Data["files"])
	if !strings.Contains(string(filesJSON), "port=5000") || !strings.Contains(string(filesJSON), "port=5000_tls") {
		t.Fatalf("dry-run hunks missing before/after lines: %s", string(filesJSON))
	}
	afterDry, _ := os.ReadFile(target)
	if string(afterDry) != orig {
		t.Fatal("dry-run modified file")
	}

	ans, raw, code = runJSONDispatch(t, "replace-text", target, "--old-file", pat, "--new-file", rep, "--regex", "--json")
	if code != 0 || ans.Data["undoable"] != true {
		t.Fatalf("real regex run failed: %s", raw)
	}
	runID := fmt.Sprintf("%.0f", ans.Numbers["runId"].(float64))
	ans, raw, code = runJSONDispatch(t, "undo", runID, "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("undo failed: %s", raw)
	}
	restored, _ := os.ReadFile(target)
	if string(restored) != orig {
		t.Fatalf("undo mismatch: got %q want %q", string(restored), orig)
	}
}

func TestText_RegexInvalidPatternAndTimeoutRefusal(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	newFakeRecycleBackend(t)

	dir := t.TempDir()
	target := filepath.Join(dir, "data.txt")
	orig := strings.Repeat("a", 32) + "!\n"
	if err := os.WriteFile(target, []byte(orig), 0o644); err != nil {
		t.Fatal(err)
	}
	badPat := filepath.Join(dir, "bad.txt")
	rep := filepath.Join(dir, "rep.txt")
	if err := os.WriteFile(badPat, []byte(`(unclosed`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rep, []byte(`x`), 0o644); err != nil {
		t.Fatal(err)
	}

	_, raw, code := runJSONDispatch(t, "replace-text", target, "--old-file", badPat, "--new-file", rep, "--regex", "--json")
	if code != 10 {
		t.Fatalf("invalid regex expected exit 10, got %d (%s)", code, raw)
	}

	// Catastrophic backtracking hits MatchTimeout and refuses with reasonTimeout.
	savedTimeout := replaceTextRegexTimeout
	replaceTextRegexTimeout = 20 * time.Millisecond
	t.Cleanup(func() { replaceTextRegexTimeout = savedTimeout })

	slowPat := filepath.Join(dir, "slow.txt")
	if err := os.WriteFile(slowPat, []byte(`^(a+)+$`), 0o644); err != nil {
		t.Fatal(err)
	}
	ans, raw, code := runJSONDispatch(t, "replace-text", target, "--old-file", slowPat, "--new-file", rep, "--regex", "--json")
	if code != 10 || ans.Reason != reasonTimeout {
		t.Fatalf("expected timeout refusal exit 10, got code=%d reason=%s raw=%s", code, ans.Reason, raw)
	}
	got, _ := os.ReadFile(target)
	if string(got) != orig {
		t.Fatal("timeout refusal modified target file")
	}
}

func TestText_LineInsertBeforeAfterByNumberTextAndRegex(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	newFakeRecycleBackend(t)

	dir := t.TempDir()
	insFile := filepath.Join(dir, "ins.txt")
	if err := os.WriteFile(insFile, []byte("inserted\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Insert after line 2 on mixed-EOL file with no trailing newline.
	mixed := filepath.Join(dir, "mixed.txt")
	if err := os.WriteFile(mixed, []byte("one\r\ntwo\nthree"), 0o644); err != nil {
		t.Fatal(err)
	}
	ans, raw, code := runJSONDispatch(t, "replace-text", mixed, "--insert-after", "2", "--new-file", insFile, "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("insert-after 2 failed: %s", raw)
	}
	got, _ := os.ReadFile(mixed)
	if string(got) != "one\r\ntwo\ninserted\nthree" {
		t.Fatalf("insert-after 2 got %q", string(got))
	}

	// Insert before line 1 preserves no trailing newline on last line.
	ans, raw, code = runJSONDispatch(t, "replace-text", mixed, "--insert-before", "1", "--new-file", insFile, "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("insert-before 1 failed: %s", raw)
	}
	got, _ = os.ReadFile(mixed)
	if string(got) != "inserted\r\none\r\ntwo\ninserted\nthree" {
		t.Fatalf("insert-before 1 got %q", string(got))
	}

	// Insert after text anchor and regex anchor, plus 3-match refusal naming lines.
	anchorFile := filepath.Join(dir, "anchor.txt")
	if err := os.WriteFile(anchorFile, []byte("alpha=1\r\nbeta=2\r\nalpha=3\r\nalpha=4\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ans, raw, code = runJSONDispatch(t, "replace-text", anchorFile, "--insert-after", "^alpha=", "--regex", "--new-file", insFile, "--json")
	if code != 10 || ans.Reason != reasonCountMismatch || !strings.Contains(ans.Message, "1, 3, 4") {
		t.Fatalf("expected 3-line mismatch 1, 3, 4, got code=%d raw=%s", code, raw)
	}
	ans, raw, code = runJSONDispatch(t, "replace-text", anchorFile, "--insert-after", "beta=2", "--new-file", insFile, "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("text anchor insert-after failed: %s", raw)
	}
	got, _ = os.ReadFile(anchorFile)
	if string(got) != "alpha=1\r\nbeta=2\r\ninserted\r\nalpha=3\r\nalpha=4\r\n" {
		t.Fatalf("text anchor got %q", string(got))
	}

	// Out-of-range line number refuses cleanly.
	_, raw, code = runJSONDispatch(t, "replace-text", anchorFile, "--insert-after", "99", "--new-file", insFile, "--json")
	if code != 10 {
		t.Fatalf("out-of-range line expected exit 10, got %d (%s)", code, raw)
	}
}

func TestText_LineAppendPreservesEOLAndTrailing(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	newFakeRecycleBackend(t)

	dir := t.TempDir()
	appFile := filepath.Join(dir, "app.txt")
	if err := os.WriteFile(appFile, []byte("tail-line\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	fCRLF := filepath.Join(dir, "crlf.txt")
	fNoTrail := filepath.Join(dir, "notrail.txt")
	fEmpty := filepath.Join(dir, "empty.txt")
	if err := os.WriteFile(fCRLF, []byte("a\r\nb\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fNoTrail, []byte("a\nb"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fEmpty, nil, 0o644); err != nil {
		t.Fatal(err)
	}

	ans, raw, code := runJSONDispatch(t, "replace-text", fCRLF, fNoTrail, fEmpty, "--append", "--new-file", appFile, "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("append failed: %s", raw)
	}
	b1, _ := os.ReadFile(fCRLF)
	b2, _ := os.ReadFile(fNoTrail)
	b3, _ := os.ReadFile(fEmpty)
	if string(b1) != "a\r\nb\r\ntail-line\r\n" {
		t.Fatalf("fCRLF got %q", string(b1))
	}
	if string(b2) != "a\nb\ntail-line" {
		t.Fatalf("fNoTrail got %q", string(b2))
	}
	if string(b3) != "tail-line\n" {
		t.Fatalf("fEmpty got %q", string(b3))
	}
}

func TestText_LineDeleteRangeAndGuards(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	newFakeRecycleBackend(t)

	dir := t.TempDir()
	f := filepath.Join(dir, "lines.txt")
	orig := "L1\r\nL2\r\nL3\r\nL4\r\nL5\r\n"
	if err := os.WriteFile(f, []byte(orig), 0o644); err != nil {
		t.Fatal(err)
	}

	// Delete lines 2-4 (60% of 20 bytes < 32 B shrink threshold).
	ans, raw, code := runJSONDispatch(t, "replace-text", f, "--delete-lines", "2-4", "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("delete-lines 2-4 failed: %s", raw)
	}
	got, _ := os.ReadFile(f)
	if string(got) != "L1\r\nL5\r\n" {
		t.Fatalf("got %q", string(got))
	}

	// Delete single line 2 to end using 2-$.
	ans, raw, code = runJSONDispatch(t, "replace-text", f, "--delete-lines", "2-$", "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("delete-lines 2-$ failed: %s", raw)
	}
	got, _ = os.ReadFile(f)
	if string(got) != "L1\r\n" {
		t.Fatalf("got %q", string(got))
	}

	// Deleting the last remaining line refuses without --allow-empty.
	ans, raw, code = runJSONDispatch(t, "replace-text", f, "--delete-lines", "1", "--json")
	if code != 10 || ans.Reason != reasonEmptyResultRefused {
		t.Fatalf("expected empty-result-refused, got code=%d raw=%s", code, raw)
	}
	ans, raw, code = runJSONDispatch(t, "replace-text", f, "--delete-lines", "1", "--allow-empty", "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("delete-lines 1 --allow-empty failed: %s", raw)
	}
	got, _ = os.ReadFile(f)
	if len(got) != 0 {
		t.Fatalf("expected empty file, got %q", string(got))
	}

	// Out-of-range delete refuses cleanly.
	f2 := filepath.Join(dir, "big.txt")
	big := strings.Repeat("line-item-0123456789\n", 4)
	if err := os.WriteFile(f2, []byte(big), 0o644); err != nil {
		t.Fatal(err)
	}
	_, raw, code = runJSONDispatch(t, "replace-text", f2, "--delete-lines", "3-9", "--json")
	if code != 10 {
		t.Fatalf("out-of-range delete expected exit 10, got %d (%s)", code, raw)
	}
	// Shrink guard still applies to delete-lines on >=32 B files.
	ans, raw, code = runJSONDispatch(t, "replace-text", f2, "--delete-lines", "2-4", "--json")
	if code != 10 || ans.Reason != reasonShrinkRefused {
		t.Fatalf("expected shrink-refused, got code=%d raw=%s", code, raw)
	}
}

func TestText_PairsMixedModesAtomic(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	newFakeRecycleBackend(t)

	dir := t.TempDir()
	f1 := filepath.Join(dir, "f1.txt")
	f2 := filepath.Join(dir, "f2.txt")
	c1 := "top\r\nver=1\r\nDROP\r\nend\r\n"
	c2 := "top\r\nver=2\r\nDROP\r\nend\r\n"
	if err := os.WriteFile(f1, []byte(c1), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f2, []byte(c2), 0o644); err != nil {
		t.Fatal(err)
	}

	pairsFile := filepath.Join(dir, "mixed_pairs.json")
	body := `{
		"pairs": [
			{"mode": "insert-before", "line": 1, "new": "# header"},
			{"mode": "regex", "old": "^ver=(\\d+)$", "new": "ver=$1.0"},
			{"mode": "insert-after", "old": "top", "new": "after-top"},
			{"mode": "delete-lines", "lines": "4"},
			{"mode": "literal", "old": "end", "new": "done"},
			{"mode": "append", "new": "# footer"}
		]
	}`
	if err := os.WriteFile(pairsFile, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}

	ans, raw, code := runJSONDispatch(t, "replace-text", f1, f2, "--pairs", pairsFile, "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("mixed pairs failed: %s", raw)
	}
	got1, _ := os.ReadFile(f1)
	want1 := "# header\r\ntop\r\nafter-top\r\nver=1.0\r\ndone\r\n# footer\r\n"
	if string(got1) != want1 {
		t.Fatalf("f1 got %q want %q", string(got1), want1)
	}

	// Atomic refusal when second file fails a pair.
	f3 := filepath.Join(dir, "f3.txt")
	c3Orig := "top\r\nver=3\r\nend\r\n"
	if err := os.WriteFile(f3, []byte(c3Orig), 0o644); err != nil {
		t.Fatal(err)
	}
	failPairs := filepath.Join(dir, "fail_pairs.json")
	if err := os.WriteFile(failPairs, []byte(`[{"mode":"regex","old":"^ver=1\\.0$","new":"ver=1.1"}]`), 0o644); err != nil {
		t.Fatal(err)
	}
	ans, raw, code = runJSONDispatch(t, "replace-text", f1, f3, "--pairs", failPairs, "--json")
	if code != 10 || ans.Reason != reasonCountMismatch {
		t.Fatalf("expected atomic count-mismatch, got code=%d raw=%s", code, raw)
	}
	after1, _ := os.ReadFile(f1)
	after3, _ := os.ReadFile(f3)
	if string(after1) != want1 || string(after3) != c3Orig {
		t.Fatal("atomic refusal modified files")
	}
}

func TestText_PatternAndLineOpsRefuseBinaryAndInvalidUTF8(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	newFakeRecycleBackend(t)

	dir := t.TempDir()
	ins := filepath.Join(dir, "ins.txt")
	if err := os.WriteFile(ins, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	pngFile := filepath.Join(dir, "img.png")
	if err := os.WriteFile(pngFile, []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1A, '\n', 'a'}, 0o644); err != nil {
		t.Fatal(err)
	}
	badUTF8 := filepath.Join(dir, "bad.txt")
	if err := os.WriteFile(badUTF8, []byte{'a', '\n', 0xFF, 0xFE, '\n'}, 0o644); err != nil {
		t.Fatal(err)
	}

	ans, raw, code := runJSONDispatch(t, "replace-text", pngFile, "--append", "--new-file", ins, "--json")
	if code != 10 || ans.Reason != reasonBinaryFile {
		t.Fatalf("png append expected binary-file, got code=%d raw=%s", code, raw)
	}
	ans, raw, code = runJSONDispatch(t, "replace-text", badUTF8, "--delete-lines", "1", "--json")
	if code != 10 || ans.Reason != reasonEncodingRefused {
		t.Fatalf("bad utf8 delete expected encoding-refused, got code=%d raw=%s", code, raw)
	}
}
