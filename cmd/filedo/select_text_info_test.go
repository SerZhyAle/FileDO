//go:build windows

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filedo/statedir"
)

func TestSelectTextInfoArgsParse(t *testing.T) {
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)

	for _, alias := range []string{"text-info", "textinfo", "tinfo"} {
		o, err := parseSelectArgs([]string{
			`D:\Docs`, "--name", "*.txt", "--then", alias, "--only-mixed", "--only-issues", "--include-binary", "--skip-online-only", "--encoding", "utf-8", "--limit", "5",
		}, now)
		if err != nil {
			t.Fatalf("alias %q failed: %v", alias, err)
		}
		if o.action != "text-info" || o.textInfoOpts == nil {
			t.Fatalf("alias %q: got action=%q textInfoOpts=%v", alias, o.action, o.textInfoOpts)
		}
		if !o.textInfoOpts.onlyMixed || !o.textInfoOpts.onlyIssues || !o.textInfoOpts.includeBinary || !o.textInfoOpts.skipOnline || o.textInfoOpts.encoding != "utf-8" || o.textInfoOpts.limit != 5 {
			t.Fatalf("alias %q: unexpected textInfoOpts: %+v", alias, o.textInfoOpts)
		}
	}

	if got := selectRunModeOp(&selectOpts{action: "text-info"}); got != "text-info" {
		t.Fatalf("selectRunModeOp(text-info) = %q, want text-info", got)
	}
	if selectActionIsDestructive(&selectOpts{action: "text-info"}) {
		t.Fatalf("select --then text-info must not be marked destructive")
	}

	bad := [][]string{
		{`D:\Docs`, "--then", "text-info", `D:\Docs\extra.txt`},
		{`D:\Docs`, "--then", "text-info", "--name", "*.txt"},
		{`D:\Docs`, "--then", "text-info", "--depth", "1"},
		{`D:\Docs`, "--then", "text-info", "--max-depth", "2"},
		{`D:\Docs`, "--then", "text-info", "--include-git"},
		{`D:\Docs`, "--then", "text-info", "--unknown-flag"},
		{`D:\Docs`, "--then", "text-info", "--encoding", "no-such-encoding"},
	}
	for _, args := range bad {
		if _, err := parseSelectArgs(args, now); err == nil {
			t.Errorf("expected parse refusal for %v", args)
		}
	}
}

