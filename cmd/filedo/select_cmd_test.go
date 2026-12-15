//go:build windows

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"filedo/backupzip"
	"filedo/statedir"
)

func TestSelectVerbAliases(t *testing.T) {
	for _, w := range []string{"select", "SELECT", "Select"} {
		if got := verbOf(w); got != "select" {
			t.Errorf("verbOf(%q) = %q, want select", w, got)
		}
	}
	for _, alias := range list_of_flags_for_select {
		if !contains(list_of_flags_for_all, alias) {
			t.Errorf("alias %q missing from list_of_flags_for_all", alias)
		}
	}
	sf, sb, sd := guardrailSupport("select")
	if !sf || !sb || !sd {
		t.Fatalf("guardrailSupport(select) = (%v,%v,%v), want (true,true,true)", sf, sb, sd)
	}
	caps := runModeCapsFor("select")
	if !caps.Turbo || !caps.Background || !caps.Verified {
		t.Fatalf("runModeCapsFor(select) = %+v, want all true", caps)
	}
}

func TestSelectArgsParse(t *testing.T) {
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)

	o1, err := parseSelectArgs([]string{
		`D:\Logs`, "--name", "*.log", "--older", "30d", "--min-size", "1KB", "--max-size", "10MB",
		"--depth", "2", "--sort", "size", "--limit", "50", "--strict", "--detail-file", `D:\out\sel.json`, "--overwrite",
		"--then", "delete", "--yes",
	}, now)
	if err != nil {
		t.Fatalf("unexpected parse error: %v", err)
	}
	if o1.action != "delete" || !o1.strict || !o1.overwrite || !o1.yes || !o1.hasFilter || o1.limit != 50 || o1.maxDepth != 2 {
		t.Fatalf("unexpected parsed opts: %+v", o1)
	}

	for _, tc := range []struct {
		args       []string
		wantAction string
	}{
		{[]string{`D:\Src`, "--name", "*.txt", "--then", "move", "to", `D:\Dst`, "--flat", "--on-conflict", "rename"}, "move"},
		{[]string{`D:\Src`, "--newer", "2h", "--then", "cp", `D:\Dst`, "--replace"}, "copy"},
		{[]string{`D:\Src`, "--min-size", "10MB", "--then", "pack", "to", `E:\big.zip`, "del", "--yes"}, "archive"},
		{[]string{`D:\Src`, "--then", "checksum", "--sha256", "--write", `E:\sums.sha256`}, "hash"},
		{[]string{`D:\Src`, "--name", "*.conf", "--then", "treplace", "--old-file", "old.txt", "--new-file", "new.txt", "--expect", "all"}, "replace-text"},
	} {
		got, perr := parseSelectArgs(tc.args, now)
		if perr != nil {
			t.Fatalf("args %v failed unexpectedly: %v", tc.args, perr)
		}
		if got.action != tc.wantAction {
			t.Errorf("args %v: action=%q, want %q", tc.args, got.action, tc.wantAction)
		}
	}

	bad := [][]string{
		{`D:\Logs`},
		{`D:\Logs`, "--then"},
		{`D:\Logs`, "--then=delete"},
		{`D:\Logs`, "--then", "unknown-verb"},
		{`D:\Logs`, "--min-size", "2MB", "--max-size", "1MB", "--then", "delete"},
		{`D:\Logs`, "--name", "[", "--then", "delete"},
		{`D:\Logs`, "--older", "badage", "--then", "delete"},
		{`D:\Logs`, "extra-root", "--then", "delete"},
		{`D:\Logs`, "--then", "delete", "unexpected"},
		{`D:\Logs`, "--then", "move"},
		{`D:\Logs`, "--then", "hash", "--expect", "deadbeef"},
	}
	for _, b := range bad {
		if _, berr := parseSelectArgs(b, now); berr == nil {
			t.Errorf("expected parse refusal for %v", b)
		}
	}
}

