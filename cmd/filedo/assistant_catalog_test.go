//go:build windows

package main

// Focused unit tests for the read-only assistant catalog (FILEDO-0739).
// Fake sources answer from the scratch folder only; nothing on this PC is
// read or started. Pin tests run against a scratch statedir.

import (
	"encoding/binary"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"filedo/statedir"
)

// assistantProbe is the fake disk: the only probe discovery may use. Every
// probed path is logged so tests can prove no folder was ever enumerated.
type assistantProbe struct {
	seen  []string
	files map[string]bool
}

func assistantProbeOf(paths ...string) *assistantProbe {
	p := &assistantProbe{files: map[string]bool{}}
	for _, x := range paths {
		p.files[strings.ToLower(x)] = true
	}
	return p
}

func (p *assistantProbe) exists(path string) bool {
	p.seen = append(p.seen, path)
	if strings.EqualFold(filepath.Ext(path), ".carried") {
		// assistantMarkCarried writes the marker into the scratch folder.
		_, err := os.Stat(path)
		return err == nil
	}
	return p.files[strings.ToLower(path)]
}

func assistantTouch(t *testing.T, path string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func assistantMarkCarried(t *testing.T, exe string) {
	t.Helper()
	assistantTouch(t, strings.TrimSuffix(exe, filepath.Ext(exe))+".carried")
}

func withAssistantHost(t *testing.T, host string) {
	t.Helper()
	old := assistantHostname
	assistantHostname = func() (string, error) { return host, nil }
	t.Cleanup(func() { assistantHostname = old })
}

func assistantTestAssistant() knownAssistant {
	return knownAssistant{key: "prec", name: "Prec", kind: assistantTerminal,
		exeNames: []string{"assist.exe", "assist.cmd"}, productIDs: []string{"Test.Assist"},
		uninstallPrefixes: []string{"TestAssist"}, packageNames: []string{"Test.Prec"}}
}

func TestAssistantCatalogTwelve(t *testing.T) {
	all := knownAssistants()
	if len(all) != 12 {
		t.Fatalf("catalog holds %d assistants, want 12", len(all))
	}
	seen := map[string]bool{}
	var term, arg, clip int
	for _, a := range all {
		if a.key == "" || a.name == "" || len(a.exeNames) == 0 {
			t.Errorf("%+v is incomplete", a)
		}
		lk := strings.ToLower(a.key)
		if seen[lk] {
			t.Errorf("duplicate key %q", a.key)
		}
		seen[lk] = true
		switch a.kind {
		case assistantTerminal:
			term++
		case assistantGuiPathArg:
			arg++
		case assistantGuiClipboard:
			clip++
		default:
			t.Errorf("key %q has no handoff kind", a.key)
		}
	}
	if term != 5 || arg != 4 || clip != 3 {
		t.Errorf("kinds = terminal %d / path-arg %d / clipboard %d, want 5/4/3", term, arg, clip)
	}
}

func TestAssistantPrecedenceShim(t *testing.T) {
	root := t.TempDir()
	record := assistantTouch(t, filepath.Join(root, "prec-record", "assist.exe"))
	apps := assistantTouch(t, filepath.Join(root, "prec-apps", "assist.exe"))
	shimDir := filepath.Join(root, "prec-path")
	shim := assistantTouch(t, filepath.Join(shimDir, "assist.cmd"))
	appPath := assistantTouch(t, filepath.Join(root, "prec-app", "assist.exe"))
	setupDir := filepath.Join(root, "prec-setup")
	assistantTouch(t, filepath.Join(setupDir, "assist.exe"))
	aliasDir := filepath.Join(root, "prec-alias")
	alias := assistantTouch(t, filepath.Join(aliasDir, "assist.exe"))
	storeExe := assistantTouch(t, filepath.Join(root, "prec-store", "assist.exe"))
	probe := assistantProbeOf(record, apps, shim, appPath, filepath.Join(setupDir, "assist.exe"), alias, storeExe)
	src := assistantSources{
		records:      map[string]string{"Test.Assist": record},
		applications: map[string]string{"assist.exe": apps, "assist.cmd": apps},
		pathDirs:     []string{shimDir},
		winGetDirs:   []string{filepath.Join(root, "prec-links")},
		appPaths:     map[string]string{"assist.exe": appPath},
		uninstall:    []uninstallEntry{{key: "TestAssist_1.0", displayName: "TestAssist", installLocation: setupDir}},
		store:        map[assistantStoreKey]assistantStoreCopy{{pkg: "Test.Prec", exe: "assist.exe"}: {pkgPath: storeExe, aliasPath: alias}},
	}
	copies := copiesOfAssistant(assistantTestAssistant(), src, probe.exists)
	if len(copies) != maxAssistantCopies {
		t.Fatalf("got %d copies, want cap %d", len(copies), maxAssistantCopies)
	}
	wantSources := []string{assistantSourceRecord, assistantSourceApplications, assistantSourcePath, assistantSourceAppPaths}
	for i, w := range wantSources {
		if copies[i].source != w {
			t.Errorf("copy %d source = %q, want %q", i, copies[i].source, w)
		}
	}
	if !copies[2].isShim || copies[0].isShim {
		t.Errorf("shim flags wrong: record shim=%v path shim=%v", copies[0].isShim, copies[2].isShim)
	}
	found := findAssistants([]knownAssistant{assistantTestAssistant()}, src, probe.exists)
	if len(found) != 1 || !found[0].installed() || found[0].inUse.path != record {
		t.Fatalf("without a pin the first callable copy must win, got %+v", found)
	}
}

func TestAssistantStaleRecordSkipped(t *testing.T) {
	root := t.TempDir()
	apps := assistantTouch(t, filepath.Join(root, "apps", "assist.exe"))
	probe := assistantProbeOf(apps)
	src := assistantSources{
		records:      map[string]string{"Test.Assist": filepath.Join(root, "gone", "assist.exe")},
		applications: map[string]string{"assist.exe": apps},
	}
	copies := copiesOfAssistant(assistantTestAssistant(), src, probe.exists)
	if len(copies) != 1 || copies[0].source != assistantSourceApplications {
		t.Fatalf("a stale record must be skipped, got %+v", copies)
	}
}

func TestAssistantRelativeRecordIgnored(t *testing.T) {
	root := t.TempDir()
	apps := assistantTouch(t, filepath.Join(root, "apps", "assist.exe"))
	probe := assistantProbeOf(apps)
	src := assistantSources{
		records:      map[string]string{"Test.Assist": `assist.exe`},
		applications: map[string]string{"assist.exe": apps},
	}
	copies := copiesOfAssistant(assistantTestAssistant(), src, probe.exists)
	for _, c := range copies {
		if c.source == assistantSourceRecord {
			t.Fatalf("a relative record must never be a copy, got %+v", copies)
		}
	}
	if len(copies) != 1 {
		t.Fatalf("got %+v, want the single applications copy", copies)
	}
}

func TestAssistantCarriedSkippedEverywhere(t *testing.T) {
	root := t.TempDir()
	inPath := assistantTouch(t, filepath.Join(root, "p", "assist.exe"))
	inAppPaths := assistantTouch(t, filepath.Join(root, "a", "assist.exe"))
	setupDir := filepath.Join(root, "s")
	inSetup := assistantTouch(t, filepath.Join(setupDir, "assist.exe"))
	inStore := assistantTouch(t, filepath.Join(root, "st", "assist.exe"))
	inRecord := assistantTouch(t, filepath.Join(root, "r", "assist.exe"))
	for _, p := range []string{inPath, inAppPaths, inSetup, inStore, inRecord} {
		assistantMarkCarried(t, p)
	}
	probe := assistantProbeOf(inPath, inAppPaths, inSetup, inStore, inRecord)
	a := knownAssistant{key: "term", name: "Term", kind: assistantTerminal, exeNames: []string{"assist.exe"}}
	src := assistantSources{
		records:   map[string]string{"Test.Assist": inRecord},
		pathDirs:  []string{filepath.Join(root, "p")},
		appPaths:  map[string]string{"assist.exe": inAppPaths},
		uninstall: []uninstallEntry{{key: "X", displayName: "X", installLocation: setupDir}},
		store:     map[assistantStoreKey]assistantStoreCopy{{pkg: "P", exe: "assist.exe"}: {pkgPath: inStore}},
	}
	a.productIDs = []string{"Test.Assist"}
	a.packageNames = []string{"P"}
	if copies := copiesOfAssistant(a, src, probe.exists); len(copies) != 0 {
		t.Fatalf("carried copies must be skipped on every source, got %+v", copies)
	}
	if err := os.Remove(strings.TrimSuffix(inPath, filepath.Ext(inPath)) + ".carried"); err != nil {
		t.Fatal(err)
	}
	if copies := copiesOfAssistant(a, src, probe.exists); len(copies) != 1 || copies[0].source != assistantSourcePath {
		t.Fatalf("one clean copy must surface, got %+v", copies)
	}
}

func TestAssistantStalePinAuthoritative(t *testing.T) {
	root := t.TempDir()
	live := assistantTouch(t, filepath.Join(root, "live", "assist.exe"))
	probe := assistantProbeOf(live)
	a := assistantTestAssistant()
	a.productIDs = nil
	cases := map[string]string{
		"missing":  filepath.Join(root, "gone", "assist.exe"),
		"relative": `live\assist.exe`,
	}
	for name, pin := range cases {
		src := assistantSources{pinned: map[string]string{"prec": pin}, pathDirs: []string{filepath.Join(root, "live")}}
		found := findAssistants([]knownAssistant{a}, src, probe.exists)
		if len(found) != 1 || found[0].installed() || !found[0].stalePin {
			t.Errorf("%s pin: must be unavailable with a stale flag, got %+v", name, found)
		}
		if len(found[0].copies) != 1 {
			t.Errorf("%s pin: the live copy stays listed, got %+v", name, found[0].copies)
		}
	}
	carried := assistantTouch(t, filepath.Join(root, "carried", "assist.exe"))
	assistantMarkCarried(t, carried)
	withCarried := assistantProbeOf(live, carried)
	src := assistantSources{pinned: map[string]string{"prec": carried}, pathDirs: []string{filepath.Join(root, "live")}}
	found := findAssistants([]knownAssistant{a}, src, withCarried.exists)
	if len(found) != 1 || found[0].installed() || !found[0].stalePin {
		t.Errorf("carried pin: must be unavailable with a stale flag, got %+v", found)
	}
}

func TestAssistantPinRoundtrip(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	withAssistantHost(t, "TestHost-01")
	if got := readAssistantPinned(); len(got) != 0 {
		t.Fatalf("a scratch statedir pins nothing, got %v", got)
	}
	target := assistantTouch(t, filepath.Join(t.TempDir(), "tools", "claude.exe"))
	if err := pinAssistant("Claude", target); err != nil {
		t.Fatal(err)
	}
	if got := readAssistantPinned(); got["claude"] != target {
		t.Fatalf("pin round trip = %v, want %q", got, target)
	}
	withAssistantHost(t, "other-host")
	if got := readAssistantPinned(); len(got) != 0 {
		t.Fatalf("a pin belongs to its host, other host sees %v", got)
	}
	withAssistantHost(t, "TestHost-01")
	if err := pinAssistant("claude", `tools\claude.exe`); err != nil {
		t.Fatal(err)
	}
	if got := readAssistantPinned(); len(got) != 0 {
		t.Fatalf("a relative path must remove the pin, got %v", got)
	}
	if err := pinAssistant("claude", target); err != nil {
		t.Fatal(err)
	}
	if err := pinAssistant("claude", ""); err != nil {
		t.Fatal(err)
	}
	if got := readAssistantPinned(); len(got) != 0 {
		t.Fatalf("clearing the pin must empty the host, got %v", got)
	}
}

func TestAssistantSpecialChars(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "sp ace &(parens)^%' ;")
	exe := assistantTouch(t, filepath.Join(dir, "assist.exe"))
	probe := assistantProbeOf(exe)
	a := assistantTestAssistant()
	a.productIDs = nil
	src := assistantSources{
		pathDirs: []string{dir},
		appPaths: map[string]string{"assist.exe": `"` + exe + `"`, "assist.cmd": `"` + filepath.Join(dir, "assist.cmd") + `"`},
	}
	copies := copiesOfAssistant(a, src, probe.exists)
	if len(copies) != 1 || copies[0].path != exe {
		t.Fatalf("spaced names resolve verbatim, got %+v", copies)
	}
	quoted := assistantProbeOf(exe)
	qsrc := assistantSources{appPaths: map[string]string{"assist.exe": `"` + exe + `"`, "assist.cmd": ""}}
	if q := copiesOfAssistant(a, qsrc, quoted.exists); len(q) != 1 || q[0].path != exe {
		t.Fatalf("surrounding quotes trim to the same path, got %+v", q)
	}
}

