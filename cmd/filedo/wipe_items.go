package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type wipeSelectionItem struct {
	path string
	info os.FileInfo
	id   PathIdentity
}

func wipeSelectionTarget(path string) (wipeSelectionItem, error) {
	var item wipeSelectionItem
	path = filepath.Clean(path)
	// Drive roots can be spelled as device paths. Only the local system drive
	// redirects, and the redirected path receives the same checks as any item.
	if driveRootSpelling.MatchString(path) && isSystemVolumeRoot(path) && os.Getenv("FILEDO_DISABLE_REDIRECT") != "1" {
		path = systemDriveRedirectDir()
	}
	if reason := wipeRootBySpelling(path); reason != "" {
		return item, &jsonRefusalError{code: 12, reason: reasonProtectedTarget, err: fmt.Errorf("%s: %s", path, reason)}
	}
	info, err := os.Lstat(path)
	if err != nil {
		return item, preRunError(err)
	}
	for p := path; ; p = filepath.Dir(p) {
		if hasReparsePoint(p) {
			return item, &jsonRefusalError{code: 12, reason: reasonProtectedTarget,
				err: fmt.Errorf("%s uses a reparse point: %s", path, p)}
		}
		if filepath.Dir(p) == p {
			break
		}
	}
	id, err := pathIdentityOf(path)
	if err != nil {
		return item, preRunError(err)
	}
	if dangerous, reason := classifyWipeTarget(path); dangerous {
		return item, &jsonRefusalError{code: 12, reason: reasonProtectedTarget, err: fmt.Errorf("%s: %s", path, reason)}
	}
	if !info.IsDir() {
		if !info.Mode().IsRegular() {
			return item, exitClassf(10, "%s is not a regular file or folder", path)
		}
		if refusal, err := wipeLinkRefusal(path); err != nil {
			return item, err
		} else if refusal != nil {
			return item, refusal
		}
	}
	return wipeSelectionItem{path: path, info: info, id: id}, nil
}

func wipeSelection(listFile string, items, options []string) error {
	force := os.Getenv("FILEDO_AUTO_CONFIRM") == "1"
	for _, option := range options {
		switch strings.ToLower(option) {
		case "--yes", "-y", "--force", "--force-wipe", "/y":
			force = true
		case "nohist", "no_history":
		default:
			return exitClassf(10, "unknown option %q for wipe --items-from", option)
		}
	}

	var ready []wipeSelectionItem
	causes := &causeKeeper{}
	failed := 0
	refuse := func(path string, err error) {
		failed++
		causes.keep(err)
		runItem("failed", path, err.Error())
		fmt.Printf("Wipe item %s: %v\n", path, err)
	}
	seen := make(map[string]bool)
	parents := selectedParents(items)
	scope := activeGuardrails().scope()
	dry := isDryRun()
	var plannedFiles, plannedBytes int64
	for _, path := range items {
		if runStopRequested() {
			return errRunStopped
		}
		item, err := wipeSelectionTarget(path)
		if err != nil {
			refuse(path, err)
			continue
		}
		if parents[strings.ToLower(filepath.Clean(item.path))] {
			refuse(path, exitClassf(10, "folder contains another selected target; remove the child from the list to wipe the folder"))
			continue
		}
		key := strings.ToLower(item.id.Final)
		if seen[key] {
			continue
		}
		seen[key] = true
		if dry || scope.MaxFiles > 0 || scope.MaxBytes > 0 {
			files, bytes := int64(1), item.info.Size()
			if item.info.IsDir() {
				files, bytes, err = countGuardTree(item.path)
				if err != nil {
					refuse(path, err)
					continue
				}
			}
			plannedFiles += files
			plannedBytes += bytes
		}
		ready = append(ready, item)
	}
	if err := refuseGuardrailPreflight("wipe", plannedFiles, plannedBytes, scope); err != nil {
		return err
	}

	runNumber("targets", len(items))
	runUndo(false, "none", 0)
	if dry {
		runNumber("plannedFiles", plannedFiles)
		runNumber("plannedBytes", plannedBytes)
		runNumber("plannedFreeBytes", plannedBytes)
		runData("dryRun", true)
		runData("requiresConfirmation", len(ready) > 0 && !force)
		fmt.Printf("Dry run (wipe): %d target(s) eligible, %d refused; nothing modified.\n", len(ready), failed)
	} else if len(ready) > 0 {
		if !force && jsonOutputMode {
			return refuseInteractivePrompt("wiping this selection requires confirmation", "--yes")
		}
		fmt.Printf("WIPE: %d target(s) from %s. Files are overwritten and removed; folders are emptied and kept.\n",
			len(ready), listFile)
		fmt.Println("Overwrite-in-place on SSDs, copy-on-write and journaled volumes does not guarantee erasure.")
		for _, item := range ready {
			fmt.Printf("  %s\n", item.id.Final)
		}
		if !force {
			fmt.Print("Type WIPE to continue: ")
			line, err := readConsoleLine()
			if err != nil || strings.TrimSpace(line) != "WIPE" {
				return confirmDeclinedError("wipe cancelled by user; pass --yes to proceed without a prompt")
			}
		}
	}

	var wipedFiles, wipedBytes int64
	var wipedTargets int
	var totals wipeFolderTotals
	if !dry {
		for _, item := range ready {
			if runStopRequested() {
				break
			}
			current, err := wipeSelectionTarget(item.path)
			if err == nil && !item.id.SameObject(current.id) {
				err = exitClassf(12, "%s changed identity after wipe preflight", item.path)
			}
			if err == nil {
				runStep("wipe", item.path)
				if current.info.IsDir() {
					err = wipeFolderContents(current.path, &totals)
				} else {
					err = wipeRegularFile(current.path, current.info)
					if err == nil {
						wipedFiles++
						wipedBytes += current.info.Size()
					}
				}
			}
			if runStopRequested() {
				break
			}
			if err != nil {
				refuse(item.path, err)
				continue
			}
			wipedTargets++
		}
	}
	runNumber("wipedFiles", wipedFiles)
	runNumber("wipedBytes", wipedBytes)
	runNumber("wipedTargets", wipedTargets)
	runNumber("failedTargets", failed)
	runNumber("freedBytes", totals.freedBytes+wipedBytes)
	runNumber("totalEntries", totals.totalEntries)
	runNumber("deletedEntries", totals.deletedEntries)
	runNumber("failedEntries", totals.failedEntries)
	runNumber("remainingEntries", totals.failedEntries)
	runData("artifactsRemaining", failed > 0 || runStopRequested())
	runSummary(fmt.Sprintf("Wipe: %d target(s) completed, %d refused or failed", wipedTargets, failed))
	if runStopRequested() {
		return errRunStopped
	}
	if failed > 0 {
		return fmt.Errorf("%d target(s) refused or failed: %w", failed, causes.get())
	}
	return nil
}
