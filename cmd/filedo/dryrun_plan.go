package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"filedo/fileduplicates"
	"filedo/fsx"
)

// OperationPlanSchemaVersion shares the schema version of fileduplicates.PreviewPlan
// so every FileDO apply plan uses one uniform review-then-apply JSON format.
const OperationPlanSchemaVersion = fileduplicates.PreviewPlanSchemaVersion

// DryRunOptions carries per-dispatch simulation and plan-export flags.
type DryRunOptions struct {
	DryRun             bool
	PlanOut            string
	RecordHistory      bool
	InheritedFromBatch bool
}

var currentDryRun DryRunOptions

func activeDryRun() DryRunOptions { return currentDryRun }

func isDryRun() bool { return currentDryRun.DryRun }

func setActiveDryRun(o DryRunOptions) DryRunOptions {
	prev := currentDryRun
	currentDryRun = o
	return prev
}

// extractDryRunFlags strips --dry-run / --plan-out / --record-history from a
// command line (stopping at "--") and returns the remaining arguments.
func extractDryRunFlags(args []string) (filtered []string, opts DryRunOptions, err error) {
	filtered = make([]string, 0, len(args))
	endOpts := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if !endOpts && arg == "--" {
			endOpts = true
			filtered = append(filtered, arg)
			continue
		}
		if !endOpts {
			key, val, hasEq := splitFlagToken(arg)
			switch key {
			case "--dry-run", "-dry-run":
				if hasEq {
					switch strings.ToLower(strings.TrimSpace(val)) {
					case "true", "1":
						opts.DryRun = true
					case "false", "0":
						opts.DryRun = false
					default:
						return nil, DryRunOptions{}, exitClassf(10, "%s takes true or false, not %q", key, val)
					}
				} else {
					opts.DryRun = true
				}
				continue
			case "--plan-out", "-plan-out":
				p, perr := consumeFlagValue(args, &i, key, val, hasEq)
				if perr != nil {
					return nil, DryRunOptions{}, perr
				}
				opts.PlanOut = strings.TrimSpace(p)
				continue
			case "--record-history", "--log-history":
				if hasEq {
					return nil, DryRunOptions{}, exitClassf(10, "%s does not take a value", key)
				}
				opts.RecordHistory = true
				continue
			}
		}
		filtered = append(filtered, arg)
	}
	return filtered, opts, nil
}

func isDryRunRedactionSafeFlag(lowerTok string) bool {
	key, _, _ := splitFlagToken(lowerTok)
	switch key {
	case "--dry-run", "-dry-run", "--plan-out", "-plan-out", "--record-history", "--log-history":
		return true
	}
	return false
}

func isPlanOutFlag(lowerTok string) bool {
	return lowerTok == "--plan-out" || lowerTok == "-plan-out"
}

func refuseDryRunOnReadOnly(verb, reason string) error {
	if activeDryRun().InheritedFromBatch {
		return nil
	}
	return &jsonRefusalError{
		code:   10,
		reason: reasonBadArgument,
		err:    fmt.Errorf("--dry-run does not apply to %s: %s", verb, reason),
	}
}

func refusePlanOutUnsupported(verb string) error {
	if strings.TrimSpace(activeDryRun().PlanOut) == "" {
		return nil
	}
	return &jsonRefusalError{
		code:   10,
		reason: reasonBadArgument,
		err:    fmt.Errorf("--plan-out is supported for file-mutating verbs (copy, move, delete, mkdir, compare delete, cd, restore), not %s", verb),
	}
}

func validatePlanOutForNonCD(verb string) error {
	o := activeDryRun()
	if strings.TrimSpace(o.PlanOut) != "" && !o.DryRun {
		return &jsonRefusalError{
			code:        10,
			reason:      reasonBadArgument,
			allowOption: "--dry-run",
			err:         fmt.Errorf("--plan-out requires --dry-run on %s (only read-only duplicate scans accept --plan-out without --dry-run)", verb),
		}
	}
	return nil
}

