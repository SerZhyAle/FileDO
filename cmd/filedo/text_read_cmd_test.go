//go:build windows

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"filedo/statedir"

	"golang.org/x/text/encoding/charmap"
)

func TestReadText_Windows1251AndUTF8BOMMatchCyrillic(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	dir := t.TempDir()

	cyrillic := "Привет, мир!\r\nВторая строка с буквой ё\r\nОдеса, їжак, єнот\r\n"
	cp1251Bytes, err := charmap.Windows1251.NewEncoder().Bytes([]byte(cyrillic))
	if err != nil {
		t.Fatalf("encode windows-1251: %v", err)
	}
	utf8BOMBytes := append([]byte{0xEF, 0xBB, 0xBF}, []byte("Привет, мир!\nВторая строка с буквой ё\nОдеса, їжак, єнот\n")...)

	f1251 := filepath.Join(dir, "cp1251.txt")
	fUTF8 := filepath.Join(dir, "utf8bom.txt")
	if err := os.WriteFile(f1251, cp1251Bytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fUTF8, utf8BOMBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	ans1, raw1, code1 := runJSONDispatch(t, "read-text", f1251, "--json")
	if code1 != 0 || ans1.Status != "done" {
		t.Fatalf("cp1251 read-text failed: code=%d raw=%s", code1, raw1)
	}
	ans2, raw2, code2 := runJSONDispatch(t, "read-text", fUTF8, "--json")
	if code2 != 0 || ans2.Status != "done" {
		t.Fatalf("utf8+bom read-text failed: code=%d raw=%s", code2, raw2)
	}

	wantText := "Привет, мир!\nВторая строка с буквой ё\nОдеса, їжак, єнот"
	if ans1.Data["text"] != wantText {
		t.Fatalf("cp1251 text = %q, want %q", ans1.Data["text"], wantText)
	}
	if ans2.Data["text"] != wantText {
		t.Fatalf("utf8+bom text = %q, want %q", ans2.Data["text"], wantText)
	}
	if ans1.Data["text"] != ans2.Data["text"] {
		t.Fatalf("cp1251 and utf8+bom texts differ: %q vs %q", ans1.Data["text"], ans2.Data["text"])
	}
	if ans1.Data["outputEncoding"] != "utf-8" || ans2.Data["outputEncoding"] != "utf-8" {
		t.Fatalf("expected outputEncoding=utf-8, got %v / %v", ans1.Data["outputEncoding"], ans2.Data["outputEncoding"])
	}

	enc1, _ := ans1.Data["encoding"].(map[string]interface{})
	enc2, _ := ans2.Data["encoding"].(map[string]interface{})
	if enc1["name"] != "windows-1251" || enc1["bom"] != false {
		t.Fatalf("cp1251 encoding = %v, want windows-1251 bom=false", enc1)
	}
	if enc2["name"] != "utf-8" || enc2["bom"] != true {
		t.Fatalf("utf8+bom encoding = %v, want utf-8 bom=true", enc2)
	}
	if ans1.Data["lineEndings"] != "crlf" || ans2.Data["lineEndings"] != "lf" {
		t.Fatalf("lineEndings = %v / %v, want crlf / lf", ans1.Data["lineEndings"], ans2.Data["lineEndings"])
	}

	// Plain console output names encoding, BOM, line endings, UTF-8, and prints the Cyrillic text.
	resetRunOutcome()
	globalInterruptHandler = NewInterruptHandler()
	noHistoryFlag = true
	savedMode := jsonOutputMode
	jsonOutputMode = false
	defer func() {
		jsonOutputMode = savedMode
		resetRunOutcome()
	}()
	out := captureStdout(t, func() {
		if derr := dispatchLine([]string{"read-text", f1251}, NewHistoryLogger(nil), false); derr != nil {
			t.Errorf("console read-text failed: %v", derr)
		}
	})
	for _, want := range []string{"Encoding: windows-1251 (BOM: false) -> UTF-8", "Line endings: crlf", "Привет, мир!", "Одеса, їжак, єнот"} {
		if !strings.Contains(out, want) {
			t.Fatalf("console output missing %q:\n%s", want, out)
		}
	}
}

func TestReadText_LineRangesHeadTailAndMutualExclusion(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	dir := t.TempDir()

	var sb strings.Builder
	for i := 1; i <= 25; i++ {
		fmt.Fprintf(&sb, "line %02d\r\n", i)
	}
	f := filepath.Join(dir, "lines.txt")
	if err := os.WriteFile(f, []byte(sb.String()), 0o644); err != nil {
		t.Fatal(err)
	}

	// --lines 10-20 prints exactly eleven lines (10..20 inclusive).
	ans, raw, code := runJSONDispatch(t, "read-text", f, "--lines", "10-20", "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("--lines 10-20 failed: code=%d raw=%s", code, raw)
	}
	if ans.Numbers["selectedLines"] != float64(11) || ans.Numbers["startLine"] != float64(10) || ans.Numbers["endLine"] != float64(20) {
		t.Fatalf("unexpected range numbers: %v", ans.Numbers)
	}
	gotLines := strings.Split(ans.Data["text"].(string), "\n")
	if len(gotLines) != 11 || gotLines[0] != "line 10" || gotLines[10] != "line 20" {
		t.Fatalf("expected 11 lines 10..20, got %d (%v)", len(gotLines), gotLines)
	}

	// Single line --lines 5.
	ans, raw, code = runJSONDispatch(t, "read-text", f, "--lines", "5", "--json")
	if code != 0 || ans.Numbers["selectedLines"] != float64(1) || ans.Data["text"] != "line 05" {
		t.Fatalf("--lines 5 failed: code=%d raw=%s", code, raw)
	}

	// Open-ended --lines 23-.
	ans, raw, code = runJSONDispatch(t, "read-text", f, "--lines", "23-", "--json")
	if code != 0 || ans.Numbers["selectedLines"] != float64(3) || ans.Data["text"] != "line 23\nline 24\nline 25" {
		t.Fatalf("--lines 23- failed: code=%d raw=%s", code, raw)
	}

	// Past EOF --lines 100-110 returns 0 lines cleanly.
	ans, raw, code = runJSONDispatch(t, "read-text", f, "--lines", "100-110", "--json")
	if code != 0 || ans.Numbers["selectedLines"] != float64(0) || ans.Data["text"] != "" {
		t.Fatalf("--lines 100-110 failed: code=%d raw=%s", code, raw)
	}

	// --head 4 and --tail 3.
	ans, raw, code = runJSONDispatch(t, "read-text", f, "--head", "4", "--json")
	if code != 0 || ans.Numbers["selectedLines"] != float64(4) || ans.Data["text"] != "line 01\nline 02\nline 03\nline 04" {
		t.Fatalf("--head 4 failed: code=%d raw=%s", code, raw)
	}
	ans, raw, code = runJSONDispatch(t, "read-text", f, "--tail", "3", "--json")
	if code != 0 || ans.Numbers["selectedLines"] != float64(3) || ans.Numbers["startLine"] != float64(23) || ans.Data["text"] != "line 23\nline 24\nline 25" {
		t.Fatalf("--tail 3 failed: code=%d raw=%s", code, raw)
	}

	// Mutually exclusive combinations are refused with exit 10.
	for _, bad := range [][]string{
		{"read-text", f, "--lines", "1-5", "--head", "3", "--json"},
		{"read-text", f, "--head", "3", "--tail", "3", "--json"},
		{"read-text", f, "--lines", "20-10", "--json"},
		{"read-text", f, "--lines", "0-5", "--json"},
		{"read-text", f, "--head", "0", "--json"},
	} {
		ans, raw, code = runJSONDispatch(t, bad...)
		if code != 10 || ans.Status != "refused" {
			t.Fatalf("%v: expected exit 10 refused, got code=%d raw=%s", bad, code, raw)
		}
	}
}

func TestReadText_RefusesBinaryOversizedAndUnreadableEncoding(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	dir := t.TempDir()

	// Binary by PNG signature and by NUL byte.
	png := filepath.Join(dir, "img.png")
	if err := os.WriteFile(png, []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1A, '\n', 0, 1}, 0o644); err != nil {
		t.Fatal(err)
	}
	nul := filepath.Join(dir, "nul.txt")
	if err := os.WriteFile(nul, []byte("hello\x00world\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, bf := range []string{png, nul} {
		ans, raw, code := runJSONDispatch(t, "read-text", bf, "--json")
		if code != 10 || ans.Status != "refused" || ans.Reason != reasonBinaryFile {
			t.Fatalf("%s: want binary-file exit 10, got code=%d raw=%s", bf, code, raw)
		}
	}

	// Oversized file refused before dumping via --max-bytes.
	big := filepath.Join(dir, "big.txt")
	var sb strings.Builder
	for i := 1; i <= 50; i++ {
		fmt.Fprintf(&sb, "row-%02d: 0123456789abcdef\n", i)
	}
	if err := os.WriteFile(big, []byte(sb.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	ans, raw, code := runJSONDispatch(t, "read-text", big, "--max-bytes", "100", "--json")
	if code != 10 || ans.Status != "refused" || ans.Reason != reasonFileTooLarge {
		t.Fatalf("whole-file over --max-bytes: want file-too-large exit 10, got code=%d raw=%s", code, raw)
	}
	// Small slice under --max-bytes succeeds, while large slice over --max-bytes is refused.
	ans, raw, code = runJSONDispatch(t, "read-text", big, "--head", "2", "--max-bytes", "100", "--json")
	if code != 0 || ans.Status != "done" || ans.Numbers["selectedLines"] != float64(2) {
		t.Fatalf("small slice under --max-bytes failed: code=%d raw=%s", code, raw)
	}
	ans, raw, code = runJSONDispatch(t, "read-text", big, "--head", "20", "--max-bytes", "100", "--json")
	if code != 10 || ans.Status != "refused" || ans.Reason != reasonFileTooLarge {
		t.Fatalf("slice over --max-bytes: want file-too-large exit 10, got code=%d raw=%s", code, raw)
	}

	// Unsupported UTF-32 BOM and corrupt UTF-8 BOM refused with encoding-refused.
	u32 := filepath.Join(dir, "u32.txt")
	if err := os.WriteFile(u32, []byte{0xFF, 0xFE, 0x00, 0x00, 'a', 0, 0, 0}, 0o644); err != nil {
		t.Fatal(err)
	}
	badBom := filepath.Join(dir, "bad_bom.txt")
	if err := os.WriteFile(badBom, []byte{0xEF, 0xBB, 0xBF, 0xFF, 0xFE, '\n'}, 0o644); err != nil {
		t.Fatal(err)
	}
	corrupt := filepath.Join(dir, "corrupt.txt")
	// No candidate code page reads these as text: 0x81 is undefined in
	// windows-1252, 0x98 in windows-1251, and cp866 and koi8-r give mostly
	// box drawing. (Bytes 0x80-0x9F alone are plain capitals in cp866.)
	if err := os.WriteFile(corrupt, []byte{'a', '\n', 0x81, 0x98, 0xB3, 0xBA, 0xB4, '\n'}, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, ef := range []string{u32, badBom, corrupt} {
		ans, raw, code = runJSONDispatch(t, "read-text", ef, "--json")
		if code != 10 || ans.Status != "refused" || ans.Reason != reasonEncodingRefused {
			t.Fatalf("%s: want encoding-refused exit 10, got code=%d raw=%s", ef, code, raw)
		}
	}
}

func TestReadText_UTF16LegacyEncodingsEmptyAndCrossCutting(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	dir := t.TempDir()

	// UTF-16LE and UTF-16BE with BOM.
	u16le := filepath.Join(dir, "u16le.txt")
	u16be := filepath.Join(dir, "u16be.txt")
	if err := os.WriteFile(u16le, encodeUTF16Bytes("Строка 1\r\nСтрока 2\r\n", true, false), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(u16be, encodeUTF16Bytes("Строка 1\nСтрока 2\n", true, true), 0o644); err != nil {
		t.Fatal(err)
	}
	ans, raw, code := runJSONDispatch(t, "read-text", u16le, "--json")
	if code != 0 || ans.Data["text"] != "Строка 1\nСтрока 2" {
		t.Fatalf("utf-16le failed: code=%d raw=%s", code, raw)
	}
	ans, raw, code = runJSONDispatch(t, "read-text", u16be, "--json")
	if code != 0 || ans.Data["text"] != "Строка 1\nСтрока 2" {
		t.Fatalf("utf-16be failed: code=%d raw=%s", code, raw)
	}

	// Explicit --encoding koi8-r and cp866, plus auto-detected windows-1252.
	koiBytes, err := charmap.KOI8R.NewEncoder().Bytes([]byte("Привет, мир!\n"))
	if err != nil {
		t.Fatal(err)
	}
	fKoi := filepath.Join(dir, "koi8r.txt")
	if err := os.WriteFile(fKoi, koiBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	ans, raw, code = runJSONDispatch(t, "read-text", fKoi, "--encoding", "koi8-r", "--json")
	if code != 0 || ans.Data["text"] != "Привет, мир!" {
		t.Fatalf("explicit koi8-r failed: code=%d raw=%s", code, raw)
	}

	w1252Bytes, err := charmap.Windows1252.NewEncoder().Bytes([]byte("Café résumé über\n"))
	if err != nil {
		t.Fatal(err)
	}
	f1252 := filepath.Join(dir, "w1252.txt")
	if err := os.WriteFile(f1252, w1252Bytes, 0o644); err != nil {
		t.Fatal(err)
	}
	ans, raw, code = runJSONDispatch(t, "read-text", f1252, "--json")
	if code != 0 || ans.Data["text"] != "Café résumé über" {
		t.Fatalf("auto windows-1252 failed: code=%d raw=%s", code, raw)
	}
	enc1252, _ := ans.Data["encoding"].(map[string]interface{})
	if enc1252["name"] != "windows-1252" {
		t.Fatalf("expected windows-1252, got %v", enc1252)
	}

	// Empty file succeeds cleanly.
	empty := filepath.Join(dir, "empty.txt")
	if err := os.WriteFile(empty, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	ans, raw, code = runJSONDispatch(t, "read-text", empty, "--json")
	if code != 0 || ans.Numbers["totalLines"] != float64(0) || ans.Data["text"] != "" {
		t.Fatalf("empty file failed: code=%d raw=%s", code, raw)
	}

	// Directory -> exit 10, missing -> exit 11, --atomic / --plan-out / --max-files -> exit 10.
	_, raw, code = runJSONDispatch(t, "read-text", dir, "--json")
	if code != 10 {
		t.Fatalf("dir expected exit 10, got %d (%s)", code, raw)
	}
	_, raw, code = runJSONDispatch(t, "read-text", filepath.Join(dir, "missing.txt"), "--json")
	if code != 11 {
		t.Fatalf("missing expected exit 11, got %d (%s)", code, raw)
	}
	_, raw, code = runJSONDispatch(t, "read-text", empty, "--atomic", "--json")
	if code != 10 {
		t.Fatalf("--atomic expected exit 10, got %d (%s)", code, raw)
	}
	_, raw, code = runJSONDispatch(t, "read-text", empty, "--plan-out", filepath.Join(dir, "p.json"), "--json")
	if code != 10 {
		t.Fatalf("--plan-out expected exit 10, got %d (%s)", code, raw)
	}
	_, raw, code = runJSONDispatch(t, "read-text", empty, "--max-files", "1", "--json")
	if code != 10 {
		t.Fatalf("--max-files expected exit 10, got %d (%s)", code, raw)
	}

	// Chain preflight + execution works with read-text.
	ans, raw, code = runJSONDispatch(t, "chain", "--step", fmt.Sprintf("read-text %q --head 1", u16le), "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("chain read-text failed: code=%d raw=%s", code, raw)
	}
}
