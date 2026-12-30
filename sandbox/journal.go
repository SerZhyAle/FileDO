//go:build windows

package sandbox

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/windows"

	"filedo/statedir"
)

const (
	journalDirName  = "sandbox"
	journalLockName = ".lock"
	tempDirPrefix   = "tmp-"
)

// JournalGrant records one explicit path permission applied for a sandbox run.
type JournalGrant struct {
	Path          string `json:"path"`
	Mode          string `json:"mode,omitempty"`
	LabelModified bool   `json:"labelModified,omitempty"`
	OriginalLabel string `json:"originalLabel,omitempty"`
}

// JournalEntry stores crash-recoverable teardown state for one active sandbox
// run. It is persisted atomically under <stateDir>/sandbox/<id>.json before any
// ACL mutation occurs.
type JournalEntry struct {
	ID             string         `json:"id"`
	Tier           Tier           `json:"tier"`
	OwnerPID       int            `json:"ownerPid"`
	OwnerCreatedAt int64          `json:"ownerCreatedAt"`
	ContainerName  string         `json:"containerName,omitempty"`
	ContainerSID   string         `json:"containerSid,omitempty"`
	VMID           string         `json:"vmId,omitempty"`
	TempDir        string         `json:"tempDir,omitempty"`
	GrantedPaths   []JournalGrant `json:"grantedPaths,omitempty"`
	CreatedAt      time.Time      `json:"createdAt"`
}

// SweepOptions supplies optional callbacks used when sweeping dead-owner
// sandbox journals. A nil DeleteProfile removes FileDO's own container profiles.
type SweepOptions struct {
	DeleteProfile func(containerName string) error
	StopVM        func(vmID string) error
}

// SweepReport summarizes the outcome of a SweepStale or SweepStaleWith pass.
type SweepReport struct {
	Scanned        int      `json:"scanned"`
	Swept          int      `json:"swept"`
	SkippedLive    int      `json:"skippedLive"`
	StoppedVMs     int      `json:"stoppedVms,omitempty"`
	RevokedPaths   int      `json:"revokedPaths"`
	RemovedTemps   int      `json:"removedTemps"`
	RemovedRecords int      `json:"removedRecords"`
	Errors         []string `json:"errors,omitempty"`
}

// JournalDir returns <stateDir>/sandbox/, honoring FILEDO_STATE_DIR, creating
// it on first use.
func JournalDir() (string, error) {
	root, err := statedir.Dir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(root, journalDirName)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return filepath.Abs(dir)
}

// NewJournalID generates a unique journal identifier safe for filenames.
func NewJournalID() (string, error) {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("generate journal id: %w", err)
	}
	return fmt.Sprintf("%d-%s", os.Getpid(), hex.EncodeToString(raw[:])), nil
}

// CurrentProcessIdentity returns the current process PID and creation time
// (FILETIME 100 ns ticks since 1601) from GetProcessTimes.
func CurrentProcessIdentity() (pid int, createdAt int64, err error) {
	pid = os.Getpid()
	created, ok := processCreationTime(pid)
	if !ok {
		return 0, 0, fmt.Errorf("query creation time for pid %d", pid)
	}
	return pid, created, nil
}

// WriteJournal atomically persists entry as <stateDir>/sandbox/<id>.json under
// an exclusive lock, filling ID, owner identity, and CreatedAt when omitted.
func WriteJournal(entry JournalEntry) (string, error) {
	if entry.ID == "" {
		id, err := NewJournalID()
		if err != nil {
			return "", err
		}
		entry.ID = id
	}
	if !isSafeJournalID(entry.ID) {
		return "", fmt.Errorf("invalid journal id %q", entry.ID)
	}
	if entry.OwnerPID == 0 {
		pid, created, err := CurrentProcessIdentity()
		if err != nil {
			return "", err
		}
		entry.OwnerPID = pid
		entry.OwnerCreatedAt = created
	}
	if entry.CreatedAt.IsZero() {
		entry.CreatedAt = time.Now().UTC()
	}
	data, err := json.MarshalIndent(entry, "", "  ")
	if err != nil {
		return "", fmt.Errorf("marshal journal %s: %w", entry.ID, err)
	}

	dir, err := JournalDir()
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, entry.ID+".json")
	if err := withJournalLock(dir, func() error {
		return statedir.WriteFileAtomic(path, data, 0o600)
	}); err != nil {
		return "", err
	}
	return path, nil
}

// ReadJournal reads one journal entry by id.
func ReadJournal(id string) (JournalEntry, error) {
	if !isSafeJournalID(id) {
		return JournalEntry{}, fmt.Errorf("invalid journal id %q", id)
	}
	dir, err := JournalDir()
	if err != nil {
		return JournalEntry{}, err
	}
	var entry JournalEntry
	err = withJournalLock(dir, func() error {
		var rerr error
		entry, rerr = readJournalFile(filepath.Join(dir, id+".json"))
		return rerr
	})
	return entry, err
}

