//go:build windows

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// FILEDO-1734: list --queries-from <manifest.json|-> runs several listings with
// their own roots and filters in one call, refuses malformed manifests before
// any listing, and names failed queries while the rest still answer.
func TestListQueriesFromFileAndStdin(t *testing.T) {
	root := t.TempDir()
	write := func(rel, body string) string {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		return full
	}
	write("a/one.go", "12")
	write("a/skip/two.go", "123")
	write("a/three.txt", "1234")
	write("b/x.log", "12345")
	single := write("b/y.txt", "123456")

	dirA := filepath.Join(root, "a")
	dirB := filepath.Join(root, "b")
	manifestObj := map[string]interface{}{
		"queries": []map[string]interface{}{
			{"id": "go-files", "path": dirA, "name": "*.go", "excludePath": []string{"skip"}},
			{"id": "b-summary", "path": dirB, "summaryOnly": true},
			{"id": "multi", "paths": []string{dirA, dirB}, "minSize": 4, "sort": "size"},
			{"id": "one-file", "path": single, "hash": "crc32"},
			{"id": "fp", "path": dirA, "summaryOnly": true, "fingerprint": true},
		},
	}
	manifestBytes, err := json.Marshal(manifestObj)
	if err != nil {
		t.Fatal(err)
	}
	manifestFile := filepath.Join(t.TempDir(), "queries.json")
	if err := os.WriteFile(manifestFile, append([]byte{0xEF, 0xBB, 0xBF}, manifestBytes...), 0o644); err != nil {
		t.Fatal(err)
	}

	assertOK := func(label string, ans machineAnswer, raw string, code int) {
		t.Helper()
		if code != 0 {
			t.Fatalf("%s: exit %d\n%s", label, code, raw)
		}
		if ans.Numbers["queries"] != float64(5) || ans.Numbers["queriesOk"] != float64(5) || ans.Numbers["queriesFailed"] != float64(0) {
			t.Fatalf("%s: unexpected query counts: %v\n%s", label, ans.Numbers, raw)
		}
		if ans.Data["incomplete"] != false {
			t.Fatalf("%s: incomplete=%v\n%s", label, ans.Data["incomplete"], raw)
		}
		qs, ok := ans.Data["queries"].([]interface{})
		if !ok || len(qs) != 5 {
			t.Fatalf("%s: queries len=%d\n%s", label, len(qs), raw)
		}
		q0 := qs[0].(map[string]interface{})
		if q0["id"] != "go-files" || q0["queryIndex"] != float64(1) || q0["status"] != "listed" || q0["matchedFiles"] != float64(1) || q0["exitCode"] != float64(0) {
			t.Errorf("%s: q0=%v", label, q0)
		}
		q1 := qs[1].(map[string]interface{})
		if _, hasFiles := q1["files"]; hasFiles || q1["summaryOnly"] != true || q1["matchedFiles"] != float64(2) {
			t.Errorf("%s: q1=%v", label, q1)
		}
		q2 := qs[2].(map[string]interface{})
		if roots, ok := q2["roots"].([]interface{}); !ok || len(roots) != 2 || q2["matchedFiles"] != float64(3) {
			t.Errorf("%s: q2=%v", label, q2)
		}
		q3 := qs[3].(map[string]interface{})
		if q3["algorithm"] != "crc32" || q3["matchedFiles"] != float64(1) {
			t.Errorf("%s: q3=%v", label, q3)
		}
		files3 := q3["files"].([]interface{})
		if h, _ := files3[0].(map[string]interface{})["hash"].(string); h == "" {
			t.Errorf("%s: q3 missing hash: %v", label, files3)
		}
		q4 := qs[4].(map[string]interface{})
		if fp, _ := q4["fingerprint"].(string); !strings.HasPrefix(fp, "fp1:") {
			t.Errorf("%s: q4 missing fp1 fingerprint: %v", label, q4)
		}
	}

	ansFile, rawFile, codeFile := runJSONDispatch(t, "list", "--queries-from", manifestFile, "--json")
	assertOK("file", ansFile, rawFile, codeFile)

	savedStdin := listQueriesStdin
	listQueriesStdin = bytes.NewReader(manifestBytes)
	t.Cleanup(func() { listQueriesStdin = savedStdin })
	ansStdin, rawStdin, codeStdin := runJSONDispatch(t, "ls", "--queries-from=-", "--json")
	assertOK("stdin", ansStdin, rawStdin, codeStdin)

	// CLI filter flags act as defaults, and a query may override boolean defaults.
	overrideManifest, _ := json.Marshal(map[string]interface{}{
		"queries": []map[string]interface{}{
			{"id": "defaulted", "path": dirA},
			{"id": "overridden", "path": dirB, "summaryOnly": false},
		},
	})
	listQueriesStdin = bytes.NewReader(overrideManifest)
	ansDef, rawDef, codeDef := runJSONDispatch(t, "list", "--queries-from", "-", "--summary-only", "--json")
	if codeDef != 0 {
		t.Fatalf("cli defaults: exit %d\n%s", codeDef, rawDef)
	}
	qsDef := ansDef.Data["queries"].([]interface{})
	if qsDef[0].(map[string]interface{})["summaryOnly"] != true {
		t.Errorf("expected summaryOnly default on query 0: %v", qsDef[0])
	}
	if _, hasFiles := qsDef[1].(map[string]interface{})["files"]; !hasFiles {
		t.Errorf("expected query 1 to override summaryOnly=false: %v", qsDef[1])
	}
}