// PlanFileSnapshot captures on-disk file identity matching PreviewPlanFile.
type PlanFileSnapshot struct {
	Path               string `json:"path"`
	Exists             bool   `json:"exists"`
	IsDir              bool   `json:"isDir,omitempty"`
	Size               int64  `json:"size"`
	ModTimeUnixNano    int64  `json:"modTimeUnixNano"`
	VolSerial          uint32 `json:"volSerial"`
	FileIndex          uint64 `json:"fileIndex"`
	ChangeTimeUnixNano int64  `json:"changeTimeUnixNano"`
}

// OperationPlanSummary records preview totals saved into the plan document.
type OperationPlanSummary struct {
	PlannedFiles         int64 `json:"plannedFiles"`
	PlannedFolders       int64 `json:"plannedFolders,omitempty"`
	PlannedBytes         int64 `json:"plannedBytes"`
	PlannedTransferBytes int64 `json:"plannedTransferBytes,omitempty"`
	PlannedFreeBytes     int64 `json:"plannedFreeBytes,omitempty"`
	Conflicts            int64 `json:"conflicts,omitempty"`
	Skipped              int64 `json:"skipped,omitempty"`
}

// OperationPlanItem is one planned file-level action with pre-apply snapshots.
type OperationPlanItem struct {
	Action      string             `json:"action"`
	Source      PlanFileSnapshot   `json:"source"`
	Destination *PlanFileSnapshot  `json:"destination,omitempty"`
	Counterpart *PlanFileSnapshot  `json:"counterpart,omitempty"`
	Children    []PlanFileSnapshot `json:"children,omitempty"`
	SameVolume  bool               `json:"sameVolume,omitempty"`
	Replace     bool               `json:"replace,omitempty"`
	// Decision is the item's own clash decision (keep, skip, replace, newer,
	// rename) that `apply` follows (FILEDO-0414); empty follows Replace.
	Decision string `json:"decision,omitempty"`
	DeleteMode  string             `json:"deleteMode,omitempty"`
	Side        string             `json:"side,omitempty"`
	// RelPath, Result and Error are the sync plan's row identity and
	// comparison (FILEDO-0908); there Action is the direction.
	RelPath string `json:"relPath,omitempty"`
	Result  string `json:"result,omitempty"`
	Error   string `json:"error,omitempty"`
}

// OperationPlan is the shared stale-checked apply plan format (schemaVersion 1).
type OperationPlan struct {
	SchemaVersion int                    `json:"schemaVersion"`
	Operation     string                 `json:"operation"`
	Verb          string                 `json:"verb,omitempty"`
	PlannedAction string                 `json:"plannedAction,omitempty"`
	TargetDir     string                 `json:"targetDir,omitempty"`
	CreatedAt     string                 `json:"createdAt"`
	Source        string                 `json:"source,omitempty"`
	Destination   string                 `json:"destination,omitempty"`
	Options       map[string]interface{} `json:"options,omitempty"`
	Summary       OperationPlanSummary   `json:"summary"`
	Items         []OperationPlanItem    `json:"items,omitempty"`
	// Folders are the folders a copy plan makes besides those its files need
	// anyway: without them an empty source folder would be lost (FILEDO-1378).
	Folders []OperationPlanFolder `json:"folders,omitempty"`
	// BlockedFolders are source folders the preview could not plan because a
	// file holds the name (Destination); `apply` reports them (FILEDO-1408).
	BlockedFolders []OperationPlanFolder `json:"blockedFolders,omitempty"`
}

// OperationPlanFolder is one folder of a copy plan, parents before children.
type OperationPlanFolder struct {
	Source      string `json:"source"`
	Destination string `json:"destination"`
}

func verifyPlanSnapshot(snap PlanFileSnapshot) (string, error) {
	if !snap.Exists {
		_, err := os.Lstat(snap.Path)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return "", nil
			}
			return "", err
		}
		return "destination_exists", nil
	}
	live, err := snapshotPathOnDisk(snap.Path)
	if err != nil {
		return "", err
	}
	if !live.Exists {
		return "missing", nil
	}
	if live.IsDir != snap.IsDir {
		return "changed", nil
	}
	if !snap.IsDir {
		if live.Size != snap.Size ||
			live.ModTimeUnixNano != snap.ModTimeUnixNano ||
			live.VolSerial != snap.VolSerial ||
			live.FileIndex != snap.FileIndex ||
			live.ChangeTimeUnixNano != snap.ChangeTimeUnixNano {
			return "changed", nil
		}
		return "", nil
	}
	if live.VolSerial != snap.VolSerial || live.FileIndex != snap.FileIndex {
		return "changed", nil
	}
	return "", nil
}

