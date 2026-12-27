//go:build windows

package main

import (
	"context"
	"errors"
	"io"
	"os"
	"slices"
	"sort"
	"strings"
	"time"

	"golang.org/x/sys/windows"

	"filedo/fsx"
	"filedo/inspectrule"
)

// `list` of one local folder (depth 1 or a small tree) answered inside a
// resident process (`filedo mcp`, `filedo engine serve`) without a child
// (FILEDO-1634, FILEDO-1698). Trees over the walk bound ask filedoserv directly
// when the index can answer cleanly (FILEDO-1699).
//
// Only a clean listing is answered here. A refusal, an error, an unreadable
// entry, an oversized index answer, another shape of the command and every
// folder or tree that could hang the server or grow its heap go to a child, so
// those answers are the command's own.

// sessionListLimit is the most entries a depth-1 folder may hold to be listed
// inside the resident process; a test lowers it. Measured (FILEDO-1634): at 1,000
// files the resident walk and a child take the same time, and above that the
// child wins, since the index answers it.
var sessionListLimit = 1000

// sessionListTreeLimit is the most entries a recursive or multi-depth tree may
// hold to be listed inside the resident process; a test lowers it. A lower cap
// than depth 1 avoids spending a walk and per-entry Lstat calls on a tree that
// passes the bound late before falling back to a child (FILEDO-1698).
var sessionListTreeLimit = 400

// sessionListIndexTimeout is how long a resident process waits for the index
// service before leaving the call to a child; a test lowers it.
var sessionListIndexTimeout = 500 * time.Millisecond

// sessionListIndexRowCap is the most rows a resident process accepts from the
// index service before leaving the call to a child; a test lowers it.
var sessionListIndexRowCap = 5000

var errSessionListTooLarge = errors.New("the folder holds too many entries for the resident process")

// sessionList answers `list <args>` as `filedo list <args> --json` does from
// workDir. answered false: a child has to answer. wasStopped: cancelled()
// turned true and there is no answer.
func sessionList(args []string, workDir string, cancelled func() bool) (ans machineAnswer, answered, wasStopped bool) {
	startedAt := time.Now()
	o, err := parseListArgs(args, inspectNow())
	// Hashing and full-tree fingerprinting are unbounded work: only a child, which can be killed, does them.
	if err != nil || o.targets != nil || o.hashAlgo != "" || o.fingerprint {
		return machineAnswer{}, false, false
	}
	root, ok := sessionListRoot(o.target, workDir)
	if !ok {
		return machineAnswer{}, false, false
	}
	if cancelled != nil && cancelled() {
		return machineAnswer{}, true, true
	}
	limit := sessionListLimit
	if o.maxDepth != 1 {
		limit = sessionListTreeLimit
	}
	remaining := limit
	read := func(dir string) ([]os.DirEntry, error) {
		if cancelled != nil && cancelled() {
			return nil, errRunStopped
		}
		// Count entries against the remaining tree budget before visit runs any
		// per-entry Lstat calls.
		entries, err := readFolderBounded(dir, remaining)
		if err != nil {
			return nil, err
		}
		remaining -= len(entries)
		return entries, nil
	}

	walk := &listWalk{cancelled: cancelled, read: read, abortOnReadErr: true}
	// The same question to every file as the command asks (gatherListQuickest).
	walk.exact.Store(indexCanList(o))
	res, err := walk.gather(o, root)
	if cancelled != nil && cancelled() {
		return machineAnswer{}, true, true
	}
	if errors.Is(err, errSessionListTooLarge) {
		return sessionListFromIndex(o, root, startedAt, cancelled)
	}
	if err != nil || len(res.unreadable) > 0 {
		return machineAnswer{}, false, false
	}
	return buildSessionListAnswer(o, root, res, startedAt), true, false
}

// sessionListFromIndex asks filedoserv directly with its own timeout context
// cancelled with the call. It never calls askServiceWithin or leaveOutWindowsOwn,
// which touch process-wide state.
func sessionListFromIndex(o *listOpts, root string, startedAt time.Time, cancelled func() bool) (ans machineAnswer, answered, wasStopped bool) {
	if !indexCanList(o) {
		return machineAnswer{}, false, false
	}
	if cancelled != nil && cancelled() {
		return machineAnswer{}, true, true
	}
	ctx, cancel := context.WithTimeout(context.Background(), sessionListIndexTimeout)
	defer cancel()
	done := make(chan struct{})
	defer close(done)
	if cancelled != nil {
		go func() {
			tick := time.NewTicker(25 * time.Millisecond)
			defer tick.Stop()
			for {
				select {
				case <-done:
					return
				case <-ctx.Done():
					return
				case <-tick.C:
					if cancelled() {
						cancel()
						return
					}
				}
			}
		}()
	}
	a, err := askIndexService(ctx, listIndexRequest(o, root))
	if cancelled != nil && cancelled() {
		return machineAnswer{}, true, true
	}
	if err != nil || a == nil || !a.OK || a.List == nil {
		return machineAnswer{}, false, false
	}
	l := a.List
	if len(l.Unreadable) > 0 || len(l.Shown) > sessionListIndexRowCap {
		return machineAnswer{}, false, false
	}
	res := &listResult{
		matchedCount:   l.MatchedCount,
		matchedBytes:   l.MatchedBytes,
		scannedFiles:   l.ScannedFiles,
		scannedFolders: l.ScannedFolders,
		skippedLinks:   l.SkippedLinks,
		index:          &indexSource{asOf: a.AsOf, filledAt: a.FilledAt},
		shown:          l.Entries(),
	}
	return buildSessionListAnswer(o, root, res, startedAt), true, false
}

