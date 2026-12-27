//go:build windows

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"golang.org/x/sys/windows"

	"filedo/fsx"
)

// Two forms for scripts: `delete --empty-only` and `touch --create`.

// deleteEmptyFolders removes folders only when they are empty (FILEDO-1195).
// Windows itself decides that at the moment of the removal, so a file another
// program puts there first is never lost.
func deleteEmptyFolders(rawTargets []string, yes, permanent, allowMissing bool) error {
	if isAtomicMode() {
		return refuseAtomicIrreversible("delete --empty-only", "each folder is removed only when it is empty")
	}
	if perr := refusePlanOutUnsupported("delete --empty-only"); perr != nil {
		return perr
	}
	var dirs []string
	skippedMissing := make([]string, 0)
	seen := map[string]bool{}
	for _, raw := range rawTargets {
		if fsx.HasMask(raw) {
			return exitClassf(10, "delete --empty-only takes folders by name, not a mask: %q", raw)
		}
		dir, err := normalizeInspectTarget(raw)
		if err != nil {
			return err
		}
		dir = trimTrailingSeparators(dir)
		if allowMissing {
			if err := checkUndoProtectedPath(dir); err != nil {
				return err
			}
			if _, serr := os.Lstat(dir); errors.Is(serr, os.ErrNotExist) {
				if key := strings.ToLower(dir); !seen[key] {
					seen[key] = true
					skippedMissing = append(skippedMissing, dir)
					runItem("skippedMissing", dir, "target not found")
				}
				continue
			}
		}
		if err := metaCheckTop(dir); err != nil {
			return err
		}
		if info, serr := os.Lstat(dir); serr != nil {
			return preRunError(serr)
		} else if !info.IsDir() {
			return exitClassf(10, "delete --empty-only removes folders, and %s is a file", dir)
		}
		if key := strings.ToLower(dir); !seen[key] {
			seen[key] = true
			dirs = append(dirs, dir)
		}
	}
	if allowMissing || len(skippedMissing) > 0 {
		runNumber("skippedMissing", len(skippedMissing))
		runData("skippedMissing", skippedMissing)
	}
	if len(dirs) == 0 {
		runNumber("plannedItems", 0)
		runNumber("deletedFolders", 0)
		runNumber("keptFolders", 0)
		if isDryRun() {
			runSetData(map[string]any{"dryRun": true, "emptyFolders": []string{}, "skippedMissing": skippedMissing, "undoFeasible": !permanent, "requiresConfirmation": false})
			fmt.Printf("Dry run (delete): 0 of 0 folder(s) to remove (%d skipped missing); nothing deleted.\n", len(skippedMissing))
			return nil
		}
		runData("undoable", false)
		runData("storage", "none")
		fmt.Printf("Deleted 0 empty folder(s), kept 0, skipped %d missing\n", len(skippedMissing))
		return nil
	}
	if gerr := refuseGuardrailPreflight("delete", int64(len(dirs)), 0, activeGuardrails()); gerr != nil {
		return gerr
	}
	runNumber("plannedItems", len(dirs))
	if isDryRun() {
		empty := make([]string, 0, len(dirs))
		for _, dir := range dirs {
			if entries, err := os.ReadDir(dir); err == nil && len(entries) == 0 {
				empty = append(empty, dir)
			}
		}
		data := map[string]any{"dryRun": true, "emptyFolders": empty, "undoFeasible": !permanent, "requiresConfirmation": !yes}
		if allowMissing || len(skippedMissing) > 0 {
			data["skippedMissing"] = skippedMissing
		}
		runSetData(data)
		fmt.Printf("Dry run (delete): %d of %d folder(s) are empty and would be removed; nothing deleted.\n", len(empty), len(dirs))
		return nil
	}
	if err := confirmUndoableOp("deleting folders", fmt.Sprintf("Delete: %d folder(s), only if empty", len(dirs)), yes); err != nil {
		return err
	}

	var lines []undoJournalLine
	var kept []string
	var failed error
	for _, dir := range dirs {
		look := fsx.FolderLook(dir)
		err := fsx.Remove(dir)
		switch {
		case err == nil:
			lines = append(lines, undoJournalLine{Kind: undoJournalEntry, Seq: len(lines) + 1, Op: undoOpRemoveDir,
				Phase: undoPhaseDone, Src: dir, IsDir: true, Attrs: look})
			runItem("deleted", dir, "")
		case errors.Is(err, windows.ERROR_DIR_NOT_EMPTY):
			kept = append(kept, dir)
			runItem("kept", dir, "not empty")
		default:
			runItem("failed", dir, err.Error())
			failed = errors.Join(failed, err)
		}
	}
	runNumber("deletedFolders", len(lines))
	runNumber("keptFolders", len(kept))
	if len(lines) > 0 && !permanent {
		if jerr := recordRemovedFolders(dirs, lines); jerr != nil {
			failed = errors.Join(failed, jerr)
		}
	} else if len(lines) > 0 {
		runUndo(false, "none", 0)
	}
	fmt.Printf("Deleted %d empty folder(s), kept %d that are not empty\n", len(lines), len(kept))
	if failed != nil {
		return preRunError(failed)
	}
	if len(kept) > 0 {
		return &jsonRefusalError{code: 10, reason: reasonConflict,
			err: fmt.Errorf("delete --empty-only kept %d folder(s) that are not empty, the first is %s", len(kept), kept[0])}
	}
	return nil
}

