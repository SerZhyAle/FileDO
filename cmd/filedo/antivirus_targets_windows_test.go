package main

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

// avTree makes the named files under a fresh folder and returns its final path.
func avTree(t *testing.T, files ...string) string {
	t.Helper()
	root, err := avFinalPath(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		p := filepath.Join(root, f)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// avFakeSelector calls a folder admin-only unless it is, or holds, one of writable.
func avFakeSelector(forbidden avForbidden, writable ...string) avSelector {
	return avSelector{forbidden: forbidden, resolve: avFinalPath, adminOnly: func(dir string) error {
		for _, w := range writable {
			if strings.EqualFold(w, dir) || avBelow(w, dir) {
				return errors.New("writable")
			}
		}
		return nil
	}}
}

func avSame(t *testing.T, what string, got []string, want ...string) {
	t.Helper()
	g, w := slices.Clone(got), slices.Clone(want)
	for i := range g {
		g[i] = strings.ToLower(g[i])
	}
	for i := range w {
		w[i] = strings.ToLower(w[i])
	}
	slices.Sort(g)
	slices.Sort(w)
	if !slices.Equal(g, w) {
		t.Errorf("%s = %q, want %q", what, got, want)
	}
}

func TestAvTargetsWritableFolderGivesFiles(t *testing.T) {
	root := avTree(t, "filedo.exe", "FileDOShell.dll", "other.exe")
	exe, dll := filepath.Join(root, "filedo.exe"), filepath.Join(root, "FileDOShell.dll")
	got, err := avFakeSelector(avForbidden{}, root).targets(avInstall{ExeDir: root, InstallDir: root + `\`})
	if err != nil {
		t.Fatal(err)
	}
	avSame(t, "paths", got.Paths, exe, dll)
	avSame(t, "processes", got.Processes, exe)
	// What an earlier selection of the folder left is still removed.
	avSame(t, "stale", got.Stale, root)
}

func TestAvTargetsAdminFolderReplacesFiles(t *testing.T) {
	root := avTree(t, "filedo.exe", "FileDOShell.dll")
	exe := filepath.Join(root, "filedo.exe")
	got, err := avFakeSelector(avForbidden{}).targets(avInstall{ExeDir: root, InstallDir: root})
	if err != nil {
		t.Fatal(err)
	}
	avSame(t, "paths", got.Paths, root)
	avSame(t, "processes", got.Processes, exe)
	avSame(t, "stale", got.Stale, exe, filepath.Join(root, "FileDOShell.dll"))

	// The same folder that no installer recorded is not excluded whole.
	got, err = avFakeSelector(avForbidden{}).targets(avInstall{ExeDir: root})
	if err != nil {
		t.Fatal(err)
	}
	avSame(t, "paths without a record", got.Paths, exe, filepath.Join(root, "FileDOShell.dll"))
}

func TestAvTargetsSeparateInstallations(t *testing.T) {
	main := avTree(t, "filedo.exe", `child\filedo_check.exe`)
	commander := avTree(t, "filedo_commander.exe", `fms-share-worker\fms-share-worker.exe`)
	service := avTree(t, "filedoserv.exe")
	in := avInstall{ExeDir: main, InstallDir: main, CommanderDir: commander,
		ServiceExe: filepath.Join(service, "filedoserv.exe")}
	// A protected parent with a writable child gives files; the separate folders stand on their own.
	got, err := avFakeSelector(avForbidden{}, filepath.Join(main, "child")).targets(in)
	if err != nil {
		t.Fatal(err)
	}
	mainExe := filepath.Join(main, "filedo.exe")
	avSame(t, "paths", got.Paths, mainExe, commander, service)
	avSame(t, "processes", got.Processes, mainExe, filepath.Join(commander, "filedo_commander.exe"),
		filepath.Join(commander, `fms-share-worker\fms-share-worker.exe`), in.ServiceExe)

	// Commander inside a protected installation folder is covered by it.
	nested := avTree(t, "filedo.exe", `cmdr\filedo_commander.exe`)
	got, err = avFakeSelector(avForbidden{}).targets(avInstall{ExeDir: nested, InstallDir: nested,
		CommanderDir: filepath.Join(nested, "cmdr")})
	if err != nil {
		t.Fatal(err)
	}
	avSame(t, "nested paths", got.Paths, nested)

	// A service entry that names another program adds nothing.
	if _, err := avFakeSelector(avForbidden{}).targets(avInstall{ServiceExe: mainExe}); err == nil {
		t.Error("a selection with none of the program's files did not fail")
	}
}

func TestAvForbiddenRoots(t *testing.T) {
	f := avForbidden{Trees: []string{`C:\Users`, `C:\Windows`, `D:\Data\Documents`}, Exact: []string{`C:\Program Files`},
		Names: []string{"Downloads", "Desktop", "Temp"}}
	for _, dir := range []string{`C:\`, `D:`, `\\host\share`, `\\host\share\FileDO`, `C:\Users`, `C:\Users\me`,
		`C:\Users\me\AppData\Local\FileDO`, `C:\Windows\System32`, `E:\x\Downloads`, `E:\Desktop\FileDO`, `E:\temp`,
		`D:\Data`, `D:\Data\Documents\FileDO`, `C:\Program Files`, `c:\program files\`} {
		if !f.refuses(dir) {
			t.Errorf("%s was not refused", dir)
		}
	}
	for _, dir := range []string{`C:\Program Files\FileDO`, `D:\Apps\FileDO`, `C:\UsersOwn`} {
		if f.refuses(dir) {
			t.Errorf("%s was refused", dir)
		}
	}
	// A forbidden installation folder gives files.
	root := avTree(t, "filedo.exe")
	got, err := avFakeSelector(avForbidden{Trees: []string{root}}).targets(avInstall{ExeDir: root, InstallDir: root})
	if err != nil {
		t.Fatal(err)
	}
	avSame(t, "paths", got.Paths, filepath.Join(root, "filedo.exe"))
	avSame(t, "stale", got.Stale)
	sys := avSystemForbidden()
	for _, dir := range []string{os.TempDir(), os.Getenv("USERPROFILE"), os.Getenv("ProgramFiles"), os.Getenv("ProgramData")} {
		if !sys.refuses(dir) {
			t.Errorf("the system list does not refuse %s", dir)
		}
	}
	if sys.refuses(filepath.Join(os.Getenv("ProgramFiles"), "FileDO")) {
		t.Error("the system list refuses the installation folder")
	}
}

func TestAvAdminOnlyAccessLists(t *testing.T) {
	for _, c := range []struct {
		name, sddl string
		held       bool
	}{
		{"program files", "O:BAD:(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;0x1200a9;;;BU)(A;OICIIO;GA;;;CO)", true},
		{"users write", "O:BAD:(A;;FA;;;BA)(A;;FW;;;BU)", false},
		{"only new children are writable", "O:BAD:(A;;FA;;;BA)(A;OICIIO;GW;;;BU)", false},
		{"owned by a user", "O:BUD:(A;;FA;;;BA)", false},
	} {
		sd, err := windows.SecurityDescriptorFromString(c.sddl)
		if err != nil {
			t.Fatal(err)
		}
		if err := avHeldByAdmins(sd, avWriteRights, true); (err == nil) != c.held {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	// Real folders: one that ships with Windows, and one this test just made.
	sys, err := windows.GetSystemDirectory()
	if err != nil {
		t.Fatal(err)
	}
	if err := avAdminOnlyTree(filepath.Join(sys, `WindowsPowerShell\v1.0\Modules\Defender`)); err != nil {
		t.Errorf("a system folder is not admin-only: %v", err)
	}
	if err := avAdminOnlyTree(avTree(t, "filedo.exe")); err == nil {
		t.Error("a folder of the current user passed as admin-only")
	}
}