func TestSelectTextInfoHappyPathAndOptions(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	root := t.TempDir()

	writeArchiveFixtureFile(t, filepath.Join(root, "1_utf8_lf.txt"), "hello\nworld\n")
	writeArchiveFixtureFile(t, filepath.Join(root, "2_mixed.txt"), "one\r\ntwo\nthree\r\n")
	if err := os.WriteFile(filepath.Join(root, "3_bom_crlf.txt"), append([]byte{0xEF, 0xBB, 0xBF}, []byte("a\r\nb\r\n")...), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "4_bin.txt"), []byte("hdr\x00bin\x00data"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeArchiveFixtureFile(t, filepath.Join(root, "ignore.log"), "skip me\n")

	// Default folder-style behavior omits binary entries from files[] while counting them.
	ans, raw, code := runJSONDispatch(t, "select", root, "--name", "*.txt", "--sort", "name", "--then", "text-info", "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("select text-info failed: code=%d raw=%s", code, raw)
	}
	if ans.Numbers["inspectedFiles"] != float64(4) || ans.Numbers["textFiles"] != float64(3) || ans.Numbers["binaryFiles"] != float64(1) {
		t.Fatalf("unexpected counts: %v raw=%s", ans.Numbers, raw)
	}
	if ans.Numbers["mixedFiles"] != float64(1) || ans.Numbers["crlfFiles"] != float64(1) || ans.Numbers["lfFiles"] != float64(1) || ans.Numbers["bomFiles"] != float64(1) {
		t.Fatalf("unexpected eol/bom counts: %v raw=%s", ans.Numbers, raw)
	}
	files, ok := ans.Data["files"].([]interface{})
	if !ok || len(files) != 3 {
		t.Fatalf("expected 3 text files in data.files (binary omitted), got %d raw=%s", len(files), raw)
	}
	f0 := files[0].(map[string]interface{})
	f1 := files[1].(map[string]interface{})
	f2 := files[2].(map[string]interface{})
	if f0["path"] != "1_utf8_lf.txt" || f0["lineEndings"] != "lf" {
		t.Fatalf("unexpected file[0]: %+v", f0)
	}
	if f1["path"] != "2_mixed.txt" || f1["lineEndings"] != "mixed" || f1["mixed"] != true {
		t.Fatalf("unexpected file[1]: %+v", f1)
	}
	enc2 := f2["encoding"].(map[string]interface{})
	if f2["path"] != "3_bom_crlf.txt" || f2["lineEndings"] != "crlf" || enc2["bom"] != true {
		t.Fatalf("unexpected file[2]: %+v", f2)
	}
	mixedPaths := ans.Data["mixedPaths"].([]interface{})
	if len(mixedPaths) != 1 || mixedPaths[0] != "2_mixed.txt" {
		t.Fatalf("unexpected mixedPaths: %+v", mixedPaths)
	}

	// --include-binary via alias textinfo includes the binary entry and counts NULs.
	ansBin, rawBin, codeBin := runJSONDispatch(t, "select", root, "--name", "*.txt", "--sort", "name", "--then", "textinfo", "--include-binary", "--json")
	if codeBin != 0 || ansBin.Status != "done" {
		t.Fatalf("textinfo --include-binary failed: code=%d raw=%s", codeBin, rawBin)
	}
	binFiles := ansBin.Data["files"].([]interface{})
	if len(binFiles) != 4 {
		t.Fatalf("expected 4 files with --include-binary, got %d raw=%s", len(binFiles), rawBin)
	}
	bf3 := binFiles[3].(map[string]interface{})
	if bf3["path"] != "4_bin.txt" || bf3["binary"] != true || bf3["lineEndings"] != "binary" {
		t.Fatalf("unexpected binary entry: %+v", bf3)
	}
	brokenObj, ok := bf3["broken"].(map[string]interface{})
	if !ok || brokenObj["nulCount"] != float64(2) {
		t.Fatalf("expected nulCount=2 for shown binary file, got %+v", bf3)
	}

	// --only-mixed via alias tinfo returns only the mixed file.
	ansMix, rawMix, codeMix := runJSONDispatch(t, "select", root, "--name", "*.txt", "--then", "tinfo", "--only-mixed", "--json")
	if codeMix != 0 || ansMix.Status != "done" {
		t.Fatalf("tinfo --only-mixed failed: code=%d raw=%s", codeMix, rawMix)
	}
	mixFiles := ansMix.Data["files"].([]interface{})
	if len(mixFiles) != 1 || mixFiles[0].(map[string]interface{})["path"] != "2_mixed.txt" {
		t.Fatalf("expected only 2_mixed.txt, got %+v", mixFiles)
	}

	// --limit caps shown entries and sets truncated=true.
	ansLim, rawLim, codeLim := runJSONDispatch(t, "select", root, "--name", "*.txt", "--sort", "name", "--then", "text-info", "--limit", "1", "--json")
	if codeLim != 0 || ansLim.Status != "done" {
		t.Fatalf("--limit failed: code=%d raw=%s", codeLim, rawLim)
	}
	limFiles := ansLim.Data["files"].([]interface{})
	if len(limFiles) != 1 || ansLim.Data["truncated"] != true || ansLim.Data["totalListed"] != float64(3) {
		t.Fatalf("unexpected --limit result: files=%d data=%+v", len(limFiles), ansLim.Data)
	}
}

func TestSelectTextInfoDryRunDetailFileAndAtomicRefusal(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	root := t.TempDir()
	writeArchiveFixtureFile(t, filepath.Join(root, "a.txt"), "hello\n")
	if err := os.WriteFile(filepath.Join(root, "b.bin"), []byte("x\x00y"), 0o644); err != nil {
		t.Fatal(err)
	}

	detailPath := filepath.Join(root, "tinfo-detail.json")
	ansDry, rawDry, codeDry := runJSONDispatch(t, "select", root, "--sort", "name", "--dry-run", "--detail-file", detailPath, "--then", "text-info", "--json")
	if codeDry != 0 || ansDry.Status != "done" {
		t.Fatalf("dry-run failed: code=%d raw=%s", codeDry, rawDry)
	}
	if ansDry.Numbers["plannedFiles"] != float64(2) || ansDry.Numbers["inspectedFiles"] != float64(0) {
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
	if !doc.DryRun || doc.Action != "text-info" || len(doc.Items) != 2 || doc.Items[0].Status != "planned" {
		t.Fatalf("unexpected dry-run detail doc: %+v", doc)
	}

	// Overwrite refusal without --overwrite, then success with --overwrite.
	_, _, codeNoOverwrite := runJSONDispatch(t, "select", root, "--detail-file", detailPath, "--then", "text-info", "--json")
	if codeNoOverwrite != 10 {
		t.Fatalf("expected exit 10 refusing detail-file overwrite, got %d", codeNoOverwrite)
	}
	ansDet, rawDet, codeDet := runJSONDispatch(t, "select", root, "--sort", "name", "--detail-file", detailPath, "--overwrite", "--then", "text-info", "--json")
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
	if doc.DryRun || doc.Action != "text-info" || len(doc.Items) != 2 || doc.Items[0].Status != "inspected" || doc.Items[1].Status != "binary" {
		t.Fatalf("unexpected inspected detail doc: %+v", doc)
	}

	// --atomic refusal matching select --then hash and read-text.
	ansAt, rawAt, codeAt := runJSONDispatch(t, "select", root, "--name", "*.txt", "--atomic", "--then", "text-info", "--json")
	if codeAt != 10 || ansAt.Status != "refused" {
		t.Fatalf("expected exit 10 refusing --atomic on select text-info, got code=%d raw=%s", codeAt, rawAt)
	}
	if err := preflightAtomicStepArgs("step 1", []string{"select", root, "--name", "*.txt", "--then", "text-info"}); err == nil {
		t.Fatalf("expected preflightAtomicStepArgs to reject select --then text-info")
	}
	if got := chainStepUndoGap([]string{"select", root, "--name", "*.txt", "--then", "text-info"}); got != "" {
		t.Fatalf("chainStepUndoGap(select text-info) = %q, want empty", got)
	}
	validChainArgs := []string{"select", root, "--name", "*.txt", "--then", "text-info"}
	if err := preflightOneChainStep(1, validChainArgs, validChainArgs, make([]bool, len(validChainArgs))); err != nil {
		t.Fatalf("preflightOneChainStep valid select text-info failed: %v", err)
	}
}

func TestSelectTextInfoPartialFailuresUnreadableAndStrict(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	root := t.TempDir()

	writeArchiveFixtureFile(t, filepath.Join(root, "1_good.txt"), "readable ok\n")
	badFile := filepath.Join(root, "2_denied.txt")
	writeArchiveFixtureFile(t, badFile, "denied\n")
	writeArchiveFixtureFile(t, filepath.Join(root, "3_last.txt"), "still ok\n")

	origOpen := inspectOpen
	inspectOpen = func(path string) (*os.File, error) {
		if strings.EqualFold(filepath.Clean(path), filepath.Clean(badFile)) {
			return nil, os.ErrPermission
		}
		return origOpen(path)
	}
	defer func() { inspectOpen = origOpen }()

	detailPath := filepath.Join(root, "partial-detail.json")
	ans, raw, code := runJSONDispatch(t, "select", root, "--sort", "name", "--detail-file", detailPath, "--then", "text-info", "--json")
	if code == 0 {
		t.Fatalf("expected non-zero exit on partial failure: raw=%s", raw)
	}
	if ans.Numbers["inspectedFiles"] != float64(2) || ans.Numbers["failedFiles"] != float64(1) {
		t.Fatalf("unexpected partial failure numbers: %v raw=%s", ans.Numbers, raw)
	}
	if ans.Data["incomplete"] != true {
		t.Fatalf("expected incomplete=true on partial failure: %+v", ans.Data)
	}
	files := ans.Data["files"].([]interface{})
	if len(files) != 2 || files[0].(map[string]interface{})["path"] != "1_good.txt" || files[1].(map[string]interface{})["path"] != "3_last.txt" {
		t.Fatalf("expected both readable files returned, got %+v", files)
	}
	rawDoc, err := os.ReadFile(detailPath)
	if err != nil {
		t.Fatal(err)
	}
	var doc selectDetailDocument
	if err := json.Unmarshal(rawDoc, &doc); err != nil {
		t.Fatal(err)
	}
	if !doc.Incomplete || len(doc.Items) != 3 || doc.Items[0].Status != "inspected" || doc.Items[1].Status != "failed" || doc.Items[2].Status != "inspected" {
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
	ansStrict, rawStrict, codeStrict := runJSONDispatch(t, "select", lockedRoot, "--name", "*.txt", "--strict", "--detail-file", strictDetail, "--then", "text-info", "--json")
	if codeStrict == 0 {
		t.Fatalf("expected non-zero exit under --strict: raw=%s", rawStrict)
	}
	if ansStrict.Numbers["unreadableEntries"] != float64(1) {
		t.Fatalf("expected unreadableEntries=1, got %v", ansStrict.Numbers["unreadableEntries"])
	}
	if _, hasFiles := ansStrict.Data["files"]; hasFiles {
		t.Fatalf("--strict must abort before inspecting matched files: raw=%s", rawStrict)
	}

	ansNonStrict, rawNonStrict, codeNonStrict := runJSONDispatch(t, "select", lockedRoot, "--name", "*.txt", "--then", "text-info", "--json")
	if codeNonStrict == 0 {
		t.Fatalf("expected non-zero exit when unreadable entry present: raw=%s", rawNonStrict)
	}
	if ansNonStrict.Numbers["unreadableEntries"] != float64(1) || ansNonStrict.Numbers["inspectedFiles"] != float64(1) {
		t.Fatalf("expected unreadableEntries=1 and inspectedFiles=1, got %v raw=%s", ansNonStrict.Numbers, rawNonStrict)
	}
}
