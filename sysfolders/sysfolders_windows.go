//go:build windows

// Package sysfolders resolves Windows system and user folder roots directly from
// Windows APIs and the HKLM registry, keeping authoritative OS paths strictly
// separate from environment-variable additions.
//
// Refusal checks (wipe, prune, duplicates, tempdir-set) take the union helpers
// (WindowsDirs, ProgramFilesDirs, ProfileDirs, ProfilesRoots, LocalAppDataDirs)
// so a missing or false environment variable can never remove protection while
// tests pointing variables at scratch folders keep working.
//
// Trust checks (fmsworker/pipeverify.go) take only AuthoritativeProgramFiles,
// which never reads environment variables.
package sysfolders

import (
	"os"
	"path/filepath"
	"strings"
	"sync"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const defaultWindowsDir = `C:\Windows`

var (
	osWindowsDirFn   = defaultWindowsDirFromOS
	osProgramFilesFn = defaultProgramFilesFromOS
	osProfileDirFn   = defaultProfileDirFromOS

	cacheMu          sync.Mutex
	cacheLoaded      bool
	cachedWindowsDir string
	cachedProgFiles  []string
	cachedProfileDir string
)

// resetCacheForTest clears cached authoritative discovery results so tests can
// exercise OS-call failure paths.
func resetCacheForTest() {
	cacheMu.Lock()
	defer cacheMu.Unlock()
	cacheLoaded = false
	cachedWindowsDir = ""
	cachedProgFiles = nil
	cachedProfileDir = ""
}

func loadAuthoritative() (winDir string, progFiles []string, profileDir string) {
	cacheMu.Lock()
	defer cacheMu.Unlock()
	if cacheLoaded {
		return cachedWindowsDir, cachedProgFiles, cachedProfileDir
	}
	cachedWindowsDir = cleanAbs(osWindowsDirFn())
	cachedProgFiles = Dedupe(osProgramFilesFn(cachedWindowsDir)...)
	cachedProfileDir = cleanAbs(osProfileDirFn())
	cacheLoaded = true
	return cachedWindowsDir, cachedProgFiles, cachedProfileDir
}

func cleanAbs(p string) string {
	p = strings.TrimSpace(p)
	if p == "" || !filepath.IsAbs(p) {
		return ""
	}
	return filepath.Clean(p)
}

// Dedupe trims paths, discards empty or relative entries, cleans them, and
// removes case-insensitive duplicates while preserving first-seen order.
func Dedupe(paths ...string) []string {
	var out []string
	seen := make(map[string]struct{}, len(paths))
	for _, raw := range paths {
		p := cleanAbs(raw)
		if p == "" {
			continue
		}
		key := strings.ToLower(p)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, p)
	}
	return out
}

func defaultWindowsDirFromOS() string {
	p, err := windows.GetSystemWindowsDirectory()
	if err != nil {
		return ""
	}
	return cleanAbs(p)
}

func defaultProgramFilesFromOS(winDir string) []string {
	var out []string
	k, err := registry.OpenKey(registry.LOCAL_MACHINE,
		`SOFTWARE\Microsoft\Windows\CurrentVersion`,
		registry.QUERY_VALUE|registry.WOW64_64KEY)
	if err == nil {
		defer k.Close()
		for _, name := range []string{"ProgramFilesDir", "ProgramFilesDir (x86)"} {
			val, valType, rerr := k.GetStringValue(name)
			if rerr != nil {
				continue
			}
			val = strings.TrimSpace(val)
			if val == "" {
				continue
			}
			if valType == registry.EXPAND_SZ || strings.Contains(val, "%") {
				if expanded, eerr := registry.ExpandString(val); eerr == nil {
					val = expanded
				}
				if containsFold(val, "%SystemDrive%") {
					drive := drivePrefix(winDir)
					if drive == "" {
						drive = "C:"
					}
					val = replaceAllFold(val, "%SystemDrive%", drive)
				}
			}
			if p := cleanAbs(val); p != "" {
				out = append(out, p)
			}
		}
	}
	out = Dedupe(out...)
	if len(out) > 0 {
		return out
	}
	for _, id := range []*windows.KNOWNFOLDERID{windows.FOLDERID_ProgramFiles, windows.FOLDERID_ProgramFilesX86} {
		if p, kerr := windows.KnownFolderPath(id, windows.KF_FLAG_DONT_VERIFY); kerr == nil {
			if c := cleanAbs(p); c != "" {
				out = append(out, c)
			}
		}
	}
	return Dedupe(out...)
}

func defaultProfileDirFromOS() string {
	var tok windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY, &tok); err == nil {
		defer tok.Close()
		if p, derr := tok.GetUserProfileDirectory(); derr == nil {
			if c := cleanAbs(p); c != "" {
				return c
			}
		}
	}
	if p, derr := windows.GetCurrentProcessToken().GetUserProfileDirectory(); derr == nil {
		return cleanAbs(p)
	}
	return ""
}