func buildSessionListAnswer(o *listOpts, root string, res *listResult, startedAt time.Time) machineAnswer {
	sort.Slice(res.shown, func(i, j int) bool {
		return inspectrule.Less(res.shown[i], res.shown[j], o.sortBy, o.desc)
	})
	data := map[string]interface{}{"root": root}
	setAnsweredBy(data, res.index)
	numbers, _ := listAnswer(o, res, []unreadableEntry{}, data)
	now := time.Now()
	return newMachineAnswer("list", VerdictDone, 0, "", "", "", numbers, nil, 0, data, nil, nil, machineAnswerExtras{
		elapsedMs:  max(now.Sub(startedAt).Milliseconds(), 0),
		startedAt:  startedAt.UTC().Format(time.RFC3339Nano),
		finishedAt: now.UTC().Format(time.RFC3339Nano),
	})
}

// sessionListRoot is the folder a child started in workDir would list, when the
// resident process may list it itself.
func sessionListRoot(target, workDir string) (string, bool) {
	root, ok := sessionPath(target, workDir)
	return root, ok && plainLocalFolder(root)
}

// sessionPath is the absolute path that a child started in workDir would read
// target as; false when only a child can tell.
func sessionPath(target, workDir string) (string, bool) {
	p := fsx.Typed(target)
	if workDir != "" {
		// A bare letter is a name in workDir or a drive; only a child can tell.
		if isASCIILetter(p) {
			return "", false
		}
		if isRelativeEnginePath(p) {
			// `\x` and `C:x` are not below workDir.
			if strings.HasPrefix(p, `\`) || strings.HasPrefix(p, `/`) || strings.Contains(p, ":") {
				return "", false
			}
			p = fsx.Child(workDir, p)
		}
	}
	path, err := normalizeInspectTarget(p)
	return path, err == nil
}

// plainLocalFolder reports whether root is a folder of a fixed local drive with
// no reparse point on the way to it, itself included. A share, a mapped, subst
// or removable drive and a linked folder may hang for longer than a resident
// process can be kept waiting: it cannot kill itself for one call.
func plainLocalFolder(root string) bool {
	if len(root) < 3 || !isASCIILetter(root[:1]) || root[1] != ':' || root[2] != '\\' {
		return false
	}
	volume, err := windows.UTF16PtrFromString(root[:3])
	if err != nil {
		return false
	}
	if kind := windows.GetDriveType(volume); kind != windows.DRIVE_FIXED && kind != windows.DRIVE_RAMDISK {
		return false
	}
	device, err := windows.UTF16PtrFromString(root[:2])
	if err != nil {
		return false
	}
	var mapped [windows.MAX_PATH]uint16
	if _, err := windows.QueryDosDevice(device, &mapped[0], uint32(len(mapped))); err != nil ||
		strings.HasPrefix(windows.UTF16ToString(mapped[:]), `\??\`) {
		return false
	}
	// `C:\`, then each longer path that ends a name.
	for end := 3; end <= len(root); end++ {
		if end > 3 && end < len(root) && root[end] != '\\' {
			continue
		}
		name, err := windows.UTF16PtrFromString(fsx.LongPath(root[:end]))
		if err != nil {
			return false
		}
		attributes, err := windows.GetFileAttributes(name)
		if err != nil || attributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 ||
			attributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 {
			return false
		}
	}
	return true
}

// readFolderBounded reads the folder as os.ReadDir does, but no further than one
// entry past limit.
func readFolderBounded(root string, limit int) ([]os.DirEntry, error) {
	if limit < 0 {
		return nil, errSessionListTooLarge
	}
	f, err := os.Open(root)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	entries, err := f.ReadDir(limit + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	if len(entries) > limit {
		return nil, errSessionListTooLarge
	}
	slices.SortFunc(entries, func(a, b os.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	return entries, nil
}
