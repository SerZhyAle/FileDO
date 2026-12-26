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
	savedNoHist := noHistoryFlag
	defer func() { noHistoryFlag = savedNoHist }()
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

func TestReadText_SeveralFilesAndRanges(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	dir := t.TempDir()
	a := filepath.Join(dir, "a.txt")
	b := filepath.Join(dir, "b.txt")
	if err := os.WriteFile(a, []byte("a1\na2\na3\na4\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(b, []byte("b1\r\nb2\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	texts := func(data interface{}) string {
		list, _ := data.([]interface{})
		var out []string
		for _, one := range list {
			m, _ := one.(map[string]interface{})
			text, ok := m["text"].(string)
			if !ok {
				text = "!" + fmt.Sprint(m["exitCode"])
			}
			out = append(out, text)
		}
		return strings.Join(out, "|")
	}

	ans, raw, code := runJSONDispatch(t, "read-text", a, "--lines", "1-2,4", b, "--json")
	if code != 0 || texts(ans.Data["parts"]) != "a1\na2|a4|b1\nb2" {
		t.Fatalf("parts failed: code=%d raw=%s", code, raw)
	}

	ans, raw, code = runJSONDispatch(t, "read-text", a, filepath.Join(dir, "missing.txt"), b, "--json")
	if code != 11 || texts(ans.Data["parts"]) != "a1\na2\na3\na4|!11|b1\nb2" {
		t.Fatalf("missing part: code=%d raw=%s", code, raw)
	}

	// The limit holds for the whole answer: a takes 11 bytes, b needs 5 of the 4 left.
	ans, raw, code = runJSONDispatch(t, "read-text", a, b, "--max-bytes", "15", "--json")
	if code != 10 || texts(ans.Data["parts"]) != "a1\na2\na3\na4|!10" {
		t.Fatalf("shared limit: code=%d raw=%s", code, raw)
	}

	ans, raw, code = runJSONDispatch(t, "read-text", a, "--lines", "2", "--json")
	if _, has := ans.Data["parts"]; has || code != 0 || ans.Data["text"] != "a2" {
		t.Fatalf("one part must answer as before: code=%d raw=%s", code, raw)
	}
}

func TestReadText_MixedUTF8AndLegacyByte(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	dir := t.TempDir()

	// Modeled on LICENSE: valid UTF-8 sequences plus one legacy 0xA9 byte.
	mixedPath := filepath.Join(dir, "mixed_license.txt")
	mixedRaw := append([]byte("FreeType\r\ncopyright "), 0xA9)
	mixedRaw = append(mixedRaw, []byte(" <year> The Authors\r\nSzathmáry\r\nInc.’s\r\n© line 5\r\n© line 6\r\n")...)
	if err := os.WriteFile(mixedPath, mixedRaw, 0o644); err != nil {
		t.Fatal(err)
	}

	ans, raw, code := runJSONDispatch(t, "read-text", mixedPath, "--keep-eol", "--only", "text", "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("mixed LICENSE read-text failed: code=%d raw=%s", code, raw)
	}
	enc, _ := ans.Data["encoding"].(map[string]interface{})
	if enc["name"] != "utf-8" || enc["bom"] != false {
		t.Fatalf("mixed encoding = %v, want utf-8 bom=false", enc)
	}
	if ans.Data["encodingDetected"] != true {
		t.Fatalf("mixed encodingDetected = %v, want true", ans.Data["encodingDetected"])
	}
	if ans.Data["hasBroken"] != true {
		t.Fatalf("mixed hasBroken = %v, want true", ans.Data["hasBroken"])
	}
	broken, _ := ans.Data["broken"].(map[string]interface{})
	if broken["invalidUtf8Count"] != float64(1) {
		t.Fatalf("mixed invalidUtf8Count = %v, want 1 (broken=%v)", broken["invalidUtf8Count"], broken)
	}
	if _, hasRepl := broken["replacementCount"]; hasRepl {
		t.Fatalf("inserted U+FFFD must not be double-counted as replacementCount: %v", broken)
	}
	invLines, _ := broken["invalidUtf8Lines"].([]interface{})
	if len(invLines) != 1 || invLines[0] != float64(2) {
		t.Fatalf("mixed invalidUtf8Lines = %v, want [2]", invLines)
	}
	wantText := "FreeType\r\ncopyright \uFFFD <year> The Authors\r\nSzathmáry\r\nInc.’s\r\n© line 5\r\n© line 6\r\n"
	if ans.Data["text"] != wantText {
		t.Fatalf("mixed text = %q, want %q", ans.Data["text"], wantText)
	}

	// Plain console output reports utf-8, broken byte line, preserved UTF-8, and U+FFFD.
	resetRunOutcome()
	globalInterruptHandler = NewInterruptHandler()
	savedNoHist := noHistoryFlag
	savedMode := jsonOutputMode
	noHistoryFlag = true
	jsonOutputMode = false
	out := captureStdout(t, func() {
		if derr := dispatchLine([]string{"read-text", mixedPath}, NewHistoryLogger(nil), false); derr != nil {
			t.Errorf("console mixed read-text failed: %v", derr)
		}
	})
	noHistoryFlag = savedNoHist
	jsonOutputMode = savedMode
	resetRunOutcome()
	for _, want := range []string{"Encoding: utf-8 (BOM: false) -> UTF-8", "Broken characters: invalid UTF-8 (1, lines 2)", "copyright \uFFFD <year>", "Szathmáry", "Inc.’s", "© line 5"} {
		if !strings.Contains(out, want) {
			t.Fatalf("console output missing %q:\n%s", want, out)
		}
	}

	// Explicit --encoding utf-8 remains strict (exit 10 encoding-refused).
	ans, raw, code = runJSONDispatch(t, "read-text", mixedPath, "--encoding", "utf-8", "--keep-eol", "--only", "text", "--json")
	if code != 10 || ans.Status != "refused" || ans.Reason != reasonEncodingRefused {
		t.Fatalf("explicit utf-8 must stay strict: code=%d raw=%s", code, raw)
	}

	// Minimal 1-sequence UTF-8 + single 0xA9, Cyrillic UTF-8 + 0xA9, literal U+FFFD + 0xA9,
	// undefined cp1252 byte beside valid UTF-8, and mixed bytes past the 64 KiB sample cap.
	cases := []struct {
		name         string
		raw          []byte
		wantText     string
		wantInvCount float64
		wantInvLine  float64
		wantReplCnt  float64
	}{
		{
			name:         "one_utf8_plus_0xA9",
			raw:          []byte("Copyright \xA9 2020\nSzathm\xC3\xA1ry\n"),
			wantText:     "Copyright \uFFFD 2020\nSzathmáry",
			wantInvCount: 1,
			wantInvLine:  1,
		},
		{
			name:         "cyrillic_utf8_plus_0xA9",
			raw:          []byte("Привет, мир!\nCopyright \xA9 2020\n"),
			wantText:     "Привет, мир!\nCopyright \uFFFD 2020",
			wantInvCount: 1,
			wantInvLine:  2,
		},
		{
			name:         "literal_fffd_plus_0xA9",
			raw:          []byte("a \uFFFD b\nc \xA9 d\nSzathm\xC3\xA1ry\n"),
			wantText:     "a \uFFFD b\nc \uFFFD d\nSzathmáry",
			wantInvCount: 1,
			wantInvLine:  2,
			wantReplCnt:  1,
		},
		{
			name:         "valid_utf8_plus_undefined_cp1252_byte",
			raw:          []byte{'a', '\n', 0xC3, 0xA1, 0x81, '\n'},
			wantText:     "a\ná\uFFFD",
			wantInvCount: 1,
			wantInvLine:  2,
		},
		{
			name:         "mixed_after_64k_ascii",
			raw:          append([]byte(strings.Repeat("a", maxEncodingDetectSample+4)), []byte("\n\xA9\nSzathm\xC3\xA1ry\n")...),
			wantText:     strings.Repeat("a", maxEncodingDetectSample+4) + "\n\uFFFD\nSzathmáry",
			wantInvCount: 1,
			wantInvLine:  2,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(dir, tc.name+".txt")
			if err := os.WriteFile(p, tc.raw, 0o644); err != nil {
				t.Fatal(err)
			}
			ans, raw, code := runJSONDispatch(t, "read-text", p, "--json")
			if code != 0 || ans.Status != "done" {
				t.Fatalf("%s failed: code=%d raw=%s", tc.name, code, raw)
			}
			enc, _ := ans.Data["encoding"].(map[string]interface{})
			if enc["name"] != "utf-8" || ans.Data["hasBroken"] != true {
				t.Fatalf("%s got enc=%v hasBroken=%v, want utf-8 hasBroken=true", tc.name, enc, ans.Data["hasBroken"])
			}
			if ans.Data["text"] != tc.wantText {
				t.Fatalf("%s text = %q, want %q", tc.name, ans.Data["text"], tc.wantText)
			}
			b, _ := ans.Data["broken"].(map[string]interface{})
			if b["invalidUtf8Count"] != tc.wantInvCount {
				t.Fatalf("%s invalidUtf8Count = %v, want %v", tc.name, b["invalidUtf8Count"], tc.wantInvCount)
			}
			lines, _ := b["invalidUtf8Lines"].([]interface{})
			if len(lines) != 1 || lines[0] != tc.wantInvLine {
				t.Fatalf("%s invalidUtf8Lines = %v, want [%v]", tc.name, lines, tc.wantInvLine)
			}
			if tc.wantReplCnt > 0 && b["replacementCount"] != tc.wantReplCnt {
				t.Fatalf("%s replacementCount = %v, want %v", tc.name, b["replacementCount"], tc.wantReplCnt)
			}
			if tc.wantReplCnt == 0 {
				if _, has := b["replacementCount"]; has {
					t.Fatalf("%s unexpected replacementCount in %v", tc.name, b)
				}
			}
		})
	}

	// Genuine single-byte files (including accidental valid UTF-8 byte pairs in Cyrillic)
	// stay decoded in their legacy code page with hasBroken=false.
	legacy1251, err := charmap.Windows1251.NewEncoder().Bytes([]byte("Ні, привіт!\n"))
	if err != nil {
		t.Fatal(err)
	}
	legacyKoi, err := charmap.KOI8R.NewEncoder().Bytes([]byte("всё"))
	if err != nil {
		t.Fatal(err)
	}
	legacy866, err := charmap.CodePage866.NewEncoder().Bytes([]byte("привет"))
	if err != nil {
		t.Fatal(err)
	}
	legacyCases := []struct {
		name     string
		raw      []byte
		wantEnc  string
		wantText string
	}{
		{"cp1252_copyright_and_accent", []byte("Copyright \xA9 2020\nCaf\xE9\n"), "windows-1252", "Copyright © 2020\nCafé"},
		{"cp1252_dominant", []byte("Copyright \xA9 2020\nCaf\xE9 r\xE9sum\xE9 \xFCber\nSzathm\xC3\xA1ry\n"), "windows-1252", "Copyright © 2020\nCafé résumé über\nSzathmÃ¡ry"},
		{"cp1251_accidental_utf8", legacy1251, "windows-1251", "Ні, привіт!"},
		{"koi8r_accidental_utf8", legacyKoi, "koi8-r", "всё"},
		{"cp866_accidental_utf8", legacy866, "cp866", "привет"},
	}
	for _, tc := range legacyCases {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(dir, tc.name+".txt")
			if err := os.WriteFile(p, tc.raw, 0o644); err != nil {
				t.Fatal(err)
			}
			ans, raw, code := runJSONDispatch(t, "read-text", p, "--json")
			if code != 0 || ans.Status != "done" {
				t.Fatalf("%s failed: code=%d raw=%s", tc.name, code, raw)
			}
			enc, _ := ans.Data["encoding"].(map[string]interface{})
			if enc["name"] != tc.wantEnc || ans.Data["hasBroken"] != false {
				t.Fatalf("%s got enc=%v hasBroken=%v, want %s hasBroken=false", tc.name, enc, ans.Data["hasBroken"], tc.wantEnc)
			}
			if ans.Data["text"] != tc.wantText {
				t.Fatalf("%s text = %q, want %q", tc.name, ans.Data["text"], tc.wantText)
			}
		})
	}

	// Valid UTF-8 C1 control sequence plus invalid byte must still be refused.
	c1Only := filepath.Join(dir, "c1_only.txt")
	if err := os.WriteFile(c1Only, []byte{0xC2, 0x80, 0xC2, 0x81, 0x81}, 0o644); err != nil {
		t.Fatal(err)
	}
	ans, raw, code = runJSONDispatch(t, "read-text", c1Only, "--json")
	if code != 10 || ans.Status != "refused" || ans.Reason != reasonEncodingRefused {
		t.Fatalf("c1-only mixed bytes must stay refused: code=%d raw=%s", code, raw)
	}
}