// ListJournals returns all readable journal entries sorted by ID.
func ListJournals() ([]JournalEntry, error) {
	dir, err := JournalDir()
	if err != nil {
		return nil, err
	}
	var out []JournalEntry
	err = withJournalLock(dir, func() error {
		names, err := journalFileNames(dir)
		if err != nil {
			return err
		}
		for _, name := range names {
			entry, rerr := readJournalFile(filepath.Join(dir, name))
			if rerr != nil {
				return rerr
			}
			out = append(out, entry)
		}
		return nil
	})
	return out, err
}

// RemoveJournal deletes a journal record under lock. Missing files are ignored.
func RemoveJournal(id string) error {
	if !isSafeJournalID(id) {
		return fmt.Errorf("invalid journal id %q", id)
	}
	dir, err := JournalDir()
	if err != nil {
		return err
	}
	return withJournalLock(dir, func() error {
		err := os.Remove(filepath.Join(dir, id+".json"))
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	})
}

// SweepStale revokes leftover ACEs, removes stale isolated temp dirs, and
// deletes journal records belonging to dead owner processes without touching
// live runs.
func SweepStale() (SweepReport, error) {
	return SweepStaleWith(SweepOptions{})
}

// SweepStaleWith performs SweepStale with optional profile cleanup callback.
func SweepStaleWith(opts SweepOptions) (SweepReport, error) {
	var report SweepReport
	deleteProfile := opts.DeleteProfile
	if deleteProfile == nil {
		deleteProfile = deleteAppContainerProfile
	}
	stopVM := opts.StopVM
	if stopVM == nil {
		stopVM = stopVMByDefaultClient
	}
	dir, err := JournalDir()
	if err != nil {
		return report, err
	}
	err = withJournalLock(dir, func() error {
		names, err := journalFileNames(dir)
		if err != nil {
			return err
		}
		for _, name := range names {
			report.Scanned++
			path := filepath.Join(dir, name)
			entry, rerr := readJournalFile(path)
			if rerr != nil {
				report.Errors = append(report.Errors, fmt.Sprintf("%s: %v", name, rerr))
				continue
			}
			if isOwnerAlive(entry) {
				report.SkippedLive++
				continue
			}

			releaseJournalEntryWithVM(dir, strings.TrimSuffix(name, filepath.Ext(name)), entry, deleteProfile, stopVM, &report)
		}
		return nil
	})
	if err != nil {
		return report, err
	}
	if len(report.Errors) > 0 {
		return report, errors.New(strings.Join(report.Errors, "; "))
	}
	return report, nil
}

// releaseJournalEntry undoes what one record lists: grants, labels, temp
// folder, container profile. It removes the record only when every step worked.
// The caller holds the journal lock.
func releaseJournalEntry(dir, id string, entry JournalEntry, deleteProfile func(string) error, report *SweepReport) {
	releaseJournalEntryWithVM(dir, id, entry, deleteProfile, nil, report)
}

// releaseJournalEntryWithVM undoes what one record lists: stops any VM, revokes
// grants and labels, removes temp folder and container profile. It removes the
// record only when every step worked. The caller holds the journal lock.
func releaseJournalEntryWithVM(dir, id string, entry JournalEntry, deleteProfile func(string) error, stopVM func(string) error, report *SweepReport) {
	name := id + ".json"
	path := filepath.Join(dir, name)
	hadErr := false
	vmStopFailed := false
	if entry.VMID != "" && stopVM != nil {
		if verr := stopVM(entry.VMID); verr != nil {
			report.Errors = append(report.Errors, fmt.Sprintf("%s: stop vm %s: %v", name, entry.VMID, verr))
			hadErr = true
			vmStopFailed = true
		} else {
			report.StoppedVMs++
		}
	}
	if entry.ContainerSID != "" && len(entry.GrantedPaths) > 0 {
		sid, serr := windows.StringToSid(entry.ContainerSID)
		if serr != nil {
			report.Errors = append(report.Errors, fmt.Sprintf("%s: parse SID %q: %v", name, entry.ContainerSID, serr))
			hadErr = true
		} else {
			for _, g := range entry.GrantedPaths {
				if g.Path == "" {
					continue
				}
				rerr := RevokePathAccess(g.Path, sid)
				if rerr != nil {
					if isNotFoundErr(rerr) {
						continue
					}
					report.Errors = append(report.Errors, fmt.Sprintf("%s: revoke %s: %v", name, g.Path, rerr))
					hadErr = true
					continue
				}
				report.RevokedPaths++
			}
		}
	}

	if len(entry.GrantedPaths) > 0 {
		for i := len(entry.GrantedPaths) - 1; i >= 0; i-- {
			g := entry.GrantedPaths[i]
			if !g.LabelModified || g.Path == "" {
				continue
			}
			if rerr := RestoreMandatoryLabel(g.Path, g.OriginalLabel); rerr != nil {
				if isNotFoundErr(rerr) {
					continue
				}
				report.Errors = append(report.Errors, fmt.Sprintf("%s: restore label %s: %v", name, g.Path, rerr))
				hadErr = true
				continue
			}
			report.RevokedPaths++
		}
	}

	if entry.TempDir != "" && !vmStopFailed {
		safe, reason := isSafeSandboxTempDir(dir, entry.TempDir)
		if !safe {
			report.Errors = append(report.Errors, fmt.Sprintf("%s: refuse temp dir %q: %s", name, entry.TempDir, reason))
			hadErr = true
		} else if _, serr := os.Lstat(entry.TempDir); serr == nil {
			if rerr := removeAllReleased(entry.TempDir); rerr != nil {
				report.Errors = append(report.Errors, fmt.Sprintf("%s: remove temp dir %s: %v", name, entry.TempDir, rerr))
				hadErr = true
			} else {
				report.RemovedTemps++
			}
		} else if !errors.Is(serr, fs.ErrNotExist) {
			report.Errors = append(report.Errors, fmt.Sprintf("%s: stat temp dir %s: %v", name, entry.TempDir, serr))
			hadErr = true
		}
	}

	if entry.ContainerName != "" && deleteProfile != nil {
		if perr := deleteProfile(entry.ContainerName); perr != nil {
			report.Errors = append(report.Errors, fmt.Sprintf("%s: delete profile %s: %v", name, entry.ContainerName, perr))
			hadErr = true
		}
	}

	if !hadErr {
		if rerr := os.Remove(path); rerr != nil && !errors.Is(rerr, fs.ErrNotExist) {
			report.Errors = append(report.Errors, fmt.Sprintf("%s: remove journal: %v", name, rerr))
			return
		}
		report.RemovedRecords++
		report.Swept++
	}
}

