package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func decodeBatchSteps(t *testing.T, data map[string]interface{}) []batchStepResult {
	t.Helper()
	rawSteps, ok := data["steps"]
	if !ok {
		t.Fatalf("missing data.steps in %+v", data)
	}
	b, err := json.Marshal(rawSteps)
	if err != nil {
		t.Fatalf("marshal data.steps: %v", err)
	}
	var out []batchStepResult
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatalf("unmarshal data.steps (%s): %v", string(b), err)
	}
	return out
}

func TestBatchSteps_TwoCopiesIsolatedWithoutOverwrite(t *testing.T) {
	tmp := t.TempDir()
	src1 := filepath.Join(tmp, "src1")
	dst1 := filepath.Join(tmp, "dst1")
	src2 := filepath.Join(tmp, "src2")
	dst2 := filepath.Join(tmp, "dst2")
	for _, d := range []string{src1, src2} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(src1, "one.txt"), []byte("1234"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src2, "a.txt"), []byte("alpha"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src2, "b.txt"), []byte("beta!"), 0o644); err != nil {
		t.Fatal(err)
	}

	lst := filepath.Join(tmp, "copies.lst")
	body := fmt.Sprintf("copy %q %q\ncopy %q %q\n", src1, dst1, src2, dst2)
	if err := os.WriteFile(lst, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}

	ans, raw, code := runJSONDispatch(t, "from", lst, "--json")
	if code != 0 || ans.Status != "done" || ans.Verdict != string(VerdictDone) {
		t.Fatalf("batch copies: code=%d status=%s verdict=%s raw=%s", code, ans.Status, ans.Verdict, raw)
	}
	if got := int(ans.Numbers["totalCommands"].(float64)); got != 2 {
		t.Errorf("totalCommands=%d, want 2 (%s)", got, raw)
	}
	if got := int(ans.Numbers["successfulCommands"].(float64)); got != 2 {
		t.Errorf("successfulCommands=%d, want 2 (%s)", got, raw)
	}
	if got := int(ans.Numbers["failedCommands"].(float64)); got != 0 {
		t.Errorf("failedCommands=%d, want 0 (%s)", got, raw)
	}
	if got := int(ans.Numbers["skippedCommands"].(float64)); got != 0 {
		t.Errorf("skippedCommands=%d, want 0 (%s)", got, raw)
	}
	if _, leaked := ans.Numbers["copiedFiles"]; leaked {
		t.Errorf("top-level batch numbers leaked step key copiedFiles: %+v", ans.Numbers)
	}
	if _, leaked := ans.Numbers["copiedBytes"]; leaked {
		t.Errorf("top-level batch numbers leaked step key copiedBytes: %+v", ans.Numbers)
	}
	if len(ans.Artifacts) != 0 {
		t.Errorf("top-level batch artifacts should stay empty, got %+v", ans.Artifacts)
	}
	if trunc, _ := ans.Data["truncated"].(bool); trunc {
		t.Errorf("expected truncated=false for 2-step batch, got true (%s)", raw)
	}

	steps := decodeBatchSteps(t, ans.Data)
	if len(steps) != 2 {
		t.Fatalf("len(steps)=%d, want 2 (%s)", len(steps), raw)
	}
	if steps[0].Step != 1 || steps[0].Verb != "auto-copy" || steps[0].Status != "done" || steps[0].ExitCode != 0 {
		t.Errorf("step 1 unexpected: %+v", steps[0])
	}
	if got := int(steps[0].Numbers["copiedFiles"].(float64)); got != 1 {
		t.Errorf("step 1 copiedFiles=%d, want 1 (%+v)", got, steps[0].Numbers)
	}
	if steps[0].Artifacts["destination"] == "" {
		t.Errorf("step 1 missing destination artifact: %+v", steps[0])
	}
	if steps[1].Step != 2 || steps[1].Verb != "auto-copy" || steps[1].Status != "done" || steps[1].ExitCode != 0 {
		t.Errorf("step 2 unexpected: %+v", steps[1])
	}
	if got := int(steps[1].Numbers["copiedFiles"].(float64)); got != 2 {
		t.Errorf("step 2 copiedFiles=%d, want 2 (%+v)", got, steps[1].Numbers)
	}
	if steps[1].Artifacts["destination"] == "" {
		t.Errorf("step 2 missing destination artifact: %+v", steps[1])
	}
}

