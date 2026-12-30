package backupset

import (
	"archive/zip"
	"compress/flate"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf16"

	"filedo/backupzip"
	"filedo/fsx"
)

// ConflictPolicy controls how Restore handles differing existing files or
// dir/file type mismatches. Byte-identical files are always skipped.
type ConflictPolicy string

const (
	// ConflictPolicyUnset refuses to overwrite any conflicting file and
	// returns ErrConflictsFound with the full Conflicts list.
	ConflictPolicyUnset ConflictPolicy = ""
	// ConflictPolicyKeep preserves existing conflicting destinations.
	ConflictPolicyKeep ConflictPolicy = "keep"
	// ConflictPolicyReplace replaces existing conflicting destinations.
	ConflictPolicyReplace ConflictPolicy = "replace"
	// ConflictPolicyNewer replaces only when the archive entry is strictly
	// newer than the disk destination beyond modTimeTolerance.
	ConflictPolicyNewer ConflictPolicy = "newer"
	// ConflictPolicyRename keeps existing destinations and writes incoming
	// entries beside them using "stem (2).ext" / "name (2)" numbering.
	ConflictPolicyRename ConflictPolicy = "rename"
	// ConflictPolicyFail refuses before writing if any conflict exists.
	ConflictPolicyFail ConflictPolicy = "fail"
)

// Inspection entry actions recorded in RestoreEntry.Action.
const (
	ActionCreate    = "create"
	ActionIdentical = "identical"
	ActionConflict  = "conflict"
)

// modTimeTolerance matches FileDO's uniform --on-conflict newer threshold.
const (
	modTimeTolerance  = 2 * time.Second
	maxRenameUnits    = 255
	maxRenameAttempts = 10000
	restoreBufferSize = 1 << 20
)

// ErrConflictsFound is returned by Restore when conflicts prevent writing
// (Policy is unset or "fail") or a destination appeared concurrently.
var ErrConflictsFound = errors.New("backupset: restore conflicts found")

// ErrUnknownItem is returned when OnlyItems names an item the archive does not have.
var ErrUnknownItem = errors.New("the archive has no such item")

// RestoreOptions tunes InspectRestore and Restore.
type RestoreOptions struct {
	Remap     RemapOptions
	Policy    ConflictPolicy
	OnlyItems []string
	// Displace, when non-nil, is called to remove/recycle an existing
	// destination after the new file has been flushed to its partial path
	// (or before replacing a conflicting file with a directory).
	Displace func(path string, isDir bool) error
	Stop     func() bool
}

// RestoreEntry describes one inspected archive entry against disk.
type RestoreEntry struct {
	ItemID      string    `json:"itemId"`
	ArchivePath string    `json:"archivePath"`
	TargetPath  string    `json:"targetPath"`
	Dir         bool      `json:"dir,omitempty"`
	Action      string    `json:"action"` // "create", "identical", or "conflict"
	Reason      string    `json:"reason,omitempty"`
	Size        int64     `json:"size,omitempty"`
	ArchiveTime time.Time `json:"archiveTime,omitempty"`
	DiskTime    time.Time `json:"diskTime,omitempty"`
}

// RestoreInspection is the classification produced by InspectRestore.
type RestoreInspection struct {
	Manifest       Manifest       `json:"manifest"`
	Targets        []ResolvedItem `json:"targets"`
	Entries        []RestoreEntry `json:"entries"`
	Conflicts      []RestoreEntry `json:"conflicts,omitempty"`
	CreateCount    int64          `json:"createCount"`
	IdenticalCount int64          `json:"identicalCount"`
	ConflictCount  int64          `json:"conflictCount"`
	CreateBytes    int64          `json:"createBytes"`
}

// RestoreAction records one file outcome from Restore.
type RestoreAction struct {
	ItemID      string `json:"itemId"`
	ArchivePath string `json:"archivePath"`
	TargetPath  string `json:"targetPath"`
	WrittenPath string `json:"writtenPath,omitempty"`
	Policy      string `json:"policy,omitempty"`
	Reason      string `json:"reason,omitempty"`
	Bytes       int64  `json:"bytes,omitempty"`
}

