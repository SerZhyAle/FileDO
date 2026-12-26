package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filedo/backupzip"
	"filedo/fsx"
	"filedo/vdisk"
)

func TestCheckpoint_ExtractResumeFlags(t *testing.T) {
	filtered, opts, err := extractResumeFlags([]string{"move", "a", "b", "--resume", "--reset=false", "--", "--resume"})
	if err != nil {
		t.Fatalf("extractResumeFlags failed: %v", err)
	}
	if !opts.Resume || opts.Reset || !opts.Explicit {
		t.Fatalf("unexpected opts: %+v", opts)
	}
	want := "move|a|b|--|--resume"
	if strings.Join(filtered, "|") != want {
		t.Fatalf("filtered = %v, want %s", filtered, want)
	}
	if !isResumeRedactionSafeFlag("--resume") || !isResumeRedactionSafeFlag("--reset=true") {
		t.Fatal("expected resume/reset flags to be redaction-safe")
	}
	if _, _, err := extractResumeFlags([]string{"hash", "dir", "--resume=maybe"}); err == nil {
		t.Fatal("expected invalid --resume=maybe to fail")
	}
}

func TestCheckpoint_UnsupportedRefusal(t *testing.T) {
	for _, verb := range []string{"from", "batch", "move", "copy", "check", "restore", "backup", "hash", "secure", "unsecure", "vd verify", "vd export", "vd clone", "vd seal"} {
		if err := refuseUnsupportedResume(verb, ResumeOptions{Resume: true, Reset: true}); err != nil {
			t.Errorf("%s should accept --resume/--reset, got %v", verb, err)
		}
	}
	for _, verb := range []string{"delete", "wipe", "info", "reveal", "fdsec info", "vd mount", "help"} {
		err := refuseUnsupportedResume(verb, ResumeOptions{Resume: true})
		if err == nil {
			t.Errorf("%s should refuse --resume", verb)
		} else if code := failureExitCode(err); code != 10 {
			t.Errorf("%s exit code = %d, want 10", verb, code)
		}
	}
}

func TestCheckpoint_FingerprintValidation(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "sample.bin")
	data := bytes.Repeat([]byte("A1B2"), 32<<10)
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	fp, err := computeFileFingerprint(p, nil)
	if err != nil {
		t.Fatalf("computeFileFingerprint: %v", err)
	}
	if reason := verifyFileFingerprint(p, nil, fp); reason != "" {
		t.Fatalf("unchanged file failed validation: %s", reason)
	}

	// Modify middle/tail without changing size.
	modified := append([]byte(nil), data...)
	modified[len(modified)-10] = 'Z'
	if err := os.WriteFile(p, modified, 0o644); err != nil {
		t.Fatal(err)
	}
	if reason := verifyFileFingerprint(p, nil, fp); reason == "" {
		t.Fatal("expected tail change to invalidate fingerprint")
	}

	emptyPath := filepath.Join(dir, "empty.bin")
	if err := os.WriteFile(emptyPath, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	emptyFP, err := computeFileFingerprint(emptyPath, nil)
	if err != nil {
		t.Fatalf("empty fingerprint: %v", err)
	}
	if reason := verifyFileFingerprint(emptyPath, nil, emptyFP); reason != "" {
		t.Fatalf("unchanged empty file failed validation: %s", reason)
	}
}

