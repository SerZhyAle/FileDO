package prune

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filedo/sysfolders"

	"golang.org/x/sys/windows"
)

func wantRefused(t *testing.T, path, kind string) {
	t.Helper()
	err := CheckSafeTarget(path)
	var pe *ProtectedTargetError
	if !errors.As(err, &pe) {
		t.Errorf("CheckSafeTarget(%q) = %v, want a refusal", path, err)
		return
	}
	if kind != "" && pe.Kind != kind {
		t.Errorf("CheckSafeTarget(%q) kind = %s (%s), want %s", path, pe.Kind, pe.Reason, kind)
	}
}

func wantAllowed(t *testing.T, path string) {
	t.Helper()
	if err := CheckSafeTarget(path); err != nil {
		t.Errorf("CheckSafeTarget(%q) = %v, want allowed", path, err)
	}
}

func TestCheckSafeTargetRootSpellings(t *testing.T) {
	for _, p := range []string{
		"", "   ", `C:`, `C:\`, `D:/`, `D:\.`, `\`, `C:\Windows\..`, `\\?\C:\`,
		`\\.\C:`, `\\.\PhysicalDrive0`, `\\?\PhysicalDrive0`,
		`\\server\share`, `\\server\share\`, `\\?\UNC\server\share`,
		`\\?\Volume{00000000-0000-0000-0000-000000000000}\`,
	} {
		wantRefused(t, p, KindRootSpelling)
	}
}

func TestCheckSafeTargetSystemFolders(t *testing.T) {
	windir := os.Getenv("SystemRoot")
	programs := os.Getenv("ProgramFiles")
	profile := os.Getenv("USERPROFILE")
	for _, p := range []string{
		windir, filepath.Join(windir, "System32"), filepath.Join(windir, "Temp"),
		programs, filepath.Join(programs, "Common Files"), os.Getenv("ProgramFiles(x86)"),
		os.Getenv("ProgramData"), profile, filepath.Dir(profile),
		filepath.Join(profile, "Documents"), filepath.Join(os.Getenv("LOCALAPPDATA"), "FileDO"),
		os.TempDir(),
	} {
		wantRefused(t, p, KindSystemFolder)
	}
	if above := filepath.Dir(os.TempDir()); above == filepath.VolumeName(above)+`\` {
		wantRefused(t, above, KindRootSpelling) // the temporary folder lies in the root of its drive
	} else {
		wantRefused(t, above, KindSystemFolder)
	}

	sub := t.TempDir() // a folder below %TEMP%
	wantAllowed(t, sub)

	state := filepath.Join(sub, "state")
	t.Setenv("FILEDO_STATE_DIR", state)
	wantRefused(t, state, KindSystemFolder)
	wantRefused(t, filepath.Join(state, "below"), KindSystemFolder)
	wantRefused(t, sub, KindSystemFolder) // it holds the state folder

	t.Chdir(t.TempDir())
	wantAllowed(t, ".")
}

func TestCheckSafeTargetProjectRoot(t *testing.T) {
	for _, marker := range append([]string{"app.SLN"}, projectMarkers...) {
		repo := t.TempDir()
		writeSizedFile(t, filepath.Join(repo, marker), 1, time.Now())
		sub := filepath.Join(repo, "logs")
		if err := os.Mkdir(sub, 0o755); err != nil {
			t.Fatal(err)
		}
		wantRefused(t, repo, KindProjectRoot)
		wantAllowed(t, sub)
	}
}

func TestCheckSafeTargetReparsePoint(t *testing.T) {
	base := t.TempDir()
	real := filepath.Join(base, "real")
	link := filepath.Join(base, "link")
	if err := os.Mkdir(real, 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, real).CombinedOutput(); err != nil {
		t.Fatalf("mklink: %v: %s", err, out)
	}
	t.Cleanup(func() { _ = os.Remove(link) })
	wantRefused(t, link, KindReparsePoint)
	wantRefused(t, link+`\`, KindReparsePoint)
}

// holdOpen keeps path open the way a program that allows no deletion does.
func holdOpen(t *testing.T, path string) {
	t.Helper()
	f, err := os.Open(path) // Go shares read and write, not delete
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
}

func planAll(t *testing.T, root string, units bool) *Plan {
	t.Helper()
	plan, err := BuildPlan(root, Policy{HasKeepNewest: true, Units: units}, PlanOptions{LockChecker: ProbeItemLock})
	if err != nil {
		t.Fatal(err)
	}
	return plan
}

func TestProbeItemLockFile(t *testing.T) {
	root := t.TempDir()
	old := time.Now().Add(-time.Hour)
	writeSizedFile(t, filepath.Join(root, "free.log"), 3, old)
	writeSizedFile(t, filepath.Join(root, "held.log"), 3, old)
	holdOpen(t, filepath.Join(root, "held.log"))

	plan := planAll(t, root, false)
	if len(plan.Candidates) != 1 || plan.Candidates[0].Name != "free.log" {
		t.Fatalf("candidates = %+v", plan.Candidates)
	}
	if len(plan.SkippedLocked) != 1 || !strings.Contains(plan.SkippedLocked[0].Reason, lockedOpen) {
		t.Fatalf("skipped = %+v", plan.SkippedLocked)
	}

	free := plan.Candidates[0]
	writeSizedFile(t, free.Path, 5, old)
	if locked, reason := ProbeItemLock(free); !locked || reason != lockedChanging {
		t.Fatalf("changed file: locked=%v reason=%q", locked, reason)
	}
}

func TestProbeItemLockUnit(t *testing.T) {
	root := t.TempDir()
	old := time.Now().Add(-time.Hour)
	writeSizedFile(t, filepath.Join(root, "run_20260101", "a", "one.bin"), 3, old)
	writeSizedFile(t, filepath.Join(root, "run_20260102", "a", "one.bin"), 3, old)
	writeSizedFile(t, filepath.Join(root, "run_20260102", "two.bin"), 3, old)
	holdOpen(t, filepath.Join(root, "run_20260102", "a", "one.bin"))

	plan := planAll(t, root, true)
	if len(plan.Candidates) != 1 || plan.Candidates[0].Name != "run_20260101" {
		t.Fatalf("candidates = %+v, skipped = %+v", plan.Candidates, plan.SkippedLocked)
	}
	if len(plan.SkippedLocked) != 1 || !strings.Contains(plan.SkippedLocked[0].Reason, "contains locked file: a/one.bin") {
		t.Fatalf("skipped = %+v", plan.SkippedLocked)
	}

	// Same size, new content: only the newest file time shows it.
	free := plan.Candidates[0]
	writeSizedFile(t, filepath.Join(free.Path, "a", "one.bin"), 3, time.Now())
	if err := os.Chtimes(filepath.Join(free.Path, "a", "one.bin"), time.Now(), time.Now()); err != nil {
		t.Fatal(err)
	}
	if locked, reason := ProbeItemLock(free); !locked {
		t.Fatalf("changed unit not skipped: %q", reason)
	}
}

func TestProbeItemLockHeldFolderInUnit(t *testing.T) {
	root := t.TempDir()
	inner := filepath.Join(root, "unit", "cwd")
	if err := os.MkdirAll(inner, 0o755); err != nil {
		t.Fatal(err)
	}
	name, err := windows.UTF16PtrFromString(inner)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(name, windows.FILE_LIST_DIRECTORY,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)

	locked, reason := ProbeItemLock(Item{Path: filepath.Join(root, "unit"), IsDir: true})
	if !locked || !strings.Contains(reason, "contains locked folder: cwd") {
		t.Fatalf("locked=%v reason=%q", locked, reason)
	}
}

func TestCheckSafeTargetStrippedEnv(t *testing.T) {
	realWin := sysfolders.AuthoritativeWindowsDir()
	realPF := sysfolders.AuthoritativeProgramFiles()
	realProfile := sysfolders.AuthoritativeProfileDir()
	if realWin == "" || len(realPF) == 0 || realProfile == "" {
		t.Fatalf("authoritative discovery failed: win=%q pf=%v profile=%q", realWin, realPF, realProfile)
	}

	for _, k := range []string{
		"SystemRoot", "windir",
		"ProgramFiles", "ProgramFiles(x86)", "ProgramW6432",
		"USERPROFILE", "LOCALAPPDATA", "SystemDrive",
	} {
		t.Setenv(k, "")
	}

	seen := make(map[string]string)
	for _, pf := range protectedFolders() {
		key := strings.ToLower(filepath.Clean(pf.path))
		if prev, dup := seen[key]; dup {
			t.Errorf("protectedFolders contains case-insensitive duplicate %q and %q", prev, pf.path)
		}
		seen[key] = pf.path
	}

	targets := []string{
		realWin,
		filepath.Join(realWin, "System32"),
		realProfile,
		filepath.Join(realProfile, "AppData", "Local", "FileDO"),
	}
	targets = append(targets, realPF...)
	for _, p := range targets {
		wantRefused(t, p, KindSystemFolder)
	}
}