// RestoreResult summarizes what Restore wrote, skipped, or refused.
type RestoreResult struct {
	Manifest  Manifest        `json:"manifest"`
	Targets   []ResolvedItem  `json:"targets"`
	Created   []RestoreAction `json:"created,omitempty"`
	Replaced  []RestoreAction `json:"replaced,omitempty"`
	Renamed   []RestoreAction `json:"renamed,omitempty"`
	Identical []RestoreAction `json:"identical,omitempty"`
	Kept      []RestoreAction `json:"kept,omitempty"`
	Conflicts []RestoreEntry  `json:"conflicts,omitempty"`
	Files     int64           `json:"files"`
	Bytes     int64           `json:"bytes"`
}

type plannedRestoreEntry struct {
	entry     RestoreEntry
	itemKind  string
	subRel    string // relative path inside dir slot ("" for slot root)
	zipFile   *zip.File
	diskIsDir bool
	diskExist bool
}

type loadedArchive struct {
	zr       *zip.ReadCloser
	manifest Manifest
	targets  []ResolvedItem
	plan     []plannedRestoreEntry
}

func (a *loadedArchive) close() {
	if a != nil && a.zr != nil {
		_ = a.zr.Close()
	}
}

// Validate checks that p is a supported conflict policy.
func (p ConflictPolicy) Validate() error {
	switch p {
	case ConflictPolicyUnset, ConflictPolicyKeep, ConflictPolicyReplace, ConflictPolicyNewer, ConflictPolicyRename, ConflictPolicyFail:
		return nil
	default:
		return fmt.Errorf("invalid conflict policy %q (supported: keep, replace, newer, rename, fail)", string(p))
	}
}

// InspectRestore opens zipPath, validates its manifest and entries, resolves
// target paths (honoring OnlyItems and Remap), and classifies each selected
// entry against disk as create, identical, or conflict.
func InspectRestore(zipPath string, opts RestoreOptions) (*RestoreInspection, error) {
	if err := opts.Policy.Validate(); err != nil {
		return nil, err
	}
	la, err := loadAndInspect(zipPath, opts)
	if err != nil {
		return nil, err
	}
	defer la.close()
	return buildInspection(la), nil
}