// removeAllReleased removes dir, retrying for up to two seconds: Windows can
// close the handles of a terminated process a moment after its job is empty.
func removeAllReleased(dir string) error {
	deadline := time.Now().Add(2 * time.Second)
	for {
		err := os.RemoveAll(dir)
		if err == nil || !time.Now().Before(deadline) {
			return err
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func journalFileNames(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".json") {
			continue
		}
		names = append(names, e.Name())
	}
	slices.Sort(names)
	return names, nil
}

func readJournalFile(path string) (JournalEntry, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return JournalEntry{}, err
	}
	var entry JournalEntry
	if err := json.Unmarshal(data, &entry); err != nil {
		return JournalEntry{}, err
	}
	return entry, nil
}

func withJournalLock(dir string, fn func() error) error {
	f, err := os.OpenFile(filepath.Join(dir, journalLockName), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	var ov windows.Overlapped
	if err := windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK, 0, 1, 0, &ov); err != nil {
		return fmt.Errorf("lock sandbox journal: %w", err)
	}
	defer windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, &ov)
	return fn()
}

func processCreationTime(pid int) (int64, bool) {
	if pid <= 0 {
		return 0, false
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return 0, false
	}
	defer windows.CloseHandle(h)
	const stillActive = 259
	var code uint32
	if windows.GetExitCodeProcess(h, &code) != nil || code != stillActive {
		return 0, false
	}
	var created, exited, kernel, user windows.Filetime
	if windows.GetProcessTimes(h, &created, &exited, &kernel, &user) != nil {
		return 0, false
	}
	return int64(created.HighDateTime)<<32 | int64(created.LowDateTime), true
}

func isOwnerAlive(entry JournalEntry) bool {
	if entry.OwnerPID <= 0 || entry.OwnerCreatedAt <= 0 {
		return false
	}
	created, ok := processCreationTime(entry.OwnerPID)
	return ok && created == entry.OwnerCreatedAt
}

func isSafeJournalID(id string) bool {
	if id == "" || strings.HasPrefix(id, ".") || strings.HasSuffix(id, ".") || strings.Contains(id, "..") {
		return false
	}
	for i := 0; i < len(id); i++ {
		b := id[i]
		if (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '-' || b == '_' || b == '.' {
			continue
		}
		return false
	}
	return true
}

func isSafeSandboxTempDir(journalDir, tempDir string) (bool, string) {
	if !filepath.IsAbs(tempDir) {
		return false, "path is not absolute"
	}
	cleanDir := filepath.Clean(journalDir)
	cleanTemp := filepath.Clean(tempDir)
	if !strings.EqualFold(filepath.Dir(cleanTemp), cleanDir) {
		return false, "path is outside sandbox journal directory"
	}
	base := strings.ToLower(filepath.Base(cleanTemp))
	if !strings.HasPrefix(base, tempDirPrefix) {
		return false, "directory name does not start with tmp-"
	}
	p, err := windows.UTF16PtrFromString(cleanTemp)
	if err != nil {
		return false, "invalid UTF-16 path"
	}
	attrs, err := windows.GetFileAttributes(p)
	if err != nil {
		if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
			return true, ""
		}
		return false, fmt.Sprintf("cannot inspect attributes: %v", err)
	}
	if attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return false, "path is a reparse point"
	}
	if attrs&windows.FILE_ATTRIBUTE_DIRECTORY == 0 {
		return false, "path is not a directory"
	}
	return true, ""
}

func isNotFoundErr(err error) bool {
	return errors.Is(err, fs.ErrNotExist) ||
		errors.Is(err, windows.ERROR_FILE_NOT_FOUND) ||
		errors.Is(err, windows.ERROR_PATH_NOT_FOUND)
}