func TestAssistantNoFolderEnumeration(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "bin")
	exe := assistantTouch(t, filepath.Join(dir, "assist.exe"))
	probe := assistantProbeOf(exe)
	a := assistantTestAssistant()
	a.productIDs = nil
	src := assistantSources{pathDirs: []string{dir, filepath.Join(root, "empty")}}
	if copies := copiesOfAssistant(a, src, probe.exists); len(copies) != 1 {
		t.Fatalf("got %+v, want the single PATH copy", copies)
	}
	for _, seen := range probe.seen {
		// The .carried marker beside a candidate is one named file too.
		if ext := strings.ToLower(filepath.Ext(seen)); ext != ".exe" && ext != ".cmd" && ext != ".carried" {
			t.Errorf("probe %q is not a file candidate: discovery must never enumerate folders", seen)
		}
		if d := filepath.Dir(seen); !strings.EqualFold(d, dir) && !strings.EqualFold(d, filepath.Join(root, "empty")) {
			t.Errorf("probe %q escapes the given dirs", seen)
		}
	}
}

func TestAssistantAbsentEmpty(t *testing.T) {
	probe := assistantProbeOf()
	a := assistantTestAssistant()
	a.productIDs = nil
	found := findAssistants([]knownAssistant{a}, assistantSources{}, probe.exists)
	if len(found) != 1 || found[0].installed() || found[0].stalePin || len(found[0].copies) != 0 {
		t.Fatalf("an absent assistant is simply not installed, got %+v", found)
	}
}