func TestSelectDeleteFilteredAndSingleUndo(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	_ = newFakeRecycleBackend(t)

	root := t.TempDir()
	oldLog1 := filepath.Join(root, "app.log")
	oldLog2 := filepath.Join(root, "sub", "worker.log")
	freshLog := filepath.Join(root, "recent.log")
	oldTxt := filepath.Join(root, "notes.txt")

	writeArchiveFixtureFile(t, oldLog1, "old-log-1")
	writeArchiveFixtureFile(t, oldLog2, "old-log-22")
	writeArchiveFixtureFile(t, freshLog, "fresh-log")
	writeArchiveFixtureFile(t, oldTxt, "keep-txt")

	oldTime := time.Now().Add(-45 * 24 * time.Hour)
	for _, p := range []string{oldLog1, oldLog2, oldTxt} {
		if err := os.Chtimes(p, oldTime, oldTime); err != nil {
			t.Fatal(err)
		}
	}

	ans, raw, code := runJSONDispatch(t, "select", root, "--name", "*.log", "--older", "30d", "--then", "delete", "--yes", "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("select delete failed: code=%d raw=%s", code, raw)
	}
	if got, _ := ans.Numbers["scannedFiles"].(float64); got != 4 {
		t.Fatalf("scannedFiles=%v, want 4", ans.Numbers["scannedFiles"])
	}
	if got, _ := ans.Numbers["matchedFiles"].(float64); got != 2 {
		t.Fatalf("matchedFiles=%v, want 2", ans.Numbers["matchedFiles"])
	}
	if got, _ := ans.Numbers["deletedFiles"].(float64); got != 2 {
		t.Fatalf("deletedFiles=%v, want 2", ans.Numbers["deletedFiles"])
	}
	if ans.Undo == nil || !ans.Undo.Available || ans.Undo.Storage != "recycle-bin" || ans.Undo.RunID <= 0 {
		t.Fatalf("expected single recycle-bin undo run: %+v", ans.Undo)
	}
	if _, err := os.Stat(oldLog1); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expired log 1 still exists: %v", err)
	}
	if _, err := os.Stat(oldLog2); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expired log 2 still exists: %v", err)
	}
	if _, err := os.Stat(freshLog); err != nil {
		t.Fatalf("newer log must stay untouched: %v", err)
	}
	if _, err := os.Stat(oldTxt); err != nil {
		t.Fatalf("non-log file must stay untouched: %v", err)
	}

	uAns, uRaw, uCode := runJSONDispatch(t, "undo", fmt.Sprintf("%d", ans.Undo.RunID), "--json")
	if uCode != 0 || uAns.Status != "done" {
		t.Fatalf("undo failed: code=%d raw=%s", uCode, uRaw)
	}
	if b, err := os.ReadFile(oldLog1); err != nil || string(b) != "old-log-1" {
		t.Fatalf("oldLog1 not restored: %q %v", b, err)
	}
	if b, err := os.ReadFile(oldLog2); err != nil || string(b) != "old-log-22" {
		t.Fatalf("oldLog2 not restored: %q %v", b, err)
	}
}

func TestSelectArchiveFilteredVerified(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	_ = newFakeRecycleBackend(t)

	root := t.TempDir()
	srcDir := filepath.Join(root, "data")
	big1 := filepath.Join(srcDir, "big1.bin")
	big2 := filepath.Join(srcDir, "nested", "big2.bin")
	small := filepath.Join(srcDir, "tiny.txt")

	bigPayload := strings.Repeat("A", 2048)
	writeArchiveFixtureFile(t, big1, bigPayload)
	writeArchiveFixtureFile(t, big2, bigPayload)
	writeArchiveFixtureFile(t, small, "tiny")

	outZip := filepath.Join(root, "large-only.zip")
	ans, raw, code := runJSONDispatch(t, "select", srcDir, "--min-size", "1KB", "--then", "archive", "to", outZip, "del", "--yes", "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("select archive failed: code=%d raw=%s", code, raw)
	}
	if got, _ := ans.Numbers["archivedFiles"].(float64); got != 2 {
		t.Fatalf("archivedFiles=%v, want 2", ans.Numbers["archivedFiles"])
	}
	if got, _ := ans.Numbers["deletedFiles"].(float64); got != 2 {
		t.Fatalf("deletedFiles=%v, want 2", ans.Numbers["deletedFiles"])
	}
	if ans.Undo == nil || !ans.Undo.Available || ans.Undo.RunID <= 0 {
		t.Fatalf("expected single undo runId for archive del: %+v", ans.Undo)
	}
	if _, err := backupzip.VerifyArchive(outZip, backupzip.VerifyArchiveOptions{}); err != nil {
		t.Fatalf("VerifyArchive failed: %v", err)
	}
	entries := readZipEntriesMap(t, outZip)
	if len(entries) != 2 || entries["big1.bin"] != bigPayload || entries["nested/big2.bin"] != bigPayload {
		t.Fatalf("unexpected archive entries: %v", entries)
	}
	if _, err := os.Stat(small); err != nil {
		t.Fatalf("small file must remain untouched: %v", err)
	}
}

