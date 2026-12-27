//go:build windows

package main

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filedo/statedir"

	"golang.org/x/text/encoding/charmap"
)

func TestSelectReadTextArgsParse(t *testing.T) {
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)

	for _, alias := range []string{"read-text", "readtext", "rtext"} {
		o, err := parseSelectArgs([]string{
			`D:\Docs`, "--name", "*.txt", "--then", alias, "--lines", "1-5,8-10", "--only", "text", "--keep-eol", "--max-bytes", "64KB", "--encoding", "utf-8", "--include-stat",
		}, now)
		if err != nil {
			t.Fatalf("alias %q failed: %v", alias, err)
		}
		if o.action != "read-text" || o.readTextOpts == nil {
			t.Fatalf("alias %q: got action=%q readTextOpts=%v", alias, o.action, o.readTextOpts)
		}
		if !o.readTextOpts.hasLines || len(o.readTextOpts.targets) != 1 || len(o.readTextOpts.targets[0].ranges) != 2 {
			t.Fatalf("alias %q: expected 2 line ranges, got %+v", alias, o.readTextOpts.targets)
		}
		if o.readTextOpts.only != "text" || !o.readTextOpts.keepEOL || !o.readTextOpts.includeStat || o.readTextOpts.maxBytes != 64*1024 {
			t.Fatalf("alias %q: unexpected readTextOpts: %+v", alias, o.readTextOpts)
		}
	}

	if got := selectRunModeOp(&selectOpts{action: "read-text"}); got != "read-text" {
		t.Fatalf("selectRunModeOp(read-text) = %q, want read-text", got)
	}
	if selectActionIsDestructive(&selectOpts{action: "read-text"}) {
		t.Fatalf("select --then read-text must not be marked destructive")
	}

	bad := [][]string{
		{`D:\Docs`, "--then", "read-text", `D:\Docs\extra.txt`},
		{`D:\Docs`, "--then", "read-text", "--if-exists"},
		{`D:\Docs`, "--then", "read-text", "--allow-missing"},
		{`D:\Docs`, "--then", "read-text", "--lines", "1-3", "--head", "2"},
		{`D:\Docs`, "--then", "read-text", "--base64", "--encoding", "utf-8"},
		{`D:\Docs`, "--then", "read-text", "--keep-eol", "--only", "lines"},
	}
	for _, args := range bad {
		if _, err := parseSelectArgs(args, now); err == nil {
			t.Errorf("expected parse refusal for %v", args)
		}
	}
}