func TestBatchSteps_BackupThenMissingPathFailure(t *testing.T) {
	tmp := t.TempDir()
	src := filepath.Join(tmp, "data")
	outDir := filepath.Join(tmp, "archives")
	missing := filepath.Join(tmp, "does-not-exist")
	for _, d := range []string{src, outDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(src, "doc.txt"), []byte("backup payload"), 0o644); err != nil {
		t.Fatal(err)
	}

	lst := filepath.Join(tmp, "mix.lst")
	body := fmt.Sprintf("backup %q to %q\nfolder %q info\n", src, outDir, missing)
	if err := os.WriteFile(lst, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}

	ans, raw, code := runJSONDispatch(t, "from", lst, "--json")
	if code != 11 || ans.Status != "not-proven" || ans.Verdict != string(VerdictNotProven) {
		t.Fatalf("batch mix: code=%d status=%s verdict=%s raw=%s", code, ans.Status, ans.Verdict, raw)
	}
	if got := int(ans.Numbers["totalCommands"].(float64)); got != 2 {
		t.Errorf("totalCommands=%d, want 2", got)
	}
	if got := int(ans.Numbers["successfulCommands"].(float64)); got != 1 {
		t.Errorf("successfulCommands=%d, want 1", got)
	}
	if got := int(ans.Numbers["failedCommands"].(float64)); got != 1 {
		t.Errorf("failedCommands=%d, want 1", got)
	}

	steps := decodeBatchSteps(t, ans.Data)
	if len(steps) != 2 {
		t.Fatalf("len(steps)=%d, want 2", len(steps))
	}
	if steps[0].Step != 1 || steps[0].Verb != "backup" || steps[0].Status != "done" || steps[0].Verdict != string(VerdictDone) || steps[0].ExitCode != 0 {
		t.Errorf("step 1 unexpected: %+v", steps[0])
	}
	archivePath := steps[0].Artifacts["archive"]
	if archivePath == "" {
		t.Fatalf("step 1 missing archive artifact: %+v", steps[0])
	}
	if _, err := os.Stat(archivePath); err != nil {
		t.Errorf("step 1 archive %q does not exist: %v", archivePath, err)
	}
	if steps[1].Step != 2 || steps[1].Status != "not-proven" || steps[1].ExitCode != 11 || steps[1].Reason != "target-missing" {
		t.Errorf("step 2 unexpected: %+v", steps[1])
	}
	if steps[1].Message == "" {
		t.Errorf("step 2 expected non-empty failure message")
	}
}

