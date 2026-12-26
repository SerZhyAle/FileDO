package prune

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"filedo/fsx"
	"filedo/statedir"

	"golang.org/x/sys/windows"
)

// Kinds of a refused prune target.
const (
	KindRootSpelling = "root"
	KindReparsePoint = "reparse-point"
	KindVolumeRoot   = "volume-root"
	KindSystemFolder = "system-folder"
	KindProjectRoot  = "project-root"
	KindUnverifiable = "unverifiable"
)

// ProtectedTargetError is the refusal of CheckSafeTarget. No flag of a caller
// may bypass it.
type ProtectedTargetError struct {
	Path   string
	Kind   string
	Reason string
}

func (e *ProtectedTargetError) Error() string {
	return "prune refused: " + e.Reason + " (" + e.Path + ")"
}

// projectMarkers name a project root when one of them lies directly in a folder;
// any *.sln file does too.
var projectMarkers = []string{
	".git", ".hg", ".svn", "go.mod", "Cargo.toml", "package.json",
	"pyproject.toml", ".sza-canon.json", ".sza-profile.json",
}

type protectedFolder struct {
	path  string
	label string
	// inside: everything below the folder is refused too.
	inside bool
}

// CheckSafeTarget refuses a folder that pruning must never work on: a root, a
// link, a system or profile folder or one that holds such a folder, FileDO's
// own data, and a project root. A refusal is a *ProtectedTargetError. A target
// that cannot be checked is refused. A target that does not exist passes the
// rules that need no disk object; the scan reports it.
func CheckSafeTarget(targetPath string) error {
	refuse := func(kind, reason string) error {
		return &ProtectedTargetError{Path: targetPath, Kind: kind, Reason: reason}
	}
	if reason := rootBySpelling(targetPath); reason != "" {
		return refuse(KindRootSpelling, reason)
	}
	abs, err := fsx.Abs(targetPath)
	if err != nil {
		return refuse(KindUnverifiable, "the path cannot be resolved: "+err.Error())
	}
	// Abs drops what Windows drops from a name, so look again.
	if reason := rootBySpelling(abs); reason != "" {
		return refuse(KindRootSpelling, reason)
	}

	info, err := os.Lstat(abs)
	exists := err == nil
	if err != nil && !isMissing(err) {
		return refuse(KindUnverifiable, "the target cannot be inspected: "+err.Error())
	}
	if exists && isReparsePoint(abs, info) {
		return refuse(KindReparsePoint, "the target is a junction, symbolic link or mount point")
	}

	target, found, err := fsx.ResolveIdentity(abs)
	if err != nil {
		return refuse(KindUnverifiable, "the target cannot be identified: "+err.Error())
	}
	if exists && target.IsVolumeRoot() {
		return refuse(KindVolumeRoot, "the target is the root of a volume")
	}
	if reason := protectedReason(target, found, exists); reason != "" {
		return refuse(KindSystemFolder, reason)
	}

	if !exists || !info.IsDir() {
		return nil
	}
	marker, err := projectMarker(abs)
	if err != nil {
		return refuse(KindUnverifiable, "the target cannot be checked for a project: "+err.Error())
	}
	if marker != "" {
		return refuse(KindProjectRoot, "the target is a project root (it holds "+marker+
			"); choose a folder inside it, such as temp, logs, dist or .cache")
	}
	return nil
}

func isMissing(err error) bool {
	return errors.Is(err, os.ErrNotExist) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND)
}

