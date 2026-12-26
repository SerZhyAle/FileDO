package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeDryRunZip(t *testing.T, zipPath, rootName string, files map[string]string) {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	_ = zw.SetComment("FileDO-Source-Name:" + rootName)
	for rel, content := range files {
		w, err := zw.Create(filepath.ToSlash(rel))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(zipPath, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func assertDryRunEnvelope(t *testing.T, ans machineAnswer, raw string, code int) {
	t.Helper()
	if code != 0 {
		t.Fatalf("expected exit 0, got %d: %s", code, raw)
	}
	if ans.Status != "done" && ans.Status != "passed" {
		t.Fatalf("unexpected status %q: %s", ans.Status, raw)
	}
	dry, _ := ans.Data["dryRun"].(bool)
	if !dry {
		t.Fatalf("expected data.dryRun=true, got %+v (%s)", ans.Data, raw)
	}
}

func TestDryRun_MutatingVerbsZeroDiskChanges(t *testing.T) {
	t.Setenv("FILEDO_STATE_DIR", t.TempDir())
	tmp := t.TempDir()

	// 1. delete --dry-run
	delDir := filepath.Join(tmp, "del_src")
	if err := os.MkdirAll(delDir, 0o755); err != nil {
		t.Fatal(err)
	}
	delFile := filepath.Join(delDir, "keep.txt")
	if err := os.WriteFile(delFile, []byte("hello world"), 0o644); err != nil {
		t.Fatal(err)
	}
	ans, raw, code := runJSONDispatch(t, "delete", delFile, "--dry-run", "--json")
	assertDryRunEnvelope(t, ans, raw, code)
	if _, err := os.Stat(delFile); err != nil {
		t.Fatalf("delete --dry-run removed file: %v", err)
	}
	if got := int64(ans.Numbers["plannedFiles"].(float64)); got != 1 {
		t.Fatalf("delete plannedFiles=%d, want 1", got)
	}

	// 2. copy & fastcopy --dry-run
	copySrc := filepath.Join(tmp, "copy_src")
	copyDst := filepath.Join(tmp, "copy_dst_absent")
	if err := os.MkdirAll(copySrc, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(copySrc, "a.txt"), []byte("123456"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, verb := range []string{"copy", "fastcopy"} {
		ans, raw, code = runJSONDispatch(t, verb, copySrc, copyDst, "--dry-run", "--json")
		assertDryRunEnvelope(t, ans, raw, code)
		if _, err := os.Stat(copyDst); !os.IsNotExist(err) {
			t.Fatalf("%s --dry-run created destination %s", verb, copyDst)
		}
		if got := int64(ans.Numbers["plannedBytes"].(float64)); got != 6 {
			t.Fatalf("%s plannedBytes=%d, want 6", verb, got)
		}
	}

	// 3. move --dry-run
	moveSrc := filepath.Join(tmp, "move_src.txt")
	moveDst := filepath.Join(tmp, "move_dst.txt")
	if err := os.WriteFile(moveSrc, []byte("move-me"), 0o644); err != nil {
		t.Fatal(err)
	}
	ans, raw, code = runJSONDispatch(t, "move", moveSrc, moveDst, "--dry-run", "--json")
	assertDryRunEnvelope(t, ans, raw, code)
	if _, err := os.Stat(moveSrc); err != nil {
		t.Fatalf("move --dry-run removed source: %v", err)
	}
	if _, err := os.Stat(moveDst); !os.IsNotExist(err) {
		t.Fatalf("move --dry-run created destination: %v", err)
	}

	// 4. compare del target --dry-run
	cmpLeft := filepath.Join(tmp, "cmp_left")
	cmpRight := filepath.Join(tmp, "cmp_right")
	for _, d := range []string{cmpLeft, cmpRight} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "same.txt"), []byte("identical"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ans, raw, code = runJSONDispatch(t, "compare", cmpLeft, cmpRight, "del", "target", "--dry-run", "--json")
	assertDryRunEnvelope(t, ans, raw, code)
	if _, err := os.Stat(filepath.Join(cmpRight, "same.txt")); err != nil {
		t.Fatalf("compare del --dry-run deleted target file: %v", err)
	}

	// 5. backup & restore --dry-run
	bkOut := filepath.Join(tmp, "backup_out")
	if err := os.MkdirAll(bkOut, 0o755); err != nil {
		t.Fatal(err)
	}
	ans, raw, code = runJSONDispatch(t, "backup", copySrc, "to", bkOut, "--dry-run", "--json")
	assertDryRunEnvelope(t, ans, raw, code)
	if entries, _ := os.ReadDir(bkOut); len(entries) != 0 {
		t.Fatalf("backup --dry-run wrote archive files: %+v", entries)
	}

	zipPath := filepath.Join(tmp, "sample.zip")
	writeDryRunZip(t, zipPath, "restored_tree", map[string]string{"doc.txt": "restored-content"})
	restoreDst := filepath.Join(tmp, "restored_target")
	ans, raw, code = runJSONDispatch(t, "restore", zipPath, "to", restoreDst, "--dry-run", "--json")
	assertDryRunEnvelope(t, ans, raw, code)
	if _, err := os.Stat(restoreDst); !os.IsNotExist(err) {
		t.Fatalf("restore --dry-run created destination folder: %s", restoreDst)
	}

	// 6. rehash --dry-run
	rehashFile := filepath.Join(tmp, "note.txt")
	if err := os.WriteFile(rehashFile, []byte("plain text line\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	beforeRehash, _ := os.ReadFile(rehashFile)
	ans, raw, code = runJSONDispatch(t, "rehash", rehashFile, "--dry-run", "--json")
	assertDryRunEnvelope(t, ans, raw, code)
	afterRehash, _ := os.ReadFile(rehashFile)
	if !bytes.Equal(beforeRehash, afterRehash) {
		t.Fatalf("rehash --dry-run modified file bytes")
	}

	// 7. wipe file & folder --dry-run
	ans, raw, code = runJSONDispatch(t, "file", delFile, "wipe", "--dry-run", "--json")
	assertDryRunEnvelope(t, ans, raw, code)
	if _, err := os.Stat(delFile); err != nil {
		t.Fatalf("file wipe --dry-run removed file: %v", err)
	}
	ans, raw, code = runJSONDispatch(t, "folder", delDir, "wipe", "--dry-run", "--json")
	assertDryRunEnvelope(t, ans, raw, code)
	if _, err := os.Stat(delFile); err != nil {
		t.Fatalf("folder wipe --dry-run removed file: %v", err)
	}

	// 8. hash --write --dry-run
	hashOut := filepath.Join(tmp, "hashes.sha256")
	ans, raw, code = runJSONDispatch(t, "hash", copySrc, "--write", hashOut, "--dry-run", "--json")
	assertDryRunEnvelope(t, ans, raw, code)
	if _, err := os.Stat(hashOut); !os.IsNotExist(err) {
		t.Fatalf("hash --write --dry-run created output file: %s", hashOut)
	}

	// 9. secure --dry-run
	ans, raw, code = runJSONDispatch(t, rehashFile, "secure", "--dry-run", "--json")
	assertDryRunEnvelope(t, ans, raw, code)
	if _, err := os.Stat(filepath.Join(tmp, "note.fd-sec")); !os.IsNotExist(err) {
		t.Fatalf("secure --dry-run created container")
	}

	// 10. vd new --dry-run
	fddPath := filepath.Join(tmp, "preview.fdd")
	ans, raw, code = runJSONDispatch(t, "vd", "new", fddPath, "16M", "--dry-run", "--json")
	assertDryRunEnvelope(t, ans, raw, code)
	if _, err := os.Stat(fddPath); !os.IsNotExist(err) {
		t.Fatalf("vd new --dry-run created container")
	}

	// 11. from batch --dry-run
	batchDst := filepath.Join(tmp, "batch_dst")
	lstPath := filepath.Join(tmp, "ops.lst")
	lstBody := fmt.Sprintf("copy %q %q\ndelete %q\n", copySrc, batchDst, delFile)
	if err := os.WriteFile(lstPath, []byte(lstBody), 0o644); err != nil {
		t.Fatal(err)
	}
	ans, raw, code = runJSONDispatch(t, "from", lstPath, "--dry-run", "--json")
	assertDryRunEnvelope(t, ans, raw, code)
	if _, err := os.Stat(batchDst); !os.IsNotExist(err) {
		t.Fatalf("from --dry-run created batch destination")
	}
	if _, err := os.Stat(delFile); err != nil {
		t.Fatalf("from --dry-run deleted file: %v", err)
	}
}

func TestDryRun_RecordHistoryOptIn(t *testing.T) {
	stateDir := t.TempDir()
	t.Setenv("FILEDO_STATE_DIR", stateDir)
	tmp := t.TempDir()
	src := filepath.Join(tmp, "item.txt")
	if err := os.WriteFile(src, []byte("abc"), 0o644); err != nil {
		t.Fatal(err)
	}

	runWithDry := func(extra ...string) {
		var buf bytes.Buffer
		savedMode := jsonOutputMode
		savedOut := jsonAnswerOut
		savedDry := currentDryRun
		savedHist := noHistoryFlag
		defer func() {
			jsonOutputMode = savedMode
			jsonAnswerOut = savedOut
			currentDryRun = savedDry
			noHistoryFlag = savedHist
			resetRunOutcome()
		}()
		resetRunOutcome()
		noHistoryFlag = false
		jsonOutputMode = true
		jsonAnswerOut = &buf
		args := append([]string{"delete", src, "--dry-run"}, extra...)
		hl := NewHistoryLogger(append([]string{"filedo.exe"}, args...))
		_ = dispatchLine(args, hl, false)
		finishRun()
		hl.Finish()
	}

	runWithDry()
	histPath := filepath.Join(stateDir, "history.json")
	if _, err := os.Stat(histPath); !os.IsNotExist(err) {
		t.Fatalf("dry-run without --record-history wrote history.json")
	}

	runWithDry("--record-history")
	raw, err := os.ReadFile(histPath)
	if err != nil || len(bytes.TrimSpace(raw)) == 0 {
		t.Fatalf("dry-run with --record-history did not write history.json: err=%v", err)
	}
}

func TestDryRun_ReadOnlyVerbsRefused(t *testing.T) {
	tmp := t.TempDir()
	f := filepath.Join(tmp, "f.txt")
	if err := os.WriteFile(f, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(tmp, "other")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}

	// A second folder beside tmp, not inside it: compare refuses overlapping sides
	// before it looks at anything else.
	beside := t.TempDir()

	cases := [][]string{
		{"list", tmp, "--dry-run", "--json"},
		{"sizes", tmp, "--dry-run", "--json"},
		{f, "info", "--dry-run", "--json"},
		{"hash", f, "--dry-run", "--json"},
		{"query", "system", "--dry-run", "--json"},
		{"wait", f, "--exists", "--timeout", "1s", "--dry-run", "--json"},
		{"text-info", f, "--dry-run", "--json"},
		{"read-text", f, "--dry-run", "--json"},
		{"compare", other, beside, "--dry-run", "--json"},
		{"hist", "--dry-run", "--json"},
	}
	for _, args := range cases {
		ans, raw, code := runJSONDispatch(t, args...)
		if code != 10 || ans.Status != "refused" {
			t.Errorf("%v: got code=%d status=%q, want 10/refused (%s)", args, code, ans.Status, raw)
		}
		if !strings.Contains(strings.ToLower(ans.Message), "dry-run") {
			t.Errorf("%v: expected dry-run explanation in message, got %q", args, ans.Message)
		}
	}
}

func TestDryRun_StrictUnknownFlagRefusal(t *testing.T) {
	tmp := t.TempDir()
	src := filepath.Join(tmp, "src")
	dst := filepath.Join(tmp, "dst")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(src, "file.txt")
	if err := os.WriteFile(f, []byte("payload"), 0o644); err != nil {
		t.Fatal(err)
	}
	lst := filepath.Join(tmp, "bad.lst")
	if err := os.WriteFile(lst, []byte(fmt.Sprintf("delete %q --yes\n", f)), 0o644); err != nil {
		t.Fatal(err)
	}

	badCmds := [][]string{
		{"copy", src, dst, "--unknown-flag", "--json"},
		{"copy", src, dst, "--on-conflict", "bogus", "--json"},
		{"from", lst, "--unknown-flag", "--json"},
		{"from", lst, "-bogus", "--json"},
		{"folder", src, "wipe", "--bogus", "--json"},
		{"rehash", f, "--bogus", "--json"},
		{"apply", lst, "--bogus", "--json"},
	}
	for _, args := range badCmds {
		ans, raw, code := runJSONDispatch(t, args...)
		if code != 10 || ans.Status != "refused" {
			t.Errorf("%v: got code=%d status=%q, want 10/refused (%s)", args, code, ans.Status, raw)
		}
	}
	if _, err := os.Stat(dst); !os.IsNotExist(err) {
		t.Fatalf("rejected copy flag created destination %s", dst)
	}
	if _, err := os.Stat(f); err != nil {
		t.Fatalf("rejected batch flag deleted %s: %v", f, err)
	}
}

func TestDryRun_SafetyRefusalsStillFire(t *testing.T) {
	tmp := t.TempDir()
	src := filepath.Join(tmp, "src")
	sub := filepath.Join(src, "nested")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(src, "a.txt")
	if err := os.WriteFile(f, []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Overlapping copy destination inside source
	_, _, code := runJSONDispatch(t, "copy", src, sub, "--dry-run", "--json")
	if code == 0 {
		t.Fatalf("overlapping copy --dry-run unexpectedly succeeded")
	}
	// Self-copy
	_, _, code = runJSONDispatch(t, "copy", f, f, "--dry-run", "--json")
	if code == 0 {
		t.Fatalf("self-copy --dry-run unexpectedly succeeded")
	}
}

func TestApplyPlan_CopyAndDeleteSkipStaleModifiedFiles(t *testing.T) {
	t.Setenv("FILEDO_STATE_DIR", t.TempDir())
	newFakeRecycleBackend(t)
	tmp := t.TempDir()

	// 1. Delete plan: modify one file after preview, leave second untouched
	delDir := filepath.Join(tmp, "del_tree")
	if err := os.MkdirAll(delDir, 0o755); err != nil {
		t.Fatal(err)
	}
	fKeep := filepath.Join(delDir, "modified.txt")
	fGone := filepath.Join(delDir, "untouched.txt")
	if err := os.WriteFile(fKeep, []byte("v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fGone, []byte("v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	delPlan := filepath.Join(tmp, "delete-plan.json")
	ans, raw, code := runJSONDispatch(t, "delete", fKeep, fGone, "--dry-run", "--plan-out", delPlan, "--json")
	assertDryRunEnvelope(t, ans, raw, code)
	if gotPath, _ := ans.Data["planPath"].(string); gotPath == "" {
		t.Fatalf("expected data.planPath in %s", raw)
	}

	// Mutate fKeep before apply (advance mtime and change contents)
	if err := os.WriteFile(fKeep, []byte("v2-modified"), 0o644); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(5 * time.Second)
	_ = os.Chtimes(fKeep, future, future)

	// Dry-run of apply should report 1 stale skipped without deleting fGone
	ans, raw, code = runJSONDispatch(t, "apply", delPlan, "--dry-run", "--json")
	assertDryRunEnvelope(t, ans, raw, code)
	if got := int64(ans.Numbers["staleSkipped"].(float64)); got != 1 {
		t.Fatalf("apply --dry-run staleSkipped=%d, want 1 (%s)", got, raw)
	}
	if _, err := os.Stat(fGone); err != nil {
		t.Fatalf("apply --dry-run deleted %s: %v", fGone, err)
	}

	// Real apply (with --permanent so test doesn't depend on Recycle Bin)
	ans, raw, code = runJSONDispatch(t, "apply", delPlan, "--yes", "--permanent", "--json")
	if code != 0 {
		t.Fatalf("apply delete failed: code=%d raw=%s", code, raw)
	}
	if _, err := os.Stat(fKeep); err != nil {
		t.Fatalf("stale modified file %s was deleted instead of skipped", fKeep)
	}
	if _, err := os.Stat(fGone); !os.IsNotExist(err) {
		t.Fatalf("untouched file %s was not deleted", fGone)
	}
	if got := int64(ans.Numbers["staleSkipped"].(float64)); got != 1 {
		t.Fatalf("apply delete staleSkipped=%d, want 1 (%s)", got, raw)
	}

	// 2. Copy plan: modify one source after preview, leave second untouched
	copySrc := filepath.Join(tmp, "cp_src")
	copyDst := filepath.Join(tmp, "cp_dst")
	if err := os.MkdirAll(copySrc, 0o755); err != nil {
		t.Fatal(err)
	}
	cStale := filepath.Join(copySrc, "stale.txt")
	cFresh := filepath.Join(copySrc, "fresh.txt")
	if err := os.WriteFile(cStale, []byte("old-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cFresh, []byte("fresh-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	copyPlan := filepath.Join(tmp, "copy-plan.json")
	ans, raw, code = runJSONDispatch(t, "copy", copySrc, copyDst, "--dry-run", "--plan-out", copyPlan, "--json")
	assertDryRunEnvelope(t, ans, raw, code)

	// Verify plan JSON uses shared schemaVersion 1
	planBytes, err := os.ReadFile(copyPlan)
	if err != nil {
		t.Fatal(err)
	}
	var parsed OperationPlan
	if err := json.Unmarshal(planBytes, &parsed); err != nil {
		t.Fatalf("plan JSON unmarshal: %v", err)
	}
	if parsed.SchemaVersion != OperationPlanSchemaVersion || parsed.Operation != "copy" {
		t.Fatalf("unexpected plan header: %+v", parsed)
	}

	// Modify cStale on disk
	if err := os.WriteFile(cStale, []byte("new-bytes-changed"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(cStale, future, future)

	ans, raw, code = runJSONDispatch(t, "apply", copyPlan, "--yes", "--json")
	if code != 0 {
		t.Fatalf("apply copy failed: code=%d raw=%s", code, raw)
	}
	if _, err := os.Stat(filepath.Join(copyDst, "stale.txt")); !os.IsNotExist(err) {
		t.Fatalf("stale modified source was copied to destination")
	}
	if _, err := os.Stat(filepath.Join(copyDst, "fresh.txt")); err != nil {
		t.Fatalf("fresh source was not copied: %v", err)
	}
	if got := int64(ans.Numbers["staleSkipped"].(float64)); got != 1 {
		t.Fatalf("apply copy staleSkipped=%d, want 1 (%s)", got, raw)
	}

	// 3. Move plan + Restore plan
	mvSrc := filepath.Join(tmp, "mv_item.txt")
	mvDst := filepath.Join(tmp, "mv_dest.txt")
	if err := os.WriteFile(mvSrc, []byte("move-data"), 0o644); err != nil {
		t.Fatal(err)
	}
	mvPlan := filepath.Join(tmp, "move-plan.json")
	ans, raw, code = runJSONDispatch(t, "move", mvSrc, mvDst, "--dry-run", "--plan-out", mvPlan, "--json")
	assertDryRunEnvelope(t, ans, raw, code)
	ans, raw, code = runJSONDispatch(t, "apply", mvPlan, "--yes", "--json")
	if code != 0 {
		t.Fatalf("apply move failed: code=%d raw=%s", code, raw)
	}
	if _, err := os.Stat(mvDst); err != nil {
		t.Fatalf("apply move did not create %s: %v", mvDst, err)
	}

	zipPath := filepath.Join(tmp, "apply_restore.zip")
	writeDryRunZip(t, zipPath, "apply_restored", map[string]string{"readme.txt": "restored-ok"})
	rstDst := filepath.Join(tmp, "apply_restored_out")
	rstPlan := filepath.Join(tmp, "restore-plan.json")
	ans, raw, code = runJSONDispatch(t, "restore", zipPath, "to", rstDst, "--dry-run", "--plan-out", rstPlan, "--json")
	assertDryRunEnvelope(t, ans, raw, code)
	ans, raw, code = runJSONDispatch(t, "apply", rstPlan, "--yes", "--json")
	if code != 0 {
		t.Fatalf("apply restore failed: code=%d raw=%s", code, raw)
	}
	if _, err := os.Stat(filepath.Join(rstDst, "readme.txt")); err != nil {
		t.Fatalf("apply restore did not restore readme.txt: %v", err)
	}

	// 4. compare-delete plan: modify counterpart on source before apply -> skipped as stale
	cmpL := filepath.Join(tmp, "cmp_plan_l")
	cmpR := filepath.Join(tmp, "cmp_plan_r")
	for _, d := range []string{cmpL, cmpR} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "dup.txt"), []byte("same-bytes"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cmpPlan := filepath.Join(tmp, "compare-plan.json")
	ans, raw, code = runJSONDispatch(t, "compare", cmpL, cmpR, "del", "target", "--dry-run", "--plan-out", cmpPlan, "--json")
	assertDryRunEnvelope(t, ans, raw, code)
	if err := os.WriteFile(filepath.Join(cmpL, "dup.txt"), []byte("changed-counterpart"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(filepath.Join(cmpL, "dup.txt"), future, future)
	ans, raw, code = runJSONDispatch(t, "apply", cmpPlan, "--yes", "--json")
	if code != 0 {
		t.Fatalf("apply compare-delete failed: code=%d raw=%s", code, raw)
	}
	if _, err := os.Stat(filepath.Join(cmpR, "dup.txt")); err != nil {
		t.Fatalf("compare-delete apply deleted victim despite modified counterpart: %v", err)
	}

	// 5. cd del --dry-run --plan-out + apply
	cdDir := filepath.Join(tmp, "cd_plan_dir")
	if err := os.MkdirAll(cdDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cdPayload := bytes.Repeat([]byte("dup-block-"), 128)
	if err := os.WriteFile(filepath.Join(cdDir, "a.bin"), cdPayload, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cdDir, "b.bin"), cdPayload, 0o644); err != nil {
		t.Fatal(err)
	}
	cdPlan := filepath.Join(tmp, "cd-plan.json")
	ans, raw, code = runJSONDispatch(t, cdDir, "cd", "del", "--dry-run", "--plan-out", cdPlan, "--json")
	assertDryRunEnvelope(t, ans, raw, code)
	ans, raw, code = runJSONDispatch(t, "apply", cdPlan, "--yes", "--json")
	if code != 0 {
		t.Fatalf("apply cd plan failed: code=%d raw=%s", code, raw)
	}
}

func TestDryRun_CopyAndMovePreviewFinalPaths(t *testing.T) {
	t.Setenv("FILEDO_STATE_DIR", t.TempDir())
	tmp := t.TempDir()
	src := filepath.Join(tmp, "a.txt")
	src2 := filepath.Join(tmp, "b.txt")
	if err := os.WriteFile(src, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(src2, []byte("world"), 0o644); err != nil {
		t.Fatal(err)
	}
	previewRows := func(ans machineAnswer) []map[string]interface{} {
		t.Helper()
		raw, ok := ans.Data["preview"].([]interface{})
		if !ok {
			t.Fatalf("missing data.preview: %+v", ans.Data)
		}
		rows := make([]map[string]interface{}, 0, len(raw))
		for _, item := range raw {
			m, ok := item.(map[string]interface{})
			if !ok {
				t.Fatalf("unexpected preview element: %#v", item)
			}
			rows = append(rows, m)
		}
		return rows
	}

	// 1. copy single file to exact new file path -> preview destination is the file itself.
	exactDst := filepath.Join(tmp, "renamed.txt")
	ans, raw, code := runJSONDispatch(t, "copy", src, exactDst, "--dry-run", "--json")
	assertDryRunEnvelope(t, ans, raw, code)
	rows := previewRows(ans)
	if len(rows) != 1 || !strings.EqualFold(rows[0]["destination"].(string), exactDst) || rows[0]["action"] != "copy" {
		t.Fatalf("copy exact preview = %+v, want dst=%s action=copy", rows, exactDst)
	}
	if total, _ := ans.Data["previewTotal"].(float64); total != 1 || ans.Data["previewTruncated"] != false {
		t.Fatalf("unexpected preview totals: %+v", ans.Data)
	}

	// 2. copy single file to absent folder with trailing backslash -> preview destination is folder\a.txt.
	folderDst := filepath.Join(tmp, "c.txt")
	ans, raw, code = runJSONDispatch(t, "copy", src, folderDst+`\`, "--dry-run", "--json")
	assertDryRunEnvelope(t, ans, raw, code)
	rows = previewRows(ans)
	wantInside := filepath.Join(folderDst, "a.txt")
	if len(rows) != 1 || !strings.EqualFold(rows[0]["destination"].(string), wantInside) || rows[0]["action"] != "copy" {
		t.Fatalf("copy trailing-sep preview = %+v, want dst=%s", rows, wantInside)
	}
	if _, err := os.Stat(folderDst); !os.IsNotExist(err) {
		t.Fatalf("copy --dry-run created %s", folderDst)
	}

	// 3. move single file to exact path vs absent folder with trailing backslash vs multiple files.
	ans, raw, code = runJSONDispatch(t, "move", src, exactDst, "--dry-run", "--json")
	assertDryRunEnvelope(t, ans, raw, code)
	rows = previewRows(ans)
	if len(rows) != 1 || !strings.EqualFold(rows[0]["destination"].(string), exactDst) || rows[0]["action"] != "move" {
		t.Fatalf("move exact preview = %+v, want dst=%s action=move", rows, exactDst)
	}

	ans, raw, code = runJSONDispatch(t, "move", src, folderDst+`\`, "--dry-run", "--json")
	assertDryRunEnvelope(t, ans, raw, code)
	rows = previewRows(ans)
	if len(rows) != 1 || !strings.EqualFold(rows[0]["destination"].(string), wantInside) || rows[0]["action"] != "move" {
		t.Fatalf("move trailing-sep preview = %+v, want dst=%s", rows, wantInside)
	}

	multiDir := filepath.Join(tmp, "multi")
	ans, raw, code = runJSONDispatch(t, "move", src, src2, multiDir, "--dry-run", "--json")
	assertDryRunEnvelope(t, ans, raw, code)
	rows = previewRows(ans)
	if len(rows) != 2 || !strings.EqualFold(rows[0]["destination"].(string), filepath.Join(multiDir, "a.txt")) ||
		!strings.EqualFold(rows[1]["destination"].(string), filepath.Join(multiDir, "b.txt")) {
		t.Fatalf("move multi preview = %+v", rows)
	}
	if _, err := os.Stat(src); err != nil {
		t.Fatalf("move --dry-run removed source: %v", err)
	}
}
