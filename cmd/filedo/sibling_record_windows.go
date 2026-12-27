//go:build windows

package main

import (
	"os"
	"path/filepath"
	"strings"

	"filedo/regread"

	"golang.org/x/sys/windows/registry"
)

// The per-user install record of SIBLING-INVOCATION 0.2 rule 1 (FILEDO-0567).
//
// One key per program under HKCU\Software\SZA\Programs\<ProductId> tells the owner's other programs
// where filedo.exe is: four string values, Exe (absolute), Channel, Version and ManifestVersion
// (the commands manifest cliVersion). Two writers, one shape:
//
//   - the MSI (packaging/wix/FileDO.wxs, component SiblingInstallRecord), and through it the setup
//     EXE, writes and removes the record for the account that runs the install;
//   - this file writes it at the first start of filedo.exe where no installer ran for this account:
//     a hand copy, a winget portable copy, or a Store (MSIX) build that has an execution alias.
//     A Store build without the alias writes nothing and stays "not found" (rule 1).
//
// A record whose Exe names a file that exists is live and is never taken over by another copy; one
// that is absent, incomplete, relative or names a missing file is stale and is replaced (0.2).
// The record holds the four values and nothing else: no user name, no secret (rule 6).
//
// A carried copy (0.3 rule 7) - a filedo.exe another product ships inside its own package, marked by
// a filedo.carried file beside it - is not an installation: it writes no record, and an existing
// record whose Exe has that marker beside it is stale and taken over by the next installed copy.
const (
	// siblingProductID is the frozen install identity name, the winget PackageIdentifier.
	siblingProductID = "SerZhyAle.FileDO"
	// siblingRecordRoot is the parent key of every program's record.
	siblingRecordRoot = `Software\SZA\Programs`
	// siblingRegRootEnv points the record at a scratch subkey of HKCU. Tests only; unset in
	// every shipped run.
	siblingRegRootEnv = "FILEDO_SIBLING_REG_ROOT"
)

// siblingRecord is the four values of rule 1.
type siblingRecord struct {
	Exe             string
	Channel         string
	Version         string
	ManifestVersion string
}

func (r siblingRecord) complete() bool {
	return r.Exe != "" && r.Channel != "" && r.Version != "" && r.ManifestVersion != ""
}