func TestBatchSteps_LargeBatchInlineCapAndDetailFile(t *testing.T) {
	tmp := t.TempDir()
	sample := filepath.Join(tmp, "sample.txt")
	if err := os.WriteFile(sample, []byte("hello batch"), 0o644); err != nil {
		t.Fatal(err)
	}

	const totalLines = maxInlineBatchSteps + 5
	var sb strings.Builder
	for i := 0; i < totalLines; i++ {
		sb.WriteString(fmt.Sprintf("file %q info\n", sample))
	}
	lst := filepath.Join(tmp, "large.lst")
	if err := os.WriteFile(lst, []byte(sb.String()), 0o644); err != nil {
		t.Fatal(err)
	}

	detailPath := filepath.Join(tmp, "batch-detail.json")
	ans, raw, code := runJSONDispatch(t, "from", lst, "--detail-file", detailPath, "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("large batch: code=%d status=%s raw=%s", code, ans.Status, raw)
	}
	if ans.DetailFile != detailPath {
		t.Errorf("detailFile=%q, want %q", ans.DetailFile, detailPath)
	}
	if got := int(ans.Numbers["totalCommands"].(float64)); got != totalLines {
		t.Errorf("totalCommands=%d, want %d", got, totalLines)
	}
	if trunc, _ := ans.Data["truncated"].(bool); !trunc {
		t.Errorf("expected truncated=true, got false (%s)", raw)
	}
	if got := int(ans.Data["totalSteps"].(float64)); got != totalLines {
		t.Errorf("totalSteps=%d, want %d", got, totalLines)
	}
	if got := int(ans.Data["moreSteps"].(float64)); got != 5 {
		t.Errorf("moreSteps=%d, want 5", got)
	}

	inlineSteps := decodeBatchSteps(t, ans.Data)
	if len(inlineSteps) != maxInlineBatchSteps {
		t.Fatalf("len(inlineSteps)=%d, want %d", len(inlineSteps), maxInlineBatchSteps)
	}
	if inlineSteps[0].Data != nil {
		t.Errorf("inline step should omit bulky data, got %+v", inlineSteps[0].Data)
	}

	rawDetail, err := os.ReadFile(detailPath)
	if err != nil {
		t.Fatalf("read detail file: %v", err)
	}
	var doc batchDetailDocument
	if err := json.Unmarshal(rawDetail, &doc); err != nil {
		t.Fatalf("unmarshal detail file: %v", err)
	}
	if doc.SchemaVersion != SchemaVersion || doc.Command != "batch" || doc.TotalSteps != totalLines || len(doc.Steps) != totalLines {
		t.Fatalf("detail doc header/count mismatch: schema=%d cmd=%q total=%d len=%d", doc.SchemaVersion, doc.Command, doc.TotalSteps, len(doc.Steps))
	}
	last := doc.Steps[totalLines-1]
	if last.Step != totalLines || last.Status != "done" || last.ExitCode != 0 {
		t.Errorf("detail last step unexpected: %+v", last)
	}
	if last.Data["type"] != "file" {
		t.Errorf("detail last step missing full data.type=file: %+v", last.Data)
	}

	// Refusal without --overwrite keeps existing detail file intact.
	if err := os.WriteFile(detailPath, []byte("sentinel"), 0o644); err != nil {
		t.Fatal(err)
	}
	refAns, refRaw, refCode := runJSONDispatch(t, "from", lst, "--detail-file", detailPath, "--json")
	if refCode != 10 || refAns.Status != "refused" || refAns.Reason != reasonNeedsConfirmation {
		t.Fatalf("overwrite refusal: code=%d status=%s reason=%s raw=%s", refCode, refAns.Status, refAns.Reason, refRaw)
	}
	if refAns.Next == nil || refAns.Next.AllowOption != "--overwrite" {
		t.Errorf("expected next.allowOption=--overwrite, got %+v", refAns.Next)
	}
	kept, _ := os.ReadFile(detailPath)
	if string(kept) != "sentinel" {
		t.Fatalf("existing detail file was modified despite refusal: %q", string(kept))
	}

	// With --overwrite replaces cleanly.
	ovAns, ovRaw, ovCode := runJSONDispatch(t, "from", lst, "--detail-file="+detailPath, "--overwrite", "--json")
	if ovCode != 0 || ovAns.Status != "done" || ovAns.DetailFile != detailPath {
		t.Fatalf("overwrite run: code=%d status=%s detailFile=%q raw=%s", ovCode, ovAns.Status, ovAns.DetailFile, ovRaw)
	}
	replaced, err := os.ReadFile(detailPath)
	if err != nil || string(replaced) == "sentinel" {
		t.Fatalf("expected overwritten detail file, err=%v", err)
	}
}

