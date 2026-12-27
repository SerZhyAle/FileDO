//go:build windows

package main

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"

	"filedo/fsx"
	"filedo/inspectrule"
)

// read-text --from-dir (FILEDO-1741): the files of one or more folders become
// the targets of an ordinary multi-part read. The answer is always data.parts.

// readTextFromDirMaxFiles bounds what one walk collects.
const readTextFromDirMaxFiles = itemsFileMaxItems

type readTextDirOpts struct {
	roots         []string
	names         []string
	excludes      *copyExcludeFilter
	excludeHidden bool
	depth         int   // 0: no limit
	maxFiles      int64 // 0: no limit
	maxFileBytes  int64 // 0: no limit
}

// readTextDirFlag takes one flag that belongs to --from-dir. handled is false
// for every other token.
func readTextDirFlag(d *readTextDirOpts, args []string, i *int, key, inlineVal string, hasEq bool) (handled bool, err error) {
	switch key {
	case "--exclude-hidden", "-exclude-hidden":
		if hasEq {
			return true, exitClassf(10, "%s does not take a value", key)
		}
		d.excludeHidden = true
		return true, nil
	case "--from-dir", "-from-dir", "--name", "-name", "--exclude-dir", "-exclude-dir", "--exclude-file", "-exclude-file",
		"--depth", "-depth", "--max-depth", "-max-depth", "--max-files", "-max-files", "--max-file-bytes", "-max-file-bytes":
	default:
		return false, nil
	}
	v, err := consumeFlagValue(args, i, key, inlineVal, hasEq)
	if err != nil {
		return true, err
	}
	if strings.TrimSpace(v) == "" {
		return true, exitClassf(10, "%s requires a value", key)
	}
	switch strings.TrimLeft(key, "-") {
	case "from-dir":
		d.roots = append(d.roots, v)
	case "name":
		pat := strings.ToLower(strings.ReplaceAll(v, `\`, `/`))
		if _, merr := filepath.Match(pat, "test"); merr != nil {
			return true, exitClassf(10, "invalid %s pattern %q: %v", key, v, merr)
		}
		d.names = append(d.names, pat)
	case "exclude-dir", "exclude-file":
		if d.excludes == nil {
			d.excludes = newCopyExcludeFilter()
		}
		if strings.HasSuffix(key, "dir") {
			return true, d.excludes.addDir(key, v)
		}
		return true, d.excludes.addFile(key, v)
	case "depth", "max-depth":
		n, perr := strconv.Atoi(strings.TrimSpace(v))
		if perr != nil || n < 0 {
			return true, exitClassf(10, "%s expects a non-negative integer, not %q", key, v)
		}
		d.depth = n
	case "max-files":
		n, perr := strconv.Atoi(strings.TrimSpace(v))
		if perr != nil || n < 1 {
			return true, exitClassf(10, "%s expects a positive integer >= 1, not %q", key, v)
		}
		d.maxFiles = int64(n)
	case "max-file-bytes":
		n, perr := parseGuardBytes(v)
		if perr != nil {
			return true, exitClassf(10, "invalid %s value: %v", key, perr)
		}
		d.maxFileBytes = n
	}
	return true, nil
}

// filtered says that a filter of the walk was given.
func (d *readTextDirOpts) filtered() bool {
	return len(d.names) > 0 || d.excludes != nil || d.excludeHidden || d.depth > 0 || d.maxFileBytes > 0
}

type readTextDirEntry struct {
	rel    string
	target readTextTarget
}

// expandReadTextDirs walks the roots, in the order given, into the targets of
// one read. Within a root the order is that of the relative paths, without
// case. A folder or file that cannot be read is a target that carries its
// error, so it is named in the answer. cut is how many files --max-files left
// out.
func expandReadTextDirs(o *readTextOpts) (targets []readTextTarget, cut int, err error) {
	d := &o.dirs
	var shared []readTextRange
	if len(o.targets) > 0 {
		shared = o.targets[0].ranges
	}
	for _, raw := range d.roots {
		found, werr := walkReadTextDir(d, raw, shared)
		if werr != nil {
			return nil, 0, werr
		}
		sort.Slice(found, func(i, j int) bool {
			a, b := strings.ToLower(found[i].rel), strings.ToLower(found[j].rel)
			if a != b {
				return a < b
			}
			return found[i].rel < found[j].rel
		})
		for _, e := range found {
			targets = append(targets, e.target)
		}
		if len(targets) > readTextFromDirMaxFiles {
			return nil, 0, exitClassf(10, "read-text: --from-dir matches more than %d files; narrow it with --name, --depth or --exclude-dir", readTextFromDirMaxFiles)
		}
	}
	if d.maxFiles > 0 && int64(len(targets)) > d.maxFiles {
		cut = len(targets) - int(d.maxFiles)
		targets = targets[:d.maxFiles]
	}
	return targets, cut, nil
}

func walkReadTextDir(d *readTextDirOpts, raw string, shared []readTextRange) ([]readTextDirEntry, error) {
	failed := func(path, rel string, err error) readTextDirEntry {
		return readTextDirEntry{rel: rel, target: readTextTarget{path: path, ranges: shared, err: err}}
	}
	root, err := normalizeInspectTarget(raw)
	if err != nil {
		return []readTextDirEntry{failed(raw, "", err)}, nil
	}
	info, err := inspectStat(root)
	if err != nil {
		return []readTextDirEntry{failed(root, "", preRunError(fmt.Errorf("read-text: %q cannot be opened: %w", root, err)))}, nil
	}
	if !info.IsDir() {
		return []readTextDirEntry{failed(root, "", exitClassf(10, "read-text: %q is not a folder; --from-dir takes folders", root))}, nil
	}

	var (
		mu    sync.Mutex
		found []readTextDirEntry
	)
	add := func(e readTextDirEntry) {
		mu.Lock()
		defer mu.Unlock()
		// One past the bound is enough for the caller to refuse the run.
		if len(found) <= readTextFromDirMaxFiles {
			found = append(found, e)
		}
	}
	workers := func() int { return workersForPaths(WorkloadMetadataWalk, root) }
	err = walkDirParallelLazy(workers, walkDirTask{dir: root, depth: 1}, inspectStopped, inspectReadDir,
		func(task walkDirTask, des []os.DirEntry, rerr error) ([]walkDirTask, error) {
			if rerr != nil {
				if !leaveOutWindowsOwn(root, task.dir) {
					add(failed(task.dir, slashRel(task.rel), preRunError(fmt.Errorf("read-text: folder %q cannot be read: %w", task.dir, rerr))))
				}
				return nil, nil
			}
			var subs []walkDirTask
			for _, de := range des {
				if inspectStopped() {
					return nil, errRunStopped
				}
				name := de.Name()
				full := fsx.Child(task.dir, name)
				itemRel := name
				if task.rel != "" {
					itemRel = filepath.Join(task.rel, name)
				}
				rel := slashRel(itemRel)
				if leaveOutPagingFile(root, full) {
					continue
				}
				fi, lerr := inspectEntryInfo(de)
				if lerr != nil {
					add(failed(full, rel, preRunError(fmt.Errorf("read-text: %q cannot be opened: %w", full, lerr))))
					continue
				}
				if d.excludeHidden && hiddenEntry(fi) {
					continue
				}
				if fi.IsDir() {
					if d.excludes.matchesDir(name, rel) || isInspectReparseLink(full, fi) || (d.depth > 0 && task.depth >= d.depth) {
						continue
					}
					subs = append(subs, walkDirTask{dir: full, rel: itemRel, depth: task.depth + 1})
					continue
				}
				if !isInspectRegularFile(full, fi) || d.excludes.matchesFile(name, rel) || !inspectrule.MatchName(d.names, name, rel) {
					continue
				}
				e := readTextDirEntry{rel: rel, target: readTextTarget{path: full, ranges: shared}}
				if d.maxFileBytes > 0 {
					e.target.err = readTextOverFileCap(full, d.maxFileBytes, fi)
				}
				add(e)
			}
			return subs, nil
		})
	return found, err
}

// readTextOverFileCap refuses a file above --max-file-bytes. The size of a
// folder entry can be stale (open file, hard link), so the file is asked.
func readTextOverFileCap(path string, limit int64, entry fs.FileInfo) error {
	info, err := inspectLstat(path)
	if err != nil {
		info = entry
	}
	if info.Size() <= limit {
		return nil
	}
	return &jsonRefusalError{
		code:        10,
		reason:      reasonFileTooLarge,
		allowOption: "--max-file-bytes <size>",
		err: fmt.Errorf("read-text refused %q: file size %s exceeds --max-file-bytes %s",
			path, formatBytesInt64(info.Size()), formatBytesInt64(limit)),
	}
}
