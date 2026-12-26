//go:build windows

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"filedo/fsx"
	"filedo/statedir"

	"golang.org/x/sys/windows"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/unicode"
)

func encodeUTF16LEWithBOM(t *testing.T, s string) []byte {
	t.Helper()
	enc := unicode.UTF16(unicode.LittleEndian, unicode.UseBOM).NewEncoder()
	out, err := enc.Bytes([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func encodeWin1251(t *testing.T, s string) []byte {
	t.Helper()
	enc := charmap.Windows1251.NewEncoder()
	out, err := enc.Bytes([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestDataPatchCLI_DryRunApplyAndUndoAcrossFormats(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	newFakeRecycleBackend(t)
	dir := t.TempDir()

	// 1. JSON: dry-run leaves file untouched and omits undo; apply updates field and records undo; undo restores byte-for-byte.
	jsonPath := filepath.Join(dir, "cfg.json")
	jsonOrig := []byte("{\r\n  \"app\": {\r\n    \"name\": \"Alpha\",\r\n    \"retries\": 3\r\n  }\r\n}\r\n")
	if err := os.WriteFile(jsonPath, jsonOrig, 0o644); err != nil {
		t.Fatal(err)
	}
	ans, raw, code := runJSONDispatch(t, "data", "patch", jsonPath, "--set", "app.name=Beta", "--dry-run", "--json")
	if code != 0 || ans.Data["dryRun"] != true || ans.Data["changed"] != true {
		t.Fatalf("json dry-run failed: code=%d raw=%s", code, raw)
	}
	if ans.Undo != nil {
		t.Fatalf("json dry-run must omit undo, got %+v (raw=%s)", ans.Undo, raw)
	}
	diff, _ := ans.Data["diff"].(string)
	if !strings.Contains(diff, `-    "name": "Alpha",`) || !strings.Contains(diff, `+    "name": "Beta",`) {
		t.Fatalf("json dry-run diff mismatch:\n%s", diff)
	}
	if got, _ := os.ReadFile(jsonPath); !bytes.Equal(got, jsonOrig) {
		t.Fatalf("json dry-run modified file: %q", got)
	}

	ans, raw, code = runJSONDispatch(t, "data", "patch", jsonPath, "--set", "app.name=Beta", "--json")
	if code != 0 || ans.Data["dryRun"] != false || ans.Data["changed"] != true {
		t.Fatalf("json apply failed: code=%d raw=%s", code, raw)
	}
	if ans.Undo == nil || !ans.Undo.Available || ans.Undo.Storage != "recycle-bin" || ans.Undo.RunID <= 0 {
		t.Fatalf("json apply missing undo descriptor: %+v (raw=%s)", ans.Undo, raw)
	}
	jsonWant := []byte("{\r\n  \"app\": {\r\n    \"name\": \"Beta\",\r\n    \"retries\": 3\r\n  }\r\n}\r\n")
	if got, _ := os.ReadFile(jsonPath); !bytes.Equal(got, jsonWant) {
		t.Fatalf("json patched bytes mismatch:\ngot:  %q\nwant: %q", got, jsonWant)
	}
	// Zero-change re-apply omits undo.
	ansNoop, rawNoop, codeNoop := runJSONDispatch(t, "data", "patch", jsonPath, "--set", "app.name=Beta", "--json")
	if codeNoop != 0 || ansNoop.Data["changed"] != false || ansNoop.Undo != nil {
		t.Fatalf("json zero-change should exit 0 without undo: code=%d undo=%+v raw=%s", codeNoop, ansNoop.Undo, rawNoop)
	}
	// Undo restores original bytes byte-for-byte.
	_, rawUndo, codeUndo := runJSONDispatch(t, "undo", ans.Undo.Command[len("filedo undo "):], "--json")
	if codeUndo != 0 {
		t.Fatalf("json undo failed: code=%d raw=%s", codeUndo, rawUndo)
	}
	if got, _ := os.ReadFile(jsonPath); !bytes.Equal(got, jsonOrig) {
		t.Fatalf("json undo did not restore byte-for-byte:\ngot:  %q\nwant: %q", got, jsonOrig)
	}

	// 2. XML: dry-run + apply attribute/text + undo restores byte-for-byte.
	xmlPath := filepath.Join(dir, "cfg.xml")
	xmlOrig := []byte("<?xml version=\"1.0\" encoding=\"utf-8\"?>\n<root>\n  <item id=\"1\">old</item>\n</root>\n")
	if err := os.WriteFile(xmlPath, xmlOrig, 0o644); err != nil {
		t.Fatal(err)
	}
	ans, raw, code = runJSONDispatch(t, "data", "patch", xmlPath, "--set", "root.item[0]=new", "--dry-run", "--json")
	if code != 0 || ans.Undo != nil || ans.Data["changed"] != true {
		t.Fatalf("xml dry-run failed: code=%d raw=%s", code, raw)
	}
	if got, _ := os.ReadFile(xmlPath); !bytes.Equal(got, xmlOrig) {
		t.Fatalf("xml dry-run modified file")
	}
	ans, raw, code = runJSONDispatch(t, "data", "patch", xmlPath, "--set", "root.item[0]=new", "--json")
	if code != 0 || ans.Undo == nil || !ans.Undo.Available {
		t.Fatalf("xml apply failed: code=%d raw=%s", code, raw)
	}
	if got, _ := os.ReadFile(xmlPath); !bytes.Contains(got, []byte("<item id=\"1\">new</item>")) {
		t.Fatalf("xml patch content unexpected: %q", got)
	}
	_, rawUndo, codeUndo = runJSONDispatch(t, "undo", ans.Undo.Command[len("filedo undo "):], "--json")
	if codeUndo != 0 {
		t.Fatalf("xml undo failed: code=%d raw=%s", codeUndo, rawUndo)
	}
	if got, _ := os.ReadFile(xmlPath); !bytes.Equal(got, xmlOrig) {
		t.Fatalf("xml undo did not restore byte-for-byte:\ngot:  %q\nwant: %q", got, xmlOrig)
	}

	// 3. INI: dry-run + apply preserving comment and delimiter + undo restores byte-for-byte.
	iniPath := filepath.Join(dir, "cfg.ini")
	iniOrig := []byte("; keep this comment\r\n[server]\r\nhost = 127.0.0.1\r\nport = 8080\r\n")
	if err := os.WriteFile(iniPath, iniOrig, 0o644); err != nil {
		t.Fatal(err)
	}
	ans, raw, code = runJSONDispatch(t, "data", "patch", iniPath, "--set", "server.port=9090", "--dry-run", "--json")
	if code != 0 || ans.Undo != nil || ans.Data["changed"] != true {
		t.Fatalf("ini dry-run failed: code=%d raw=%s", code, raw)
	}
	if got, _ := os.ReadFile(iniPath); !bytes.Equal(got, iniOrig) {
		t.Fatalf("ini dry-run modified file")
	}
	ans, raw, code = runJSONDispatch(t, "data", "patch", iniPath, "--set", "server.port=9090", "--json")
	if code != 0 || ans.Undo == nil || !ans.Undo.Available {
		t.Fatalf("ini apply failed: code=%d raw=%s", code, raw)
	}
	iniWant := []byte("; keep this comment\r\n[server]\r\nhost = 127.0.0.1\r\nport = 9090\r\n")
	if got, _ := os.ReadFile(iniPath); !bytes.Equal(got, iniWant) {
		t.Fatalf("ini patch mismatch:\ngot:  %q\nwant: %q", got, iniWant)
	}
	_, rawUndo, codeUndo = runJSONDispatch(t, "undo", ans.Undo.Command[len("filedo undo "):], "--json")
	if codeUndo != 0 {
		t.Fatalf("ini undo failed: code=%d raw=%s", codeUndo, rawUndo)
	}
	if got, _ := os.ReadFile(iniPath); !bytes.Equal(got, iniOrig) {
		t.Fatalf("ini undo did not restore byte-for-byte:\ngot:  %q\nwant: %q", got, iniOrig)
	}
}

func TestDataPatchCLI_EncodingAndEOLPreservationAndOps(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	newFakeRecycleBackend(t)
	dir := t.TempDir()

	// UTF-8 BOM + CRLF JSON.
	utf8BOM := []byte{0xEF, 0xBB, 0xBF}
	jsonPath := filepath.Join(dir, "bom.json")
	jsonOrig := append(append([]byte(nil), utf8BOM...), []byte("{\r\n  \"mode\": \"dev\",\r\n  \"code\": \"007\",\r\n  \"drop\": true\r\n}\r\n")...)
	if err := os.WriteFile(jsonPath, jsonOrig, 0o644); err != nil {
		t.Fatal(err)
	}
	opsPath := filepath.Join(dir, "ops.json")
	opsBody := `[
		{"op":"set","path":"mode","value":"prod"},
		{"op":"set","path":"code","value":"007"},
		{"op":"set","path":"port","value":8443},
		{"op":"delete","path":"drop"}
	]`
	if err := os.WriteFile(opsPath, []byte(opsBody), 0o644); err != nil {
		t.Fatal(err)
	}
	ans, raw, code := runJSONDispatch(t, "data", "patch", jsonPath, "--ops", "@"+opsPath, "--create", "--json")
	if code != 0 || ans.Data["bom"] != true || ans.Data["encoding"] != "utf-8" {
		t.Fatalf("utf-8 bom ops patch failed: code=%d raw=%s", code, raw)
	}
	got, _ := os.ReadFile(jsonPath)
	want := append(append([]byte(nil), utf8BOM...), []byte("{\r\n  \"mode\": \"prod\",\r\n  \"code\": \"007\",\r\n  \"port\": 8443\r\n}\r\n")...)
	if !bytes.Equal(got, want) {
		t.Fatalf("utf-8 bom crlf mismatch:\ngot:  %q\nwant: %q", got, want)
	}
	// Undo restores exact BOM + CRLF bytes.
	if _, rawUndo, c := runJSONDispatch(t, "undo", ans.Undo.Command[len("filedo undo "):], "--json"); c != 0 {
		t.Fatalf("utf-8 bom undo failed: code=%d raw=%s", c, rawUndo)
	}
	if restored, _ := os.ReadFile(jsonPath); !bytes.Equal(restored, jsonOrig) {
		t.Fatalf("utf-8 bom undo mismatch")
	}

	// UTF-16 LE BOM + CRLF XML.
	xmlPath := filepath.Join(dir, "u16.xml")
	xmlOrig := encodeUTF16LEWithBOM(t, "<?xml version=\"1.0\" encoding=\"utf-16\"?>\r\n<cfg>\r\n  <title>Привет</title>\r\n</cfg>\r\n")
	if err := os.WriteFile(xmlPath, xmlOrig, 0o644); err != nil {
		t.Fatal(err)
	}
	ans, raw, code = runJSONDispatch(t, "data", "patch", xmlPath, "--set", "cfg.title=Мир", "--json")
	if code != 0 || ans.Data["bom"] != true || ans.Data["encoding"] != "utf-16le" {
		t.Fatalf("utf-16le patch failed: code=%d raw=%s", code, raw)
	}
	xmlWant := encodeUTF16LEWithBOM(t, "<?xml version=\"1.0\" encoding=\"utf-16\"?>\r\n<cfg>\r\n  <title>Мир</title>\r\n</cfg>\r\n")
	if got, _ := os.ReadFile(xmlPath); !bytes.Equal(got, xmlWant) {
		t.Fatalf("utf-16le crlf mismatch:\ngot:  %x\nwant: %x", got, xmlWant)
	}
	if _, rawUndo, c := runJSONDispatch(t, "undo", ans.Undo.Command[len("filedo undo "):], "--json"); c != 0 {
		t.Fatalf("utf-16le undo failed: code=%d raw=%s", c, rawUndo)
	}
	if restored, _ := os.ReadFile(xmlPath); !bytes.Equal(restored, xmlOrig) {
		t.Fatalf("utf-16le undo mismatch")
	}

	// Windows-1251 + LF INI (with --no-undo).
	iniPath := filepath.Join(dir, "win1251.ini")
	iniOrig := encodeWin1251(t, "[info]\nlabel=Привет\ncount=1\n")
	if err := os.WriteFile(iniPath, iniOrig, 0o644); err != nil {
		t.Fatal(err)
	}
	ans, raw, code = runJSONDispatch(t, "data", "patch", iniPath, "--set", "info.count=2", "--encoding", "windows-1251", "--no-undo", "--json")
	if code != 0 || ans.Undo == nil || ans.Undo.Available || ans.Undo.Storage != "none" {
		t.Fatalf("win1251 --no-undo failed: code=%d undo=%+v raw=%s", code, ans.Undo, raw)
	}
	iniWant := encodeWin1251(t, "[info]\nlabel=Привет\ncount=2\n")
	if got, _ := os.ReadFile(iniPath); !bytes.Equal(got, iniWant) {
		t.Fatalf("win1251 lf mismatch:\ngot:  %x\nwant: %x", got, iniWant)
	}

	// --string forces string type on JSON numeric literal.
	strPath := filepath.Join(dir, "str.json")
	if err := os.WriteFile(strPath, []byte("{\"zip\":\"00123\"}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, raw, code = runJSONDispatch(t, "data", "patch", strPath, "--set", "zip=42", "--string", "--json")
	if code != 0 {
		t.Fatalf("--string patch failed: code=%d raw=%s", code, raw)
	}
	if got, _ := os.ReadFile(strPath); string(got) != "{\"zip\":\"42\"}\n" {
		t.Fatalf("--string result = %q, want %q", got, "{\"zip\":\"42\"}\n")
	}
}

func TestDataPatchCLI_RefusalsAndLockedFile(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	newFakeRecycleBackend(t)
	dir := t.TempDir()

	badJSON := filepath.Join(dir, "bad.json")
	badRaw := []byte("{\"a\":1,")
	emptyFile := filepath.Join(dir, "empty.json")
	binFile := filepath.Join(dir, "bin.json")
	binRaw := []byte{0x7b, 0x00, 0x7d}
	jsonlFile := filepath.Join(dir, "events.jsonl")
	jsonlRaw := []byte("{\"id\":1}\n")
	validJSON := filepath.Join(dir, "valid.json")
	validRaw := []byte("{\"a\":1,\"b\":2}\n")
	_ = os.WriteFile(badJSON, badRaw, 0o644)
	_ = os.WriteFile(emptyFile, nil, 0o644)
	_ = os.WriteFile(binFile, binRaw, 0o644)
	_ = os.WriteFile(jsonlFile, jsonlRaw, 0o644)
	_ = os.WriteFile(validJSON, validRaw, 0o644)

	// Malformed, empty, binary, JSONL, missing key, and bad usage refuse cleanly with exit 10.
	cases := []struct {
		args    []string
		wantMsg string
	}{
		{[]string{"data", "patch", badJSON, "--set", "a=2", "--json"}, ""},
		{[]string{"data", "patch", emptyFile, "--set", "a=2", "--json"}, ""},
		{[]string{"data", "patch", binFile, "--set", "a=2", "--json"}, ""},
		{[]string{"data", "patch", jsonlFile, "--set", "id=2", "--json"}, "data append"},
		{[]string{"data", "patch", validJSON, "--format", "jsonl", "--set", "a=2", "--json"}, "data append"},
		{[]string{"data", "patch", validJSON, "--set", "missing=2", "--json"}, "a"},
		{[]string{"data", "patch", validJSON, "--json"}, ""},
		{[]string{"data", "patch", validJSON, "--set", "no-equals", "--json"}, ""},
		{[]string{"data", "patch", validJSON, "--atomic", "--set", "a=2", "--json"}, ""},
		{[]string{"data", "patch", validJSON, "--plan-out", filepath.Join(dir, "p.json"), "--set", "a=2", "--json"}, ""},
	}
	for _, tc := range cases {
		ans, raw, code := runJSONDispatch(t, tc.args...)
		if code != 10 {
			t.Fatalf("%v: expected exit 10, got code=%d raw=%s", tc.args, code, raw)
		}
		if ans.Undo != nil {
			t.Fatalf("%v: refusal must omit undo, got %+v", tc.args, ans.Undo)
		}
		if tc.wantMsg != "" && !strings.Contains(ans.Message, tc.wantMsg) {
			t.Fatalf("%v: message %q missing %q", tc.args, ans.Message, tc.wantMsg)
		}
	}

	// Refused files must remain completely untouched.
	for _, tc := range []struct {
		path string
		want []byte
	}{
		{badJSON, badRaw},
		{emptyFile, nil},
		{binFile, binRaw},
		{jsonlFile, jsonlRaw},
		{validJSON, validRaw},
	} {
		if got, err := os.ReadFile(tc.path); err != nil || !bytes.Equal(got, tc.want) {
			t.Fatalf("%s modified after refusal: got=%q want=%q err=%v", tc.path, got, tc.want, err)
		}
	}

	// Locked file (exclusive byte-range lock) returns exit 12 leaving file untouched.
	name, err := windows.UTF16PtrFromString(fsx.LongPath(validJSON))
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	var ov windows.Overlapped
	if err := windows.LockFileEx(h, windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY,
		0, math.MaxUint32, math.MaxUint32, &ov); err != nil {
		windows.CloseHandle(h)
		t.Fatal(err)
	}
	ans, raw, code := runJSONDispatch(t, "data", "patch", validJSON, "--set", "a=99", "--json")
	_ = windows.UnlockFileEx(h, 0, math.MaxUint32, math.MaxUint32, &ov)
	windows.CloseHandle(h)
	if code != 12 || ans.Undo != nil {
		t.Fatalf("locked file: expected exit 12 without undo, got code=%d undo=%+v raw=%s", code, ans.Undo, raw)
	}
	if got, _ := os.ReadFile(validJSON); !bytes.Equal(got, validRaw) {
		t.Fatalf("locked file modified: %q", got)
	}
}

// Concurrent data patch runs on one JSON file take turns so every non-conflicting
// key update survives without silent loss or leftover partial files (FILEDO-1480).
func TestDataPatchCLI_ConcurrentPreservesAllKeys(t *testing.T) {
	for _, noUndo := range []bool{false, true} {
		name := "recycle-undo"
		if noUndo {
			name = "no-undo"
		}
		t.Run(name, func(t *testing.T) {
			t.Setenv(statedir.EnvOverride, t.TempDir())
			newFakeRecycleBackend(t)

			dir := t.TempDir()
			target := filepath.Join(dir, "shared.json")

			const writers = 12
			initial := make(map[string]int, writers)
			for i := range writers {
				initial[fmt.Sprintf("k%02d", i)] = 0
			}
			rawSeed, err := json.MarshalIndent(initial, "", "  ")
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(target, append(rawSeed, '\n'), 0o644); err != nil {
				t.Fatal(err)
			}

			var wg sync.WaitGroup
			errs := make(chan error, writers)
			for i := range writers {
				wg.Add(1)
				go func(idx int) {
					defer wg.Done()
					args := []string{target, "--set", fmt.Sprintf("k%02d=%d", idx, idx+100)}
					if noUndo {
						args = append(args, "--no-undo")
					}
					opts, err := parseDataPatchArgs(args)
					if err != nil {
						errs <- fmt.Errorf("writer %d parse: %w", idx, err)
						return
					}
					if err := runDataPatch(opts); err != nil {
						errs <- fmt.Errorf("writer %d run: %w", idx, err)
					}
				}(i)
			}
			wg.Wait()
			close(errs)

			for err := range errs {
				t.Errorf("concurrent data patch failed: %v", err)
			}

			gotBytes, err := os.ReadFile(target)
			if err != nil {
				t.Fatal(err)
			}
			var got map[string]int
			if err := json.Unmarshal(gotBytes, &got); err != nil {
				t.Fatalf("result is not valid JSON: %v\n%s", err, gotBytes)
			}
			for i := range writers {
				key := fmt.Sprintf("k%02d", i)
				if got[key] != i+100 {
					t.Fatalf("key %s = %d, want %d (full JSON: %s)", key, got[key], i+100, gotBytes)
				}
			}
			noPartialOf(t, target)
		})
	}
}

// External modification during data patch preparation (same size, 1 ms newer)
// is refused with exit 12 source-changed without overwriting the external edit.
func TestDataPatchCLI_ExternalModificationRefusedSourceChanged(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	newFakeRecycleBackend(t)

	dir := t.TempDir()
	target := filepath.Join(dir, "ext.json")
	if err := os.WriteFile(target, []byte("{\"v\":1111}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	origHook := dataPatchBeforeCommitCheck
	t.Cleanup(func() { dataPatchBeforeCommitCheck = origHook })

	externalBytes := []byte("{\"v\":9999}\n")
	dataPatchBeforeCommitCheck = func(p string) {
		info, err := os.Lstat(p)
		if err != nil {
			t.Errorf("stat before external write: %v", err)
			return
		}
		if err := os.WriteFile(p, externalBytes, 0o644); err != nil {
			t.Errorf("external write: %v", err)
			return
		}
		bumped := info.ModTime().Add(time.Millisecond)
		if err := os.Chtimes(p, bumped, bumped); err != nil {
			t.Errorf("chtimes: %v", err)
		}
	}

	ans, raw, code := runJSONDispatch(t, "data", "patch", target, "--set", "v=2222", "--json")
	if code != 12 || ans.Reason != reasonSourceChanged {
		t.Fatalf("expected exit 12 %s, got code=%d reason=%q raw=%s", reasonSourceChanged, code, ans.Reason, raw)
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, externalBytes) {
		t.Fatalf("external bytes overwritten: got %q, want %q", got, externalBytes)
	}
	noPartialOf(t, target)
}
