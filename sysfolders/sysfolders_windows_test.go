//go:build windows

package sysfolders

import (
	"path/filepath"
	"strings"
	"testing"
)

func containsPathFold(list []string, target string) bool {
	want := strings.ToLower(filepath.Clean(target))
	for _, p := range list {
		if strings.ToLower(filepath.Clean(p)) == want {
			return true
		}
	}
	return false
}

func assertNoCaseDuplicates(t *testing.T, label string, list []string) {
	t.Helper()
	seen := make(map[string]string, len(list))
	for _, p := range list {
		key := strings.ToLower(filepath.Clean(p))
		if prev, dup := seen[key]; dup {
			t.Errorf("%s contains case-insensitive duplicate %q and %q", label, prev, p)
		}
		seen[key] = p
	}
}

func clearFolderEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{
		"SystemRoot", "windir",
		"ProgramFiles", "ProgramFiles(x86)", "ProgramW6432",
		"USERPROFILE", "LOCALAPPDATA", "SystemDrive",
	} {
		t.Setenv(k, "")
	}
}

func TestAuthoritativeAndUnionWithStrippedEnv(t *testing.T) {
	resetCacheForTest()
	clearFolderEnv(t)

	winDir := AuthoritativeWindowsDir()
	if winDir == "" || !filepath.IsAbs(winDir) {
		t.Fatalf("AuthoritativeWindowsDir() = %q, want absolute Windows path", winDir)
	}
	pf := AuthoritativeProgramFiles()
	if len(pf) == 0 {
		t.Fatalf("AuthoritativeProgramFiles() returned empty slice with stripped env")
	}
	assertNoCaseDuplicates(t, "AuthoritativeProgramFiles", pf)

	profile := AuthoritativeProfileDir()
	if profile == "" || !filepath.IsAbs(profile) {
		t.Fatalf("AuthoritativeProfileDir() = %q, want absolute profile path", profile)
	}

	if got := WindowsDir(); !strings.EqualFold(got, winDir) {
		t.Errorf("WindowsDir() = %q, want %q", got, winDir)
	}
	if list := WindowsDirs(); !containsPathFold(list, winDir) {
		t.Errorf("WindowsDirs() = %v, missing %q", list, winDir)
	} else {
		assertNoCaseDuplicates(t, "WindowsDirs", list)
	}
	if list := ProgramFilesDirs(); len(list) != len(pf) {
		t.Errorf("ProgramFilesDirs() = %v, want %v", list, pf)
	} else {
		for _, want := range pf {
			if !containsPathFold(list, want) {
				t.Errorf("ProgramFilesDirs() = %v, missing %q", list, want)
			}
		}
		assertNoCaseDuplicates(t, "ProgramFilesDirs", list)
	}
	if list := ProfileDirs(); !containsPathFold(list, profile) {
		t.Errorf("ProfileDirs() = %v, missing %q", list, profile)
	} else {
		assertNoCaseDuplicates(t, "ProfileDirs", list)
	}
	if list := ProfilesRoots(); !containsPathFold(list, filepath.Dir(profile)) {
		t.Errorf("ProfilesRoots() = %v, missing %q", list, filepath.Dir(profile))
	} else {
		assertNoCaseDuplicates(t, "ProfilesRoots", list)
	}
	wantLocal := filepath.Join(profile, "AppData", "Local")
	if list := LocalAppDataDirs(); !containsPathFold(list, wantLocal) {
		t.Errorf("LocalAppDataDirs() = %v, missing %q", list, wantLocal)
	} else {
		assertNoCaseDuplicates(t, "LocalAppDataDirs", list)
	}
}