// siblingSelfRecord is what a start of the running copy would record, or false when this build must
// not write one: a packaged build records its execution alias (the packaged path is not callable by
// other programs), and a packaged build with no alias on disk records nothing.
func siblingSelfRecord(exe string, packaged bool, aliasPath, version, manifestVersion string, fileExists func(string) bool) (siblingRecord, bool) {
	rec := siblingRecord{Version: version, ManifestVersion: manifestVersion}
	if packaged {
		if aliasPath == "" || !fileExists(aliasPath) {
			return siblingRecord{}, false
		}
		rec.Exe, rec.Channel = aliasPath, "msix"
		return rec, true
	}
	if exe == "" || !filepath.IsAbs(exe) {
		return siblingRecord{}, false
	}
	rec.Exe, rec.Channel = exe, "copy"
	if strings.Contains(strings.ToLower(exe), `\microsoft\winget\packages\`) {
		rec.Channel = "winget"
	}
	return rec, true
}

// siblingRecordToWrite decides what the first start writes. existing is what the key holds now.
// Absent, incomplete, relative or stale (Exe missing on disk): the running copy's record is written.
// Live and naming another file: left alone, even for a newer copy. Live and naming this file: only a
// changed Version or ManifestVersion is refreshed, the Channel the installer wrote is kept.
func siblingRecordToWrite(self, existing siblingRecord, haveExisting bool, fileExists func(string) bool, sameFile func(a, b string) bool) (siblingRecord, bool) {
	if !haveExisting || existing.Exe == "" || !filepath.IsAbs(existing.Exe) || !fileExists(existing.Exe) {
		return self, true
	}
	if !sameFile(existing.Exe, self.Exe) {
		return siblingRecord{}, false
	}
	if existing.Channel != "" && existing.Version == self.Version && existing.ManifestVersion == self.ManifestVersion {
		return siblingRecord{}, false
	}
	refreshed := existing
	refreshed.Version, refreshed.ManifestVersion = self.Version, self.ManifestVersion
	if refreshed.Channel == "" {
		refreshed.Channel = self.Channel
	}
	return refreshed, true
}

// siblingIsCurrent is true when the record already names the running file with its versions. The
// running file exists, and a carried one writes nothing either, so no check could change the record.
func siblingIsCurrent(r siblingRecord, exe, version, manifestVersion string) bool {
	return r.Channel != "" && r.Version == version && r.ManifestVersion == manifestVersion && strings.EqualFold(r.Exe, exe)
}

func siblingRecordKeyPath() string {
	if seam := os.Getenv(siblingRegRootEnv); seam != "" {
		return seam + `\Programs\` + siblingProductID
	}
	return siblingRecordRoot + `\` + siblingProductID
}

func readSiblingRecord() (siblingRecord, bool) {
	k, err := regread.OpenUser(siblingRecordKeyPath())
	if err != nil {
		return siblingRecord{}, false
	}
	defer k.Close()
	str := func(name string) string {
		v, err := k.String(name)
		if err != nil {
			return ""
		}
		return v
	}
	return siblingRecord{Exe: str("Exe"), Channel: str("Channel"), Version: str("Version"), ManifestVersion: str("ManifestVersion")}, true
}

func writeSiblingRecord(r siblingRecord) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, siblingRecordKeyPath(), registry.SET_VALUE|registry.CREATE_SUB_KEY)
	if err != nil {
		return err
	}
	defer k.Close()
	for _, kv := range [][2]string{{"Exe", r.Exe}, {"Channel", r.Channel}, {"Version", r.Version}, {"ManifestVersion", r.ManifestVersion}} {
		if err := k.SetStringValue(kv[0], kv[1]); err != nil {
			return err
		}
	}
	return nil
}

// siblingFileExists is true for a file that is there. An execution alias is a reparse point Go reads
// as an irregular file, so a link is followed only when it is a real symbolic link.
func siblingFileExists(p string) bool {
	st, err := os.Lstat(p)
	if err != nil {
		return false
	}
	if st.Mode()&os.ModeSymlink != 0 {
		st, err = os.Stat(p)
		return err == nil && !st.IsDir()
	}
	return !st.IsDir()
}

// siblingManifestVersion is cliVersion of the commands manifest, from the generated constant: an
// ordinary start unpacks and parses nothing. A test holds it equal to a full read.
func siblingManifestVersion() string {
	return catalogCLIVersion
}

// siblingIsCarried is true when exe has the rule 7 marker beside it: the same name with the
// extension .carried (filedo.carried beside filedo.exe). Its content is not read.
func siblingIsCarried(exe string, fileExists func(string) bool) bool {
	if exe == "" {
		return false
	}
	return fileExists(strings.TrimSuffix(exe, filepath.Ext(exe)) + ".carried")
}

// siblingLiveExe is fileExists for a record's Exe: a carried copy never counts as installed.
func siblingLiveExe(fileExists func(string) bool) func(string) bool {
	return func(p string) bool { return fileExists(p) && !siblingIsCarried(p, fileExists) }
}

func siblingSameFile(a, b string) bool {
	if same, err := sameFilePaths(a, b); err == nil {
		return same
	}
	return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
}

// siblingExecutionAlias is where the Store build's filedo.exe alias lives for this user.
func siblingExecutionAlias() string {
	local := os.Getenv("LOCALAPPDATA")
	if local == "" {
		return ""
	}
	return filepath.Join(local, "Microsoft", "WindowsApps", "filedo.exe")
}

// ensureSiblingRecord is the first-start writer. It is called once, early in main, for every start
// except the `commands` probe a finder runs (a finder only reads). It is silent and never fails a
// start: any error, and a development build (version "dev"), simply leaves the record as it is.
//
// turn says whether this start is a housekeeping turn (housekeepingTurnDue, decided once by main).
// A complete record that names another path is re-proved on the disk (liveness, carried marker,
// same file) only on a turn; the registry read happens on every start. So a second copy checks the
// disk at most once per 10 s, and a dead record is taken over at the first start after that turn.
func ensureSiblingRecord(args []string, turn bool) {
	if len(args) > 0 && strings.EqualFold(args[0], "commands") {
		return
	}
	defer func() { _ = recover() }()
	if version == "dev" || version == "" {
		return
	}
	manifestVersion := siblingManifestVersion()
	if manifestVersion == "" {
		return
	}
	exe, err := os.Executable()
	if err != nil {
		return
	}
	existing, have := readSiblingRecord()
	if have && siblingIsCurrent(existing, exe, version, manifestVersion) {
		return // every start but the first: nothing on the disk is looked at
	}
	if have && !turn && existing.complete() && filepath.IsAbs(existing.Exe) && !strings.EqualFold(existing.Exe, exe) {
		return // another copy's complete record: the disk check waits for the next housekeeping turn
	}
	packaged := fdsecHasPackageIdentity()
	if have && !packaged && existing.complete() && filepath.IsAbs(existing.Exe) &&
		siblingLiveExe(siblingFileExists)(existing.Exe) &&
		(existing.Version == version && existing.ManifestVersion == manifestVersion || !siblingSameFile(existing.Exe, exe)) {
		return // a live record of another copy is never taken over, and one of these versions needs no refresh
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	if siblingIsCarried(exe, siblingFileExists) {
		return // rule 7: a carried copy is private and writes nothing
	}
	self, ok := siblingSelfRecord(exe, packaged, siblingExecutionAlias(), version, manifestVersion, siblingFileExists)
	if !ok {
		return
	}
	if rec, write := siblingRecordToWrite(self, existing, have, siblingLiveExe(siblingFileExists), siblingSameFile); write {
		_ = writeSiblingRecord(rec)
	}
}