// Restore unpacks selected items from zipPath onto their resolved destinations.
// When Policy is unset (or "fail") and conflicts exist, Restore refuses before
// writing anything and returns a populated RestoreResult alongside
// ErrConflictsFound. Byte-identical files are always skipped.
func Restore(zipPath string, opts RestoreOptions) (*RestoreResult, error) {
	if err := opts.Policy.Validate(); err != nil {
		return nil, err
	}
	la, err := loadAndInspect(zipPath, opts)
	if err != nil {
		return nil, err
	}
	defer la.close()

	insp := buildInspection(la)
	res := &RestoreResult{
		Manifest: la.manifest,
		Targets:  la.targets,
	}

	if (opts.Policy == ConflictPolicyUnset || opts.Policy == ConflictPolicyFail) && len(insp.Conflicts) > 0 {
		for _, pe := range la.plan {
			if pe.entry.Dir {
				continue
			}
			if pe.entry.Action == ActionIdentical {
				res.Identical = append(res.Identical, RestoreAction{
					ItemID:      pe.entry.ItemID,
					ArchivePath: pe.entry.ArchivePath,
					TargetPath:  pe.entry.TargetPath,
					Reason:      pe.entry.Reason,
					Bytes:       pe.entry.Size,
				})
			}
		}
		res.Conflicts = insp.Conflicts
		return res, fmt.Errorf("%w: %d conflict(s)", ErrConflictsFound, len(insp.Conflicts))
	}

	reserved := make(map[string]bool)
	// Map original lowercased dir target -> redirected path (for --on-conflict rename on dir/file mismatch).
	dirRedirects := make(map[string]string)
	// Skipped dir targets (when a conflicting dir could not be created under keep/newer).
	skippedDirs := make(map[string]bool)
	type dirTime struct {
		path string
		t    time.Time
	}
	var dirTimes []dirTime

	applyRedirect := func(p string) (target string, blockedBy string) {
		low := normalizeAbsSlash(p)
		for dirLow := range skippedDirs {
			if absMatchesSubtree(low, dirLow) {
				return p, dirLow
			}
		}
		// Longest redirected ancestor wins.
		bestLen := -1
		bestFrom := ""
		bestTo := ""
		for fromLow, to := range dirRedirects {
			if absMatchesSubtree(low, fromLow) && len(fromLow) > bestLen {
				bestLen = len(fromLow)
				bestFrom = fromLow
				bestTo = to
			}
		}
		if bestLen < 0 {
			return p, ""
		}
		if low == bestFrom {
			return bestTo, ""
		}
		rest := matchSuffixPreserveCase(p, bestFrom)
		return joinWindowsBase(bestTo, splitRelativeSegments(rest)), ""
	}

	// Sort parents before children so directory conflicts resolve before files inside them.
	sort.SliceStable(la.plan, func(i, j int) bool {
		if la.plan[i].entry.Dir != la.plan[j].entry.Dir {
			return la.plan[i].entry.Dir
		}
		return strings.Count(la.plan[i].entry.ArchivePath, "/") < strings.Count(la.plan[j].entry.ArchivePath, "/")
	})

	buf := make([]byte, restoreBufferSize)
	for _, pe := range la.plan {
		if opts.Stop != nil && opts.Stop() {
			return res, backupzip.ErrStopped
		}

		dst, blocked := applyRedirect(pe.entry.TargetPath)
		if blocked != "" {
			if !pe.entry.Dir {
				res.Kept = append(res.Kept, RestoreAction{
					ItemID:      pe.entry.ItemID,
					ArchivePath: pe.entry.ArchivePath,
					TargetPath:  pe.entry.TargetPath,
					Policy:      string(opts.Policy),
					Reason:      "parent directory conflict kept",
					Bytes:       pe.entry.Size,
				})
			}
			continue
		}

		if pe.entry.Dir {
			longDst := fsx.LongPath(fsx.Exact(dst))
			if pe.entry.Action == ActionConflict {
				switch opts.Policy {
				case ConflictPolicyKeep:
					skippedDirs[normalizeAbsSlash(dst)] = true
					continue
				case ConflictPolicyNewer:
					skippedDirs[normalizeAbsSlash(dst)] = true
					continue
				case ConflictPolicyRename:
					cand, rerr := conflictRenamePath(dst, true, reserved)
					if rerr != nil {
						return res, rerr
					}
					dirRedirects[normalizeAbsSlash(dst)] = cand
					dst = cand
					longDst = fsx.LongPath(fsx.Exact(dst))
				case ConflictPolicyReplace:
					if opts.Displace != nil {
						if derr := opts.Displace(dst, pe.diskIsDir); derr != nil {
							return res, derr
						}
					} else {
						if rerr := os.Remove(longDst); rerr != nil {
							return res, rerr
						}
					}
				}
			}
			_, statErr := os.Lstat(longDst)
			if err := os.MkdirAll(longDst, 0o755); err != nil {
				return res, err
			}
			// A folder that was already there keeps its own attributes.
			if errors.Is(statErr, os.ErrNotExist) {
				if err := fsx.AddAttrs(longDst, backupzip.EntryAttrs(pe.zipFile)); err != nil {
					return res, err
				}
			}
			if pe.zipFile != nil && !pe.zipFile.Modified.IsZero() {
				dirTimes = append(dirTimes, dirTime{path: longDst, t: pe.zipFile.Modified})
			}
			continue
		}

		// File entry.
		if pe.entry.Action == ActionIdentical {
			res.Identical = append(res.Identical, RestoreAction{
				ItemID:      pe.entry.ItemID,
				ArchivePath: pe.entry.ArchivePath,
				TargetPath:  pe.entry.TargetPath,
				Reason:      pe.entry.Reason,
				Bytes:       pe.entry.Size,
			})
			continue
		}

		var mtime time.Time
		if pe.zipFile != nil {
			mtime = pe.zipFile.Modified
		}

		if pe.entry.Action == ActionCreate {
			written, err := writeArchiveFile(dst, pe.zipFile, mtime, false, false, nil, buf, opts.Stop)
			if err != nil {
				return res, err
			}
			res.Created = append(res.Created, RestoreAction{
				ItemID:      pe.entry.ItemID,
				ArchivePath: pe.entry.ArchivePath,
				TargetPath:  pe.entry.TargetPath,
				WrittenPath: dst,
				Reason:      "created",
				Bytes:       written,
			})
			res.Files++
			res.Bytes += written
			continue
		}

		// Conflict on file entry.
		switch opts.Policy {
		case ConflictPolicyKeep:
			res.Kept = append(res.Kept, RestoreAction{
				ItemID:      pe.entry.ItemID,
				ArchivePath: pe.entry.ArchivePath,
				TargetPath:  pe.entry.TargetPath,
				Policy:      string(ConflictPolicyKeep),
				Reason:      pe.entry.Reason,
				Bytes:       pe.entry.Size,
			})

		case ConflictPolicyNewer:
			if pe.diskIsDir || !pe.diskExist {
				res.Kept = append(res.Kept, RestoreAction{
					ItemID:      pe.entry.ItemID,
					ArchivePath: pe.entry.ArchivePath,
					TargetPath:  pe.entry.TargetPath,
					Policy:      string(ConflictPolicyNewer),
					Reason:      "skipped-type-mismatch",
					Bytes:       pe.entry.Size,
				})
				continue
			}
			switch compareNewer(mtime, pe.entry.DiskTime) {
			case newerSrcOlder:
				res.Kept = append(res.Kept, RestoreAction{
					ItemID:      pe.entry.ItemID,
					ArchivePath: pe.entry.ArchivePath,
					TargetPath:  pe.entry.TargetPath,
					Policy:      string(ConflictPolicyNewer),
					Reason:      "skipped-older",
					Bytes:       pe.entry.Size,
				})
			case newerTie:
				res.Kept = append(res.Kept, RestoreAction{
					ItemID:      pe.entry.ItemID,
					ArchivePath: pe.entry.ArchivePath,
					TargetPath:  pe.entry.TargetPath,
					Policy:      string(ConflictPolicyNewer),
					Reason:      "skipped-tie",
					Bytes:       pe.entry.Size,
				})
			case newerSrcNewer:
				written, err := writeArchiveFile(dst, pe.zipFile, mtime, true, pe.diskIsDir, opts.Displace, buf, opts.Stop)
				if err != nil {
					return res, err
				}
				res.Replaced = append(res.Replaced, RestoreAction{
					ItemID:      pe.entry.ItemID,
					ArchivePath: pe.entry.ArchivePath,
					TargetPath:  pe.entry.TargetPath,
					WrittenPath: dst,
					Policy:      string(ConflictPolicyNewer),
					Reason:      "replaced-newer",
					Bytes:       written,
				})
				res.Files++
				res.Bytes += written
			}

		case ConflictPolicyReplace:
			written, err := writeArchiveFile(dst, pe.zipFile, mtime, true, pe.diskIsDir, opts.Displace, buf, opts.Stop)
			if err != nil {
				return res, err
			}
			res.Replaced = append(res.Replaced, RestoreAction{
				ItemID:      pe.entry.ItemID,
				ArchivePath: pe.entry.ArchivePath,
				TargetPath:  pe.entry.TargetPath,
				WrittenPath: dst,
				Policy:      string(ConflictPolicyReplace),
				Reason:      pe.entry.Reason,
				Bytes:       written,
			})
			res.Files++
			res.Bytes += written

		case ConflictPolicyRename:
			cand, rerr := conflictRenamePath(dst, false, reserved)
			if rerr != nil {
				return res, rerr
			}
			written, err := writeArchiveFile(cand, pe.zipFile, mtime, false, false, nil, buf, opts.Stop)
			if err != nil {
				return res, err
			}
			res.Renamed = append(res.Renamed, RestoreAction{
				ItemID:      pe.entry.ItemID,
				ArchivePath: pe.entry.ArchivePath,
				TargetPath:  pe.entry.TargetPath,
				WrittenPath: cand,
				Policy:      string(ConflictPolicyRename),
				Reason:      pe.entry.Reason,
				Bytes:       written,
			})
			res.Files++
			res.Bytes += written
		}
	}

	// Restore directory modification times deepest first so child writes do not
	// reset parent folder timestamps.
	sort.SliceStable(dirTimes, func(i, j int) bool {
		return len(dirTimes[i].path) > len(dirTimes[j].path)
	})
	for _, dt := range dirTimes {
		_ = fsx.SetFileTimes(dt.path, dt.t, dt.t)
	}

	if opts.Stop != nil && opts.Stop() {
		return res, backupzip.ErrStopped
	}
	return res, nil
}

