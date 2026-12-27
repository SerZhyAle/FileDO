package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMapFromManifestParsing(t *testing.T) {
	rows, err := parseMapManifest([]byte("\xef\xbb\xbf{\"src\":\"a\",\"dst\":\"b\"}\r\n\r\n{\"src\":\"c\",\"dst\":\"d\",\"expectSha256\":\"" + strings.Repeat("A", 64) + "\"}\n"))
	if err != nil || len(rows) != 2 || rows[1].ExpectSha256 != strings.Repeat("a", 64) {
		t.Fatalf("rows %v, err %v", rows, err)
	}
	for _, bad := range []string{
		"", "a b", `{"src":"a"}`, `{"dst":"b"}`, `{"src":"a","dst":"b","mode":1}`,
		`{"src":"a","dst":"b"}{"src":"c","dst":"d"}`, `{"src":"a","dst":"b","expectSha256":"12"}`,
	} {
		if _, err := parseMapManifest([]byte(bad)); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}

func TestMapFromArgs(t *testing.T) {
	o, err := parseMapFromArgs("copy", []string{"--pairs-from=m.jsonl", "--create-parents", "--verify-sha256", "--replace", "--no-undo"})
	if err != nil || o != (mapFromOptions{manifest: "m.jsonl", createParents: true, verify: true, replace: true, permanent: true}) {
		t.Fatalf("%+v %v", o, err)
	}
	for _, bad := range [][]string{
		{"--map-from"}, {"--map-from", "m", "--map-from", "n"}, {"--map-from", "m", "extra"},
		{"--map-from", "m", "--rename"}, {"--map-from", "m", "--yes"},
	} {
		if _, err := parseMapFromArgs("copy", bad); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}

func TestMapFromPreflightNamesEveryPair(t *testing.T) {
	dir := t.TempDir()
	at := func(name string) string { return filepath.Join(dir, name) }
	for _, name := range []string{"a", "b", "taken"} {
		if err := os.WriteFile(at(name), []byte(name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	rows := []mapFromRow{
		{Src: at("a"), Dst: at("new/a")},
		{Src: at("none"), Dst: at("new/b")},
		{Src: at("b"), Dst: at("NEW/A")},
		{Src: at("a"), Dst: at("taken")},
		{Src: at("a"), Dst: at("a")},
		{Src: at("b"), Dst: at("c"), ExpectSha256: strings.Repeat("0", 64)},
		{Src: at("b"), Dst: at("new/a/under")},
		{Src: dir, Dst: at("folder-copy")},
	}
	results, problems, code := preflightMapFrom("copy", mapFromOptions{createParents: true}, rows)
	want := []string{"", "missing", "refused", "refused", "refused", "refused", "refused", "refused"}
	for i, r := range results {
		if r.Status != want[i] {
			t.Errorf("pair %d: status %q (%s), want %q", i+1, r.Status, r.Error, want[i])
		}
	}
	if problems != 7 || code != 11 {
		t.Errorf("problems %d, code %d", problems, code)
	}
	if _, err := os.Stat(at("new")); err == nil {
		t.Error("the preflight wrote a folder")
	}
}

func TestMapFromMcpLine(t *testing.T) {
	t.Chdir(t.TempDir())
	line, err := mcpTestLine(t, "move_batch", map[string]interface{}{"items": []map[string]string{{"src": "a", "dst": "b/"}}, "yes": true, "create-parents": true})
	if err != nil {
		t.Fatal(err)
	}
	if len(line) != 5 || line[0] != "move" || !strings.HasPrefix(line[1], mapFromFlag+"=") || line[4] != "--permanent" {
		t.Fatalf("line %q", line)
	}
	rows, err := readMapManifest(strings.TrimPrefix(line[1], mapFromFlag+"="))
	if err != nil || len(rows) != 1 || !filepath.IsAbs(rows[0].Src) || !strings.HasSuffix(rows[0].Dst, `\`) {
		t.Fatalf("rows %v %v", rows, err)
	}
	if _, err := mcpTestLine(t, "copy_batch", map[string]interface{}{"items": []map[string]string{{"src": "a", "dst": "b", "mode": "x"}}}); err == nil {
		t.Error("an unknown field of an item was accepted")
	}
}
