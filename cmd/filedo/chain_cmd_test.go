//go:build windows

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestChain_InlineBackupThenVerifyPassesArchiveToken(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	src := filepath.Join(work, "Source Data")
	bakDir := filepath.Join(work, "Backups Out")
	for _, d := range []string{src, bakDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(src, "report.txt"), []byte("chain payload with spaces"), 0o644); err != nil {
		t.Fatal(err)
	}

	step1 := fmt.Sprintf("backup %q to %q", src, bakDir)
	step2 := "backup verify {prev.archive}"
	ans, raw, code := runJSONDispatch(t, "chain", "--step", step1, "--as", "pack", "--step", step2, "--require", "done", "--json")
	// One judging step makes the whole run a judged one, as in a `from` batch, so the
	// chain answers Passed; the backup step alone stays Done.
	if code != 0 || ans.Status != "done" || ans.Verdict != string(VerdictPassed) {
		t.Fatalf("chain --step backup+verify: code=%d status=%s verdict=%s raw=%s", code, ans.Status, ans.Verdict, raw)
	}
	if got := int(ans.Numbers["totalSteps"].(float64)); got != 2 {
		t.Errorf("totalSteps=%d, want 2 (%s)", got, raw)
	}
	if got := int(ans.Numbers["succeededSteps"].(float64)); got != 2 {
		t.Errorf("succeededSteps=%d, want 2 (%s)", got, raw)
	}
	archivePath := ans.Artifacts["archive"]
	if archivePath == "" {
		t.Fatalf("missing top-level artifacts.archive in %s", raw)
	}
	if _, err := os.Stat(archivePath); err != nil {
		t.Errorf("created archive %q missing: %v", archivePath, err)
	}
	steps := decodeBatchSteps(t, ans.Data)
	if len(steps) != 2 || steps[0].Name != "pack" || steps[0].Status != "done" || steps[0].Verdict != string(VerdictDone) {
		t.Fatalf("step 1 unexpected: %+v", steps)
	}
	if steps[1].Verb != "backup-verify" || steps[1].Verdict != string(VerdictPassed) || steps[1].ExitCode != 0 {
		t.Fatalf("step 2 unexpected: %+v", steps[1])
	}
	if !strings.Contains(steps[1].Command, archivePath) {
		t.Errorf("expected step 2 command %q to hold resolved archive path %q", steps[1].Command, archivePath)
	}
	outputs, ok := ans.Data["outputs"].(map[string]interface{})
	if !ok || outputs["pack"] == nil {
		t.Errorf("expected data.outputs.pack in %s", raw)
	}

	// Positional inline form referencing named step `{pack2.archive}` with spaced destination.
	// A second folder: the archive name carries the minute and a backup never replaces a file.
	bakDir2 := filepath.Join(work, "More Backups")
	if err := os.MkdirAll(bakDir2, 0o755); err != nil {
		t.Fatal(err)
	}
	posAns, posRaw, posCode := runJSONDispatch(t, "chain",
		fmt.Sprintf("as:pack2 backup %q to %q", src, bakDir2),
		"require:pack2:done backup verify {pack2.archive}",
		"--json")
	if posCode != 0 || posAns.Status != "done" {
		t.Fatalf("positional chain: code=%d status=%s raw=%s", posCode, posAns.Status, posRaw)
	}
}

