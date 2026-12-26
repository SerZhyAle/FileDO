package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// FILEDO-0414: per-item clash decisions in plans, the clash list and the
// failed-items list of a run.

func listsWriteAged(t *testing.T, p, body string, mtime time.Time) {
	t.Helper()
	manyWrite(t, p, body)
	if err := os.Chtimes(p, mtime, mtime); err != nil {
		t.Fatal(err)
	}
}

func listsAnswerPath(t *testing.T, ans machineAnswer, field string) string {
	t.Helper()
	p, _ := ans.Data[field].(string)
	if p == "" {
		t.Fatalf("answer has no %s: %+v", field, ans.Data)
	}
	return p
}

func listsLines(t *testing.T, p string) []string {
	t.Helper()
	var out []string
	for _, l := range strings.Split(manyRead(t, p), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

// A plan with mixed per-item decisions: each item follows its own decision.
func TestApplyFollowsEachItemsDecision(t *testing.T) {
	wd := manyIsolate(t)
	newerFakeBin(t)
	old := time.Now().Add(-48 * time.Hour)
	now := time.Now().Add(-time.Hour)
	src, dst := filepath.Join(wd, "src"), filepath.Join(wd, "dst")
	for _, n := range []string{"r", "n", "k", "o"} {
		listsWriteAged(t, filepath.Join(src, n+".txt"), "new "+n, now)
		listsWriteAged(t, filepath.Join(dst, n+".txt"), "old "+n+" longer", old)
	}
	// o: the destination is newer, so "newer" keeps it.
	listsWriteAged(t, filepath.Join(dst, "o.txt"), "old o longer", now.Add(time.Hour))
	plan := filepath.Join(wd, "plan.json")
	if ans, code := manyDispatch(t, "copy", src, dst, "--dry-run", "--plan-out", plan); code != 0 {
		t.Fatalf("preview exit %d: %+v", code, ans)
	}
	var p OperationPlan
	if err := json.Unmarshal([]byte(manyRead(t, plan)), &p); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"r.txt": "replace", "n.txt": "rename", "k.txt": "keep", "o.txt": "newer"}
	seen := 0
	for i := range p.Items {
		base := filepath.Base(p.Items[i].Source.Path)
		if d, ok := want[base]; ok {
			if p.Items[i].Decision != planDecisionKeep {
				t.Fatalf("%s planned decision %q, want keep", base, p.Items[i].Decision)
			}
			p.Items[i].Decision = d
			seen++
		}
	}
	if seen != 4 {
		t.Fatalf("plan lists %d of the 4 clashes: %+v", seen, p.Items)
	}
	b, _ := json.Marshal(p)
	manyWrite(t, plan, string(b))

	ans, code := manyDispatch(t, "apply", plan, "--yes")
	if code != 0 {
		t.Fatalf("apply exit %d: %+v", code, ans)
	}
	checks := map[string]string{
		"r.txt": "new r", "n.txt": "old n longer", "n (2).txt": "new n",
		"k.txt": "old k longer", "o.txt": "old o longer",
	}
	for name, body := range checks {
		if got := manyRead(t, filepath.Join(dst, name)); got != body {
			t.Fatalf("%s = %q, want %q", name, got, body)
		}
	}
	if fmt.Sprint(ans.Numbers["decisionKeptFiles"]) != "2" {
		t.Fatalf("decisionKeptFiles = %v", ans.Numbers["decisionKeptFiles"])
	}
}

// A changed destination is still refused by its snapshot, whatever the decision.
func TestApplyDecisionStillChecksSnapshots(t *testing.T) {
	wd := manyIsolate(t)
	newerFakeBin(t)
	src, dst := filepath.Join(wd, "src"), filepath.Join(wd, "dst")
	manyWrite(t, filepath.Join(src, "a.txt"), "new")
	manyWrite(t, filepath.Join(dst, "a.txt"), "old one")
	plan := filepath.Join(wd, "plan.json")
	if _, code := manyDispatch(t, "copy", src, dst, "--dry-run", "--plan-out", plan); code != 0 {
		t.Fatalf("preview exit %d", code)
	}
	body := strings.Replace(manyRead(t, plan), `"decision":"keep"`, `"decision":"replace"`, 1)
	manyWrite(t, plan, body)
	manyWrite(t, filepath.Join(dst, "a.txt"), "changed meanwhile!")
	if _, code := manyDispatch(t, "apply", plan, "--yes"); code == 0 && manyRead(t, filepath.Join(dst, "a.txt")) != "changed meanwhile!" {
		t.Fatal("a destination changed after the preview was replaced")
	}
	if got := manyRead(t, filepath.Join(dst, "a.txt")); got != "changed meanwhile!" {
		t.Fatalf("a.txt = %q", got)
	}
}

// An unexpected clash is kept and listed; the clash list run again with
// "replace" sends the old copies to the Recycle Bin.
func TestUnexpectedClashKeptListedAndRedone(t *testing.T) {
	wd := manyIsolate(t)
	fb := newerFakeBin(t)
	a := filepath.Join(wd, "src", "a.txt")
	b := filepath.Join(wd, "src", "b.txt")
	manyWrite(t, a, "new a")
	manyWrite(t, b, "new b")
	dst := filepath.Join(wd, "dst")
	manyWrite(t, filepath.Join(dst, "a.txt"), "old a, a different size")

	// A kept clash leaves the run incomplete (exit 2, as before FILEDO-0414).
	// A window reads the lists from the run's card (FILEDO-0382).
	card := &runCard{}
	savedCard := runIdentity
	runIdentity = runIdentityState{card: card, cardPath: filepath.Join(wd, "card.json")}
	ans, _ := manyDispatch(t, "copy", a, b, dst)
	runIdentity = savedCard
	if got := manyRead(t, filepath.Join(dst, "b.txt")); got != "new b" {
		t.Fatalf("b.txt = %q", got)
	}
	if _, ok := ans.Data["failedList"]; ok {
		t.Fatalf("a kept clash went to the failed list: %+v", ans.Data)
	}
	if got := manyRead(t, filepath.Join(dst, "a.txt")); got != "old a, a different size" {
		t.Fatalf("an unexpected clash overwrote a.txt: %q", got)
	}
	lst := listsAnswerPath(t, ans, "clashList")
	if card.ClashList != lst || card.FailedList != "" {
		t.Fatalf("the run card names clashList=%q failedList=%q, the answer %q", card.ClashList, card.FailedList, lst)
	}
	if l := listsLines(t, lst); len(l) != 1 || !strings.EqualFold(l[0], a) {
		t.Fatalf("clash list = %v", l)
	}

	ans, code := manyDispatch(t, "copy", "--items-from", lst, dst, "replace")
	if code != 0 {
		t.Fatalf("redo exit %d: %+v", code, ans)
	}
	if got := manyRead(t, filepath.Join(dst, "a.txt")); got != "new a" {
		t.Fatalf("redo left a.txt = %q", got)
	}
	if _, ok := fb.items[strings.ToLower(filepath.Join(dst, "a.txt"))]; !ok {
		t.Fatalf("the old a.txt did not go to the Recycle Bin: %v", fb.items)
	}
	if _, ok := ans.Data["clashList"]; ok {
		t.Fatal("a clean redo still wrote a clash list")
	}
}

// A failed item is listed, and the failed list run again touches only it.
func TestFailedItemsListRetriesOnlyThose(t *testing.T) {
	wd := manyIsolate(t)
	newerFakeBin(t)
	a := filepath.Join(wd, "src", "a.txt")
	b := filepath.Join(wd, "src", "b.txt")
	manyWrite(t, a, "alpha")
	manyWrite(t, b, "bravo")
	dst := filepath.Join(wd, "dst")

	p16, err := windows.UTF16PtrFromString(b)
	if err != nil {
		t.Fatal(err)
	}
	// Share mode 0: nobody else may open b.txt while the run reads it.
	h, err := windows.CreateFile(p16, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	ans, code := manyDispatch(t, "copy", a, b, dst)
	windows.CloseHandle(h)
	if code == 0 {
		t.Fatalf("a locked item reported success: %+v", ans)
	}
	lst := listsAnswerPath(t, ans, "failedList")
	if l := listsLines(t, lst); len(l) != 1 || !strings.EqualFold(l[0], b) {
		t.Fatalf("failed list = %v", l)
	}
	// a.txt is changed in the destination: a retry of the failed list must
	// not touch it.
	manyWrite(t, filepath.Join(dst, "a.txt"), "edited after the run")
	ans, code = manyDispatch(t, "copy", "--items-from", lst, dst, "replace")
	if code != 0 {
		t.Fatalf("retry exit %d: %+v", code, ans)
	}
	if got := manyRead(t, filepath.Join(dst, "b.txt")); got != "bravo" {
		t.Fatalf("b.txt = %q", got)
	}
	if got := manyRead(t, filepath.Join(dst, "a.txt")); got != "edited after the run" {
		t.Fatalf("the retry touched a.txt: %q", got)
	}
}

func newerFakeBin(t *testing.T) *fakeRecycleBackend {
	t.Helper()
	return newFakeRecycleBackend(t)
}
