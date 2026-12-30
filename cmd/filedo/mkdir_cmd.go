//go:build windows

package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"filedo/fileduplicates"
	"filedo/fsx"
)

// `filedo mkdir <path>..` creates one or several folders along with any missing
// parent folders, exits 0 when a folder is already there, refuses files and
// protected targets before changing disk, and integrates with chain, apply,
// undo, --dry-run, --plan-out, --atomic, --receipt, and --json (FILEDO-0363).

type mkdirOptions struct {
	targets   []string
	permanent bool
}

type mkdirPlan struct {
	targets  []string
	toCreate []string
	existing []string
}

func parseMkdirArgs(args []string) (mkdirOptions, error) {
	var opts mkdirOptions
	endOpts := false
	for _, arg := range args {
		if !endOpts && arg == "--" {
			endOpts = true
			continue
		}
		if !endOpts {
			low := strings.ToLower(arg)
			switch low {
			case "--permanent", "--no-undo":
				opts.permanent = true
				continue
			case "nohist", "no_history":
				continue
			}
			if strings.HasPrefix(arg, "-") {
				return opts, exitClassf(10, "unknown option %q for mkdir (supported: --dry-run, --plan-out, --atomic, --permanent, --no-undo, --json)", arg)
			}
		}
		opts.targets = append(opts.targets, arg)
	}
	if len(opts.targets) == 0 {
		return opts, exitClassf(10, "mkdir requires at least one folder path: filedo mkdir <path>.. [--json]")
	}
	return opts, nil
}

// normalizeMkdirTarget resolves a folder path without mapping a bare single
// ASCII letter ("a") to a drive root ("A:\"), while refusing empty paths,
// wildcards, raw device objects, and drive/share/volume roots.
func normalizeMkdirTarget(raw string) (string, error) {
	return normalizeMkdirPath(raw, false)
}

// normalizeMkdirFolder is normalizeMkdirTarget for mkdir itself, where a root
// that is there is a folder with nothing to create (FILEDO-1976).
func normalizeMkdirFolder(raw string) (string, error) {
	return normalizeMkdirPath(raw, true)
}

// mkdirRootIsThere reports whether a root can be opened as a folder. A bare
// `X:` names the folder current on that drive, so it does not count; the mkdir
// verb has spelled it `X:\` before it gets here.
func mkdirRootIsThere(p string) bool {
	if isBareDrive(p) || isRawDevicePath(p) {
		return false
	}
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}

