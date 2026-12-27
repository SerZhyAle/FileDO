package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// runJSONDispatch executes one FileDO command line in-process with --json mode
// enabled, capturing the single answer line emitted by finishRun and returning
// the parsed machineAnswer plus the raw output and effective exit code.
func runJSONDispatch(t *testing.T, rawArgs ...string) (machineAnswer, string, int) {
	t.Helper()
	var buf bytes.Buffer
	savedMode := jsonOutputMode
	savedOut := jsonAnswerOut
	savedNoHist := noHistoryFlag
	savedInterrupt := globalInterruptHandler
	savedCopy := snapshotCopyFlags()
	savedDry := currentDryRun
	defer func() {
		jsonOutputMode = savedMode
		jsonAnswerOut = savedOut
		noHistoryFlag = savedNoHist
		globalInterruptHandler = savedInterrupt
		restoreCopyFlags(savedCopy)
		currentDryRun = savedDry
		resetRunOutcome()
	}()

	resetRunOutcome()
	// A dispatch stands for a process of its own: it starts with no remembered
	// password, or one test's "secret" would mask another test's file names.
	credentialValues.Lock()
	credentialValues.v = nil
	credentialValues.Unlock()
	globalInterruptHandler = NewInterruptHandler()
	noHistoryFlag = true
	restoreCopyFlags(copyFlagsSnapshot{})
	currentDryRun = DryRunOptions{}

	argv := append([]string{"filedo.exe"}, rawArgs...)
	args, _, _, _, _, jsonMode, jsonErr := extractGlobalFlags(argv)
	jsonOutputMode = jsonMode
	jsonAnswerOut = &buf

	hl := NewHistoryLogger(args)
	if jsonErr != nil {
		beginRun(runActs, "unknown", "", rawArgs)
		reportRunError(jsonErr, hl)
	} else if len(args) < 2 {
		_ = refuseUnsupportedJSON("filedo", rawArgs, "no operation given; run filedo commands --json to list commands and operations")
	} else {
		dispatchLine(args[1:], hl, false)
	}
	finishRun()

	exitCode := globalExitCode

	raw := buf.String()
	lines := strings.Split(strings.TrimRight(raw, "\r\n"), "\n")
	if raw == "" || len(lines) != 1 {
		t.Fatalf("args %v: expected exactly 1 JSON line, got %d line(s): %q", rawArgs, len(lines), raw)
	}
	var ans machineAnswer
	if err := json.Unmarshal([]byte(lines[0]), &ans); err != nil {
		t.Fatalf("args %v: invalid JSON line %q: %v", rawArgs, lines[0], err)
	}
	if ans.SchemaVersion != SchemaVersion {
		t.Errorf("args %v: schemaVersion=%d, want %d", rawArgs, ans.SchemaVersion, SchemaVersion)
	}
	if ans.ExitCode != exitCode {
		t.Errorf("args %v: json exitCode=%d != process exitCode=%d (raw=%s)", rawArgs, ans.ExitCode, exitCode, lines[0])
	}
	return ans, lines[0], exitCode
}

func TestJsonAnswer_ExtractGlobalFlags(t *testing.T) {
	savedNoHist := noHistoryFlag
	defer func() { noHistoryFlag = savedNoHist }()

	filtered, _, _, _, _, jm, jerr := extractGlobalFlags([]string{"filedo.exe", "copy", "a", "b", "--json"})
	if !jm || jerr != nil || len(filtered) != 4 {
		t.Fatalf("got mode=%v err=%v filtered=%v", jm, jerr, filtered)
	}

	filtered, _, _, _, _, jm, jerr = extractGlobalFlags([]string{"filedo.exe", "copy", "a", "b", "--json=false"})
	if jm || jerr != nil || len(filtered) != 4 {
		t.Fatalf("--json=false: got mode=%v err=%v filtered=%v", jm, jerr, filtered)
	}

	_, _, _, _, _, jm, jerr = extractGlobalFlags([]string{"filedo.exe", "copy", "a", "b", "--json=maybe"})
	if !jm || jerr == nil || failureExitCode(jerr) != 10 {
		t.Fatalf("--json=maybe: want mode=true exit 10, got mode=%v err=%v", jm, jerr)
	}

	filtered, _, _, _, _, jm, jerr = extractGlobalFlags([]string{"filedo.exe", "--", "--json"})
	if jm || jerr != nil || len(filtered) != 3 {
		t.Fatalf("after --: got mode=%v err=%v filtered=%v", jm, jerr, filtered)
	}
}

func TestJsonAnswer_CopyCountsAndKeptItems(t *testing.T) {
	tmp := t.TempDir()
	src := filepath.Join(tmp, "src")
	dst := filepath.Join(tmp, "dst")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "a.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "b.txt"), []byte("world!"), 0o644); err != nil {
		t.Fatal(err)
	}

	// First copy: 2 copied, 0 already there, 0 kept.
	ans, raw, code := runJSONDispatch(t, "copy", src, dst, "--json")
	if code != 0 || ans.Status != "done" || ans.Verdict != string(VerdictDone) {
		t.Fatalf("copy 1: code=%d status=%s raw=%s", code, ans.Status, raw)
	}
	if got := int(ans.Numbers["copiedFiles"].(float64)); got != 2 {
		t.Errorf("copiedFiles=%d, want 2 (%s)", got, raw)
	}
	if got := int(ans.Numbers["alreadyThereFiles"].(float64)); got != 0 {
		t.Errorf("alreadyThereFiles=%d, want 0 (%s)", got, raw)
	}
	if got := int(ans.Numbers["keptFiles"].(float64)); got != 0 {
		t.Errorf("keptFiles=%d, want 0 (%s)", got, raw)
	}

	// Second copy: both already there.
	ans2, raw2, code2 := runJSONDispatch(t, "copy", src, dst, "--json")
	if code2 != 0 || ans2.Status != "done" {
		t.Fatalf("copy 2: code=%d status=%s raw=%s", code2, ans2.Status, raw2)
	}
	if got := int(ans2.Numbers["alreadyThereFiles"].(float64)); got != 2 {
		t.Errorf("alreadyThereFiles=%d, want 2 (%s)", got, raw2)
	}

	// Modify dst/a.txt so it differs and gets kept (not overwritten).
	if err := os.WriteFile(filepath.Join(dst, "a.txt"), []byte("different content"), 0o644); err != nil {
		t.Fatal(err)
	}
	ans3, raw3, code3 := runJSONDispatch(t, "copy", src, dst, "--json")
	if code3 != 2 || ans3.Status != "not-proven" || ans3.Reason != "incomplete" {
		t.Fatalf("copy 3 (kept): code=%d status=%s reason=%s raw=%s", code3, ans3.Status, ans3.Reason, raw3)
	}
	if got := int(ans3.Numbers["keptFiles"].(float64)); got != 1 {
		t.Errorf("keptFiles=%d, want 1 (%s)", got, raw3)
	}
	if len(ans3.Items) != 1 || ans3.Items[0].Kind != "kept" {
		t.Errorf("items=%+v, want 1 kept item (%s)", ans3.Items, raw3)
	}
}

func TestJsonAnswer_CompareDiffersAndLeavesNoReportFile(t *testing.T) {
	tmp := t.TempDir()
	workDir := filepath.Join(tmp, "cwd")
	src := filepath.Join(tmp, "src")
	dst := filepath.Join(tmp, "dst")
	for _, d := range []string{workDir, src, dst} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.WriteFile(filepath.Join(src, "same.txt"), []byte("same"), 0o644)
	_ = os.WriteFile(filepath.Join(dst, "same.txt"), []byte("same"), 0o644)
	_ = os.WriteFile(filepath.Join(src, "only_src.txt"), []byte("123"), 0o644)
	_ = os.WriteFile(filepath.Join(dst, "only_dst.txt"), []byte("4567"), 0o644)

	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(workDir); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(origWD) }()

	// Strict compare on differing folders: exit 1, status defect, reason compare-differs, no log file.
	ans, raw, code := runJSONDispatch(t, "compare", src, dst, "--strict", "--json")
	if code != 1 || ans.Status != "defect" || ans.Verdict != string(VerdictFailed) || ans.Reason != "compare-differs" {
		t.Fatalf("compare strict: code=%d status=%s verdict=%s reason=%s raw=%s", code, ans.Status, ans.Verdict, ans.Reason, raw)
	}
	if got := int(ans.Numbers["onlyInSource"].(float64)); got != 1 {
		t.Errorf("onlyInSource=%d, want 1", got)
	}
	if got := int(ans.Numbers["onlyInTarget"].(float64)); got != 1 {
		t.Errorf("onlyInTarget=%d, want 1", got)
	}
	if len(ans.Items) < 2 {
		t.Errorf("expected differing items, got %+v", ans.Items)
	}
	entries, _ := os.ReadDir(workDir)
	if len(entries) != 0 {
		t.Fatalf("compare --strict --json left file(s) in cwd: %v", entries)
	}

	// Non-strict compare with --json also leaves no report file.
	ans2, _, code2 := runJSONDispatch(t, "compare", src, dst, "--json")
	if code2 != 0 || ans2.Status != "done" {
		t.Fatalf("compare non-strict: code=%d status=%s", code2, ans2.Status)
	}
	entries, _ = os.ReadDir(workDir)
	if len(entries) != 0 {
		t.Fatalf("compare --json left file(s) in cwd: %v", entries)
	}

	// Compare del without --yes refuses with --yes named and deletes nothing.
	ans3, raw3, code3 := runJSONDispatch(t, "compare", src, dst, "del", "source", "--json")
	if code3 != 10 || ans3.Status != "refused" || ans3.Reason != reasonNeedsConfirmation || !strings.Contains(ans3.Message, "--yes") {
		t.Fatalf("compare del without --yes: code=%d status=%s reason=%s msg=%q raw=%s", code3, ans3.Status, ans3.Reason, ans3.Message, raw3)
	}
	if _, err := os.Stat(filepath.Join(src, "same.txt")); err != nil {
		t.Fatalf("compare del deleted file despite refusal: %v", err)
	}
}