func TestChain_FailureStopsImmediatelyAndSkipsDelete(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	missing := filepath.Join(work, "missing-dir")
	otherFile := filepath.Join(work, "keep-me.txt")
	victim := filepath.Join(work, "must-survive.txt")
	if err := os.WriteFile(otherFile, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(victim, []byte("never deleted"), 0o644); err != nil {
		t.Fatal(err)
	}

	ans, raw, code := runJSONDispatch(t, "chain",
		"--step", fmt.Sprintf("folder %q info", missing),
		"--step", fmt.Sprintf("file %q info", otherFile),
		"--step", fmt.Sprintf("delete %q --yes", victim),
		"--json")
	if code != 11 || ans.Status != "not-proven" {
		t.Fatalf("chain stop-on-error: code=%d status=%s raw=%s", code, ans.Status, raw)
	}
	if got := int(ans.Numbers["failedSteps"].(float64)); got != 1 {
		t.Errorf("failedSteps=%d, want 1 (%s)", got, raw)
	}
	if got := int(ans.Numbers["skippedSteps"].(float64)); got != 2 {
		t.Errorf("skippedSteps=%d, want 2 (%s)", got, raw)
	}
	if _, err := os.Stat(victim); err != nil {
		t.Fatalf("delete target %q was touched despite step 1 failure: %v", victim, err)
	}
	steps := decodeBatchSteps(t, ans.Data)
	if len(steps) != 3 {
		t.Fatalf("len(steps)=%d, want 3", len(steps))
	}
	if steps[1].Status != "skipped" || steps[1].Reason != "prior-step-failed" {
		t.Errorf("step 2 expected skipped/prior-step-failed, got %+v", steps[1])
	}
	if steps[2].Status != "skipped" || steps[2].Reason != "prior-step-failed" {
		t.Errorf("step 3 expected skipped/prior-step-failed, got %+v", steps[2])
	}
}

func TestChain_StdinWaitThenHash(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	target := filepath.Join(work, "artifact.bin")
	if err := os.WriteFile(target, []byte("stdin-chain-payload"), 0o644); err != nil {
		t.Fatal(err)
	}

	prevStdin := chainStdin
	chainStdin = strings.NewReader(fmt.Sprintf("# stdin pipeline\nwait %q --exists --timeout 5s\nhash %q\n", target, target))
	defer func() { chainStdin = prevStdin }()

	ans, raw, code := runJSONDispatch(t, "chain", "-", "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("stdin chain: code=%d status=%s raw=%s", code, ans.Status, raw)
	}
	if mode, _ := ans.Data["inputMode"].(string); mode != "stdin" {
		t.Errorf("inputMode=%q, want stdin", mode)
	}
	steps := decodeBatchSteps(t, ans.Data)
	if len(steps) != 2 || steps[0].Verb != "wait" || steps[1].Verb != "hash" {
		t.Fatalf("stdin steps unexpected: %+v", steps)
	}
}

func TestChain_StructuredJSONAndTextFileInput(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	fileA := filepath.Join(work, "a.txt")
	fileB := filepath.Join(work, "b.txt")
	if err := os.WriteFile(fileA, []byte("alpha"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fileB, []byte("beta"), 0o644); err != nil {
		t.Fatal(err)
	}

	jsonSpec := map[string]interface{}{
		"steps": []map[string]interface{}{
			{"name": "inspectA", "args": []string{"hash", fileA}},
			{"name": "inspectB", "command": fmt.Sprintf("hash %q", fileB), "require": []string{"done"}},
		},
	}
	jb, err := json.Marshal(jsonSpec)
	if err != nil {
		t.Fatal(err)
	}
	jsonPath := filepath.Join(work, "chain.json")
	if err := os.WriteFile(jsonPath, jb, 0o644); err != nil {
		t.Fatal(err)
	}

	ans, raw, code := runJSONDispatch(t, "chain", "--file", jsonPath, "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("JSON file chain: code=%d status=%s raw=%s", code, ans.Status, raw)
	}
	if mode, _ := ans.Data["inputMode"].(string); mode != "file" {
		t.Errorf("inputMode=%q, want file", mode)
	}
	steps := decodeBatchSteps(t, ans.Data)
	if len(steps) != 2 || steps[0].Name != "inspectA" || steps[1].Name != "inspectB" {
		t.Fatalf("JSON file steps unexpected: %+v", steps)
	}

	// Self-including chain file must be refused by batchOpen guard.
	selfPath := filepath.Join(work, "self.chain")
	if err := os.WriteFile(selfPath, []byte(fmt.Sprintf("chain --file %q\n", selfPath)), 0o644); err != nil {
		t.Fatal(err)
	}
	selfAns, selfRaw, selfCode := runJSONDispatch(t, "chain", "--file", selfPath, "--json")
	if selfCode == 0 || selfAns.Status == "done" {
		t.Fatalf("expected self-including chain to fail, got code=%d raw=%s", selfCode, selfRaw)
	}
}

// FILEDO-0927: Commander hands a move into a missing folder as mkdir + move with
// --keep-folder-dates, which the move pre-flight must accept as move itself does.
func TestChain_PreflightAcceptsMoveFolderDates(t *testing.T) {
	for _, flag := range []string{copyKeepFolderDatesFlag, "-keep-folder-dates"} {
		sources, err := preflightMoveSources(2, []string{"a", "to", "b", "--yes", "--on-conflict", "keep", flag})
		if err != nil {
			t.Fatalf("%s: %v", flag, err)
		}
		if len(sources) != 1 || sources[0] != "a" {
			t.Errorf("%s: sources=%q, want [a]", flag, sources)
		}
	}
}

func TestChain_PreflightRefusesBeforeStep1Runs(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	src := filepath.Join(work, "hello.txt")
	if err := os.WriteFile(src, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name       string
		step2      string
		wantCode   int
		wantReason string
	}{
		{"unknown-external-program", "powershell -Command Get-Date", 10, reasonBadArgument},
		{"invalid-verb-flag", "list " + work + " --no-such-flag", 10, reasonBadArgument},
		{"forward-ref", "file {step2.archive} info", 10, reasonBadArgument},
		{"protected-target-delete", `delete C:\Windows --yes`, 12, reasonProtectedTarget},
		{"unset-pe-env", fmt.Sprintf("%q secure pe:FILEDO_CHAIN_UNSET_ENV_TEST", src), 10, reasonBadArgument},
		{"unclosed-quote", `file "unclosed.txt info`, 10, reasonBadArgument},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dst := filepath.Join(work, "step1-out-"+tc.name)
			ans, raw, code := runJSONDispatch(t, "chain",
				"--step", fmt.Sprintf("copy %q %q", src, dst),
				"--step", tc.step2,
				"--json")
			if code != tc.wantCode {
				t.Errorf("%s: code=%d, want %d (raw=%s)", tc.name, code, tc.wantCode, raw)
			}
			if tc.wantReason != "" && ans.Reason != tc.wantReason {
				t.Errorf("%s: reason=%q, want %q (raw=%s)", tc.name, ans.Reason, tc.wantReason, raw)
			}
			if _, serr := os.Stat(dst); !os.IsNotExist(serr) {
				t.Errorf("%s: step 1 created %q despite pre-flight refusal", tc.name, dst)
			}
		})
	}

	// {prev.*} on step 1 must fail pre-flight immediately.
	dst1 := filepath.Join(work, "never-created")
	ans, raw, code := runJSONDispatch(t, "chain", "--step", fmt.Sprintf("copy {prev.archive} %q", dst1), "--json")
	if code != 10 || ans.Reason != reasonBadArgument {
		t.Errorf("prev on step 1: code=%d reason=%q raw=%s", code, ans.Reason, raw)
	}
}

