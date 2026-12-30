//go:build windows

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// compactData runs one command and returns its data, decoded and as JSON.
func compactData(t *testing.T, args ...string) (map[string]interface{}, string) {
	t.Helper()
	ans, raw, code := runJSONDispatch(t, append(args, "--json", "nohist")...)
	if code != 0 {
		t.Fatalf("%q: code %d: %s", args, code, raw)
	}
	body, err := json.Marshal(ans.Data)
	if err != nil {
		t.Fatal(err)
	}
	var d map[string]interface{}
	if err := json.Unmarshal(body, &d); err != nil {
		t.Fatal(err)
	}
	return d, string(body)
}

func dataKeys(d interface{}) string {
	var keys []string
	for k := range d.(map[string]interface{}) {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return strings.Join(keys, ",")
}

func compactFixture(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a.txt"), filepath.Join(dir, "b.txt")
	for _, p := range []string{a, b} {
		if err := os.WriteFile(p, []byte("one needle\ntwo\nthree needle other\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return a, b
}

func TestCompactAnswerReadText(t *testing.T) {
	a, b := compactFixture(t)

	full, fullBody := compactData(t, "read-text", a)
	for _, key := range []string{"encoding", "lines", "text", "sizeBytes", "selectedLines", "hasBroken"} {
		if _, ok := full[key]; !ok {
			t.Errorf("default answer lost %q: %s", key, fullBody)
		}
	}
	short, shortBody := compactData(t, "read-text", a, "--compact")
	if got := dataKeys(short); got != "path,text,version" || len(shortBody) >= len(fullBody)/2 {
		t.Errorf("whole file: keys %q, %d of %d bytes", got, len(shortBody), len(fullBody))
	}
	part, _ := compactData(t, "read-text", a, "--lines", "2-3", "--compact", "--only", "lines")
	if got := dataKeys(part); got != "endLine,lines,path,startLine,totalLines,truncated,version" {
		t.Errorf("slice: %q", got)
	}
	many, _ := compactData(t, "read-text", a, b, "--compact")
	for _, p := range many["parts"].([]interface{}) {
		if got := dataKeys(p); got != "path,text,version" {
			t.Errorf("part: %q", got)
		}
	}
}

func TestCompactAnswerSessionReadText(t *testing.T) {
	a, _ := compactFixture(t)
	ans, answered, _ := sessionReadText([]string{a, "--compact", "--only=text"}, "", func() bool { return false })
	if !answered {
		t.Skip("the temp folder is not on a local fixed drive")
	}
	body, err := json.Marshal(ans.Data)
	if err != nil {
		t.Fatal(err)
	}
	var d map[string]interface{}
	if err := json.Unmarshal(body, &d); err != nil || dataKeys(d) != "path,text,version" {
		t.Errorf("session: %s, %v", body, err)
	}
}

func TestCompactAnswerFindText(t *testing.T) {
	a, b := compactFixture(t)
	base := []string{"find-text", a, b, "--pattern", "needle"}
	run := func(more ...string) (map[string]interface{}, string) {
		return compactData(t, append(append([]string{}, base...), more...)...)
	}

	full, fullBody := run()
	if _, ok := full["matches"]; !ok {
		t.Fatalf("default answer: %s", fullBody)
	}
	short, shortBody := run("--compact")
	files := short["files"].([]interface{})
	if dataKeys(short) != "files" || len(files) != 2 || len(shortBody) >= len(fullBody)/2 {
		t.Fatalf("hits: %d of %d bytes: %s", len(shortBody), len(fullBody), shortBody)
	}
	first := files[0].(map[string]interface{})
	if hits := first["hits"].([]interface{}); dataKeys(first) != "hits,path" || len(hits) != 2 || hits[0] != "1:5: one needle" {
		t.Errorf("file: %s", shortBody)
	}

	_, fullBody = run("--context", "1")
	ctx, ctxBody := run("--context", "1", "--compact")
	block := ctx["files"].([]interface{})[0].(map[string]interface{})["blocks"].([]interface{})[0]
	if dataKeys(ctx) != "files" || dataKeys(block) != "endLine,lines,matchLines,startLine" || len(ctxBody) >= len(fullBody)/2 {
		t.Errorf("context: %d of %d bytes: %s", len(ctxBody), len(fullBody), ctxBody)
	}

	only, onlyBody := run("--files-only", "--compact")
	if list := only["files"].([]interface{}); len(list) != 2 || list[0] != a {
		t.Errorf("files only: %s", onlyBody)
	}

	_, fullBody = run("--pattern", "other")
	multi, multiBody := run("--pattern", "other", "--compact", "--max-matches", "1")
	results := multi["results"].([]interface{})
	if dataKeys(multi) != "results,truncated" || dataKeys(results[0]) != "files,pattern,truncated" || len(multiBody) >= len(fullBody)/2 {
		t.Errorf("several patterns: %d of %d bytes: %s", len(multiBody), len(fullBody), multiBody)
	}
}

func TestCompactAnswerRemoteArgs(t *testing.T) {
	for name, build := range map[string]func() (map[string]json.RawMessage, bool, error){
		"read-text": func() (map[string]json.RawMessage, bool, error) {
			return remoteBuildReadTextArgs("read-text", "Box1", []string{"a", "--compact"})
		},
		"find-text": func() (map[string]json.RawMessage, bool, error) {
			return remoteBuildFindTextArgs("find-text", "Box1", []string{"a", "--pattern", "x", "--compact"})
		},
	} {
		out, _, err := build()
		if err != nil || string(out["compact"]) != "true" {
			t.Errorf("%s: %s, %v", name, out["compact"], err)
		}
	}
	o, err := parseADBReadTextArgs(map[string]json.RawMessage{"files": json.RawMessage(`["/sdcard/a.txt"]`), "compact": json.RawMessage(`true`)})
	if err != nil || !o.compact {
		t.Errorf("adb: %+v, %v", o, err)
	}
}