func TestJsonAnswer_PromptRefusalsLeaveTargetUntouched(t *testing.T) {
	t.Setenv("FILEDO_AUTO_CONFIRM", "")
	tmp := t.TempDir()

	// 1. Folder wipe without --yes: refused, exit 10, names --yes, nothing deleted.
	wipeDir := filepath.Join(tmp, "wipe_me")
	if err := os.MkdirAll(wipeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	keepFile := filepath.Join(wipeDir, "keep.txt")
	if err := os.WriteFile(keepFile, []byte("precious"), 0o644); err != nil {
		t.Fatal(err)
	}
	ans, raw, code := runJSONDispatch(t, wipeDir, "wipe", "--json")
	if code != 10 || ans.Status != "refused" || ans.Reason != reasonNeedsConfirmation || !strings.Contains(ans.Message, "--yes") {
		t.Fatalf("folder wipe refusal: code=%d status=%s reason=%s msg=%q raw=%s", code, ans.Status, ans.Reason, ans.Message, raw)
	}
	if _, err := os.Stat(keepFile); err != nil {
		t.Fatalf("folder wipe deleted file despite refusal: %v", err)
	}

	// 2. Single file wipe without --yes: refused, exit 10, names --yes.
	ansF, rawF, codeF := runJSONDispatch(t, keepFile, "wipe", "--json")
	if codeF != 10 || ansF.Status != "refused" || ansF.Reason != reasonNeedsConfirmation || !strings.Contains(ansF.Message, "--yes") {
		t.Fatalf("file wipe refusal: code=%d status=%s reason=%s msg=%q raw=%s", codeF, ansF.Status, ansF.Reason, ansF.Message, rawF)
	}
	if _, err := os.Stat(keepFile); err != nil {
		t.Fatalf("file wipe deleted file despite refusal: %v", err)
	}

	// 3. Dangerous target wipe even WITH --force: refused exit 12, reason needs-person (invariant 9).
	ansD, rawD, codeD := runJSONDispatch(t, `C:\`, "wipe", "--force", "--json")
	if codeD != 12 || ansD.Status != "refused" || ansD.Reason != reasonNeedsPerson {
		t.Fatalf("dangerous wipe refusal: code=%d status=%s reason=%s raw=%s", codeD, ansD.Status, ansD.Reason, rawD)
	}

	// 4. Folder wipe WITH --yes succeeds and reports counts.
	ansOK, rawOK, codeOK := runJSONDispatch(t, wipeDir, "wipe", "--yes", "--json")
	if codeOK != 0 || ansOK.Status != "done" || int(ansOK.Numbers["deletedEntries"].(float64)) != 1 {
		t.Fatalf("folder wipe --yes: code=%d status=%s raw=%s", codeOK, ansOK.Status, rawOK)
	}
	if _, err := os.Stat(keepFile); !os.IsNotExist(err) {
		t.Fatalf("expected file removed after wipe --yes")
	}

	// 5. clean without --yes when a FileDO test file exists: refused naming --yes.
	cleanDir := filepath.Join(tmp, "clean_me")
	_ = os.MkdirAll(cleanDir, 0o755)
	testFile := filepath.Join(cleanDir, "FILL_00001_00000000.tmp")
	_ = os.WriteFile(testFile, []byte(tfHeaderPrefix+" test\n"), 0o644)
	ansC, rawC, codeC := runJSONDispatch(t, cleanDir, "clean", "--json")
	if codeC != 10 || ansC.Status != "refused" || ansC.Reason != reasonNeedsConfirmation || !strings.Contains(ansC.Message, "--yes") {
		t.Fatalf("clean refusal: code=%d status=%s reason=%s msg=%q raw=%s", codeC, ansC.Status, ansC.Reason, ansC.Message, rawC)
	}
	if _, err := os.Stat(testFile); err != nil {
		t.Fatalf("clean removed file despite refusal: %v", err)
	}

	// 6. fdsec without credential: refused, keeps unified exit 10, names pe:.
	secFile := filepath.Join(tmp, "doc.txt")
	_ = os.WriteFile(secFile, []byte("secret"), 0o644)
	ansS, rawS, codeS := runJSONDispatch(t, secFile, "secure", "--json")
	if codeS != fdsecExitUsage || ansS.Status != "refused" || ansS.Reason != reasonNeedsConfirmation || !strings.Contains(ansS.Message, "pe:") {
		t.Fatalf("fdsec missing cred refusal: code=%d status=%s reason=%s msg=%q raw=%s", codeS, ansS.Status, ansS.Reason, ansS.Message, rawS)
	}
}

func TestJsonAnswer_InfoAndUnknownOptionRefusal(t *testing.T) {
	tmp := t.TempDir()
	f := filepath.Join(tmp, "sample.txt")
	if err := os.WriteFile(f, []byte("abcdef"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Folder info --json
	ans, raw, code := runJSONDispatch(t, tmp, "info", "--json")
	if code != 0 || ans.Status != "done" || ans.Data["type"] != "folder" {
		t.Fatalf("folder info --json: code=%d status=%s data=%v raw=%s", code, ans.Status, ans.Data, raw)
	}
	if int(ans.Numbers["fileCount"].(float64)) != 1 {
		t.Errorf("folder info fileCount=%v, want 1", ans.Numbers["fileCount"])
	}

	// File info --json
	ansF, rawF, codeF := runJSONDispatch(t, f, "info", "--json")
	if codeF != 0 || ansF.Status != "done" || ansF.Data["type"] != "file" || int(ansF.Numbers["sizeBytes"].(float64)) != 6 {
		t.Fatalf("file info --json: code=%d status=%s raw=%s", codeF, ansF.Status, rawF)
	}

	// Unknown trailing option on info is refused instead of ignored.
	ansBad, rawBad, codeBad := runJSONDispatch(t, tmp, "info", "--bogus", "--json")
	if codeBad != 10 || ansBad.Status != "refused" || ansBad.Reason != reasonBadArgument {
		t.Fatalf("folder info --bogus: code=%d status=%s reason=%s raw=%s", codeBad, ansBad.Status, ansBad.Reason, rawBad)
	}
}

func TestJsonAnswer_UnsupportedOperationsRefuse(t *testing.T) {
	launched := 0
	savedLauncher := uiLauncher
	uiLauncher = func(args ...string) error { launched++; return nil }
	defer func() { uiLauncher = savedLauncher }()

	for _, args := range [][]string{
		{"--json"},
		{"ui", "--json"},
		{"dm", "--json"},
	} {
		ans, raw, code := runJSONDispatch(t, args...)
		if code != 10 || ans.Status != "refused" || ans.Reason != reasonUnsupportedJSON {
			t.Errorf("args %v: code=%d status=%s reason=%s raw=%s", args, code, ans.Status, ans.Reason, raw)
		}
	}
	if launched != 0 {
		t.Fatalf("uiLauncher called %d times on refused --json calls", launched)
	}
}

func TestJsonAnswer_ItemsCappedWithMoreCount(t *testing.T) {
	var buf bytes.Buffer
	savedMode, savedOut := jsonOutputMode, jsonAnswerOut
	defer func() {
		jsonOutputMode, jsonAnswerOut = savedMode, savedOut
		resetRunOutcome()
	}()
	resetRunOutcome()
	jsonOutputMode = true
	jsonAnswerOut = &buf

	beginRun(runActs, "copy", "src", []string{"copy", "src", "dst", "--json"})
	for i := 0; i < 25; i++ {
		runItem("skipped", fmt.Sprintf("file_%02d.txt", i), "kept")
	}
	runFailure(fmt.Errorf("25 files skipped"))
	finishRun()

	var ans machineAnswer
	if err := json.Unmarshal(bytes.TrimSpace(buf.Bytes()), &ans); err != nil {
		t.Fatalf("unmarshal: %v (%s)", err, buf.String())
	}
	if len(ans.Items) != maxOutcomeItems || ans.MoreItems != 5 {
		t.Fatalf("got %d items + moreItems=%d, want %d + 5", len(ans.Items), ans.MoreItems, maxOutcomeItems)
	}
}

func TestJsonAnswer_CommandsManifestListsOperations(t *testing.T) {
	h := newAppCmdHarness(t, testPipePath(t))
	if code := runAppCmd(t, "commands", "--json"); code != 0 {
		t.Fatalf("commands --json exit %d", code)
	}
	var m appCmdManifest
	if err := json.Unmarshal(h.out.Bytes(), &m); err != nil {
		t.Fatalf("unmarshal manifest: %v", err)
	}
	seen := map[string]appCmdFamilyOp{}
	for _, fam := range m.Families {
		for _, op := range fam.Operations {
			seen[op.Name] = op
		}
	}
	for _, want := range []string{"info", "copy", "compare", "check", "check-duplicates", "backup", "restore", "wipe", "rehash", "secure", "unsecure", "vd new", "vd status"} {
		op, ok := seen[want]
		if !ok {
			t.Errorf("manifest families[].operations missing %q", want)
			continue
		}
		if !op.SupportsJSON || op.Synopsis == "" || len(op.Options) == 0 {
			t.Errorf("operation %q incomplete: %+v", want, op)
		}
	}

	h.out.Reset()
	if code := runAppCmd(t, "commands"); code != 0 {
		t.Fatalf("commands exit %d", code)
	}
	plain := h.out.String()
	for _, want := range []string{"copy", "compare", "backup", "restore", "wipe", "secure", "vd status"} {
		if !strings.Contains(plain, want) {
			t.Errorf("plain `filedo commands` omitted %q", want)
		}
	}
}

func TestJsonAnswer_WipeConfirmationsAndDangerousTarget(t *testing.T) {
	tmp := t.TempDir()
	f := filepath.Join(tmp, "item.txt")
	if err := os.WriteFile(f, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}

	ans, raw, code := runJSONDispatch(t, f, "wipe", "--json")
	if code != 10 || ans.Command != "wipe" || ans.Verdict != "Not proven" || ans.Status != "refused" || ans.Reason != reasonNeedsConfirmation || ans.ExitCode != 10 {
		t.Fatalf("wipe without --yes in --json: code=%d ans=%+v raw=%s", code, ans, raw)
	}

	lad := filepath.Join(tmp, "lad")
	protected := filepath.Join(lad, "FileDO", "sub")
	if err := os.MkdirAll(protected, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LOCALAPPDATA", lad)

	ansD, rawD, codeD := runJSONDispatch(t, "folder", protected, "wipe", "--force", "--json")
	if codeD != 12 || ansD.Command != "wipe" || ansD.Verdict != "Not proven" || ansD.Status != "refused" || ansD.Reason != reasonNeedsPerson || ansD.ExitCode != 12 {
		t.Fatalf("dangerous wipe --force --json: code=%d ans=%+v raw=%s", codeD, ansD, rawD)
	}
}

func TestJsonAnswer_ContainerCodesAndFallbackCommand(t *testing.T) {
	for _, tc := range []struct {
		code       int
		verdict    Verdict
		wantStatus string
		wantReason string
	}{
		// The console answer's closed status words are done, defect, not-proven,
		// refused and stopped (FILEDO-0297); "failed" and "busy" belong to the
		// window program's answers.
		{20, VerdictFailed, "defect", reasonCredentialOrTamper},
		{21, VerdictFailed, "defect", reasonDamaged},
		{22, VerdictNotProven, "not-proven", reasonUnsupported},
		{23, VerdictNotProven, "not-proven", reasonTransportUnavailable},
		{24, VerdictNotProven, "not-proven", reasonContainerBusy},
	} {
		status, reason := machineStatusAndReason(tc.verdict, tc.code, "", "", false)
		if status != tc.wantStatus || reason != tc.wantReason {
			t.Errorf("code %d (%s): got (%q, %q), want (%q, %q)", tc.code, tc.verdict, status, reason, tc.wantStatus, tc.wantReason)
		}
	}

	var buf bytes.Buffer
	savedMode, savedOut := jsonOutputMode, jsonAnswerOut
	defer func() { jsonOutputMode, jsonAnswerOut = savedMode, savedOut }()
	jsonOutputMode = true
	jsonAnswerOut = &buf

	emitMachineAnswer("", VerdictNotProven, 11, "", "target-missing", "missing", nil, nil, 0, nil, nil, nil)
	var ans machineAnswer
	if err := json.Unmarshal(bytes.TrimSpace(buf.Bytes()), &ans); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if ans.Command != "unknown" || ans.Verdict != "Not proven" || ans.ExitCode != 11 || ans.Status != "not-proven" || ans.Reason != "target-missing" {
		t.Fatalf("unexpected machineAnswer: %+v", ans)
	}
}

func TestJsonAnswer_TimingAndReadOnlyOmitsUndoAndArtifacts(t *testing.T) {
	tmp := t.TempDir()
	f := filepath.Join(tmp, "sample.txt")
	if err := os.WriteFile(f, []byte("hello world"), 0o644); err != nil {
		t.Fatal(err)
	}

	ans, raw, code := runJSONDispatch(t, tmp, "info", "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("info --json: code=%d status=%s raw=%s", code, ans.Status, raw)
	}
	if !strings.Contains(raw, `"elapsedMs":`) {
		t.Errorf("info --json omitted elapsedMs field: %s", raw)
	}
	if ans.ElapsedMs < 0 {
		t.Errorf("elapsedMs=%d, want >= 0", ans.ElapsedMs)
	}
	if _, err := time.Parse(time.RFC3339Nano, ans.StartedAt); err != nil {
		t.Errorf("invalid startedAt %q: %v", ans.StartedAt, err)
	}
	if _, err := time.Parse(time.RFC3339Nano, ans.FinishedAt); err != nil {
		t.Errorf("invalid finishedAt %q: %v", ans.FinishedAt, err)
	}
	if ans.Undo != nil || strings.Contains(raw, `"undo":`) {
		t.Errorf("read-only info must omit undo: %s", raw)
	}
	if len(ans.Artifacts) > 0 || strings.Contains(raw, `"artifacts":`) {
		t.Errorf("read-only info must omit artifacts: %s", raw)
	}

	ansList, rawList, codeList := runJSONDispatch(t, "list", tmp, "--json")
	if codeList != 0 || ansList.Status != "done" {
		t.Fatalf("list --json: code=%d status=%s raw=%s", codeList, ansList.Status, rawList)
	}
	if !strings.Contains(rawList, `"elapsedMs":`) || ansList.Undo != nil || strings.Contains(rawList, `"undo":`) {
		t.Errorf("list --json must include elapsedMs and omit undo: %s", rawList)
	}

	// Early failure still reports timing and guidance without fake artifacts or undo.
	ansBad, rawBad, codeBad := runJSONDispatch(t, tmp, "info", "--bogus", "--json")
	if codeBad != 10 || ansBad.Status != "refused" {
		t.Fatalf("info --bogus: code=%d status=%s raw=%s", codeBad, ansBad.Status, rawBad)
	}
	if !strings.Contains(rawBad, `"elapsedMs":`) || ansBad.Undo != nil || len(ansBad.Artifacts) > 0 {
		t.Errorf("early failure must include timing and no fake artifacts/undo: %s", rawBad)
	}
	if ansBad.Next == nil || ansBad.Next.SuggestedCommand != "filedo commands --json" {
		t.Errorf("early bad-argument failure missing next guidance: %+v (%s)", ansBad.Next, rawBad)
	}
}

func TestJsonAnswer_BackupAndRestoreArtifactsAndDisposition(t *testing.T) {
	t.Setenv("FILEDO_STATE_DIR", t.TempDir())
	newFakeRecycleBackend(t)
	tmp := t.TempDir()
	src := filepath.Join(tmp, "project")
	outDir := filepath.Join(tmp, "backups")
	restoreKeep := filepath.Join(tmp, "restored_keep")
	restoreDel := filepath.Join(tmp, "restored_del")
	for _, d := range []string{src, outDir, restoreKeep, restoreDel} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(src, "notes.txt"), []byte("backup payload data"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Auto-named backup returns created archive path and elapsedMs.
	ansBk, rawBk, codeBk := runJSONDispatch(t, "backup", src, "to", outDir, "--json")
	if codeBk != 0 || ansBk.Status != "done" {
		t.Fatalf("backup --json: code=%d status=%s raw=%s", codeBk, ansBk.Status, rawBk)
	}
	archivePath := ansBk.Artifacts["archive"]
	if archivePath == "" {
		t.Fatalf("backup --json missing artifacts.archive: %s", rawBk)
	}
	if _, err := os.Stat(archivePath); err != nil {
		t.Fatalf("artifacts.archive %q does not exist: %v", archivePath, err)
	}
	if !strings.Contains(rawBk, `"elapsedMs":`) || ansBk.Undo != nil {
		t.Errorf("backup --json timing/undo unexpected: %s", rawBk)
	}

	// Restore keeping source archive reports restored folder path and disposition=kept.
	ansKeep, rawKeep, codeKeep := runJSONDispatch(t, "restore", archivePath, "to", restoreKeep, "--json")
	if codeKeep != 0 || ansKeep.Status != "done" {
		t.Fatalf("restore keep --json: code=%d status=%s raw=%s", codeKeep, ansKeep.Status, rawKeep)
	}
	restoredPath := ansKeep.Artifacts["restored"]
	if restoredPath == "" {
		t.Fatalf("restore --json missing artifacts.restored: %s", rawKeep)
	}
	if _, err := os.Stat(filepath.Join(restoredPath, "notes.txt")); err != nil {
		t.Fatalf("restored file missing under %q: %v", restoredPath, err)
	}
	if ansKeep.Data["sourceArchiveDisposition"] != "kept" || ansKeep.Data["sourceArchiveRemoved"] != false {
		t.Errorf("restore keep disposition mismatch: %+v (%s)", ansKeep.Data, rawKeep)
	}
	if ansKeep.Undo == nil || !ansKeep.Undo.Available || ansKeep.Undo.Storage != "in-place" || ansKeep.Undo.RunID <= 0 {
		t.Errorf("restore keep undo=%+v, want available=true storage=in-place (%s)", ansKeep.Undo, rawKeep)
	}

	// Restore with --permanent disables undo explicitly.
	restorePerm := filepath.Join(tmp, "restored_perm")
	if err := os.MkdirAll(restorePerm, 0o755); err != nil {
		t.Fatal(err)
	}
	ansPerm, rawPerm, codePerm := runJSONDispatch(t, "restore", archivePath, "to", restorePerm, "--permanent", "--json")
	if codePerm != 0 || ansPerm.Status != "done" {
		t.Fatalf("restore --permanent --json: code=%d status=%s raw=%s", codePerm, ansPerm.Status, rawPerm)
	}
	if ansPerm.Undo == nil || ansPerm.Undo.Available || ansPerm.Undo.Storage != "none" {
		t.Errorf("restore --permanent undo=%+v, want available=false storage=none (%s)", ansPerm.Undo, rawPerm)
	}

	// Restore with del y removes source archive via Recycle Bin and reports undo available.
	ansDel, rawDel, codeDel := runJSONDispatch(t, "restore", archivePath, "to", restoreDel, "del", "y", "--json")
	if codeDel != 0 || ansDel.Status != "done" {
		t.Fatalf("restore del --json: code=%d status=%s raw=%s", codeDel, ansDel.Status, rawDel)
	}
	if ansDel.Artifacts["restored"] == "" {
		t.Fatalf("restore del missing artifacts.restored: %s", rawDel)
	}
	if ansDel.Data["sourceArchiveDisposition"] != "removed" || ansDel.Data["sourceArchiveRemoved"] != true || ansDel.Data["artifactsRemaining"] != false {
		t.Errorf("restore del disposition mismatch: %+v (%s)", ansDel.Data, rawDel)
	}
	if got, ok := ansDel.Numbers["freedBytes"].(float64); !ok || got <= 0 {
		t.Errorf("restore del freedBytes=%v, want > 0 (%s)", ansDel.Numbers["freedBytes"], rawDel)
	}
	if ansDel.Undo == nil || !ansDel.Undo.Available || ansDel.Undo.Storage != "recycle-bin" || ansDel.Undo.RunID <= 0 {
		t.Errorf("restore del undo=%+v, want available=true storage=recycle-bin (%s)", ansDel.Undo, rawDel)
	}
}

func TestJsonAnswer_CopyKeptHintAndDestinationArtifact(t *testing.T) {
	tmp := t.TempDir()
	src := filepath.Join(tmp, "src")
	dst := filepath.Join(tmp, "dst")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "a.txt"), []byte("alpha"), 0o644); err != nil {
		t.Fatal(err)
	}

	ans1, raw1, code1 := runJSONDispatch(t, "copy", src, dst, "--json")
	if code1 != 0 || ans1.Status != "done" {
		t.Fatalf("copy 1: code=%d status=%s raw=%s", code1, ans1.Status, raw1)
	}
	if ans1.Artifacts["destination"] == "" {
		t.Errorf("copy 1 missing artifacts.destination: %s", raw1)
	}

	if err := os.WriteFile(filepath.Join(dst, "a.txt"), []byte("changed target content"), 0o644); err != nil {
		t.Fatal(err)
	}
	ans2, raw2, code2 := runJSONDispatch(t, "copy", src, dst, "--json")
	if code2 != 2 || ans2.Status != "not-proven" || ans2.Reason != "incomplete" {
		t.Fatalf("copy kept: code=%d status=%s reason=%s raw=%s", code2, ans2.Status, ans2.Reason, raw2)
	}
	if !strings.Contains(raw2, `"elapsedMs":`) {
		t.Errorf("copy kept missing elapsedMs: %s", raw2)
	}
	if ans2.Next == nil || ans2.Next.AllowOption != "replace" {
		t.Fatalf("copy kept missing next.allowOption=replace: %+v (%s)", ans2.Next, raw2)
	}
}

func TestJsonAnswer_UndoDescriptorsAndFreedBytes(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("FILEDO_STATE_DIR", filepath.Join(tmp, "state"))

	// 1. Move on same volume produces undoable descriptor with runId and command.
	mvSrc := filepath.Join(tmp, "move_src.txt")
	mvDstDir := filepath.Join(tmp, "move_dst")
	if err := os.MkdirAll(mvDstDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mvSrc, []byte("move me"), 0o644); err != nil {
		t.Fatal(err)
	}
	ansMv, rawMv, codeMv := runJSONDispatch(t, "move", mvSrc, mvDstDir, "--yes", "--json")
	if codeMv != 0 || ansMv.Status != "done" {
		t.Fatalf("move --json: code=%d status=%s raw=%s", codeMv, ansMv.Status, rawMv)
	}
	if ansMv.Undo == nil || !ansMv.Undo.Available || ansMv.Undo.RunID <= 0 || ansMv.Undo.Command != fmt.Sprintf("filedo undo %d", ansMv.Undo.RunID) {
		t.Fatalf("move undo descriptor unexpected: %+v (%s)", ansMv.Undo, rawMv)
	}
	if ansMv.Artifacts["destination"] == "" {
		t.Errorf("move missing artifacts.destination: %s", rawMv)
	}

	// 2. Permanent delete explicitly states undo unavailable and reports freedBytes.
	delFile := filepath.Join(tmp, "perm_del.txt")
	if err := os.WriteFile(delFile, []byte("0123456789"), 0o644); err != nil {
		t.Fatal(err)
	}
	ansDel, rawDel, codeDel := runJSONDispatch(t, "delete", delFile, "--permanent", "--yes", "--json")
	if codeDel != 0 || ansDel.Status != "done" {
		t.Fatalf("delete --permanent --json: code=%d status=%s raw=%s", codeDel, ansDel.Status, rawDel)
	}
	if ansDel.Undo == nil || ansDel.Undo.Available || ansDel.Undo.Storage != "none" || ansDel.Undo.RunID != 0 || ansDel.Undo.Command != "" {
		t.Errorf("permanent delete undo unexpected: %+v (%s)", ansDel.Undo, rawDel)
	}
	if got, ok := ansDel.Numbers["freedBytes"].(float64); !ok || int64(got) != 10 {
		t.Errorf("permanent delete freedBytes=%v, want 10 (%s)", ansDel.Numbers["freedBytes"], rawDel)
	}

	// 3. Folder wipe reports freedBytes, artifactsRemaining=false, and undo unavailable.
	wipeDir := filepath.Join(tmp, "wipe_dir")
	if err := os.MkdirAll(wipeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wipeDir, "a.bin"), []byte("123456"), 0o644); err != nil {
		t.Fatal(err)
	}
	ansWipe, rawWipe, codeWipe := runJSONDispatch(t, wipeDir, "wipe", "--yes", "--json")
	if codeWipe != 0 || ansWipe.Status != "done" {
		t.Fatalf("wipe --yes --json: code=%d status=%s raw=%s", codeWipe, ansWipe.Status, rawWipe)
	}
	if got, ok := ansWipe.Numbers["freedBytes"].(float64); !ok || int64(got) != 6 {
		t.Errorf("wipe freedBytes=%v, want 6 (%s)", ansWipe.Numbers["freedBytes"], rawWipe)
	}
	if ansWipe.Data["artifactsRemaining"] != false {
		t.Errorf("wipe artifactsRemaining=%v, want false (%s)", ansWipe.Data["artifactsRemaining"], rawWipe)
	}
	if ansWipe.Undo == nil || ansWipe.Undo.Available || ansWipe.Undo.Storage != "none" {
		t.Errorf("wipe undo unexpected: %+v (%s)", ansWipe.Undo, rawWipe)
	}

	// 4. Clean reports freedBytes and artifactsRemaining; empty clean omits undo.
	cleanDir := filepath.Join(tmp, "clean_dir")
	if err := os.MkdirAll(cleanDir, 0o755); err != nil {
		t.Fatal(err)
	}
	testFile := filepath.Join(cleanDir, "FILL_00001_00000000.tmp")
	payload := []byte(tfHeaderPrefix + " test payload\n")
	if err := os.WriteFile(testFile, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	ansClean, rawClean, codeClean := runJSONDispatch(t, cleanDir, "clean", "--yes", "--json")
	if codeClean != 0 || ansClean.Status != "done" {
		t.Fatalf("clean --yes --json: code=%d status=%s raw=%s", codeClean, ansClean.Status, rawClean)
	}
	if got, ok := ansClean.Numbers["freedBytes"].(float64); !ok || int64(got) != int64(len(payload)) {
		t.Errorf("clean freedBytes=%v, want %d (%s)", ansClean.Numbers["freedBytes"], len(payload), rawClean)
	}
	if ansClean.Data["artifactsRemaining"] != false || ansClean.Undo == nil || ansClean.Undo.Available {
		t.Errorf("clean remaining/undo unexpected: %s", rawClean)
	}

	ansCleanEmpty, rawCleanEmpty, codeCleanEmpty := runJSONDispatch(t, cleanDir, "clean", "--yes", "--json")
	if codeCleanEmpty != 0 || ansCleanEmpty.Status != "done" {
		t.Fatalf("empty clean: code=%d status=%s raw=%s", codeCleanEmpty, ansCleanEmpty.Status, rawCleanEmpty)
	}
	if ansCleanEmpty.Undo != nil {
		t.Errorf("empty clean must omit undo: %s", rawCleanEmpty)
	}
}

func TestJsonAnswer_DryRunHashManifestAndRefusalHints(t *testing.T) {
	tmp := t.TempDir()
	txtFile := filepath.Join(tmp, "doc.txt")
	if err := os.WriteFile(txtFile, []byte("hello old world\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Dry run replace-text includes timing and omits undo and artifacts.
	oldText := filepath.Join(tmp, "old.frag")
	newText := filepath.Join(tmp, "new.frag")
	for p, body := range map[string]string{oldText: "old", newText: "new"} {
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ansDry, rawDry, codeDry := runJSONDispatch(t, "replace-text", txtFile, "--old-file", oldText, "--new-file", newText, "--dry-run", "--json")
	if codeDry != 0 || ansDry.Status != "done" {
		t.Fatalf("replace-text --dry-run: code=%d status=%s raw=%s", codeDry, ansDry.Status, rawDry)
	}
	if got, err := os.ReadFile(txtFile); err != nil || string(got) != "hello old world\n" {
		t.Fatalf("replace-text --dry-run changed the file: %q (%v)", got, err)
	}
	if !strings.Contains(rawDry, `"elapsedMs":`) || ansDry.Undo != nil || len(ansDry.Artifacts) > 0 {
		t.Errorf("dry-run must include elapsedMs and omit undo/artifacts: %s", rawDry)
	}

	// Hash --write records artifacts.manifest; re-running without --force returns next.allowOption=--force.
	manifestPath := filepath.Join(tmp, "sums.sha256")
	ansHash, rawHash, codeHash := runJSONDispatch(t, "hash", txtFile, "--write", manifestPath, "--json")
	if codeHash != 0 || ansHash.Status != "done" {
		t.Fatalf("hash --write: code=%d status=%s raw=%s", codeHash, ansHash.Status, rawHash)
	}
	if ansHash.Artifacts["manifest"] == "" {
		t.Errorf("hash --write missing artifacts.manifest: %s", rawHash)
	}
	ansHashDup, rawHashDup, codeHashDup := runJSONDispatch(t, "hash", txtFile, "--write", manifestPath, "--json")
	if codeHashDup != 10 || ansHashDup.Status != "refused" {
		t.Fatalf("hash --write existing: code=%d status=%s raw=%s", codeHashDup, ansHashDup.Status, rawHashDup)
	}
	if ansHashDup.Next == nil || ansHashDup.Next.AllowOption != "--force" {
		t.Errorf("hash --write existing missing next.allowOption=--force: %+v (%s)", ansHashDup.Next, rawHashDup)
	}

	// Refused wipe names --yes in next.allowOption; dangerous wipe names no allowOption but gives a hint.
	ansWipeRef, rawWipeRef, codeWipeRef := runJSONDispatch(t, txtFile, "wipe", "--json")
	if codeWipeRef != 10 || ansWipeRef.Next == nil || ansWipeRef.Next.AllowOption != "--yes" || ansWipeRef.Undo != nil {
		t.Errorf("wipe refusal next/undo unexpected: next=%+v undo=%+v (%s)", ansWipeRef.Next, ansWipeRef.Undo, rawWipeRef)
	}
	ansDanger, rawDanger, codeDanger := runJSONDispatch(t, `C:\`, "wipe", "--force", "--json")
	if codeDanger != 12 || ansDanger.Next == nil || ansDanger.Next.AllowOption != "" || ansDanger.Next.Hint == "" || ansDanger.Undo != nil {
		t.Errorf("dangerous wipe next/undo unexpected: next=%+v undo=%+v (%s)", ansDanger.Next, ansDanger.Undo, rawDanger)
	}

	// Refused fdsec without credential names pe:<VAR> in next.allowOption.
	ansSecRef, rawSecRef, codeSecRef := runJSONDispatch(t, txtFile, "secure", "--json")
	if codeSecRef != fdsecExitUsage || ansSecRef.Next == nil || ansSecRef.Next.AllowOption != "pe:<VAR>" {
		t.Errorf("fdsec missing cred next unexpected: next=%+v (%s)", ansSecRef.Next, rawSecRef)
	}
}

func TestJsonAnswer_FdsecStructuredResults(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("FILEDO_STATE_DIR", filepath.Join(tmp, "state"))
	newFakeRecycleBackend(t)
	t.Setenv("FILEDO_FDSEC_REVEAL_ROOT", filepath.Join(tmp, "reveal"))
	t.Setenv("FILEDO_FDSEC_NO_LAUNCH", "1")
	t.Setenv("FILEDO_FDSEC_PACKAGED_MENU", "0")
	t.Setenv("FILEDO_FDSEC_AS_PACKAGED", "")
	t.Setenv("FILEDO_FDSEC_REG_ROOT", `Software\FileDO_Test_JsonAnswer_314`)
	t.Setenv("FILEDO_TEST_CRED_314", "pass-314-secret")
	t.Setenv("FILEDO_TEST_WRONG_314", "wrong-pass-314")

	// 1. Single-file secure, verify, wrong-password verify, reveal, and unsecure del.
	secretName := "classified_budget_314.txt"
	srcFile := filepath.Join(tmp, secretName)
	payload := []byte("confidential financial ledger 2026")
	if err := os.WriteFile(srcFile, payload, 0o644); err != nil {
		t.Fatal(err)
	}

	ansSec, rawSec, codeSec := runJSONDispatch(t, srcFile, "secure", "pe:FILEDO_TEST_CRED_314", "--json")
	if codeSec != 0 || ansSec.Status != "done" {
		t.Fatalf("secure --json: code=%d status=%s raw=%s", codeSec, ansSec.Status, rawSec)
	}
	containerPath, _ := ansSec.Data["container"].(string)
	if containerPath == "" || ansSec.Artifacts["container"] != containerPath {
		t.Fatalf("secure missing container path: data=%+v artifacts=%+v raw=%s", ansSec.Data, ansSec.Artifacts, rawSec)
	}
	if ansSec.Data["originalDisposition"] != "kept" || ansSec.Data["isTree"] != false {
		t.Errorf("secure disposition/isTree mismatch: %+v (%s)", ansSec.Data, rawSec)
	}
	if got, ok := ansSec.Numbers["containerBytes"].(float64); !ok || got <= 0 {
		t.Errorf("secure containerBytes=%v, want > 0 (%s)", ansSec.Numbers["containerBytes"], rawSec)
	}
	if got, ok := ansSec.Numbers["entries"].(float64); !ok || int(got) != 1 {
		t.Errorf("secure entries=%v, want 1 (%s)", ansSec.Numbers["entries"], rawSec)
	}

	// Verify returns suite, formatVersion, containerBytes, chunksVerified, entries and never leaks sealed filename.
	ansVfy, rawVfy, codeVfy := runJSONDispatch(t, "fdsec", "verify", containerPath, "pe:FILEDO_TEST_CRED_314", "--json")
	if codeVfy != 0 || ansVfy.Status != "done" || ansVfy.Verdict != string(VerdictPassed) {
		t.Fatalf("fdsec verify --json: code=%d status=%s verdict=%s raw=%s", codeVfy, ansVfy.Status, ansVfy.Verdict, rawVfy)
	}
	if ansVfy.Data["verified"] != true || int(ansVfy.Numbers["chunksVerified"].(float64)) < 1 || int(ansVfy.Numbers["entries"].(float64)) != 1 {
		t.Errorf("fdsec verify fields unexpected: numbers=%+v data=%+v (%s)", ansVfy.Numbers, ansVfy.Data, rawVfy)
	}
	if strings.Contains(rawVfy, secretName) {
		t.Errorf("fdsec verify leaked sealed filename in JSON: %s", rawVfy)
	}

	// Wrong password keeps unified exit code 20 and never leaks sealed filename.
	ansBad, rawBad, codeBad := runJSONDispatch(t, "fdsec", "verify", containerPath, "pe:FILEDO_TEST_WRONG_314", "--json")
	if codeBad != fdsecExitCredentialOrTamper || strings.Contains(rawBad, secretName) {
		t.Fatalf("fdsec verify wrong pass: code=%d raw=%s", codeBad, rawBad)
	}
	_ = ansBad

	// Reveal -keep with FILEDO_FDSEC_NO_LAUNCH=1 returns sandboxStatus, launched and never leaks sealed filename.
	ansRev, rawRev, codeRev := runJSONDispatch(t, containerPath, "reveal", "-keep", "pe:FILEDO_TEST_CRED_314", "--json")
	if codeRev != 0 || ansRev.Status != "done" {
		t.Fatalf("reveal --json: code=%d status=%s raw=%s", codeRev, ansRev.Status, rawRev)
	}
	if ansRev.Data["sandboxStatus"] != "kept" || ansRev.Data["launched"] != true || ansRev.Data["sandboxPath"] == "" {
		t.Errorf("reveal fields unexpected: %+v (%s)", ansRev.Data, rawRev)
	}
	if strings.Contains(rawRev, secretName) {
		t.Errorf("reveal leaked sealed filename in JSON: %s", rawRev)
	}

	// Unsecure to destination with del -y reports restored path, entry count, and containerDisposition=removed.
	outDir := filepath.Join(tmp, "restored")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	ansUns, rawUns, codeUns := runJSONDispatch(t, containerPath, "unsecure", "to", outDir, "del", "-y", "pe:FILEDO_TEST_CRED_314", "--json")
	if codeUns != 0 || ansUns.Status != "done" {
		t.Fatalf("unsecure del --json: code=%d status=%s raw=%s", codeUns, ansUns.Status, rawUns)
	}
	if ansUns.Data["restored"] == "" || ansUns.Data["containerDisposition"] != "removed" || int(ansUns.Numbers["entries"].(float64)) != 1 {
		t.Errorf("unsecure del fields unexpected: numbers=%+v data=%+v (%s)", ansUns.Numbers, ansUns.Data, rawUns)
	}
	if ansUns.Undo == nil || !ansUns.Undo.Available || ansUns.Undo.Storage != "recycle-bin" || ansUns.Undo.RunID <= 0 {
		t.Errorf("unsecure del undo unexpected: %+v (%s)", ansUns.Undo, rawUns)
	}

	// 2. Folder secure del -y + unsecure keep reports tree entry counts and originalDisposition=deleted.
	treeDir := filepath.Join(tmp, "secret_folder")
	if err := os.MkdirAll(filepath.Join(treeDir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(treeDir, "sub", "a.txt"), []byte("tree payload"), 0o644); err != nil {
		t.Fatal(err)
	}
	ansTreeSec, rawTreeSec, codeTreeSec := runJSONDispatch(t, treeDir, "secure", "del", "-y", "pe:FILEDO_TEST_CRED_314", "--json")
	if codeTreeSec != 0 || ansTreeSec.Status != "done" {
		t.Fatalf("folder secure del --json: code=%d status=%s raw=%s", codeTreeSec, ansTreeSec.Status, rawTreeSec)
	}
	if ansTreeSec.Data["isTree"] != true || ansTreeSec.Data["originalDisposition"] != "deleted" || int(ansTreeSec.Numbers["entries"].(float64)) < 2 {
		t.Errorf("folder secure fields unexpected: numbers=%+v data=%+v (%s)", ansTreeSec.Numbers, ansTreeSec.Data, rawTreeSec)
	}
	if ansTreeSec.Undo == nil || !ansTreeSec.Undo.Available || ansTreeSec.Undo.Storage != "recycle-bin" || ansTreeSec.Undo.RunID <= 0 {
		t.Errorf("folder secure del undo unexpected: %+v (%s)", ansTreeSec.Undo, rawTreeSec)
	}
	treeContainer, _ := ansTreeSec.Data["container"].(string)
	ansTreeUns, rawTreeUns, codeTreeUns := runJSONDispatch(t, treeContainer, "unsecure", "to", outDir, "pe:FILEDO_TEST_CRED_314", "--json")
	if codeTreeUns != 0 || ansTreeUns.Status != "done" {
		t.Fatalf("folder unsecure --json: code=%d status=%s raw=%s", codeTreeUns, ansTreeUns.Status, rawTreeUns)
	}
	if ansTreeUns.Data["isTree"] != true || ansTreeUns.Data["containerDisposition"] != "kept" || int(ansTreeUns.Numbers["entries"].(float64)) < 2 {
		t.Errorf("folder unsecure fields unexpected: numbers=%+v data=%+v (%s)", ansTreeUns.Numbers, ansTreeUns.Data, rawTreeUns)
	}

	// 3. fdsec register / unregister report scope and entriesAffected.
	ansReg, rawReg, codeReg := runJSONDispatch(t, "fdsec", "register", "--json")
	if codeReg != 0 || ansReg.Status != "done" {
		t.Fatalf("fdsec register --json: code=%d status=%s raw=%s", codeReg, ansReg.Status, rawReg)
	}
	if ansReg.Data["scope"] != "current-user" || int(ansReg.Numbers["entriesAffected"].(float64)) <= 0 {
		t.Errorf("fdsec register fields unexpected: numbers=%+v data=%+v (%s)", ansReg.Numbers, ansReg.Data, rawReg)
	}
	ansUnreg, rawUnreg, codeUnreg := runJSONDispatch(t, "fdsec", "unregister", "--json")
	if codeUnreg != 0 || ansUnreg.Status != "done" {
		t.Fatalf("fdsec unregister --json: code=%d status=%s raw=%s", codeUnreg, ansUnreg.Status, rawUnreg)
	}
	if ansUnreg.Data["scope"] != "current-user" || int(ansUnreg.Numbers["entriesAffected"].(float64)) <= 0 {
		t.Errorf("fdsec unregister fields unexpected: numbers=%+v data=%+v (%s)", ansUnreg.Numbers, ansUnreg.Data, rawUnreg)
	}
}

func TestJsonAnswer_VdStructuredResultsAndCamelCase(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("FILEDO_STATE_DIR", filepath.Join(tmp, "state"))

	// 1. Empty vd list returns disks: [] and Verdict Done (never Passed).
	ansEmpty, rawEmpty, codeEmpty := runJSONDispatch(t, "vd", "list", "--json")
	if codeEmpty != 0 || ansEmpty.Status != "done" || ansEmpty.Verdict != string(VerdictDone) {
		t.Fatalf("vd list empty: code=%d status=%s verdict=%s raw=%s", codeEmpty, ansEmpty.Status, ansEmpty.Verdict, rawEmpty)
	}
	if !strings.Contains(rawEmpty, `"disks":[]`) || int(ansEmpty.Numbers["count"].(float64)) != 0 {
		t.Errorf("vd list empty must include disks:[] and count=0: %s", rawEmpty)
	}

	// 2. vd new + vd add + vd list (populated) + vd info.
	fddPath := filepath.Join(tmp, "work.fdd")
	ansNew, rawNew, codeNew := runJSONDispatch(t, "vd", "new", fddPath, "16M", "plain", "--json")
	if codeNew != 0 || ansNew.Status != "done" {
		t.Fatalf("vd new: code=%d status=%s raw=%s", codeNew, ansNew.Status, rawNew)
	}
	if ansNew.Artifacts["container"] == "" || ansNew.Data["profile"] != "plain" || int64(ansNew.Numbers["logicalBytes"].(float64)) != 16<<20 {
		t.Errorf("vd new fields unexpected: artifacts=%+v numbers=%+v data=%+v (%s)", ansNew.Artifacts, ansNew.Numbers, ansNew.Data, rawNew)
	}

	ansAdd, rawAdd, codeAdd := runJSONDispatch(t, "vd", "add", fddPath, "as", "work314", "--json")
	if codeAdd != 0 || ansAdd.Status != "done" || ansAdd.Data["name"] != "work314" {
		t.Fatalf("vd add: code=%d status=%s data=%+v raw=%s", codeAdd, ansAdd.Status, ansAdd.Data, rawAdd)
	}

	ansList, rawList, codeList := runJSONDispatch(t, "vd", "list", "--json")
	if codeList != 0 || ansList.Verdict != string(VerdictDone) || int(ansList.Numbers["count"].(float64)) != 1 {
		t.Fatalf("vd list populated: code=%d verdict=%s raw=%s", codeList, ansList.Verdict, rawList)
	}
	disks, ok := ansList.Data["disks"].([]interface{})
	if !ok || len(disks) != 1 {
		t.Fatalf("vd list disks unexpected: %+v (%s)", ansList.Data["disks"], rawList)
	}
	disk0, _ := disks[0].(map[string]interface{})
	if disk0["name"] != "work314" || disk0["profile"] != "plain" || disk0["mounted"] != false {
		t.Errorf("vd list disk[0] unexpected: %+v (%s)", disk0, rawList)
	}

	ansInfo, rawInfo, codeInfo := runJSONDispatch(t, "vd", "info", "work314", "--json")
	if codeInfo != 0 || ansInfo.Data["profile"] != "plain" || ansInfo.Data["clean"] != true || ansInfo.Data["mounted"] != false {
		t.Fatalf("vd info: code=%d data=%+v raw=%s", codeInfo, ansInfo.Data, rawInfo)
	}

	// 3. vd verify, compact, grow, clone, seal, export use uniform camelCase (no snake_case).
	ansVfy, rawVfy, codeVfy := runJSONDispatch(t, "vd", "verify", "work314", "--json")
	if codeVfy != 0 || ansVfy.Data["verified"] != true {
		t.Fatalf("vd verify: code=%d data=%+v raw=%s", codeVfy, ansVfy.Data, rawVfy)
	}
	if _, ok := ansVfy.Numbers["clustersAllocated"]; !ok || strings.Contains(rawVfy, "clusters_allocated") || strings.Contains(rawVfy, "clusters_read") {
		t.Errorf("vd verify must use camelCase clustersAllocated/clustersRead: %s", rawVfy)
	}

	ansCmp, rawCmp, codeCmp := runJSONDispatch(t, "vd", "compact", "work314", "--json")
	if codeCmp != 0 {
		t.Fatalf("vd compact: code=%d raw=%s", codeCmp, rawCmp)
	}
	_, hasBefore := ansCmp.Numbers["bytesBefore"]
	_, hasAfter := ansCmp.Numbers["bytesAfter"]
	if !hasBefore || !hasAfter || strings.Contains(rawCmp, "bytes_before") || strings.Contains(rawCmp, "bytes_after") {
		t.Errorf("vd compact must use camelCase bytesBefore/bytesAfter: %s", rawCmp)
	}

	ansGrow, rawGrow, codeGrow := runJSONDispatch(t, "vd", "grow", "work314", "32M", "--json")
	if codeGrow != 0 || int64(ansGrow.Numbers["volumeBytes"].(float64)) != 32<<20 || strings.Contains(rawGrow, "volume_bytes") {
		t.Fatalf("vd grow must use camelCase volumeBytes: code=%d raw=%s", codeGrow, rawGrow)
	}

	clonePath := filepath.Join(tmp, "clone.fdd")
	ansClone, rawClone, codeClone := runJSONDispatch(t, "vd", "clone", "work314", clonePath, "--json")
	if codeClone != 0 || ansClone.Artifacts["container"] == "" || ansClone.Data["action"] != "clone" || ansClone.Data["readOnly"] != false {
		t.Fatalf("vd clone: code=%d raw=%s", codeClone, rawClone)
	}

	sealPath := filepath.Join(tmp, "sealed.fdd")
	ansSeal, rawSeal, codeSeal := runJSONDispatch(t, "vd", "seal", "work314", sealPath, "--json")
	if codeSeal != 0 || ansSeal.Artifacts["container"] == "" || ansSeal.Data["action"] != "seal" || ansSeal.Data["readOnly"] != true {
		t.Fatalf("vd seal: code=%d raw=%s", codeSeal, rawSeal)
	}

	rawImgPath := filepath.Join(tmp, "out.img")
	ansExp, rawExp, codeExp := runJSONDispatch(t, "vd", "export", "work314", rawImgPath, "raw", "--json")
	if codeExp != 0 || ansExp.Artifacts["image"] == "" || ansExp.Data["format"] != "raw" || strings.Contains(rawExp, "bytes_written") {
		t.Fatalf("vd export: code=%d raw=%s", codeExp, rawExp)
	}
	if _, ok := ansExp.Numbers["bytesWritten"]; !ok {
		t.Errorf("vd export missing camelCase bytesWritten: %s", rawExp)
	}

	// 4. vd forget + vd destroy + vd stop.
	ansFgt, rawFgt, codeFgt := runJSONDispatch(t, "vd", "forget", "work314", "--json")
	if codeFgt != 0 || ansFgt.Data["name"] != "work314" {
		t.Fatalf("vd forget: code=%d raw=%s", codeFgt, rawFgt)
	}
	ansDst, rawDst, codeDst := runJSONDispatch(t, "vd", "destroy", fddPath, "force", "--json")
	if codeDst != 0 || ansDst.Data["artifactsRemaining"] != false || ansDst.Undo == nil || ansDst.Undo.Available {
		t.Fatalf("vd destroy: code=%d raw=%s", codeDst, rawDst)
	}
	ansStop, rawStop, codeStop := runJSONDispatch(t, "vd", "stop", "--json")
	if codeStop != 0 || ansStop.Data["running"] != false {
		t.Fatalf("vd stop: code=%d raw=%s", codeStop, rawStop)
	}
}

func TestJsonAnswer_DuplicatesStructuredGroupsAndActions(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("FILEDO_STATE_DIR", filepath.Join(tmp, "state"))
	newFakeRecycleBackend(t)

	// 1. Folder with no duplicates emits groups: [] and minFileSizeBytes cleanly.
	uniqueDir := filepath.Join(tmp, "unique")
	if err := os.MkdirAll(uniqueDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(uniqueDir, "only.txt"), []byte("unique payload exceeding sixteen bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	ansEmpty, rawEmpty, codeEmpty := runJSONDispatch(t, uniqueDir, "cd", "--json")
	if codeEmpty != 0 || ansEmpty.Status != "done" {
		t.Fatalf("cd empty: code=%d status=%s raw=%s", codeEmpty, ansEmpty.Status, rawEmpty)
	}
	if !strings.Contains(rawEmpty, `"groups":[]`) || int(ansEmpty.Numbers["duplicateGroups"].(float64)) != 0 || int(ansEmpty.Numbers["minFileSizeBytes"].(float64)) != 16 {
		t.Errorf("cd empty must emit groups:[] and minFileSizeBytes=16: %s", rawEmpty)
	}

	// 2. Folder with 2 duplicate groups returns structured groups (sizeBytes, hash, keptPath, duplicatePaths).
	dupDir := filepath.Join(tmp, "dups")
	moveDir := filepath.Join(tmp, "moved_dups")
	if err := os.MkdirAll(dupDir, 0o755); err != nil {
		t.Fatal(err)
	}
	pA := []byte("duplicate-payload-alpha-0123456789")
	pB := []byte("duplicate-payload-beta-9876543210")
	for _, f := range []struct {
		name string
		data []byte
	}{
		{"a1.txt", pA},
		{"a2.txt", pA},
		{"b1.txt", pB},
		{"b2.txt", pB},
	} {
		if err := os.WriteFile(filepath.Join(dupDir, f.name), f.data, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	ansScan, rawScan, codeScan := runJSONDispatch(t, dupDir, "cd", "abc", "--json")
	if codeScan != 0 || ansScan.Status != "done" {
		t.Fatalf("cd scan: code=%d status=%s raw=%s", codeScan, ansScan.Status, rawScan)
	}
	if int(ansScan.Numbers["duplicateGroups"].(float64)) != 2 || int(ansScan.Numbers["duplicateFiles"].(float64)) != 2 {
		t.Fatalf("cd scan counts unexpected: %+v (%s)", ansScan.Numbers, rawScan)
	}
	groups, ok := ansScan.Data["groups"].([]interface{})
	if !ok || len(groups) != 2 {
		t.Fatalf("cd scan groups unexpected: %+v (%s)", ansScan.Data["groups"], rawScan)
	}
	g0, _ := groups[0].(map[string]interface{})
	if g0["keptPath"] == "" || g0["hash"] == "" || int64(g0["sizeBytes"].(float64)) <= 0 {
		t.Errorf("cd scan group[0] missing fields: %+v (%s)", g0, rawScan)
	}
	dups0, _ := g0["duplicatePaths"].([]interface{})
	if len(dups0) != 1 {
		t.Errorf("cd scan group[0].duplicatePaths=%+v, want 1 (%s)", dups0, rawScan)
	}

	// 3. Move duplicates reports actedItems, freedBytes, empty skipped/failed arrays, and undo available.
	ansMove, rawMove, codeMove := runJSONDispatch(t, dupDir, "cd", "abc", "move", moveDir, "-y", "--json")
	if codeMove != 0 || ansMove.Status != "done" {
		t.Fatalf("cd move: code=%d status=%s raw=%s", codeMove, ansMove.Status, rawMove)
	}
	if int(ansMove.Numbers["moved"].(float64)) != 2 || int64(ansMove.Numbers["freedBytes"].(float64)) <= 0 {
		t.Errorf("cd move counts unexpected: %+v (%s)", ansMove.Numbers, rawMove)
	}
	acted, ok := ansMove.Data["actedItems"].([]interface{})
	if !ok || len(acted) != 2 {
		t.Fatalf("cd move actedItems unexpected: %+v (%s)", ansMove.Data["actedItems"], rawMove)
	}
	if ansMove.Undo == nil || !ansMove.Undo.Available || ansMove.Undo.Storage != "in-place" || ansMove.Undo.RunID <= 0 {
		t.Errorf("cd move undo unexpected: %+v (%s)", ansMove.Undo, rawMove)
	}

	// 4. Delete duplicates reports actedItems with action=deleted, freedBytes, and Recycle Bin undo.
	delDir := filepath.Join(tmp, "del_dups")
	if err := os.MkdirAll(delDir, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(delDir, "x1.txt"), pA, 0o644)
	_ = os.WriteFile(filepath.Join(delDir, "x2.txt"), pA, 0o644)
	ansDel, rawDel, codeDel := runJSONDispatch(t, delDir, "cd", "abc", "del", "-y", "--json")
	if codeDel != 0 || ansDel.Status != "done" {
		t.Fatalf("cd del: code=%d status=%s raw=%s", codeDel, ansDel.Status, rawDel)
	}
	if ansDel.Undo == nil || !ansDel.Undo.Available || ansDel.Undo.Storage != "recycle-bin" || ansDel.Undo.RunID <= 0 {
		t.Errorf("cd del undo unexpected: %+v (%s)", ansDel.Undo, rawDel)
	}
	actedDel, ok := ansDel.Data["actedItems"].([]interface{})
	if !ok || len(actedDel) != 1 || int(ansDel.Numbers["deleted"].(float64)) != 1 {
		t.Fatalf("cd del actedItems unexpected: numbers=%+v data=%+v (%s)", ansDel.Numbers, ansDel.Data, rawDel)
	}
	item0, _ := actedDel[0].(map[string]interface{})
	if item0["action"] != "deleted" || item0["path"] == "" {
		t.Errorf("cd del actedItems[0] unexpected: %+v (%s)", item0, rawDel)
	}
}

func TestJsonAnswer_HelpCommandsFamiliesOverviewAndErrors(t *testing.T) {
	// 1. Single command via `help <cmd> --json` (owner scenario: replace-text).
	ans, raw, code := runJSONDispatch(t, "help", "replace-text", "--json")
	if code != 0 || ans.Command != "help" || ans.Status != "done" || ans.Verdict != string(VerdictDone) {
		t.Fatalf("help replace-text --json: code=%d ans=%+v raw=%s", code, ans, raw)
	}
	if ans.Data["kind"] != "command" || ans.Data["query"] != "replace-text" {
		t.Fatalf("help replace-text --json data kind/query unexpected: %+v", ans.Data)
	}
	cmdObj, ok := ans.Data["command"].(map[string]interface{})
	if !ok || cmdObj["name"] != "replace-text" || cmdObj["synopsis"] == "" {
		t.Fatalf("help replace-text --json command object unexpected: %+v", ans.Data["command"])
	}
	params, ok := cmdObj["parameters"].([]interface{})
	if !ok || len(params) == 0 {
		t.Fatalf("help replace-text --json missing parameters: %+v", cmdObj["parameters"])
	}
	sharedOpts, ok := ans.Data["sharedOptions"].([]interface{})
	if !ok || len(sharedOpts) == 0 {
		t.Fatalf("help replace-text --json missing resolved sharedOptions: %+v", ans.Data["sharedOptions"])
	}
	targetKinds, ok := ans.Data["targetKinds"].([]interface{})
	if !ok || len(targetKinds) == 0 {
		t.Fatalf("help replace-text --json missing resolved targetKinds: %+v", ans.Data["targetKinds"])
	}
	if int(ans.Numbers["parameterCount"].(float64)) != len(params) {
		t.Errorf("parameterCount=%v, want %d", ans.Numbers["parameterCount"], len(params))
	}

	// 2. Trailing `--help` form, alias, multi-word command, and target-first form.
	for _, tc := range []struct {
		args     []string
		wantName string
	}{
		{[]string{"replace-text", "--help", "--json"}, "replace-text"},
		{[]string{"help", "cp", "--json"}, "copy"},
		{[]string{"help", "vd", "mount", "--json"}, "vd mount"},
		{[]string{"D:", "speed", "--help", "--json"}, "speed"},
		{[]string{"help", "query", "system", "--json"}, "query system"},
	} {
		a, r, c := runJSONDispatch(t, tc.args...)
		if c != 0 || a.Status != "done" || a.Command != "help" || a.Data["kind"] != "command" {
			t.Fatalf("args %v: code=%d status=%s cmd=%s kind=%v raw=%s", tc.args, c, a.Status, a.Command, a.Data["kind"], r)
		}
		co, _ := a.Data["command"].(map[string]interface{})
		if co["name"] != tc.wantName {
			t.Errorf("args %v: command.name=%v, want %q", tc.args, co["name"], tc.wantName)
		}
	}

	// 3. Family help via `help <family> --json`, `<family> --help --json`, and `query help --json`.
	for _, args := range [][]string{
		{"help", "query", "--json"},
		{"query", "--help", "--json"},
		{"query", "help", "--json"},
		{"help", "vd", "--json"},
	} {
		a, r, c := runJSONDispatch(t, args...)
		if c != 0 || a.Status != "done" || a.Command != "help" || a.Data["kind"] != "family" {
			t.Fatalf("family args %v: code=%d status=%s cmd=%s kind=%v raw=%s", args, c, a.Status, a.Command, a.Data["kind"], r)
		}
		cmds, ok := a.Data["commands"].([]interface{})
		if !ok || len(cmds) == 0 {
			t.Errorf("family args %v: expected non-empty commands list (%s)", args, r)
		}
		if int(a.Numbers["commandCount"].(float64)) != len(cmds) {
			t.Errorf("family args %v: commandCount=%v, want %d", args, a.Numbers["commandCount"], len(cmds))
		}
	}

	// 4. Overview help via `help --json` (full) and `? --json` (short).
	for _, tc := range []struct {
		args     []string
		wantMode string
	}{
		{[]string{"help", "--json"}, "full"},
		{[]string{"?", "--json"}, "short"},
		{[]string{"-?", "--json"}, "short"},
		{[]string{"--help", "--json"}, "short"},
	} {
		a, r, c := runJSONDispatch(t, tc.args...)
		if c != 0 || a.Status != "done" || a.Command != "help" || a.Data["kind"] != "overview" || a.Data["mode"] != tc.wantMode {
			t.Fatalf("overview args %v: code=%d status=%s kind=%v mode=%v raw=%s", tc.args, c, a.Status, a.Data["kind"], a.Data["mode"], r)
		}
		cmds, ok := a.Data["commands"].([]interface{})
		if !ok || len(cmds) < 100 {
			t.Errorf("overview args %v: expected >= 100 commands, got %d", tc.args, len(cmds))
		}
		if _, ok := a.Data["sharedOptions"].([]interface{}); !ok {
			t.Errorf("overview args %v: missing sharedOptions", tc.args)
		}
		if _, ok := a.Data["exitCodes"].([]interface{}); !ok {
			t.Errorf("overview args %v: missing exitCodes", tc.args)
		}
	}

	// 5. Unknown command query refuses with exit 10, reason bad-argument, and suggestedCommand.
	for _, args := range [][]string{
		{"help", "definitely-not-a-command", "--json"},
		{"definitely-not-a-command", "--help", "--json"},
	} {
		a, r, c := runJSONDispatch(t, args...)
		if c != 10 || a.Status != "refused" || a.Reason != reasonBadArgument {
			t.Fatalf("unknown help %v: code=%d status=%s reason=%s raw=%s", args, c, a.Status, a.Reason, r)
		}
		if a.Next == nil || a.Next.SuggestedCommand != "filedo commands --json" {
			t.Errorf("unknown help %v: next=%+v, want suggestedCommand filedo commands --json", args, a.Next)
		}
	}

	// 6. Unsupported cross-cutting flags remain refused on help --json.
	aDry, rDry, cDry := runJSONDispatch(t, "help", "replace-text", "--dry-run", "--json")
	if cDry != 10 || aDry.Status != "refused" {
		t.Fatalf("help --dry-run --json: code=%d status=%s raw=%s", cDry, aDry.Status, rDry)
	}
}

func TestErrorReasonToken(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"nil", nil, ""},
		{"exit class 10", exitClassf(10, "invalid argument"), reasonBadArgument},
		{"invalid name wrapped", preRunError(&os.PathError{Op: "CreateFile", Path: `T:\bad|name`, Err: syscall.Errno(123)}), reasonBadArgument},
		{"missing wrapped", preRunError(os.ErrNotExist), "target-missing"},
		{"access denied", syscall.ERROR_ACCESS_DENIED, "permission"},
		{"sharing violation raw", syscall.Errno(32), reasonFileInUse},
		{"sharing violation wrapped", preRunError(syscall.Errno(32)), reasonFileInUse},
		{"disk full", errDiskFull, reasonVolumeFull},
		{"crc hardware io", errCRC, "io-error"},
		{"bad net path", errBadNetPath, "network"},
		{"json refusal protected target", &jsonRefusalError{code: 12, reason: reasonProtectedTarget, err: errors.New("protected")}, reasonProtectedTarget},
		{"generic error", errors.New("something failed"), "not-proven"},
	}
	for _, tc := range cases {
		if got := errorReasonToken(tc.err); got != tc.want {
			t.Errorf("%s: errorReasonToken() = %q, want %q", tc.name, got, tc.want)
		}
	}
}