func drivePrefix(p string) string {
	vol := strings.TrimSpace(filepath.VolumeName(p))
	if len(vol) == 2 && vol[1] == ':' && isASCIIAlpha(vol[0]) {
		return strings.ToUpper(vol)
	}
	return ""
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}

func containsFold(s, sub string) bool {
	return strings.Contains(strings.ToLower(s), strings.ToLower(sub))
}

func replaceAllFold(s, old, repl string) string {
	if old == "" {
		return s
	}
	lowerS := strings.ToLower(s)
	lowerOld := strings.ToLower(old)
	var b strings.Builder
	for {
		i := strings.Index(lowerS, lowerOld)
		if i < 0 {
			b.WriteString(s)
			return b.String()
		}
		b.WriteString(s[:i])
		b.WriteString(repl)
		s = s[i+len(old):]
		lowerS = lowerS[i+len(old):]
	}
}

// AuthoritativeWindowsDir returns the Windows directory from the OS API, or ""
// if unavailable. It never reads environment variables.
func AuthoritativeWindowsDir() string {
	winDir, _, _ := loadAuthoritative()
	return winDir
}

// AuthoritativeProgramFiles returns a copy of Program Files directories read
// from HKLM (falling back to Windows known folders). It never reads environment
// variables, making it safe for trust decisions.
func AuthoritativeProgramFiles() []string {
	_, pf, _ := loadAuthoritative()
	if len(pf) == 0 {
		return nil
	}
	cp := make([]string, len(pf))
	copy(cp, pf)
	return cp
}

// AuthoritativeProfileDir returns the current process token's user profile
// directory, or "" if unavailable. It never reads environment variables.
func AuthoritativeProfileDir() string {
	_, _, profile := loadAuthoritative()
	return profile
}

// WindowsDir returns a single Windows directory for volume or share identity:
// authoritative OS discovery first, then SystemRoot/windir, then C:\Windows.
func WindowsDir() string {
	if w := AuthoritativeWindowsDir(); w != "" {
		return w
	}
	for _, k := range []string{"SystemRoot", "windir"} {
		if p := cleanAbs(os.Getenv(k)); p != "" {
			return p
		}
	}
	return defaultWindowsDir
}

// WindowsDirs returns the deduplicated union of Windows directories for refusal
// checks: authoritative OS discovery (or fixed C:\Windows fallback when OS
// discovery returns empty), plus SystemRoot and windir.
func WindowsDirs() []string {
	auth := AuthoritativeWindowsDir()
	if auth == "" {
		auth = defaultWindowsDir
	}
	return Dedupe(auth, os.Getenv("SystemRoot"), os.Getenv("windir"))
}

// ProgramFilesDirs returns the deduplicated union of Program Files directories
// for refusal checks: authoritative HKLM/OS paths plus ProgramFiles,
// ProgramFiles(x86), and ProgramW6432.
func ProgramFilesDirs() []string {
	auth := AuthoritativeProgramFiles()
	paths := make([]string, 0, len(auth)+3)
	paths = append(paths, auth...)
	paths = append(paths,
		os.Getenv("ProgramFiles"),
		os.Getenv("ProgramFiles(x86)"),
		os.Getenv("ProgramW6432"),
	)
	return Dedupe(paths...)
}

// ProfileDirs returns the deduplicated union of user profile directories for
// refusal checks: authoritative token profile directory plus USERPROFILE.
func ProfileDirs() []string {
	return Dedupe(AuthoritativeProfileDir(), os.Getenv("USERPROFILE"))
}

// ProfilesRoots returns the deduplicated union of user-profiles parent folders
// for refusal checks: Dir(p) for each profile dir, plus <vol>\Users from the
// authoritative Windows directory and <SystemDrive>\Users when SystemDrive is
// a valid drive letter.
func ProfilesRoots() []string {
	profiles := ProfileDirs()
	paths := make([]string, 0, len(profiles)+2)
	for _, p := range profiles {
		paths = append(paths, filepath.Dir(p))
	}
	if vol := drivePrefix(AuthoritativeWindowsDir()); vol != "" {
		paths = append(paths, vol+`\Users`)
	}
	if sd := strings.TrimSpace(os.Getenv("SystemDrive")); len(sd) == 2 && sd[1] == ':' && isASCIIAlpha(sd[0]) {
		paths = append(paths, strings.ToUpper(sd)+`\Users`)
	}
	return Dedupe(paths...)
}

// LocalAppDataDirs returns the deduplicated union of LocalAppData directories
// for refusal checks: <AuthoritativeProfileDir>\AppData\Local (when known) plus
// LOCALAPPDATA.
func LocalAppDataDirs() []string {
	var authLocal string
	if profile := AuthoritativeProfileDir(); profile != "" {
		authLocal = filepath.Join(profile, "AppData", "Local")
	}
	return Dedupe(authLocal, os.Getenv("LOCALAPPDATA"))
}