func verifyDirChildren(root string, expected []PlanFileSnapshot) (string, error) {
	for _, child := range expected {
		reason, err := verifyPlanSnapshot(child)
		if err != nil {
			return "", err
		}
		if reason != "" {
			return "changed", nil
		}
	}
	liveCount := 0
	err := fsx.WalkDir(root, func(p string, d fs.DirEntry, werr error) error {
		if werr != nil {
			return werr
		}
		info, lerr := os.Lstat(p)
		if lerr != nil {
			return lerr
		}
		if isInspectReparseLink(p, info) {
			if info.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if !info.IsDir() && info.Mode().IsRegular() {
			liveCount++
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if liveCount != len(expected) {
		return "changed", nil
	}
	return "", nil
}

func writeOperationPlan(rawPath string, plan *OperationPlan) (string, error) {
	if strings.TrimSpace(rawPath) == "" || plan == nil {
		return "", nil
	}
	cleaned := filepath.Clean(rawPath)
	if abs, err := fsx.Abs(cleaned); err == nil {
		cleaned = abs
	}
	if info, err := os.Lstat(cleaned); err == nil && info.IsDir() {
		return "", exitClassf(10, "plan output path %q is a directory", rawPath)
	}
	if err := os.MkdirAll(filepath.Dir(cleaned), 0o755); err != nil {
		return "", fmt.Errorf("cannot create plan directory for %q: %w", cleaned, err)
	}
	if plan.SchemaVersion == 0 {
		plan.SchemaVersion = OperationPlanSchemaVersion
	}
	if plan.CreatedAt == "" {
		plan.CreatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	}

	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(plan); err != nil {
		return "", fmt.Errorf("cannot encode operation plan: %w", err)
	}

	pf, err := createPartial(cleaned)
	if err != nil {
		return "", fmt.Errorf("cannot create plan file %q: %w", cleaned, err)
	}
	defer pf.Abort()
	if _, err := pf.Write(buf.Bytes()); err != nil {
		return "", fmt.Errorf("cannot write plan file %q: %w", cleaned, err)
	}
	if err := pf.Commit(time.Time{}, true); err != nil {
		return "", fmt.Errorf("cannot finalize plan file %q: %w", cleaned, err)
	}

	runArtifact("plan", cleaned)
	runData("planPath", cleaned)
	runNext(outcomeNext{
		SuggestedCommand: fmt.Sprintf("filedo apply %q", cleaned),
		Hint:             "Review the preview plan and execute it with filedo apply.",
	})
	return cleaned, nil
}

func loadOperationPlan(rawPath string) (*OperationPlan, bool, error) {
	cleaned := filepath.Clean(rawPath)
	data, err := os.ReadFile(cleaned)
	if err != nil {
		return nil, false, preRunError(fmt.Errorf("cannot read plan %q: %w", rawPath, err))
	}
	var rawMap map[string]json.RawMessage
	if err := json.Unmarshal(data, &rawMap); err != nil {
		return nil, false, exitClassf(10, "invalid plan file %q: %v", rawPath, err)
	}
	var plan OperationPlan
	if err := json.Unmarshal(data, &plan); err != nil {
		return nil, false, exitClassf(10, "invalid plan file %q: %v", rawPath, err)
	}
	if plan.SchemaVersion != OperationPlanSchemaVersion {
		return nil, false, exitClassf(10, "plan file %q has unsupported schema version %d", rawPath, plan.SchemaVersion)
	}
	_, hasGroups := rawMap["groups"]
	isDupPlan := plan.Operation == "check-duplicates" || (plan.Operation == "" && hasGroups)
	return &plan, isDupPlan, nil
}