func normalizeMkdirPath(raw string, existingRoot bool) (string, error) {
	p := fsx.Typed(raw)
	if p == "" {
		return "", exitClassf(10, "mkdir: folder path is empty")
	}
	if strings.ContainsRune(p, 0) {
		return "", exitClassf(10, "mkdir: folder path %q contains a NUL character", raw)
	}
	if isRawDevicePath(p) {
		return "", exitClassf(10, "%s names a raw device or a device object; mkdir works on folder paths", raw)
	}
	if r := wipeRootBySpelling(p); r != "" && !(existingRoot && mkdirRootIsThere(p)) {
		return "", &jsonRefusalError{
			code:   12,
			reason: reasonProtectedTarget,
			err:    fmt.Errorf("refusing protected target %q: %s", raw, r),
		}
	}

	wildCheck := p
	if strings.HasPrefix(wildCheck, `\\?\`) {
		wildCheck = wildCheck[4:]
	}
	if strings.ContainsAny(wildCheck, "*?") {
		return "", exitClassf(10, "mkdir: folder path %q cannot contain wildcard characters (* or ?)", raw)
	}

	if strings.HasPrefix(p, "//") {
		p = `\\` + strings.ReplaceAll(strings.TrimPrefix(p, "//"), "/", `\`)
	}
	var abs string
	if strings.HasPrefix(p, `\\?\`) || strings.HasPrefix(p, `\\`) {
		abs = filepath.Clean(p)
	} else {
		var err error
		abs, err = fsx.Abs(p)
		if err != nil {
			return "", fmt.Errorf("cannot resolve path %q: %w", raw, err)
		}
		abs = filepath.Clean(abs)
	}
	if isRawDevicePath(abs) {
		return "", exitClassf(10, "%s names a raw device or a device object; mkdir works on folder paths", raw)
	}
	abs = trimTrailingSeparators(abs)
	if r := wipeRootBySpelling(abs); r != "" && !(existingRoot && mkdirRootIsThere(abs)) {
		return "", &jsonRefusalError{
			code:   12,
			reason: reasonProtectedTarget,
			err:    fmt.Errorf("refusing protected target %q: %s", raw, r),
		}
	}
	return abs, nil
}

// mkdirAlreadyThere reports whether abs is a real folder, reached through no
// reparse point. Nothing is created or changed for it, so a protected folder or
// a root is no reason to refuse (FILEDO-1976).
func mkdirAlreadyThere(abs string) bool {
	info, err := os.Lstat(abs)
	if err != nil || !info.IsDir() || isInspectReparseLink(abs, info) {
		return false
	}
	for anc := filepath.Dir(abs); filepath.Dir(anc) != anc; anc = filepath.Dir(anc) {
		if ai, err := os.Lstat(anc); err == nil && isInspectReparseLink(anc, ai) {
			return false
		}
	}
	return true
}

// validateMkdirTarget enforces FileDO's path-safety rules on abs and its
// existing ancestors and returns the ordered list of missing directories
// (top-down) that must be created to reach abs.
func validateMkdirTarget(protection *wipeProtection, raw, abs string) ([]string, error) {
	if mkdirAlreadyThere(abs) {
		return nil, nil
	}
	if err := protection.checkCreationProtectedPath(abs); err != nil {
		return nil, err
	}

	var missingRev []string
	cur := abs
	var existingDir string
	for {
		info, err := os.Lstat(cur)
		if err == nil {
			if isInspectReparseLink(cur, info) {
				if cur == abs {
					return nil, &jsonRefusalError{
						code:   12,
						reason: reasonProtectedTarget,
						err:    fmt.Errorf("refusing reparse point %q (junction/symlink/mount point)", abs),
					}
				}
				return nil, &jsonRefusalError{
					code:   12,
					reason: reasonProtectedTarget,
					err:    fmt.Errorf("refusing path %q: traverses reparse point %q (junction/symlink/mount point)", abs, cur),
				}
			}
			if !info.IsDir() {
				if cur == abs {
					return nil, &jsonRefusalError{
						code:   10,
						reason: reasonConflict,
						err:    fmt.Errorf("cannot create folder %q: a file already exists at that path", raw),
					}
				}
				return nil, &jsonRefusalError{
					code:   10,
					reason: reasonConflict,
					err:    fmt.Errorf("cannot create folder %q: %q is an existing file", raw, cur),
				}
			}
			existingDir = cur
			break
		}
		if !errors.Is(err, os.ErrNotExist) {
			return nil, preRunError(fmt.Errorf("cannot access %q: %w", cur, err))
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return nil, preRunError(fmt.Errorf("cannot create folder %q: drive or root %q is not accessible: %w", raw, cur, err))
		}
		missingRev = append(missingRev, cur)
		cur = parent
	}

	// Refuse any reparse point higher up in the existing ancestor chain.
	for anc := filepath.Dir(existingDir); anc != existingDir; {
		parent := filepath.Dir(anc)
		if parent == anc {
			// Volume / share root reached.
			break
		}
		if info, err := os.Lstat(anc); err == nil && isInspectReparseLink(anc, info) {
			return nil, &jsonRefusalError{
				code:   12,
				reason: reasonProtectedTarget,
				err:    fmt.Errorf("refusing path %q: traverses reparse point %q (junction/symlink/mount point)", abs, anc),
			}
		}
		anc = parent
	}

	// When creating below an existing directory, refuse locations inside
	// recursively protected system/product trees (Windows, Program Files,
	// FileDO's own data folder). Subdirectories under %TEMP% remain allowed
	// because %TEMP% itself is protected with inside=false.
	if len(missingRev) > 0 {
		if dir, found, err := fsx.ResolveIdentity(existingDir); err == nil {
			protection.load()
			for _, pp := range protection.paths {
				if !pp.inside || pp.resolveErr != nil {
					continue
				}
				if fsx.WithinResolved(dir, found, pp.resolved, pp.found) {
					return nil, &jsonRefusalError{
						code:   12,
						reason: reasonProtectedTarget,
						err:    fmt.Errorf("refusing protected target %q: target is inside %s (%s)", abs, pp.label, pp.path),
					}
				}
			}
		}
	}

	// Reverse missingRev to top-down order.
	for i, j := 0, len(missingRev)-1; i < j; i, j = i+1, j-1 {
		missingRev[i], missingRev[j] = missingRev[j], missingRev[i]
	}
	return missingRev, nil
}

// planMkdirTargets validates every requested target up front before modifying
// disk, deduplicates cleaned paths, and builds the ordered creation plan.
func planMkdirTargets(rawTargets []string) (mkdirPlan, error) {
	var plan mkdirPlan
	seenTargets := make(map[string]bool, len(rawTargets))
	seenCreate := make(map[string]bool)
	var protection wipeProtection

	for _, raw := range rawTargets {
		abs, err := normalizeMkdirFolder(raw)
		if err != nil {
			return mkdirPlan{}, err
		}
		missing, err := validateMkdirTarget(&protection, raw, abs)
		if err != nil {
			return mkdirPlan{}, err
		}
		key := strings.ToLower(filepath.Clean(abs))
		if seenTargets[key] {
			continue
		}
		seenTargets[key] = true
		plan.targets = append(plan.targets, abs)

		if len(missing) == 0 {
			plan.existing = append(plan.existing, abs)
			continue
		}
		for _, d := range missing {
			dk := strings.ToLower(filepath.Clean(d))
			if !seenCreate[dk] {
				seenCreate[dk] = true
				plan.toCreate = append(plan.toCreate, d)
			}
		}
	}
	return plan, nil
}

func formatMkdirPathList(paths []string) string {
	const maxInline = 10
	if len(paths) <= maxInline {
		return strings.Join(paths, ", ")
	}
	return fmt.Sprintf("%s (+%d more)", strings.Join(paths[:maxInline], ", "), len(paths)-maxInline)
}

func formatMkdirSummary(created, existing []string, runID int64, permanent bool) string {
	var parts []string
	if len(created) > 0 {
		parts = append(parts, fmt.Sprintf("Created %d folder(s): %s", len(created), formatMkdirPathList(created)))
	}
	if len(existing) > 0 {
		if len(parts) == 0 {
			parts = append(parts, fmt.Sprintf("Already there (%d folder(s)): %s", len(existing), formatMkdirPathList(existing)))
		} else {
			parts = append(parts, fmt.Sprintf("already there (%d folder(s)): %s", len(existing), formatMkdirPathList(existing)))
		}
	}
	if len(parts) == 0 {
		return "No folders created"
	}
	line := strings.Join(parts, "; ")
	if len(created) > 0 {
		if runID > 0 {
			line += fmt.Sprintf(" (run %d, undo with: filedo undo %d)", runID, runID)
		} else if permanent {
			line += " (no undo)"
		}
	}
	return line
}

func createMkdirLevel(dir string) (created bool, err error) {
	merr := withLockRetry(inspectContext(), dir, func() error {
		return os.Mkdir(dir, 0o755)
	})
	if merr == nil {
		return true, nil
	}
	if errors.Is(merr, fs.ErrExist) {
		info, serr := os.Lstat(dir)
		if serr == nil {
			if isInspectReparseLink(dir, info) {
				return false, &jsonRefusalError{
					code:   12,
					reason: reasonProtectedTarget,
					err:    fmt.Errorf("refusing reparse point %q (junction/symlink/mount point)", dir),
				}
			}
			if info.IsDir() {
				return false, nil
			}
			return false, &jsonRefusalError{
				code:   10,
				reason: reasonConflict,
				err:    fmt.Errorf("cannot create folder %q: a file already exists at that path", dir),
			}
		}
	}
	return false, merr
}

func rollbackCreatedDirs(created []string) atomicRollbackReport {
	var unreverted []atomicUnrevertedItem
	reverted := 0
	for i := len(created) - 1; i >= 0; i-- {
		d := created[i]
		info, serr := os.Lstat(d)
		if errors.Is(serr, os.ErrNotExist) {
			reverted++
			continue
		}
		if serr != nil {
			unreverted = append(unreverted, atomicUnrevertedItem{Path: d, Status: "failed", Reason: serr.Error()})
			runItem("rollback-failed", d, serr.Error())
			continue
		}
		if !info.IsDir() || isInspectReparseLink(d, info) {
			reason := "path is no longer a regular folder"
			unreverted = append(unreverted, atomicUnrevertedItem{Path: d, Status: "conflict", Reason: reason})
			runItem("rollback-failed", d, reason)
			continue
		}
		if !dirIsEmpty(d) {
			reason := "folder is no longer empty"
			unreverted = append(unreverted, atomicUnrevertedItem{Path: d, Status: "conflict", Reason: reason})
			runItem("rollback-failed", d, reason)
			continue
		}
		if rerr := removeWithLockRetry(nil, d); rerr != nil {
			unreverted = append(unreverted, atomicUnrevertedItem{Path: d, Status: "failed", Reason: rerr.Error()})
			runItem("rollback-failed", d, rerr.Error())
		} else {
			reverted++
		}
	}
	return atomicRollbackReport{
		Enabled:         true,
		RolledBack:      len(created) > 0,
		RollbackClean:   len(unreverted) == 0,
		RevertedItems:   reverted,
		UnrevertedCount: len(unreverted),
		Unreverted:      unreverted,
	}
}

func recordMkdirUndoJournal(summary string, created []string, status string) (int64, error) {
	j, err := openAfterFactUndoJournal(undoRunHeader{
		Operation: "mkdir",
		Summary:   summary,
		Undoable:  true,
		Storage:   "in-place",
	})
	if err != nil {
		return 0, err
	}
	lines := make([]undoJournalLine, len(created))
	for i, d := range created {
		lines[i] = undoJournalLine{
			Kind:  undoJournalEntry,
			Seq:   i + 1,
			Op:    undoOpCreateDir,
			Phase: undoPhaseDone,
			Dst:   d,
			IsDir: true,
		}
	}
	if err := j.recordEntries(lines); err != nil {
		_ = j.closeFinish("failed", 0, 0, 0)
		return 0, err
	}
	if err := j.closeFinish(status, 0, 0, 0); err != nil {
		return j.runID, err
	}
	return j.runID, nil
}

func handleMkdirCommand(args []string, hl *HistoryLogger) error {
	opts, err := parseMkdirArgs(args)
	if err != nil {
		usageFailure("mkdir", append([]string{"mkdir"}, args...), "%v", err)
		return err
	}

	targetSummary := summarizeTargetList(opts.targets)
	hl.SetCommand("mkdir", targetSummary, "mkdir")
	beginRun(runActs, "mkdir", targetSummary, append([]string{"mkdir"}, args...))
	if err := validatePlanOutForNonCD("mkdir"); err != nil {
		return err
	}
	restoreModes, rmErr := applyPendingRunModes("mkdir")
	if rmErr != nil {
		return rmErr
	}
	defer restoreModes()

	if opts.permanent {
		if aerr := refuseAtomicWithPermanent("mkdir"); aerr != nil {
			return aerr
		}
	}

	plan, err := planMkdirTargets(opts.targets)
	if err != nil {
		if isAtomicMode() && !isDryRun() {
			recordAtomicPreflightFailure(targetSummary, err)
		}
		return err
	}

	if isDryRun() {
		storage := "in-place"
		undoFeasible := true
		if opts.permanent {
			storage = "none"
			undoFeasible = false
		}
		plannedList := plan.toCreate
		if plannedList == nil {
			plannedList = []string{}
		}
		existingList := plan.existing
		if existingList == nil {
			existingList = []string{}
		}
		runNumber("targets", int64(len(plan.targets)))
		runNumber("plannedFolders", int64(len(plannedList)))
		runNumber("existingFolders", int64(len(existingList)))
		runNumber("createdFolders", int64(0))
		summary := fmt.Sprintf("Dry run (mkdir): would create %d folder(s), %d already there; nothing created.",
			len(plannedList), len(existingList))
		runSummary(summary)
		data := map[string]interface{}{
			"dryRun":               true,
			"targets":              plan.targets,
			"planned":              plannedList,
			"existing":             existingList,
			"undoFeasible":         undoFeasible,
			"undoStorage":          storage,
			"requiresConfirmation": false,
			"summary":              summary,
		}
		runSetData(data)
		if planOut := activeDryRun().PlanOut; planOut != "" {
			planItems := make([]OperationPlanItem, 0, len(plannedList))
			for _, d := range plannedList {
				planItems = append(planItems, OperationPlanItem{
					Action: "mkdir",
					Source: PlanFileSnapshot{
						Path:   d,
						Exists: false,
						IsDir:  true,
					},
				})
			}
			opPlan := &OperationPlan{
				SchemaVersion: OperationPlanSchemaVersion,
				Operation:     "mkdir",
				Verb:          "mkdir",
				Source:        targetSummary,
				Options: map[string]interface{}{
					"permanent": opts.permanent,
				},
				Summary: OperationPlanSummary{
					PlannedFolders: int64(len(plannedList)),
				},
				Items: planItems,
			}
			if _, werr := writeOperationPlan(planOut, opPlan); werr != nil {
				return werr
			}
		}
		fmt.Println(summary)
		return nil
	}

	created := make([]string, 0, len(plan.toCreate))
	existing := append([]string{}, plan.existing...)
	var runErr error
	stopped := false
	budgetHit := false

	for _, dir := range plan.toCreate {
		if runStopRequested() {
			stopped = true
			runErr = errRunStopped
			break
		}
		if guardTimeBudgetExpired() {
			budgetHit = true
			runErr = guardBudgetErr(fmt.Sprintf("created %d of %d folder(s)", len(created), len(plan.toCreate)))
			break
		}
		wasCreated, cerr := createMkdirLevel(dir)
		if cerr != nil {
			runErr = cerr
			runItem("failed", dir, cerr.Error())
			break
		}
		if wasCreated {
			created = append(created, dir)
			if isReceiptEnabled() {
				runReceiptItem(ProofReceiptItem{
					Action: "mkdir",
					Path:   receiptAbsPath(dir),
					Status: "ok",
				})
			}
		} else {
			existing = append(existing, dir)
		}
	}

	if runErr != nil && isAtomicMode() {
		report := rollbackCreatedDirs(created)
		var fallbackRunID int64
		if !report.RollbackClean && len(created) > 0 {
			fallbackRunID, _ = recordMkdirUndoJournal(targetSummary, created, "partial")
		}
		if report.RollbackClean {
			clearRunReceiptItems()
			created = []string{}
		}
		recordAtomicRollbackOutcome(report, fallbackRunID, "in-place")
		runNumber("targets", int64(len(plan.targets)))
		runNumber("createdFolders", int64(len(created)))
		runNumber("existingFolders", int64(len(existing)))
		runData("targets", plan.targets)
		runData("created", created)
		runData("existing", existing)
		if fallbackRunID > 0 {
			runNumber("runId", fallbackRunID)
			runData("runId", fallbackRunID)
		}
		return runErr
	}

	var runID int64
	if len(created) > 0 {
		if opts.permanent {
			runData("undoable", false)
			runData("storage", "none")
			runUndo(false, "none", 0)
		} else {
			status := "completed"
			if stopped || budgetHit {
				status = "stopped"
			} else if runErr != nil {
				status = "partial"
			}
			id, jerr := recordMkdirUndoJournal(targetSummary, created, status)
			if jerr != nil && runErr == nil {
				return fmt.Errorf("cannot write undo journal: %w", jerr)
			}
			if id > 0 {
				runID = id
				runNumber("runId", runID)
				runData("runId", runID)
				runData("undoable", true)
				runData("storage", "in-place")
				runUndo(true, "in-place", runID)
			}
		}
	}

	if runErr == nil && isAtomicMode() {
		recordAtomicSuccess()
	}

	if created == nil {
		created = []string{}
	}
	if existing == nil {
		existing = []string{}
	}
	if len(plan.targets) == 1 && runErr == nil {
		runArtifact("destination", plan.targets[0])
	}

	summary := formatMkdirSummary(created, existing, runID, opts.permanent)
	runNumber("targets", int64(len(plan.targets)))
	runNumber("createdFolders", int64(len(created)))
	runNumber("existingFolders", int64(len(existing)))
	runData("targets", plan.targets)
	runData("created", created)
	runData("existing", existing)
	runData("summary", summary)
	runSummary(summary)
	fmt.Println(summary)

	return runErr
}

func applyMkdirPlan(plan *OperationPlan, planPath string, permanentFlag, dryRun bool) error {
	if !permanentFlag && plan.Options != nil {
		if p, ok := plan.Options["permanent"].(bool); ok && p {
			permanentFlag = true
		}
	}
	if permanentFlag {
		if aerr := refuseAtomicWithPermanent("apply"); aerr != nil {
			return aerr
		}
	}

	var toCreate []string
	var existing []string
	var skippedItems []fileduplicates.PlanSkipItem
	var staleSkipped int64
	seenCreate := make(map[string]bool)
	var protection wipeProtection

	for _, item := range plan.Items {
		abs, err := normalizeMkdirFolder(item.Source.Path)
		if err != nil {
			if isAtomicMode() && !dryRun {
				recordAtomicPreflightFailure(item.Source.Path, err)
			}
			return err
		}
		missing, err := validateMkdirTarget(&protection, item.Source.Path, abs)
		if err != nil {
			if isAtomicMode() && !dryRun {
				recordAtomicPreflightFailure(item.Source.Path, err)
			}
			return err
		}
		if len(missing) == 0 {
			staleSkipped++
			existing = append(existing, abs)
			recordApplySkipped(&skippedItems, abs, "already_exists")
			continue
		}
		for _, d := range missing {
			dk := strings.ToLower(filepath.Clean(d))
			if !seenCreate[dk] {
				seenCreate[dk] = true
				toCreate = append(toCreate, d)
			}
		}
	}

	if dryRun {
		runNumber("plannedFolders", int64(len(toCreate)))
		runNumber("staleSkipped", staleSkipped)
		runNumber("existingFolders", int64(len(existing)))
		runData("dryRun", true)
		runData("planPath", planPath)
		runData("operation", "mkdir")
		runData("planned", toCreate)
		runData("skippedItems", skippedItems)
		fmt.Printf("Dry run (apply mkdir): %d folder(s) ready, %d already exist.\n", len(toCreate), staleSkipped)
		return nil
	}

	created := make([]string, 0, len(toCreate))
	var runErr error
	stopped := false
	for _, dir := range toCreate {
		if runStopRequested() {
			stopped = true
			runErr = errRunStopped
			break
		}
		if guardTimeBudgetExpired() {
			runErr = guardBudgetErr(fmt.Sprintf("created %d of %d folder(s)", len(created), len(toCreate)))
			break
		}
		wasCreated, cerr := createMkdirLevel(dir)
		if cerr != nil {
			runErr = cerr
			runItem("failed", dir, cerr.Error())
			break
		}
		if wasCreated {
			created = append(created, dir)
			if isReceiptEnabled() {
				runReceiptItem(ProofReceiptItem{
					Action: "mkdir",
					Path:   receiptAbsPath(dir),
					Status: "ok",
				})
			}
		} else {
			staleSkipped++
			existing = append(existing, dir)
			recordApplySkipped(&skippedItems, dir, "already_exists")
		}
	}

	if runErr != nil && isAtomicMode() {
		report := rollbackCreatedDirs(created)
		var fallbackRunID int64
		if !report.RollbackClean && len(created) > 0 {
			fallbackRunID, _ = recordMkdirUndoJournal(fmt.Sprintf("apply %s", filepath.Base(planPath)), created, "partial")
		}
		if report.RollbackClean {
			clearRunReceiptItems()
			created = []string{}
		}
		recordAtomicRollbackOutcome(report, fallbackRunID, "in-place")
		runNumber("createdFolders", int64(len(created)))
		runNumber("existingFolders", int64(len(existing)))
		runNumber("staleSkipped", staleSkipped)
		runData("planPath", planPath)
		runData("operation", "mkdir")
		runData("created", created)
		runData("skippedItems", skippedItems)
		return runErr
	}

	var runID int64
	if len(created) > 0 {
		if permanentFlag {
			runData("undoable", false)
			runData("storage", "none")
			runUndo(false, "none", 0)
		} else {
			status := "completed"
			if stopped {
				status = "stopped"
			} else if runErr != nil {
				status = "partial"
			}
			id, jerr := recordMkdirUndoJournal(fmt.Sprintf("apply %s", filepath.Base(planPath)), created, status)
			if jerr != nil && runErr == nil {
				return fmt.Errorf("cannot write undo journal: %w", jerr)
			}
			if id > 0 {
				runID = id
				runNumber("runId", runID)
				runData("runId", runID)
				runData("undoable", true)
				runData("storage", "in-place")
				runUndo(true, "in-place", runID)
			}
		}
	}
	if runErr == nil && isAtomicMode() {
		recordAtomicSuccess()
	}

	if existing == nil {
		existing = []string{}
	}
	runNumber("createdFolders", int64(len(created)))
	runNumber("existingFolders", int64(len(existing)))
	runNumber("staleSkipped", staleSkipped)
	runData("planPath", planPath)
	runData("operation", "mkdir")
	runData("created", created)
	runData("existing", existing)
	runData("skippedItems", skippedItems)
	summary := fmt.Sprintf("Applied mkdir plan: %d folder(s) created, %d already existed.", len(created), staleSkipped)
	runSummary(summary)
	fmt.Println(summary)
	return runErr
}
