//go:build windows

package main

import (
	"os"
	"path/filepath"
	"testing"

	"filedo/statedir"
	"filedo/sysfolders"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

func TestTempdirSetRestore(t *testing.T) {
	state, root := t.TempDir(), t.TempDir()
	t.Setenv(statedir.EnvOverride, state)

	store := map[string]tempSaved{}
	writes := 0
	good := tempDriveFacts{DriveType: windows.DRIVE_FIXED, FileSystem: "NTFS", Bus: 17}
	facts, owned := good, true

	oldR, oldW, oldF, oldO, oldA, oldB := tempRegReadFn, tempRegWriteFn, tempDriveFactsFn, tempOwnerOKFn, tempACLFn, tempBroadcastFn
	t.Cleanup(func() {
		tempRegReadFn, tempRegWriteFn, tempDriveFactsFn, tempOwnerOKFn, tempACLFn, tempBroadcastFn = oldR, oldW, oldF, oldO, oldA, oldB
	})
	tempRegReadFn = func(_ bool, name string) (string, uint32, error) {
		v := store[name]
		if !v.Present {
			return "", 0, registry.ErrNotExist
		}
		if v.Type == "REG_SZ" {
			return v.Raw, registry.SZ, nil
		}
		return v.Raw, registry.EXPAND_SZ, nil
	}
	tempRegWriteFn = func(name string, v tempSaved) error { writes++; store[name] = v; return nil }
	tempDriveFactsFn = func(string) (tempDriveFacts, error) { return facts, nil }
	tempOwnerOKFn = func(string) (bool, error) { return owned, nil }
	tempACLFn = func(string) error { return nil }
	tempBroadcastFn = func() {}

	run := func(action string, args ...string) error {
		return handleTempdirWrite(action, args, &HistoryLogger{})
	}
	original := map[string]tempSaved{
		"TEMP": {Present: true, Type: "REG_EXPAND_SZ", Raw: `%USERPROFILE%\x`},
		"TMP":  {}, // not set
	}
	reset := func() {
		for k, v := range original {
			store[k] = v
		}
		writes, facts, owned = 0, good, true
	}
	reset()

	full := filepath.Join(root, "full")
	if err := os.MkdirAll(filepath.Join(full, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(full, "sub", "f")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	fresh := filepath.Join(root, "fresh")

	refusals := []struct {
		name, path string
		code       int
		prepare    func()
	}{
		{"percent", `D:\a%b`, 10, nil},
		{"semicolon", `D:\a;b`, 10, nil},
		{"drive root", `D:\`, 12, nil},
		{"network path", `\\server\share\t`, 12, nil},
		{"windows tree", filepath.Join(os.Getenv("SystemRoot"), "Temp", "x"), 12, nil},
		{"filedo data", filepath.Join(state, "t"), 12, nil},
		{"file", file, 10, nil},
		{"not empty", full, 10, nil},
		{"foreign owner", t.TempDir(), 12, func() { owned = false }},
		{"network drive", fresh, 12, func() { facts.DriveType = windows.DRIVE_REMOTE }},
		{"removable", fresh, 12, func() { facts.Removable = true }},
		{"optical", fresh, 12, func() { facts.DriveType = windows.DRIVE_CDROM }},
		{"ram disk", fresh, 12, func() { facts.DriveType = windows.DRIVE_RAMDISK }},
		{"subst", fresh, 12, func() { facts.Subst = true }},
		{"virtual disk", fresh, 12, func() { facts.Bus = 15 }},
		{"fat32", fresh, 12, func() { facts.FileSystem = "FAT32" }},
	}
	for _, c := range refusals {
		reset()
		if c.prepare != nil {
			c.prepare()
		}
		err := run("set", c.path, "-y")
		want := reasonProtectedTarget
		if c.code == 10 {
			want = reasonBadArgument
		}
		if err == nil || failureExitCode(err) != c.code || jsonRefusalReason(err) != want {
			t.Errorf("%s: got %v, want exit %d %s", c.name, err, c.code, want)
		}
		if writes != 0 {
			t.Errorf("%s: wrote %d values", c.name, writes)
		}
	}

	reset()
	saved := filepath.Join(state, tempSavedName)
	prevDry := setActiveDryRun(DryRunOptions{DryRun: true})
	err := run("set", fresh)
	setActiveDryRun(prevDry)
	if _, serr := os.Stat(fresh); err != nil || writes != 0 || !os.IsNotExist(serr) {
		t.Fatalf("dry run: err %v, writes %d, folder %v", err, writes, serr)
	}

	for _, dir := range []string{fresh, filepath.Join(root, "second")} {
		if err := run("set", dir, "-y"); err != nil {
			t.Fatal(err)
		}
		if store["TEMP"].Raw != dir || store["TMP"].Raw != dir {
			t.Fatalf("set %s: %+v", dir, store)
		}
	}
	if err := run("restore", "-y"); err != nil {
		t.Fatal(err)
	}
	if store["TEMP"] != original["TEMP"] || store["TMP"] != original["TMP"] {
		t.Fatalf("restore: %+v", store)
	}
	if _, err := os.Stat(saved); !os.IsNotExist(err) {
		t.Fatalf("record left: %v", err)
	}

	if err := run("restore", "-y"); err != nil {
		t.Fatal(err)
	}
	def := tempSaved{Present: true, Type: "REG_EXPAND_SZ", Raw: tempDefault}
	if store["TEMP"] != def || store["TMP"] != def {
		t.Fatalf("restore without a record: %+v", store)
	}
}

// The real access list, on a scratch folder only.
func TestTempdirPrivateACL(t *testing.T) {
	dir := t.TempDir()
	if ok, err := tempOwnerTrusted(dir); err != nil || !ok {
		t.Fatalf("own folder not trusted: %v %v", ok, err)
	}
	if err := setPrivateACL(dir); err != nil {
		t.Fatal(err)
	}
	sd, err := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	control, _, err := sd.Control()
	if err != nil || control&windows.SE_DACL_PROTECTED == 0 {
		t.Errorf("inheritance is not off: %v %v", sd.String(), err)
	}
	dacl, _, err := sd.DACL()
	if err != nil || dacl.AceCount != 3 {
		t.Errorf("want three entries: %v %v", sd.String(), err)
	}
}

func TestTempdirSetRefusesWindowsAndProgramFilesWithStrippedEnv(t *testing.T) {
	realWin := sysfolders.AuthoritativeWindowsDir()
	realPF := sysfolders.AuthoritativeProgramFiles()
	if realWin == "" || len(realPF) == 0 {
		t.Fatalf("authoritative discovery failed: win=%q pf=%v", realWin, realPF)
	}
	t.Setenv(statedir.EnvOverride, t.TempDir())
	for _, k := range []string{"SystemRoot", "windir", "ProgramFiles", "ProgramFiles(x86)", "ProgramW6432", "LOCALAPPDATA"} {
		t.Setenv(k, "")
	}

	writes := 0
	oldW, oldF, oldO := tempRegWriteFn, tempDriveFactsFn, tempOwnerOKFn
	t.Cleanup(func() {
		tempRegWriteFn, tempDriveFactsFn, tempOwnerOKFn = oldW, oldF, oldO
	})
	tempRegWriteFn = func(string, tempSaved) error { writes++; return nil }
	tempDriveFactsFn = func(string) (tempDriveFacts, error) {
		return tempDriveFacts{DriveType: windows.DRIVE_FIXED, FileSystem: "NTFS", Bus: 17}, nil
	}
	tempOwnerOKFn = func(string) (bool, error) { return true, nil }

	targets := []string{filepath.Join(realWin, "Temp", "x")}
	for _, pf := range realPF {
		targets = append(targets, filepath.Join(pf, "x"))
	}
	for _, p := range targets {
		err := handleTempdirWrite("set", []string{p, "-y"}, &HistoryLogger{})
		if err == nil || failureExitCode(err) != 12 || jsonRefusalReason(err) != reasonProtectedTarget {
			t.Errorf("set %q with stripped env: got %v, want exit 12 %s", p, err, reasonProtectedTarget)
		}
	}
	if writes != 0 {
		t.Fatalf("wrote %d registry values on refused targets", writes)
	}
}
