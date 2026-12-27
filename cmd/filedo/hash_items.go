package main

import (
	"encoding/hex"
	"path/filepath"
	"sort"
	"strings"

	"filedo/fsx"
)

func hashTargetKey(target string, items []string) string {
	if items != nil {
		return itemSelectionKey(items)
	}
	return strings.ToLower(canonicalResumePath(target))
}

func hashWalkTargets(target string, o *hashOpts, exclude []string, excludes *copyExcludeTracker) ([]walkFileTarget, []unreadableEntry, *causeKeeper, bool) {
	if o.selection == nil {
		return walkRegularFilesForHash(target, exclude, excludes)
	}

	roots := make(map[string]string)
	for _, path := range o.selection {
		volume := strings.ToLower(filepath.VolumeName(path))
		root := roots[volume]
		parent := filepath.Dir(path)
		if root == "" {
			root = parent
		}
		for !canonicalWithin(parent, root) {
			up := filepath.Dir(root)
			if up == root {
				break
			}
			root = up
		}
		roots[volume] = root
	}

	var files []walkFileTarget
	var unreadable []unreadableEntry
	causes := &causeKeeper{}
	seen := make(map[string]bool)
	noteError := func(path string, err error) {
		unreadable = append(unreadable, unreadableEntry{Path: path, Reason: err.Error()})
		runItem("unreadable", path, err.Error())
		causes.keep(err)
	}
	// online is set only for a file a folder walk found; the same file also
	// named directly counts as named.
	add := func(full, rel string, online bool) {
		key := strings.ToLower(rel)
		if !seen[key] {
			seen[key] = true
			files = append(files, walkFileTarget{rel: rel, full: full, online: online})
			return
		}
		if !online {
			for i := range files {
				if strings.ToLower(files[i].rel) == key {
					files[i].online = false
				}
			}
		}
	}
	for _, path := range o.selection {
		if inspectStopped() {
			return files, unreadable, causes, true
		}
		volume := strings.ToLower(filepath.VolumeName(path))
		rel, err := filepath.Rel(roots[volume], path)
		if err != nil {
			noteError(path, err)
			continue
		}
		if len(roots) > 1 {
			// A volume namespace avoids collisions without encoding absolute
			// paths or traversal in the checksum list.
			rel = filepath.Join("volume-"+hex.EncodeToString([]byte(volume)), rel)
		}
		fi, err := inspectLstat(path)
		if err != nil {
			noteError(path, preRunError(err))
			continue
		}
		if isInspectReparseLink(path, fi) || (!fi.IsDir() && !fi.Mode().IsRegular()) {
			noteError(path, exitClassf(10, "hash requires a regular file or folder: %s", path))
			continue
		}
		if fi.IsDir() {
			if o.expect != "" {
				noteError(path, exitClassf(10, "--expect requires a regular file: %s", path))
				continue
			}
			nested, failed, walkCauses, stopped := walkRegularFilesForHash(path, exclude, nil)
			for _, child := range nested {
				add(child.full, slashRel(filepath.Join(rel, filepath.FromSlash(child.rel))), child.online)
			}
			for _, entry := range failed {
				entry.Path = slashRel(filepath.Join(rel, filepath.FromSlash(entry.Path)))
				unreadable = append(unreadable, entry)
			}
			causes.keep(walkCauses.get())
			if stopped {
				return files, unreadable, causes, true
			}
			continue
		}
		for _, other := range exclude {
			if same, _ := fsx.SameFile(path, other); same || sameCanonicalPath(path, other) {
				err = exitClassf(10, "checksum list and input file must be different: %s", path)
				break
			}
		}
		if err != nil {
			noteError(path, err)
			continue
		}
		add(path, slashRel(rel), false)
	}
	sort.Slice(files, func(i, j int) bool {
		return strings.ToLower(files[i].rel) < strings.ToLower(files[j].rel)
	})
	return files, unreadable, causes, false
}