func TestAuthoritativeIgnoresFalseEnvWhileUnionIncludesBoth(t *testing.T) {
	resetCacheForTest()
	clearFolderEnv(t)

	realWin := AuthoritativeWindowsDir()
	realPF := AuthoritativeProgramFiles()
	realProfile := AuthoritativeProfileDir()
	if realWin == "" || len(realPF) == 0 || realProfile == "" {
		t.Fatalf("authoritative discovery failed: win=%q pf=%v profile=%q", realWin, realPF, realProfile)
	}

	scratchWin := filepath.Join(t.TempDir(), "fake-win")
	scratchPF := filepath.Join(t.TempDir(), "fake-pf")
	scratchProfile := filepath.Join(t.TempDir(), "fake-profile")
	scratchLocal := filepath.Join(t.TempDir(), "fake-local")
	t.Setenv("SystemRoot", scratchWin)
	t.Setenv("ProgramFiles", scratchPF)
	t.Setenv("USERPROFILE", scratchProfile)
	t.Setenv("LOCALAPPDATA", scratchLocal)

	if got := AuthoritativeWindowsDir(); !strings.EqualFold(got, realWin) {
		t.Errorf("AuthoritativeWindowsDir() = %q, want %q", got, realWin)
	}
	if got := WindowsDir(); !strings.EqualFold(got, realWin) {
		t.Errorf("WindowsDir() = %q, want %q", got, realWin)
	}
	gotPF := AuthoritativeProgramFiles()
	if containsPathFold(gotPF, scratchPF) {
		t.Errorf("AuthoritativeProgramFiles() leaked false env path %q: %v", scratchPF, gotPF)
	}
	if got := AuthoritativeProfileDir(); containsPathFold([]string{got}, scratchProfile) {
		t.Errorf("AuthoritativeProfileDir() leaked false env path %q", scratchProfile)
	}

	winUnion := WindowsDirs()
	assertNoCaseDuplicates(t, "WindowsDirs", winUnion)
	if !containsPathFold(winUnion, realWin) || !containsPathFold(winUnion, scratchWin) {
		t.Errorf("WindowsDirs() = %v, want both %q and %q", winUnion, realWin, scratchWin)
	}

	pfUnion := ProgramFilesDirs()
	assertNoCaseDuplicates(t, "ProgramFilesDirs", pfUnion)
	if !containsPathFold(pfUnion, realPF[0]) || !containsPathFold(pfUnion, scratchPF) {
		t.Errorf("ProgramFilesDirs() = %v, want both %q and %q", pfUnion, realPF[0], scratchPF)
	}

	profUnion := ProfileDirs()
	assertNoCaseDuplicates(t, "ProfileDirs", profUnion)
	if !containsPathFold(profUnion, realProfile) || !containsPathFold(profUnion, scratchProfile) {
		t.Errorf("ProfileDirs() = %v, want both %q and %q", profUnion, realProfile, scratchProfile)
	}

	localUnion := LocalAppDataDirs()
	assertNoCaseDuplicates(t, "LocalAppDataDirs", localUnion)
	if !containsPathFold(localUnion, filepath.Join(realProfile, "AppData", "Local")) || !containsPathFold(localUnion, scratchLocal) {
		t.Errorf("LocalAppDataDirs() = %v, want both real LocalAppData and %q", localUnion, scratchLocal)
	}
}

func TestWindowsFallbackWhenOSDiscoveryFails(t *testing.T) {
	origWin := osWindowsDirFn
	origPF := osProgramFilesFn
	origProf := osProfileDirFn
	t.Cleanup(func() {
		osWindowsDirFn = origWin
		osProgramFilesFn = origPF
		osProfileDirFn = origProf
		resetCacheForTest()
	})
	osWindowsDirFn = func() string { return "" }
	resetCacheForTest()
	clearFolderEnv(t)

	if got := AuthoritativeWindowsDir(); got != "" {
		t.Errorf("AuthoritativeWindowsDir() = %q, want empty on OS failure", got)
	}
	if got := WindowsDir(); got != defaultWindowsDir {
		t.Errorf("WindowsDir() = %q, want fixed fallback %q", got, defaultWindowsDir)
	}
	if list := WindowsDirs(); len(list) != 1 || !strings.EqualFold(list[0], defaultWindowsDir) {
		t.Errorf("WindowsDirs() = %v, want [%q]", list, defaultWindowsDir)
	}
}

func TestDedupeCollapsesCaseAndSkipsRelative(t *testing.T) {
	got := Dedupe(`C:\Windows`, `c:\windows\`, `C:\WINDOWS\.`, `relative\dir`, ``, `  `)
	if len(got) != 1 || !strings.EqualFold(got[0], `C:\Windows`) {
		t.Fatalf("Dedupe() = %v, want [C:\\Windows]", got)
	}
}
