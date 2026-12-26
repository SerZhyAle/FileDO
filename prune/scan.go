package prune

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"filedo/fsx"

	"golang.org/x/sys/windows"
)

const (
	// ReasonReparseLink marks an entry skipped because it is a Windows reparse
	// point (symlink, junction, or mount point).
	ReasonReparseLink = "reparse-link"
	// ReasonProject marks a folder below the root that carries a project marker:
	// an age or size says nothing about sources.
	ReasonProject = "project"
	// ReasonNotUnit marks a root-level regular file ignored in Units mode.
	ReasonNotUnit = "not-unit"

	// DateSourceName reports that EffectiveTime was parsed from a unit folder name.
	DateSourceName = "name"
	// DateSourceMTime reports that EffectiveTime came from modification time.
	DateSourceMTime = "mtime"
)

// Item represents one file or top-level folder unit evaluated by the planner.
type Item struct {
	Path          string
	RelativePath  string // slash-normalized path relative to the scan root
	Name          string
	IsDir         bool
	SizeBytes     int64
	FileCount     int
	EffectiveTime time.Time
	ModTime       time.Time // actual file or unit-directory mtime at scan time
	NewestModTime time.Time // newest file mtime inside a folder unit; zero for a file or an empty unit
	DateSource    string    // "name" or "mtime"
	Dated         bool      // true when DateSource == "name"
	Project       string    // the project marker found in a folder unit, else empty
	KeepReason    string
	RemoveReason  string
	Reason        string
}

// SkippedEntry records an entry that was intentionally not traversed or queued.
type SkippedEntry struct {
	Path         string
	RelativePath string
	IsDir        bool
	Reason       string
	Detail       string
}

// UnreadableEntry records a path that could not be inspected during scanning.
type UnreadableEntry struct {
	Path         string
	RelativePath string
	Err          string
}

// ScanResult holds everything discovered by Scan without modifying disk state.
type ScanResult struct {
	Root         string
	Items        []Item
	Skipped      []SkippedEntry
	SkippedLinks int
	Unreadable   []UnreadableEntry
	NotUnitFiles []Item
	ScannedFiles int
	ScannedDirs  int
}

// Scan walks root in files mode or immediate top-level folder-units mode
// without following Windows reparse points, symlinks, or junctions.
func Scan(root string, policy Policy) (*ScanResult, error) {
	if strings.TrimSpace(root) == "" {
		return nil, errors.New("prune scan: empty target path")
	}
	info, err := os.Lstat(root)
	if err != nil {
		return nil, fmt.Errorf("prune scan: %w", err)
	}
	res := &ScanResult{
		Root:         root,
		Items:        []Item{},
		Skipped:      []SkippedEntry{},
		Unreadable:   []UnreadableEntry{},
		NotUnitFiles: []Item{},
	}
	if isReparsePoint(root, info) {
		res.SkippedLinks = 1
		res.Skipped = append(res.Skipped, SkippedEntry{
			Path:         root,
			RelativePath: ".",
			IsDir:        info.IsDir(),
			Reason:       ReasonReparseLink,
			Detail:       "target root is a reparse point",
		})
		return res, nil
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("prune scan: target is not a directory: %s", root)
	}
	if policy.Units {
		scanUnits(root, res)
		return res, nil
	}
	scanFiles(root, root, 1, policy.MaxDepth, res)
	return res, nil
}

func scanFiles(root, dir string, depth, maxDepth int, res *ScanResult) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		res.Unreadable = append(res.Unreadable, UnreadableEntry{
			Path:         dir,
			RelativePath: relSlash(root, dir),
			Err:          err.Error(),
		})
		return
	}
	res.ScannedDirs++
	if marker := markerAmong(entries); marker != "" && dir != root {
		res.Skipped = append(res.Skipped, SkippedEntry{
			Path:         dir,
			RelativePath: relSlash(root, dir),
			IsDir:        true,
			Reason:       ReasonProject,
			Detail:       marker,
		})
		return
	}
	for _, de := range entries {
		child := fsx.Child(dir, de.Name())
		rel := relSlash(root, child)
		info, err := os.Lstat(child)
		if err != nil {
			res.Unreadable = append(res.Unreadable, UnreadableEntry{
				Path:         child,
				RelativePath: rel,
				Err:          err.Error(),
			})
			continue
		}
		if isReparsePoint(child, info) {
			res.SkippedLinks++
			res.Skipped = append(res.Skipped, SkippedEntry{
				Path:         child,
				RelativePath: rel,
				IsDir:        info.IsDir(),
				Reason:       ReasonReparseLink,
				Detail:       "reparse point not followed",
			})
			continue
		}
		if info.IsDir() {
			if maxDepth == 0 || depth < maxDepth {
				scanFiles(root, child, depth+1, maxDepth, res)
			}
			continue
		}
		if !info.Mode().IsRegular() {
			continue
		}
		res.ScannedFiles++
		mod := info.ModTime()
		res.Items = append(res.Items, Item{
			Path:          child,
			RelativePath:  rel,
			Name:          de.Name(),
			IsDir:         false,
			SizeBytes:     info.Size(),
			FileCount:     1,
			EffectiveTime: mod,
			ModTime:       mod,
			DateSource:    DateSourceMTime,
			Dated:         false,
		})
	}
}