func loadAndInspect(zipPath string, opts RestoreOptions) (*loadedArchive, error) {
	if opts.Stop != nil && opts.Stop() {
		return nil, backupzip.ErrStopped
	}
	zr, err := backupzip.OpenReader(zipPath)
	if err != nil && !errors.Is(err, zip.ErrInsecurePath) {
		return nil, err
	}
	ok := false
	defer func() {
		if !ok {
			_ = zr.Close()
		}
	}()

	entries, err := backupzip.ScreenEntries(zr.File)
	if err != nil {
		return nil, err
	}
	manifest, err := readScreenedManifest(entries)
	if err != nil {
		return nil, err
	}

	selectedItems, selectedByID, err := selectManifestItems(manifest, opts.OnlyItems)
	if err != nil {
		return nil, err
	}
	targets, err := resolveManifestItems(manifest, selectedItems, opts.Remap)
	if err != nil {
		return nil, err
	}
	targetByID := make(map[string]ResolvedItem, len(targets))
	for _, t := range targets {
		targetByID[strings.ToUpper(t.ID)] = t
	}
	allKnownIDs := make(map[string]bool, len(manifest.Items))
	for _, it := range manifest.Items {
		allKnownIDs[strings.ToUpper(it.ID)] = true
	}

	fileCountBySlot := make(map[string]int)
	seenTargetFiles := make(map[string]string)
	plan := make([]plannedRestoreEntry, 0, len(entries))

	for _, e := range entries {
		if opts.Stop != nil && opts.Stop() {
			return nil, backupzip.ErrStopped
		}
		if e.Rel == ManifestEntryName && !e.Dir {
			continue
		}
		head, tail, hasSlash := strings.Cut(e.Rel, "/")
		headKey := strings.ToUpper(head)
		if !allKnownIDs[headKey] {
			return nil, fmt.Errorf("%w: entry %q does not belong to any manifest item", ErrBadManifest, e.Rel)
		}
		if !selectedByID[headKey] {
			continue
		}
		resolved := targetByID[headKey]

		var targetPath string
		var subRel string
		if resolved.Kind == ItemKindFile {
			if !hasSlash {
				if !e.Dir {
					return nil, fmt.Errorf("%w: file item %s has unexpected root entry %q", ErrBadManifest, resolved.ID, e.Rel)
				}
				// Slot folder entry for a single-file item carries no directory to create.
				continue
			}
			if e.Dir || strings.Contains(tail, "/") {
				return nil, fmt.Errorf("%w: file item %s contains unexpected nested entry %q", ErrBadManifest, resolved.ID, e.Rel)
			}
			fileCountBySlot[headKey]++
			if fileCountBySlot[headKey] > 1 {
				return nil, fmt.Errorf("%w: file item %s contains multiple files", ErrBadManifest, resolved.ID)
			}
			targetPath = resolved.TargetPath
			subRel = tail
		} else {
			if !hasSlash {
				if !e.Dir {
					return nil, fmt.Errorf("%w: dir item %s has unexpected non-dir slot entry %q", ErrBadManifest, resolved.ID, e.Rel)
				}
				targetPath = resolved.TargetPath
				subRel = ""
			} else {
				joined := filepath.Join(resolved.TargetPath, filepath.FromSlash(tail))
				if !absMatchesSubtree(normalizeAbsSlash(joined), normalizeAbsSlash(resolved.TargetPath)) ||
					normalizeAbsSlash(joined) == normalizeAbsSlash(resolved.TargetPath) {
					return nil, fmt.Errorf("%w: entry %q resolves outside target %q", backupzip.ErrHostileEntry, e.Rel, resolved.TargetPath)
				}
				targetPath = joined
				subRel = tail
			}
		}

		if !e.Dir {
			tKey := normalizeAbsSlash(targetPath)
			if prev, exists := seenTargetFiles[tKey]; exists {
				return nil, fmt.Errorf("archive entries %q and %q collapse onto the same target %q", prev, e.Rel, targetPath)
			}
			seenTargetFiles[tKey] = e.Rel
		}

		pe, err := classifyEntry(resolved.ID, resolved.Kind, subRel, e, targetPath, opts.Stop)
		if err != nil {
			return nil, err
		}
		plan = append(plan, pe)
	}
	clearUnderDirConflicts(plan)

	ok = true
	return &loadedArchive{
		zr:       zr,
		manifest: *manifest,
		targets:  targets,
		plan:     plan,
	}, nil
}

