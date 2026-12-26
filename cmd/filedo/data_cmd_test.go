//go:build windows

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"filedo/statedir"
	"filedo/structdata"
)

func TestDataCLI_GetNestedAndMissingKeys(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	dir := t.TempDir()

	// JSON nested get + array index + typed return value.
	jsonPath := filepath.Join(dir, "cfg.json")
	if err := os.WriteFile(jsonPath, []byte(`{"app":{"name":"FileDO","ports":[8080,8443]},"enabled":true}`), 0o644); err != nil {
		t.Fatal(err)
	}
	ans, raw, code := runJSONDispatch(t, "data", "get", jsonPath, "app.ports[1]", "--json")
	if code != 0 || ans.Status != "done" || ans.Data["value"] != float64(8443) || ans.Data["kind"] != "number" {
		t.Fatalf("json get failed: code=%d raw=%s", code, raw)
	}

	// Missing JSON key lists exact sibling names.
	ans, raw, code = runJSONDispatch(t, "data", "get", jsonPath, "app.missing", "--json")
	if code != 10 || !strings.Contains(ans.Message, "name") || !strings.Contains(ans.Message, "ports") {
		t.Fatalf("missing json key should exit 10 with siblings: code=%d raw=%s", code, raw)
	}
	avail, ok := ans.Data["available"].([]any)
	if !ok || len(avail) != 2 {
		t.Fatalf("expected available siblings in JSON data, got %#v (raw=%s)", ans.Data["available"], raw)
	}

	// XML nested get: attribute, element text, missing key siblings.
	xmlPath := filepath.Join(dir, "cfg.xml")
	if err := os.WriteFile(xmlPath, []byte(`<?xml version="1.0" encoding="utf-8"?><root><item id="a1"><title>Alpha</title><count>7</count></item></root>`), 0o644); err != nil {
		t.Fatal(err)
	}
	ans, raw, code = runJSONDispatch(t, "data", "get", xmlPath, "root.item[0].@id", "--json")
	if code != 0 || ans.Data["value"] != "a1" || ans.Data["kind"] != "attr" {
		t.Fatalf("xml attr get failed: code=%d raw=%s", code, raw)
	}
	ans, raw, code = runJSONDispatch(t, "data", "get", xmlPath, "root.item[0].title.#text", "--json")
	if code != 0 || ans.Data["value"] != "Alpha" || ans.Data["kind"] != "text" {
		t.Fatalf("xml text get failed: code=%d raw=%s", code, raw)
	}
	ans, raw, code = runJSONDispatch(t, "data", "get", xmlPath, "root.item[0].nope", "--json")
	if code != 10 || !strings.Contains(ans.Message, "title") || !strings.Contains(ans.Message, "@id") {
		t.Fatalf("missing xml key should list siblings: code=%d raw=%s", code, raw)
	}

	// INI section.key get + whole section + missing key siblings.
	iniPath := filepath.Join(dir, "cfg.ini")
	if err := os.WriteFile(iniPath, []byte("[server]\nhost = 127.0.0.1\nport = 9000\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ans, raw, code = runJSONDispatch(t, "data", "get", iniPath, "server.port", "--json")
	if code != 0 || ans.Data["value"] != "9000" || ans.Data["section"] != "server" || ans.Data["key"] != "port" {
		t.Fatalf("ini get failed: code=%d raw=%s", code, raw)
	}
	ans, raw, code = runJSONDispatch(t, "data", "get", iniPath, "server.missing", "--json")
	if code != 10 || !strings.Contains(ans.Message, "host") || !strings.Contains(ans.Message, "port") {
		t.Fatalf("missing ini key should list siblings: code=%d raw=%s", code, raw)
	}

	// JSONL get is cleanly refused with exit 10 guiding to data query.
	jsonlPath := filepath.Join(dir, "events.jsonl")
	if err := os.WriteFile(jsonlPath, []byte("{\"id\":1}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ans, raw, code = runJSONDispatch(t, "data", "get", jsonlPath, "id", "--json")
	if code != 10 || !strings.Contains(ans.Message, "data query") {
		t.Fatalf("jsonl get should refuse cleanly: code=%d raw=%s", code, raw)
	}
}

func TestDataCLI_QueryFilterColumnsSortLimitAndCount(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	dir := t.TempDir()

	// Build 130 rows so default limit 100 truncates cleanly while reporting full totalMatched.
	var sb strings.Builder
	sb.WriteByte('[')
	for i := 1; i <= 130; i++ {
		if i > 1 {
			sb.WriteByte(',')
		}
		env := "prod"
		if i%2 == 0 {
			env = "dev"
		}
		fmt.Fprintf(&sb, `{"id":%d,"env":"%s","name":"svc-%03d","latency":%d}`, i, env, i, 200-i)
	}
	sb.WriteByte(']')
	jsonPath := filepath.Join(dir, "rows.json")
	if err := os.WriteFile(jsonPath, []byte(sb.String()), 0o644); err != nil {
		t.Fatal(err)
	}

	// Default limit 100 on 130 rows.
	ans, raw, code := runJSONDispatch(t, "data", "query", jsonPath, "--json")
	if code != 0 || ans.Numbers["totalMatched"] != float64(130) || ans.Numbers["returned"] != float64(100) || ans.Data["truncated"] != true {
		t.Fatalf("default limit(100) failed: code=%d raw=%s", code, raw)
	}

	// Filter + columns + sort desc + limit.
	ans, raw, code = runJSONDispatch(t, "data", "query", jsonPath,
		"--where", "env = prod",
		"--where", "id >= 100",
		"--columns", "id,name",
		"--sort", "id:desc",
		"--limit", "3",
		"--json")
	if code != 0 || ans.Numbers["totalMatched"] != float64(15) || ans.Numbers["returned"] != float64(3) || ans.Data["truncated"] != true {
		t.Fatalf("filtered query failed: code=%d raw=%s", code, raw)
	}
	rows, ok := ans.Data["rows"].([]any)
	if !ok || len(rows) != 3 {
		t.Fatalf("expected 3 rows, got %#v", ans.Data["rows"])
	}
	first := rows[0].(map[string]any)
	if first["id"] != float64(129) || first["name"] != "svc-129" || len(first) != 2 {
		t.Fatalf("unexpected projected/sorted first row: %#v", first)
	}

	// Count-only mode.
	ans, raw, code = runJSONDispatch(t, "data", "query", jsonPath, "--where", "env = dev", "--count", "--json")
	if code != 0 || ans.Data["count"] != float64(65) || ans.Numbers["totalMatched"] != float64(65) || ans.Data["truncated"] != false {
		t.Fatalf("count query failed: code=%d raw=%s", code, raw)
	}
	if _, hasRows := ans.Data["rows"]; hasRows {
		t.Fatalf("--count should omit rows, got %#v", ans.Data["rows"])
	}

	// A field no row has is named together with the fields that exist.
	ans, raw, code = runJSONDispatch(t, "data", "query", jsonPath, "--where", "envv = dev", "--json")
	if code != 0 || ans.Numbers["totalMatched"] != float64(0) ||
		!strings.Contains(raw, `"missingFields":[{"available":["id","env","name","latency"],"field":"envv","segment":"envv"}]`) {
		t.Fatalf("missing field not named: code=%d raw=%s", code, raw)
	}

	// --all returns every match untruncated.
	ans, raw, code = runJSONDispatch(t, "data", "query", jsonPath, "--all", "--json")
	if code != 0 || ans.Numbers["returned"] != float64(130) || ans.Data["truncated"] != false {
		t.Fatalf("--all failed: code=%d raw=%s", code, raw)
	}
}

func TestDataCLI_DamagedJSONLValidationAndContinuation(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	dir := t.TempDir()

	jsonlPath := filepath.Join(dir, "journal.jsonl")
	content := strings.Join([]string{
		`{"id":1,"lvl":"info"}`,
		`{not-json`,
		`{"id":2,"lvl":"warn"}`,
		`{"id":3,"lvl":"info"}`,
		`[unclosed`,
		`{"id":4,"lvl":"warn"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(jsonlPath, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	// validate reports defect (exit 1) with exact damaged line numbers.
	ans, raw, code := runJSONDispatch(t, "data", "validate", jsonlPath, "--json")
	if code != 1 || ans.Verdict != "Failed" || ans.Data["valid"] != false {
		t.Fatalf("validate damaged jsonl should exit 1 Failed: code=%d raw=%s", code, raw)
	}
	if ans.Numbers["validLines"] != float64(4) || ans.Numbers["damagedCount"] != float64(2) {
		t.Fatalf("unexpected counts: %#v (raw=%s)", ans.Numbers, raw)
	}
	dl, ok := ans.Data["damagedLines"].([]any)
	if !ok || len(dl) != 2 || dl[0] != float64(2) || dl[1] != float64(5) {
		t.Fatalf("damagedLines = %#v, want [2 5]", ans.Data["damagedLines"])
	}

	// query continues past damaged lines, exits 0, and reports damagedCount + damagedLines.
	ans, raw, code = runJSONDispatch(t, "data", "query", jsonlPath, "--where", "lvl = warn", "--json")
	if code != 0 || ans.Numbers["totalMatched"] != float64(2) || ans.Numbers["damagedCount"] != float64(2) {
		t.Fatalf("query damaged jsonl should continue and exit 0: code=%d raw=%s", code, raw)
	}
	dl, ok = ans.Data["damagedLines"].([]any)
	if !ok || len(dl) != 2 || dl[0] != float64(2) || dl[1] != float64(5) {
		t.Fatalf("query damagedLines = %#v, want [2 5]", ans.Data["damagedLines"])
	}
}

func TestDataCLI_ConcurrentAppendAndFilteredTail(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	dir := t.TempDir()

	jsonlPath := filepath.Join(dir, "concurrent.jsonl")

	// Sequential CLI appends using --record, --stdin, and --record-file.
	ans, raw, code := runJSONDispatch(t, "data", "append", jsonlPath, "--record", `{"seq":0,"kind":"cli","src":"record"}`, "--json")
	if code != 0 || ans.Status != "done" || ans.Numbers["appended"] != float64(1) {
		t.Fatalf("append --record failed: code=%d raw=%s", code, raw)
	}
	savedStdin := dataAppendStdin
	dataAppendStdin = bytes.NewBufferString(`{"seq":1,"kind":"cli","src":"stdin"}`)
	ans, raw, code = runJSONDispatch(t, "data", "append", jsonlPath, "--stdin", "--json")
	dataAppendStdin = savedStdin
	if code != 0 || ans.Data["source"] != "stdin" {
		t.Fatalf("append --stdin failed: code=%d raw=%s", code, raw)
	}
	recFile := filepath.Join(dir, "one.json")
	if err := os.WriteFile(recFile, []byte(`{"seq":2,"kind":"cli","src":"file"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	ans, raw, code = runJSONDispatch(t, "data", "append", jsonlPath, "--record-file", recFile, "--json")
	if code != 0 || ans.Data["source"] != "record-file" {
		t.Fatalf("append --record-file failed: code=%d raw=%s", code, raw)
	}

	// Multi-goroutine concurrent appends via structdata.AppendJSONL under exclusive locks.
	const writers = 8
	const perWriter = 10
	var wg sync.WaitGroup
	errs := make(chan error, writers*perWriter)
	for w := 0; w < writers; w++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < perWriter; j++ {
				rec := fmt.Sprintf(`{"seq":%d,"kind":"worker","w":%d,"j":%d}`, 100+id*perWriter+j, id, j)
				if err := structdata.AppendJSONL(t.Context(), jsonlPath, structdata.AppendOptions{}, []byte(rec)); err != nil {
					errs <- err
				}
			}
		}(w)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent append error: %v", err)
	}

	// Validate zero torn/merged lines and exact total count.
	ans, raw, code = runJSONDispatch(t, "data", "validate", jsonlPath, "--json")
	wantLines := float64(3 + writers*perWriter)
	if code != 0 || ans.Verdict != "Passed" || ans.Numbers["validLines"] != wantLines || ans.Numbers["damagedCount"] != float64(0) {
		t.Fatalf("validate after concurrent append failed: code=%d want=%v raw=%s", code, wantLines, raw)
	}

	// Filtered --tail read-back returns exactly the last 5 matching rows.
	ans, raw, code = runJSONDispatch(t, "data", "query", jsonlPath, "--where", "kind = worker", "--tail", "5", "--json")
	if code != 0 || ans.Numbers["totalMatched"] != float64(writers*perWriter) || ans.Numbers["returned"] != float64(5) || ans.Data["truncated"] != true {
		t.Fatalf("filtered tail query failed: code=%d raw=%s", code, raw)
	}
	rows := ans.Data["rows"].([]any)
	if len(rows) != 5 {
		t.Fatalf("expected 5 tail rows, got %d", len(rows))
	}
	for _, r := range rows {
		var m map[string]any
		b, _ := json.Marshal(r)
		if err := json.Unmarshal(b, &m); err != nil || m["kind"] != "worker" {
			t.Fatalf("unexpected tail row: %#v (err=%v)", r, err)
		}
	}
}

func TestDataCLI_AppendBatchLines(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	dir := t.TempDir()
	path := filepath.Join(dir, "batch.jsonl")

	savedStdin := dataAppendStdin
	defer func() { dataAppendStdin = savedStdin }()
	appendBatch := func(input string) (answerJSON string, appended any, code int) {
		dataAppendStdin = strings.NewReader(input)
		ans, raw, code := runJSONDispatch(t, "data", "append", path, "--stdin", "--lines", "--json")
		return raw, ans.Numbers["appended"], code
	}

	// A bad line refuses the whole batch and does not create the file.
	for _, bad := range []string{"{\"a\":1}\n{bad\n", "{\"a\":1}\n\n{\"a\":2}\n", "", "\r\n"} {
		raw, _, code := appendBatch(bad)
		if code != 10 {
			t.Fatalf("batch %q: expected exit 10, got code=%d raw=%s", bad, code, raw)
		}
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("batch %q: the refused batch created the file (err=%v)", bad, err)
		}
	}
	if raw, _, _ := appendBatch("{\"a\":1}\n{bad\n"); !strings.Contains(raw, "line 2:") {
		t.Fatalf("the refusal does not name the bad line: %s", raw)
	}

	// Byte order mark, CRLF and trailing blank lines are what a shell adds.
	raw, appended, code := appendBatch("\uFEFF{\"a\": 1}\r\n{\"a\": 2}\r\n\r\n")
	if code != 0 || appended != float64(2) {
		t.Fatalf("append --lines failed: code=%d raw=%s", code, raw)
	}
	recFile := filepath.Join(dir, "two.jsonl.in")
	if err := os.WriteFile(recFile, []byte("{\"a\":3}\n{\"a\":4}"), 0o644); err != nil {
		t.Fatal(err)
	}
	ans, rawFile, code := runJSONDispatch(t, "data", "append", path, "--record-file", recFile, "--lines", "--json")
	if code != 0 || ans.Numbers["appended"] != float64(2) || ans.Numbers["bytesWritten"] != float64(14) {
		t.Fatalf("append --record-file --lines failed: code=%d raw=%s", code, rawFile)
	}

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if want := "{\"a\":1}\n{\"a\":2}\n{\"a\":3}\n{\"a\":4}\n"; string(got) != want {
		t.Fatalf("file = %q, want %q", got, want)
	}

	// --lines has no meaning for the inline record.
	_, rawRec, code := runJSONDispatch(t, "data", "append", path, "--record", `{"a":5}`, "--lines", "--json")
	if code != 10 {
		t.Fatalf("--record --lines: expected exit 10, got code=%d raw=%s", code, rawRec)
	}
}

func TestDataCLI_MalformedAndRefusalsAndAliases(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	dir := t.TempDir()

	for _, alias := range list_of_flags_for_data {
		if !contains(list_of_flags_for_all, alias) {
			t.Errorf("alias %q missing from list_of_flags_for_all", alias)
		}
	}

	badJSON := filepath.Join(dir, "bad.json")
	badXML := filepath.Join(dir, "bad.xml")
	badINI := filepath.Join(dir, "bad.ini")
	emptyFile := filepath.Join(dir, "empty.json")
	binFile := filepath.Join(dir, "bin.json")
	_ = os.WriteFile(badJSON, []byte(`{"a":1,`), 0o644)
	_ = os.WriteFile(badXML, []byte(`<root><open></root>`), 0o644)
	_ = os.WriteFile(badINI, []byte("[unclosed\nk=v\n"), 0o644)
	_ = os.WriteFile(emptyFile, nil, 0o644)
	_ = os.WriteFile(binFile, []byte{0x7b, 0x00, 0x7d}, 0o644)

	// validate reports syntax defects as exit 1 Failed.
	for _, p := range []string{badJSON, badXML, badINI} {
		ans, raw, code := runJSONDispatch(t, "data", "validate", p, "--json")
		if code != 1 || ans.Verdict != "Failed" || ans.Data["valid"] != false {
			t.Fatalf("validate malformed %s should exit 1: code=%d raw=%s", p, code, raw)
		}
	}

	// get/query refuse malformed files cleanly with exit 10.
	for _, args := range [][]string{
		{"data", "get", badJSON, "a", "--json"},
		{"data", "query", badJSON, "--json"},
		{"data", "get", badXML, "root", "--json"},
		{"data", "query", badINI, "--json"},
		{"data", "validate", emptyFile, "--json"},
		{"data", "validate", binFile, "--json"},
		{"data", "validate", `\\.\PhysicalDrive0`, "--json"},
		{"data", "append", badJSON, "--record", `{"x":1}`, "--json"},
		{"data", "append", filepath.Join(dir, "a.jsonl"), "--record", "{bad", "--json"},
		{"data", "append", filepath.Join(dir, "a.jsonl"), "--record", "", "--json"},
		{"data", "append", filepath.Join(dir, "a.jsonl"), "--record", "{\"a\":1}\n{\"b\":2}", "--json"},
		{"data", "validate", badJSON, "--dry-run", "--json"},
		{"data", "validate", badJSON, "--plan-out", filepath.Join(dir, "p.json"), "--json"},
		{"data", "validate", badJSON, "--atomic", "--json"},
		{"data", "validate", badJSON, "--turbo", "--json"},
		{"data", "validate", badJSON, "--max-files", "1", "--json"},
		{"data", "--json"},
		{"data", "bogus", badJSON, "--json"},
		{"data", "query", badJSON, "--limit", "10", "--all", "--json"},
		{"data", "query", badJSON, "--tail", "5", "--limit", "5", "--json"},
	} {
		_, raw, code := runJSONDispatch(t, args...)
		if code != 10 {
			t.Fatalf("%v: expected exit 10, got code=%d raw=%s", args, code, raw)
		}
	}

	// Missing file returns exit 11.
	_, raw, code := runJSONDispatch(t, "data", "validate", filepath.Join(dir, "missing.json"), "--json")
	if code != 11 {
		t.Fatalf("missing file: expected exit 11, got code=%d raw=%s", code, raw)
	}
}

func TestDataCLI_CSV(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	dir := t.TempDir()
	path := filepath.Join(dir, "items.csv")
	if err := os.WriteFile(path, []byte("\uFEFFname;qty\r\nbolt;1\r\n\"nut; M4\";5\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ans, raw, code := runJSONDispatch(t, "data", "validate", path, "--json")
	if code != 0 || ans.Data["valid"] != true || ans.Data["delimiter"] != ";" || ans.Data["header"] != true {
		t.Fatalf("csv validate: code=%d raw=%s", code, raw)
	}
	ans, raw, code = runJSONDispatch(t, "data", "get", path, "[0].name", "--json")
	if code != 0 || ans.Data["value"] != "bolt" {
		t.Fatalf("csv get: code=%d raw=%s", code, raw)
	}
	ans, raw, code = runJSONDispatch(t, "data", "query", path, "--where", "qty > 1", "--json")
	if code != 0 || ans.Numbers["totalMatched"] != float64(1) {
		t.Fatalf("csv query: code=%d raw=%s", code, raw)
	}
	_, raw, code = runJSONDispatch(t, "data", "query", path, "--path", "a", "--json")
	if code != 10 {
		t.Fatalf("csv --path: code=%d raw=%s", code, raw)
	}
	_, raw, code = runJSONDispatch(t, "data", "patch", path, "--set", "[0].qty=2", "--delimiter", ";", "--no-undo", "--json")
	if code != 0 {
		t.Fatalf("csv patch: code=%d raw=%s", code, raw)
	}
	want := "\uFEFFname;qty\r\nbolt;2\r\n\"nut; M4\";5\r\n"
	if got, err := os.ReadFile(path); err != nil || string(got) != want {
		t.Fatalf("csv patch wrote %q, %v", got, err)
	}

	ragged := filepath.Join(dir, "ragged.csv")
	if err := os.WriteFile(ragged, []byte("a,b\n1,2\n3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ans, raw, code = runJSONDispatch(t, "data", "validate", ragged, "--json")
	if code != 1 || ans.Data["valid"] != false || ans.Data["line"] != float64(3) {
		t.Fatalf("ragged validate: code=%d raw=%s", code, raw)
	}

	ini := filepath.Join(dir, "a.ini")
	if err := os.WriteFile(ini, []byte("a=1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, raw, code = runJSONDispatch(t, "data", "validate", ini, "--no-header", "--json")
	if code != 10 {
		t.Fatalf("--no-header on ini: code=%d raw=%s", code, raw)
	}
}
