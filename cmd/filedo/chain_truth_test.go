//go:build windows

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The code, the reason and the message of a run that went on after a failure
// describe one and the same failure (FILEDO-1384).
func TestMergeFailure_KeepsOneFailureTogether(t *testing.T) {
	type f struct {
		code        int
		reason, msg string
	}
	for _, c := range []struct {
		name string
		in   []f
		want f
	}{
		{"first real failure stays", []f{{10, "bad-argument", "a"}, {1, "defect", "b"}}, f{10, "bad-argument", "a"}},
		{"a warning gives way whole", []f{{2, "partial", "a"}, {1, "defect", "b"}}, f{1, "defect", "b"}},
		{"a later warning changes nothing", []f{{1, "defect", "b"}, {2, "partial", "a"}}, f{1, "defect", "b"}},
		{"no reason borrowed from another code", []f{{1, "", "a"}, {10, "bad-argument", "b"}}, f{1, "", "a"}},
	} {
		var got f
		for _, x := range c.in {
			mergeFailure(&got.code, &got.reason, &got.msg, x.code, x.reason, x.msg)
		}
		if got != c.want {
			t.Errorf("%s: got %+v, want %+v", c.name, got, c.want)
		}
	}
}

// A later step of the same chain moves the date of a folder an earlier step
// touched; undoing the chain still gives the folder its old date back.
func TestChain_UndoGivesTouchedFolderItsDateBack(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	from, to := filepath.Join(work, "s"), filepath.Join(work, "t")
	for _, d := range []string{filepath.Join(from, "sub"), to} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(from, "sub", "a.txt"), []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	old := time.Date(2020, 3, 4, 5, 6, 8, 0, time.UTC)
	if err := os.Chtimes(to, old, old); err != nil {
		t.Fatal(err)
	}
	ans, raw, code := runJSONDispatch(t, "chain",
		"--step", fmt.Sprintf("touch %q", to),
		"--step", fmt.Sprintf("move %q %q --yes", filepath.Join(from, "sub"), to), "--json")
	if code != 0 {
		t.Fatalf("chain: code=%d %s", code, raw)
	}
	if ans.Undo == nil || ans.Undo.RunID == 0 {
		t.Fatalf("the chain offers no undo: %s", raw)
	}
	if _, raw, code = runJSONDispatch(t, "undo", fmt.Sprint(ans.Undo.RunID), "--json"); code != 0 {
		t.Fatalf("undo: code=%d %s", code, raw)
	}
	if _, err := os.Stat(filepath.Join(from, "sub", "a.txt")); err != nil {
		t.Errorf("the moved folder did not come back: %v", err)
	}
	st, err := os.Stat(to)
	if err != nil {
		t.Fatal(err)
	}
	if !st.ModTime().Equal(old) {
		t.Errorf("folder date %v, want %v", st.ModTime().UTC(), old)
	}
}

// A verb that never takes part in an atomic run is refused before step 1.
func TestChain_AtomicRefusesUnsupportedVerbBeforeStepOne(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	js := filepath.Join(work, "j.json")
	if err := os.WriteFile(js, []byte("{\"a\":1}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	first := filepath.Join(work, "first")
	for _, step := range []string{
		fmt.Sprintf("write-text %q --text hi", filepath.Join(work, "n.txt")),
		fmt.Sprintf("data patch %q --set a=2", js),
		fmt.Sprintf("fetch get http://127.0.0.1:9/x %q", filepath.Join(work, "f.bin")),
		fmt.Sprintf("prune %q --keep 1", work),
		fmt.Sprintf("delete %q --empty-only --yes", work),
	} {
		_, raw, code := runJSONDispatch(t, "chain", "--atomic", "--step", fmt.Sprintf("mkdir %q", first), "--step", step, "--json")
		if code != 10 || !strings.Contains(raw, "not supported for chain: step 2 runs ") {
			t.Errorf("%s: code=%d %s", step, code, raw)
		}
		if _, err := os.Stat(first); err == nil {
			t.Errorf("%s: step 1 ran", step)
		}
	}
	if err := preflightAtomicStepArgs("line 1", []string{"data", "get", js, "a"}); err != nil {
		t.Errorf("a reading verb was refused: %v", err)
	}
}