// clearUnderDirConflicts marks every entry below a conflicting directory as one
// to create. Such an entry was compared through a link or under a file: once the
// directory is replaced or renamed nothing stands there, and an "identical"
// verdict would leave the file out of the restored folder.
func clearUnderDirConflicts(plan []plannedRestoreEntry) {
	var dirs []string
	for _, pe := range plan {
		if pe.entry.Dir && pe.entry.Action == ActionConflict {
			dirs = append(dirs, normalizeAbsSlash(pe.entry.TargetPath))
		}
	}
	if len(dirs) == 0 {
		return
	}
	for i := range plan {
		pe := &plan[i]
		target := normalizeAbsSlash(pe.entry.TargetPath)
		for _, dir := range dirs {
			if target != dir && absMatchesSubtree(target, dir) {
				pe.entry.Action = ActionCreate
				pe.entry.Reason = "missing"
				pe.entry.DiskTime = time.Time{}
				pe.diskExist, pe.diskIsDir = false, false
				break
			}
		}
	}
}

func readScreenedManifest(entries []backupzip.Screened) (*Manifest, error) {
	var file *zip.File
	for _, e := range entries {
		if e.Rel == ManifestEntryName && !e.Dir {
			file = e.File
			break
		}
	}
	if file == nil {
		return nil, ErrNoManifest
	}
	rc, err := file.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, maxManifestBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxManifestBytes {
		return nil, fmt.Errorf("%w: larger than %d bytes", ErrBadManifest, maxManifestBytes)
	}
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadManifest, err)
	}
	if err := m.Validate(); err != nil {
		return nil, err
	}
	return &m, nil
}