func TestAssistantGuiAumid(t *testing.T) {
	root := t.TempDir()
	pkgExe := assistantTouch(t, filepath.Join(root, "pkg", "claude-desktop.exe"))
	probe := assistantProbeOf(pkgExe)
	gui := knownAssistant{key: "claude-desktop", name: "Claude Desktop", kind: assistantGuiClipboard,
		exeNames: []string{"claude-desktop.exe"}, packageNames: []string{"Claude_pzs8sxrjxfjjc"}}
	aumid := "Claude_pzs8sxrjxfjjc!Claude"
	src := assistantSources{
		store:      map[assistantStoreKey]assistantStoreCopy{{pkg: "Claude_pzs8sxrjxfjjc", exe: "claude-desktop.exe"}: {pkgPath: pkgExe}},
		storeAumid: map[string]string{"Claude_pzs8sxrjxfjjc": aumid},
	}
	found := findAssistants([]knownAssistant{gui}, src, probe.exists)
	if len(found) != 1 || !found[0].installed() {
		t.Fatalf("an alias-less Store GUI gains a callable AUMID identity, got %+v", found)
	}
	if found[0].inUse == nil || found[0].inUse.aumid != aumid || found[0].copies[0].callable {
		t.Fatalf("the exe-only package copy stays non-callable ahead of the AUMID, got %+v", found[0].copies)
	}
	term := knownAssistant{key: "tool", name: "Tool", kind: assistantTerminal,
		exeNames: []string{"claude-desktop.exe"}, packageNames: []string{"Claude_pzs8sxrjxfjjc"}}
	tfound := findAssistants([]knownAssistant{term}, src, probe.exists)
	if len(tfound) != 1 || tfound[0].installed() || len(tfound[0].copies) != 1 || tfound[0].copies[0].aumid != "" {
		t.Fatalf("a terminal kind never gains an AUMID identity, got %+v", tfound)
	}
}