func TestReadText_IsolatedCopyright0xA9(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	dir := t.TempDir()

	encodeCP866 := func(s string) []byte {
		t.Helper()
		b, err := charmap.CodePage866.NewEncoder().Bytes([]byte(s))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}

	mixedCP866 := append([]byte("Copyright \xA9 2020\n"), encodeCP866("Привет\n")...)

	cases := []struct {
		name     string
		raw      []byte
		wantEnc  string
		wantText string
	}{
		{"reproducer_space_flanked", []byte("Copyright \xA9 2020\n"), "windows-1252", "Copyright © 2020"},
		{"before_digit", []byte("Copyright \xA92020\n"), "windows-1252", "Copyright ©2020"},
		{"start_of_file", []byte("\xA9 2020\n"), "windows-1252", "© 2020"},
		{"end_of_file", []byte("2020 \xA9"), "windows-1252", "2020 ©"},
		{"parens", []byte("(\xA9)"), "windows-1252", "(©)"},
		{"repeated_0xA9", []byte("Copyright \xA9 2020\nCopyright \xA9 2021\n"), "windows-1252", "Copyright © 2020\nCopyright © 2021"},
		{"adjacent_ascii", []byte("Copyright\xA9 2020\n"), "windows-1252", "Copyright© 2020"},
		{"single_byte_0xA9", []byte{0xA9}, "windows-1252", "©"},
		{"isolated_reg_0xAE", []byte("Acme \xAE Corp\n"), "windows-1252", "Acme ® Corp"},
		{"isolated_section_0xA7", []byte("\xA7 5\n"), "windows-1252", "§ 5"},
		{"isolated_pound_0xA3", []byte("100 \xA3\n"), "windows-1252", "100 £"},
		{"isolated_yen_0xA5", []byte("500 \xA5\n"), "windows-1252", "500 ¥"},
		{"cp866_word", encodeCP866("Привет, мир!\n"), "cp866", "Привет, мир!"},
		{"cp866_with_0xA9_and_cyrillic", mixedCP866, "cp866", "Copyright й 2020\nПривет"},
		{"cp866_isolated_a", []byte("1 \xA0 2\n"), "cp866", "1 а 2"},
		{"cp866_isolated_v", []byte("API \xA2 v2\n"), "cp866", "API в v2"},
		{"cp866_isolated_p", []byte("\xAF. 1\n"), "cp866", "п. 1"},
		{"cp866_letter_list", []byte("\xA0, \xA1, \xA2\n"), "cp866", "а, б, в"},
		{"cp866_hyphen_range", []byte("\xA0-\xEF\n"), "cp866", "а-я"},
		{"cp866_short_i_words", encodeCP866("мой край\n"), "cp866", "мой край"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(dir, tc.name+".txt")
			if err := os.WriteFile(p, tc.raw, 0o644); err != nil {
				t.Fatal(err)
			}
			ans, raw, code := runJSONDispatch(t, "read-text", p, "--json")
			if code != 0 || ans.Status != "done" {
				t.Fatalf("%s failed: code=%d raw=%s", tc.name, code, raw)
			}
			enc, _ := ans.Data["encoding"].(map[string]interface{})
			if enc["name"] != tc.wantEnc || ans.Data["hasBroken"] != false {
				t.Fatalf("%s got enc=%v hasBroken=%v, want %s hasBroken=false", tc.name, enc, ans.Data["hasBroken"], tc.wantEnc)
			}
			if ans.Data["text"] != tc.wantText {
				t.Fatalf("%s text = %q, want %q", tc.name, ans.Data["text"], tc.wantText)
			}
		})
	}
}