func scanUnits(root string, res *ScanResult) {
	entries, err := os.ReadDir(root)
	if err != nil {
		res.Unreadable = append(res.Unreadable, UnreadableEntry{
			Path:         root,
			RelativePath: ".",
			Err:          err.Error(),
		})
		return
	}
	res.ScannedDirs++
	for _, de := range entries {
		child := fsx.Child(root, de.Name())
		rel := relSlash(root, child)
		info, err := os.Lstat(child)
		if err != nil {
			res.Unreadable = append(res.Unreadable, UnreadableEntry{
				Path:         child,
				RelativePath: rel,
				Err:          err.Error(),
			})
			continue
		}
		if isReparsePoint(child, info) {
			res.SkippedLinks++
			res.Skipped = append(res.Skipped, SkippedEntry{
				Path:         child,
				RelativePath: rel,
				IsDir:        info.IsDir(),
				Reason:       ReasonReparseLink,
				Detail:       "reparse point not followed",
			})
			continue
		}
		if !info.IsDir() {
			if info.Mode().IsRegular() {
				mod := info.ModTime()
				res.NotUnitFiles = append(res.NotUnitFiles, Item{
					Path:          child,
					RelativePath:  rel,
					Name:          de.Name(),
					IsDir:         false,
					SizeBytes:     info.Size(),
					FileCount:     1,
					EffectiveTime: mod,
					ModTime:       mod,
					DateSource:    DateSourceMTime,
					KeepReason:    ReasonNotUnit,
					Reason:        ReasonNotUnit,
				})
			}
			continue
		}
		sizeBytes, fileCount, newestMTime, marker := sumUnitDir(root, child, res)
		dirMod := info.ModTime()
		effective := dirMod
		source := DateSourceMTime
		parsed, dated := ParseUnitDate(de.Name())
		if dated {
			effective = parsed
			source = DateSourceName
		} else if !newestMTime.IsZero() {
			effective = newestMTime
		}
		res.Items = append(res.Items, Item{
			Path:          child,
			RelativePath:  rel,
			Name:          de.Name(),
			IsDir:         true,
			SizeBytes:     sizeBytes,
			FileCount:     fileCount,
			EffectiveTime: effective,
			ModTime:       dirMod,
			NewestModTime: newestMTime,
			DateSource:    source,
			Dated:         dated,
			Project:       marker,
		})
	}
}

// sumUnitDir also names the first project marker it meets in dir or below it.
func sumUnitDir(root, dir string, res *ScanResult) (sizeBytes int64, fileCount int, newestMTime time.Time, marker string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		res.Unreadable = append(res.Unreadable, UnreadableEntry{
			Path:         dir,
			RelativePath: relSlash(root, dir),
			Err:          err.Error(),
		})
		return 0, 0, time.Time{}, ""
	}
	res.ScannedDirs++
	marker = markerAmong(entries)
	for _, de := range entries {
		child := fsx.Child(dir, de.Name())
		rel := relSlash(root, child)
		info, err := os.Lstat(child)
		if err != nil {
			res.Unreadable = append(res.Unreadable, UnreadableEntry{
				Path:         child,
				RelativePath: rel,
				Err:          err.Error(),
			})
			continue
		}
		if isReparsePoint(child, info) {
			res.SkippedLinks++
			res.Skipped = append(res.Skipped, SkippedEntry{
				Path:         child,
				RelativePath: rel,
				IsDir:        info.IsDir(),
				Reason:       ReasonReparseLink,
				Detail:       "reparse point not followed",
			})
			continue
		}
		if info.IsDir() {
			subSize, subFiles, subNewest, subMarker := sumUnitDir(root, child, res)
			if marker == "" && subMarker != "" {
				marker = de.Name() + "/" + subMarker
			}
			sizeBytes += subSize
			fileCount += subFiles
			if subNewest.After(newestMTime) {
				newestMTime = subNewest
			}
			continue
		}
		if !info.Mode().IsRegular() {
			continue
		}
		res.ScannedFiles++
		sizeBytes += info.Size()
		fileCount++
		if mod := info.ModTime(); mod.After(newestMTime) {
			newestMTime = mod
		}
	}
	return sizeBytes, fileCount, newestMTime, marker
}

func isReparsePoint(path string, info fs.FileInfo) bool {
	if info.Mode()&os.ModeSymlink != 0 {
		return true
	}
	if d, ok := info.Sys().(*syscall.Win32FileAttributeData); ok {
		return d.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0
	}
	name, err := windows.UTF16PtrFromString(fsx.LongPath(path))
	if err != nil {
		return true
	}
	attrs, err := windows.GetFileAttributes(name)
	if err != nil {
		return true
	}
	return attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0
}

func relSlash(root, full string) string {
	rel, err := fsx.Rel(root, full)
	if err != nil {
		return filepath.Base(full)
	}
	return filepath.ToSlash(rel)
}

