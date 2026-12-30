//go:build windows

package main

import (
	"fmt"
	"sort"
	"strings"
	"sync"
)

// Files find-text leaves out for their size (FILEDO-2057). Such a file was not
// searched, so the answer is incomplete and names it with the limit. One the
// caller named directly also ends the run as a refusal: "0 matches" would read
// as "the text is not there".

// maxFindTextTooLargeShown bounds the walked files listed in one answer; named
// files are all listed, and numbers.skippedTooLarge counts every one.
const maxFindTextTooLargeShown = 20

type findTextTooLargeFile struct {
	Path      string `json:"path"`
	SizeBytes int64  `json:"sizeBytes"`
	named     bool
}

// findTextTooLarge collects them. It is safe for the parallel readers.
type findTextTooLarge struct {
	limit int64
	named map[string]bool // files given as targets; fixed before the search starts

	mu    sync.Mutex
	files []findTextTooLargeFile
}

func (t *findTextTooLarge) add(path string, size int64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.files = append(t.files, findTextTooLargeFile{Path: path, SizeBytes: size, named: t.named[path]})
}

// shown is the list of the answer, sorted by path, each file once.
func (t *findTextTooLarge) shown() []findTextTooLargeFile {
	t.mu.Lock()
	defer t.mu.Unlock()
	sort.Slice(t.files, func(i, j int) bool { return findTextPathLess(t.files[i].Path, t.files[j].Path) })
	var out []findTextTooLargeFile
	walked := 0
	for i, f := range t.files {
		if i > 0 && t.files[i-1].Path == f.Path {
			continue // named and walked, or named twice
		}
		if !f.named {
			if walked == maxFindTextTooLargeShown {
				continue
			}
			walked++
		}
		out = append(out, f)
	}
	return out
}

// refusal is the error of a run that left out a file the caller named, or nil.
func (t *findTextTooLarge) refusal(shown []findTextTooLargeFile) error {
	var parts []string
	for _, f := range shown {
		if f.named {
			parts = append(parts, fmt.Sprintf("%q (%s)", f.Path, formatBytesInt64(f.SizeBytes)))
		}
	}
	if len(parts) == 0 {
		return nil
	}
	return &jsonRefusalError{
		code:        10,
		reason:      reasonFileTooLarge,
		allowOption: "--max-file-bytes <size>",
		err: fmt.Errorf("find-text: %d named file(s) not searched, over --max-file-bytes %s: %s",
			len(parts), formatBytesInt64(t.limit), strings.Join(parts, ", ")),
	}
}
