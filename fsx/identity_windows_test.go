package fsx

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"filedo/sysfolders"

	"golang.org/x/sys/windows"
)

// SP-0037 AUD-06-F1: "inside" and "overlaps" are decided on the volume and the
// path below its root, not on how the two paths happen to be spelled. The
// package comment has always promised that `\\localhost\D$` is resolved; a
// final path of `\\localhost\C$\..` against `C:\..` broke the promise.

func TestLiesWithin_DecidesOnVolumeAndThePathBelowIt(t *testing.T) {
	local := func(final string) Identity {
		return Identity{Final: final, Volume: `C:\`, VolSerial: 0xC0FFEE}
	}
	admin := func(final string) Identity {
		return Identity{Final: final, Volume: `\\localhost\C$\`, VolSerial: 0xC0FFEE}
	}
	other := func(final string) Identity {
		return Identity{Final: final, Volume: `D:\`, VolSerial: 0xD00D}
	}
	cases := []struct {
		name          string
		child, parent Identity
		want          bool
	}{
		{"the same folder, two spellings", admin(`\\localhost\C$\Data`), local(`C:\Data`), true},
		{"below it, the child under an administrative share", admin(`\\localhost\C$\Data\backup\deeper`), local(`C:\Data`), true},
		{"below it, the parent under an administrative share", local(`C:\Data\backup`), admin(`\\localhost\C$\Data`), true},
		{"case does not matter", admin(`\\LOCALHOST\c$\DATA\Sub`), local(`C:\data`), true},
		{"a sibling that shares a prefix", admin(`\\localhost\C$\Data2`), local(`C:\Data`), false},
		{"the parent below the child", local(`C:\Data`), admin(`\\localhost\C$\Data\sub`), false},
		{"another volume with the same path", other(`D:\Data\sub`), local(`C:\Data`), false},
		{"below a volume root", admin(`\\localhost\C$\Anything\at\all`), local(`C:\`), true},
		{"an unknown volume is never matched", Identity{Final: `C:\Data\x`}, Identity{Final: `D:\Data`}, false},
	}
	for _, c := range cases {
		if got := c.child.LiesWithin(c.parent); got != c.want {
			t.Errorf("%s: %q LiesWithin %q = %v, want %v", c.name, c.child.Final, c.parent.Final, got, c.want)
		}
	}
}

func TestRelToVolume_IsTheSameUnderEverySpelling(t *testing.T) {
	a := Identity{Final: `C:\Users\me\x`, Volume: `C:\`}.RelToVolume()
	b := Identity{Final: `\\localhost\C$\Users\me\x`, Volume: `\\localhost\C$\`}.RelToVolume()
	if a != `\Users\me\x` || b != a {
		t.Errorf("RelToVolume = %q and %q, want both %q", a, b, `\Users\me\x`)
	}
	if root := (Identity{Final: `C:\`, Volume: `C:\`}).RelToVolume(); root != `\` {
		t.Errorf("the root's RelToVolume = %q, want a lone separator", root)
	}
}

// adminShareOf returns dir spelled through the local administrative share of
// its drive, or skips the test when that share is not reachable here (it needs
// an administrative token, or an administrator-made share).
func adminShareOf(t *testing.T, dir string) string {
	t.Helper()
	vol := filepath.VolumeName(dir)
	if len(vol) != 2 || vol[1] != ':' {
		t.Skipf("%s is not on a lettered drive", dir)
	}
	share := `\\localhost\` + strings.ToUpper(vol[:1]) + `$` + dir[len(vol):]
	if _, err := os.Stat(share); err != nil {
		t.Skipf("the administrative share %s is not reachable: %v", share, err)
	}
	return share
}

func TestWithinAndOverlap_SeeThroughAnAdministrativeShare(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	if err := os.MkdirAll(filepath.Join(src, "existing"), 0o755); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(dir, "other")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	share := adminShareOf(t, dir)

	nestedExisting := filepath.Join(share, "src", "existing")
	nestedNew := filepath.Join(share, "src", "new", "deeper")
	sibling := filepath.Join(share, "other")

	for _, target := range []string{nestedExisting, nestedNew} {
		if in, err := Within(target, src); err != nil || !in {
			t.Errorf("Within(%q, %q) = %v, %v; want true, nil", target, src, in, err)
		}
		if in, err := Within(src, target); err != nil || in {
			t.Errorf("Within(%q, %q) = %v, %v; want false, nil (the parent is not inside the child)", src, target, in, err)
		}
		if ov, err := Overlap(src, target); err != nil || !ov {
			t.Errorf("Overlap(%q, %q) = %v, %v; want true, nil", src, target, ov, err)
		}
		if ov, err := Overlap(target, src); err != nil || !ov {
			t.Errorf("Overlap(%q, %q) = %v, %v; want true, nil", target, src, ov, err)
		}
	}
	if ov, err := Overlap(src, sibling); err != nil || ov {
		t.Errorf("Overlap(%q, %q) = %v, %v; want false, nil (a sibling folder)", src, sibling, ov, err)
	}
	if in, err := Within(sibling, src); err != nil || in {
		t.Errorf("Within(%q, %q) = %v, %v; want false, nil", sibling, src, in, err)
	}
}

// The volume read from the handle is the one Windows names, for a drive root, a
// deep name, a link and every drive of this PC.
func TestIdentityVolume_IsTheOneWindowsNames(t *testing.T) {
	deep := filepath.Join(t.TempDir(), "One", "two", "THREE")
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(deep, "f.txt")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	paths := []string{deep, file, os.Getenv("SystemRoot"), os.Getenv("ProgramFiles"), `C:\Documents and Settings`}
	for c := 'A'; c <= 'Z'; c++ {
		paths = append(paths, string(c)+`:\`)
	}
	read := 0
	for _, p := range paths {
		id, err := IdentityOf(p)
		if err != nil {
			continue // no such drive, no medium or no right
		}
		want, err := VolumePathName(id.Final)
		if err != nil {
			t.Fatal(err)
		}
		if id.Volume != want {
			t.Errorf("%s: volume %q, want %q", p, id.Volume, want)
		}
		h, err := openForIdentity(p)
		if err != nil {
			t.Fatal(err)
		}
		if volumeOfHandle(h, id.Final) != "" {
			read++
		}
		_ = windows.CloseHandle(h)
	}
	if read < 4 {
		t.Errorf("the volume came from the handle %d times", read)
	}
}

func TestLiesWithin_LocalShareRootAndUnresolvedUNC(t *testing.T) {
	local := func(final string) Identity {
		return Identity{Final: final, Volume: `C:\`, VolSerial: 0xC0FFEE}
	}
	localShare := func(final, backing string) Identity {
		return Identity{
			Final:       final,
			Volume:      `\\thispc\Share\`,
			VolSerial:   0xC0FFEE,
			localFinal:  backing,
			localVolume: `C:\`,
		}
	}
	unresolvedA := func(final string) Identity {
		return Identity{Final: final, Volume: `\\otherpc\ShareA\`, VolSerial: 0xC0FFEE}
	}
	unresolvedB := func(final string) Identity {
		return Identity{Final: final, Volume: `\\otherpc\ShareB\`, VolSerial: 0xC0FFEE}
	}

	if !localShare(`\\thispc\Share`, `C:\Work\Shared`).IsVolumeRoot() {
		t.Error("a resolved local share root must still report IsVolumeRoot() = true")
	}

	cases := []struct {
		name          string
		child, parent Identity
		want          bool
	}{
		{"sibling folder on same volume is not inside local share root", local(`C:\Work\Other`), localShare(`\\thispc\Share`, `C:\Work\Shared`), false},
		{"local share root is not inside sibling folder on same volume", localShare(`\\thispc\Share`, `C:\Work\Shared`), local(`C:\Work\Other`), false},
		{"folder sharing name with share subpath is not inside share subpath", local(`C:\sub`), localShare(`\\thispc\Share\sub`, `C:\Work\Shared\sub`), false},
		{"share root equals its own backing folder", localShare(`\\thispc\Share`, `C:\Work\Shared`), local(`C:\Work\Shared`), true},
		{"backing subfolder lies inside local share root", local(`C:\Work\Shared\sub`), localShare(`\\thispc\Share`, `C:\Work\Shared`), true},
		{"local share root lies inside parent of backing folder", localShare(`\\thispc\Share`, `C:\Work\Shared`), local(`C:\Work`), true},
		{"local share subfolder lies inside backing folder", localShare(`\\thispc\Share\sub\deeper`, `C:\Work\Shared\sub\deeper`), local(`C:\Work\Shared`), true},
		{"unresolved remote share does not contain local folder on matching serial", local(`C:\Work\Other`), unresolvedA(`\\otherpc\ShareA`), false},
		{"unresolved remote share does not contain another remote share", unresolvedB(`\\otherpc\ShareB`), unresolvedA(`\\otherpc\ShareA`), false},
		{"subfolder inside same unresolved remote share still matches", unresolvedA(`\\otherpc\ShareA\sub`), unresolvedA(`\\otherpc\ShareA`), true},
	}
	for _, c := range cases {
		if got := c.child.LiesWithin(c.parent); got != c.want {
			t.Errorf("%s: %q LiesWithin %q = %v, want %v", c.name, c.child.Final, c.parent.Final, got, c.want)
		}
	}
}

func TestPopulateLocalShare_ResolvesAndVerifiesSameObject(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "Shared")
	sub := filepath.Join(src, "inner")
	other := filepath.Join(dir, "Other")
	for _, d := range []string{sub, other} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	srcID, err := IdentityOf(src)
	if err != nil {
		t.Fatal(err)
	}
	subID, err := IdentityOf(sub)
	if err != nil {
		t.Fatal(err)
	}
	otherID, err := IdentityOf(other)
	if err != nil {
		t.Fatal(err)
	}

	prev := localShareLookup
	t.Cleanup(func() { localShareLookup = prev })
	localShareLookup = func(share string) (string, bool) {
		if strings.EqualFold(share, "TestShare") {
			return src, true
		}
		return "", false
	}

	// Share root pointing to src on this PC.
	shareRoot := Identity{
		Final:     `\\thispc\TestShare`,
		Volume:    `\\thispc\TestShare\`,
		VolSerial: srcID.VolSerial,
		FileIndex: srcID.FileIndex,
		IsDir:     true,
	}
	populateLocalShare(&shareRoot)
	if shareRoot.localFinal != srcID.Final || shareRoot.localVolume != srcID.Volume {
		t.Fatalf("populateLocalShare root got (%q, %q), want (%q, %q)", shareRoot.localFinal, shareRoot.localVolume, srcID.Final, srcID.Volume)
	}
	if !shareRoot.IsVolumeRoot() {
		t.Error("shareRoot.IsVolumeRoot() = false, want true")
	}
	if otherID.LiesWithin(shareRoot) || shareRoot.LiesWithin(otherID) {
		t.Error("sibling folder on the same volume must not overlap the share root")
	}
	if !subID.LiesWithin(shareRoot) {
		t.Error("subfolder of backing directory must lie within the share root")
	}

	// Share subfolder pointing to src\inner on this PC.
	shareSub := Identity{
		Final:     `\\thispc\TestShare\inner`,
		Volume:    `\\thispc\TestShare\`,
		VolSerial: subID.VolSerial,
		FileIndex: subID.FileIndex,
		IsDir:     true,
	}
	populateLocalShare(&shareSub)
	if shareSub.localFinal != subID.Final || shareSub.localVolume != subID.Volume {
		t.Fatalf("populateLocalShare sub got (%q, %q), want (%q, %q)", shareSub.localFinal, shareSub.localVolume, subID.Final, subID.Volume)
	}
	if !shareSub.LiesWithin(srcID) {
		t.Error("share subfolder must lie within the share's backing directory")
	}

	// Remote share with the same name but a different VolSerial must be rejected.
	remoteShare := Identity{
		Final:     `\\otherpc\TestShare`,
		Volume:    `\\otherpc\TestShare\`,
		VolSerial: srcID.VolSerial ^ 0x1,
		FileIndex: srcID.FileIndex,
		IsDir:     true,
	}
	populateLocalShare(&remoteShare)
	if remoteShare.localFinal != "" || remoteShare.localVolume != "" {
		t.Fatalf("remote share with mismatched serial must not bind to local folder: got (%q, %q)", remoteShare.localFinal, remoteShare.localVolume)
	}
}

func TestSplitUNCShareAndAdminDriveShare(t *testing.T) {
	cases := []struct {
		vol       string
		wantSrv   string
		wantShare string
		wantOK    bool
		wantAdmin bool
	}{
		{`\\localhost\C$\`, "localhost", "C$", true, true},
		{`\\thispc\MyShare\`, "thispc", "MyShare", true, false},
		{`\\thispc\ADMIN$\`, "thispc", "ADMIN$", true, false},
		{`\\?\Volume{1234}\`, "", "", false, false},
		{`\\.\C:\`, "", "", false, false},
		{`C:\`, "", "", false, false},
	}
	for _, c := range cases {
		srv, share, ok := splitUNCShare(c.vol)
		if ok != c.wantOK || srv != c.wantSrv || share != c.wantShare {
			t.Errorf("splitUNCShare(%q) = (%q, %q, %v), want (%q, %q, %v)", c.vol, srv, share, ok, c.wantSrv, c.wantShare, c.wantOK)
		}
		if ok && isAdminDriveShare(share) != c.wantAdmin {
			t.Errorf("isAdminDriveShare(%q) = %v, want %v", share, isAdminDriveShare(share), c.wantAdmin)
		}
	}
}

func TestLookupLocalSharePathAdminDollarStrippedEnv(t *testing.T) {
	want := sysfolders.AuthoritativeWindowsDir()
	if want == "" {
		t.Fatal("AuthoritativeWindowsDir returned empty")
	}
	t.Setenv("SystemRoot", "")
	t.Setenv("windir", "")
	got, ok := lookupLocalSharePath("ADMIN$")
	if !ok || !strings.EqualFold(got, want) {
		t.Fatalf("stripped env: lookupLocalSharePath(ADMIN$) = (%q, %v), want (%q, true)", got, ok, want)
	}
	t.Setenv("SystemRoot", t.TempDir())
	got, ok = lookupLocalSharePath("ADMIN$")
	if !ok || !strings.EqualFold(got, want) {
		t.Fatalf("false env: lookupLocalSharePath(ADMIN$) = (%q, %v), want (%q, true)", got, ok, want)
	}
}