func TestAssistantExeOfCommand(t *testing.T) {
	cases := []struct{ in, want string }{
		{`"C:\Tools\assist.exe" "%1"`, `C:\Tools\assist.exe`},
		{`C:\Tools\assist.exe --open "%1"`, `C:\Tools\assist.exe`},
		{`%LOCALAPPDATA%\Apps\assist.exe`, filepath.Join(os.Getenv("LOCALAPPDATA"), "Apps", "assist.exe")},
		{"", ""},
		{`"C:\Tools\assist`, ""},
		{`C:\Tools\readme.txt`, ""},
	}
	for _, c := range cases {
		if got := exeOfAssistantCommand(c.in); got != c.want {
			t.Errorf("exeOfAssistantCommand(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestAssistantStorePackageFamilyMatching(t *testing.T) {
	claudeFull := "Claude_0.9.3.0_x64__pzs8sxrjxfjjc"
	if got := assistantStorePackageFamilyName(claudeFull); got != "Claude_pzs8sxrjxfjjc" {
		t.Fatalf("family of %q = %q, want Claude_pzs8sxrjxfjjc", claudeFull, got)
	}
	if !assistantStorePackageMatches(claudeFull, "Claude_pzs8sxrjxfjjc") {
		t.Errorf("Claude PackageFullName must match its PackageFamilyName spec")
	}
	if assistantStorePackageMatches("Claude_0.9.3.0_x64__otherpub", "Claude_pzs8sxrjxfjjc") {
		t.Errorf("foreign publisher must not match pinned PackageFamilyName spec")
	}
	copilotFull := "Microsoft.Copilot_1.25041.0.0_x64__8wekyb3d8bbwe"
	if got := assistantStorePackageFamilyName(copilotFull); got != "Microsoft.Copilot_8wekyb3d8bbwe" {
		t.Fatalf("family of %q = %q, want Microsoft.Copilot_8wekyb3d8bbwe", copilotFull, got)
	}
	if !assistantStorePackageMatches(copilotFull, "Microsoft.Copilot") {
		t.Errorf("Copilot PackageFullName must match its package Name prefix")
	}
	if assistantStorePackageMatches("Microsoft.Copilot.Extra_1.0_x64__8wekyb3d8bbwe", "Microsoft.Copilot") {
		t.Errorf("different package name sharing a prefix must not match")
	}
	if got := assistantExpandWinEnv(`$HOME\bin\%NO_SUCH_FILEDO_ENV_VAR%\tool.exe`); got != `$HOME\bin\%NO_SUCH_FILEDO_ENV_VAR%\tool.exe` {
		t.Errorf("unknown %%VAR%% and $VAR must pass through unchanged, got %q", got)
	}
}

func assistantWriteSyntheticPE64(t *testing.T, path string, fileMS, fileLS, prodMS, prodLS uint32) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 0x400)
	// DOS header
	buf[0], buf[1] = 'M', 'Z'
	binary.LittleEndian.PutUint32(buf[0x3C:0x40], 0x80)
	// PE signature + COFF header at 0x80
	copy(buf[0x80:0x84], []byte{'P', 'E', 0, 0})
	binary.LittleEndian.PutUint16(buf[0x84:0x86], 0x8664) // AMD64
	binary.LittleEndian.PutUint16(buf[0x86:0x88], 1)      // NumberOfSections
	binary.LittleEndian.PutUint16(buf[0x94:0x96], 240)    // SizeOfOptionalHeader
	binary.LittleEndian.PutUint16(buf[0x96:0x98], 0x0002) // EXECUTABLE_IMAGE
	// OptionalHeader64 at 0x98
	binary.LittleEndian.PutUint16(buf[0x98:0x9A], 0x020B) // PE32+
	binary.LittleEndian.PutUint32(buf[0x104:0x108], 16)   // NumberOfRvaAndSizes
	binary.LittleEndian.PutUint32(buf[0x118:0x11C], 0x2000)
	binary.LittleEndian.PutUint32(buf[0x11C:0x120], 0x200)
	// Section header .rsrc at 0x188
	copy(buf[0x188:0x190], ".rsrc")
	binary.LittleEndian.PutUint32(buf[0x190:0x194], 0x200)
	binary.LittleEndian.PutUint32(buf[0x194:0x198], 0x2000)
	binary.LittleEndian.PutUint32(buf[0x198:0x19C], 0x200)
	binary.LittleEndian.PutUint32(buf[0x19C:0x1A0], 0x200)
	binary.LittleEndian.PutUint32(buf[0x1AC:0x1B0], 0x40000040)
	// Resource tree in .rsrc at file offset 0x200 (RVA 0x2000)
	binary.LittleEndian.PutUint16(buf[0x20E:0x210], 1) // level 1: 1 ID entry
	binary.LittleEndian.PutUint32(buf[0x210:0x214], assistantPERsrcVersionID)
	binary.LittleEndian.PutUint32(buf[0x214:0x218], assistantPERsrcDirFlag|0x18)
	binary.LittleEndian.PutUint16(buf[0x226:0x228], 1) // level 2: 1 ID entry
	binary.LittleEndian.PutUint32(buf[0x228:0x22C], 1)
	binary.LittleEndian.PutUint32(buf[0x22C:0x230], assistantPERsrcDirFlag|0x30)
	binary.LittleEndian.PutUint16(buf[0x23E:0x240], 1) // level 3: 1 ID entry
	binary.LittleEndian.PutUint32(buf[0x240:0x244], 0x0409)
	binary.LittleEndian.PutUint32(buf[0x244:0x248], 0x48)
	// IMAGE_RESOURCE_DATA_ENTRY at rel 0x48
	binary.LittleEndian.PutUint32(buf[0x248:0x24C], 0x2058)
	binary.LittleEndian.PutUint32(buf[0x24C:0x250], 92)
	// VS_VERSIONINFO at rel 0x58 (file 0x258)
	binary.LittleEndian.PutUint16(buf[0x258:0x25A], 92)
	binary.LittleEndian.PutUint16(buf[0x25A:0x25C], 52)
	copy(buf[0x25E:0x27E], assistantVSVersionInfoUTF16)
	binary.LittleEndian.PutUint32(buf[0x280:0x284], assistantVSFixedSig)
	binary.LittleEndian.PutUint32(buf[0x284:0x288], 0x00010000)
	binary.LittleEndian.PutUint32(buf[0x288:0x28C], fileMS)
	binary.LittleEndian.PutUint32(buf[0x28C:0x290], fileLS)
	binary.LittleEndian.PutUint32(buf[0x290:0x294], prodMS)
	binary.LittleEndian.PutUint32(buf[0x294:0x298], prodLS)
	if err := os.WriteFile(path, buf, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestAssistantPassiveVersionTieBreakAcrossSources(t *testing.T) {
	root := t.TempDir()
	record := assistantTouch(t, filepath.Join(root, "rec", "assist.exe"))
	apps := assistantTouch(t, filepath.Join(root, "apps", "assist.exe"))
	pathExe := assistantTouch(t, filepath.Join(root, "path", "assist.exe"))
	appPath := assistantTouch(t, filepath.Join(root, "apppaths", "assist.exe"))
	setupDir := filepath.Join(root, "uninstall")
	uninstallExe := assistantTouch(t, filepath.Join(setupDir, "assist.exe"))
	probe := assistantProbeOf(record, apps, pathExe, appPath, uninstallExe)
	a := assistantTestAssistant()

	// Fifth source (Uninstall DisplayVersion 3.0.0) beats earlier lower copies.
	src := assistantSources{
		records:        map[string]string{"Test.Assist": record},
		recordVersions: map[string]string{"Test.Assist": "1.0.0"},
		applications:   map[string]string{"assist.exe": apps},
		pathDirs:       []string{filepath.Join(root, "path")},
		appPaths:       map[string]string{"assist.exe": appPath},
		uninstall:      []uninstallEntry{{key: "TestAssist_3", displayName: "TestAssist", displayVersion: "3.0.0", installLocation: setupDir}},
		versionReader: func(p string) string {
			if strings.EqualFold(p, apps) {
				return "2.0.0"
			}
			return ""
		},
	}
	found := findAssistants([]knownAssistant{a}, src, probe.exists)
	if len(found) != 1 || !found[0].installed() || found[0].inUse.path != uninstallExe {
		t.Fatalf("expected 5th source Uninstall 3.0.0 to win, got %+v", found)
	}
	if len(found[0].copies) != maxAssistantCopies {
		t.Errorf("copies capped len = %d, want %d", len(found[0].copies), maxAssistantCopies)
	}

	// Equal versions preserve earliest contract source order (record before apps/uninstall).
	srcTie := assistantSources{
		records:        map[string]string{"Test.Assist": record},
		recordVersions: map[string]string{"Test.Assist": "2.5.0"},
		applications:   map[string]string{"assist.exe": apps},
		uninstall:      []uninstallEntry{{key: "TestAssist_2", displayName: "TestAssist", displayVersion: "2.5.0", installLocation: setupDir}},
		versionReader:  func(string) string { return "2.5.0" },
	}
	tieFound := findAssistants([]knownAssistant{a}, srcTie, probe.exists)
	if !tieFound[0].installed() || tieFound[0].inUse.source != assistantSourceRecord {
		t.Fatalf("equal versions must keep earliest source order (record), got %+v", tieFound[0].inUse)
	}

	// Unparseable versions fall back to source order.
	srcBad := assistantSources{
		records:        map[string]string{"Test.Assist": record},
		recordVersions: map[string]string{"Test.Assist": "unknown"},
		uninstall:      []uninstallEntry{{key: "TestAssist_bad", displayName: "TestAssist", displayVersion: "nightly", installLocation: setupDir}},
		versionReader:  func(string) string { return "" },
	}
	badFound := findAssistants([]knownAssistant{a}, srcBad, probe.exists)
	if !badFound[0].installed() || badFound[0].inUse.source != assistantSourceRecord {
		t.Fatalf("unparseable versions must keep source order (record), got %+v", badFound[0].inUse)
	}

	// Pinned lower version still beats unpinned higher version.
	srcPin := src
	srcPin.pinned = map[string]string{"prec": record}
	pinFound := findAssistants([]knownAssistant{a}, srcPin, probe.exists)
	if !pinFound[0].installed() || pinFound[0].inUse.path != record {
		t.Fatalf("pinned lower copy must beat unpinned higher copy, got %+v", pinFound[0].inUse)
	}

	// Store alias beats Store AUMID on the same version; higher Store package wins across multiple hits.
	alias := assistantTouch(t, filepath.Join(root, "alias", "claude-desktop.exe"))
	pkg1 := assistantTouch(t, filepath.Join(root, "pkg1", "claude-desktop.exe"))
	pkg2 := assistantTouch(t, filepath.Join(root, "pkg2", "claude-desktop.exe"))
	storeProbe := assistantProbeOf(alias, pkg1, pkg2)
	gui := knownAssistant{key: "claude-desktop", name: "Claude Desktop", kind: assistantGuiClipboard,
		exeNames: []string{"claude-desktop.exe"}, packageNames: []string{"Claude_pzs8sxrjxfjjc"}}
	srcStoreTie := assistantSources{
		storeCopies: map[assistantStoreKey][]assistantStoreCopy{
			{pkg: "Claude_pzs8sxrjxfjjc", exe: "claude-desktop.exe"}: {
				{pkgPath: pkg1, aliasPath: alias, version: "1.2.0.0"},
				{pkgPath: pkg2, version: "1.2.0.0"},
			},
		},
		storeAumids: map[string][]assistantStoreAumid{
			"Claude_pzs8sxrjxfjjc": {{aumid: "Claude_pzs8sxrjxfjjc!Claude", version: "1.2.0.0"}},
		},
		versionReader: func(string) string { return "" },
	}
	storeTie := findAssistants([]knownAssistant{gui}, srcStoreTie, storeProbe.exists)
	if !storeTie[0].installed() || storeTie[0].inUse.path != alias || storeTie[0].inUse.aumid != "" {
		t.Fatalf("Store alias must beat Store AUMID on same version, got %+v", storeTie[0].inUse)
	}

	srcStoreNewer := assistantSources{
		storeCopies: map[assistantStoreKey][]assistantStoreCopy{
			{pkg: "Claude_pzs8sxrjxfjjc", exe: "claude-desktop.exe"}: {
				{pkgPath: pkg1, version: "0.9.0.0"},
				{pkgPath: pkg2, version: "2.1.0.0"},
			},
		},
		storeAumids: map[string][]assistantStoreAumid{
			"Claude_pzs8sxrjxfjjc": {
				{aumid: "Claude_pzs8sxrjxfjjc!Claude", version: "0.9.0.0"},
				{aumid: "Claude_pzs8sxrjxfjjc!Claude", version: "2.1.0.0"},
			},
		},
		versionReader: func(string) string { return "" },
	}
	storeNewer := findAssistants([]knownAssistant{gui}, srcStoreNewer, storeProbe.exists)
	if !storeNewer[0].installed() || storeNewer[0].inUse.aumid != "Claude_pzs8sxrjxfjjc!Claude" || storeNewer[0].inUse.version != "2.1.0.0" {
		t.Fatalf("multiple Store versions must keep highest version 2.1.0.0, got %+v", storeNewer[0].inUse)
	}
}

func TestAssistantReadPEVersionInfoSyntheticPE(t *testing.T) {
	root := t.TempDir()
	lowExe := filepath.Join(root, "low", "assist.exe")
	highExe := filepath.Join(root, "high", "assist.exe")
	nonPE := filepath.Join(root, "plain", "assist.exe")
	assistantWriteSyntheticPE64(t, lowExe, (1<<16)|2, (0<<16)|0, 0, 0)
	assistantWriteSyntheticPE64(t, highExe, (2<<16)|14, (3<<16)|7, 0, 0)
	if err := os.MkdirAll(filepath.Dir(nonPE), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(nonPE, []byte("not a pe file"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := readPEVersionInfo(highExe); got != "2.14.3.7" {
		t.Fatalf("readPEVersionInfo(highExe) = %q, want 2.14.3.7", got)
	}
	if got := readPEVersionInfo(nonPE); got != "" {
		t.Fatalf("readPEVersionInfo(nonPE) = %q, want empty", got)
	}
	a := assistantTestAssistant()
	a.productIDs = nil
	probe := assistantProbeOf(lowExe, highExe)
	src := assistantSources{
		pathDirs: []string{filepath.Join(root, "low"), filepath.Join(root, "high")},
	}
	found := findAssistants([]knownAssistant{a}, src, probe.exists)
	if len(found) != 1 || !found[0].installed() || found[0].inUse.path != highExe || found[0].inUse.version != "2.14.3.7" {
		t.Fatalf("expected PE 2.14.3.7 copy to win over earlier PATH copy, got %+v", found)
	}
}

func TestAssistantPassiveCacheKeyAndCacheHit(t *testing.T) {
	fileKey1 := assistantCopyCacheKey(assistantCopy{path: `C:\Tools\Assist.exe`, modTimeUnixNs: 100, version: "1.2.3"})
	fileKeyDiffMtime := assistantCopyCacheKey(assistantCopy{path: `C:\Tools\Assist.exe`, modTimeUnixNs: 200, version: "1.2.3"})
	fileKeyDiffVer := assistantCopyCacheKey(assistantCopy{path: `C:\Tools\Assist.exe`, modTimeUnixNs: 100, version: "1.2.4"})
	if fileKey1.String() == fileKeyDiffMtime.String() || fileKey1.String() == fileKeyDiffVer.String() {
		t.Errorf("file cache key must vary with write time and passive version: %q / %q / %q", fileKey1, fileKeyDiffMtime, fileKeyDiffVer)
	}
	aumidKey1 := assistantCopyCacheKey(assistantCopy{aumid: "Claude_pzs8sxrjxfjjc!Claude", version: "0.9.3.0"})
	aumidKeyDiffVer := assistantCopyCacheKey(assistantCopy{aumid: "Claude_pzs8sxrjxfjjc!Claude", version: "1.0.0.0"})
	aumidKeyDiffApp := assistantCopyCacheKey(assistantCopy{aumid: "Claude_pzs8sxrjxfjjc!Other", version: "0.9.3.0"})
	if aumidKey1.Kind != "aumid" || aumidKey1.PackageFamily != "claude_pzs8sxrjxfjjc" || aumidKey1.AppID != "claude" {
		t.Fatalf("unexpected AUMID cache key: %+v", aumidKey1)
	}
	if aumidKey1.String() == aumidKeyDiffVer.String() || aumidKey1.String() == aumidKeyDiffApp.String() {
		t.Errorf("AUMID cache key must vary with package version and app ID")
	}

	root := t.TempDir()
	exe := assistantTouch(t, filepath.Join(root, "bin", "assist.exe"))
	probe := assistantProbeOf(exe)
	a := assistantTestAssistant()
	a.productIDs = nil
	curMtime := int64(1000)
	modTimeFn := func(string) (int64, bool) { return curMtime, true }
	loadCalls := 0
	loadSources := func(pinned map[string]string) assistantSources {
		loadCalls++
		return assistantSources{
			pinned:        pinned,
			pathDirs:      []string{filepath.Join(root, "bin")},
			versionReader: func(string) string { return "1.0.0" },
		}
	}
	var cache assistantDiscoveryCache
	res1, hit1 := cache.resolve([]knownAssistant{a}, nil, loadSources, probe.exists, modTimeFn)
	if hit1 || loadCalls != 1 || !res1[0].installed() {
		t.Fatalf("first resolve: hit=%v loads=%d installed=%v", hit1, loadCalls, res1[0].installed())
	}
	res2, hit2 := cache.resolve([]knownAssistant{a}, nil, loadSources, probe.exists, modTimeFn)
	if !hit2 || loadCalls != 1 || res2[0].inUse.path != exe {
		t.Fatalf("second resolve must hit passive cache: hit=%v loads=%d res=%+v", hit2, loadCalls, res2)
	}
	curMtime = 2000
	_, hit3 := cache.resolve([]knownAssistant{a}, nil, loadSources, probe.exists, modTimeFn)
	if hit3 || loadCalls != 2 {
		t.Fatalf("mtime change must invalidate cache: hit=%v loads=%d", hit3, loadCalls)
	}
	_, hit4 := cache.resolve([]knownAssistant{a}, map[string]string{"prec": exe}, loadSources, probe.exists, modTimeFn)
	if hit4 || loadCalls != 3 {
		t.Fatalf("pin change must invalidate cache: hit=%v loads=%d", hit4, loadCalls)
	}
}

func TestAssistantZeroProbeGuarantee(t *testing.T) {
	fset := token.NewFileSet()
	for _, name := range []string{"assistant_catalog.go", "assistant_catalog_windows.go"} {
		f, err := parser.ParseFile(fset, name, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		for _, imp := range f.Imports {
			if strings.Trim(imp.Path.Value, `"`) == "os/exec" {
				t.Errorf("%s must not import os/exec", name)
			}
		}
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		text := string(raw)
		for _, banned := range []string{"exec.Command", "syscall.StartProcess", "CreateProcessW"} {
			if strings.Contains(text, banned) {
				t.Errorf("%s contains banned process-spawn token %q", name, banned)
			}
		}
	}
}