func TestSelectMoveDryRunPreviewAndExecute(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	_ = newFakeRecycleBackend(t)

	root := t.TempDir()
	src := filepath.Join(root, "src")
	dst := filepath.Join(root, "dst")
	f1 := filepath.Join(src, "a.log")
	f2 := filepath.Join(src, "sub", "b.log")
	keep := filepath.Join(src, "keep.txt")
	writeArchiveFixtureFile(t, f1, "log-a")
	writeArchiveFixtureFile(t, f2, "log-b")
	writeArchiveFixtureFile(t, keep, "keep")

	dryAns, dryRaw, dryCode := runJSONDispatch(t, "select", src, "--name", "*.log", "--then", "move", "to", dst, "--dry-run", "--json")
	if dryCode != 0 || dryAns.Status != "done" {
		t.Fatalf("dry-run move failed: code=%d raw=%s", dryCode, dryRaw)
	}
	if dr, _ := dryAns.Data["dryRun"].(bool); !dr {
		t.Fatalf("expected dryRun=true: %v", dryAns.Data)
	}
	if got, _ := dryAns.Numbers["matchedFiles"].(float64); got != 2 {
		t.Fatalf("matchedFiles=%v, want 2", dryAns.Numbers["matchedFiles"])
	}
	if got, _ := dryAns.Numbers["matchedBytes"].(float64); got != 10 {
		t.Fatalf("matchedBytes=%v, want 10", dryAns.Numbers["matchedBytes"])
	}
	if _, err := os.Stat(dst); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("dry-run must not create destination folder: %v", err)
	}
	if _, err := os.Stat(f1); err != nil {
		t.Fatalf("dry-run must not move files: %v", err)
	}
	previewRaw, _ := dryAns.Data["preview"].([]interface{})
	if len(previewRaw) != 2 {
		t.Fatalf("expected 2 preview entries, got %d: %v", len(previewRaw), dryAns.Data["preview"])
	}

	mvAns, mvRaw, mvCode := runJSONDispatch(t, "select", src, "--name", "*.log", "--then", "move", "to", dst, "--yes", "--json")
	if mvCode != 0 || mvAns.Status != "done" {
		t.Fatalf("select move failed: code=%d raw=%s", mvCode, mvRaw)
	}
	if got, _ := mvAns.Numbers["movedFiles"].(float64); got != 2 {
		t.Fatalf("movedFiles=%v, want 2", mvAns.Numbers["movedFiles"])
	}
	if mvAns.Undo == nil || !mvAns.Undo.Available || mvAns.Undo.RunID <= 0 {
		t.Fatalf("expected undo descriptor on move: %+v", mvAns.Undo)
	}
	if _, err := os.Stat(filepath.Join(dst, "a.log")); err != nil {
		t.Fatalf("missing moved a.log: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dst, "sub", "b.log")); err != nil {
		t.Fatalf("missing moved sub/b.log: %v", err)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatalf("unmatched file must stay in src: %v", err)
	}

	uAns, uRaw, uCode := runJSONDispatch(t, "undo", fmt.Sprintf("%d", mvAns.Undo.RunID), "--json")
	if uCode != 0 || uAns.Status != "done" {
		t.Fatalf("undo move failed: code=%d raw=%s", uCode, uRaw)
	}
	if _, err := os.Stat(f2); err != nil {
		t.Fatalf("f2 not restored after undo: %v", err)
	}
}

