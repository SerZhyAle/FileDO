//go:build windows

package main

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

// The saved chain of FILEDO-0427: one run, one undo, items from a list file.

// chainTreeSnapshot maps every entry under root to its content.
func chainTreeSnapshot(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == root {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		if d.IsDir() {
			out[rel] = "<dir>"
			return nil
		}
		b, rerr := os.ReadFile(p)
		out[rel] = string(b)
		return rerr
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// chainSelection makes two source files, their list file and an empty
// destination folder, and returns the paths.
func chainSelection(t *testing.T, work string) (src, list, far string) {
	t.Helper()
	src, far = filepath.Join(work, "Source {v.1}"), filepath.Join(work, "far")
	for _, d := range []string{src, far, filepath.Join(work, "packs")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	var items []string
	for _, name := range []string{"one.txt", "two words.bin", "three.dat"} {
		p := filepath.Join(src, name)
		if err := os.WriteFile(p, []byte("content of "+name), 0o644); err != nil {
			t.Fatal(err)
		}
		items = append(items, p)
	}
	list = filepath.Join(work, "selection {a.b}.lst")
	if err := os.WriteFile(list, []byte(strings.Join(items, "\r\n")), 0o644); err != nil {
		t.Fatal(err)
	}
	return src, list, far
}

func chainSavedFile(t *testing.T, work string, lines ...string) string {
	t.Helper()
	p := filepath.Join(work, "pack-and-send.chain")
	if err := os.WriteFile(p, []byte("# a saved chain\n"+strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func chainAnswerRunID(t *testing.T, ans machineAnswer, raw string) string {
	t.Helper()
	id, ok := ans.Data["runId"].(float64)
	if !ok || id <= 0 {
		t.Fatalf("no chain run id in %s", raw)
	}
	return strconv.Itoa(int(id))
}

func TestChainSaved_OneRunOneUndoRestoresBytes(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	_, list, far := chainSelection(t, work)
	zip := filepath.Join(work, "packs", "sel.zip")
	saved := chainSavedFile(t, work,
		fmt.Sprintf(`as:pack archive --items-from {items} to "%s" verify`, zip),
		fmt.Sprintf(`move {pack.archive} "%s" --yes`, far))
	before := chainTreeSnapshot(t, work)

	events := filepath.Join(t.TempDir(), "events.jsonl")
	em, err := InitEventManager(events)
	if err != nil {
		t.Fatal(err)
	}
	ans, raw, code := runJSONDispatch(t, "chain", "--file", saved, "--items-from", list, "--json")
	em.Close()
	globalEventManager = nil

	if code != 0 {
		t.Fatalf("chain: code=%d %s", code, raw)
	}
	if _, err := os.Stat(filepath.Join(far, "sel.zip")); err != nil {
		t.Fatalf("the archive was not moved: %v (%s)", err, raw)
	}
	if ans.Data["notUndoable"] != nil {
		t.Errorf("archive then move is undoable, got notUndoable=%v", ans.Data["notUndoable"])
	}
	stream, err := os.ReadFile(events)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Step 1 of 2: archive", "Step 2 of 2: move", "2 of 2 steps done"} {
		if !strings.Contains(string(stream), want) {
			t.Errorf("event stream misses %q:\n%s", want, stream)
		}
	}
	if n := strings.Count(string(stream), `"kind":"run"`); n != 1 {
		t.Errorf("the chain is one run on the stream, got %d run events", n)
	}

	_, undoRaw, undoCode := runJSONDispatch(t, "undo", chainAnswerRunID(t, ans, raw), "--json")
	if undoCode != 0 {
		t.Fatalf("undo: code=%d %s", undoCode, undoRaw)
	}
	if after := chainTreeSnapshot(t, work); !reflect.DeepEqual(before, after) {
		t.Errorf("undo did not restore the folder\nbefore=%v\nafter =%v\n%s", before, after, undoRaw)
	}
}

func TestChainSaved_FailedSecondStepKeepsFirstUndoable(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	_, list, far := chainSelection(t, work)
	zip := filepath.Join(work, "packs", "sel.zip")
	saved := chainSavedFile(t, work,
		fmt.Sprintf(`archive --items-from {items} to "%s"`, zip),
		fmt.Sprintf(`move "%s" "%s" --yes`, filepath.Join(work, "no-such-file"), far))
	before := chainTreeSnapshot(t, work)

	ans, raw, code := runJSONDispatch(t, "chain", "--file", saved, "--items-from", list, "--json")
	if code == 0 {
		t.Fatalf("the chain must fail at step 2: %s", raw)
	}
	if _, err := os.Stat(zip); err != nil {
		t.Fatalf("step 1 did not run: %v (%s)", err, raw)
	}
	_, undoRaw, undoCode := runJSONDispatch(t, "undo", chainAnswerRunID(t, ans, raw), "--json")
	if undoCode != 0 {
		t.Fatalf("undo: code=%d %s", undoCode, undoRaw)
	}
	if after := chainTreeSnapshot(t, work); !reflect.DeepEqual(before, after) {
		t.Errorf("undo did not restore the folder\nbefore=%v\nafter =%v", before, after)
	}
}

func TestChainSaved_UndoKeepsArchiveWhenSourceIsGone(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	src, list, _ := chainSelection(t, work)
	zip := filepath.Join(work, "packs", "sel.zip")
	ans, raw, code := runJSONDispatch(t, "chain", "--step",
		fmt.Sprintf(`archive --items-from {items} to "%s"`, zip), "--items-from", list, "--json")
	if code != 0 {
		t.Fatalf("chain: code=%d %s", code, raw)
	}
	if err := os.Remove(filepath.Join(src, "one.txt")); err != nil {
		t.Fatal(err)
	}
	_, undoRaw, _ := runJSONDispatch(t, "undo", chainAnswerRunID(t, ans, raw), "--json")
	if _, err := os.Stat(zip); err != nil {
		t.Errorf("undo removed the only copy of a gone source: %v (%s)", err, undoRaw)
	}
}

func TestChainSaved_CopyOfAListIntoAFolder(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	_, list, far := chainSelection(t, work)
	before := chainTreeSnapshot(t, work)
	ans, raw, code := runJSONDispatch(t, "chain", "--step",
		fmt.Sprintf(`copy --items-from {items} "%s"`, far), "--items-from", list, "--json")
	if code != 0 {
		t.Fatalf("chain copy: code=%d %s", code, raw)
	}
	if _, err := os.Stat(filepath.Join(far, "two words.bin")); err != nil {
		t.Fatalf("the list was not copied: %v (%s)", err, raw)
	}
	runJSONDispatch(t, "undo", chainAnswerRunID(t, ans, raw), "--json")
	if after := chainTreeSnapshot(t, work); !reflect.DeepEqual(before, after) {
		t.Errorf("undo did not restore the folder: %v", after)
	}
}

func TestChainSaved_ListFileRefusals(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	_, list, _ := chainSelection(t, work)
	before := chainTreeSnapshot(t, work)
	for name, args := range map[string][]string{
		"reads a list, got none": {"chain", "--step", "delete --items-from {items} --yes", "--json"},
		"got a list, reads none": {"chain", "--step", "wait 1ms", "--items-from", list, "--json"},
		"list is missing":        {"chain", "--step", "delete --items-from {items} --yes", "--items-from", list + ".gone", "--json"},
	} {
		_, raw, code := runJSONDispatch(t, args...)
		if code == 0 {
			t.Errorf("%s: must be refused: %s", name, raw)
		}
	}
	if after := chainTreeSnapshot(t, work); !reflect.DeepEqual(before, after) {
		t.Errorf("a refused chain changed the folder: %v", after)
	}
}

func TestChainSaved_UndoGapsNamed(t *testing.T) {
	steps := func(lines ...string) []chainStepSpec {
		var out []chainStepSpec
		for i, l := range lines {
			out = append(out, chainStepSpec{Index: i + 1, Args: strings.Fields(l)})
		}
		return out
	}
	gaps, journal := chainUndoGaps(steps(`archive a to b.zip`, `move b.zip c`, `hash c`))
	if len(gaps) != 0 || !journal[1] {
		t.Errorf("archive+move+hash: gaps=%v journal=%v", gaps, journal)
	}
	gaps, journal = chainUndoGaps(steps(`archive a to b.zip`, `delete a --permanent`))
	if len(gaps) != 2 || gaps[0].Step != 1 || gaps[1].Step != 2 || journal[1] {
		t.Errorf("archive+permanent delete: gaps=%v journal=%v", gaps, journal)
	}
	for _, line := range []string{`E: wipe`, `D:\t fill 100`, `archive a del`, `backup a to b`, `from list.lst`, `attrib a +r --permanent`} {
		if chainStepUndoGap(strings.Fields(line)) == "" {
			t.Errorf("%q must be named as not undoable", line)
		}
	}
	for _, line := range []string{`list a`, `copy a b`, `delete a`, `mkdir a`, `delete a --permanent --dry-run`, `D:\t probe`} {
		if why := chainStepUndoGap(strings.Fields(line)); why != "" {
			t.Errorf("%q named as not undoable: %s", line, why)
		}
	}
}