func TestBatchSteps_StoppedBatchSkippedAndRedacted(t *testing.T) {
	tmp := t.TempDir()
	lst := filepath.Join(tmp, "stopped.lst")
	body := "secret.txt secure p:TopSecretPass99\nfile missing.txt info\n"
	if err := os.WriteFile(lst, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	detailPath := filepath.Join(tmp, "stopped-detail.json")

	var buf bytes.Buffer
	savedMode := jsonOutputMode
	savedOut := jsonAnswerOut
	savedNoHist := noHistoryFlag
	savedInterrupt := globalInterruptHandler
	defer func() {
		jsonOutputMode = savedMode
		jsonAnswerOut = savedOut
		noHistoryFlag = savedNoHist
		globalInterruptHandler = savedInterrupt
		resetRunOutcome()
	}()

	resetRunOutcome()
	ih := newInterruptHandlerNoSignals()
	ih.Interrupt()
	globalInterruptHandler = ih
	noHistoryFlag = true
	jsonOutputMode = true
	jsonAnswerOut = &buf

	hl := NewHistoryLogger([]string{"filedo.exe", "from", lst, "--detail-file", detailPath, "--json"})
	dispatchLine([]string{"from", lst, "--detail-file", detailPath}, hl, false)
	finishRun()

	raw := buf.String()
	if strings.Contains(raw, "TopSecretPass99") {
		t.Fatalf("password leaked into stdout JSON: %s", raw)
	}
	var ans machineAnswer
	if err := json.Unmarshal(bytes.TrimSpace([]byte(raw)), &ans); err != nil {
		t.Fatalf("unmarshal stopped batch JSON: %v (%s)", err, raw)
	}
	if ans.ExitCode != 16 || ans.Status != "stopped" || ans.Verdict != string(VerdictStopped) {
		t.Fatalf("stopped batch envelope unexpected: %+v", ans)
	}
	if got := int(ans.Numbers["totalCommands"].(float64)); got != 2 {
		t.Errorf("totalCommands=%d, want 2", got)
	}
	if got := int(ans.Numbers["skippedCommands"].(float64)); got != 2 {
		t.Errorf("skippedCommands=%d, want 2", got)
	}
	steps := decodeBatchSteps(t, ans.Data)
	if len(steps) != 2 {
		t.Fatalf("len(steps)=%d, want 2", len(steps))
	}
	if steps[0].Status != "skipped" || steps[0].Reason != "stopped" || steps[0].Verb != "secure" || !strings.Contains(steps[0].Command, "p:***") {
		t.Errorf("skipped step 1 unexpected: %+v", steps[0])
	}
	if steps[1].Status != "skipped" || steps[1].Reason != "stopped" || steps[1].Verb != "info" {
		t.Errorf("skipped step 2 unexpected: %+v", steps[1])
	}

	rawDetail, err := os.ReadFile(detailPath)
	if err != nil {
		t.Fatalf("read stopped detail file: %v", err)
	}
	if strings.Contains(string(rawDetail), "TopSecretPass99") {
		t.Fatalf("password leaked into detail file: %s", string(rawDetail))
	}
}

func TestBatchSteps_NestedBatchIsolation(t *testing.T) {
	tmp := t.TempDir()
	f1 := filepath.Join(tmp, "f1.txt")
	f2 := filepath.Join(tmp, "f2.txt")
	_ = os.WriteFile(f1, []byte("one"), 0o644)
	_ = os.WriteFile(f2, []byte("two!"), 0o644)

	inner := filepath.Join(tmp, "inner.lst")
	_ = os.WriteFile(inner, []byte(fmt.Sprintf("file %q info\nfile %q info\n", f1, f2)), 0o644)
	outer := filepath.Join(tmp, "outer.lst")
	_ = os.WriteFile(outer, []byte(fmt.Sprintf("from %q\nfile %q info\n", inner, f1)), 0o644)
	detailPath := filepath.Join(tmp, "nested-detail.json")

	ans, raw, code := runJSONDispatch(t, "from", outer, "--detail-file", detailPath, "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("nested batch: code=%d status=%s raw=%s", code, ans.Status, raw)
	}
	if got := int(ans.Numbers["totalCommands"].(float64)); got != 2 {
		t.Errorf("outer totalCommands=%d, want 2 (%s)", got, raw)
	}
	steps := decodeBatchSteps(t, ans.Data)
	if len(steps) != 2 || steps[0].Verb != "batch" || steps[1].Verb != "info" {
		t.Fatalf("outer steps unexpected: %+v", steps)
	}
	if got := int(steps[0].Numbers["totalCommands"].(float64)); got != 2 {
		t.Errorf("inner batch totalCommands=%d, want 2 (%+v)", got, steps[0].Numbers)
	}
	if steps[0].Steps != nil {
		t.Errorf("inline outer step should omit nested steps array")
	}

	rawDetail, err := os.ReadFile(detailPath)
	if err != nil {
		t.Fatalf("read nested detail file: %v", err)
	}
	var doc batchDetailDocument
	if err := json.Unmarshal(rawDetail, &doc); err != nil {
		t.Fatalf("unmarshal nested detail file: %v", err)
	}
	if len(doc.Steps) != 2 || len(doc.Steps[0].Steps) != 2 {
		t.Fatalf("expected 2 nested steps in detail file, got %+v", doc.Steps)
	}
}

func TestBatchSteps_UndoAndSealedNameSafetyUnit(t *testing.T) {
	resetRunOutcome()
	defer resetRunOutcome()

	beginRun(runActs, "batch", "unit.lst", []string{"from", "unit.lst"})

	beginBatchLine()
	beginRun(runActs, "delete", `C:\tmp\a.txt`, []string{"delete", `C:\tmp\a.txt`})
	runNumber("deletedFiles", 3)
	runUndo(true, "recycle-bin", 12)
	step1, _ := finishBatchLine(1, `delete C:\tmp\a.txt`, "delete", 7, nil)

	beginBatchLine()
	beginRun(runJudges, "fdsec verify", "box.fd-sec", []string{"fdsec", "verify", "box.fd-sec", "p:secret"})
	sealedErr := &fdsecEventSafeError{
		err:          errors.New("cannot restore sealed-payroll.xlsx"),
		eventMessage: "wrong password, not a container, or damaged header",
	}
	runContainerClass(fdsecExitCredentialOrTamper)
	runFailure(sealedErr)
	step2, _ := finishBatchLine(2, "fdsec verify box.fd-sec p:***", "fdsec verify", 15, sealedErr)

	if step1.Undo == nil || !step1.Undo.Available || step1.Undo.RunID != 12 || step1.Undo.Command != "filedo undo 12" {
		t.Errorf("step 1 undo unexpected: %+v", step1.Undo)
	}
	if step1.Numbers["deletedFiles"] != 3 {
		t.Errorf("step 1 deletedFiles unexpected: %+v", step1.Numbers)
	}
	if step2.Undo != nil {
		t.Errorf("step 2 inherited step 1 undo: %+v", step2.Undo)
	}
	if step2.ExitCode != fdsecExitCredentialOrTamper || step2.Verdict != string(VerdictFailed) || step2.Status != "defect" || step2.Reason != reasonCredentialOrTamper {
		t.Errorf("step 2 container failure unexpected: %+v", step2)
	}
	if strings.Contains(step2.Message, "sealed-payroll.xlsx") {
		t.Errorf("sealed filename leaked into step 2 message: %q", step2.Message)
	}
	if _, leaked := currentRun.numbers["deletedFiles"]; leaked {
		t.Errorf("step 1 number leaked into top-level currentRun.numbers: %+v", currentRun.numbers)
	}
	if currentRun.undo != nil {
		t.Errorf("step 1 undo leaked into top-level currentRun.undo: %+v", currentRun.undo)
	}
}

func TestBatchArgsAndCanonicalVerb(t *testing.T) {
	fp, opts, err := parseBatchArgs([]string{"work.lst", "--detail-file", "out.json", "--overwrite", "nohist"})
	if err != nil || fp != "work.lst" || opts.detailFile != "out.json" || !opts.overwrite {
		t.Fatalf("parseBatchArgs valid: fp=%q opts=%+v err=%v", fp, opts, err)
	}
	fp, opts, err = parseBatchArgs([]string{"--detail-file=out2.json", "--force", "work.lst"})
	if err != nil || fp != "work.lst" || opts.detailFile != "out2.json" || !opts.overwrite {
		t.Fatalf("parseBatchArgs =form: fp=%q opts=%+v err=%v", fp, opts, err)
	}
	if _, _, err := parseBatchArgs(nil); err == nil || failureExitCode(err) != 10 {
		t.Errorf("empty args: want exit 10, got %v", err)
	}
	if _, _, err := parseBatchArgs([]string{"work.lst", "--detail-file"}); err == nil || failureExitCode(err) != 10 {
		t.Errorf("missing detail path: want exit 10, got %v", err)
	}
	if _, _, err := parseBatchArgs([]string{"work.lst", "--bogus"}); err == nil || failureExitCode(err) != 10 {
		t.Errorf("unknown flag: want exit 10, got %v", err)
	}

	verbCases := []struct {
		args []string
		want string
	}{
		{[]string{"copy", "a", "b"}, "auto-copy"},
		{[]string{"cp", "a", "b"}, "auto-copy"},
		{[]string{"from", "sub.lst"}, "batch"},
		{[]string{"backup", "src", "to", "dst"}, "backup"},
		{[]string{"fdsec", "verify", "a.fd-sec", "p:pw"}, "fdsec verify"},
		{[]string{"fdsec", "p:TopSecret"}, "fdsec p:***"},
		{[]string{"a.txt", "secure", "p:pw"}, "secure"},
		{[]string{"disk.fdd", "info"}, "vd info"},
		{[]string{"vd", "ls"}, "vd list"},
		{[]string{"folder", `C:\tmp`, "info"}, "info"},
		{[]string{"p:TopSecret"}, "p:***"},
	}
	for _, tc := range verbCases {
		if got := canonicalBatchVerb(tc.args); got != tc.want {
			t.Errorf("canonicalBatchVerb(%v) = %q, want %q", tc.args, got, tc.want)
		}
	}
}
