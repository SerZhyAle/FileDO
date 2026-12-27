//go:build windows

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows/registry"
)

// SIBLING-INVOCATION 0.2 rule 1, the first-start half (FILEDO-0567). The decisions are pure and
// tested as tables; the registry round trip and the start hook run against a scratch HKCU key
// through FILEDO_SIBLING_REG_ROOT, never the developer's own record.

func siblingExistsSet(paths ...string) func(string) bool {
	set := map[string]bool{}
	for _, p := range paths {
		set[strings.ToLower(p)] = true
	}
	return func(p string) bool { return set[strings.ToLower(p)] }
}

func siblingSameByName(a, b string) bool { return strings.EqualFold(a, b) }

func TestSiblingSelfRecord(t *testing.T) {
	none := siblingExistsSet()
	cases := []struct {
		name      string
		exe       string
		packaged  bool
		alias     string
		exists    func(string) bool
		wantOK    bool
		wantExe   string
		wantChann string
	}{
		{"hand copy", `D:\tools\filedo.exe`, false, "", none, true, `D:\tools\filedo.exe`, "copy"},
		{"winget portable", `C:\Users\u\AppData\Local\Microsoft\WinGet\Packages\SerZhyAle.FileDO_x\filedo.exe`, false, "", none, true,
			`C:\Users\u\AppData\Local\Microsoft\WinGet\Packages\SerZhyAle.FileDO_x\filedo.exe`, "winget"},
		{"relative path is never recorded", `filedo.exe`, false, "", none, false, "", ""},
		{"store build with alias records the alias", `C:\Program Files\WindowsApps\SZA.FileDO_1\filedo.exe`, true,
			`C:\Users\u\AppData\Local\Microsoft\WindowsApps\filedo.exe`,
			siblingExistsSet(`C:\Users\u\AppData\Local\Microsoft\WindowsApps\filedo.exe`), true,
			`C:\Users\u\AppData\Local\Microsoft\WindowsApps\filedo.exe`, "msix"},
		{"store build without the alias writes nothing", `C:\Program Files\WindowsApps\SZA.FileDO_1\filedo.exe`, true,
			`C:\Users\u\AppData\Local\Microsoft\WindowsApps\filedo.exe`, none, false, "", ""},
		{"store build with no alias path writes nothing", `C:\Program Files\WindowsApps\SZA.FileDO_1\filedo.exe`, true, "", none, false, "", ""},
	}
	for _, c := range cases {
		got, ok := siblingSelfRecord(c.exe, c.packaged, c.alias, "2612181533", "1.1", c.exists)
		if ok != c.wantOK {
			t.Errorf("%s: ok = %v, want %v", c.name, ok, c.wantOK)
			continue
		}
		if !ok {
			continue
		}
		if got.Exe != c.wantExe || got.Channel != c.wantChann || got.Version != "2612181533" || got.ManifestVersion != "1.1" || !got.complete() {
			t.Errorf("%s: got %+v", c.name, got)
		}
	}
}

func TestSiblingRecordToWrite(t *testing.T) {
	self := siblingRecord{Exe: `D:\copy\filedo.exe`, Channel: "copy", Version: "2612181533", ManifestVersion: "1.1"}
	other := siblingRecord{Exe: `C:\Program Files\FileDO\filedo.exe`, Channel: "installer", Version: "2611010000", ManifestVersion: "1.0"}
	live := siblingExistsSet(self.Exe, other.Exe)
	cases := []struct {
		name     string
		existing siblingRecord
		have     bool
		want     siblingRecord
		wantW    bool
	}{
		{"absent record is written", siblingRecord{}, false, self, true},
		{"stale record (Exe gone) is replaced", siblingRecord{Exe: `E:\gone\filedo.exe`, Channel: "copy", Version: "1", ManifestVersion: "1"}, true, self, true},
		{"relative Exe is replaced", siblingRecord{Exe: `filedo.exe`, Channel: "copy", Version: "1", ManifestVersion: "1"}, true, self, true},
		{"empty Exe is replaced", siblingRecord{Channel: "copy"}, true, self, true},
		{"a live record of another copy is not stolen", other, true, siblingRecord{}, false},
		{"same file, nothing changed: no write", siblingRecord{Exe: self.Exe, Channel: "installer", Version: self.Version, ManifestVersion: self.ManifestVersion}, true, siblingRecord{}, false},
		{"same file, newer build: version refreshed, installer channel kept", siblingRecord{Exe: self.Exe, Channel: "installer", Version: "2611010000", ManifestVersion: "1.0"}, true,
			siblingRecord{Exe: self.Exe, Channel: "installer", Version: self.Version, ManifestVersion: self.ManifestVersion}, true},
		{"same file, channel missing: filled", siblingRecord{Exe: self.Exe, Version: self.Version, ManifestVersion: self.ManifestVersion}, true,
			siblingRecord{Exe: self.Exe, Channel: "copy", Version: self.Version, ManifestVersion: self.ManifestVersion}, true},
	}
	for _, c := range cases {
		got, w := siblingRecordToWrite(self, c.existing, c.have, live, siblingSameByName)
		if w != c.wantW || (w && got != c.want) {
			t.Errorf("%s: got %+v write=%v, want %+v write=%v", c.name, got, w, c.want, c.wantW)
		}
	}
}

