//go:build !windows

package fileduplicates

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Fallbacks for platforms FileDO does not ship on. There is no file ID here,
// so no file is ever "identified": the hash cache is never trusted and the
// byte comparison before every delete or move carries the whole weight.

func statTimes(info fs.FileInfo) (created, accessed time.Time) {
	return info.ModTime(), info.ModTime()
}

func identify(file *DuplicateFileInfo) error {
	_, err := os.Stat(file.Path)
	return err
}

func sameObject(a, b string) bool {
	ia, err := os.Stat(a)
	if err != nil {
		return false
	}
	ib, err := os.Stat(b)
	if err != nil {
		return false
	}
	return os.SameFile(ia, ib)
}

var forceCopyMove = false

var errDestinationExists = errors.New("destination already exists")

func isDestinationExists(err error) bool { return errors.Is(err, errDestinationExists) }

func moveNoReplace(ctx context.Context, src, dst string, stop func() bool) error {
	if _, err := os.Lstat(dst); err == nil {
		return &os.LinkError{Op: "rename", Old: src, New: dst, Err: errDestinationExists}
	}
	return os.Rename(src, dst)
}

func classifyProtected(p string) (bool, string) {
	abs, err := filepath.Abs(p)
	if err == nil && filepath.Dir(abs) == abs {
		return true, "the root of a filesystem"
	}
	return false, ""
}

func systemFolderClassifier() func(p string) (bool, string) {
	return func(string) (bool, string) { return false, "" }
}

func scanExclusions(root string) []string { return nil }

type preferDirMatcher struct {
	tiers []string
}

func pathWithinClean(childPath, parentDir string) bool {
	c := filepath.Clean(childPath)
	p := filepath.Clean(parentDir)
	if abs, err := filepath.Abs(c); err == nil {
		c = abs
	}
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	if c == p {
		return true
	}
	if !strings.HasSuffix(p, string(filepath.Separator)) {
		p += string(filepath.Separator)
	}
	return strings.HasPrefix(c, p)
}

func newPreferDirMatcher(dirs []string) *preferDirMatcher {
	if len(dirs) == 0 {
		return nil
	}
	m := &preferDirMatcher{tiers: make([]string, 0, len(dirs))}
	for _, raw := range dirs {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		abs := filepath.Clean(trimmed)
		if a, err := filepath.Abs(abs); err == nil {
			abs = a
		}
		m.tiers = append(m.tiers, abs)
	}
	if len(m.tiers) == 0 {
		return nil
	}
	return m
}

func (m *preferDirMatcher) tierOf(filePath string) int {
	if m == nil || len(m.tiers) == 0 {
		return 0
	}
	for i, t := range m.tiers {
		if pathWithinClean(filePath, t) {
			return i
		}
	}
	return len(m.tiers)
}

func collapseScanRoots(roots []string) []string {
	var out []string
	for i, cur := range roots {
		covered := false
		for j, other := range roots {
			if i == j {
				continue
			}
			if cur == other {
				if j < i {
					covered = true
					break
				}
				continue
			}
			if pathWithinClean(cur, other) {
				covered = true
				break
			}
		}
		if !covered {
			out = append(out, cur)
		}
	}
	return out
}

func sameDirPath(a, b string) bool {
	ca, cb := filepath.Clean(a), filepath.Clean(b)
	if aa, err := filepath.Abs(ca); err == nil {
		ca = aa
	}
	if ab, err := filepath.Abs(cb); err == nil {
		cb = ab
	}
	return ca == cb
}

func isDirWithinAny(dir string, roots []string) bool {
	for _, r := range roots {
		if pathWithinClean(dir, r) {
			return true
		}
	}
	return false
}

func isVolumeRootDir(dir string) bool {
	clean := filepath.Clean(dir)
	return filepath.Dir(clean) == clean
}

func isReparseDir(path string, info fs.FileInfo) bool {
	return info != nil && info.Mode()&fs.ModeSymlink != 0
}