func TestSelectReadTextHappyPathFiltersAndOptions(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	root := t.TempDir()

	writeArchiveFixtureFile(t, filepath.Join(root, "a.txt"), "one\r\ntwo\r\nthree\r\nfour\r\n")
	writeArchiveFixtureFile(t, filepath.Join(root, "sub", "b.txt"), "alpha\nbeta\ngamma\ndelta\n")
	writeArchiveFixtureFile(t, filepath.Join(root, "ignore.log"), "skip me\n")

	// Single matched file still returns data.parts[].
	ansSingle, rawSingle, codeSingle := runJSONDispatch(t, "select", root, "--name", "a.txt", "--then", "read-text", "--lines", "2-3", "--include-stat", "--json")
	if codeSingle != 0 || ansSingle.Status != "done" {
		t.Fatalf("single select read-text failed: code=%d raw=%s", codeSingle, rawSingle)
	}
	if ansSingle.Numbers["parts"] != float64(1) || ansSingle.Numbers["partsRead"] != float64(1) || ansSingle.Numbers["partsFailed"] != float64(0) {
		t.Fatalf("unexpected single numbers: %v", ansSingle.Numbers)
	}
	partsSingle, ok := ansSingle.Data["parts"].([]interface{})
	if !ok || len(partsSingle) != 1 {
		t.Fatalf("expected 1 part in data.parts, got %s", rawSingle)
	}
	p0 := partsSingle[0].(map[string]interface{})
	if p0["text"] != "two\nthree" || p0["kind"] != "file" || p0["modTime"] == "" {
		t.Fatalf("unexpected single part: %+v", p0)
	}

	// Multiple files with --head, --only text, --keep-eol via alias readtext.
	ansMulti, rawMulti, codeMulti := runJSONDispatch(t, "select", root, "--name", "*.txt", "--sort", "name", "--then", "readtext", "--head", "2", "--only", "text", "--keep-eol", "--json")
	if codeMulti != 0 || ansMulti.Status != "done" {
		t.Fatalf("multi select read-text failed: code=%d raw=%s", codeMulti, rawMulti)
	}
	partsMulti := ansMulti.Data["parts"].([]interface{})
	if len(partsMulti) != 2 {
		t.Fatalf("expected 2 parts, got %d raw=%s", len(partsMulti), rawMulti)
	}
	mp0 := partsMulti[0].(map[string]interface{})
	mp1 := partsMulti[1].(map[string]interface{})
	if mp0["text"] != "one\r\ntwo\r\n" || mp1["text"] != "alpha\nbeta\n" {
		t.Fatalf("unexpected keep-eol texts: %q / %q", mp0["text"], mp1["text"])
	}
	if _, hasLines := mp0["lines"]; hasLines {
		t.Fatalf("--only text must omit lines: %+v", mp0)
	}

	// --tail + --encoding cp1251 via alias rtext.
	encRoot := t.TempDir()
	cp1251Bytes, err := charmap.Windows1251.NewEncoder().Bytes([]byte("Первая\nВторая\nТретья\n"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(encRoot, "ru.txt"), cp1251Bytes, 0o644); err != nil {
		t.Fatal(err)
	}
	ansTail, rawTail, codeTail := runJSONDispatch(t, "select", encRoot, "--then", "rtext", "--tail", "2", "--encoding", "windows-1251", "--json")
	if codeTail != 0 || ansTail.Status != "done" {
		t.Fatalf("rtext cp1251 failed: code=%d raw=%s", codeTail, rawTail)
	}
	tp0 := ansTail.Data["parts"].([]interface{})[0].(map[string]interface{})
	if tp0["text"] != "Вторая\nТретья" {
		t.Fatalf("unexpected tail text: %q", tp0["text"])
	}

	// --offset / --length / --base64.
	ansB64, rawB64, codeB64 := runJSONDispatch(t, "select", root, "--name", "a.txt", "--then", "read-text", "--offset", "0", "--length", "3", "--base64", "--json")
	if codeB64 != 0 || ansB64.Status != "done" {
		t.Fatalf("base64 read-text failed: code=%d raw=%s", codeB64, rawB64)
	}
	bp0 := ansB64.Data["parts"].([]interface{})[0].(map[string]interface{})
	if got := bp0["base64"]; got != base64.StdEncoding.EncodeToString([]byte("one")) {
		t.Fatalf("unexpected base64: %v", got)
	}
}

func TestSelectReadTextDryRunDetailFileAndAtomicRefusal(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	root := t.TempDir()
	writeArchiveFixtureFile(t, filepath.Join(root, "a.txt"), "hello\n")
	writeArchiveFixtureFile(t, filepath.Join(root, "b.txt"), "world\n")

	detailPath := filepath.Join(root, "read-detail.json")
	ansDry, rawDry, codeDry := runJSONDispatch(t, "select", root, "--name", "*.txt", "--dry-run", "--detail-file", detailPath, "--then", "read-text", "--json")
	if codeDry != 0 || ansDry.Status != "done" {
		t.Fatalf("dry-run failed: code=%d raw=%s", codeDry, rawDry)
	}
	if ansDry.Numbers["plannedFiles"] != float64(2) || ansDry.Numbers["partsRead"] != float64(0) {
		t.Fatalf("unexpected dry-run numbers: %v", ansDry.Numbers)
	}
	if ansDry.Data["undoFeasible"] != false || ansDry.Data["undoStorage"] != "none" {
		t.Fatalf("unexpected dry-run undo metadata: %+v", ansDry.Data)
	}
	rawDoc, err := os.ReadFile(detailPath)
	if err != nil {
		t.Fatal(err)
	}
	var doc selectDetailDocument
	if err := json.Unmarshal(rawDoc, &doc); err != nil {
		t.Fatal(err)
	}
	if !doc.DryRun || doc.Action != "read-text" || len(doc.Items) != 2 || doc.Items[0].Status != "planned" {
		t.Fatalf("unexpected dry-run detail doc: %+v", doc)
	}

	// Overwrite refusal without --overwrite, then success with --overwrite.
	_, _, codeNoOverwrite := runJSONDispatch(t, "select", root, "--name", "*.txt", "--detail-file", detailPath, "--then", "read-text", "--json")
	if codeNoOverwrite != 10 {
		t.Fatalf("expected exit 10 refusing detail-file overwrite, got %d", codeNoOverwrite)
	}
	ansDet, rawDet, codeDet := runJSONDispatch(t, "select", root, "--name", "*.txt", "--detail-file", detailPath, "--overwrite", "--then", "read-text", "--json")
	if codeDet != 0 || ansDet.Status != "done" {
		t.Fatalf("detail-file overwrite failed: code=%d raw=%s", codeDet, rawDet)
	}
	rawDoc, err = os.ReadFile(detailPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(rawDoc, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.DryRun || doc.Action != "read-text" || len(doc.Items) != 2 || doc.Items[0].Status != "read" || doc.Items[1].Status != "read" {
		t.Fatalf("unexpected read detail doc: %+v", doc)
	}

	// --atomic refusal matching select --then hash.
	ansAt, rawAt, codeAt := runJSONDispatch(t, "select", root, "--name", "*.txt", "--atomic", "--then", "read-text", "--json")
	if codeAt != 10 || ansAt.Status != "refused" {
		t.Fatalf("expected exit 10 refusing --atomic on select read-text, got code=%d raw=%s", codeAt, rawAt)
	}
	if err := preflightAtomicStepArgs("step 1", []string{"select", root, "--name", "*.txt", "--then", "read-text"}); err == nil {
		t.Fatalf("expected preflightAtomicStepArgs to reject select --then read-text")
	}
	if got := chainStepUndoGap([]string{"select", root, "--name", "*.txt", "--then", "read-text"}); got != "" {
		t.Fatalf("chainStepUndoGap(select read-text) = %q, want empty", got)
	}
	validChainArgs := []string{"select", root, "--name", "*.txt", "--then", "read-text"}
	if err := preflightOneChainStep(1, validChainArgs, validChainArgs, make([]bool, len(validChainArgs))); err != nil {
		t.Fatalf("preflightOneChainStep valid select read-text failed: %v", err)
	}
}

func TestSelectReadTextPartialFailuresAndStrict(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	root := t.TempDir()

	writeArchiveFixtureFile(t, filepath.Join(root, "1_good.txt"), "readable ok\n")
	if err := os.WriteFile(filepath.Join(root, "2_bin.txt"), []byte("bad\x00bin"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "3_badenc.txt"), []byte{'a', '\n', 0x81, 0x98, 0xB3, 0xBA, 0xB4, '\n'}, 0o644); err != nil {
		t.Fatal(err)
	}
	writeArchiveFixtureFile(t, filepath.Join(root, "4_big.txt"), strings.Repeat("x", 120))
	writeArchiveFixtureFile(t, filepath.Join(root, "5_last.txt"), "still ok\n")

	detailPath := filepath.Join(root, "partial-detail.json")
	ans, raw, code := runJSONDispatch(t, "select", root, "--sort", "name", "--detail-file", detailPath, "--then", "read-text", "--max-bytes", "64", "--json")
	if code == 0 {
		t.Fatalf("expected non-zero exit on partial failure: raw=%s", raw)
	}
	if ans.Numbers["parts"] != float64(5) || ans.Numbers["partsRead"] != float64(2) || ans.Numbers["partsFailed"] != float64(3) {
		t.Fatalf("unexpected partial failure numbers: %v raw=%s", ans.Numbers, raw)
	}
	parts := ans.Data["parts"].([]interface{})
	if len(parts) != 5 {
		t.Fatalf("expected 5 parts, got %d", len(parts))
	}
	if parts[0].(map[string]interface{})["text"] != "readable ok" {
		t.Fatalf("expected 1_good.txt readable, got %+v", parts[0])
	}
	if parts[1].(map[string]interface{})["reason"] != reasonBinaryFile {
		t.Fatalf("expected 2_bin.txt binary refusal, got %+v", parts[1])
	}
	if parts[2].(map[string]interface{})["reason"] != reasonEncodingRefused {
		t.Fatalf("expected 3_badenc.txt encoding refusal, got %+v", parts[2])
	}
	if parts[3].(map[string]interface{})["reason"] != reasonFileTooLarge {
		t.Fatalf("expected 4_big.txt file-too-large refusal, got %+v", parts[3])
	}
	if parts[4].(map[string]interface{})["text"] != "still ok" {
		t.Fatalf("expected 5_last.txt readable, got %+v", parts[4])
	}

	rawDoc, err := os.ReadFile(detailPath)
	if err != nil {
		t.Fatal(err)
	}
	var doc selectDetailDocument
	if err := json.Unmarshal(rawDoc, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Items) != 5 || doc.Items[0].Status != "read" || doc.Items[1].Status != "failed" || doc.Items[4].Status != "read" {
		t.Fatalf("unexpected partial detail items: %+v", doc.Items)
	}

	// --strict aborts on unreadable folder and non-strict reports unreadable entries.
	lockedRoot := t.TempDir()
	writeArchiveFixtureFile(t, filepath.Join(lockedRoot, "ok.txt"), "hi\n")
	lockedDir := filepath.Join(lockedRoot, "locked")
	if err := os.MkdirAll(lockedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	origReadDir := inspectReadDir
	inspectReadDir = func(name string) ([]os.DirEntry, error) {
		if strings.EqualFold(filepath.Clean(name), filepath.Clean(lockedDir)) {
			return nil, os.ErrPermission
		}
		return origReadDir(name)
	}
	defer func() { inspectReadDir = origReadDir }()

	strictDetail := filepath.Join(lockedRoot, "strict-detail.json")
	ansStrict, rawStrict, codeStrict := runJSONDispatch(t, "select", lockedRoot, "--name", "*.txt", "--strict", "--detail-file", strictDetail, "--then", "read-text", "--json")
	if codeStrict == 0 {
		t.Fatalf("expected non-zero exit under --strict: raw=%s", rawStrict)
	}
	if ansStrict.Numbers["unreadableEntries"] != float64(1) {
		t.Fatalf("expected unreadableEntries=1, got %v", ansStrict.Numbers["unreadableEntries"])
	}
	if _, hasParts := ansStrict.Data["parts"]; hasParts {
		t.Fatalf("--strict must abort before reading matched files: raw=%s", rawStrict)
	}

	ansNonStrict, rawNonStrict, codeNonStrict := runJSONDispatch(t, "select", lockedRoot, "--name", "*.txt", "--then", "read-text", "--json")
	if codeNonStrict == 0 {
		t.Fatalf("expected non-zero exit when unreadable entry present: raw=%s", rawNonStrict)
	}
	if ansNonStrict.Numbers["unreadableEntries"] != float64(1) || ansNonStrict.Numbers["partsRead"] != float64(1) {
		t.Fatalf("expected unreadableEntries=1 and partsRead=1, got %v raw=%s", ansNonStrict.Numbers, rawNonStrict)
	}
}