func selectManifestItems(manifest *Manifest, only []string) ([]ManifestItem, map[string]bool, error) {
	if len(only) == 0 {
		selected := make(map[string]bool, len(manifest.Items))
		for _, it := range manifest.Items {
			selected[strings.ToUpper(it.ID)] = true
		}
		return manifest.Items, selected, nil
	}
	byID := make(map[string]ManifestItem, len(manifest.Items))
	for _, it := range manifest.Items {
		byID[strings.ToUpper(it.ID)] = it
	}
	selected := make(map[string]bool, len(only))
	out := make([]ManifestItem, 0, len(only))
	for _, raw := range only {
		id := strings.TrimSpace(raw)
		if id == "" {
			return nil, nil, errors.New("only-items contains an empty item id")
		}
		key := strings.ToUpper(id)
		it, ok := byID[key]
		if !ok {
			ids := make([]string, 0, len(manifest.Items))
			for _, it := range manifest.Items {
				ids = append(ids, it.ID)
			}
			return nil, nil, fmt.Errorf("%w: %q; it holds %s", ErrUnknownItem, raw, strings.Join(ids, ", "))
		}
		if selected[key] {
			continue
		}
		selected[key] = true
		out = append(out, it)
	}
	return out, selected, nil
}

func classifyEntry(itemID, itemKind, subRel string, e backupzip.Screened, targetPath string, stop func() bool) (plannedRestoreEntry, error) {
	pe := plannedRestoreEntry{
		itemKind: itemKind,
		subRel:   subRel,
		zipFile:  e.File,
		entry: RestoreEntry{
			ItemID:      itemID,
			ArchivePath: e.Rel,
			TargetPath:  targetPath,
			Dir:         e.Dir,
		},
	}
	if e.File != nil {
		pe.entry.Size = int64(e.File.UncompressedSize64)
		pe.entry.ArchiveTime = e.File.Modified
	}

	longDst := fsx.LongPath(fsx.Exact(targetPath))
	fi, err := os.Lstat(longDst)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			pe.entry.Action = ActionCreate
			pe.entry.Reason = "missing"
			return pe, nil
		}
		return pe, err
	}
	pe.diskExist = true
	pe.diskIsDir = fi.IsDir()
	pe.entry.DiskTime = fsx.ModTimeOf(fi)

	if e.Dir {
		if fi.Mode()&fs.ModeSymlink != 0 || (fi.IsDir() && defaultIsLink(longDst)) {
			pe.entry.Action = ActionConflict
			pe.entry.Reason = "type mismatch: destination is a link"
			return pe, nil
		}
		if !fi.IsDir() {
			pe.entry.Action = ActionConflict
			pe.entry.Reason = "type mismatch: destination is a file"
			return pe, nil
		}
		pe.entry.Action = ActionIdentical
		pe.entry.Reason = "directory exists"
		return pe, nil
	}

	// File entry vs disk.
	if fi.Mode()&fs.ModeSymlink != 0 {
		pe.entry.Action = ActionConflict
		pe.entry.Reason = "type mismatch: destination is a link"
		return pe, nil
	}
	if fi.IsDir() {
		pe.entry.Action = ActionConflict
		pe.entry.Reason = "type mismatch: destination is a directory"
		return pe, nil
	}
	if !fi.Mode().IsRegular() {
		pe.entry.Action = ActionConflict
		pe.entry.Reason = "type mismatch: destination is not a regular file"
		return pe, nil
	}

	same, reason, err := compareFileWithZip(e.File, longDst, fi.Size(), stop)
	if err != nil {
		return pe, err
	}
	if same {
		pe.entry.Action = ActionIdentical
		pe.entry.Reason = reason
	} else {
		pe.entry.Action = ActionConflict
		pe.entry.Reason = reason
	}
	return pe, nil
}