func TestChain_ResultGatesFailClosed(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	searchDir := filepath.Join(work, "search")
	if err := os.MkdirAll(searchDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(searchDir, "notes.txt"), []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	victim := filepath.Join(work, "gated-victim.txt")
	if err := os.WriteFile(victim, []byte("untouched"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Gate require:nonempty must fail closed when `list` matches 0 `.log` files.
	ans, raw, code := runJSONDispatch(t, "chain",
		"--step", fmt.Sprintf("list %q --name *.log", searchDir), "--as", "scan",
		"--step", fmt.Sprintf("delete %q --yes", victim), "--require", "nonempty",
		"--json")
	if code != 10 || ans.Status != "refused" || ans.Reason != reasonGateNotMet {
		t.Fatalf("nonempty gate on 0 matches: code=%d status=%s reason=%s raw=%s", code, ans.Status, ans.Reason, raw)
	}
	if _, err := os.Stat(victim); err != nil {
		t.Fatalf("victim %q deleted despite failed nonempty gate: %v", victim, err)
	}

	// Numeric gate `scan.matchedFiles>0` passes when matching `.txt` exists.
	victim2 := filepath.Join(work, "gated-victim2.txt")
	if err := os.WriteFile(victim2, []byte("delete me"), 0o644); err != nil {
		t.Fatal(err)
	}
	ans2, raw2, code2 := runJSONDispatch(t, "chain",
		"--step", fmt.Sprintf("list %q --name *.txt", searchDir), "--as", "scan",
		"--step", fmt.Sprintf("delete %q --yes", victim2), "--require", "scan.matchedFiles>0",
		"--json")
	if code2 != 0 || ans2.Status != "done" {
		t.Fatalf("numeric gate with 1 match: code=%d status=%s raw=%s", code2, ans2.Status, raw2)
	}
	if _, err := os.Stat(victim2); !os.IsNotExist(err) {
		t.Errorf("victim2 %q should be deleted when gate passed", victim2)
	}

	// Gate require:passed fails after a Done-verdict command (e.g. list).
	ans3, raw3, code3 := runJSONDispatch(t, "chain",
		"--step", fmt.Sprintf("list %q", searchDir),
		"--step", fmt.Sprintf("file %q info", filepath.Join(searchDir, "notes.txt")), "--require", "passed",
		"--json")
	if code3 != 10 || ans3.Reason != reasonGateNotMet {
		t.Fatalf("passed gate on Done step: code=%d reason=%s raw=%s", code3, ans3.Reason, raw3)
	}
}

func TestChain_TokenSafetyAndRedaction(t *testing.T) {
	// Dotless {GUID} like \\?\Volume{...}\ must not be treated as a chain placeholder.
	volPath := `\\?\Volume{12345678-1234-1234-1234-1234567890ab}\dir`
	synth, hasPH, err := scanChainPlaceholders(volPath, 1, nil)
	if err != nil || hasPH || synth != volPath {
		t.Fatalf("dotless GUID path altered: synth=%q hasPH=%v err=%v", synth, hasPH, err)
	}

	// Escaped {{ and }} produce literal braces.
	esc, hasEscPH, err := scanChainPlaceholders("{{prev.archive}}", 1, nil)
	if err != nil || hasEscPH || esc != "{prev.archive}" {
		t.Fatalf("escaped braces unexpected: esc=%q hasPH=%v err=%v", esc, hasEscPH, err)
	}

	// Credential redaction inside chain --step strings.
	red := redactCredentialArgs([]string{"chain", "--step", `secret.txt secure p:MySecretPass99`, "--step", `backup D:\src to D:\bak p:AnotherSecret`})
	joined := strings.Join(red, " ")
	if strings.Contains(joined, "MySecretPass99") || strings.Contains(joined, "AnotherSecret") {
		t.Fatalf("password leaked in redactCredentialArgs: %s", joined)
	}
	if !strings.Contains(joined, "p:***") {
		t.Fatalf("expected p:*** placeholder in %s", joined)
	}

	// Runtime missing binding refuses cleanly with reasonMissingBinding.
	work, _ := setupUndoTestEnv(t)
	ans, raw, code := runJSONDispatch(t, "chain",
		"--step", fmt.Sprintf("list %q", work),
		"--step", "backup verify {prev.archive}",
		"--json")
	if code != 10 || ans.Reason != reasonMissingBinding {
		t.Fatalf("missing binding: code=%d reason=%s raw=%s", code, ans.Reason, raw)
	}
}

func TestChain_UndoAtomicDetailFileAndDryRun(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	f1 := filepath.Join(work, "u1.txt")
	f2 := filepath.Join(work, "u2.txt")
	if err := os.WriteFile(f1, []byte("one"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f2, []byte("two"), 0o644); err != nil {
		t.Fatal(err)
	}

	detailPath := filepath.Join(work, "chain-detail.json")
	ans, raw, code := runJSONDispatch(t, "chain",
		"--step", fmt.Sprintf("delete %q --yes", f1),
		"--step", fmt.Sprintf("delete %q --yes", f2),
		"--detail-file", detailPath,
		"--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("chain delete+delete: code=%d status=%s raw=%s", code, ans.Status, raw)
	}
	if ans.Undo == nil || !ans.Undo.Available || ans.Undo.RunID <= 0 {
		t.Fatalf("expected combined chain undo handle, got %+v (raw=%s)", ans.Undo, raw)
	}
	if ans.DetailFile != detailPath {
		t.Errorf("detailFile=%q, want %q", ans.DetailFile, detailPath)
	}
	if _, err := os.Stat(detailPath); err != nil {
		t.Errorf("detail file missing: %v", err)
	}

	// Undo the combined chain runId and verify both files return.
	uAns, uRaw, uCode := runJSONDispatch(t, "undo", fmt.Sprintf("%d", ans.Undo.RunID), "--json")
	if uCode != 0 || uAns.Status != "done" {
		t.Fatalf("chain undo: code=%d status=%s raw=%s", uCode, uAns.Status, uRaw)
	}
	for _, p := range []string{f1, f2} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("undone file %q missing after chain undo: %v", p, err)
		}
	}

	// --atomic preflight must refuse wipe inside a chain before step 1 runs.
	aAns, aRaw, aCode := runJSONDispatch(t, "chain", "--atomic",
		"--step", fmt.Sprintf("delete %q --yes", f1),
		"--step", fmt.Sprintf("%q wipe --force", work),
		"--json")
	if aCode != 10 || aAns.Reason != reasonCannotUndo {
		t.Fatalf("atomic chain wipe refusal: code=%d reason=%s raw=%s", aCode, aAns.Reason, aRaw)
	}
	if _, err := os.Stat(f1); err != nil {
		t.Errorf("f1 deleted despite atomic preflight refusal: %v", err)
	}

	// --atomic mid-chain failure rolls back step 1 cleanly.
	dst1 := filepath.Join(work, "atomic-dst1")
	mAns, mRaw, mCode := runJSONDispatch(t, "chain", "--atomic",
		"--step", fmt.Sprintf("move %q %q --yes", f1, dst1),
		"--step", fmt.Sprintf("delete %q --yes", filepath.Join(work, "does-not-exist.txt")),
		"--json")
	if mCode != 11 {
		t.Fatalf("atomic chain rollback exitCode=%d, want 11 (raw=%s)", mCode, mRaw)
	}
	rep := decodeAtomicReport(t, mAns)
	if !rep.Enabled || !rep.RolledBack || !rep.RollbackClean {
		t.Fatalf("expected clean atomic rollback, got %+v (raw=%s)", rep, mRaw)
	}
	if _, err := os.Stat(f1); err != nil {
		t.Errorf("f1 not restored after atomic chain rollback: %v", err)
	}

	// --dry-run propagates to steps without modifying disk.
	dAns, dRaw, dCode := runJSONDispatch(t, "chain", "--dry-run",
		"--step", fmt.Sprintf("delete %q --yes", f2),
		"--json")
	if dCode != 0 || dAns.Status != "done" {
		t.Fatalf("dry-run chain: code=%d status=%s raw=%s", dCode, dAns.Status, dRaw)
	}
	if _, err := os.Stat(f2); err != nil {
		t.Errorf("f2 deleted during dry-run chain: %v", err)
	}
}

func TestChain_AliasesAndCaps(t *testing.T) {
	if got := verbOf("chain"); got != "chain" {
		t.Errorf("verbOf(chain)=%q, want chain", got)
	}
	sf, sb, sd := guardrailSupport("chain")
	if sf || sb || !sd {
		t.Errorf("guardrailSupport(chain)=(%v,%v,%v), want (false,false,true)", sf, sb, sd)
	}
	caps := runModeCapsFor("chain")
	if !caps.Turbo || !caps.Background || !caps.Verified {
		t.Errorf("runModeCapsFor(chain)=%+v, want all true", caps)
	}
}

func TestChain_JSONLFileAndStdinAndMaxStepData(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	stage := filepath.Join(work, "stage dir (a & b)'s")
	src := filepath.Join(work, "src.txt")
	if err := os.WriteFile(src, []byte(strings.Repeat("payload-", 400)), 0o644); err != nil {
		t.Fatal(err)
	}

	// Build JSONL file with exact args array (spaces and quotes require no shell escaping).
	jsonlPath := filepath.Join(work, "steps.jsonl")
	b1, _ := json.Marshal(map[string]interface{}{"id": "clean_stage", "args": []string{"delete", stage, "--allow-missing", "--yes"}})
	b2, _ := json.Marshal(map[string]interface{}{"id": "make_stage", "args": []string{"mkdir", stage}})
	b3, _ := json.Marshal(map[string]interface{}{"id": "read_src", "args": []string{"read-text", src}})
	content := string(b1) + "\n\n# comment\n" + string(b2) + "\n" + string(b3) + "\n"
	if err := os.WriteFile(jsonlPath, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	ans, raw, code := runJSONDispatch(t, "chain", "--jsonl", jsonlPath, "--max-step-data", "512", "--stop-on-error", "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("chain --jsonl file: code=%d status=%s raw=%s", code, ans.Status, raw)
	}
	if ans.Data["inputMode"] != "jsonl" {
		t.Errorf("inputMode=%v, want jsonl", ans.Data["inputMode"])
	}
	if ans.Data["dataCut"] != true || int(ans.Data["dataLimitBytes"].(float64)) != 512 {
		t.Errorf("expected dataCut=true and dataLimitBytes=512, got %s", raw)
	}
	if info, err := os.Stat(stage); err != nil || !info.IsDir() {
		t.Fatalf("expected stage dir created: err=%v info=%v", err, info)
	}
	steps := decodeBatchSteps(t, ans.Data)
	if len(steps) != 3 || steps[0].Name != "clean_stage" || steps[1].Name != "make_stage" || steps[2].Name != "read_src" {
		t.Fatalf("unexpected steps: %+v", steps)
	}

	// Stdin form (`--jsonl -`) also works.
	oldStdin := chainStdin
	chainStdin = strings.NewReader(string(b1) + "\n")
	defer func() { chainStdin = oldStdin }()
	sAns, sRaw, sCode := runJSONDispatch(t, "chain", "--jsonl", "-", "--dry-run", "--json")
	if sCode != 0 || sAns.Status != "done" || sAns.Data["inputMode"] != "jsonl" {
		t.Fatalf("chain --jsonl -: code=%d status=%s raw=%s", sCode, sAns.Status, sRaw)
	}

	// Invalid JSONL row (unknown field) fails with exit 10.
	badPath := filepath.Join(work, "bad.jsonl")
	if err := os.WriteFile(badPath, []byte(`{"id":"s1","args":["exists","."],"bogus":true}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, bRaw, bCode := runJSONDispatch(t, "chain", "--jsonl", badPath, "--json"); bCode != 10 {
		t.Fatalf("bad JSONL: want exit 10, got %d (%s)", bCode, bRaw)
	}

	// Conflicting flags rejected with exit 10.
	for _, args := range [][]string{
		{"chain", "--jsonl", jsonlPath, "--file", jsonlPath, "--json"},
		{"chain", "--jsonl", jsonlPath, "--stdin", "--json"},
		{"chain", "--jsonl", jsonlPath, "--with-data=false", "--max-step-data", "1KB", "--json"},
		{"chain", "--jsonl", jsonlPath, "--max-step-data", "0", "--json"},
	} {
		if _, cRaw, cCode := runJSONDispatch(t, args...); cCode != 10 {
			t.Fatalf("expected exit 10 for %v, got %d (%s)", args, cCode, cRaw)
		}
	}
}
