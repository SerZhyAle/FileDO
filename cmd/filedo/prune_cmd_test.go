//go:build windows

package main

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// FILEDO-1237: the four owner criteria of FILEDO-0957 on `filedo prune`.

// pruneTestFolder makes a.log (newest) .. d.log (oldest), 10 bytes each.
func pruneTestFolder(t *testing.T, work string) string {
	t.Helper()
	dir := filepath.Join(work, "cache")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for i, name := range []string{"a.log", "b.log", "c.log", "d.log"} {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("0123456789"), 0o644); err != nil {
			t.Fatal(err)
		}
		at := time.Now().Add(-time.Duration(i*10*24)*time.Hour - time.Hour)
		if err := os.Chtimes(p, at, at); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func pruneTestExists(t *testing.T, dir string, want bool, names ...string) {
	t.Helper()
	for _, n := range names {
		_, err := os.Lstat(filepath.Join(dir, n))
		if (err == nil) != want {
			t.Fatalf("%s: exists=%v, want %v", n, err == nil, want)
		}
	}
}

func pruneTestNumber(ans machineAnswer, key string) int {
	v, _ := ans.Numbers[key].(float64)
	return int(v)
}

func TestPrune_PreviewRules(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	dir := pruneTestFolder(t, work)
	for _, c := range []struct {
		args []string
		want int
	}{
		{[]string{"--older", "15d"}, 2},
		{[]string{"--keep-newest", "1"}, 3},
		{[]string{"--max-size", "25b"}, 2},
		{[]string{"--older", "15d", "--keep-newest", "3"}, 1},
		{[]string{"--older", "15d", "--pin", "d.log"}, 1},
		{[]string{"--older", "15d", "--exclude", "*.log"}, 0},
	} {
		ans, raw, code := runJSONDispatch(t, append([]string{"prune", dir, "--json"}, c.args...)...)
		if code != 0 || pruneTestNumber(ans, "candidateCount") != c.want || pruneTestNumber(ans, "removedCount") != 0 {
			t.Fatalf("%v: code=%d raw=%s", c.args, code, raw)
		}
	}
	pruneTestExists(t, dir, true, "a.log", "b.log", "c.log", "d.log")
}

func TestPrune_ApplyThenUndoAndZeroMatch(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	dir := pruneTestFolder(t, work)

	ans, raw, code := runJSONDispatch(t, "retention", dir, "--older", "100d", "--apply", "--yes", "--json")
	if code != 0 || pruneTestNumber(ans, "removedCount") != 0 || pruneTestNumber(ans, "runId") != 0 {
		t.Fatalf("zero match: code=%d raw=%s", code, raw)
	}

	ans, raw, code = runJSONDispatch(t, "prune", dir, "--older", "15d", "--apply", "--yes", "--json")
	runID := pruneTestNumber(ans, "runId")
	if code != 0 || pruneTestNumber(ans, "removedCount") != 2 || runID == 0 {
		t.Fatalf("apply: code=%d raw=%s", code, raw)
	}
	pruneTestExists(t, dir, false, "c.log", "d.log")
	pruneTestExists(t, dir, true, "a.log", "b.log")

	if _, raw, code = runJSONDispatch(t, "undo", strconv.Itoa(runID), "--json"); code != 0 {
		t.Fatalf("undo: code=%d raw=%s", code, raw)
	}
	pruneTestExists(t, dir, true, "a.log", "b.log", "c.log", "d.log")
}

func TestPrune_ProtectedTargetsRefusedWithEveryFlag(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	project := pruneTestFolder(t, work)
	if err := os.WriteFile(filepath.Join(project, "go.mod"), []byte("module x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{project, os.Getenv("SystemDrive") + `\`, os.Getenv("SystemRoot")} {
		_, raw, code := runJSONDispatch(t, "prune", target, "--keep-newest", "0", "--apply", "--permanent", "--yes", "--force", "--json")
		if code != 12 {
			t.Fatalf("%s: code=%d raw=%s", target, code, raw)
		}
	}
	pruneTestExists(t, project, true, "a.log", "d.log", "go.mod")
}

func TestPrune_LockedFileSkippedRestRemoved(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	dir := pruneTestFolder(t, work)
	name, err := windows.UTF16PtrFromString(filepath.Join(dir, "d.log"))
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)

	ans, raw, code := runJSONDispatch(t, "prune", dir, "--older", "15d", "--apply", "--permanent", "--yes", "--json")
	if code != 0 || pruneTestNumber(ans, "removedCount") != 1 || pruneTestNumber(ans, "skippedLocked") != 1 {
		t.Fatalf("locked: code=%d raw=%s", code, raw)
	}
	pruneTestExists(t, dir, false, "c.log")
	pruneTestExists(t, dir, true, "a.log", "b.log", "d.log")
}

// Neither files mode nor --units --permanent takes anything out of a project
// below the target, and the answer names it (FILEDO-1262).
func TestPrune_NestedProjectStays(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	dir := pruneTestFolder(t, work)
	repo := filepath.Join(dir, "repo", ".git")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-1000 * time.Hour)
	for _, p := range []string{filepath.Join(repo, "HEAD"), filepath.Join(dir, "repo", "main.c")} {
		if err := os.WriteFile(p, []byte("1"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{
		{"prune", dir, "--older", "15d", "--permanent", "--apply", "--yes", "--json"},
		{"prune", dir, "--units", "--older", "15d", "--permanent", "--apply", "--yes", "--json"},
	} {
		ans, raw, code := runJSONDispatch(t, args...)
		projects, _ := ans.Data["projects"].([]any)
		if code != 0 || pruneTestNumber(ans, "keptProjects") != 1 || len(projects) != 1 || pruneTestNumber(ans, "unreadableEntries") != 0 {
			t.Fatalf("code=%d raw=%s", code, raw)
		}
	}
	pruneTestExists(t, dir, false, "c.log")
	pruneTestExists(t, dir, true, "a.log", `repo\main.c`, `repo\.git\HEAD`)
}

func TestPrune_MaxFilesAndSortName(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	dir := filepath.Join(work, "logs")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Inverted mtimes: lexicographically smallest filenames have the newest mtimes.
	names := []string{
		"run-20261224-100000-1.log",
		"run-20261225-100000-2.log",
		"run-20261226-100000-3.log",
		"run-20261227-100000-4.log",
	}
	for i, n := range names {
		p := filepath.Join(dir, n)
		if err := os.WriteFile(p, []byte("0123456789"), 0o644); err != nil {
			t.Fatal(err)
		}
		at := time.Now().Add(-time.Duration(i) * time.Hour)
		if err := os.Chtimes(p, at, at); err != nil {
			t.Fatal(err)
		}
	}

	// Preview with dual bounds and --sort name: removes nothing, emits data.sort="name".
	ans, raw, code := runJSONDispatch(t, "prune", dir, "--max-files", "2", "--max-size", "25b", "--sort", "name", "--json")
	if code != 0 || ans.Data["sort"] != "name" || pruneTestNumber(ans, "candidateCount") != 2 || pruneTestNumber(ans, "removedCount") != 0 {
		t.Fatalf("preview: code=%d raw=%s", code, raw)
	}
	pruneTestExists(t, dir, true, names...)

	// Apply where size cap binds tighter than count cap: drops 2 smallest filenames.
	ans, raw, code = runJSONDispatch(t, "prune", dir, "--max-files", "3", "--max-size", "25b", "--sort", "name", "--apply", "--permanent", "--yes", "--json")
	if code != 0 || ans.Data["sort"] != "name" || pruneTestNumber(ans, "removedCount") != 2 {
		t.Fatalf("apply: code=%d raw=%s", code, raw)
	}
	pruneTestExists(t, dir, false, names[0], names[1])
	pruneTestExists(t, dir, true, names[2], names[3])

	// Alias retention with --max-files 0 selects all remaining items.
	ans, raw, code = runJSONDispatch(t, "retention", dir, "--max-files", "0", "--json")
	if code != 0 || ans.Data["sort"] != "mtime" || pruneTestNumber(ans, "candidateCount") != 2 {
		t.Fatalf("retention zero: code=%d raw=%s", code, raw)
	}

	// Validation errors and unsupported guardrails still exit 10.
	for _, bad := range [][]string{
		{"prune", dir, "--max-files", "1", "--sort", "size", "--json"},
		{"prune", dir, "--max-files", "-1", "--json"},
		{"prune", dir, "--sort", "name", "--json"},
		{"prune", dir, "--max-files", "1", "--max-bytes", "100", "--json"},
	} {
		_, raw, code = runJSONDispatch(t, bad...)
		if code != 10 {
			t.Fatalf("%v: code=%d want 10 raw=%s", bad, code, raw)
		}
	}
}