func compareFileWithZip(f *zip.File, diskPath string, diskSize int64, stop func() bool) (identical bool, reason string, err error) {
	if diskSize < 0 || uint64(diskSize) != f.UncompressedSize64 {
		return false, fmt.Sprintf("size differs (archive %d, disk %d)", f.UncompressedSize64, diskSize), nil
	}
	zHash, err := sha256ZipEntry(f, stop)
	if err != nil {
		return false, "", err
	}
	dHash, err := sha256DiskFile(diskPath, stop)
	if err != nil {
		return false, "", err
	}
	if zHash == dHash {
		return true, "identical", nil
	}
	return false, "content differs", nil
}

func sha256ZipEntry(f *zip.File, stop func() bool) ([sha256.Size]byte, error) {
	var zero [sha256.Size]byte
	rc, err := f.Open()
	if err != nil {
		if errors.Is(err, zip.ErrAlgorithm) {
			return zero, fmt.Errorf("the entry %q uses a compression method other than deflate or store: %w", f.Name, backupzip.ErrHostileEntry)
		}
		return zero, err
	}
	defer rc.Close()
	sum, err := sha256Reader(rc, stop, f.Name, true)
	return sum, err
}

func sha256DiskFile(p string, stop func() bool) ([sha256.Size]byte, error) {
	var zero [sha256.Size]byte
	in, err := os.Open(p)
	if err != nil {
		return zero, err
	}
	defer in.Close()
	return sha256Reader(in, stop, p, false)
}

func sha256Reader(r io.Reader, stop func() bool, name string, isZip bool) ([sha256.Size]byte, error) {
	var sum [sha256.Size]byte
	h := sha256.New()
	buf := make([]byte, restoreBufferSize)
	for {
		if stop != nil && stop() {
			return sum, backupzip.ErrStopped
		}
		n, rerr := r.Read(buf)
		if n > 0 {
			_, _ = h.Write(buf[:n])
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			if isZip {
				return sum, mapZipReadError(name, rerr)
			}
			return sum, rerr
		}
	}
	copy(sum[:], h.Sum(nil))
	return sum, nil
}

func mapZipReadError(name string, err error) error {
	var corrupt flate.CorruptInputError
	if errors.Is(err, zip.ErrChecksum) || errors.Is(err, zip.ErrFormat) || errors.Is(err, io.ErrUnexpectedEOF) || errors.As(err, &corrupt) {
		return fmt.Errorf("%w: the entry %q does not match its stored checksum", backupzip.ErrChecksum, name)
	}
	return err
}

func buildInspection(la *loadedArchive) *RestoreInspection {
	insp := &RestoreInspection{
		Manifest: la.manifest,
		Targets:  la.targets,
		Entries:  make([]RestoreEntry, 0, len(la.plan)),
	}
	for _, pe := range la.plan {
		// Include all files and any conflicting directory entries.
		if pe.entry.Dir && pe.entry.Action != ActionConflict {
			continue
		}
		insp.Entries = append(insp.Entries, pe.entry)
		switch pe.entry.Action {
		case ActionCreate:
			insp.CreateCount++
			insp.CreateBytes += pe.entry.Size
		case ActionIdentical:
			insp.IdenticalCount++
		case ActionConflict:
			insp.ConflictCount++
			insp.Conflicts = append(insp.Conflicts, pe.entry)
		}
	}
	return insp
}

func writeArchiveFile(dst string, f *zip.File, mtime time.Time, replace, diskIsDir bool, displace func(path string, isDir bool) error, buf []byte, stop func() bool) (int64, error) {
	written, err := writeArchiveData(dst, f, mtime, replace, diskIsDir, displace, buf, stop)
	if err == nil {
		err = fsx.AddAttrs(fsx.Exact(dst), backupzip.EntryAttrs(f))
	}
	return written, err
}