func TestSelectCopyHashAndReplaceText(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	_ = newFakeRecycleBackend(t)

	root := t.TempDir()
	src := filepath.Join(root, "src")
	dstCopy := filepath.Join(root, "copy-out")
	c1 := filepath.Join(src, "cfg.conf")
	c2 := filepath.Join(src, "sub", "app.conf")
	skip := filepath.Join(src, "skip.bin")
	writeArchiveFixtureFile(t, c1, "host=OLD_VAL\n")
	writeArchiveFixtureFile(t, c2, "host=OLD_VAL\n")
	writeArchiveFixtureFile(t, skip, "host=OLD_VAL\n")

	cpAns, cpRaw, cpCode := runJSONDispatch(t, "select", src, "--name", "*.conf", "--then", "copy", "to", dstCopy, "--json")
	if cpCode != 0 || cpAns.Status != "done" {
		t.Fatalf("select copy failed: code=%d raw=%s", cpCode, cpRaw)
	}
	if got, _ := cpAns.Numbers["copiedFiles"].(float64); got != 2 {
		t.Fatalf("copiedFiles=%v, want 2", cpAns.Numbers["copiedFiles"])
	}
	if _, err := os.Stat(filepath.Join(dstCopy, "sub", "app.conf")); err != nil {
		t.Fatalf("missing copied relative file: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dstCopy, "skip.bin")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unmatched skip.bin should not be copied: %v", err)
	}

	sumsPath := filepath.Join(root, "confs.sha256")
	hAns, hRaw, hCode := runJSONDispatch(t, "select", src, "--name", "*.conf", "--then", "hash", "--algo", "sha256", "--write", sumsPath, "--json")
	if hCode != 0 || hAns.Status != "done" {
		t.Fatalf("select hash failed: code=%d raw=%s", hCode, hRaw)
	}
	if got, _ := hAns.Numbers["hashedFiles"].(float64); got != 2 {
		t.Fatalf("hashedFiles=%v, want 2", hAns.Numbers["hashedFiles"])
	}
	sumBytes, err := os.ReadFile(sumsPath)
	if err != nil || !strings.Contains(string(sumBytes), "sub/app.conf") || strings.Contains(string(sumBytes), "skip.bin") {
		t.Fatalf("unexpected checksum list content: %q %v", string(sumBytes), err)
	}

	oldF := filepath.Join(root, "old.txt")
	newF := filepath.Join(root, "new.txt")
	writeArchiveFixtureFile(t, oldF, "OLD_VAL")
	writeArchiveFixtureFile(t, newF, "NEW_VAL")

	rtAns, rtRaw, rtCode := runJSONDispatch(t, "select", src, "--name", "*.conf", "--then", "replace-text", "--old-file", oldF, "--new-file", newF, "--expect", "all", "--json")
	if rtCode != 0 || rtAns.Status != "done" {
		t.Fatalf("select replace-text failed: code=%d raw=%s", rtCode, rtRaw)
	}
	if got, _ := rtAns.Numbers["filesChanged"].(float64); got != 2 {
		t.Fatalf("filesChanged=%v, want 2", rtAns.Numbers["filesChanged"])
	}
	if b, _ := os.ReadFile(c2); string(b) != "host=NEW_VAL\n" {
		t.Fatalf("c2 content = %q, want updated", string(b))
	}
	if b, _ := os.ReadFile(skip); string(b) != "host=OLD_VAL\n" {
		t.Fatalf("skip.bin must remain untouched, got %q", string(b))
	}
}