func TestListQueriesFromPartialFailureAndExitCode(t *testing.T) {
	root := t.TempDir()
	goodDir := filepath.Join(root, "good")
	if err := os.MkdirAll(goodDir, 0o755); err != nil {
		t.Fatal(err)
	}
	goodFile := filepath.Join(goodDir, "ok.txt")
	if err := os.WriteFile(goodFile, []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	missingDir := filepath.Join(root, "nope")

	manifest, _ := json.Marshal(map[string]interface{}{
		"queries": []map[string]interface{}{
			{"id": "first-ok", "path": goodDir},
			{"id": "gone", "path": missingDir},
			{"id": "file-as-dir", "path": goodFile, "dirs": true},
			{"id": "last-ok", "path": goodDir, "summaryOnly": true},
		},
	})
	savedStdin := listQueriesStdin
	listQueriesStdin = bytes.NewReader(manifest)
	t.Cleanup(func() { listQueriesStdin = savedStdin })

	ans, raw, code := runJSONDispatch(t, "list", "--queries-from", "-", "--json")
	if code == 0 {
		t.Fatalf("expected non-zero exit code when queries fail\n%s", raw)
	}
	if ans.Numbers["queries"] != float64(4) || ans.Numbers["queriesOk"] != float64(2) || ans.Numbers["queriesFailed"] != float64(2) {
		t.Fatalf("unexpected counts: %v\n%s", ans.Numbers, raw)
	}
	if ans.Data["incomplete"] != true {
		t.Fatalf("expected incomplete=true\n%s", raw)
	}
	qs := ans.Data["queries"].([]interface{})
	if qs[0].(map[string]interface{})["status"] != "listed" || qs[3].(map[string]interface{})["status"] != "listed" {
		t.Fatalf("expected ok queries to still answer: %v", qs)
	}
	q1 := qs[1].(map[string]interface{})
	if q1["id"] != "gone" || q1["status"] != "missing" || q1["exitCode"] != float64(11) || q1["incomplete"] != true {
		t.Errorf("q1=%v", q1)
	}
	q2 := qs[2].(map[string]interface{})
	if q2["id"] != "file-as-dir" || q2["status"] != "refused" || q2["exitCode"] != float64(10) || q2["incomplete"] != true {
		t.Errorf("q2=%v", q2)
	}
	seenItems := map[string]bool{}
	for _, it := range ans.Items {
		seenItems[it.Path] = true
	}
	if !seenItems["gone"] || !seenItems["file-as-dir"] {
		t.Errorf("expected failed query names in items[], got %+v", ans.Items)
	}
}

func TestListQueriesFromMalformedRefusesBeforeListing(t *testing.T) {
	statCalls := 0
	savedStat := inspectStat
	inspectStat = func(name string) (os.FileInfo, error) {
		statCalls++
		return os.Stat(name)
	}
	defer func() { inspectStat = savedStat }()

	savedStdin := listQueriesStdin
	defer func() { listQueriesStdin = savedStdin }()

	dir := t.TempDir()
	badCases := map[string]string{
		"empty":         "",
		"not-json":      "nope",
		"bare-array":    `[{"path":"` + filepath.ToSlash(dir) + `"}]`,
		"empty-list":    `{"queries":[]}`,
		"unknown-top":   `{"queries":[],"extra":1}`,
		"trailing-junk": `{"queries":[{"path":"x"}]}{}`,
		"utf16":         "\xff\xfe{\x00}",
		"invalid-utf8":  "\xff{\"queries\":[]}",
		"null-query":    `{"queries":[null]}`,
		"null-field":    `{"queries":[{"path":"x","limit":null}]}`,
		"unknown-field": `{"queries":[{"path":"x","bogus":true}]}`,
		"no-path":       `{"queries":[{"id":"a"}]}`,
		"both-paths":    `{"queries":[{"path":"x","paths":["y"]}]}`,
		"empty-and-arr": `{"queries":[{"path":"","paths":["y"]}]}`,
		"empty-paths":   `{"queries":[{"paths":[]}]}`,
		"dup-id":        `{"queries":[{"id":"A","path":"x"},{"id":"a","path":"y"}]}`,
		"bad-size":      `{"queries":[{"path":"x","minSize":"abc"}]}`,
		"bad-hash":      `{"queries":[{"path":"x","hash":"bogus"}]}`,
		"hash-summary":  `{"queries":[{"path":"x","hash":true,"summaryOnly":true}]}`,
		"abs-exclude":   `{"queries":[{"path":"x","excludePath":"C:\\abs"}]}`,
		"asc-desc":      `{"queries":[{"path":"x","asc":true,"desc":true}]}`,
		"size-bounds":   `{"queries":[{"path":"x","minSize":10,"maxSize":5}]}`,
	}
	for name, body := range badCases {
		statCalls = 0
		listQueriesStdin = bytes.NewReader([]byte(body))
		_, raw, code := runJSONDispatch(t, "list", "--queries-from", "-", "--json")
		if code != 10 {
			t.Errorf("%s: exit %d, want 10\n%s", name, code, raw)
		}
		if statCalls != 0 {
			t.Errorf("%s: stat called %d times before refusal", name, statCalls)
		}
	}

	// Missing manifest file returns exit 11 before any listing.
	statCalls = 0
	_, raw, code := runJSONDispatch(t, "list", "--queries-from", filepath.Join(dir, "missing.json"), "--json")
	if code != 11 || statCalls != 0 {
		t.Errorf("missing manifest: exit %d statCalls=%d\n%s", code, statCalls, raw)
	}

	// Directory as manifest returns exit 10.
	_, raw, code = runJSONDispatch(t, "list", "--queries-from", dir, "--json")
	if code != 10 {
		t.Errorf("dir manifest: exit %d\n%s", code, raw)
	}

	// Conflicting CLI flags refuse before any listing.
	listQueriesStdin = bytes.NewReader([]byte(`{"queries":[{"path":"` + filepath.ToSlash(dir) + `"}]}`))
	for _, args := range [][]string{
		{"list", "--queries-from", "-", dir, "--json"},
		{"list", "--queries-from", "-", "--items-from", "items.txt", "--json"},
		{"list", "--queries-from", "-", "--queries-from", "-", "--json"},
		{"list", "--queries-from", "--json"},
	} {
		statCalls = 0
		_, raw, code := runJSONDispatch(t, args...)
		if code != 10 || statCalls != 0 {
			t.Errorf("%v: exit %d statCalls=%d\n%s", args, code, statCalls, raw)
		}
	}

	// Resident session route defers --queries-from to a child process.
	if _, answered, _ := sessionList([]string{"--queries-from", "queries.json"}, "", nil); answered {
		t.Error("sessionList must not handle --queries-from in-process")
	}

	// Ensure index source metadata does not collide with queryIndex.
	qMeta := map[string]interface{}{"queryIndex": 1}
	setAnsweredBy(qMeta, &indexSource{})
	if qMeta["queryIndex"] != 1 || qMeta["answeredBy"] != "index" || qMeta["index"] == nil {
		t.Errorf("setAnsweredBy clobbered queryIndex: %v", qMeta)
	}

	// Default `list` without --queries-from keeps its existing shape.
	ans, raw, code := runJSONDispatch(t, "list", dir, "--json")
	if code != 0 || ans.Data["root"] != dir || ans.Data["queries"] != nil {
		t.Errorf("default list changed: exit %d\n%s", code, raw)
	}
}