func recordRemovedFolders(dirs []string, lines []undoJournalLine) error {
	j, err := openUndoJournal(undoRunHeader{Operation: "delete", Summary: summarizeTargetList(dirs), Undoable: true, Storage: "in-place"})
	if err != nil {
		return fmt.Errorf("cannot write undo journal: %w", err)
	}
	if err := errors.Join(j.recordEntries(lines), j.closeFinish("completed", 0, 0, 0)); err != nil {
		return fmt.Errorf("cannot write undo journal: %w", err)
	}
	runNumber("runId", j.runID)
	runData("runId", j.runID)
	runUndo(true, "in-place", j.runID)
	return nil
}

// takeMissing takes the paths that are not there out of the targets of
// `touch --create` (FILEDO-1199). Without the option it takes none.
func (o *metaOptions) takeMissing() ([]string, error) {
	if !o.create {
		return nil, nil
	}
	var there, missing []string
	seen := map[string]bool{}
	var protection wipeProtection // read once for all of them
	for _, raw := range o.targets {
		norm, err := normalizeInspectTarget(raw)
		if err != nil {
			return nil, err
		}
		if _, serr := os.Lstat(norm); fsx.HasMask(norm) || !errors.Is(serr, os.ErrNotExist) {
			there = append(there, raw)
			continue
		}
		if strings.HasSuffix(raw, `\`) || strings.HasSuffix(raw, "/") {
			return nil, exitClassf(10, "touch --create makes files, and %q names a folder", raw)
		}
		if err := protection.checkUndoProtectedPath(norm); err != nil {
			return nil, err
		}
		if key := strings.ToLower(norm); !seen[key] {
			seen[key] = true
			missing = append(missing, norm)
		}
	}
	o.targets = there
	return missing, nil
}

// createMissing makes the files, empty and with the dates asked for, and
// returns their undo lines and the first error.
func (o *metaOptions) createMissing(missing []string) (made []undoJournalLine, first error) {
	none := sha256.Sum256(nil)
	for _, p := range missing {
		err := func() error {
			f, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o666)
			if err != nil {
				return err
			}
			if err := f.Close(); err != nil {
				return err
			}
			_, times := o.metaPlanned(metaState{})
			if err := writeMetaTimes(p, times); err != nil {
				return err
			}
			st, err := os.Lstat(p)
			if err != nil {
				return err
			}
			made = append(made, undoJournalLine{Kind: undoJournalEntry, Op: undoOpCreate, Phase: undoPhaseDone, Dst: p, FileCount: 1,
				NewMtime: st.ModTime().Format(time.RFC3339Nano), NewSha256: hex.EncodeToString(none[:])})
			runItem("created", p, "")
			return nil
		}()
		if err != nil {
			runItem("failed", p, err.Error())
			if first == nil {
				first = err
			}
		}
	}
	return made, first
}
