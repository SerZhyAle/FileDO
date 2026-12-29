package inspectrule

import (
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// MatchName reports whether an entry matches any of the lower-case, slash
// separated glob patterns; no pattern matches everything. A pattern with a slash
// is matched against the relative path, any other against the name. A path glob
// (see ExpandPattern) matches as itself or as any pattern it stands for; a caller
// that asks about many entries expands it once instead.
func MatchName(patterns []string, baseName, relSlash string) bool {
	if len(patterns) == 0 {
		return true
	}
	lowBase := strings.ToLower(baseName)
	lowRel := strings.ToLower(relSlash)
	one := func(p string) bool {
		if strings.Contains(p, "/") {
			return fits(p, lowRel)
		}
		return fits(p, lowBase)
	}
	for _, p := range patterns {
		if one(p) || slices.ContainsFunc(spelledOut(p), one) {
			return true
		}
	}
	return false
}

// Glob is path.Match for a filter. A pattern with brackets also fits the name
// that is spelled so: x[1].txt is a common Windows name, and a filter that read
// it only as a class of characters let the named file slip through.
func Glob(pattern, name string) bool {
	if ok, _ := path.Match(pattern, name); ok || !strings.Contains(pattern, "[") {
		return ok
	}
	ok, _ := path.Match(strings.ReplaceAll(pattern, "[", "[[]"), name)
	return ok
}

// fits is Glob with filepath.Match, where a star goes over a slash.
func fits(pattern, name string) bool {
	if ok, _ := filepath.Match(pattern, name); ok || !strings.Contains(pattern, "[") {
		return ok
	}
	ok, _ := filepath.Match(strings.ReplaceAll(pattern, "[", "[[]"), name)
	return ok
}

// Bounds are the size and modification time limits; every limit is inclusive.
type Bounds struct {
	HasMinSize bool
	MinSize    int64
	HasMaxSize bool
	MaxSize    int64
	HasNewer   bool
	NewerCut   time.Time
	HasOlder   bool
	OlderCut   time.Time
}

// SizeFits applies the size limits. They apply to files only: a folder carries
// no size.
func (b Bounds) SizeFits(size int64) bool {
	return (!b.HasMinSize || size >= b.MinSize) && (!b.HasMaxSize || size <= b.MaxSize)
}

// TimeFits applies the age limits.
func (b Bounds) TimeFits(modTime time.Time) bool {
	return (!b.HasNewer || !modTime.Before(b.NewerCut)) && (!b.HasOlder || !modTime.After(b.OlderCut))
}

// WantsFiles reports whether a listing of this kind ("file", "dir", "all")
// shows files.
func WantsFiles(kind string) bool { return kind != "dir" }

// WantsFolders reports whether a listing of this kind shows folders.
func WantsFolders(kind string) bool { return kind != "file" }

// ListDescends reports whether a listing enters a folder found at depth (1 is a
// child of the root); maxDepth 0 is no limit.
func ListDescends(depth, maxDepth int) bool { return maxDepth == 0 || depth < maxDepth }

// SizesShows reports whether a size summary gives a folder found at depth its
// own row; a deeper folder is only summed into its parent.
func SizesShows(depth, maxDepth int) bool { return depth <= maxDepth }
