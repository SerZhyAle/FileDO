//go:build windows

package main

import (
	"errors"
	"fmt"
	"strings"
	"sync"

	"filedo/fsx"
)

// `list --hash[=<algo>]` (FILEDO-1732): every file row of the answer carries the
// checksum `filedo hash` would give. Only the rows that are shown are read, so
// --limit bounds the work too. Folder and link rows carry none.

// hashListRows fills the hash of the file rows of res; base is the listed folder
// for rows that do not name their own. A file that cannot be read loses its row
// and is named as unreadable. errRunStopped is the only error.
func hashListRows(o *listOpts, base string, res *listResult) error {
	var files []int
	var roots []string
	seen := map[string]bool{}
	for i, e := range res.shown {
		if e.IsDir || e.Link != "" {
			continue
		}
		files = append(files, i)
		root := e.Root
		if root == "" {
			root = base
		}
		if !seen[root] {
			seen[root] = true
			roots = append(roots, root)
		}
	}
	if len(files) == 0 {
		return nil
	}

	runStep("hash", fmt.Sprintf("Computing %s checksums for %d file(s)", strings.ToUpper(o.hashAlgo), len(files)))
	sums := make([]string, len(res.shown))
	sizes := make([]int64, len(res.shown))
	errs := make([]error, len(res.shown))
	bufSize := scaledBufferSize(256<<10, 1<<20, 64<<10)
	bufPool := sync.Pool{New: func() any { return make([]byte, bufSize) }}
	workers := workersForPaths(WorkloadCPURead, roots...)
	parallelForEach(workers, files, inspectStopped, func(_ int, i int) {
		e := res.shown[i]
		root := e.Root
		if root == "" {
			root = base
		}
		b := bufPool.Get().([]byte)
		sums[i], sizes[i], errs[i] = computeFileChecksum(fsx.Under(root, e.Path), o.hashAlgo, b)
		bufPool.Put(b)
	})

	for _, i := range files {
		if errs[i] == nil && sums[i] != "" {
			res.hashedFiles++
			res.hashedBytes += sizes[i]
		}
	}
	if inspectStopped() {
		return errRunStopped
	}

	kept := res.shown[:0]
	for i, e := range res.shown {
		if errors.Is(errs[i], errRunStopped) {
			return errRunStopped
		}
		if errs[i] != nil {
			path := e.Path
			if e.Root != "" {
				path = fsx.Under(e.Root, path)
			}
			res.unreadable = append(res.unreadable, rawUnreadable{path: path, err: errs[i]})
			res.unhashed++
			continue
		}
		e.Hash = sums[i]
		kept = append(kept, e)
	}
	res.shown = kept
	return nil
}

// listHashStopped answers a listing whose hashing was stopped.
func listHashStopped(res *listResult) error {
	if guardTimeBudgetExpired() && !runStopRequested() {
		runNumber("hashedFiles", res.hashedFiles)
		runNumber("hashedBytes", res.hashedBytes)
		return guardBudgetErr(fmt.Sprintf("hashed %d file(s) (%s)", res.hashedFiles, formatBytesInt64(res.hashedBytes)))
	}
	fmt.Println("Stopped before completion.")
	return nil
}