var (
	// 1. YYYYMMDD_HHMMSS or YYYYMMDD-HHMMSS
	reCompactDateTime = regexp.MustCompile(`(\d{4})(\d{2})(\d{2})[_-](\d{2})(\d{2})(\d{2})`)
	// 2. YYYY-MM-DD_HH-MM-SS, YYYY-MM-DD_HHMMSS, or YYYY-MM-DDTHH-MM-SS (case-insensitive T)
	reDashDateTime = regexp.MustCompile(`(\d{4})-(\d{2})-(\d{2})(?:_(\d{2})-(\d{2})-(\d{2})|_(\d{2})(\d{2})(\d{2})|[Tt](\d{2})-(\d{2})-(\d{2}))`)
	// 3. YYYY-MM-DD
	reDashDate = regexp.MustCompile(`(\d{4})-(\d{2})-(\d{2})`)
	// 4. YYYYMMDD
	reCompactDate = regexp.MustCompile(`(\d{4})(\d{2})(\d{2})`)
	// 5. YYMMDDHHmm
	reShortStamp = regexp.MustCompile(`(\d{2})(\d{2})(\d{2})(\d{2})(\d{2})`)
)

// ParseUnitDate extracts a local timestamp from a folder unit name, checking
// YYYYMMDD_HHMMSS/YYYYMMDD-HHMMSS, YYYY-MM-DD_HH-MM-SS/YYYY-MM-DD_HHMMSS/
// YYYY-MM-DDTHH-MM-SS, YYYY-MM-DD, YYYYMMDD, and YYMMDDHHmm in order.
func ParseUnitDate(name string) (time.Time, bool) {
	if t, ok := matchDatePattern(name, reCompactDateTime, func(g []string) (int, int, int, int, int, int) {
		return atoi(g[1]), atoi(g[2]), atoi(g[3]), atoi(g[4]), atoi(g[5]), atoi(g[6])
	}); ok {
		return t, true
	}
	if t, ok := matchDatePattern(name, reDashDateTime, func(g []string) (int, int, int, int, int, int) {
		switch {
		case g[4] != "":
			return atoi(g[1]), atoi(g[2]), atoi(g[3]), atoi(g[4]), atoi(g[5]), atoi(g[6])
		case g[7] != "":
			return atoi(g[1]), atoi(g[2]), atoi(g[3]), atoi(g[7]), atoi(g[8]), atoi(g[9])
		default:
			return atoi(g[1]), atoi(g[2]), atoi(g[3]), atoi(g[10]), atoi(g[11]), atoi(g[12])
		}
	}); ok {
		return t, true
	}
	if t, ok := matchDatePattern(name, reDashDate, func(g []string) (int, int, int, int, int, int) {
		return atoi(g[1]), atoi(g[2]), atoi(g[3]), 0, 0, 0
	}); ok {
		return t, true
	}
	if t, ok := matchDatePattern(name, reCompactDate, func(g []string) (int, int, int, int, int, int) {
		return atoi(g[1]), atoi(g[2]), atoi(g[3]), 0, 0, 0
	}); ok {
		return t, true
	}
	if t, ok := matchDatePattern(name, reShortStamp, func(g []string) (int, int, int, int, int, int) {
		return 2000 + atoi(g[1]), atoi(g[2]), atoi(g[3]), atoi(g[4]), atoi(g[5]), 0
	}); ok {
		return t, true
	}
	return time.Time{}, false
}

func matchDatePattern(s string, re *regexp.Regexp, extract func([]string) (year, month, day, hour, min, sec int)) (time.Time, bool) {
	matches := re.FindAllStringSubmatchIndex(s, -1)
	for _, idx := range matches {
		start, end := idx[0], idx[1]
		if start > 0 && isASCIIDigit(s[start-1]) {
			continue
		}
		if end < len(s) && isASCIIDigit(s[end]) {
			continue
		}
		groups := make([]string, len(idx)/2)
		for i := range groups {
			gs, ge := idx[2*i], idx[2*i+1]
			if gs >= 0 && ge >= 0 {
				groups[i] = s[gs:ge]
			}
		}
		y, mo, d, h, mi, se := extract(groups)
		if t, ok := buildLocalTime(y, mo, d, h, mi, se); ok {
			return t, true
		}
	}
	return time.Time{}, false
}

func buildLocalTime(year, month, day, hour, min, sec int) (time.Time, bool) {
	if year < 1900 || year > 2999 {
		return time.Time{}, false
	}
	if month < 1 || month > 12 || day < 1 || day > 31 || hour < 0 || hour > 23 || min < 0 || min > 59 || sec < 0 || sec > 59 {
		return time.Time{}, false
	}
	// Validate the calendar date in UTC first so DST spring-forward gaps in
	// time.Local cannot falsely reject a real wall-clock timestamp.
	u := time.Date(year, time.Month(month), day, 0, 0, 0, 0, time.UTC)
	if u.Year() != year || int(u.Month()) != month || u.Day() != day {
		return time.Time{}, false
	}
	return time.Date(year, time.Month(month), day, hour, min, sec, 0, time.Local), true
}

func isASCIIDigit(b byte) bool {
	return b >= '0' && b <= '9'
}

func atoi(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}
