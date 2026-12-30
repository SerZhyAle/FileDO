//go:build windows

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func stringSliceField(t *testing.T, data map[string]interface{}, key string) []string {
	t.Helper()
	raw, ok := data[key]
	if !ok || raw == nil {
		return nil
	}
	arr, ok := raw.([]interface{})
	if !ok {
		t.Fatalf("data.%s is %T, want array", key, raw)
	}
	out := make([]string, len(arr))
	for i, v := range arr {
		s, ok := v.(string)
		if !ok {
			t.Fatalf("data.%s[%d] is %T, want string", key, i, v)
		}
		out[i] = s
	}
	return out
}

func TestMkdir_NestedCreateAndIdempotentSecondRun(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	nested := filepath.Join(work, "a", "b", "c")

	ans, raw, code := runJSONDispatch(t, "mkdir", nested, "--json")
	if code != 0 || ans.Status != "done" || ans.Verdict != string(VerdictDone) {
		t.Fatalf("first mkdir failed: code=%d status=%s verdict=%s raw=%s", code, ans.Status, ans.Verdict, raw)
	}
	if got := int(ans.Numbers["createdFolders"].(float64)); got != 3 {
		t.Fatalf("createdFolders=%d, want 3 (%s)", got, raw)
	}
	if got := int(ans.Numbers["existingFolders"].(float64)); got != 0 {
		t.Fatalf("existingFolders=%d, want 0 (%s)", got, raw)
	}
	created := stringSliceField(t, ans.Data, "created")
	if len(created) != 3 || !strings.EqualFold(created[0], filepath.Join(work, "a")) || !strings.EqualFold(created[2], nested) {
		t.Fatalf("unexpected created list: %v (%s)", created, raw)
	}
	if ans.Undo == nil || !ans.Undo.Available || ans.Undo.RunID <= 0 || ans.Undo.Storage != "in-place" {
		t.Fatalf("expected in-place undo descriptor, got %+v (%s)", ans.Undo, raw)
	}
	if ans.Artifacts["destination"] == "" || !strings.EqualFold(ans.Artifacts["destination"], nested) {
		t.Fatalf("expected destination artifact %q, got %q (%s)", nested, ans.Artifacts["destination"], raw)
	}
	if info, err := os.Stat(nested); err != nil || !info.IsDir() {
		t.Fatalf("expected directory %q on disk: info=%v err=%v", nested, info, err)
	}

	// Second run must exit 0, create nothing, open no undo run, and say "already there".
	ans2, raw2, code2 := runJSONDispatch(t, "mkdir", nested, "--json")
	if code2 != 0 || ans2.Status != "done" {
		t.Fatalf("second mkdir failed: code=%d status=%s raw=%s", code2, ans2.Status, raw2)
	}
	if got := int(ans2.Numbers["createdFolders"].(float64)); got != 0 {
		t.Fatalf("second createdFolders=%d, want 0 (%s)", got, raw2)
	}
	if got := int(ans2.Numbers["existingFolders"].(float64)); got != 1 {
		t.Fatalf("second existingFolders=%d, want 1 (%s)", got, raw2)
	}
	if ans2.Undo != nil {
		t.Fatalf("expected no undo run on zero-change mkdir, got %+v (%s)", ans2.Undo, raw2)
	}
	sum2, _ := ans2.Data["summary"].(string)
	if !strings.Contains(strings.ToLower(sum2), "already there") {
		t.Fatalf("expected summary to mention 'already there', got %q (%s)", sum2, raw2)
	}
}