// rootBySpelling recognises an empty path, a device path and a root from the
// spelling alone.
func rootBySpelling(p string) string {
	s := strings.ReplaceAll(strings.TrimSpace(p), "/", `\`)
	if s == "" {
		return "the path is empty"
	}
	// "" is left for `.` and `..`: the resolved path is judged next.
	s = strings.TrimRight(s, " .")
	if strings.HasPrefix(s, `\\.\`) {
		return "the target is a raw device path"
	}
	if strings.HasPrefix(s, `\\?\`) {
		rest := s[4:]
		switch {
		case fsx.HasPrefixFold(rest, `UNC\`):
			s = `\\` + rest[4:]
		case fsx.HasPrefixFold(rest, `Volume{`):
			if len(pathParts(rest)) <= 1 {
				return "the target is the root of a volume"
			}
			return ""
		case len(rest) >= 2 && rest[1] == ':':
			s = rest
		default:
			return "the target is a raw device path"
		}
	}
	if strings.HasPrefix(s, `\\`) {
		if len(pathParts(s)) <= 2 {
			return "the target is the root of a network share"
		}
		return ""
	}
	if len(s) >= 2 && s[1] == ':' {
		// `D:` and `D:\x\..` both come down to the drive itself.
		if len(s) == 2 || filepath.Clean(s[2:]) == `\` {
			return "the target is the root of a drive"
		}
		return ""
	}
	if s == `\` {
		return "the target is the root of a drive"
	}
	return ""
}

func pathParts(p string) []string {
	var out []string
	for _, part := range strings.Split(p, `\`) {
		if part != "" && part != "." {
			out = append(out, part)
		}
	}
	return out
}

// protectedFolders lists what pruning must not touch. The environment and the
// known folders are both asked: either alone can be moved or be missing.
func protectedFolders() []protectedFolder {
	var out []protectedFolder
	add := func(p, label string, inside bool) {
		// A relative value would protect whatever lies in the current folder.
		if filepath.IsAbs(p) {
			out = append(out, protectedFolder{path: p, label: label, inside: inside})
		}
	}
	known := func(id *windows.KNOWNFOLDERID, label string, inside bool) {
		if p, err := windows.KnownFolderPath(id, windows.KF_FLAG_DONT_VERIFY); err == nil {
			add(p, label, inside)
		}
	}

	add(os.Getenv("SystemRoot"), "the Windows folder", true)
	add(os.Getenv("windir"), "the Windows folder", true)
	known(windows.FOLDERID_Windows, "the Windows folder", true)
	for _, name := range []string{"ProgramFiles", "ProgramFiles(x86)", "ProgramW6432"} {
		add(os.Getenv(name), "Program Files", true)
	}
	known(windows.FOLDERID_ProgramFiles, "Program Files", true)
	known(windows.FOLDERID_ProgramFilesX86, "Program Files (x86)", true)

	add(os.Getenv("ProgramData"), "the ProgramData folder", false)
	known(windows.FOLDERID_ProgramData, "the ProgramData folder", false)

	profile := os.Getenv("USERPROFILE")
	add(profile, "the user profile", false)
	known(windows.FOLDERID_Profile, "the user profile", false)
	if profile != "" {
		add(filepath.Dir(profile), "the profiles folder", false)
		for _, name := range []string{"Desktop", "Documents", "Pictures", "Videos", "Music"} {
			add(filepath.Join(profile, name), "the "+name+" folder", false)
		}
	}
	known(windows.FOLDERID_UserProfiles, "the profiles folder", false)
	if drive := os.Getenv("SystemDrive"); drive != "" {
		add(drive+`\Users`, "the profiles folder", false)
	}
	known(windows.FOLDERID_Desktop, "the Desktop folder", false)
	known(windows.FOLDERID_Documents, "the Documents folder", false)
	known(windows.FOLDERID_Pictures, "the Pictures folder", false)
	known(windows.FOLDERID_Videos, "the Videos folder", false)
	known(windows.FOLDERID_Music, "the Music folder", false)

	add(os.Getenv("TEMP"), "the TEMP folder", false)
	add(os.Getenv("TMP"), "the TMP folder", false)
	add(os.TempDir(), "the system TEMP folder", false)
	if root := os.Getenv("SystemRoot"); root != "" {
		add(filepath.Join(root, "Temp"), "the Windows TEMP folder", false)
	}

	if local := os.Getenv("LOCALAPPDATA"); local != "" {
		add(filepath.Join(local, "FileDO"), "FileDO's own data folder", true)
	}
	if state, err := statedir.Dir(); err == nil {
		// FILEDO_STATE_DIR may be relative.
		if abs, err := filepath.Abs(state); err == nil {
			add(abs, "FileDO's state folder", true)
		}
	}
	return out
}

// protectedReason compares the target with every protected folder, by canonical
// path and by file ID, so a second spelling of a folder does not pass.
func protectedReason(target fsx.Identity, found, exists bool) string {
	seen := map[string]bool{}
	for _, pf := range protectedFolders() {
		key := strings.ToLower(pf.path) + "|" + pf.label
		if seen[key] {
			continue
		}
		seen[key] = true

		folder, folderFound, err := fsx.ResolveIdentity(pf.path)
		if err != nil {
			// The spelling still counts when the folder cannot be opened.
			folder, folderFound = fsx.Identity{Final: filepath.Clean(pf.path)}, false
		}
		if fsx.CanonicalWithin(folder.Final, target.Final) {
			if fsx.CanonicalWithin(target.Final, folder.Final) {
				return "the target is " + pf.label
			}
			return "the target holds " + pf.label
		}
		if pf.inside && fsx.WithinResolved(target, found, folder, folderFound) {
			return "the target is inside " + pf.label
		}
		if !exists {
			continue
		}
		for cur, first := filepath.Clean(pf.path), true; ; first = false {
			if id, err := fsx.IdentityOf(cur); err == nil && id.SameObject(target) {
				if first {
					return "the target is " + pf.label
				}
				return "the target holds " + pf.label
			}
			parent := filepath.Dir(cur)
			if parent == cur {
				break
			}
			cur = parent
		}
	}
	return ""
}

// projectMarker names the project marker that lies directly in dir, or "".
func projectMarker(dir string) (string, error) {
	for _, name := range projectMarkers {
		_, err := os.Lstat(fsx.Child(dir, name))
		if err == nil {
			return name, nil
		}
		if !isMissing(err) {
			return "", err
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	return markerAmong(entries), nil
}

// markerAmong names the project marker among the entries of a folder, or "".
func markerAmong(entries []os.DirEntry) string {
	for _, e := range entries {
		name := e.Name()
		if strings.EqualFold(filepath.Ext(name), ".sln") ||
			slices.ContainsFunc(projectMarkers, func(m string) bool { return strings.EqualFold(m, name) }) {
			return name
		}
	}
	return ""
}
