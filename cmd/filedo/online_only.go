//go:build windows

package main

// Online-only files in the read walks of find-text, text-info and hash
// (FILEDO-1706). Reading one makes its cloud provider download it. By default
// they are read, as in every earlier build, and counted; --skip-online-only
// leaves them unopened, lists them and ends the run incomplete. A file named
// directly is always read.

import (
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"syscall"
)

const (
	skipOnlineOnlyFlag = "--skip-online-only"
	onlineOnlyReason   = "online-only"
)

// The attributes of a file whose data is not on this disk: a Cloud Files
// placeholder (OneDrive "online-only") carries RECALL_ON_DATA_ACCESS or
// RECALL_ON_OPEN, an HSM-migrated file carries OFFLINE. Reading one makes the
// provider download it - onto the disk being checked - and a slow download is
// not a slow sector (AUD-08-F1).
const (
	fileAttributeOffline            = 0x00001000
	fileAttributeRecallOnOpen       = 0x00040000
	fileAttributeRecallOnDataAccess = 0x00400000
	fileAttributeOnlineOnlyMask     = fileAttributeOffline | fileAttributeRecallOnOpen | fileAttributeRecallOnDataAccess
)

// isOnlineOnly reports whether a file's data lives elsewhere. It reads the
// attributes the directory listing (Lstat) already returned and never opens
// the file, so asking cannot start a download.
func isOnlineOnly(fi os.FileInfo) bool {
	if fi == nil {
		return false
	}
	if a, ok := fi.Sys().(*syscall.Win32FileAttributeData); ok && a != nil {
		return a.FileAttributes&fileAttributeOnlineOnlyMask != 0
	}
	return false
}

// onlineOnlyTally counts one run's online-only files. It is safe for the
// parallel walks.
type onlineOnlyTally struct {
	mu      sync.Mutex
	read    int64
	skipped []string
}

func (t *onlineOnlyTally) addRead() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.read++
}

func (t *onlineOnlyTally) addSkipped(path string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.skipped = append(t.skipped, path)
}

// report records the numbers and the skipped items in the run's answer, prints
// them, and returns how many files were not read, with their entries. A run
// that met no online-only file answers exactly as before.
func (t *onlineOnlyTally) report() (skipped int, entries []unreadableEntry) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.read > 0 {
		runNumber("onlineOnlyRead", t.read)
		fmt.Printf("Online-only files read (and so downloaded): %d. %s leaves them unopened.\n", t.read, skipOnlineOnlyFlag)
	}
	if len(t.skipped) == 0 {
		return 0, nil
	}
	sort.Slice(t.skipped, func(i, j int) bool {
		li, lj := strings.ToLower(t.skipped[i]), strings.ToLower(t.skipped[j])
		if li != lj {
			return li < lj
		}
		return t.skipped[i] < t.skipped[j]
	})
	runNumber("onlineOnlyFiles", int64(len(t.skipped)))
	fmt.Printf("\nINCOMPLETE: %d online-only file(s) were not read:\n", len(t.skipped))
	for _, p := range t.skipped {
		runItemWithReasonCode("skipped", p, onlineOnlyReason, onlineOnlyReason)
		fmt.Printf("  %s: %s\n", p, onlineOnlyReason)
		entries = append(entries, unreadableEntry{Path: p, Reason: onlineOnlyReason, ReasonCode: onlineOnlyReason})
	}
	return len(t.skipped), entries
}
