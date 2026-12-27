package main

// SP-0027 wipe tickets. The classifier rows (WIPE-01, WIPE-02) call the
// classifier only - nothing real is ever wiped; the black-box rows wipe
// folders under t.TempDir() and nothing else.

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"filedo/fsx"
	"filedo/sysfolders"

	"golang.org/x/sys/windows"
)

func TestClassifyWipeTargetRootSpellings(t *testing.T) {
	sysDrive := os.Getenv("SystemDrive")
	if sysDrive == "" {
		sysDrive = "C:"
	}
	rows := []string{
		`\\?\UNC\filedo-no-such-srv\share\`,
		`\\?\` + sysDrive + `\`,
		`\\.\` + sysDrive + `\`,
		`\\filedo-no-such-srv\share`,
		`//filedo-no-such-srv/share`,
		`D:`, `D:/`, `D:\.`, `D:\ `, `D:\..`,
		sysDrive + `\`,
	}
	// The volume's GUID name and its GLOBALROOT device path, from the system.
	buf := make([]uint16, 64)
	root, _ := windows.UTF16PtrFromString(sysDrive + `\`)
	if err := windows.GetVolumeNameForVolumeMountPoint(root, &buf[0], uint32(len(buf))); err == nil {
		rows = append(rows, windows.UTF16ToString(buf))
	} else {
		t.Logf("no volume GUID name for %s: %v", sysDrive, err)
	}
	dev := make([]uint16, 512)
	name, _ := windows.UTF16PtrFromString(sysDrive)
	if n, err := windows.QueryDosDevice(name, &dev[0], uint32(len(dev))); err == nil && n > 0 {
		rows = append(rows, `\\?\GLOBALROOT`+windows.UTF16ToString(dev)+`\`)
	} else {
		t.Logf("QueryDosDevice(%s): %v", sysDrive, err)
	}
	rows = append(rows, `\\?\GLOBALROOT\Device\HarddiskVolume7\`)

	for _, p := range rows {
		if dangerous, reason := classifyWipeTarget(p); !dangerous {
			t.Errorf("%q is not classified dangerous (WIPE-01)", p)
		} else {
			t.Logf("%-50q %s", p, reason)
		}
	}

	plain := filepath.Join(t.TempDir(), "plain")
	os.MkdirAll(plain, 0o755)
	if dangerous, reason := classifyWipeTarget(plain); dangerous {
		t.Errorf("an ordinary folder is classified dangerous: %s", reason)
	}
}

func TestClassifyWipeTargetProtectedFolders(t *testing.T) {
	temp := os.Getenv("TEMP")
	profile := os.Getenv("USERPROFILE")
	sysRoot := os.Getenv("SystemRoot")
	if temp == "" || profile == "" || sysRoot == "" {
		t.Skip("TEMP, USERPROFILE or SystemRoot is not set")
	}
	exe, _ := os.Executable()
	rows := []string{
		temp,
		`\\?\` + temp,
		`\\.\` + temp,
		filepath.Dir(temp), // ...\AppData\Local, a parent of TEMP
		profile,
		filepath.Dir(profile), // the profiles root
		filepath.Join(sysRoot, "Temp"),
		sysRoot,
		filepath.Join(sysRoot, "System32"),
		os.Getenv("ProgramFiles"),
		filepath.Join(os.Getenv("LOCALAPPDATA"), "FileDO"),
		filepath.Dir(exe),
	}
	// The 8.3 spelling of TEMP, when the volume keeps short names.
	long, _ := windows.UTF16PtrFromString(temp)
	short := make([]uint16, 512)
	if n, err := windows.GetShortPathName(long, &short[0], uint32(len(short))); err == nil && n > 0 {
		if s := windows.UTF16ToString(short[:n]); !strings.EqualFold(s, temp) {
			rows = append(rows, s)
		} else {
			t.Logf("TEMP has no distinct 8.3 spelling here; row skipped")
		}
	}
	// The administrative share, when it is reachable.
	if len(temp) > 2 && temp[1] == ':' {
		admin := `\\localhost\` + temp[:1] + `$` + temp[2:]
		if _, err := os.Stat(admin); err == nil {
			rows = append(rows, admin)
		} else {
			t.Logf("%s is not reachable (%v); row skipped", admin, err)
		}
	}

	for _, p := range rows {
		if p == "" {
			continue
		}
		if dangerous, reason := classifyWipeTarget(p); !dangerous {
			t.Errorf("%q is not classified dangerous (WIPE-02)", p)
		} else {
			t.Logf("%-70q %s", p, reason)
		}
	}
}

func TestWipeDisplayPathAndDeviceRoot(t *testing.T) {
	for in, want := range map[string]string{`D:`: `D:\`, `d:/`: `D:\`, `D:\`: `D:\`, `D:\sub`: `D:\sub`} {
		if got := deviceRootPath(in); got != want {
			t.Errorf("deviceRootPath(%q) = %q, want %q", in, got, want)
		}
	}
	if dangerous, _ := classifyWipeTarget(deviceRootPath("D:")); !dangerous {
		t.Errorf("the device verb's D: is not a dangerous root")
	}

	dir := t.TempDir()
	sub := filepath.Join(dir, "Sub")
	os.MkdirAll(sub, 0o755)
	t.Chdir(dir)
	want, err := resolvedPath(sub)
	if err != nil {
		t.Fatal(err)
	}
	if got := wipeDisplayPath("sub"); got != want || !filepath.IsAbs(got) {
		t.Errorf("wipeDisplayPath(\"sub\") = %q, want the canonical %q", got, want)
	}
	j := filepath.Join(dir, "Link")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", j, sub).CombinedOutput(); err == nil {
		if got := wipeDisplayPath(j); got != want {
			t.Errorf("a junction is shown as %q, want the folder it names, %q", got, want)
		}
	} else {
		t.Logf("mklink /J unavailable (%v: %s)", err, out)
	}
}

func TestWipeRefusesReparsePoint(t *testing.T) {
	wd := t.TempDir()
	data := filepath.Join(wd, "data")
	writeFile(t, filepath.Join(data, "keep.txt"), []byte("keep"))
	link := filepath.Join(wd, "link")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, data).CombinedOutput(); err != nil {
		t.Skipf("mklink /J unavailable (%v: %s)", err, out)
	}
	for _, target := range []string{link, link + `\`} {
		out, code := run(t, wd, "folder", target, "wipe", "--force")
		if code != 2 {
			t.Errorf("wiping a junction exited %d, want 2 (WIPE-03)\n%s", code, out)
		}
		if _, err := os.Lstat(link); err != nil || !hasReparsePoint(link) {
			t.Fatalf("the junction is gone or no longer a link: %v", err)
		}
		if !exists(filepath.Join(data, "keep.txt")) {
			t.Fatalf("the data behind the junction was deleted")
		}
	}
}

func icaclsOf(t *testing.T, dir string) string {
	t.Helper()
	out, err := exec.Command("icacls", dir).CombinedOutput()
	if err != nil {
		t.Skipf("icacls unavailable: %v", err)
	}
	return string(out)
}

func TestWipeKeepsFolderACL(t *testing.T) {
	wd := t.TempDir()
	box := filepath.Join(wd, "box")
	writeFile(t, filepath.Join(box, "a.txt"), []byte("a"))
	writeFile(t, filepath.Join(box, "sub", "b.txt"), []byte("b"))
	if out, err := exec.Command("icacls", box, "/grant", "*S-1-1-0:(OI)(CI)(RX)").CombinedOutput(); err != nil {
		t.Skipf("icacls /grant unavailable (%v: %s)", err, out)
	}
	before := icaclsOf(t, box)

	out, code := run(t, wd, "folder", box, "wipe", "--force")
	if code != 0 {
		t.Fatalf("wipe exited %d\n%s", code, out)
	}
	entries, err := os.ReadDir(box)
	if err != nil {
		t.Fatalf("the folder itself is gone: %v", err)
	}
	if len(entries) != 0 {
		t.Errorf("%d entries survived the wipe", len(entries))
	}
	if after := icaclsOf(t, box); after != before {
		t.Errorf("the folder's access list changed (WIPE-04)\nbefore:\n%s\nafter:\n%s", before, after)
	}
}

func TestWipeLockedFileNotProven(t *testing.T) {
	wd := t.TempDir()
	box := filepath.Join(wd, "box")
	writeFile(t, filepath.Join(box, "a.txt"), []byte("a"))
	writeFile(t, filepath.Join(box, "sub", "b.txt"), []byte("b"))
	locked := filepath.Join(box, "locked.txt")
	writeFile(t, locked, []byte("in use"))
	release := holdExclusively(t, locked)
	defer release()

	out, code := run(t, wd, "folder", box, "wipe", "--force")
	if code != 2 {
		t.Errorf("a wipe that left a locked file exited %d, want 2 (WIPE-06)\n%s", code, out)
	}
	if exists(filepath.Join(box, "a.txt")) || exists(filepath.Join(box, "sub")) {
		t.Errorf("the entries that could be deleted were not")
	}
	if !exists(locked) {
		t.Errorf("the locked file is gone - the test did not hold it")
	}
}

func TestClassifyProtectedTargetStrippedAndFalseEnv(t *testing.T) {
	realWin := sysfolders.AuthoritativeWindowsDir()
	realPF := sysfolders.AuthoritativeProgramFiles()
	realProfile := sysfolders.AuthoritativeProfileDir()
	if realWin == "" || len(realPF) == 0 || realProfile == "" {
		t.Fatalf("authoritative discovery failed: win=%q pf=%v profile=%q", realWin, realPF, realProfile)
	}

	t.Run("stripped env", func(t *testing.T) {
		for _, k := range []string{
			"ProgramFiles", "ProgramFiles(x86)", "ProgramW6432",
			"SystemRoot", "windir", "USERPROFILE", "LOCALAPPDATA", "SystemDrive",
		} {
			t.Setenv(k, "")
		}
		protected := []string{
			realWin,
			filepath.Join(realWin, "System32"),
			realProfile,
		}
		for _, pf := range realPF {
			protected = append(protected, pf, filepath.Join(pf, "Common Files"))
		}
		for _, p := range protected {
			if dangerous, reason := classifyProtectedTarget(p, false); !dangerous {
				t.Errorf("with stripped env, %q must be classified protected (got reason=%q)", p, reason)
			}
		}
		plain := filepath.Join(t.TempDir(), "plain")
		if err := os.MkdirAll(plain, 0o755); err != nil {
			t.Fatal(err)
		}
		if dangerous, reason := classifyProtectedTarget(plain, false); dangerous {
			t.Errorf("ordinary folder classified protected: %q", reason)
		}
	})

	t.Run("false env", func(t *testing.T) {
		scratchWin := filepath.Join(t.TempDir(), "fake-win")
		scratchPF := filepath.Join(t.TempDir(), "fake-pf")
		unrelated := filepath.Join(t.TempDir(), "unrelated")
		for _, d := range []string{scratchWin, scratchPF, unrelated} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		t.Setenv("SystemRoot", scratchWin)
		t.Setenv("windir", "")
		t.Setenv("ProgramFiles", scratchPF)
		t.Setenv("ProgramFiles(x86)", "")
		t.Setenv("ProgramW6432", "")

		for _, p := range []string{realWin, realPF[0], scratchWin, scratchPF} {
			if dangerous, reason := classifyProtectedTarget(p, false); !dangerous {
				t.Errorf("with false env, %q must be classified protected (got reason=%q)", p, reason)
			}
		}
		if dangerous, reason := classifyProtectedTarget(unrelated, false); dangerous {
			t.Errorf("unrelated folder classified protected: %q", reason)
		}
	})
}

// classifyOldForDiff is the pre-FILEDO-1701 classify implementation kept
// verbatim inside the test so the differential test proves identical verdicts.
func classifyOldForDiff(protection *wipeProtection, targetPath string, allowInstallFolder bool) (dangerous bool, reason string) {
	if r := wipeRootBySpelling(targetPath); r != "" {
		return true, r
	}
	if hasReparsePoint(trimTrailingSeparators(targetPath)) {
		return true, "target is a reparse point (junction/symlink/mount point)"
	}
	if id, err := pathIdentityOf(targetPath); err == nil {
		if id.IsVolumeRoot() {
			return true, "target is the root of a volume (" + id.Volume + ")"
		}
		if r := protection.protectedByIdentity(id, allowInstallFolder); r != "" {
			return true, r
		}
	}
	if canon, err := resolvedPath(targetPath); err == nil {
		if vol, verr := volumePathNameOf(canon); verr == nil && strings.EqualFold(ensureSep(canon), vol) {
			return true, "target is the root of a volume (" + vol + ")"
		}
		if r := protection.protectedByCanonical(canon, allowInstallFolder); r != "" {
			return true, r
		}
	}
	return false, ""
}

type pathOpCounts struct {
	identity        int
	resolve         int
	resolveIdentity int
	volumePath      int
}

func (c pathOpCounts) totalOpens() int {
	return c.identity + c.resolve + c.resolveIdentity
}

func hookPathOpCounts(t *testing.T) *pathOpCounts {
	t.Helper()
	var c pathOpCounts
	prevID, prevRes, prevResID, prevVol := pathIdentityOf, resolvedPath, resolveIdentityOf, volumePathNameOf
	pathIdentityOf = func(p string) (PathIdentity, error) { c.identity++; return prevID(p) }
	resolvedPath = func(p string) (string, error) { c.resolve++; return prevRes(p) }
	resolveIdentityOf = func(p string) (PathIdentity, bool, error) { c.resolveIdentity++; return prevResID(p) }
	volumePathNameOf = func(p string) (string, error) { c.volumePath++; return prevVol(p) }
	t.Cleanup(func() {
		pathIdentityOf, resolvedPath, resolveIdentityOf, volumePathNameOf = prevID, prevRes, prevResID, prevVol
	})
	return &c
}

func pickFreeSubstDrive(t *testing.T) string {
	t.Helper()
	mask, err := windows.GetLogicalDrives()
	if err != nil {
		t.Skipf("GetLogicalDrives failed: %v", err)
	}
	for c := byte('Z'); c >= byte('M'); c-- {
		if mask&(1<<(c-'A')) == 0 {
			return string(c) + ":"
		}
	}
	t.Skip("no free drive letter for subst")
	return ""
}

func TestClassifyProtectedTargetDifferential(t *testing.T) {
	dir := t.TempDir()
	plainDir := filepath.Join(dir, "plain-dir")
	if err := os.MkdirAll(plainDir, 0o755); err != nil {
		t.Fatal(err)
	}
	plainFile := filepath.Join(plainDir, "sample.txt")
	if err := os.WriteFile(plainFile, []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	missingFile := filepath.Join(dir, "does-not-exist.txt")

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	installDir := filepath.Dir(exe)
	sysRoot := sysfolders.AuthoritativeWindowsDir()
	fileInProtected := ""
	for _, name := range []string{"win.ini", `System32\notepad.exe`, `System32\kernel32.dll`} {
		cand := filepath.Join(sysRoot, name)
		if _, serr := os.Stat(cand); serr == nil {
			fileInProtected = cand
			break
		}
	}
	if fileInProtected == "" {
		t.Fatal("could not find an existing file inside Windows dir")
	}

	type diffCase struct {
		name  string
		path  string
		allow bool
	}
	cases := []diffCase{
		{"plain file", plainFile, false},
		{"plain dir", plainDir, false},
		{"trailing dot file", plainFile + ".", false},
		{"trailing dot dir", plainDir + ".", false},
		{"missing target", missingFile, false},
		{"missing inside protected tree", filepath.Join(sysRoot, "no-such-file-filedo-1701.txt"), false},
		{"install folder disallowed", installDir, false},
		{"install folder allowed", installDir, true},
		{"file inside protected tree", fileInProtected, false},
		{"protected folder itself", sysRoot, false},
	}

	// 8.3 short name of a long file/dir name when short names are enabled.
	// Check t.TempDir() first, then ProgramFiles/TEMP on the system drive.
	shortAdded := false
	longFile := filepath.Join(plainDir, "verylongfilename_for_short_name_check.txt")
	shortCandidates := []string{}
	if err := os.WriteFile(longFile, []byte("8.3"), 0o644); err == nil {
		shortCandidates = append(shortCandidates, longFile)
	}
	for _, c := range []string{os.Getenv("ProgramFiles"), os.Getenv("ProgramFiles(x86)"), os.Getenv("TEMP")} {
		if c != "" {
			shortCandidates = append(shortCandidates, c)
		}
	}
	for _, cand := range shortCandidates {
		lp, _ := windows.UTF16PtrFromString(cand)
		buf := make([]uint16, 512)
		if n, err := windows.GetShortPathName(lp, &buf[0], uint32(len(buf))); err == nil && n > 0 {
			if short := windows.UTF16ToString(buf[:n]); !strings.EqualFold(short, cand) {
				cases = append(cases, diffCase{"8.3 short name", short, false})
				shortAdded = true
				break
			}
		}
	}
	if !shortAdded {
		t.Log("8.3 short names not generated on any checked volume; row skipped")
	}

	// subst drive pointing at plainDir.
	substLetter := pickFreeSubstDrive(t)
	if out, err := exec.Command("subst", substLetter, plainDir).CombinedOutput(); err == nil {
		t.Cleanup(func() { _ = exec.Command("subst", substLetter, "/D").Run() })
		cases = append(cases,
			diffCase{"subst file", substLetter + `\sample.txt`, false},
			diffCase{"subst dir", substLetter + `\`, false},
		)
	} else {
		t.Logf("subst unavailable (%v: %s); row skipped", err, out)
	}

	// \\localhost\C$ and //localhost/C$ when reachable.
	if len(plainFile) > 2 && plainFile[1] == ':' {
		drive := strings.ToUpper(plainFile[:1])
		adminBack := `\\localhost\` + drive + `$` + plainFile[2:]
		adminFwd := `//localhost/` + drive + `$` + strings.ReplaceAll(plainFile[2:], `\`, `/`)
		if _, err := os.Stat(adminBack); err == nil {
			cases = append(cases,
				diffCase{"admin share backslash file", adminBack, false},
				diffCase{"admin share slash file", adminFwd, false},
				diffCase{"admin share protected file", `\\localhost\` + strings.ToUpper(fileInProtected[:1]) + `$` + fileInProtected[2:], false},
			)
		} else {
			t.Logf("%s unreachable (%v); row skipped", adminBack, err)
		}
	}

	// Junction and a file inside it.
	junc := filepath.Join(dir, "junc")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", junc, plainDir).CombinedOutput(); err == nil {
		cases = append(cases,
			diffCase{"junction itself", junc, false},
			diffCase{"file inside junction", filepath.Join(junc, "sample.txt"), false},
		)
	} else {
		t.Logf("mklink /J unavailable (%v: %s); row skipped", err, out)
	}

	for _, c := range cases {
		var oldProt, newProt wipeProtection
		oldD, oldR := classifyOldForDiff(&oldProt, c.path, c.allow)
		newD, newR := newProt.classify(c.path, c.allow)
		if oldD != newD || oldR != newR {
			t.Errorf("%s (%q, allow=%v): old=(%v, %q) new=(%v, %q)", c.name, c.path, c.allow, oldD, oldR, newD, newR)
		}
	}

	// Unreadable target: pathIdentityOf fails with ERROR_ACCESS_DENIED.
	t.Run("unreadable target", func(t *testing.T) {
		prevID := pathIdentityOf
		pathIdentityOf = func(p string) (PathIdentity, error) {
			if strings.EqualFold(p, plainFile) {
				return PathIdentity{}, &os.PathError{Op: "open", Path: p, Err: windows.ERROR_ACCESS_DENIED}
			}
			return prevID(p)
		}
		t.Cleanup(func() { pathIdentityOf = prevID })
		var oldProt, newProt wipeProtection
		oldD, oldR := classifyOldForDiff(&oldProt, plainFile, false)
		newD, newR := newProt.classify(plainFile, false)
		if oldD != newD || oldR != newR {
			t.Errorf("unreadable target: old=(%v, %q) new=(%v, %q)", oldD, oldR, newD, newR)
		}
	})

	// %TEMP% pointing at a regular file and a hard link to it: must not skip protectedByIdentity.
	t.Run("temp names a regular file", func(t *testing.T) {
		tempFile := filepath.Join(dir, "temp-is-file.txt")
		if err := os.WriteFile(tempFile, []byte("t"), 0o644); err != nil {
			t.Fatal(err)
		}
		hardLink := filepath.Join(dir, "temp-hardlink.txt")
		if err := os.Link(tempFile, hardLink); err != nil {
			t.Skipf("os.Link unavailable: %v", err)
		}
		t.Setenv("TEMP", tempFile)
		var oldProt, newProt wipeProtection
		if newProt.allProtectedAncestorsAreDirs() {
			t.Fatal("allProtectedAncestorsAreDirs must be false when TEMP names a regular file")
		}
		for _, p := range []string{tempFile, hardLink} {
			oldD, oldR := classifyOldForDiff(&oldProt, p, false)
			newD, newR := newProt.classify(p, false)
			if !newD || oldD != newD || oldR != newR {
				t.Errorf("%q: old=(%v, %q) new=(%v, %q)", p, oldD, oldR, newD, newR)
			}
		}
	})

	// FileIndex == 0 must not skip protectedByIdentity.
	t.Run("file index zero runs identity check", func(t *testing.T) {
		prevID := pathIdentityOf
		pathIdentityOf = func(p string) (PathIdentity, error) {
			id, err := prevID(p)
			if err == nil && strings.EqualFold(p, plainFile) {
				id.FileIndex = 0
			}
			return id, err
		}
		t.Cleanup(func() { pathIdentityOf = prevID })
		var p wipeProtection
		_, _ = p.classify(plainFile, false)
		if !p.ancestorsLoaded {
			t.Fatal("expected loadAncestors to run when target FileIndex == 0")
		}
	})

	// GUID / UNC fallback keeps VolumePathName call (verifier correction 4).
	t.Run("unc fallback calls volumePathNameOf", func(t *testing.T) {
		if len(plainFile) <= 2 || plainFile[1] != ':' {
			t.Skip("not on a lettered drive")
		}
		adminBack := `\\localhost\` + strings.ToUpper(plainFile[:1]) + `$` + plainFile[2:]
		if _, err := os.Stat(adminBack); err != nil {
			t.Skipf("%s unreachable: %v", adminBack, err)
		}
		counts := hookPathOpCounts(t)
		var p wipeProtection
		_, _ = p.classify(adminBack, false)
		if counts.volumePath == 0 {
			t.Fatal("expected VolumePathName to be called for UNC final path")
		}
	})

	// Open count comparison on a single regular file target.
	t.Run("single regular file opens old vs new", func(t *testing.T) {
		var oldProt, newProt wipeProtection
		counts := hookPathOpCounts(t)
		before := *counts
		_, _ = classifyOldForDiff(&oldProt, plainFile, false)
		oldOpens := counts.totalOpens() - before.totalOpens()
		oldVol := counts.volumePath - before.volumePath

		before = *counts
		_, _ = newProt.classify(plainFile, false)
		newOpens := counts.totalOpens() - before.totalOpens()
		newVol := counts.volumePath - before.volumePath
		newAncLoaded := newProt.ancestorsLoaded

		t.Logf("classify(plainFile): old opens=%d volCalls=%d ancLoaded=%v | new opens=%d volCalls=%d ancLoaded=%v",
			oldOpens, oldVol, oldProt.ancestorsLoaded, newOpens, newVol, newAncLoaded)
		if newAncLoaded {
			t.Errorf("new classify loaded ancestors for a regular file when all protected paths are dirs")
		}
		if newOpens >= oldOpens {
			t.Errorf("new opens (%d) did not drop below old opens (%d)", newOpens, oldOpens)
		}
		if newVol != 0 {
			t.Errorf("new classify called VolumePathName %d times for a local DOS file, want 0", newVol)
		}
	})

	// Small-operation open counts for move --replace and write-text.
	t.Run("move replace and write-text open counts", func(t *testing.T) {
		work, _ := setupUndoTestEnv(t)
		src := filepath.Join(work, "src.txt")
		dst := filepath.Join(work, "dst.txt")
		wt := filepath.Join(work, "wt.txt")
		if err := os.WriteFile(src, []byte("from"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dst, []byte("old"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := fsx.IdentityOf(dst); err != nil {
			t.Fatal(err)
		}

		counts := hookPathOpCounts(t)
		before := *counts
		_, raw, code := runJSONDispatch(t, "move", src, dst, "--replace", "--permanent", "--yes", "--json")
		if code != 0 {
			t.Fatalf("move --replace failed: code=%d raw=%s", code, raw)
		}
		moveAfter := pathOpCounts{
			identity:        counts.identity - before.identity,
			resolve:         counts.resolve - before.resolve,
			resolveIdentity: counts.resolveIdentity - before.resolveIdentity,
			volumePath:      counts.volumePath - before.volumePath,
		}

		before = *counts
		_, raw, code = runJSONDispatch(t, "write-text", wt, "--text", "hello", "--json")
		if code != 0 {
			t.Fatalf("write-text new failed: code=%d raw=%s", code, raw)
		}
		wtNewAfter := pathOpCounts{
			identity:        counts.identity - before.identity,
			resolve:         counts.resolve - before.resolve,
			resolveIdentity: counts.resolveIdentity - before.resolveIdentity,
			volumePath:      counts.volumePath - before.volumePath,
		}

		before = *counts
		_, raw, code = runJSONDispatch(t, "write-text", wt, "--text", "world", "--replace", "--json")
		if code != 0 {
			t.Fatalf("write-text --replace failed: code=%d raw=%s", code, raw)
		}
		wtRepAfter := pathOpCounts{
			identity:        counts.identity - before.identity,
			resolve:         counts.resolve - before.resolve,
			resolveIdentity: counts.resolveIdentity - before.resolveIdentity,
			volumePath:      counts.volumePath - before.volumePath,
		}

		t.Logf("move --replace --permanent: opens=%d (id=%d resolve=%d resID=%d vol=%d)",
			moveAfter.totalOpens(), moveAfter.identity, moveAfter.resolve, moveAfter.resolveIdentity, moveAfter.volumePath)
		t.Logf("write-text (new):           opens=%d (id=%d resolve=%d resID=%d vol=%d)",
			wtNewAfter.totalOpens(), wtNewAfter.identity, wtNewAfter.resolve, wtNewAfter.resolveIdentity, wtNewAfter.volumePath)
		t.Logf("write-text (--replace):     opens=%d (id=%d resolve=%d resID=%d vol=%d)",
			wtRepAfter.totalOpens(), wtRepAfter.identity, wtRepAfter.resolve, wtRepAfter.resolveIdentity, wtRepAfter.volumePath)

		// Batch write-text shares one wipeProtection across all rows.
		manifest := filepath.Join(work, "batch.jsonl")
		b1 := filepath.Join(work, "b1.txt")
		b2 := filepath.Join(work, "b2.txt")
		b3 := filepath.Join(work, "b3.txt")
		lines := []string{
			`{"path":` + `"` + strings.ReplaceAll(b1, `\`, `\\`) + `","text":"one"}`,
			`{"path":` + `"` + strings.ReplaceAll(b2, `\`, `\\`) + `","text":"two"}`,
			`{"path":` + `"` + strings.ReplaceAll(b3, `\`, `\\`) + `","text":"three"}`,
		}
		if err := os.WriteFile(manifest, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		before = *counts
		_, raw, code = runJSONDispatch(t, "write-text", "--writes-from", manifest, "--replace", "--json")
		if code != 0 {
			t.Fatalf("write-text --writes-from failed: code=%d raw=%s", code, raw)
		}
		batchAfter := pathOpCounts{
			identity:        counts.identity - before.identity,
			resolve:         counts.resolve - before.resolve,
			resolveIdentity: counts.resolveIdentity - before.resolveIdentity,
			volumePath:      counts.volumePath - before.volumePath,
		}
		t.Logf("write-text batch (3 rows):  opens=%d (id=%d resolve=%d resID=%d vol=%d), %.1f opens/row",
			batchAfter.totalOpens(), batchAfter.identity, batchAfter.resolve, batchAfter.resolveIdentity, batchAfter.volumePath,
			float64(batchAfter.totalOpens())/3.0)
	})

	// write-text target whose own identity cannot be read inside a protected
	// tree must still be refused by the second pass (parent insideProtected).
	t.Run("write-text unreadable target inside protected tree refused", func(t *testing.T) {
		winDir := sysfolders.WindowsDir()
		target := filepath.Join(winDir, "filedo-1702-never-created.txt")
		prevID := pathIdentityOf
		prevRes := resolveIdentityOf
		pathIdentityOf = func(p string) (PathIdentity, error) {
			if strings.EqualFold(p, target) {
				return PathIdentity{}, os.ErrPermission
			}
			return prevID(p)
		}
		resolveIdentityOf = func(p string) (PathIdentity, bool, error) {
			if strings.EqualFold(p, target) {
				return PathIdentity{}, false, os.ErrPermission
			}
			return prevRes(p)
		}
		t.Cleanup(func() {
			pathIdentityOf = prevID
			resolveIdentityOf = prevRes
		})
		var p wipeProtection
		_, err := validateWriteTextTargetWith(&p, target, target, true)
		if err == nil {
			t.Fatal("expected refusal for unreadable write-text target inside protected Windows tree")
		}
		jerr, ok := err.(*jsonRefusalError)
		if !ok || jerr.code != 12 || jerr.reason != reasonProtectedTarget {
			t.Fatalf("unexpected error: %T %v (want jsonRefusalError code=12 reason=%s)", err, err, reasonProtectedTarget)
		}
	})
}