func writeArchiveData(dst string, f *zip.File, mtime time.Time, replace, diskIsDir bool, displace func(path string, isDir bool) error, buf []byte, stop func() bool) (int64, error) {
	if stop != nil && stop() {
		return 0, backupzip.ErrStopped
	}
	parent := filepath.Dir(dst)
	if err := os.MkdirAll(fsx.LongPath(fsx.Exact(parent)), 0o755); err != nil {
		return 0, err
	}
	rc, err := f.Open()
	if err != nil {
		if errors.Is(err, zip.ErrAlgorithm) {
			return 0, fmt.Errorf("the entry %q uses a compression method other than deflate or store: %w", f.Name, backupzip.ErrHostileEntry)
		}
		return 0, err
	}
	defer rc.Close()

	longDst := fsx.LongPath(fsx.Exact(dst))
	pf, err := fsx.CreatePartial(longDst)
	if err != nil {
		return 0, err
	}
	defer pf.Abort()

	var written int64
	for {
		if stop != nil && stop() {
			return written, backupzip.ErrStopped
		}
		n, rerr := rc.Read(buf)
		if n > 0 {
			if _, werr := pf.Write(buf[:n]); werr != nil {
				return written, werr
			}
			written += int64(n)
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return written, mapZipReadError(f.Name, rerr)
		}
	}

	if !replace {
		if err := pf.Commit(mtime, false); err != nil {
			if errors.Is(err, fsx.ErrDestinationExists) {
				return written, fmt.Errorf("%w: %s appeared during restore", ErrConflictsFound, dst)
			}
			return written, err
		}
		return written, nil
	}

	if displace != nil {
		// Flush and close partial before displacing the existing file so a
		// failed write never leaves the destination missing.
		if err := pf.CommitWithVerify(mtime, false, func(_ string) error {
			return displace(dst, diskIsDir)
		}); err != nil {
			if errors.Is(err, fsx.ErrDestinationExists) {
				return written, fmt.Errorf("%w: %s still exists after displace", ErrConflictsFound, dst)
			}
			return written, err
		}
		return written, nil
	}

	if diskIsDir {
		// Without a Displace callback, remove only an empty directory.
		if err := pf.CommitWithVerify(mtime, false, func(_ string) error {
			return os.Remove(longDst)
		}); err != nil {
			return written, err
		}
		return written, nil
	}

	if err := pf.ReplaceOriginal(mtime); err != nil {
		return written, err
	}
	return written, nil
}

type newerResult int

const (
	newerSrcNewer newerResult = iota
	newerSrcOlder
	newerTie
)

func compareNewer(srcMtime, dstMtime time.Time) newerResult {
	diff := srcMtime.Sub(dstMtime)
	if diff > modTimeTolerance {
		return newerSrcNewer
	}
	if diff < -modTimeTolerance {
		return newerSrcOlder
	}
	return newerTie
}

func conflictRenamePath(dstPath string, isDir bool, reserved map[string]bool) (string, error) {
	dir, base := filepath.Split(dstPath)
	ext := ""
	if !isDir {
		ext = filepath.Ext(base)
	}
	stem := strings.TrimSuffix(base, ext)
	if stem == "" && ext != "" {
		stem = base
		ext = ""
	}
	for n := 2; n < maxRenameAttempts+2; n++ {
		suffix := fmt.Sprintf(" (%d)", n)
		s := stem
		for utf16Units(s+suffix+ext) > maxRenameUnits && len(s) > 0 {
			r := []rune(s)
			s = string(r[:len(r)-1])
		}
		if s == "" && utf16Units(suffix+ext) > maxRenameUnits {
			return "", fmt.Errorf("no free numbered name can be created beside %q within the %d-character filename limit", dstPath, maxRenameUnits)
		}
		cand := filepath.Join(dir, s+suffix+ext)
		key := strings.ToLower(filepath.Clean(cand))
		if reserved != nil && reserved[key] {
			continue
		}
		longCand := fsx.LongPath(fsx.Exact(cand))
		if _, err := os.Lstat(longCand); err == nil {
			continue
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("cannot examine destination %q for a free numbered name: %w", cand, err)
		}
		if _, err := os.Lstat(fsx.PartialName(longCand)); err == nil {
			continue
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("cannot examine destination %q for a free numbered name: %w", fsx.PartialName(cand), err)
		}
		if reserved != nil {
			reserved[key] = true
		}
		return cand, nil
	}
	return "", fmt.Errorf("no free numbered name for %q after %d attempts", dstPath, maxRenameAttempts)
}

func utf16Units(s string) int {
	return len(utf16.Encode([]rune(s)))
}

func matchSuffixPreserveCase(targetPath, baseNormSlash string) string {
	targetParts := splitWindowsComponents(targetPath)
	baseParts := splitWindowsComponents(baseNormSlash)
	if len(targetParts) <= len(baseParts) {
		return ""
	}
	return strings.Join(targetParts[len(baseParts):], `\`)
}