func TestMkdir_MultipleAndOverlappingPathsAndSingleLetterName(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	prevWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(work); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(prevWD) })

	// Pre-create one target so mixed created + existing output is exercised.
	existing := filepath.Join(work, "already")
	if err := os.MkdirAll(existing, 0o755); err != nil {
		t.Fatal(err)
	}

	// Include bare single-letter folder name "a" (must NOT be treated as drive A:\)
	// and overlapping nested path "a/b".
	ans, raw, code := runJSONDispatch(t, "md", "a", filepath.Join("a", "b"), existing, "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("md multi failed: code=%d status=%s raw=%s", code, ans.Status, raw)
	}
	if got := int(ans.Numbers["createdFolders"].(float64)); got != 2 {
		t.Fatalf("createdFolders=%d, want 2 (%s)", got, raw)
	}
	if got := int(ans.Numbers["existingFolders"].(float64)); got != 1 {
		t.Fatalf("existingFolders=%d, want 1 (%s)", got, raw)
	}
	for _, rel := range []string{"a", filepath.Join("a", "b")} {
		if info, serr := os.Stat(filepath.Join(work, rel)); serr != nil || !info.IsDir() {
			t.Fatalf("expected folder %q to exist: err=%v", rel, serr)
		}
	}
}

func TestMkdir_RefusesExistingFileAndFileAncestorWithoutPartialCreation(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	filePath := filepath.Join(work, "file.txt")
	if err := os.WriteFile(filePath, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	wouldCreate := filepath.Join(work, "must-not-be-created")

	// Direct file path conflict (alongside a valid first path -> all-or-nothing preflight).
	ans, raw, code := runJSONDispatch(t, "mkdir", wouldCreate, filePath, "--json")
	if code != 10 || ans.Status != "refused" || ans.Reason != reasonConflict {
		t.Fatalf("expected exit 10 refused/conflict on file, got code=%d status=%s reason=%s raw=%s", code, ans.Status, ans.Reason, raw)
	}
	if _, err := os.Lstat(wouldCreate); !os.IsNotExist(err) {
		t.Fatalf("expected %q not to be created when another target failed preflight", wouldCreate)
	}

	// File as an ancestor component (`file.txt\sub`).
	ansSub, rawSub, codeSub := runJSONDispatch(t, "mkdir", filepath.Join(filePath, "sub"), "--json")
	if codeSub != 10 || ansSub.Status != "refused" || ansSub.Reason != reasonConflict {
		t.Fatalf("expected exit 10 refused/conflict on file parent, got code=%d status=%s reason=%s raw=%s", codeSub, ansSub.Status, ansSub.Reason, rawSub)
	}
}

func TestMkdir_PathSafetyRefusesRootsTempAndReparsePoints(t *testing.T) {
	work, _ := setupUndoTestEnv(t)

	// A root that is not there is refused by its spelling (exit 12, protected-target).
	for letter := 'Z'; letter > 'C'; letter-- {
		target := string(letter) + `:\`
		if _, err := os.Stat(target); err == nil {
			continue
		}
		ans, raw, code := runJSONDispatch(t, "mkdir", target, "--json")
		if code != 12 || ans.Status != "refused" || ans.Reason != reasonProtectedTarget {
			t.Fatalf("mkdir %q: want exit 12 refused/protected-target, got code=%d status=%s reason=%s raw=%s",
				target, code, ans.Status, ans.Reason, raw)
		}
		break
	}

	// Subfolder inside %TEMP% (like work\sub) must be allowed.
	subInTemp := filepath.Join(work, "temp-sub", "leaf")
	ansOk, rawOk, codeOk := runJSONDispatch(t, "mkdir", subInTemp, "--json")
	if codeOk != 0 || ansOk.Status != "done" {
		t.Fatalf("expected subfolder under %%TEMP%% to succeed: code=%d raw=%s", codeOk, rawOk)
	}

	// Reparse point (junction) as target and as traversed ancestor must be refused.
	realDir := filepath.Join(work, "real-dir")
	if err := os.MkdirAll(realDir, 0o755); err != nil {
		t.Fatal(err)
	}
	junc := filepath.Join(work, "junc-dir")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", junc, realDir).CombinedOutput(); err != nil {
		t.Skipf("mklink /J unavailable: %v (%s)", err, string(out))
	}
	t.Cleanup(func() { _ = os.Remove(junc) })

	for _, p := range []string{junc, filepath.Join(junc, "child", "grandchild")} {
		ansJ, rawJ, codeJ := runJSONDispatch(t, "mkdir", p, "--json")
		if codeJ != 12 || ansJ.Status != "refused" || ansJ.Reason != reasonProtectedTarget {
			t.Fatalf("mkdir %q: want exit 12 refused/protected-target on junction, got code=%d status=%s reason=%s raw=%s",
				p, codeJ, ansJ.Status, ansJ.Reason, rawJ)
		}
	}
}

// A folder that is there needs nothing, protected or not (FILEDO-1976); a
// missing one inside a protected tree is still refused.
func TestMkdir_ExistingProtectedFolderIsAlreadyThere(t *testing.T) {
	setupUndoTestEnv(t)
	systemRoot := os.Getenv("SystemRoot")
	if systemRoot == "" {
		t.Skip("no SystemRoot")
	}
	for _, target := range []string{os.TempDir(), systemRoot, filepath.VolumeName(systemRoot) + `\`} {
		ans, raw, code := runJSONDispatch(t, "mkdir", target, "--json")
		if code != 0 || ans.Status != "done" || ans.Undo != nil {
			t.Fatalf("mkdir %q: want done with no undo, got code=%d raw=%s", target, code, raw)
		}
		if ans.Numbers["createdFolders"].(float64) != 0 || ans.Numbers["existingFolders"].(float64) != 1 {
			t.Fatalf("mkdir %q: want 0 created and 1 existing, got %s", target, raw)
		}
	}

	missing := filepath.Join(systemRoot, "filedo-1976-must-not-exist")
	ans, raw, code := runJSONDispatch(t, "mkdir", missing, "--dry-run", "--json")
	if code != 12 || ans.Reason != reasonProtectedTarget {
		t.Fatalf("mkdir %q: want exit 12 protected-target, got code=%d raw=%s", missing, code, raw)
	}
}

func TestMkdir_UndoRemovesEmptyAndKeepsNonEmpty(t *testing.T) {
	work, _ := setupUndoTestEnv(t)

	// Case 1: all created levels empty -> undo removes every created level.
	nested := filepath.Join(work, "u1", "u2", "u3")
	ans, raw, code := runJSONDispatch(t, "mkdir", nested, "--json")
	if code != 0 || ans.Undo == nil || ans.Undo.RunID <= 0 {
		t.Fatalf("mkdir failed: code=%d raw=%s", code, raw)
	}
	runIDStr := strconv.FormatInt(ans.Undo.RunID, 10)
	uAns, uRaw, uCode := runJSONDispatch(t, "undo", runIDStr, "--json")
	if uCode != 0 || uAns.Status != "done" {
		t.Fatalf("undo mkdir failed: code=%d raw=%s", uCode, uRaw)
	}
	if got := int(uAns.Numbers["restoredCount"].(float64)); got != 3 {
		t.Fatalf("undo restoredCount=%d, want 3 (%s)", got, uRaw)
	}
	if _, err := os.Lstat(filepath.Join(work, "u1")); !os.IsNotExist(err) {
		t.Fatalf("expected u1 removed by undo, err=%v", err)
	}

	// Case 2: file placed in middle level -> undo removes empty leaf, keeps non-empty parent and root.
	nested2 := filepath.Join(work, "k1", "k2", "k3")
	ans2, raw2, code2 := runJSONDispatch(t, "mkdir", nested2, "--json")
	if code2 != 0 || ans2.Undo == nil || ans2.Undo.RunID <= 0 {
		t.Fatalf("second mkdir failed: code=%d raw=%s", code2, raw2)
	}
	keepFile := filepath.Join(work, "k1", "k2", "keep.txt")
	if err := os.WriteFile(keepFile, []byte("keep me"), 0o644); err != nil {
		t.Fatal(err)
	}
	uAns2, uRaw2, uCode2 := runJSONDispatch(t, "undo", strconv.FormatInt(ans2.Undo.RunID, 10), "--json")
	if uCode2 != 0 || uAns2.Status != "done" {
		t.Fatalf("undo non-empty mkdir failed: code=%d raw=%s", uCode2, uRaw2)
	}
	if _, err := os.Lstat(nested2); !os.IsNotExist(err) {
		t.Fatalf("expected empty leaf k3 removed by undo, err=%v", err)
	}
	if _, err := os.Stat(keepFile); err != nil {
		t.Fatalf("expected file inside non-empty k2 to survive undo: %v", err)
	}

	// Case 3: --permanent creates folders without an undo journal.
	permDir := filepath.Join(work, "perm", "sub")
	pAns, pRaw, pCode := runJSONDispatch(t, "mkdir", permDir, "--permanent", "--json")
	if pCode != 0 || pAns.Status != "done" {
		t.Fatalf("mkdir --permanent failed: code=%d raw=%s", pCode, pRaw)
	}
	if pAns.Undo == nil || pAns.Undo.Available || pAns.Undo.Storage != "none" {
		t.Fatalf("expected unavailable undo on --permanent, got %+v (%s)", pAns.Undo, pRaw)
	}
}

func TestMkdir_DryRunPlanOutAndApply(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	planFile := filepath.Join(work, "mkdir-plan.json")
	target := filepath.Join(work, "p1", "p2")

	// Dry run + plan-out must not touch disk.
	dAns, dRaw, dCode := runJSONDispatch(t, "mkdir", target, "--dry-run", "--plan-out", planFile, "--json")
	if dCode != 0 || dAns.Status != "done" {
		t.Fatalf("mkdir --dry-run --plan-out failed: code=%d raw=%s", dCode, dRaw)
	}
	if got := int(dAns.Numbers["plannedFolders"].(float64)); got != 2 {
		t.Fatalf("plannedFolders=%d, want 2 (%s)", got, dRaw)
	}
	if _, err := os.Lstat(filepath.Join(work, "p1")); !os.IsNotExist(err) {
		t.Fatalf("dry run must not create folders, err=%v", err)
	}
	rawPlan, err := os.ReadFile(planFile)
	if err != nil {
		t.Fatalf("plan file missing: %v", err)
	}
	var opPlan OperationPlan
	if err := json.Unmarshal(rawPlan, &opPlan); err != nil {
		t.Fatalf("plan JSON invalid: %v", err)
	}
	if opPlan.Operation != "mkdir" || len(opPlan.Items) != 2 {
		t.Fatalf("unexpected plan: op=%q items=%d", opPlan.Operation, len(opPlan.Items))
	}

	// Apply executes the plan and records an undo run.
	aAns, aRaw, aCode := runJSONDispatch(t, "apply", planFile, "--json")
	if aCode != 0 || aAns.Status != "done" {
		t.Fatalf("apply mkdir plan failed: code=%d raw=%s", aCode, aRaw)
	}
	if got := int(aAns.Numbers["createdFolders"].(float64)); got != 2 {
		t.Fatalf("apply createdFolders=%d, want 2 (%s)", got, aRaw)
	}
	if aAns.Undo == nil || !aAns.Undo.Available || aAns.Undo.RunID <= 0 {
		t.Fatalf("expected undo run from apply mkdir, got %+v (%s)", aAns.Undo, aRaw)
	}
	if info, err := os.Stat(target); err != nil || !info.IsDir() {
		t.Fatalf("apply did not create %q: err=%v", target, err)
	}

	// Second apply skips already-existing folders cleanly.
	aAns2, aRaw2, aCode2 := runJSONDispatch(t, "apply", planFile, "--json")
	if aCode2 != 0 || aAns2.Status != "done" {
		t.Fatalf("second apply failed: code=%d raw=%s", aCode2, aRaw2)
	}
	if got := int(aAns2.Numbers["createdFolders"].(float64)); got != 0 {
		t.Fatalf("second apply createdFolders=%d, want 0 (%s)", got, aRaw2)
	}
	if got := int(aAns2.Numbers["staleSkipped"].(float64)); got != 2 {
		t.Fatalf("second apply staleSkipped=%d, want 2 (%s)", got, aRaw2)
	}

	// Undo removes the created dirs, then placing a file at p1 causes apply to refuse with conflict.
	_, _, uCode := runJSONDispatch(t, "undo", strconv.FormatInt(aAns.Undo.RunID, 10), "--json")
	if uCode != 0 {
		t.Fatalf("undo after apply failed: code=%d", uCode)
	}
	if err := os.WriteFile(filepath.Join(work, "p1"), []byte("blocker"), 0o644); err != nil {
		t.Fatal(err)
	}
	cAns, cRaw, cCode := runJSONDispatch(t, "apply", planFile, "--json")
	if cCode != 10 || cAns.Status != "refused" || cAns.Reason != reasonConflict {
		t.Fatalf("expected conflict on apply when file blocks planned dir: code=%d status=%s reason=%s raw=%s",
			cCode, cAns.Status, cAns.Reason, cRaw)
	}
}

func TestMkdir_ChainBindingUndoAndAtomicRollback(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	src := filepath.Join(work, "src")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "item.txt"), []byte("payload"), 0o644); err != nil {
		t.Fatal(err)
	}
	outDir := filepath.Join(work, "chain-out", "nested")

	// Chain: mkdir -> copy into {d.artifact}, then undo the chain run in reverse order.
	ans, raw, code := runJSONDispatch(t, "chain",
		"--step", fmt.Sprintf("mkdir %q", outDir), "--as", "d",
		"--step", fmt.Sprintf("copy %q {d.artifact}", src), "--require", "d:nonempty",
		"--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("chain mkdir+copy failed: code=%d raw=%s", code, raw)
	}
	if ans.Undo == nil || !ans.Undo.Available || ans.Undo.RunID <= 0 {
		t.Fatalf("expected chain undo run, got %+v (%s)", ans.Undo, raw)
	}
	if _, err := os.Stat(filepath.Join(outDir, "item.txt")); err != nil {
		t.Fatalf("copied file missing in chain destination: %v", err)
	}

	uAns, uRaw, uCode := runJSONDispatch(t, "undo", strconv.FormatInt(ans.Undo.RunID, 10), "--json")
	if uCode != 0 || uAns.Status != "done" {
		t.Fatalf("undo chain failed: code=%d raw=%s", uCode, uRaw)
	}
	if _, err := os.Lstat(filepath.Join(work, "chain-out")); !os.IsNotExist(err) {
		t.Fatalf("expected chain undo to remove both copied file and created folders, err=%v", err)
	}

	// Chain --atomic: step 1 creates folders, step 2 fails on missing source -> step 1 folders rolled back.
	atomicDir := filepath.Join(work, "atomic-out", "sub")
	missingSrc := filepath.Join(work, "does-not-exist-src")
	atAns, atRaw, atCode := runJSONDispatch(t, "chain", "--atomic",
		"--step", fmt.Sprintf("mkdir %q", atomicDir),
		"--step", fmt.Sprintf("copy %q %q", missingSrc, atomicDir),
		"--json")
	if atCode == 0 {
		t.Fatalf("expected atomic chain to fail on missing source: raw=%s", atRaw)
	}
	if _, err := os.Lstat(filepath.Join(work, "atomic-out")); !os.IsNotExist(err) {
		t.Fatalf("expected atomic chain rollback to remove %q, err=%v (%s)", atomicDir, err, atRaw)
	}
	if atAns.Data["artifactsRemaining"] != false {
		t.Fatalf("expected artifactsRemaining=false after clean atomic rollback: %s", atRaw)
	}
}
