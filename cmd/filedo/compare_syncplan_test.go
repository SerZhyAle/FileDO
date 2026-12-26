package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func syncPlanTree(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	stamp := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	for rel, body := range files {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func runSyncPlan(t *testing.T, left, right string, extra ...string) (map[string]OperationPlanItem, int) {
	t.Helper()
	out := filepath.Join(t.TempDir(), "sync.json")
	args := append([]string{"compare", left, right, "--sync-plan", "--plan-out", out, "--json"}, extra...)
	_, raw, code := runJSONDispatch(t, args...)
	plan, _, err := loadOperationPlan(out)
	if err != nil {
		t.Fatalf("no plan: %v (exit %d)\n%s", err, code, raw)
	}
	if plan.Operation != syncPlanOperation {
		t.Fatalf("operation = %q", plan.Operation)
	}
	rows := map[string]OperationPlanItem{}
	for _, it := range plan.Items {
		rows[filepath.ToSlash(it.RelPath)] = it
	}
	return rows, code
}

func wantSyncRow(t *testing.T, rows map[string]OperationPlanItem, rel, result, action string) {
	t.Helper()
	row, ok := rows[rel]
	if !ok {
		t.Fatalf("no row %q in %v", rel, rows)
	}
	if row.Result != result || row.Action != action {
		t.Errorf("%s: got %s/%s, want %s/%s", rel, row.Result, row.Action, result, action)
	}
}

func TestContentSyncPlanRowsAndRecursion(t *testing.T) {
	left := syncPlanTree(t, map[string]string{"same": "x", "diff": "aaaa", "l": "1", "sub/deep": "d"})
	right := syncPlanTree(t, map[string]string{"same": "x", "diff": "bbbb", "r": "22"})

	rows, code := runSyncPlan(t, left, right)
	if code != 0 || len(rows) != 4 {
		t.Fatalf("exit %d, rows %v", code, rows)
	}
	wantSyncRow(t, rows, "same", syncSame, syncEqual)
	wantSyncRow(t, rows, "diff", syncDifferent, syncUnresolved)
	wantSyncRow(t, rows, "l", syncOnlyLeft, syncCopyRight)
	wantSyncRow(t, rows, "r", syncOnlyRight, syncCopyLeft)
	if rows["l"].Destination.Exists || !rows["l"].Source.Exists {
		t.Error("one-sided snapshots are wrong")
	}

	rows, _ = runSyncPlan(t, left, right, "--recurse")
	wantSyncRow(t, rows, "sub/deep", syncOnlyLeft, syncCopyRight)
	if _, err := os.Stat(filepath.Join(right, "l")); !os.IsNotExist(err) {
		t.Error("the plan changed the right side")
	}
}

func TestQuickSyncPlanTrustsSizeAndTime(t *testing.T) {
	left := syncPlanTree(t, map[string]string{"a": "aaaa"})
	right := syncPlanTree(t, map[string]string{"a": "bbbb"})
	rows, _ := runSyncPlan(t, left, right, "--quick")
	wantSyncRow(t, rows, "a", syncSame, syncEqual)
}

func TestUnreadableAndCollidingSyncPlanRows(t *testing.T) {
	left := syncPlanTree(t, map[string]string{"locked/keep": "1", "name": "file"})
	right := syncPlanTree(t, map[string]string{"locked/other": "2", "name/inside": "3"})
	saved := syncReadDir
	defer func() { syncReadDir = saved }()
	syncReadDir = func(p string) ([]os.DirEntry, error) {
		if p == filepath.Join(left, "locked") {
			return nil, &os.PathError{Op: "open", Path: p, Err: fs.ErrPermission}
		}
		return saved(p)
	}
	rows, code := runSyncPlan(t, left, right, "--recurse")
	if code == 0 {
		t.Error("an unreadable folder must not end as success")
	}
	wantSyncRow(t, rows, "locked", syncUnreadable, syncUnresolved)
	wantSyncRow(t, rows, "locked/other", syncUnreadable, syncUnresolved)
	wantSyncRow(t, rows, "name", syncCollision, syncUnresolved)
	wantSyncRow(t, rows, "name/inside", syncCollision, syncUnresolved)
	for rel, row := range rows {
		if strings.HasPrefix(row.Action, "delete") {
			t.Errorf("%s defaulted to a delete", rel)
		}
	}
}

func TestRefusedSyncPlan(t *testing.T) {
	root := syncPlanTree(t, map[string]string{"sub/a": "1"})
	other := t.TempDir()
	out := filepath.Join(t.TempDir(), "p.json")
	for _, args := range [][]string{
		{"compare", root, root, "--sync-plan", "--plan-out", out},
		{"compare", root, filepath.Join(root, "sub"), "--sync-plan", "--plan-out", out},
		{"compare", root, other, "--sync-plan"},
		{"compare", root, other, "--sync-plan", "--plan-out", out, "del", "source"},
	} {
		if _, raw, code := runJSONDispatch(t, append(args, "--json")...); code != 10 {
			t.Errorf("%v: exit %d, want 10\n%s", args, code, raw)
		}
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Error("a refused run wrote a plan")
	}
}