// siblingScratchRoot points the record at a scratch HKCU subkey and removes it afterwards.
func siblingScratchRoot(t *testing.T) string {
	t.Helper()
	root := fmt.Sprintf(`Software\FileDOTest\sibling-%d`, os.Getpid())
	t.Setenv(siblingRegRootEnv, root)
	t.Cleanup(func() {
		for _, p := range []string{root + `\Programs\` + siblingProductID, root + `\Programs`, root, `Software\FileDOTest`} {
			_ = registry.DeleteKey(registry.CURRENT_USER, p)
		}
	})
	return root
}

func TestSiblingRecordRoundTrip(t *testing.T) {
	siblingScratchRoot(t)
	if _, ok := readSiblingRecord(); ok {
		t.Fatal("a scratch key must start without a record")
	}
	want := siblingRecord{Exe: `D:\copy\filedo.exe`, Channel: "copy", Version: "2612181533", ManifestVersion: "1.1"}
	if err := writeSiblingRecord(want); err != nil {
		t.Fatalf("write: %v", err)
	}
	got, ok := readSiblingRecord()
	if !ok || got != want {
		t.Fatalf("read back %+v ok=%v, want %+v", got, ok, want)
	}
	k, err := registry.OpenKey(registry.CURRENT_USER, siblingRecordKeyPath(), registry.QUERY_VALUE)
	if err != nil {
		t.Fatal(err)
	}
	defer k.Close()
	names, err := k.ReadValueNames(-1)
	if err != nil || len(names) != 4 {
		t.Fatalf("the key must hold exactly the four values of rule 1, got %v (err %v)", names, err)
	}
}

func TestSiblingRecordKeyPathIsTheContractKey(t *testing.T) {
	t.Setenv(siblingRegRootEnv, "")
	if got, want := siblingRecordKeyPath(), `Software\SZA\Programs\SerZhyAle.FileDO`; got != want {
		t.Fatalf("key path = %q, want %q", got, want)
	}
}

func TestSiblingManifestVersionMatchesTheManifest(t *testing.T) {
	header, err := loadAppCmdHeader()
	if err != nil {
		t.Fatal(err)
	}
	got := siblingManifestVersion()
	if got == "" || got != header.CliVersion {
		t.Fatalf("siblingManifestVersion() = %q, manifest cliVersion = %q", got, header.CliVersion)
	}
}

func TestEnsureSiblingRecord_StartHook(t *testing.T) {
	siblingScratchRoot(t)
	oldVersion := version
	t.Cleanup(func() { version = oldVersion })

	version = "dev"
	ensureSiblingRecord(nil, true)
	if _, ok := readSiblingRecord(); ok {
		t.Fatal("a development build must not write a record")
	}

	version = "2612181533"
	ensureSiblingRecord([]string{"commands", "--json"}, true)
	if _, ok := readSiblingRecord(); ok {
		t.Fatal("the commands probe of a finder must not write a record")
	}

	ensureSiblingRecord([]string{"version"}, true)
	rec, ok := readSiblingRecord()
	if !ok || !rec.complete() || !filepath.IsAbs(rec.Exe) || rec.Version != version || rec.ManifestVersion != siblingManifestVersion() {
		t.Fatalf("first start must leave a complete record, got %+v ok=%v", rec, ok)
	}
	if rec.Channel != "copy" && rec.Channel != "winget" {
		t.Fatalf("an unpackaged start records copy or winget, got %q", rec.Channel)
	}

	// A live record of another copy is not stolen by a later start.
	foreign := filepath.Join(t.TempDir(), "filedo.exe")
	if err := os.WriteFile(foreign, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	keep := siblingRecord{Exe: foreign, Channel: "installer", Version: "2611010000", ManifestVersion: "1.0"}
	if err := writeSiblingRecord(keep); err != nil {
		t.Fatal(err)
	}
	ensureSiblingRecord(nil, true)
	if got, _ := readSiblingRecord(); got != keep {
		t.Fatalf("a live record of another copy was changed: %+v", got)
	}

	// Once that copy is gone the record is stale and the next start replaces it.
	if err := os.Remove(foreign); err != nil {
		t.Fatal(err)
	}
	ensureSiblingRecord(nil, true)
	if got, _ := readSiblingRecord(); got.Exe == foreign || !got.complete() {
		t.Fatalf("a stale record was not replaced: %+v", got)
	}
}

// FILEDO-1691: the disk check of another copy's complete record waits for a housekeeping turn; an
// absent or incomplete record is still written at once, and a dead record is taken over on a turn.
func TestEnsureSiblingRecord_ThrottledTurns(t *testing.T) {
	siblingScratchRoot(t)
	oldVersion := version
	t.Cleanup(func() { version = oldVersion })
	version = "2612182040"

	ensureSiblingRecord([]string{"version"}, false)
	if rec, ok := readSiblingRecord(); !ok || !rec.complete() {
		t.Fatalf("an absent record must be written at the first start, got %+v ok=%v", rec, ok)
	}

	foreign := filepath.Join(t.TempDir(), "filedo.exe")
	if err := os.WriteFile(foreign, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	keep := siblingRecord{Exe: foreign, Channel: "installer", Version: "2611010000", ManifestVersion: "1.0"}
	if err := writeSiblingRecord(keep); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(foreign); err != nil {
		t.Fatal(err)
	}
	ensureSiblingRecord(nil, false)
	if got, _ := readSiblingRecord(); got != keep {
		t.Fatalf("a non-turn start re-proved another copy's record on the disk: %+v", got)
	}
	ensureSiblingRecord(nil, true)
	if got, _ := readSiblingRecord(); got.Exe == foreign || !got.complete() {
		t.Fatalf("a dead record was not taken over on the first turn: %+v", got)
	}

	incomplete := siblingRecord{Exe: foreign, Version: "2611010000", ManifestVersion: "1.0"}
	if err := writeSiblingRecord(incomplete); err != nil {
		t.Fatal(err)
	}
	ensureSiblingRecord(nil, false)
	if got, _ := readSiblingRecord(); got.Exe == foreign || !got.complete() {
		t.Fatalf("an incomplete record must be written at once, even off a turn: %+v", got)
	}
}

func TestSiblingIsCarried(t *testing.T) {
	dir := `C:\Host\tools`
	exists := siblingExistsSet(dir + `\filedo.carried`)
	if !siblingIsCarried(dir+`\filedo.exe`, exists) {
		t.Fatal("filedo.carried beside filedo.exe must mark the copy as carried")
	}
	if siblingIsCarried(`C:\Other\filedo.exe`, exists) || siblingIsCarried("", exists) {
		t.Fatal("a copy without the marker is not carried")
	}
	live := siblingLiveExe(siblingExistsSet(dir+`\filedo.exe`, dir+`\filedo.carried`, `C:\Inst\filedo.exe`))
	if live(dir+`\filedo.exe`) || !live(`C:\Inst\filedo.exe`) {
		t.Fatal("a record naming a carried copy is stale; an installed copy stays live")
	}
}

// SIBLING-INVOCATION 0.3 section 4, the carried-copy case (FILEDO-0573).
func TestEnsureSiblingRecord_CarriedCopy(t *testing.T) {
	siblingScratchRoot(t)
	oldVersion := version
	t.Cleanup(func() { version = oldVersion })
	version = "2612182040"

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	marker := strings.TrimSuffix(exe, filepath.Ext(exe)) + ".carried"
	if err := os.WriteFile(marker, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(marker) })

	// With the marker beside it, a start writes no record.
	ensureSiblingRecord([]string{"copy"}, true)
	if _, ok := readSiblingRecord(); ok {
		t.Fatal("a carried copy wrote an install record")
	}

	// A record of a real installation is left unchanged.
	installed := filepath.Join(t.TempDir(), "filedo.exe")
	if err := os.WriteFile(installed, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	keep := siblingRecord{Exe: installed, Channel: "winget", Version: "2611010000", ManifestVersion: "1.0"}
	if err := writeSiblingRecord(keep); err != nil {
		t.Fatal(err)
	}
	ensureSiblingRecord(nil, true)
	if got, _ := readSiblingRecord(); got != keep {
		t.Fatalf("a carried copy changed the installed copy's record: %+v", got)
	}

	// A record that points at a carried copy is stale: a start of an installed copy replaces it.
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	hostDir := t.TempDir()
	carried := filepath.Join(hostDir, "filedo.exe")
	for _, p := range []string{carried, filepath.Join(hostDir, "filedo.carried")} {
		if err := os.WriteFile(p, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := writeSiblingRecord(siblingRecord{Exe: carried, Channel: "copy", Version: "2611010000", ManifestVersion: "1.0"}); err != nil {
		t.Fatal(err)
	}
	ensureSiblingRecord(nil, true)
	if got, _ := readSiblingRecord(); got.Exe == carried || !got.complete() {
		t.Fatalf("a record naming a carried copy was not replaced: %+v", got)
	}
}