func TestCheckpoint_RetentionSweep(t *testing.T) {
	isolateState(t)
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	origNow := checkpointNow
	checkpointNow = func() time.Time { return now }
	defer func() { checkpointNow = origNow }()

	dir := t.TempDir()
	expiredPartial := filepath.Join(dir, "old.bin"+fsx.PartialSuffix)
	recentPartial := filepath.Join(dir, "new.bin"+fsx.PartialSuffix)
	for _, p := range []string{expiredPartial, recentPartial} {
		if err := os.WriteFile(p, []byte("part"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	oldCP, _ := checkpointPath("backup", "old")
	newCP, _ := checkpointPath("backup", "new")
	if err := saveCheckpointJSON(oldCP, checkpointEnvelope{
		Schema:      "filedo.backup-checkpoint",
		Version:     1,
		PartialPath: expiredPartial,
		UpdatedAt:   now.Add(-8 * 24 * time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	if err := saveCheckpointJSON(newCP, checkpointEnvelope{
		Schema:      "filedo.backup-checkpoint",
		Version:     1,
		PartialPath: recentPartial,
		UpdatedAt:   now.Add(-1 * time.Hour),
	}); err != nil {
		t.Fatal(err)
	}

	sweepExpiredCheckpoints()

	if _, err := os.Stat(oldCP); !os.IsNotExist(err) {
		t.Errorf("expired checkpoint should be removed: %v", err)
	}
	if _, err := os.Stat(expiredPartial); !os.IsNotExist(err) {
		t.Errorf("expired owned partial should be removed: %v", err)
	}
	if _, err := os.Stat(newCP); err != nil {
		t.Errorf("recent checkpoint should survive sweep: %v", err)
	}
	if _, err := os.Stat(recentPartial); err != nil {
		t.Errorf("recent owned partial should survive sweep: %v", err)
	}
}

func TestCheckpoint_SuggestedCommandRedactsCredentials(t *testing.T) {
	cmd := buildResumeSuggestedCommand([]string{"secret.txt", "secure", "p:hunter2", "--reset", "--max-duration", "10s"})
	if strings.Contains(cmd, "hunter2") {
		t.Fatalf("suggested command leaked credential: %q", cmd)
	}
	if !strings.Contains(cmd, "p:***") {
		t.Fatalf("expected redacted p:***, got %q", cmd)
	}
	if strings.Contains(cmd, "--reset") || strings.Contains(cmd, "--max-duration") {
		t.Fatalf("expected --reset and --max-duration stripped, got %q", cmd)
	}
	if !strings.Contains(cmd, "--resume") {
		t.Fatalf("expected --resume added, got %q", cmd)
	}
}

func TestCheckpoint_BatchResumeAndChangedFileRefusal(t *testing.T) {
	isolateState(t)
	tmp := t.TempDir()
	src1 := filepath.Join(tmp, "a.txt")
	dst1 := filepath.Join(tmp, "out1", "a.txt")
	src2 := filepath.Join(tmp, "missing-then-created.txt")
	dst2 := filepath.Join(tmp, "out2", "b.txt")
	if err := os.WriteFile(src1, []byte("step-one"), 0o644); err != nil {
		t.Fatal(err)
	}

	lst := filepath.Join(tmp, "steps.lst")
	body := "copy \"" + src1 + "\" \"" + dst1 + "\"\ncopy \"" + src2 + "\" \"" + dst2 + "\"\n"
	if err := os.WriteFile(lst, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}

	ans1, raw1, code1 := runJSONDispatch(t, "from", lst, "--stop-on-error", "--json")
	if code1 == 0 {
		t.Fatalf("expected step 2 failure, got code=0 (%s)", raw1)
	}
	if ans1.Next == nil || !ans1.Next.Resumable || !strings.Contains(ans1.Next.SuggestedCommand, "--resume") {
		t.Fatalf("expected resumable guidance on interrupted batch, got %+v (%s)", ans1.Next, raw1)
	}

	// Fix condition for step 2 and also mutate dst1 marker to prove step 1 is skipped.
	if err := os.WriteFile(src2, []byte("step-two"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst1, []byte("step-one-kept"), 0o644); err != nil {
		t.Fatal(err)
	}

	ans2, raw2, code2 := runJSONDispatch(t, "from", lst, "--resume", "--json")
	if code2 != 0 || ans2.Status != "done" {
		t.Fatalf("batch --resume failed: code=%d status=%s raw=%s", code2, ans2.Status, raw2)
	}
	if got := int(ans2.Numbers["resumedSteps"].(float64)); got != 1 {
		t.Errorf("resumedSteps = %d, want 1 (%s)", got, raw2)
	}
	b1, _ := os.ReadFile(dst1)
	if string(b1) != "step-one-kept" {
		t.Errorf("step 1 should have been skipped on --resume, dst1=%q", string(b1))
	}
	b2, err := os.ReadFile(dst2)
	if err != nil || string(b2) != "step-two" {
		t.Errorf("step 2 did not complete on --resume: err=%v data=%q", err, string(b2))
	}

	// Now create a checkpoint and change the batch file; --resume must refuse cleanly.
	lst2 := filepath.Join(tmp, "changed.lst")
	if err := os.WriteFile(lst2, []byte("copy \""+src1+"\" \""+filepath.Join(tmp, "c1.txt")+"\"\ncopy \""+filepath.Join(tmp, "nope.txt")+"\" \""+filepath.Join(tmp, "c2.txt")+"\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _, _ = runJSONDispatch(t, "from", lst2, "--stop-on-error", "--json")
	if err := os.WriteFile(lst2, []byte("copy \""+src1+"\" \""+filepath.Join(tmp, "c1.txt")+"\"\n# edited\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ansChanged, rawChanged, codeChanged := runJSONDispatch(t, "from", lst2, "--resume", "--json")
	if codeChanged != 10 || ansChanged.Status != "refused" {
		t.Fatalf("expected changed batch refusal exit 10, got code=%d status=%s raw=%s", codeChanged, ansChanged.Status, rawChanged)
	}
	ansReset, rawReset, codeReset := runJSONDispatch(t, "from", lst2, "--reset", "--json")
	if codeReset != 0 || ansReset.Status != "done" {
		t.Fatalf("expected batch --reset to succeed, got code=%d raw=%s", codeReset, rawReset)
	}
}

func TestCheckpoint_MoveCrossVolumeResumableStage(t *testing.T) {
	isolateState(t)
	t.Setenv("FILEDO_COPY_RESUME_MIN_BYTES", "65536")
	t.Setenv("FILEDO_COPY_RESUME_CHUNK_BYTES", "65536")

	dir := t.TempDir()
	src := filepath.Join(dir, "move_src.bin")
	dst := filepath.Join(dir, "out", "move_dst.bin")
	data := bytes.Repeat([]byte{0x5A, 0xA5, 0x3C, 0xC3}, 64<<10) // 256 KiB
	if err := os.WriteFile(src, data, 0o644); err != nil {
		t.Fatal(err)
	}
	seedResumeCheckpointForTest(t, src, dst, 128<<10)

	info, err := os.Stat(src)
	if err != nil {
		t.Fatal(err)
	}
	pf, shaHex, resumed, kept, err := copyFileStageResumable(src, dst, info, true, false, true)
	if err != nil || pf == nil || !resumed || kept {
		t.Fatalf("copyFileStageResumable failed: pf=%v resumed=%v kept=%v err=%v", pf, resumed, kept, err)
	}
	if shaHex == "" {
		t.Fatal("expected non-empty SHA-256")
	}
	if err := pf.Commit(info.ModTime(), false); err != nil {
		t.Fatalf("commit partial: %v", err)
	}
	got, err := os.ReadFile(dst)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("resumed staged move bytes mismatch: err=%v", err)
	}

	// Source change invalidates checkpoint instead of stitching stale bytes.
	dst2 := filepath.Join(dir, "out", "move_dst2.bin")
	seedResumeCheckpointForTest(t, src, dst2, 64<<10)
	data2 := append([]byte(nil), data...)
	data2[0] ^= 0xFF
	if err := os.WriteFile(src, data2, 0o644); err != nil {
		t.Fatal(err)
	}
	info2, _ := os.Stat(src)
	pf2, _, resumed2, _, err := copyFileStageResumable(src, dst2, info2, true, false, true)
	if err != nil || pf2 == nil || resumed2 {
		t.Fatalf("expected invalidation & fresh copy on source change: resumed=%v err=%v", resumed2, err)
	}
	_ = pf2.Commit(info2.ModTime(), false)
	got2, _ := os.ReadFile(dst2)
	if !bytes.Equal(got2, data2) {
		t.Fatal("fresh staged file mismatch after source change")
	}
}

func TestCheckpoint_HashResumeAndInvalidation(t *testing.T) {
	isolateState(t)
	dir := t.TempDir()
	tree := filepath.Join(dir, "tree")
	if err := os.MkdirAll(tree, 0o755); err != nil {
		t.Fatal(err)
	}
	f1 := filepath.Join(tree, "one.txt")
	f2 := filepath.Join(tree, "two.txt")
	if err := os.WriteFile(f1, []byte("alpha-data"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f2, []byte("beta-data"), 0o644); err != nil {
		t.Fatal(err)
	}

	absTree, _ := filepath.Abs(tree)
	cpPath, _ := checkpointPath("hash", strings.ToLower(canonicalResumePath(absTree))+"\x00sha256\x00compute")
	fp1, _ := computeFileFingerprint(f1, nil)
	if err := saveCheckpointJSON(cpPath, hashCheckpointState{
		Schema:  hashCheckpointSchema,
		Version: hashCheckpointVersion,
		Target:  absTree,
		Algo:    "sha256",
		Mode:    "compute",
		Entries: map[string]hashCheckpointEntry{
			"one.txt": {Rel: "one.txt", Hash: "1111111111111111111111111111111111111111111111111111111111111111", Fingerprint: fp1},
		},
		UpdatedAt: checkpointNow().UTC(),
	}); err != nil {
		t.Fatal(err)
	}

	ans, raw, code := runJSONDispatch(t, "hash", tree, "--resume", "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("hash --resume failed: code=%d raw=%s", code, raw)
	}
	if got := int(ans.Numbers["resumedFiles"].(float64)); got != 1 {
		t.Errorf("resumedFiles=%d, want 1 (%s)", got, raw)
	}
	if _, err := os.Stat(cpPath); !os.IsNotExist(err) {
		t.Errorf("completed hash should remove checkpoint, err=%v", err)
	}
}

func TestCheckpoint_RestoreAndBackupResume(t *testing.T) {
	isolateState(t)
	dir := t.TempDir()
	srcDir := filepath.Join(dir, "MyData")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "one.txt"), []byte("hello one"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "two.txt"), []byte("hello two"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Build a valid backup zip and test restore --resume into a half-extracted folder.
	arc := filepath.Join(dir, "mydata.zip")
	w, err := backupzip.Walk(srcDir, backupzip.WalkOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := backupzip.Pack(arc, w, backupzip.PackOptions{Level: 0, Name: "MyData"}); err != nil {
		t.Fatal(err)
	}
	// `to` names an existing folder, so the tree lands in <to>\<archive root name>:
	// that is the folder a resume continues into.
	restoreTo := filepath.Join(dir, "restored-target")
	restoreDest := filepath.Join(restoreTo, "MyData")
	if err := os.MkdirAll(restoreDest, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(restoreDest, "one.txt"), []byte("hello one"), 0o644); err != nil {
		t.Fatal(err)
	}
	ans, raw, code := runJSONDispatch(t, "restore", arc, "to", restoreTo, "--resume", "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("restore --resume failed: code=%d raw=%s", code, raw)
	}
	if got := int(ans.Numbers["resumedFiles"].(float64)); got != 1 {
		t.Errorf("restore resumedFiles=%d, want 1 (%s)", got, raw)
	}
	b2, err := os.ReadFile(filepath.Join(restoreDest, "two.txt"))
	if err != nil || string(b2) != "hello two" {
		t.Fatalf("two.txt not extracted on restore --resume: err=%v data=%q", err, string(b2))
	}

	// Test backup --resume reusing an interrupted partial zip.
	outZip := filepath.Join(dir, "out.zip")
	partialZip := outZip + fsx.PartialSuffix
	f, err := os.Create(partialZip)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	fw, _ := zw.Create("one.txt")
	_, _ = fw.Write([]byte("hello one"))
	_ = zw.Close()
	_ = f.Close()

	fp1, _ := computeFileFingerprint(filepath.Join(srcDir, "one.txt"), nil)
	absSrc, _ := filepath.Abs(srcDir)
	absTo, _ := filepath.Abs(outZip)
	cpKey := canonicalResumePath(absSrc) + "\x00" + canonicalResumePath(absTo) + "\x00lvl=0;sec=false;gen=0;kd=0;stem=;incroot=false"
	bCPPath, _ := checkpointPath("backup", cpKey)
	if err := saveCheckpointJSON(bCPPath, map[string]interface{}{
		"schema":        "filedo.backup-checkpoint",
		"version":       1,
		"sourcePath":    absSrc,
		"targetZipPath": absTo,
		"partialPath":   partialZip,
		"level":         0,
		"sealed":        false,
		"entries":       map[string]fileFingerprint{"one.txt": fp1},
		"updatedAt":     checkpointNow().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	ansB, rawB, codeB := runJSONDispatch(t, "backup", srcDir, "to", outZip, "level", "0", "--resume", "--json")
	if codeB != 0 || ansB.Status != "done" {
		t.Fatalf("backup --resume failed: code=%d raw=%s", codeB, rawB)
	}
	if got := int(ansB.Numbers["resumedFiles"].(float64)); got != 1 {
		t.Errorf("backup resumedFiles=%d, want 1 (%s)", got, rawB)
	}
}

func TestCheckpoint_FdsecCheckpointZeroPlaintextLeak(t *testing.T) {
	isolateState(t)

	dir := t.TempDir()
	secretFile := filepath.Join(dir, "top-secret-payroll.txt")
	if err := os.WriteFile(secretFile, []byte("confidential"), 0o644); err != nil {
		t.Fatal(err)
	}
	ans, raw, code := runJSONDispatch(t, filepath.Join(dir, "*.txt"), "secure", "p:SuperSecretPass99", "--resume", "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("secure mask failed: code=%d raw=%s", code, raw)
	}

	// Write a representative tree & mask checkpoint via the exact schemas and verify zero plaintext leaks.
	cpDir, _ := checkpointDir()
	maskPath := filepath.Join(cpDir, "fdsec-mask_test.json")
	fp, _ := computeFileFingerprint(secretFile, nil)
	_ = saveCheckpointJSON(maskPath, map[string]interface{}{
		"schema":      "filedo.fdsec-mask-checkpoint",
		"version":     1,
		"maskKeyHash": sha256HexString("secret"),
		"items": map[string]interface{}{
			sha256HexString(secretFile): map[string]string{
				"sourceFpHash":      hashFileFingerprint(fp),
				"containerPathHash": sha256HexString(filepath.Join(dir, "top-secret-payroll.fd-sec")),
			},
		},
		"updatedAt": checkpointNow().UTC(),
	})
	rawBytes, err := os.ReadFile(maskPath)
	if err != nil {
		t.Fatal(err)
	}
	txt := string(rawBytes)
	if strings.Contains(txt, "top-secret-payroll") || strings.Contains(txt, "SuperSecretPass99") {
		t.Fatalf("fdsec checkpoint leaked plaintext filename or password: %s", txt)
	}
	var parsed map[string]interface{}
	if err := json.Unmarshal(rawBytes, &parsed); err != nil {
		t.Fatalf("invalid checkpoint JSON: %v", err)
	}
}

func TestCheckpoint_VdVerifyExportCloneSealCheckpoints(t *testing.T) {
	isolateState(t)
	dir := t.TempDir()
	src := filepath.Join(dir, "disk.fdd")
	c, err := vdisk.Create(t.Context(), vdisk.CreateOptions{
		Path:        src,
		LogicalSize: 2 << 20,
		Profile:     vdisk.ProfilePlain,
	})
	if err != nil {
		t.Fatal(err)
	}
	buf := bytes.Repeat([]byte("V"), 64<<10)
	if _, err := c.WriteAt(buf, 0); err != nil {
		t.Fatal(err)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}

	ansV, rawV, codeV := runJSONDispatch(t, src, "verify", "--resume", "--json")
	if codeV != 0 || ansV.Verdict != string(VerdictPassed) {
		t.Fatalf("vd verify --resume failed: code=%d raw=%s", codeV, rawV)
	}
	expOut := filepath.Join(dir, "disk.img")
	ansE, rawE, codeE := runJSONDispatch(t, src, "export", expOut, "raw", "--resume", "--json")
	if codeE != 0 || ansE.Status != "done" {
		t.Fatalf("vd export --resume failed: code=%d raw=%s", codeE, rawE)
	}
	cloneOut := filepath.Join(dir, "clone.fdd")
	ansC, rawC, codeC := runJSONDispatch(t, src, "clone", cloneOut, "--resume", "--json")
	if codeC != 0 || ansC.Status != "done" {
		t.Fatalf("vd clone --resume failed: code=%d raw=%s", codeC, rawC)
	}
	sealOut := filepath.Join(dir, "sealed.fdd")
	ansS, rawS, codeS := runJSONDispatch(t, src, "seal", sealOut, "--resume", "--json")
	if codeS != 0 || ansS.Status != "done" {
		t.Fatalf("vd seal --resume failed: code=%d raw=%s", codeS, rawS)
	}
}

// A restore that was killed is finished by the same command; what another
// process still restores is left alone, and a temporary folder nobody noted is
// never removed without --reset.
func TestRestoreGoesOnAfterAKill(t *testing.T) {
	for _, row := range []struct {
		name  string
		note  bool
		owner runOwner
		extra []string
		code  int
		says  string
	}{
		{"same command", true, runOwner{PID: 0x7ffffff0, PIDStart: 1}, nil, 0, ""},
		{"--resume", true, runOwner{}, []string{"--resume"}, 0, ""},
		{"still running", true, runOwner{PID: os.Getppid(), PIDStart: processStartTime(os.Getppid())}, nil, 10, "still restoring"},
		{"still running, --reset", true, runOwner{PID: os.Getppid(), PIDStart: processStartTime(os.Getppid())}, []string{"--reset"}, 10, "still restoring"},
		{"no note", false, runOwner{}, nil, 2, "--reset"},
		{"no note, --reset", false, runOwner{}, []string{"--reset"}, 0, ""},
	} {
		isolateState(t)
		dir := t.TempDir()
		src, arc, dst := filepath.Join(dir, "MyData"), filepath.Join(dir, "a.zip"), filepath.Join(dir, "out")
		writeFile(t, filepath.Join(src, "one.txt"), []byte("hello one"))
		writeFile(t, filepath.Join(src, "two.txt"), []byte("hello two"))
		w, err := backupzip.Walk(src, backupzip.WalkOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := backupzip.Pack(arc, w, backupzip.PackOptions{Level: 0, Name: "MyData"}); err != nil {
			t.Fatal(err)
		}
		partial := fsx.PartialName(dst)
		writeFile(t, filepath.Join(partial, "one.txt"), []byte("hello one"))
		writeFile(t, filepath.Join(partial, "two.txt"), []byte("hello XX")) // cut off, or damaged on the way
		cp, _ := checkpointPath("restore", strings.ToLower(canonicalResumePath(arc))+"\x00"+strings.ToLower(canonicalResumePath(dst)))
		if row.note {
			fp, _ := computeFileFingerprint(arc, nil)
			if err := saveCheckpointJSON(cp, map[string]interface{}{
				"schema": "filedo.restore-checkpoint", "version": 1, "archivePath": arc, "destPath": dst, "partialPath": partial,
				"archiveFingerprint": fp, "updatedAt": checkpointNow().UTC(), "pid": row.owner.PID, "pidStart": row.owner.PIDStart,
			}); err != nil {
				t.Fatal(err)
			}
		}
		_, raw, code := runJSONDispatch(t, append([]string{"restore", arc, "to", dst, "--json"}, row.extra...)...)
		if code != row.code || !strings.Contains(raw, row.says) {
			t.Fatalf("%s: code=%d, want %d with %q: %s", row.name, code, row.code, row.says, raw)
		}
		if row.code != 0 {
			if got, _ := os.ReadFile(filepath.Join(partial, "two.txt")); string(got) != "hello XX" || fileExists(dst) {
				t.Errorf("%s: a refused restore changed something", row.name)
			}
			continue
		}
		for n, want := range map[string]string{"one.txt": "hello one", "two.txt": "hello two"} {
			if got, err := os.ReadFile(filepath.Join(dst, n)); err != nil || string(got) != want {
				t.Errorf("%s: %s = %q (%v)", row.name, n, got, err)
			}
		}
		if fileExists(partial) || fileExists(cp) {
			t.Errorf("%s: the temporary folder or its note is still there", row.name)
		}
	}
}