func TestSelectSafetyGuardsAndStrictMode(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	_ = newFakeRecycleBackend(t)

	// 1. Empty-filter destructive action on drive root and %TEMP% refused with protected-target (exit 12).
	ansRoot, rawRoot, codeRoot := runJSONDispatch(t, "select", `C:\`, "--then", "delete", "--yes", "--json")
	if codeRoot != 12 || ansRoot.Reason != reasonProtectedTarget {
		t.Fatalf("expected protected-target exit 12 on C:\\, got code=%d reason=%q raw=%s", codeRoot, ansRoot.Reason, rawRoot)
	}
	if tmpDir := os.Getenv("TEMP"); tmpDir != "" {
		ansTmp, rawTmp, codeTmp := runJSONDispatch(t, "select", tmpDir, "--then", "delete", "--yes", "--json")
		if codeTmp != 12 || ansTmp.Reason != reasonProtectedTarget {
			t.Fatalf("expected protected-target exit 12 on TEMP, got code=%d reason=%q raw=%s", codeTmp, ansTmp.Reason, rawTmp)
		}
	}

	// 2. --json without --yes on delete requires confirmation.
	root := t.TempDir()
	f := filepath.Join(root, "one.log")
	writeArchiveFixtureFile(t, f, "log")
	ansConf, rawConf, codeConf := runJSONDispatch(t, "select", root, "--name", "*.log", "--then", "delete", "--json")
	if codeConf != 10 || ansConf.Reason != reasonNeedsConfirmation {
		t.Fatalf("expected needs-confirmation exit 10, got code=%d reason=%q raw=%s", codeConf, ansConf.Reason, rawConf)
	}
	if ansConf.Next == nil || ansConf.Next.AllowOption != "--yes" {
		t.Fatalf("expected allowOption --yes, got %+v", ansConf.Next)
	}

	// 3. Guardrail --max-files refusal touches nothing.
	writeArchiveFixtureFile(t, filepath.Join(root, "two.log"), "log2")
	ansCap, rawCap, codeCap := runJSONDispatch(t, "select", root, "--name", "*.log", "--max-files", "1", "--then", "delete", "--yes", "--json")
	if codeCap != 10 {
		t.Fatalf("expected exit 10 on --max-files 1, got code=%d raw=%s", codeCap, rawCap)
	}
	if _, err := os.Stat(f); err != nil {
		t.Fatalf("guardrail refusal must leave files untouched: %v", err)
	}

	// 4. --strict aborts before mutating when an entry is unreadable.
	lockedDir := filepath.Join(root, "locked-sub")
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

	ansStrict, rawStrict, codeStrict := runJSONDispatch(t, "select", root, "--name", "*.log", "--strict", "--then", "delete", "--yes", "--json")
	if codeStrict == 0 {
		t.Fatalf("expected non-zero exit under --strict with unreadable folder: raw=%s", rawStrict)
	}
	if _, err := os.Stat(f); err != nil {
		t.Fatalf("--strict must abort before deleting any matched file: %v", err)
	}
	if got, _ := ansStrict.Numbers["unreadableEntries"].(float64); got != 1 {
		t.Fatalf("unreadableEntries=%v, want 1", ansStrict.Numbers["unreadableEntries"])
	}

	// 5. Reparse junction root refused and nested junction skipped.
	outside := filepath.Join(t.TempDir(), "outside")
	writeArchiveFixtureFile(t, filepath.Join(outside, "keep.log"), "outside-keep")
	junc := filepath.Join(root, "junc")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", junc, outside).CombinedOutput(); err == nil {
		ansJ, rawJ, codeJ := runJSONDispatch(t, "select", junc, "--name", "*.log", "--then", "delete", "--yes", "--json")
		if codeJ != 12 || ansJ.Reason != reasonProtectedTarget {
			t.Fatalf("expected exit 12 on junction root, got code=%d reason=%q raw=%s", codeJ, ansJ.Reason, rawJ)
		}
	} else {
		t.Logf("mklink /J unavailable (%v: %s)", err, out)
	}
}

func TestSelectMidActionFailureSingleUndoAndAtomic(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	fb := newFakeRecycleBackend(t)

	root := t.TempDir()
	f1 := filepath.Join(root, "a.log")
	f2 := filepath.Join(root, "b.log")
	f3 := filepath.Join(root, "c.log")
	writeArchiveFixtureFile(t, f1, "aaa")
	writeArchiveFixtureFile(t, f2, "bbb")
	writeArchiveFixtureFile(t, f3, "ccc")

	prevRecycle := undoRecycle
	undoRecycle = &failingRecycleBackend{fakeRecycleBackend: fb, failTarget: f2}
	t.Cleanup(func() { undoRecycle = prevRecycle })

	ans, raw, code := runJSONDispatch(t, "select", root, "--name", "*.log", "--then", "delete", "--yes", "--json")
	if code == 0 {
		t.Fatalf("expected non-zero exit when b.log failed: raw=%s", raw)
	}
	if got, _ := ans.Numbers["deletedFiles"].(float64); got != 2 {
		t.Fatalf("deletedFiles=%v, want 2 (a.log and c.log)", ans.Numbers["deletedFiles"])
	}
	if got, _ := ans.Numbers["failedFiles"].(float64); got != 1 {
		t.Fatalf("failedFiles=%v, want 1", ans.Numbers["failedFiles"])
	}
	if ans.Undo == nil || !ans.Undo.Available || ans.Undo.RunID <= 0 {
		t.Fatalf("expected single undo runId for completed deletions: %+v", ans.Undo)
	}
	if _, err := os.Stat(f2); err != nil {
		t.Fatalf("failed file b.log should stay on disk: %v", err)
	}

	uAns, uRaw, uCode := runJSONDispatch(t, "undo", fmt.Sprintf("%d", ans.Undo.RunID), "--json")
	if uCode != 0 || uAns.Status != "done" {
		t.Fatalf("undo partial select delete failed: code=%d raw=%s", uCode, uRaw)
	}
	if _, err := os.Stat(f1); err != nil {
		t.Fatalf("f1 not restored: %v", err)
	}
	if _, err := os.Stat(f3); err != nil {
		t.Fatalf("f3 not restored: %v", err)
	}

	// Now verify --atomic rolls back a.log when b.log fails.
	prevSkip := atomicSkipPreflightProbe
	atomicSkipPreflightProbe = true
	t.Cleanup(func() { atomicSkipPreflightProbe = prevSkip })

	atAns, atRaw, atCode := runJSONDispatch(t, "select", root, "--name", "*.log", "--atomic", "--then", "delete", "--yes", "--json")
	if atCode == 0 {
		t.Fatalf("expected failure in atomic select delete: raw=%s", atRaw)
	}
	if _, err := os.Stat(f1); err != nil {
		t.Fatalf("atomic rollback must restore a.log: %v", err)
	}
	if report := decodeAtomicReport(t, atAns); !report.Enabled || !report.RolledBack || !report.RollbackClean {
		t.Fatalf("unexpected atomic rollback report: %+v", report)
	}
}

func TestSelectDetailFileAndRedactionAndChain(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	_ = newFakeRecycleBackend(t)

	root := t.TempDir()
	f1 := filepath.Join(root, "x.log")
	writeArchiveFixtureFile(t, f1, "hello")
	detailPath := filepath.Join(root, "select-detail.json")

	ans, raw, code := runJSONDispatch(t, "select", root, "--name", "*.log", "--detail-file", detailPath, "--then", "hash", "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("select hash with detail-file failed: code=%d raw=%s", code, raw)
	}
	if ans.DetailFile == "" {
		t.Fatalf("expected detailFile in JSON answer: %s", raw)
	}
	rawDoc, err := os.ReadFile(detailPath)
	if err != nil {
		t.Fatalf("read detail file: %v", err)
	}
	var doc selectDetailDocument
	if err := json.Unmarshal(rawDoc, &doc); err != nil {
		t.Fatalf("unmarshal detail file: %v", err)
	}
	if doc.Action != "hash" || doc.SelectedFiles != 1 || len(doc.Items) != 1 || doc.Items[0].Status != "hashed" {
		t.Fatalf("unexpected detail document: %+v", doc)
	}

	_, _, codeNoOverwrite := runJSONDispatch(t, "select", root, "--name", "*.log", "--detail-file", detailPath, "--then", "hash", "--json")
	if codeNoOverwrite != 10 {
		t.Fatalf("expected exit 10 refusing detail-file clobber without --overwrite, got %d", codeNoOverwrite)
	}

	// Credential redaction in select --then archive
	gotRed := redactCredentialArgs([]string{"select", `D:\Logs`, "--name", "*.log", "--then", "archive", "to", `E:\out.fd-sec`, "sec", "p:topsecret"})
	wantRed := []string{"select", `D:\Logs`, "--name", "*.log", "--then", "archive", "to", `E:\out.fd-sec`, "sec", "p:***"}
	if !reflect.DeepEqual(gotRed, wantRed) {
		t.Fatalf("redactCredentialArgs = %v, want %v", gotRed, wantRed)
	}

	// Chain preflight and atomic batch preflight
	validChainArgs := []string{"select", root, "--name", "*.log", "--then", "hash"}
	if err := preflightOneChainStep(1, validChainArgs, validChainArgs, make([]bool, len(validChainArgs))); err != nil {
		t.Fatalf("preflightOneChainStep valid select failed: %v", err)
	}
	badChainArgs := []string{"select", root, "--name", "*.log"}
	if err := preflightOneChainStep(1, badChainArgs, badChainArgs, make([]bool, len(badChainArgs))); err == nil {
		t.Fatalf("expected preflightOneChainStep to reject select without --then")
	}
	if err := preflightAtomicStepArgs("step 1", []string{"select", root, "--name", "*.log", "--then", "archive"}); err == nil {
		t.Fatalf("expected preflightAtomicStepArgs to reject select --then archive")
	}
	if err := preflightAtomicStepArgs("step 1", []string{"select", root, "--name", "*.log", "--then", "delete", "--permanent"}); err == nil {
		t.Fatalf("expected preflightAtomicStepArgs to reject select --then delete --permanent")
	}
}
