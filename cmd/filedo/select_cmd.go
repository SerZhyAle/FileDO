//go:build windows

package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"filedo/backupzip"
	"filedo/fsx"
	"filedo/inspectrule"
)

// Filter-and-act file pipelines (FILEDO-0330):
//
//	filedo select <root> [<list-filters...>] [--strict] [--detail-file <path> [--overwrite]]
//	              [--yes] --then <archive|copy|move|delete|hash|replace-text|read-text|text-info> [<action-args...>]

const maxSelectInlineItems = 50

type selectHashOpts struct {
	algo      string
	algoSet   bool
	writePath string
	force     bool
}

type selectOpts struct {
	target     string
	names      []string
	hasNewer   bool
	newerCut   time.Time
	hasOlder   bool
	olderCut   time.Time
	hasMinSize bool
	minSize    int64
	hasMaxSize bool
	maxSize    int64
	sortBy     string
	desc       bool
	limit      int
	maxDepth   int
	hasFilter  bool

	strict     bool
	detailFile string
	overwrite  bool
	yes        bool

	action       string
	dstDir       string
	flat         bool
	policy       ConflictPolicy
	permanent    bool
	archiveOpts  *archiveOpts
	hashOpts     *selectHashOpts
	replaceOpts  *replaceTextOpts
	readTextOpts *readTextOpts
	textInfoOpts *textInfoOpts
}

type selectPreviewItem struct {
	Path         string `json:"path"`
	RelativePath string `json:"relativePath"`
	Destination  string `json:"destination,omitempty"`
	SizeBytes    int64  `json:"sizeBytes"`
	ModTime      string `json:"modTime"`
	Action       string `json:"action,omitempty"`
	Policy       string `json:"policy,omitempty"`
}

type selectDetailItem struct {
	Path         string `json:"path"`
	RelativePath string `json:"relativePath"`
	Destination  string `json:"destination,omitempty"`
	SizeBytes    int64  `json:"sizeBytes"`
	ModTime      string `json:"modTime"`
	Status       string `json:"status"`
	Hash         string `json:"hash,omitempty"`
	Reason       string `json:"reason,omitempty"`
}

type selectDetailDocument struct {
	SchemaVersion     int                `json:"schemaVersion"`
	Root              string             `json:"root"`
	Action            string             `json:"action"`
	DryRun            bool               `json:"dryRun"`
	Strict            bool               `json:"strict"`
	ScannedFiles      int64              `json:"scannedFiles"`
	ScannedFolders    int64              `json:"scannedFolders"`
	MatchedFiles      int64              `json:"matchedFiles"`
	MatchedBytes      int64              `json:"matchedBytes"`
	SelectedFiles     int64              `json:"selectedFiles"`
	SelectedBytes     int64              `json:"selectedBytes"`
	UnreadableEntries int                `json:"unreadableEntries"`
	SkippedLinks      int64              `json:"skippedLinks"`
	Truncated         bool               `json:"truncated"`
	Incomplete        bool               `json:"incomplete"`
	RunID             int64              `json:"runId,omitempty"`
	UndoStorage       string             `json:"undoStorage,omitempty"`
	ArchivePath       string             `json:"archivePath,omitempty"`
	OutputPath        string             `json:"outputPath,omitempty"`
	Unreadable        []unreadableEntry  `json:"unreadable,omitempty"`
	Items             []selectDetailItem `json:"items,omitempty"`
}

type selectScanResult struct {
	absRoot        string
	matched        []listFileEntry
	matchedCount   int64
	matchedBytes   int64
	selectedBytes  int64
	scannedFiles   int64
	scannedFolders int64
	skippedLinks   int64
	truncated      bool
	unreadable     []unreadableEntry
	causes         *causeKeeper
}

func canonicalSelectAction(word string) string {
	switch strings.ToLower(strings.TrimSpace(word)) {
	case "delete", "del", "rm":
		return "delete"
	case "move", "mv":
		return "move"
	case "copy", "cp":
		return "copy"
	case "archive", "pack":
		return "archive"
	case "hash", "checksum":
		return "hash"
	case "replace-text", "text-replace", "treplace":
		return "replace-text"
	case "read-text", "readtext", "rtext":
		return "read-text"
	case "text-info", "textinfo", "tinfo":
		return "text-info"
	default:
		return ""
	}
}

func selectLeftFlagTakesValue(key string) bool {
	switch key {
	case "--name", "-name",
		"--newer", "-newer", "--since", "-since",
		"--older", "-older", "--before", "-before",
		"--min-size", "-min-size", "--larger", "-larger",
		"--max-size", "-max-size", "--smaller", "-smaller",
		"--sort", "-sort",
		"--limit", "-limit", "--top", "-top",
		"--depth", "-depth", "--max-depth", "-max-depth",
		"--detail-file", "-detail-file":
		return true
	}
	return false
}

func splitSelectPipelineArgs(args []string) (left []string, right []string, err error) {
	skipNext := false
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if skipNext {
			skipNext = false
			continue
		}
		key, _, hasEq := splitFlagToken(tok)
		if key == "--then" || key == "-then" {
			if hasEq {
				return nil, nil, exitClassf(10, "--then does not take an inline value; write --then <action> [options]")
			}
			left = append([]string(nil), args[:i]...)
			right = append([]string(nil), args[i+1:]...)
			return left, right, nil
		}
		if !hasEq && selectLeftFlagTakesValue(key) {
			skipNext = true
		}
	}
	return nil, nil, exitClassf(10, "select requires --then <action> ... (for read-only listing, use 'filedo list')")
}

func parseSelectArgs(args []string, now time.Time) (*selectOpts, error) {
	leftArgs, rightArgs, err := splitSelectPipelineArgs(args)
	if err != nil {
		return nil, err
	}
	if len(rightArgs) == 0 {
		return nil, exitClassf(10, "select --then requires an action (archive, copy, move, delete, hash, replace-text, read-text, or text-info)")
	}

	o := &selectOpts{
		sortBy: "name",
		desc:   false,
	}
	var pos []string
	endOpts := false
	dirSet := false
	sortSet := false

	for i := 0; i < len(leftArgs); i++ {
		tok := leftArgs[i]
		if !endOpts && tok == "--" {
			endOpts = true
			continue
		}
		if !endOpts {
			low := strings.ToLower(tok)
			if low == "nohist" || low == "no_history" {
				continue
			}
			key, inlineVal, hasEq := splitFlagToken(tok)
			switch key {
			case "--name", "-name":
				v, err := consumeFlagValue(leftArgs, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				if strings.TrimSpace(v) == "" {
					return nil, exitClassf(10, "%s pattern cannot be empty", key)
				}
				patterns, err := parseNameGlob(key, v)
				if err != nil {
					return nil, err
				}
				o.names = append(o.names, patterns...)
				continue

			case "--newer", "-newer", "--since", "-since":
				v, err := consumeFlagValue(leftArgs, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				t, err := parseAgeOrTime(v, now)
				if err != nil {
					return nil, err
				}
				o.hasNewer = true
				o.newerCut = t
				continue

			case "--older", "-older", "--before", "-before":
				v, err := consumeFlagValue(leftArgs, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				t, err := parseAgeOrTime(v, now)
				if err != nil {
					return nil, err
				}
				o.hasOlder = true
				o.olderCut = t
				continue

			case "--min-size", "-min-size", "--larger", "-larger":
				v, err := consumeFlagValue(leftArgs, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				n, err := parseByteSize(v)
				if err != nil {
					return nil, err
				}
				o.hasMinSize = true
				o.minSize = n
				continue

			case "--max-size", "-max-size", "--smaller", "-smaller":
				v, err := consumeFlagValue(leftArgs, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				n, err := parseByteSize(v)
				if err != nil {
					return nil, err
				}
				o.hasMaxSize = true
				o.maxSize = n
				continue

			case "--sort", "-sort":
				v, err := consumeFlagValue(leftArgs, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				switch strings.ToLower(strings.TrimSpace(v)) {
				case "name", "path":
					o.sortBy = "name"
				case "size", "bytes":
					o.sortBy = "size"
				case "mtime", "time", "date", "age", "modified":
					o.sortBy = "mtime"
				default:
					return nil, exitClassf(10, "unknown --sort value %q (use name, size, or mtime)", v)
				}
				sortSet = true
				continue

			case "--asc", "-asc":
				if hasEq {
					return nil, exitClassf(10, "%s does not take a value", key)
				}
				if dirSet && o.desc {
					return nil, exitClassf(10, "cannot combine --asc and --desc")
				}
				o.desc = false
				dirSet = true
				continue

			case "--desc", "-desc", "--reverse", "-reverse":
				if hasEq {
					return nil, exitClassf(10, "%s does not take a value", key)
				}
				if dirSet && !o.desc {
					return nil, exitClassf(10, "cannot combine --asc and --desc")
				}
				o.desc = true
				dirSet = true
				continue

			case "--limit", "-limit", "--top", "-top":
				v, err := consumeFlagValue(leftArgs, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				n, err := strconv.Atoi(strings.TrimSpace(v))
				if err != nil || n < 0 {
					return nil, exitClassf(10, "%s expects a non-negative integer, not %q", key, v)
				}
				o.limit = n
				continue

			case "--depth", "-depth", "--max-depth", "-max-depth":
				v, err := consumeFlagValue(leftArgs, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				n, err := strconv.Atoi(strings.TrimSpace(v))
				if err != nil || n < 0 {
					return nil, exitClassf(10, "%s expects a non-negative integer, not %q", key, v)
				}
				o.maxDepth = n
				continue

			case "--strict", "-strict":
				b, berr := parseBoolFlagValue(key, inlineVal, hasEq)
				if berr != nil {
					return nil, berr
				}
				o.strict = b
				continue

			case "--detail-file", "-detail-file":
				v, err := consumeFlagValue(leftArgs, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				if strings.TrimSpace(v) == "" {
					return nil, exitClassf(10, "%s requires a file path", key)
				}
				o.detailFile = strings.TrimSpace(v)
				continue

			case "--overwrite", "-overwrite":
				b, berr := parseBoolFlagValue(key, inlineVal, hasEq)
				if berr != nil {
					return nil, berr
				}
				o.overwrite = b
				continue

			case "--yes", "-yes", "-y", "/y":
				if hasEq {
					return nil, exitClassf(10, "%s does not take a value", key)
				}
				o.yes = true
				continue
			}

			if strings.HasPrefix(tok, "-") {
				return nil, exitClassf(10, "unknown option %q for select", tok)
			}
		}
		pos = append(pos, tok)
	}

	if len(pos) == 0 {
		return nil, exitClassf(10, "select requires a folder, drive or share path: filedo select <root> [<filters>] --then <action> [options]")
	}
	if len(pos) > 1 {
		return nil, exitClassf(10, "select takes one root path before --then, got extra argument %q", pos[1])
	}
	if o.hasMinSize && o.hasMaxSize && o.minSize > o.maxSize {
		return nil, exitClassf(10, "--min-size (%d B) cannot be larger than --max-size (%d B)", o.minSize, o.maxSize)
	}
	if sortSet && !dirSet {
		o.desc = (o.sortBy == "size" || o.sortBy == "mtime")
	}
	o.target = pos[0]
	o.hasFilter = len(o.names) > 0 || o.hasNewer || o.hasOlder || o.hasMinSize || o.hasMaxSize || o.maxDepth > 0 || o.limit > 0

	actionWord := rightArgs[0]
	actionRest := rightArgs[1:]
	action := canonicalSelectAction(actionWord)
	if action == "" {
		return nil, exitClassf(10, "select --then: unknown action %q (supported: archive, copy, move, delete, hash, replace-text, read-text, text-info)", actionWord)
	}
	o.action = action

	switch action {
	case "delete":
		for _, tok := range actionRest {
			low := strings.ToLower(tok)
			switch low {
			case "--yes", "-y", "y", "--force", "force", "/y":
				o.yes = true
			case "--permanent", "--no-undo":
				o.permanent = true
			case "nohist", "no_history":
			default:
				if strings.HasPrefix(tok, "-") {
					return nil, exitClassf(10, "unknown option %q for select --then delete", tok)
				}
				return nil, exitClassf(10, "select --then delete gets its files from select; unexpected argument %q", tok)
			}
		}

	case "move", "copy":
		var dstPos []string
		endActOpts := false
		for i := 0; i < len(actionRest); i++ {
			tok := actionRest[i]
			if !endActOpts && tok == "--" {
				endActOpts = true
				continue
			}
			low := strings.ToLower(tok)
			if !endActOpts {
				if isFlag, _, _ := isConflictFlagToken(tok); isFlag {
					p, perr := consumeConflictFlag(actionRest, &i)
					if perr != nil {
						return nil, perr
					}
					merged, merr := mergeConflictPolicy(o.policy, p, tok)
					if merr != nil {
						return nil, merr
					}
					o.policy = merged
					continue
				}
				switch low {
				case "--flat", "-flat":
					o.flat = true
					continue
				case "--yes", "-y", "y", "--force", "force", "/y":
					o.yes = true
					continue
				case "--permanent", "--no-undo":
					o.permanent = true
					continue
				case "--replace", "replace":
					merged, merr := mergeConflictPolicy(o.policy, ConflictReplace, tok)
					if merr != nil {
						return nil, merr
					}
					o.policy = merged
					continue
				case "--rename":
					merged, merr := mergeConflictPolicy(o.policy, ConflictRename, tok)
					if merr != nil {
						return nil, merr
					}
					o.policy = merged
					continue
				case "to", "--to":
					v, cerr := consumeFlagValue(actionRest, &i, tok, "", false)
					if cerr != nil {
						return nil, cerr
					}
					dstPos = append(dstPos, v)
					continue
				case "nohist", "no_history":
					continue
				}
				if strings.HasPrefix(tok, "-") {
					return nil, exitClassf(10, "unknown option %q for select --then %s", tok, action)
				}
			}
			dstPos = append(dstPos, tok)
		}
		if len(dstPos) == 0 {
			return nil, exitClassf(10, "select --then %s requires a destination folder: --then %s [to] <destination>", action, action)
		}
		if len(dstPos) > 1 {
			return nil, exitClassf(10, "select --then %s takes one destination folder, got extra argument %q", action, dstPos[1])
		}
		o.dstDir = dstPos[0]

	case "archive":
		ao, aerr := parseSelectArchiveActionArgs(actionRest)
		if aerr != nil {
			return nil, aerr
		}
		if o.yes {
			ao.yes = true
		}
		ao.verify = true
		o.archiveOpts = ao

	case "hash":
		ho := &selectHashOpts{algo: "sha256"}
		var hashPos []string
		endActOpts := false
		for i := 0; i < len(actionRest); i++ {
			tok := actionRest[i]
			if !endActOpts && tok == "--" {
				endActOpts = true
				continue
			}
			if !endActOpts {
				low := strings.ToLower(tok)
				if low == "nohist" || low == "no_history" {
					continue
				}
				key, inlineVal, hasEq := splitFlagToken(tok)
				switch key {
				case "--algo", "-algo", "--alg", "-alg":
					v, cerr := consumeFlagValue(actionRest, &i, key, inlineVal, hasEq)
					if cerr != nil {
						return nil, cerr
					}
					a, nerr := normalizeHashAlgo(v)
					if nerr != nil {
						return nil, nerr
					}
					ho.algo = a
					ho.algoSet = true
					continue
				case "--sha256", "-sha256", "--sha384", "-sha384", "--sha512", "-sha512", "--sha1", "-sha1", "--md5", "-md5", "--crc32", "-crc32":
					if hasEq {
						return nil, exitClassf(10, "%s does not take a value", key)
					}
					ho.algo = strings.TrimLeft(key, "-")
					ho.algoSet = true
					continue
				case "--write", "-write", "--out", "-out":
					v, cerr := consumeFlagValue(actionRest, &i, key, inlineVal, hasEq)
					if cerr != nil {
						return nil, cerr
					}
					ho.writePath = strings.TrimSpace(v)
					if ho.writePath == "" {
						return nil, exitClassf(10, "%s requires an output file path", key)
					}
					continue
				case "--force", "-force", "-y", "--yes":
					if hasEq {
						return nil, exitClassf(10, "%s does not take a value", key)
					}
					ho.force = true
					o.yes = true
					continue
				case "--expect", "-expect", "--equal", "-equal", "--check", "-check", "--verify", "-verify":
					return nil, exitClassf(10, "select --then hash does not support %s; use 'filedo hash' on a target directly", key)
				}
				if strings.HasPrefix(tok, "-") {
					return nil, exitClassf(10, "unknown option %q for select --then hash", tok)
				}
			}
			hashPos = append(hashPos, tok)
		}
		if len(hashPos) > 0 {
			return nil, exitClassf(10, "select --then hash gets its files from select; unexpected argument %q", hashPos[0])
		}
		o.hashOpts = ho

	case "replace-text":
		ro, rerr := parseSelectReplaceTextArgs(actionRest)
		if rerr != nil {
			return nil, rerr
		}
		o.replaceOpts = ro

	case "read-text":
		ro, rerr := parseSelectReadTextArgs(actionRest)
		if rerr != nil {
			return nil, rerr
		}
		o.readTextOpts = ro

	case "text-info":
		to, terr := parseSelectTextInfoArgs(actionRest)
		if terr != nil {
			return nil, terr
		}
		o.textInfoOpts = to
	}

	return o, nil
}

func selectActionIsDestructive(o *selectOpts) bool {
	if o == nil {
		return false
	}
	switch o.action {
	case "delete", "move", "replace-text":
		return true
	case "archive":
		return o.archiveOpts != nil && (o.archiveOpts.del || o.archiveOpts.wipe)
	default:
		return false
	}
}

func selectRunModeOp(o *selectOpts) string {
	if o == nil {
		return "select"
	}
	switch o.action {
	case "delete":
		return "delete"
	case "hash":
		if o.hashOpts != nil && o.hashOpts.writePath != "" {
			return "hash-write"
		}
		return "hash"
	case "replace-text":
		if isDryRun() || (o.replaceOpts != nil && o.replaceOpts.dryRun) {
			return "replace-text-dry-run"
		}
		return "replace-text"
	default:
		return o.action
	}
}

func selectCheckAtomicCompatibility(o *selectOpts) error {
	if !isAtomicMode() || o == nil {
		return nil
	}
	switch o.action {
	case "hash":
		return refuseAtomicOnReadOnly("select hash", "hashing matched files is read-only")
	case "read-text":
		return refuseAtomicOnReadOnly("select read-text", "reading matched text files is read-only")
	case "text-info":
		return refuseAtomicOnReadOnly("select text-info", "inspecting text encoding and line endings is read-only")
	case "archive":
		return refuseAtomicIrreversible("select archive", "archive creation already stages writes via partial files and keeps verified archives on partial source deletion")
	case "delete", "move", "copy":
		if o.permanent {
			return refuseAtomicWithPermanent("select " + o.action)
		}
	case "replace-text":
		if o.replaceOpts != nil && o.replaceOpts.noUndo {
			return refuseAtomicWithPermanent("select replace-text")
		}
	}
	return nil
}

func handleSelectCommand(args []string, hl *HistoryLogger) error {
	now := inspectNow()
	o, err := parseSelectArgs(args, now)
	target := ""
	opName := "select"
	if o != nil {
		target = o.target
		opName = "select-" + o.action
	}
	hl.SetCommand("select", target, opName)
	beginRun(runActs, "select", target, append([]string{"select"}, args...))
	if perr := refusePlanOutUnsupported("select"); perr != nil {
		return perr
	}
	if err != nil {
		return err
	}
	if aerr := selectCheckAtomicCompatibility(o); aerr != nil {
		return aerr
	}
	restoreModes, rmErr := applyPendingRunModes(selectRunModeOp(o))
	if rmErr != nil {
		return rmErr
	}
	defer restoreModes()
	if envNoRecycle() {
		switch o.action {
		case "delete", "move", "copy":
			o.permanent = true
		case "replace-text":
			if o.replaceOpts != nil {
				o.replaceOpts.noUndo = true
			}
		}
	}

	var detailPath string
	if o.detailFile != "" {
		dp, derr := validateBatchDetailPath(o.detailFile, o.overwrite)
		if derr != nil {
			return derr
		}
		detailPath = dp
	}

	var excludePaths []string
	if detailPath != "" {
		excludePaths = append(excludePaths, detailPath, fsx.PartialName(detailPath))
	}
	if o.action == "hash" && o.hashOpts != nil && o.hashOpts.writePath != "" {
		if absWrite, werr := normalizeInspectTarget(o.hashOpts.writePath); werr == nil {
			excludePaths = append(excludePaths, absWrite, fsx.PartialName(absWrite))
		}
	}

	scan, err := scanSelectFiles(o, excludePaths)
	if err != nil {
		return err
	}

	incomplete := len(scan.unreadable) > 0
	runNumber("scannedFiles", scan.scannedFiles)
	runNumber("scannedFolders", scan.scannedFolders)
	runNumber("matchedFiles", scan.matchedCount)
	runNumber("matchedBytes", scan.matchedBytes)
	runNumber("selectedFiles", int64(len(scan.matched)))
	runNumber("selectedBytes", scan.selectedBytes)
	runNumber("unreadableEntries", len(scan.unreadable))
	runNumber("skippedLinks", scan.skippedLinks)

	baseData := map[string]interface{}{
		"root":       scan.absRoot,
		"action":     o.action,
		"strict":     o.strict,
		"truncated":  scan.truncated,
		"incomplete": incomplete,
	}
	if len(scan.unreadable) > 0 {
		baseData["unreadable"] = scan.unreadable
	}
	runSetData(baseData)

	if len(scan.unreadable) > 0 && o.strict {
		if detailPath != "" {
			doc := newSelectDetailDocument(scan, o, isDryRun() || (o.replaceOpts != nil && o.replaceOpts.dryRun))
			for _, f := range scan.matched {
				abs := fsx.Under(scan.absRoot, filepath.FromSlash(f.Path))
				doc.Items = append(doc.Items, selectDetailItem{
					Path:         abs,
					RelativePath: f.Path,
					SizeBytes:    f.SizeBytes,
					ModTime:      f.ModTime,
					Status:       "aborted",
					Reason:       "strict unreadable-entry abort",
				})
			}
			if werr := writeSelectDetailFile(detailPath, o.overwrite, doc); werr == nil {
				runDetailFile(detailPath)
			}
		}
		return scan.causes.classify(fmt.Errorf("select aborted (--strict): %d unreadable folder(s) or entry(ies); nothing was modified", len(scan.unreadable)))
	}

	scopeCaps := activeGuardrails().scope()
	if o.action == "read-text" {
		// read-text owns --max-bytes as a per-item/output budget (matching standalone read-text).
		scopeCaps.MaxBytes = 0
	}
	if gerr := refuseGuardrailPreflight("select "+o.action, int64(len(scan.matched)), scan.selectedBytes, scopeCaps); gerr != nil {
		return gerr
	}

	if len(scan.matched) == 0 {
		if detailPath != "" {
			doc := newSelectDetailDocument(scan, o, isDryRun() || (o.replaceOpts != nil && o.replaceOpts.dryRun))
			if werr := writeSelectDetailFile(detailPath, o.overwrite, doc); werr != nil {
				return werr
			}
			runDetailFile(detailPath)
		}
		recordAtomicSuccess()
		runSummary(fmt.Sprintf("Selected 0 files in %s; nothing to %s", scan.absRoot, o.action))
		fmt.Printf("Select (%s): 0 matching file(s) in %s; nothing to %s.\n", o.action, scan.absRoot, o.action)
		if incomplete {
			return scan.causes.classify(fmt.Errorf("select incomplete: %d folder(s) or entry(ies) could not be opened", len(scan.unreadable)))
		}
		return nil
	}

	switch o.action {
	case "delete":
		return runSelectDelete(o, scan, detailPath, hl)
	case "move":
		return runSelectMove(o, scan, detailPath, hl)
	case "copy":
		return runSelectCopy(o, scan, detailPath, hl)
	case "archive":
		return runSelectArchive(o, scan, detailPath, hl)
	case "hash":
		return runSelectHash(o, scan, detailPath, hl)
	case "replace-text":
		return runSelectReplaceText(o, scan, detailPath, hl)
	case "read-text":
		return runSelectReadText(o, scan, detailPath, hl)
	case "text-info":
		return runSelectTextInfo(o, scan, detailPath, hl)
	default:
		return exitClassf(10, "unsupported select action %q", o.action)
	}
}

func scanSelectFiles(o *selectOpts, excludePaths []string) (*selectScanResult, error) {
	if inspectStopped() {
		if guardTimeBudgetExpired() && !runStopRequested() {
			return nil, guardBudgetErr("stopped before scanning selection root")
		}
		fmt.Println("Stopped before starting.")
		return nil, errRunStopped
	}

	absRoot, err := normalizeInspectTarget(o.target)
	if err != nil {
		return nil, err
	}
	rootInfo, err := inspectLstat(absRoot)
	if err != nil {
		return nil, preRunError(fmt.Errorf("select: %q cannot be opened: %w", absRoot, err))
	}
	if isInspectReparseLink(absRoot, rootInfo) {
		return nil, &jsonRefusalError{
			code:   12,
			reason: reasonProtectedTarget,
			err:    fmt.Errorf("select refuses reparse point root %q (junction/symlink/mount point)", absRoot),
		}
	}
	if !rootInfo.IsDir() {
		return nil, exitClassf(10, "select expects a folder, drive or share; %q is a file", absRoot)
	}

	if selectActionIsDestructive(o) && !o.hasFilter {
		if dangerous, reason := classifyWipeTarget(absRoot); dangerous {
			return nil, &jsonRefusalError{
				code:   12,
				reason: reasonProtectedTarget,
				err:    fmt.Errorf("refusing %s on sensitive or root folder %q with no selection filter (%s); narrow the selection with --name, --older, --min-size, or --depth", o.action, absRoot, reason),
			}
		}
		if backupIsRoot(absRoot) {
			return nil, &jsonRefusalError{
				code:   12,
				reason: reasonProtectedTarget,
				err:    fmt.Errorf("refusing %s on drive or share root %q with no selection filter; narrow the selection with --name, --older, --min-size, or --depth", o.action, absRoot),
			}
		}
	}

	isExcluded := func(full string) bool {
		for _, ex := range excludePaths {
			if ex != "" && sameCanonicalPath(full, ex) {
				return true
			}
		}
		return false
	}

	runStep("select", fmt.Sprintf("Selecting files in %s", absRoot))

	type rawUnreadable struct {
		path string
		err  error
	}
	var (
		mu             sync.Mutex
		matched        []listFileEntry
		matchedCount   int64
		matchedBytes   int64
		scannedFiles   int64
		scannedFolders int64
		skippedLinks   int64
		rawUnreadables []rawUnreadable
		unreadable     []unreadableEntry
		causes         = &causeKeeper{}
	)
	top := inspectrule.NewTopN(o.limit, o.sortBy, o.desc)
	bounds := inspectrule.Bounds{
		HasMinSize: o.hasMinSize, MinSize: o.minSize,
		HasMaxSize: o.hasMaxSize, MaxSize: o.maxSize,
		HasNewer: o.hasNewer, NewerCut: o.newerCut,
		HasOlder: o.hasOlder, OlderCut: o.olderCut,
	}

	werr := walkDirParallelLazy(func() int { return workersForPaths(WorkloadMetadataWalk, absRoot) }, walkDirTask{dir: absRoot, rel: "", depth: 1}, inspectStopped, inspectReadDir, func(task walkDirTask, des []os.DirEntry, rerr error) ([]walkDirTask, error) {
		if rerr != nil {
			if leaveOutWindowsOwn(absRoot, task.dir) {
				return nil, nil
			}
			p := slashRel(task.rel)
			if p == "" {
				p = absRoot
			}
			mu.Lock()
			rawUnreadables = append(rawUnreadables, rawUnreadable{path: p, err: rerr})
			mu.Unlock()
			return nil, nil
		}

		var (
			subs         []walkDirTask
			localMatched []listFileEntry
			localUnr     []rawUnreadable
			localBytes   int64
			localScanned int64
			localFolders int64
			localLinks   int64
		)
		for _, de := range des {
			if inspectStopped() {
				return nil, errRunStopped
			}
			name := de.Name()
			full := fsx.Child(task.dir, name)
			itemRel := name
			if task.rel != "" {
				itemRel = filepath.Join(task.rel, name)
			}
			relS := slashRel(itemRel)

			if isExcluded(full) {
				continue
			}
			// The folder entry filters; a matched file is always asked,
			// because move and delete act on it.
			fi, lerr := inspectEntryInfo(de)
			if lerr != nil {
				localUnr = append(localUnr, rawUnreadable{path: relS, err: lerr})
				continue
			}
			if isInspectReparseLink(full, fi) {
				localLinks++
				continue
			}
			if fi.IsDir() {
				localFolders++
				if inspectrule.ListDescends(task.depth, o.maxDepth) {
					subs = append(subs, walkDirTask{dir: full, rel: itemRel, depth: task.depth + 1})
				}
				continue
			}
			if !isInspectRegularFile(full, fi) {
				continue
			}
			localScanned++

			if !inspectrule.MatchName(o.names, name, relS) {
				continue
			}
			if fi, lerr = inspectLstat(full); lerr != nil {
				localUnr = append(localUnr, rawUnreadable{path: relS, err: lerr})
				continue
			}
			if isInspectReparseLink(full, fi) || !isInspectRegularFile(full, fi) {
				continue // replaced since the folder was read
			}
			sz := fi.Size()
			mt := fi.ModTime()
			if !bounds.SizeFits(sz) || !bounds.TimeFits(mt) {
				continue
			}

			localBytes += sz
			localMatched = append(localMatched, listFileEntry{
				Path:      relS,
				SizeBytes: sz,
				ModTime:   mt.Format(time.RFC3339),
				ModAt:     mt,
				LowerPath: strings.ToLower(relS),
			})
		}

		if localScanned > 0 || localFolders > 0 || localLinks > 0 || len(localMatched) > 0 || len(localUnr) > 0 {
			mu.Lock()
			scannedFiles += localScanned
			scannedFolders += localFolders
			skippedLinks += localLinks
			matchedCount += int64(len(localMatched))
			matchedBytes += localBytes
			rawUnreadables = append(rawUnreadables, localUnr...)
			for _, entry := range localMatched {
				top.Offer(entry)
			}
			mu.Unlock()
		}
		return subs, nil
	})
	if errors.Is(werr, errRunStopped) {
		if guardTimeBudgetExpired() && !runStopRequested() {
			return nil, guardBudgetErr(fmt.Sprintf("stopped while scanning %s (%d matched so far)", absRoot, matchedCount))
		}
		fmt.Println("Stopped before completion.")
		return nil, errRunStopped
	}

	sort.Slice(rawUnreadables, func(i, j int) bool {
		li, lj := strings.ToLower(rawUnreadables[i].path), strings.ToLower(rawUnreadables[j].path)
		if li != lj {
			return li < lj
		}
		return rawUnreadables[i].path < rawUnreadables[j].path
	})
	for _, u := range rawUnreadables {
		reason := u.err.Error()
		unreadable = append(unreadable, unreadableEntry{Path: u.path, Reason: reason})
		runItem("unreadable", u.path, reason)
		causes.keep(u.err)
	}

	matched = top.Items()
	sort.Slice(matched, func(i, j int) bool {
		return inspectrule.Less(matched[i], matched[j], o.sortBy, o.desc)
	})
	if matched == nil {
		matched = []listFileEntry{}
	}
	var selectedBytes int64
	for _, m := range matched {
		selectedBytes += m.SizeBytes
	}

	return &selectScanResult{
		absRoot:        absRoot,
		matched:        matched,
		matchedCount:   matchedCount,
		matchedBytes:   matchedBytes,
		selectedBytes:  selectedBytes,
		scannedFiles:   scannedFiles,
		scannedFolders: scannedFolders,
		skippedLinks:   skippedLinks,
		truncated:      o.limit > 0 && matchedCount > int64(len(matched)),
		unreadable:     unreadable,
		causes:         causes,
	}, nil
}

func newSelectDetailDocument(scan *selectScanResult, o *selectOpts, dryRun bool) selectDetailDocument {
	return selectDetailDocument{
		SchemaVersion:     1,
		Root:              scan.absRoot,
		Action:            o.action,
		DryRun:            dryRun,
		Strict:            o.strict,
		ScannedFiles:      scan.scannedFiles,
		ScannedFolders:    scan.scannedFolders,
		MatchedFiles:      scan.matchedCount,
		MatchedBytes:      scan.matchedBytes,
		SelectedFiles:     int64(len(scan.matched)),
		SelectedBytes:     scan.selectedBytes,
		UnreadableEntries: len(scan.unreadable),
		SkippedLinks:      scan.skippedLinks,
		Truncated:         scan.truncated,
		Incomplete:        len(scan.unreadable) > 0,
		Unreadable:        scan.unreadable,
	}
}

func writeSelectDetailFile(detailPath string, overwrite bool, doc selectDetailDocument) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(doc); err != nil {
		return fmt.Errorf("cannot encode select detail file: %w", err)
	}
	pf, err := createPartial(detailPath)
	if err != nil {
		return fmt.Errorf("cannot create detail file %q: %w", detailPath, err)
	}
	defer pf.Abort()
	if _, err := pf.Write(buf.Bytes()); err != nil {
		return fmt.Errorf("cannot write detail file %q: %w", detailPath, err)
	}
	if err := pf.Commit(time.Time{}, overwrite); err != nil {
		if !overwrite && errors.Is(err, errDestinationExists) {
			return &jsonRefusalError{
				code:        10,
				reason:      reasonNeedsConfirmation,
				allowOption: "--overwrite",
				err:         fmt.Errorf("detail file %q already exists; pass --overwrite to replace it", detailPath),
			}
		}
		return fmt.Errorf("cannot finalize detail file %q: %w", detailPath, err)
	}
	return nil
}

func boundedSelectPreview(items []selectPreviewItem) ([]selectPreviewItem, bool) {
	if len(items) <= maxSelectInlineItems {
		return items, false
	}
	return items[:maxSelectInlineItems], true
}

func selectIncompleteErr(scan *selectScanResult) error {
	if scan != nil && len(scan.unreadable) > 0 {
		return scan.causes.classify(fmt.Errorf("select incomplete: %d folder(s) or entry(ies) could not be opened", len(scan.unreadable)))
	}
	return nil
}

// ---------------------------------------------------------------------------
// Action: delete
// ---------------------------------------------------------------------------

func runSelectDelete(o *selectOpts, scan *selectScanResult, detailPath string, hl *HistoryLogger) error {
	items := make([]expandedUndoItem, 0, len(scan.matched))
	byVol := make(map[string]int64)
	var protection wipeProtection // read once for all of them
	for _, entry := range scan.matched {
		abs := fsx.Under(scan.absRoot, filepath.FromSlash(entry.Path))
		if perr := protection.checkUndoProtectedPath(abs); perr != nil {
			return perr
		}
		info, serr := os.Lstat(abs)
		if serr != nil {
			return preRunError(fmt.Errorf("target %q is not accessible: %w", abs, serr))
		}
		if isInspectReparseLink(abs, info) {
			return &jsonRefusalError{
				code:   12,
				reason: reasonProtectedTarget,
				err:    fmt.Errorf("refusing reparse point %q (junction/symlink/mount point)", abs),
			}
		}
		volRoot, _ := volumeRootForUndoPath(abs)
		items = append(items, expandedUndoItem{
			Path:       abs,
			IsDir:      false,
			Size:       info.Size(),
			Mtime:      info.ModTime(),
			Mode:       uint32(info.Mode().Perm()),
			FileCount:  1,
			VolumeRoot: volRoot,
		})
		byVol[volRoot] += info.Size()
	}

	canUndo := !o.permanent
	preflightReason := ""
	if canUndo {
		ok, reason, perr := checkRecyclePreflight(byVol)
		if perr != nil {
			return perr
		}
		if !ok {
			canUndo = false
			preflightReason = reason
		}
	}

	if isDryRun() {
		storage := "recycle-bin"
		if !canUndo {
			storage = "none"
		}
		preview := make([]selectPreviewItem, 0, len(scan.matched))
		detailDoc := newSelectDetailDocument(scan, o, true)
		detailDoc.UndoStorage = storage
		for i, entry := range scan.matched {
			preview = append(preview, selectPreviewItem{
				Path:         items[i].Path,
				RelativePath: entry.Path,
				SizeBytes:    entry.SizeBytes,
				ModTime:      entry.ModTime,
				Action:       "delete",
			})
			detailDoc.Items = append(detailDoc.Items, selectDetailItem{
				Path:         items[i].Path,
				RelativePath: entry.Path,
				SizeBytes:    entry.SizeBytes,
				ModTime:      entry.ModTime,
				Status:       "planned",
			})
		}
		inlinePreview, previewTrunc := boundedSelectPreview(preview)
		runNumber("plannedFiles", int64(len(items)))
		runNumber("plannedBytes", scan.selectedBytes)
		runNumber("plannedFreeBytes", scan.selectedBytes)
		runNumber("deletedFiles", int64(0))
		runNumber("deletedBytes", int64(0))
		runNumber("freedBytes", int64(0))
		data := map[string]interface{}{
			"dryRun":               true,
			"undoFeasible":         canUndo,
			"undoStorage":          storage,
			"requiresConfirmation": !o.yes,
			"preview":              inlinePreview,
			"previewTotal":         len(preview),
			"previewTruncated":     previewTrunc,
		}
		if preflightReason != "" {
			data["undoReason"] = preflightReason
		}
		runSetData(data)
		if !canUndo && !o.permanent {
			runNext(outcomeNext{
				AllowOption: "--permanent",
				Hint:        preflightReason + "; pass --permanent to delete permanently without undo.",
			})
		}
		if detailPath != "" {
			if werr := writeSelectDetailFile(detailPath, o.overwrite, detailDoc); werr != nil {
				return werr
			}
			runDetailFile(detailPath)
		}
		fmt.Printf("Dry run (select delete): would delete %d file(s) (%s, storage=%s) from %s; nothing deleted.\n",
			len(items), formatBytesInt64(scan.selectedBytes), storage, scan.absRoot)
		return selectIncompleteErr(scan)
	}

	if !canUndo && !o.permanent {
		return &jsonRefusalError{
			code:        10,
			reason:      reasonCannotUndo,
			allowOption: "--permanent",
			err:         fmt.Errorf("%s; pass --permanent to delete permanently without undo", preflightReason),
		}
	}

	summary := fmt.Sprintf("Select delete: %d file(s) (%s) in %s", len(items), formatBytesInt64(scan.selectedBytes), scan.absRoot)
	if canUndo {
		summary += " -> Windows Recycle Bin (undoable)"
	} else {
		summary += " -> PERMANENT DELETE (cannot be undone)"
	}
	if err := confirmUndoableOp("deleting selected files", summary, o.yes); err != nil {
		return err
	}

	if isAtomicMode() {
		for _, it := range items {
			if perr := probeAtomicFileLock(it.Path, true); perr != nil {
				recordAtomicPreflightFailure(it.Path, perr)
				return perr
			}
		}
	}

	var deletedFiles, deletedBytes, failedFiles int64
	detailDoc := newSelectDetailDocument(scan, o, false)
	actionCauses := &causeKeeper{}

	if !canUndo {
		detailDoc.UndoStorage = "none"
		for i, it := range items {
			if runStopRequested() || guardTimeBudgetExpired() {
				detailDoc.Items = append(detailDoc.Items, selectDetailItem{
					Path: it.Path, RelativePath: scan.matched[i].Path, SizeBytes: it.Size, ModTime: scan.matched[i].ModTime,
					Status: "skipped", Reason: "stopped",
				})
				continue
			}
			if rerr := clearReadOnlyAndRemove(it.Path); rerr != nil {
				failedFiles++
				runItem("failed", it.Path, rerr.Error())
				actionCauses.keep(rerr)
				detailDoc.Items = append(detailDoc.Items, selectDetailItem{
					Path: it.Path, RelativePath: scan.matched[i].Path, SizeBytes: it.Size, ModTime: scan.matched[i].ModTime,
					Status: "failed", Reason: rerr.Error(),
				})
				continue
			}
			deletedFiles++
			deletedBytes += it.Size
			recordReceiptDeleted("deleted", it.Path, it.Size)
			detailDoc.Items = append(detailDoc.Items, selectDetailItem{
				Path: it.Path, RelativePath: scan.matched[i].Path, SizeBytes: it.Size, ModTime: scan.matched[i].ModTime,
				Status: "deleted",
			})
		}
		runNumber("deletedFiles", deletedFiles)
		runNumber("deletedBytes", deletedBytes)
		runNumber("freedBytes", deletedBytes)
		runNumber("failedFiles", failedFiles)
		runSetData(map[string]interface{}{
			"undoable":           false,
			"storage":            "none",
			"artifactsRemaining": failedFiles > 0,
		})
		if deletedFiles > 0 {
			runUndo(false, "none", 0)
		}
		if detailPath != "" {
			if werr := writeSelectDetailFile(detailPath, o.overwrite, detailDoc); werr != nil {
				return werr
			}
			runDetailFile(detailPath)
		}
		fmt.Printf("Deleted permanently (cannot be undone): %d of %d file(s) (%s)\n", deletedFiles, len(items), formatBytesInt64(deletedBytes))
		if guardTimeBudgetExpired() && !runStopRequested() {
			return guardBudgetErr(fmt.Sprintf("deleted %d of %d file(s)", deletedFiles, len(items)))
		}
		if runStopRequested() {
			return errRunStopped
		}
		if failedFiles > 0 {
			return actionCauses.classify(fmt.Errorf("select delete completed with %d failed file(s)", failedFiles))
		}
		return selectIncompleteErr(scan)
	}

	j, err := openUndoJournal(undoRunHeader{
		Operation:    "select-delete",
		Summary:      fmt.Sprintf("select %s (%d files)", scan.absRoot, len(items)),
		Undoable:     true,
		Storage:      "recycle-bin",
		PlannedFiles: int64(len(items)),
		PlannedBytes: scan.selectedBytes,
	})
	if err != nil {
		return fmt.Errorf("cannot open undo journal: %w", err)
	}
	detailDoc.RunID = j.runID
	detailDoc.UndoStorage = "recycle-bin"

	var firstErr error
	status := "completed"
	stopped := false
	for start := 0; start < len(items); start += recycleBatchWaveSize {
		if guardBudgetStop()() {
			stopped = true
			status = "stopped"
			for k := start; k < len(items); k++ {
				detailDoc.Items = append(detailDoc.Items, selectDetailItem{
					Path: items[k].Path, RelativePath: scan.matched[k].Path, SizeBytes: items[k].Size, ModTime: scan.matched[k].ModTime,
					Status: "skipped", Reason: "stopped",
				})
			}
			break
		}
		end := start + recycleBatchWaveSize
		if end > len(items) {
			end = len(items)
		}
		wave := items[start:end]
		intents := make([]undoJournalLine, len(wave))
		paths := make([]string, len(wave))
		for wi, it := range wave {
			intents[wi] = undoJournalLine{
				Seq:        start + wi + 1,
				Op:         undoOpDelete,
				Phase:      undoPhaseIntent,
				Src:        it.Path,
				IsDir:      false,
				Size:       it.Size,
				Mtime:      formatUndoTime(it.Mtime),
				Mode:       it.Mode,
				FileCount:  1,
				VolumeRoot: it.VolumeRoot,
			}
			paths[wi] = it.Path
		}
		if werr := j.recordEntries(intents); werr != nil {
			failedFiles++
			if firstErr == nil {
				firstErr = werr
			}
			actionCauses.keep(werr)
			detailDoc.Items = append(detailDoc.Items, selectDetailItem{
				Path: items[start].Path, RelativePath: scan.matched[start].Path, SizeBytes: items[start].Size, ModTime: scan.matched[start].ModTime,
				Status: "failed", Reason: werr.Error(),
			})
			status = moveStatusOnErr(deletedFiles)
			break
		}

		recs, rerrs := recyclePathsWithLockRetry(nil, paths)
		completions := make([]undoJournalLine, 0, len(wave))
		var waveAtomicFailed bool
		for wi, it := range wave {
			idx := start + wi
			seq := idx + 1
			if rerrs[wi] != nil {
				completions = append(completions, undoJournalLine{Seq: seq, Op: undoOpDelete, Phase: undoPhaseAborted})
				failedFiles++
				runItem("failed", it.Path, rerrs[wi].Error())
				actionCauses.keep(rerrs[wi])
				if firstErr == nil {
					firstErr = rerrs[wi]
				}
				detailDoc.Items = append(detailDoc.Items, selectDetailItem{
					Path: it.Path, RelativePath: scan.matched[idx].Path, SizeBytes: it.Size, ModTime: scan.matched[idx].ModTime,
					Status: "failed", Reason: rerrs[wi].Error(),
				})
				if isAtomicMode() {
					waveAtomicFailed = true
				}
				continue
			}
			completions = append(completions, undoJournalLine{
				Seq:         seq,
				Op:          undoOpDelete,
				Phase:       undoPhaseDone,
				VolumeRoot:  recs[wi].VolumeRoot,
				RecycleInfo: recs[wi].InfoPath,
				RecycleData: recs[wi].DataPath,
			})
			deletedFiles++
			deletedBytes += it.Size
			recordReceiptDeleted("deleted", it.Path, it.Size)
			detailDoc.Items = append(detailDoc.Items, selectDetailItem{
				Path: it.Path, RelativePath: scan.matched[idx].Path, SizeBytes: it.Size, ModTime: scan.matched[idx].ModTime,
				Status: "deleted",
			})
		}
		if werr := j.recordEntries(completions); werr != nil && firstErr == nil {
			firstErr = werr
			actionCauses.keep(werr)
		}
		if waveAtomicFailed {
			status = moveStatusOnErr(deletedFiles)
			for k := end; k < len(items); k++ {
				detailDoc.Items = append(detailDoc.Items, selectDetailItem{
					Path: items[k].Path, RelativePath: scan.matched[k].Path, SizeBytes: items[k].Size, ModTime: scan.matched[k].ModTime,
					Status: "skipped", Reason: "aborted (--atomic)",
				})
			}
			break
		}
	}

	if !stopped && failedFiles > 0 && status == "completed" {
		status = moveStatusOnErr(deletedFiles)
	}
	_ = j.closeFinish(status, deletedFiles, deletedBytes, deletedBytes)

	if isAtomicMode() && (firstErr != nil || stopped) {
		if deletedFiles > 0 {
			report := performAtomicRollback(j.runID)
			recordAtomicRollbackOutcome(report, j.runID, "recycle-bin")
			runNumber("runId", j.runID)
			runData("runId", j.runID)
			if report.RollbackClean {
				clearRunReceiptItems()
				runNumber("deletedFiles", int64(0))
				runNumber("deletedBytes", int64(0))
				runNumber("freedBytes", int64(0))
				runData("undoable", false)
				runData("storage", "none")
			} else {
				runNumber("deletedFiles", deletedFiles)
				runNumber("deletedBytes", deletedBytes)
				runNumber("freedBytes", deletedBytes)
				runData("undoable", true)
				runData("storage", "recycle-bin")
			}
		} else {
			runNumber("runId", j.runID)
			runNumber("deletedFiles", int64(0))
			runNumber("deletedBytes", int64(0))
			runNumber("freedBytes", int64(0))
			runData("runId", j.runID)
			runData("undoable", false)
			runData("storage", "none")
			recordAtomicRollbackOutcome(atomicRollbackReport{Enabled: true, RolledBack: false, RollbackClean: true}, 0, "none")
		}
		if detailPath != "" {
			if werr := writeSelectDetailFile(detailPath, o.overwrite, detailDoc); werr == nil {
				runDetailFile(detailPath)
			}
		}
		if firstErr != nil {
			return firstErr
		}
		if guardTimeBudgetExpired() && !runStopRequested() {
			return guardBudgetErr("stopped during atomic select delete; rolled back")
		}
		return errRunStopped
	}

	runNumber("runId", j.runID)
	runNumber("deletedFiles", deletedFiles)
	runNumber("deletedBytes", deletedBytes)
	runNumber("freedBytes", deletedBytes)
	runNumber("failedFiles", failedFiles)
	runSetData(map[string]interface{}{
		"runId":              j.runID,
		"undoable":           true,
		"storage":            "recycle-bin",
		"artifactsRemaining": failedFiles > 0 || stopped,
	})
	if deletedFiles > 0 {
		runUndo(true, "recycle-bin", j.runID)
		fmt.Printf("run %d: %d file(s) deleted (%s), can be undone while they are in the Recycle Bin\n",
			j.runID, deletedFiles, formatBytesInt64(deletedBytes))
	}
	if detailPath != "" {
		if werr := writeSelectDetailFile(detailPath, o.overwrite, detailDoc); werr != nil {
			return werr
		}
		runDetailFile(detailPath)
	}
	if stopped {
		if guardTimeBudgetExpired() && !runStopRequested() {
			return guardBudgetErr(fmt.Sprintf("deleted %d of %d file(s) under undo run %d", deletedFiles, len(items), j.runID))
		}
		return errRunStopped
	}
	if failedFiles == 0 {
		recordAtomicSuccess()
	} else {
		return actionCauses.classify(fmt.Errorf("select delete completed with %d failed file(s); %d deleted under undo run %d", failedFiles, deletedFiles, j.runID))
	}
	return selectIncompleteErr(scan)
}

// ---------------------------------------------------------------------------
// Action: move & copy
// ---------------------------------------------------------------------------

type selectTransferPlan struct {
	rel            string
	src            expandedUndoItem
	dst            string
	origDst        string
	sameVolume     bool
	dstExists      bool
	dstSize        int64
	dstMtime       time.Time
	dstMode        uint32
	dstVolRoot     string
	replace        bool
	renamed        bool
	conflictPolicy string
}

func resolveSelectTransferPlans(o *selectOpts, scan *selectScanResult) (dstRoot string, plans []selectTransferPlan, skippedIdentical, keptFiles, skippedOlder, skippedTie, conflicts int64, rbByVol map[string]int64, preview []selectPreviewItem, detailSkip []selectDetailItem, err error) {
	dstNorm, nerr := normalizeInspectTarget(o.dstDir)
	if nerr != nil {
		return "", nil, 0, 0, 0, 0, 0, nil, nil, nil, nerr
	}
	dstTrim := trimTrailingSeparators(dstNorm)
	if perr := checkUndoProtectedPath(dstTrim); perr != nil {
		return "", nil, 0, 0, 0, 0, 0, nil, nil, nil, perr
	}
	if dstInfo, derr := os.Lstat(dstTrim); derr == nil {
		if isInspectReparseLink(dstTrim, dstInfo) {
			return "", nil, 0, 0, 0, 0, 0, nil, nil, nil, &jsonRefusalError{
				code:   12,
				reason: reasonProtectedTarget,
				err:    fmt.Errorf("refusing destination reparse point %q", dstTrim),
			}
		}
		if !dstInfo.IsDir() {
			return "", nil, 0, 0, 0, 0, 0, nil, nil, nil, &jsonRefusalError{
				code:   10,
				reason: reasonConflict,
				err:    fmt.Errorf("destination %q is an existing file, expected a folder", dstTrim),
			}
		}
	}

	rbByVol = make(map[string]int64)
	reserved := make(map[string]bool)
	policy := o.policy

	var protection wipeProtection // read once for all of them
	for _, entry := range scan.matched {
		srcAbs := fsx.Under(scan.absRoot, filepath.FromSlash(entry.Path))
		if perr := protection.checkUndoProtectedPath(srcAbs); perr != nil {
			return "", nil, 0, 0, 0, 0, 0, nil, nil, nil, perr
		}
		sInfo, serr := os.Lstat(srcAbs)
		if serr != nil {
			return "", nil, 0, 0, 0, 0, 0, nil, nil, nil, preRunError(fmt.Errorf("source %q is not accessible: %w", srcAbs, serr))
		}
		if isInspectReparseLink(srcAbs, sInfo) {
			return "", nil, 0, 0, 0, 0, 0, nil, nil, nil, &jsonRefusalError{
				code:   12,
				reason: reasonProtectedTarget,
				err:    fmt.Errorf("refusing reparse point %q (junction/symlink/mount point)", srcAbs),
			}
		}

		var dstAbs string
		if o.flat {
			dstAbs = fsx.Child(dstTrim, filepath.Base(srcAbs))
		} else {
			dstAbs = fsx.Under(dstTrim, filepath.FromSlash(entry.Path))
		}
		if perr := protection.checkUndoProtectedPath(dstAbs); perr != nil {
			return "", nil, 0, 0, 0, 0, 0, nil, nil, nil, perr
		}
		if same, sameErr := sameFilePaths(srcAbs, dstAbs); sameErr == nil && same {
			return "", nil, 0, 0, 0, 0, 0, nil, nil, nil, exitClassf(10, "select %s: source %q and destination %q are the same path", o.action, srcAbs, dstAbs)
		}

		srcVol, _ := volumeRootForUndoPath(srcAbs)
		srcItem := expandedUndoItem{
			Path:       srcAbs,
			IsDir:      false,
			Size:       sInfo.Size(),
			Mtime:      sInfo.ModTime(),
			Mode:       uint32(sInfo.Mode().Perm()),
			FileCount:  1,
			VolumeRoot: srcVol,
		}
		sameVol := sameVolumePath(srcAbs, dstAbs)

		dstKey := strings.ToLower(filepath.Clean(dstAbs))
		di, dErr := os.Lstat(dstAbs)
		if dErr != nil && !errors.Is(dErr, os.ErrNotExist) {
			return "", nil, 0, 0, 0, 0, 0, nil, nil, nil, preRunError(fmt.Errorf("cannot inspect destination %q: %w", dstAbs, dErr))
		}
		dstExists := dErr == nil
		inRunCollision := reserved[dstKey]

		if dstExists || inRunCollision {
			if dstExists && (di.IsDir() || !di.Mode().IsRegular()) {
				switch policy {
				case ConflictFail:
					conflicts++
					runConflictItem("conflict", dstAbs, "", string(ConflictFail), "destination already exists (not a regular file)")
					return "", nil, 0, 0, 0, 0, 0, nil, nil, nil, conflictError(dstAbs, "destination is not a regular file")
				case ConflictRename:
					cand, rerr := conflictRenamePath(dstAbs, false, reserved)
					if rerr != nil {
						return "", nil, 0, 0, 0, 0, 0, nil, nil, nil, rerr
					}
					pl := selectTransferPlan{
						rel: entry.Path, src: srcItem, dst: cand, origDst: dstAbs,
						sameVolume: sameVol, renamed: true, conflictPolicy: string(ConflictRename),
					}
					plans = append(plans, pl)
					preview = append(preview, selectPreviewItem{
						Path: srcAbs, RelativePath: entry.Path, Destination: cand, SizeBytes: srcItem.Size, ModTime: entry.ModTime,
						Action: o.action, Policy: string(ConflictRename),
					})
					continue
				default:
					return "", nil, 0, 0, 0, 0, 0, nil, nil, nil, &jsonRefusalError{
						code:   10,
						reason: reasonConflict,
						err:    fmt.Errorf("cannot replace non-file destination %q", dstAbs),
					}
				}
			}

			if inRunCollision && policy != ConflictRename && policy != ConflictKeep && policy != ConflictFail {
				return "", nil, 0, 0, 0, 0, 0, nil, nil, nil, exitClassf(10, "multiple selected files map to %q under --flat; omit --flat or pass --on-conflict rename", dstAbs)
			}

			if o.action == "copy" && dstExists && !inRunCollision {
				exists, differs, _, cerr := copyReplaceNeedsUpdate(srcAbs, sInfo, dstAbs)
				if cerr != nil {
					return "", nil, 0, 0, 0, 0, 0, nil, nil, nil, cerr
				}
				if exists && !differs {
					skippedIdentical++
					detailSkip = append(detailSkip, selectDetailItem{
						Path: srcAbs, RelativePath: entry.Path, Destination: dstAbs, SizeBytes: srcItem.Size, ModTime: entry.ModTime,
						Status: "skipped", Reason: "identical",
					})
					continue
				}
			}

			effPolicy := policy
			if effPolicy == ConflictDefault {
				if isDryRun() {
					conflicts++
					runItem("conflict", dstAbs, "destination already exists (pass --replace or --on-conflict <mode>)")
					detailSkip = append(detailSkip, selectDetailItem{
						Path: srcAbs, RelativePath: entry.Path, Destination: dstAbs, SizeBytes: srcItem.Size, ModTime: entry.ModTime,
						Status: "conflict", Reason: "destination already exists",
					})
					continue
				}
				runConflictItem("conflict", dstAbs, "", string(ConflictFail), "destination already exists")
				return "", nil, 0, 0, 0, 0, 0, nil, nil, nil, &jsonRefusalError{
					code:        10,
					reason:      reasonConflict,
					allowOption: "--replace",
					err:         fmt.Errorf("destination %q already exists; pass --replace, --on-conflict <mode>, or omit --flat", dstAbs),
				}
			}

			switch effPolicy {
			case ConflictFail:
				conflicts++
				runConflictItem("conflict", dstAbs, "", string(ConflictFail), "destination already exists")
				if isDryRun() {
					detailSkip = append(detailSkip, selectDetailItem{
						Path: srcAbs, RelativePath: entry.Path, Destination: dstAbs, SizeBytes: srcItem.Size, ModTime: entry.ModTime,
						Status: "conflict", Reason: "destination already exists",
					})
					continue
				}
				return "", nil, 0, 0, 0, 0, 0, nil, nil, nil, conflictError(dstAbs, "")

			case ConflictKeep:
				keptFiles++
				runConflictItem("kept", dstAbs, "", string(ConflictKeep), "destination already exists; preserved existing destination")
				detailSkip = append(detailSkip, selectDetailItem{
					Path: srcAbs, RelativePath: entry.Path, Destination: dstAbs, SizeBytes: srcItem.Size, ModTime: entry.ModTime,
					Status: "kept", Reason: "destination already exists",
				})
				continue

			case ConflictRename:
				cand, rerr := conflictRenamePath(dstAbs, false, reserved)
				if rerr != nil {
					return "", nil, 0, 0, 0, 0, 0, nil, nil, nil, rerr
				}
				pl := selectTransferPlan{
					rel: entry.Path, src: srcItem, dst: cand, origDst: dstAbs,
					sameVolume: sameVol, renamed: true, conflictPolicy: string(ConflictRename),
				}
				plans = append(plans, pl)
				preview = append(preview, selectPreviewItem{
					Path: srcAbs, RelativePath: entry.Path, Destination: cand, SizeBytes: srcItem.Size, ModTime: entry.ModTime,
					Action: o.action, Policy: string(ConflictRename),
				})
				continue

			case ConflictNewer:
				if !dstExists {
					skippedTie++
					runConflictItem("skipped", dstAbs, "", string(ConflictNewer), "skipped-tie")
					detailSkip = append(detailSkip, selectDetailItem{
						Path: srcAbs, RelativePath: entry.Path, Destination: dstAbs, SizeBytes: srcItem.Size, ModTime: entry.ModTime,
						Status: "skipped", Reason: "skipped-tie",
					})
					continue
				}
				switch newerCompare(sInfo.ModTime(), di.ModTime()) {
				case newerSrcOlder:
					skippedOlder++
					runConflictItem("skipped", dstAbs, "", string(ConflictNewer), "skipped-older")
					detailSkip = append(detailSkip, selectDetailItem{
						Path: srcAbs, RelativePath: entry.Path, Destination: dstAbs, SizeBytes: srcItem.Size, ModTime: entry.ModTime,
						Status: "skipped", Reason: "skipped-older",
					})
					continue
				case newerTie:
					skippedTie++
					runConflictItem("skipped", dstAbs, "", string(ConflictNewer), "skipped-tie")
					detailSkip = append(detailSkip, selectDetailItem{
						Path: srcAbs, RelativePath: entry.Path, Destination: dstAbs, SizeBytes: srcItem.Size, ModTime: entry.ModTime,
						Status: "skipped", Reason: "skipped-tie",
					})
					continue
				}
				dstVol, _ := volumeRootForUndoPath(dstAbs)
				rbByVol[dstVol] += di.Size()
				reserved[dstKey] = true
				plans = append(plans, selectTransferPlan{
					rel: entry.Path, src: srcItem, dst: dstAbs, origDst: dstAbs,
					sameVolume: sameVol, dstExists: true, dstSize: di.Size(), dstMtime: di.ModTime(),
					dstMode: uint32(di.Mode().Perm()), dstVolRoot: dstVol, replace: true, conflictPolicy: string(ConflictNewer),
				})
				preview = append(preview, selectPreviewItem{
					Path: srcAbs, RelativePath: entry.Path, Destination: dstAbs, SizeBytes: srcItem.Size, ModTime: entry.ModTime,
					Action: "replace", Policy: string(ConflictNewer),
				})
				continue

			default: // ConflictReplace
				dstVol, _ := volumeRootForUndoPath(dstAbs)
				rbByVol[dstVol] += di.Size()
				reserved[dstKey] = true
				plans = append(plans, selectTransferPlan{
					rel: entry.Path, src: srcItem, dst: dstAbs, origDst: dstAbs,
					sameVolume: sameVol, dstExists: true, dstSize: di.Size(), dstMtime: di.ModTime(),
					dstMode: uint32(di.Mode().Perm()), dstVolRoot: dstVol, replace: true, conflictPolicy: string(ConflictReplace),
				})
				preview = append(preview, selectPreviewItem{
					Path: srcAbs, RelativePath: entry.Path, Destination: dstAbs, SizeBytes: srcItem.Size, ModTime: entry.ModTime,
					Action: "replace", Policy: string(ConflictReplace),
				})
				continue
			}
		}

		reserved[dstKey] = true
		plans = append(plans, selectTransferPlan{
			rel: entry.Path, src: srcItem, dst: dstAbs, origDst: dstAbs, sameVolume: sameVol,
		})
		preview = append(preview, selectPreviewItem{
			Path: srcAbs, RelativePath: entry.Path, Destination: dstAbs, SizeBytes: srcItem.Size, ModTime: entry.ModTime,
			Action: o.action,
		})
	}

	return dstTrim, plans, skippedIdentical, keptFiles, skippedOlder, skippedTie, conflicts, rbByVol, preview, detailSkip, nil
}

func selectLeftFiles(detailSkip []selectDetailItem) ([]leftFile, int64) {
	var left []leftFile
	var leftBytes int64
	for _, d := range detailSkip {
		if d.Status != "skipped" && d.Status != "kept" {
			continue
		}
		left = append(left, leftFile{path: d.Path, size: d.SizeBytes})
		leftBytes += d.SizeBytes
	}
	return left, leftBytes
}

func runSelectMove(o *selectOpts, scan *selectScanResult, detailPath string, hl *HistoryLogger) error {
	dstRoot, plans, _, keptFiles, skippedOlder, skippedTie, conflicts, rbByVol, preview, detailSkip, err := resolveSelectTransferPlans(o, scan)
	if err != nil {
		return err
	}

	var plannedBytes int64
	var anyCross, anyReplace bool
	for _, pl := range plans {
		plannedBytes += pl.src.Size
		if !pl.sameVolume {
			anyCross = true
		}
		if pl.replace {
			anyReplace = true
		}
	}

	canUndo := !o.permanent
	undoReason := ""
	if len(rbByVol) > 0 && canUndo {
		ok, reason, perr := checkRecyclePreflight(rbByVol)
		if perr != nil {
			return perr
		}
		if !ok {
			canUndo = false
			undoReason = reason
		}
	}
	storage := "in-place"
	if (anyCross || anyReplace) && !canUndo {
		storage = "none"
	} else if anyReplace {
		storage = "recycle-bin"
	}

	if isDryRun() {
		inlinePreview, previewTrunc := boundedSelectPreview(preview)
		runNumber("plannedFiles", int64(len(plans)))
		runNumber("plannedBytes", plannedBytes)
		runNumber("plannedTransferBytes", plannedBytes)
		runNumber("conflicts", conflicts)
		runNumber("movedFiles", int64(0))
		runNumber("movedBytes", int64(0))
		if keptFiles > 0 {
			runNumber("keptFiles", keptFiles)
		}
		if skippedOlder > 0 {
			runNumber("skippedOlderFiles", skippedOlder)
		}
		if skippedTie > 0 {
			runNumber("skippedTieFiles", skippedTie)
		}
		data := map[string]interface{}{
			"dryRun":               true,
			"destination":          dstRoot,
			"conflicts":            conflicts,
			"undoFeasible":         storage != "none",
			"undoStorage":          storage,
			"requiresConfirmation": len(plans) > 0 && !o.yes,
			"preview":              inlinePreview,
			"previewTotal":         len(preview),
			"previewTruncated":     previewTrunc,
		}
		if o.policy != ConflictDefault {
			data["conflictPolicy"] = string(o.policy)
		}
		if undoReason != "" {
			data["undoReason"] = undoReason
		}
		runSetData(data)
		if detailPath != "" {
			doc := newSelectDetailDocument(scan, o, true)
			doc.UndoStorage = storage
			doc.Items = append(doc.Items, detailSkip...)
			for _, p := range preview {
				doc.Items = append(doc.Items, selectDetailItem{
					Path: p.Path, RelativePath: p.RelativePath, Destination: p.Destination,
					SizeBytes: p.SizeBytes, ModTime: p.ModTime, Status: "planned",
				})
			}
			if werr := writeSelectDetailFile(detailPath, o.overwrite, doc); werr != nil {
				return werr
			}
			runDetailFile(detailPath)
		}
		fmt.Printf("Dry run (select move): would move %d file(s) (%s) -> %s, conflicts %d (storage=%s); nothing moved.\n",
			len(plans), formatBytesInt64(plannedBytes), dstRoot, conflicts, storage)
		return selectIncompleteErr(scan)
	}

	if len(plans) == 0 {
		runNumber("movedFiles", int64(0))
		runNumber("movedBytes", int64(0))
		if keptFiles > 0 {
			runNumber("keptFiles", keptFiles)
		}
		if skippedOlder > 0 {
			runNumber("skippedOlderFiles", skippedOlder)
		}
		if skippedTie > 0 {
			runNumber("skippedTieFiles", skippedTie)
		}
		runSetData(map[string]interface{}{
			"destination": dstRoot,
			"undoable":    false,
			"storage":     "none",
		})
		if detailPath != "" {
			doc := newSelectDetailDocument(scan, o, false)
			doc.Items = append(doc.Items, detailSkip...)
			if werr := writeSelectDetailFile(detailPath, o.overwrite, doc); werr != nil {
				return werr
			}
			runDetailFile(detailPath)
		}
		recordAtomicSuccess()
		left, leftBytes := selectLeftFiles(detailSkip)
		job, _ := openPolicyJob("select move", scan.absRoot, left)
		job.Finish(copyJobCounts{skipped: int64(len(left)), skippedBytes: leftBytes})
		fmt.Printf("Nothing moved (%d kept, %d older skipped, %d equal-mtime tie skipped).\n", keptFiles, skippedOlder, skippedTie)
		return selectIncompleteErr(scan)
	}

	if !canUndo && !o.permanent {
		return &jsonRefusalError{
			code:        10,
			reason:      reasonCannotUndo,
			allowOption: "--permanent",
			err:         fmt.Errorf("%s; pass --permanent to move without Recycle Bin protection", undoReason),
		}
	}

	summary := fmt.Sprintf("Select move: %d file(s) (%s) from %s -> %s", len(plans), formatBytesInt64(plannedBytes), scan.absRoot, dstRoot)
	if storage == "none" {
		summary += " (permanent overwrite/cross-drive delete)"
	} else {
		summary += " (undoable)"
	}
	if err := confirmUndoableOp("moving selected files", summary, o.yes); err != nil {
		return err
	}

	if isAtomicMode() {
		destSpace := make(map[string]int64)
		for _, pl := range plans {
			if perr := probeAtomicFileLock(pl.src.Path, true); perr != nil {
				recordAtomicPreflightFailure(pl.src.Path, perr)
				return perr
			}
			if pl.replace {
				if perr := probeAtomicFileLock(pl.dst, true); perr != nil {
					recordAtomicPreflightFailure(pl.dst, perr)
					return perr
				}
			}
			if !pl.sameVolume {
				destSpace[filepath.Dir(pl.dst)] += pl.src.Size
			}
		}
		if serr := checkAtomicDestSpace(destSpace); serr != nil {
			recordAtomicPreflightFailure(dstRoot, serr)
			return serr
		}
	}

	undoableRun := storage != "none"
	j, err := openUndoJournal(undoRunHeader{
		Operation:    "select-move",
		Summary:      fmt.Sprintf("select %s -> %s", scan.absRoot, dstRoot),
		Undoable:     undoableRun,
		Storage:      storage,
		PlannedFiles: int64(len(plans)),
		PlannedBytes: plannedBytes,
	})
	if err != nil {
		return fmt.Errorf("cannot open undo journal: %w", err)
	}

	detailDoc := newSelectDetailDocument(scan, o, false)
	detailDoc.RunID = j.runID
	detailDoc.UndoStorage = storage
	detailDoc.Items = append(detailDoc.Items, detailSkip...)

	var movedFiles, movedBytes, displacedBytes, replacedFiles, renamedFiles, failedFiles int64
	var firstErr error
	status := "completed"
	stopped := false
	nextSeq := 0
	seenCreatedDirs := make(map[string]bool)
	actionCauses := &causeKeeper{}

	// FILEDO-1770: `progress` stream with per-file entries (CLI-EVENT-STREAM rule 20).
	left, leftBytes := selectLeftFiles(detailSkip)
	job, listed := openPolicyJob("select move", scan.absRoot, left)
	progressCounts := func() copyJobCounts {
		return copyJobCounts{
			done: movedFiles, doneBytes: movedBytes,
			total: int64(len(plans)), totalBytes: plannedBytes,
			skipped: int64(len(left)), skippedBytes: leftBytes,
		}
	}
	job.Step(progressCounts, true)

	for i, pl := range plans {
		if guardBudgetStop()() {
			stopped = true
			status = "stopped"
			for k := i; k < len(plans); k++ {
				listed.ended(plans[k].src.Path, "skipped", plans[k].src.Size)
				detailDoc.Items = append(detailDoc.Items, selectDetailItem{
					Path: plans[k].src.Path, RelativePath: plans[k].rel, Destination: plans[k].dst,
					SizeBytes: plans[k].src.Size, ModTime: formatUndoTime(plans[k].src.Mtime), Status: "skipped", Reason: "stopped",
				})
			}
			break
		}

		parent := filepath.Dir(pl.dst)
		var missing []string
		if undoableRun || isAtomicMode() {
			missing = missingDirsTopDown(parent)
		}
		if merr := makeFolder(parent); merr != nil {
			failedFiles++
			listed.ended(pl.src.Path, "failed", pl.src.Size)
			job.Step(progressCounts, true)
			runItem("failed", pl.src.Path, merr.Error())
			actionCauses.keep(merr)
			if firstErr == nil {
				firstErr = merr
			}
			detailDoc.Items = append(detailDoc.Items, selectDetailItem{
				Path: pl.src.Path, RelativePath: pl.rel, Destination: pl.dst,
				SizeBytes: pl.src.Size, Status: "failed", Reason: merr.Error(),
			})
			if isAtomicMode() {
				status = moveStatusOnErr(movedFiles)
				break
			}
			continue
		}
		for _, d := range missing {
			dk := strings.ToLower(filepath.Clean(d))
			if seenCreatedDirs[dk] {
				continue
			}
			seenCreatedDirs[dk] = true
			nextSeq++
			_ = j.recordEntry(undoJournalLine{
				Kind:  undoJournalEntry,
				Seq:   nextSeq,
				Op:    undoOpCreateDir,
				Phase: undoPhaseDone,
				Dst:   d,
				IsDir: true,
			})
		}

		nextSeq++
		seq := nextSeq
		var itemErr error
		var pf *fileProgress
		fileSize := pl.src.Size
		endFile := func(state string) {
			if pf != nil {
				pf.end(state, fileSize)
				pf = nil
			} else {
				listed.ended(pl.src.Path, state, fileSize)
			}
		}

		if pl.sameVolume && !pl.replace {
			_ = j.recordEntry(undoJournalLine{
				Seq: seq, Op: undoOpMove, Phase: undoPhaseIntent,
				Src: pl.src.Path, Dst: pl.dst, Size: pl.src.Size,
				Mtime: formatUndoTime(pl.src.Mtime), Mode: pl.src.Mode, FileCount: 1,
			})
			var preHash [32]byte
			var preSz int64
			if isVerifiedMode() {
				preHash, preSz, itemErr = hashFileBufferedSHA256(context.Background(), pl.src.Path)
			}
			if itemErr == nil {
				itemErr = renameNoReplaceWithLockRetry(nil, pl.src.Path, pl.dst)
			}
			if itemErr == nil && isVerifiedMode() {
				itemErr = verifyWrittenFile(context.Background(), pl.dst, preHash, preSz)
			}
			if itemErr != nil {
				_ = j.recordEntry(undoJournalLine{Seq: seq, Op: undoOpMove, Phase: undoPhaseAborted})
			} else {
				_ = j.recordEntry(undoJournalLine{Seq: seq, Op: undoOpMove, Phase: undoPhaseDone})
				if isReceiptEnabled() {
					if isVerifiedMode() {
						recordReceiptFile("moved", pl.src.Path, pl.dst, preSz, hex.EncodeToString(preHash[:]), true)
					} else {
						recordReceiptFileFromDisk("moved", pl.src.Path, pl.dst, false)
					}
				}
			}
		} else if pl.sameVolume && pl.replace {
			_ = j.recordEntry(undoJournalLine{
				Seq: seq, Op: undoOpMoveReplace, Phase: undoPhaseIntent,
				Src: pl.src.Path, Dst: pl.dst, Size: pl.src.Size,
				Mtime: formatUndoTime(pl.src.Mtime), Mode: pl.src.Mode, FileCount: 1,
				DstVolumeRoot: pl.dstVolRoot,
			})
			// The source is read before the destination is touched, and without undo
			// the rename itself replaces the old file (FILEDO-1081).
			var preHash [32]byte
			var preSz int64
			if isVerifiedMode() {
				preHash, preSz, itemErr = hashFileBufferedSHA256(context.Background(), pl.src.Path)
				if itemErr != nil {
					_ = j.recordEntry(undoJournalLine{Seq: seq, Op: undoOpMoveReplace, Phase: undoPhaseAborted})
				}
			}
			var rec recycleRecord
			if itemErr == nil && canUndo {
				rec, itemErr = recycleWithLockRetry(nil, pl.dst)
				if itemErr != nil {
					_ = j.recordEntry(undoJournalLine{Seq: seq, Op: undoOpMoveReplace, Phase: undoPhaseAborted})
				} else {
					_ = j.recordEntry(undoJournalLine{
						Seq: seq, Op: undoOpMoveReplace, Phase: undoPhaseRecycled,
						DstVolumeRoot: rec.VolumeRoot, DstRecycleInfo: rec.InfoPath, DstRecycleData: rec.DataPath,
					})
					displacedBytes += pl.dstSize
				}
			}
			if itemErr == nil {
				if canUndo {
					if itemErr = renameNoReplaceWithLockRetry(nil, pl.src.Path, pl.dst); itemErr != nil && restoreDisplaced(rec, pl.dst) {
						displacedBytes -= pl.dstSize
						_ = j.recordEntry(undoJournalLine{Seq: seq, Op: undoOpMoveReplace, Phase: undoPhaseAborted})
					}
				} else {
					itemErr = placeReplacing(pl.dst, func() error {
						return renameReplaceWithLockRetry(nil, pl.src.Path, pl.dst)
					})
					if itemErr != nil {
						_ = j.recordEntry(undoJournalLine{Seq: seq, Op: undoOpMoveReplace, Phase: undoPhaseAborted})
					}
				}
			}
			if itemErr == nil && isVerifiedMode() {
				itemErr = verifyWrittenFile(context.Background(), pl.dst, preHash, preSz)
			}
			if itemErr == nil {
				_ = j.recordEntry(undoJournalLine{Seq: seq, Op: undoOpMoveReplace, Phase: undoPhaseDone})
				if isReceiptEnabled() {
					if isVerifiedMode() {
						recordReceiptFile("moved", pl.src.Path, pl.dst, preSz, hex.EncodeToString(preHash[:]), true)
					} else {
						recordReceiptFileFromDisk("moved", pl.src.Path, pl.dst, false)
					}
				}
			}
		} else {
			srcInfo, lerr := os.Lstat(pl.src.Path)
			if lerr != nil {
				itemErr = lerr
			} else {
				fileSize = srcInfo.Size()
				pf = listed.start(pl.src.Path, fileSize)
				stageLogged := false
				partial, shaHex, sterr := copyFileStageOwned(pl.src.Path, pl.dst, srcInfo, func(partialPath string) {
					stageLogged = true
					_ = j.recordCompletions([]undoJournalLine{{
						Seq: seq, Op: undoOpMoveCross, Phase: undoPhaseIntent,
						Src: pl.src.Path, Dst: pl.dst, PartialPath: partialPath, FileCount: 1,
					}})
				}, listed.onBytes(pf))
				if sterr == nil && canUndo {
					if shaHex, sterr = proveStagedCopy(partial, pl.src.Path, shaHex, srcInfo, false); sterr != nil {
						partial.Abort()
					}
				}
				if sterr != nil {
					if stageLogged {
						_ = j.recordCompletions([]undoJournalLine{{Seq: seq, Op: undoOpMoveCross, Phase: undoPhaseAborted}})
					}
					itemErr = sterr
				} else {
					_ = j.recordEntry(undoJournalLine{
						Seq: seq, Op: undoOpMoveCross, Phase: undoPhaseIntent,
						Src: pl.src.Path, Dst: pl.dst, Size: pl.src.Size,
						Mtime: formatUndoTime(pl.src.Mtime), Mode: pl.src.Mode, FileCount: 1,
						VolumeRoot: pl.src.VolumeRoot, DstVolumeRoot: pl.dstVolRoot, CopyBack: canUndo,
						PartialPath: partial.PartialPath(),
					})
					var rec recycleRecord
					if pl.replace && canUndo {
						var rerr error
						rec, rerr = recycleWithLockRetry(nil, pl.dst)
						if rerr != nil {
							partial.Abort()
							_ = j.recordEntry(undoJournalLine{Seq: seq, Op: undoOpMoveCross, Phase: undoPhaseAborted})
							itemErr = rerr
						} else {
							_ = j.recordEntry(undoJournalLine{
								Seq: seq, Op: undoOpMoveCross, Phase: undoPhaseRecycled,
								DstVolumeRoot: rec.VolumeRoot, DstRecycleInfo: rec.InfoPath, DstRecycleData: rec.DataPath,
							})
							displacedBytes += pl.dstSize
						}
					}
					if itemErr == nil {
						// Without undo the commit itself replaces the old file (FILEDO-1081).
						replace := pl.replace && !canUndo
						commit := func() error {
							return commitPartialWithLockRetry(nil, partial, pl.dst, fsx.ModTimeOf(srcInfo), replace, nil)
						}
						var cerr error
						if replace {
							cerr = placeReplacing(pl.dst, commit)
						} else {
							cerr = commit()
						}
						if cerr != nil {
							itemErr = cerr
							if restoreDisplaced(rec, pl.dst) {
								displacedBytes -= pl.dstSize
								_ = j.recordEntry(undoJournalLine{Seq: seq, Op: undoOpMoveCross, Phase: undoPhaseAborted})
							}
						} else {
							if srcInfo.Mode().Perm()&0o200 == 0 {
								_ = os.Chmod(pl.dst, srcInfo.Mode().Perm())
							}
							werr := j.recordEntry(undoJournalLine{
								Seq: seq, Op: undoOpMoveCross, Phase: undoPhaseCopied,
								NewSize: srcInfo.Size(), NewMtime: formatUndoTime(srcInfo.ModTime()), NewSha256: shaHex,
							})
							if !canUndo {
								clearReadOnlyIfNeeded(pl.src.Path)
								itemErr = removeWithLockRetry(nil, pl.src.Path)
							} else if itemErr = werr; itemErr == nil {
								itemErr = deleteMovedOriginal(pl.src.Path, pl.dst, srcInfo)
							}
							if itemErr == nil {
								_ = j.recordEntry(undoJournalLine{Seq: seq, Op: undoOpMoveCross, Phase: undoPhaseDone})
							}
							if itemErr == nil && isReceiptEnabled() {
								recordReceiptFile("moved", pl.src.Path, pl.dst, srcInfo.Size(), shaHex, isVerifiedMode())
							}
						}
					}
				}
			}
		}

		if itemErr != nil {
			failedFiles++
			endFile("failed")
			job.Step(progressCounts, true)
			runItem("failed", pl.src.Path, itemErr.Error())
			actionCauses.keep(itemErr)
			if firstErr == nil {
				firstErr = itemErr
			}
			detailDoc.Items = append(detailDoc.Items, selectDetailItem{
				Path: pl.src.Path, RelativePath: pl.rel, Destination: pl.dst,
				SizeBytes: pl.src.Size, Status: "failed", Reason: itemErr.Error(),
			})
			if isAtomicMode() {
				status = moveStatusOnErr(movedFiles)
				break
			}
			continue
		}

		movedFiles++
		movedBytes += pl.src.Size
		endFile("done")
		job.Step(progressCounts, true)
		if pl.renamed {
			renamedFiles++
			runConflictItem("renamed", pl.origDst, pl.dst, string(ConflictRename), "destination existed; moved to numbered path")
		} else if pl.replace {
			replacedFiles++
			runConflictItem("replaced", pl.dst, "", pl.conflictPolicy, "replaced existing destination")
		}
		detailDoc.Items = append(detailDoc.Items, selectDetailItem{
			Path: pl.src.Path, RelativePath: pl.rel, Destination: pl.dst,
			SizeBytes: pl.src.Size, Status: "moved",
		})
	}

	if !stopped && failedFiles > 0 && status == "completed" {
		status = moveStatusOnErr(movedFiles)
	}
	job.Finish(progressCounts())
	_ = j.closeFinish(status, movedFiles, movedBytes, displacedBytes)

	if isAtomicMode() && (firstErr != nil || stopped) {
		if nextSeq > 0 {
			report := performAtomicRollback(j.runID)
			recordAtomicRollbackOutcome(report, j.runID, storage)
			runNumber("runId", j.runID)
			runData("runId", j.runID)
			if report.RollbackClean {
				clearRunReceiptItems()
				runNumber("movedFiles", int64(0))
				runNumber("movedBytes", int64(0))
				runData("undoable", false)
				runData("storage", "none")
			} else {
				runNumber("movedFiles", movedFiles)
				runNumber("movedBytes", movedBytes)
				runData("undoable", undoableRun)
				runData("storage", storage)
			}
		} else {
			runNumber("runId", j.runID)
			runNumber("movedFiles", int64(0))
			runNumber("movedBytes", int64(0))
			runData("runId", j.runID)
			runData("undoable", false)
			runData("storage", "none")
			recordAtomicRollbackOutcome(atomicRollbackReport{Enabled: true, RolledBack: false, RollbackClean: true}, 0, "none")
		}
		if detailPath != "" {
			if werr := writeSelectDetailFile(detailPath, o.overwrite, detailDoc); werr == nil {
				runDetailFile(detailPath)
			}
		}
		if firstErr != nil {
			return firstErr
		}
		if guardTimeBudgetExpired() && !runStopRequested() {
			return guardBudgetErr("stopped during atomic select move; rolled back")
		}
		return errRunStopped
	}

	runNumber("runId", j.runID)
	runNumber("movedFiles", movedFiles)
	runNumber("movedBytes", movedBytes)
	runNumber("failedFiles", failedFiles)
	if replacedFiles > 0 {
		runNumber("replacedFiles", replacedFiles)
	}
	if renamedFiles > 0 {
		runNumber("renamedFiles", renamedFiles)
	}
	if keptFiles > 0 {
		runNumber("keptFiles", keptFiles)
	}
	if skippedOlder > 0 {
		runNumber("skippedOlderFiles", skippedOlder)
	}
	if skippedTie > 0 {
		runNumber("skippedTieFiles", skippedTie)
	}
	runSetData(map[string]interface{}{
		"runId":              j.runID,
		"destination":        dstRoot,
		"undoable":           undoableRun,
		"storage":            storage,
		"artifactsRemaining": failedFiles > 0 || stopped,
	})
	if movedFiles > 0 {
		runArtifact("destination", dstRoot)
		runUndo(undoableRun, storage, j.runID)
		if undoableRun {
			fmt.Printf("run %d: %d file(s) moved (%s) -> %s, can be undone with: filedo undo %d\n",
				j.runID, movedFiles, formatBytesInt64(movedBytes), dstRoot, j.runID)
		} else {
			fmt.Printf("Moved (permanent, cannot be undone): %d file(s) (%s) -> %s\n",
				movedFiles, formatBytesInt64(movedBytes), dstRoot)
		}
	}
	if detailPath != "" {
		if werr := writeSelectDetailFile(detailPath, o.overwrite, detailDoc); werr != nil {
			return werr
		}
		runDetailFile(detailPath)
	}
	if stopped {
		if guardTimeBudgetExpired() && !runStopRequested() {
			return guardBudgetErr(fmt.Sprintf("moved %d of %d file(s)", movedFiles, len(plans)))
		}
		return errRunStopped
	}
	if failedFiles == 0 {
		recordAtomicSuccess()
	} else {
		return actionCauses.classify(fmt.Errorf("select move completed with %d failed file(s); %d moved under undo run %d", failedFiles, movedFiles, j.runID))
	}
	return selectIncompleteErr(scan)
}

func runSelectCopy(o *selectOpts, scan *selectScanResult, detailPath string, hl *HistoryLogger) error {
	dstRoot, plans, skippedIdentical, keptFiles, skippedOlder, skippedTie, conflicts, rbByVol, preview, detailSkip, err := resolveSelectTransferPlans(o, scan)
	if err != nil {
		return err
	}

	var plannedBytes, plannedReplaceCount int64
	for _, pl := range plans {
		plannedBytes += pl.src.Size
		if pl.replace {
			plannedReplaceCount++
		}
	}

	canUndo := !o.permanent
	undoReason := ""
	if len(rbByVol) > 0 && canUndo {
		ok, reason, perr := checkRecyclePreflight(rbByVol)
		if perr != nil {
			return perr
		}
		if !ok {
			canUndo = false
			undoReason = reason
		}
	}
	storage := "in-place"
	if !canUndo {
		storage = "none"
	} else if plannedReplaceCount > 0 {
		storage = "recycle-bin"
	}

	if isDryRun() {
		inlinePreview, previewTrunc := boundedSelectPreview(preview)
		runNumber("plannedFiles", int64(len(plans)))
		runNumber("plannedBytes", plannedBytes)
		runNumber("plannedTransferBytes", plannedBytes)
		runNumber("conflicts", conflicts)
		runNumber("copiedFiles", int64(0))
		runNumber("copiedBytes", int64(0))
		if skippedIdentical > 0 {
			runNumber("alreadyThereFiles", skippedIdentical)
		}
		data := map[string]interface{}{
			"dryRun":               true,
			"destination":          dstRoot,
			"conflicts":            conflicts,
			"undoFeasible":         canUndo,
			"undoStorage":          storage,
			"requiresConfirmation": plannedReplaceCount > 0 && !o.yes,
			"preview":              inlinePreview,
			"previewTotal":         len(preview),
			"previewTruncated":     previewTrunc,
		}
		if o.policy != ConflictDefault {
			data["conflictPolicy"] = string(o.policy)
		}
		if undoReason != "" {
			data["undoReason"] = undoReason
		}
		runSetData(data)
		if detailPath != "" {
			doc := newSelectDetailDocument(scan, o, true)
			doc.UndoStorage = storage
			doc.Items = append(doc.Items, detailSkip...)
			for _, p := range preview {
				doc.Items = append(doc.Items, selectDetailItem{
					Path: p.Path, RelativePath: p.RelativePath, Destination: p.Destination,
					SizeBytes: p.SizeBytes, ModTime: p.ModTime, Status: "planned",
				})
			}
			if werr := writeSelectDetailFile(detailPath, o.overwrite, doc); werr != nil {
				return werr
			}
			runDetailFile(detailPath)
		}
		fmt.Printf("Dry run (select copy): would copy %d file(s) (%s) -> %s, conflicts %d (storage=%s); nothing copied.\n",
			len(plans), formatBytesInt64(plannedBytes), dstRoot, conflicts, storage)
		return selectIncompleteErr(scan)
	}

	if len(plans) == 0 {
		runNumber("copiedFiles", int64(0))
		runNumber("copiedBytes", int64(0))
		runNumber("alreadyThereFiles", skippedIdentical)
		if keptFiles > 0 {
			runNumber("keptFiles", keptFiles)
		}
		if skippedOlder > 0 {
			runNumber("skippedOlderFiles", skippedOlder)
		}
		if skippedTie > 0 {
			runNumber("skippedTieFiles", skippedTie)
		}
		runSetData(map[string]interface{}{
			"destination": dstRoot,
			"undoable":    false,
			"storage":     "none",
		})
		if detailPath != "" {
			doc := newSelectDetailDocument(scan, o, false)
			doc.Items = append(doc.Items, detailSkip...)
			if werr := writeSelectDetailFile(detailPath, o.overwrite, doc); werr != nil {
				return werr
			}
			runDetailFile(detailPath)
		}
		recordAtomicSuccess()
		left, leftBytes := selectLeftFiles(detailSkip)
		job, _ := openPolicyJob("select copy", scan.absRoot, left)
		job.Finish(copyJobCounts{skipped: int64(len(left)), skippedBytes: leftBytes})
		fmt.Printf("Nothing copied (%d identical, %d kept, %d older skipped, %d equal-mtime tie skipped).\n",
			skippedIdentical, keptFiles, skippedOlder, skippedTie)
		return selectIncompleteErr(scan)
	}

	if len(rbByVol) > 0 && !canUndo && !o.permanent {
		return &jsonRefusalError{
			code:        10,
			reason:      reasonCannotUndo,
			allowOption: "--permanent",
			err:         fmt.Errorf("%s; pass --permanent to replace without keeping previous versions", undoReason),
		}
	}

	if plannedReplaceCount > 0 {
		summary := fmt.Sprintf("Select copy: %d file(s) (%s, %d replacement(s)) from %s -> %s",
			len(plans), formatBytesInt64(plannedBytes), plannedReplaceCount, scan.absRoot, dstRoot)
		if canUndo {
			summary += " (overwritten versions -> Recycle Bin)"
		} else {
			summary += " (PERMANENT overwrite)"
		}
		if err := confirmUndoableOp("replacing existing destination files", summary, o.yes); err != nil {
			return err
		}
	}

	if isAtomicMode() {
		destSpace := make(map[string]int64)
		for _, pl := range plans {
			if perr := probeAtomicFileLock(pl.src.Path, false); perr != nil {
				recordAtomicPreflightFailure(pl.src.Path, perr)
				return perr
			}
			if pl.replace {
				if perr := probeAtomicFileLock(pl.dst, true); perr != nil {
					recordAtomicPreflightFailure(pl.dst, perr)
					return perr
				}
			}
			destSpace[filepath.Dir(pl.dst)] += pl.src.Size
		}
		if serr := checkAtomicDestSpace(destSpace); serr != nil {
			recordAtomicPreflightFailure(dstRoot, serr)
			return serr
		}
	}

	j, err := openUndoJournal(undoRunHeader{
		Operation:    "select-copy",
		Summary:      fmt.Sprintf("select %s -> %s", scan.absRoot, dstRoot),
		Undoable:     canUndo,
		Storage:      storage,
		PlannedFiles: int64(len(plans)),
		PlannedBytes: plannedBytes,
	})
	if err != nil {
		return fmt.Errorf("cannot open undo journal: %w", err)
	}

	detailDoc := newSelectDetailDocument(scan, o, false)
	detailDoc.RunID = j.runID
	detailDoc.UndoStorage = storage
	detailDoc.Items = append(detailDoc.Items, detailSkip...)

	var copiedFiles, replacedFiles, renamedFiles, copiedBytes, displacedBytes, failedFiles int64
	var firstErr error
	status := "completed"
	stopped := false
	nextSeq := 0
	seenCreatedDirs := make(map[string]bool)
	actionCauses := &causeKeeper{}

	// FILEDO-1770: `progress` stream with per-file entries (CLI-EVENT-STREAM rule 20).
	left, leftBytes := selectLeftFiles(detailSkip)
	job, listed := openPolicyJob("select copy", scan.absRoot, left)
	progressCounts := func() copyJobCounts {
		return copyJobCounts{
			done: copiedFiles, doneBytes: copiedBytes,
			total: int64(len(plans)), totalBytes: plannedBytes,
			skipped: int64(len(left)), skippedBytes: leftBytes,
		}
	}
	job.Step(progressCounts, true)

	for i, pl := range plans {
		if guardBudgetStop()() {
			stopped = true
			status = "stopped"
			for k := i; k < len(plans); k++ {
				listed.ended(plans[k].src.Path, "skipped", plans[k].src.Size)
				detailDoc.Items = append(detailDoc.Items, selectDetailItem{
					Path: plans[k].src.Path, RelativePath: plans[k].rel, Destination: plans[k].dst,
					SizeBytes: plans[k].src.Size, Status: "skipped", Reason: "stopped",
				})
			}
			break
		}

		parent := filepath.Dir(pl.dst)
		var missing []string
		if canUndo || isAtomicMode() {
			missing = missingDirsTopDown(parent)
		}
		if merr := makeFolder(parent); merr != nil {
			failedFiles++
			listed.ended(pl.src.Path, "failed", pl.src.Size)
			job.Step(progressCounts, true)
			runItem("failed", pl.dst, merr.Error())
			actionCauses.keep(merr)
			if firstErr == nil {
				firstErr = merr
			}
			detailDoc.Items = append(detailDoc.Items, selectDetailItem{
				Path: pl.src.Path, RelativePath: pl.rel, Destination: pl.dst,
				SizeBytes: pl.src.Size, Status: "failed", Reason: merr.Error(),
			})
			if isAtomicMode() {
				status = moveStatusOnErr(copiedFiles)
				break
			}
			continue
		}
		for _, d := range missing {
			dk := strings.ToLower(filepath.Clean(d))
			if seenCreatedDirs[dk] {
				continue
			}
			seenCreatedDirs[dk] = true
			nextSeq++
			_ = j.recordEntry(undoJournalLine{
				Kind: undoJournalEntry, Seq: nextSeq, Op: undoOpCreateDir, Phase: undoPhaseDone, Dst: d, IsDir: true,
			})
		}

		nextSeq++
		seq := nextSeq
		srcInfo, serr := os.Lstat(pl.src.Path)
		if serr != nil {
			failedFiles++
			listed.ended(pl.src.Path, "failed", pl.src.Size)
			job.Step(progressCounts, true)
			runItem("failed", pl.src.Path, serr.Error())
			actionCauses.keep(serr)
			if firstErr == nil {
				firstErr = serr
			}
			detailDoc.Items = append(detailDoc.Items, selectDetailItem{
				Path: pl.src.Path, RelativePath: pl.rel, Destination: pl.dst,
				SizeBytes: pl.src.Size, Status: "failed", Reason: serr.Error(),
			})
			if isAtomicMode() {
				status = moveStatusOnErr(copiedFiles)
				break
			}
			continue
		}

		stageOp := undoOpCreate
		if pl.replace {
			stageOp = undoOpReplace
		}
		pf := listed.start(pl.src.Path, srcInfo.Size())
		stageLogged := false
		partial, shaHex, sterr := copyFileStageOwned(pl.src.Path, pl.dst, srcInfo, func(partialPath string) {
			stageLogged = true
			_ = j.recordCompletions([]undoJournalLine{{
				Seq: seq, Op: stageOp, Phase: undoPhaseIntent,
				Src: pl.src.Path, Dst: pl.dst, PartialPath: partialPath, FileCount: 1,
			}})
		}, listed.onBytes(pf))
		if sterr != nil {
			if stageLogged {
				_ = j.recordCompletions([]undoJournalLine{{Seq: seq, Op: stageOp, Phase: undoPhaseAborted}})
			}
			failedFiles++
			pf.end("failed", srcInfo.Size())
			job.Step(progressCounts, true)
			runItem("failed", pl.dst, sterr.Error())
			actionCauses.keep(sterr)
			if firstErr == nil {
				firstErr = sterr
			}
			detailDoc.Items = append(detailDoc.Items, selectDetailItem{
				Path: pl.src.Path, RelativePath: pl.rel, Destination: pl.dst,
				SizeBytes: pl.src.Size, Status: "failed", Reason: sterr.Error(),
			})
			if isAtomicMode() {
				status = moveStatusOnErr(copiedFiles)
				break
			}
			continue
		}

		var itemErr error
		if pl.replace {
			_ = j.recordEntry(undoJournalLine{
				Seq: seq, Op: undoOpReplace, Phase: undoPhaseIntent,
				Src: pl.src.Path, Dst: pl.dst, Size: pl.dstSize,
				Mtime: formatUndoTime(pl.dstMtime), Mode: pl.dstMode, FileCount: 1, VolumeRoot: pl.dstVolRoot,
				PartialPath: partial.PartialPath(),
			})
			if canUndo {
				rec, rerr := recycleWithLockRetry(nil, pl.dst)
				if rerr != nil {
					partial.Abort()
					_ = j.recordEntry(undoJournalLine{Seq: seq, Op: undoOpReplace, Phase: undoPhaseAborted})
					itemErr = rerr
				} else {
					_ = j.recordEntry(undoJournalLine{
						Seq: seq, Op: undoOpReplace, Phase: undoPhaseRecycled,
						VolumeRoot: rec.VolumeRoot, RecycleInfo: rec.InfoPath, RecycleData: rec.DataPath,
					})
					displacedBytes += pl.dstSize
				}
			} else {
				clearReadOnlyIfNeeded(pl.dst)
			}
			if itemErr == nil {
				// Without undo the rename itself replaces the old version, so a failure leaves it in place.
				if cerr := commitPartialWithLockRetry(nil, partial, pl.dst, fsx.ModTimeOf(srcInfo), !canUndo, nil); cerr != nil {
					itemErr = cerr
				} else {
					if srcInfo.Mode().Perm()&0o200 == 0 {
						_ = os.Chmod(pl.dst, srcInfo.Mode().Perm())
					}
					_ = j.recordEntry(undoJournalLine{
						Seq: seq, Op: undoOpReplace, Phase: undoPhaseDone,
						NewSize: srcInfo.Size(), NewMtime: formatUndoTime(srcInfo.ModTime()), NewSha256: shaHex,
					})
					replacedFiles++
					copiedFiles++
					copiedBytes += srcInfo.Size()
					recordReceiptFile("replaced", pl.src.Path, pl.dst, srcInfo.Size(), shaHex, isVerifiedMode())
					runConflictItem("replaced", pl.dst, "", pl.conflictPolicy, "replaced existing destination")
				}
			}
		} else {
			_ = j.recordEntry(undoJournalLine{
				Seq: seq, Op: undoOpCreate, Phase: undoPhaseIntent,
				Src: pl.src.Path, Dst: pl.dst, Size: srcInfo.Size(), FileCount: 1,
				PartialPath: partial.PartialPath(),
			})
			if cerr := commitPartialWithLockRetry(nil, partial, pl.dst, fsx.ModTimeOf(srcInfo), false, nil); cerr != nil {
				_ = j.recordEntry(undoJournalLine{Seq: seq, Op: undoOpCreate, Phase: undoPhaseAborted})
				itemErr = cerr
			} else {
				if srcInfo.Mode().Perm()&0o200 == 0 {
					_ = os.Chmod(pl.dst, srcInfo.Mode().Perm())
				}
				_ = j.recordEntry(undoJournalLine{
					Seq: seq, Op: undoOpCreate, Phase: undoPhaseDone,
					NewSize: srcInfo.Size(), NewMtime: formatUndoTime(srcInfo.ModTime()), NewSha256: shaHex,
				})
				copiedFiles++
				copiedBytes += srcInfo.Size()
				if pl.renamed {
					renamedFiles++
					runConflictItem("renamed", pl.origDst, pl.dst, string(ConflictRename), "destination existed; wrote numbered copy")
				}
				recordReceiptFile("copied", pl.src.Path, pl.dst, srcInfo.Size(), shaHex, isVerifiedMode())
			}
		}

		if itemErr != nil {
			failedFiles++
			pf.end("failed", srcInfo.Size())
			job.Step(progressCounts, true)
			runItem("failed", pl.dst, itemErr.Error())
			actionCauses.keep(itemErr)
			if firstErr == nil {
				firstErr = itemErr
			}
			detailDoc.Items = append(detailDoc.Items, selectDetailItem{
				Path: pl.src.Path, RelativePath: pl.rel, Destination: pl.dst,
				SizeBytes: pl.src.Size, Status: "failed", Reason: itemErr.Error(),
			})
			if isAtomicMode() {
				status = moveStatusOnErr(copiedFiles)
				break
			}
			continue
		}
		pf.end("done", srcInfo.Size())
		job.Step(progressCounts, true)
		detailDoc.Items = append(detailDoc.Items, selectDetailItem{
			Path: pl.src.Path, RelativePath: pl.rel, Destination: pl.dst,
			SizeBytes: srcInfo.Size(), Status: "copied",
		})
	}

	if !stopped && failedFiles > 0 && status == "completed" {
		status = moveStatusOnErr(copiedFiles)
	}
	job.Finish(progressCounts())
	_ = j.closeFinish(status, copiedFiles, copiedBytes, displacedBytes)

	if isAtomicMode() && (firstErr != nil || stopped) {
		if nextSeq > 0 {
			report := performAtomicRollback(j.runID)
			recordAtomicRollbackOutcome(report, j.runID, storage)
			runNumber("runId", j.runID)
			runData("runId", j.runID)
			if report.RollbackClean {
				clearRunReceiptItems()
				runNumber("copiedFiles", int64(0))
				runNumber("copiedBytes", int64(0))
				runData("undoable", false)
				runData("storage", "none")
			} else {
				runNumber("copiedFiles", copiedFiles)
				runNumber("copiedBytes", copiedBytes)
				runData("undoable", canUndo)
				runData("storage", storage)
			}
		} else {
			runNumber("runId", j.runID)
			runNumber("copiedFiles", int64(0))
			runNumber("copiedBytes", int64(0))
			runData("runId", j.runID)
			runData("undoable", false)
			runData("storage", "none")
			recordAtomicRollbackOutcome(atomicRollbackReport{Enabled: true, RolledBack: false, RollbackClean: true}, 0, "none")
		}
		if detailPath != "" {
			if werr := writeSelectDetailFile(detailPath, o.overwrite, detailDoc); werr == nil {
				runDetailFile(detailPath)
			}
		}
		if firstErr != nil {
			return firstErr
		}
		if guardTimeBudgetExpired() && !runStopRequested() {
			return guardBudgetErr("stopped during atomic select copy; rolled back")
		}
		return errRunStopped
	}

	runNumber("runId", j.runID)
	runNumber("copiedFiles", copiedFiles)
	runNumber("copiedBytes", copiedBytes)
	runNumber("failedFiles", failedFiles)
	if replacedFiles > 0 {
		runNumber("replacedFiles", replacedFiles)
	}
	if renamedFiles > 0 {
		runNumber("renamedFiles", renamedFiles)
	}
	if skippedIdentical > 0 {
		runNumber("alreadyThereFiles", skippedIdentical)
	}
	if keptFiles > 0 {
		runNumber("keptFiles", keptFiles)
	}
	if skippedOlder > 0 {
		runNumber("skippedOlderFiles", skippedOlder)
	}
	if skippedTie > 0 {
		runNumber("skippedTieFiles", skippedTie)
	}
	runSetData(map[string]interface{}{
		"runId":              j.runID,
		"destination":        dstRoot,
		"undoable":           canUndo,
		"storage":            storage,
		"artifactsRemaining": failedFiles > 0 || stopped,
	})
	if copiedFiles > 0 {
		runArtifact("destination", dstRoot)
		runUndo(canUndo, storage, j.runID)
		if canUndo {
			fmt.Printf("run %d: %d file(s) copied (%s) -> %s, can be undone with: filedo undo %d\n",
				j.runID, copiedFiles, formatBytesInt64(copiedBytes), dstRoot, j.runID)
		} else {
			fmt.Printf("Copied (permanent, cannot be undone): %d file(s) (%s) -> %s\n",
				copiedFiles, formatBytesInt64(copiedBytes), dstRoot)
		}
	}
	if detailPath != "" {
		if werr := writeSelectDetailFile(detailPath, o.overwrite, detailDoc); werr != nil {
			return werr
		}
		runDetailFile(detailPath)
	}
	if stopped {
		if guardTimeBudgetExpired() && !runStopRequested() {
			return guardBudgetErr(fmt.Sprintf("copied %d of %d file(s)", copiedFiles, len(plans)))
		}
		return errRunStopped
	}
	if failedFiles == 0 {
		recordAtomicSuccess()
	} else {
		return actionCauses.classify(fmt.Errorf("select copy completed with %d failed file(s); %d copied under undo run %d", failedFiles, copiedFiles, j.runID))
	}
	return selectIncompleteErr(scan)
}

// ---------------------------------------------------------------------------
// Action: archive
// ---------------------------------------------------------------------------

func runSelectArchive(o *selectOpts, scan *selectScanResult, detailPath string, hl *HistoryLogger) error {
	ao := o.archiveOpts
	if ao == nil {
		return exitClassf(10, "select --then archive options are missing")
	}
	ao.rawSources = []string{scan.absRoot}

	sources := make([]archiveSourceTarget, 0, len(scan.matched))
	var combined backupzip.Walked
	detailDoc := newSelectDetailDocument(scan, o, isDryRun())

	var protection wipeProtection // read once for all of them
	for _, entry := range scan.matched {
		abs := fsx.Under(scan.absRoot, filepath.FromSlash(entry.Path))
		info, serr := os.Lstat(abs)
		if serr != nil {
			return preRunError(fmt.Errorf("the source %s cannot be read: %w", abs, serr))
		}
		if isInspectReparseLink(abs, info) {
			return &jsonRefusalError{
				code:   12,
				reason: reasonProtectedTarget,
				err:    fmt.Errorf("refusing reparse point %q (junction/symlink/mount point)", abs),
			}
		}
		if ao.del || ao.wipe {
			if perr := protection.checkUndoProtectedPath(abs); perr != nil {
				return perr
			}
			f, oerr := os.Open(abs)
			if oerr != nil {
				return fmt.Errorf("the source %s cannot be read before archiving: %w", abs, oerr)
			}
			_ = f.Close()
		}
		parts := archivePathParts(entry.Path)
		if len(parts) == 0 {
			return backupSourceRefused("cannot assign an archive entry path for %s", abs)
		}
		for _, part := range parts {
			if cerr := backupzip.CheckName(part); cerr != nil {
				return backupSourceRefused("cannot store %s in a portable zip archive: %v", abs, cerr)
			}
		}
		volRoot, _ := volumeRootForUndoPath(abs)
		sources = append(sources, archiveSourceTarget{
			Raw:        scan.absRoot,
			Abs:        abs,
			Base:       filepath.Base(abs),
			ArchiveRel: entry.Path,
			IsDir:      false,
			Size:       info.Size(),
			ModTime:    info.ModTime(),
			Mode:       uint32(info.Mode().Perm()),
			FileCount:  1,
			VolumeRoot: volRoot,
			FileSnap:   takeFdsecSnapshot(abs, info),
		})
		combined.Entries = append(combined.Entries, backupzip.Entry{
			Rel:     entry.Path,
			Path:    abs,
			Dir:     false,
			Size:    info.Size(),
			ModTime: info.ModTime(),
			Attrs:   fsx.AttrsOf(info),
		})
		combined.Files++
		combined.Bytes += info.Size()
		status := "selected"
		if isDryRun() {
			status = "planned"
		}
		detailDoc.Items = append(detailDoc.Items, selectDetailItem{
			Path: abs, RelativePath: entry.Path, SizeBytes: info.Size(), ModTime: entry.ModTime, Status: status,
		})
	}

	defaultStem := backupSourceName(scan.absRoot, false)
	defaultDir := filepath.Dir(scan.absRoot)
	if backupIsRoot(scan.absRoot) {
		defaultDir = scan.absRoot
	}
	dest, err := resolveArchiveDestinationWithDefaults(ao, sources, defaultStem, defaultDir)
	if err != nil {
		return err
	}
	detailDoc.ArchivePath = dest.finalPath

	preSteps := []archiveStepStatus{
		{
			Step:    "select",
			Status:  "done",
			Message: fmt.Sprintf("%d file(s), %s", combined.Files, formatBytes(uint64(combined.Bytes))),
		},
	}

	runErr := runArchivePrepared(ao, hl, sources, dest, combined, preSteps)
	if detailPath != "" {
		if werr := writeSelectDetailFile(detailPath, o.overwrite, detailDoc); werr != nil && runErr == nil {
			return werr
		}
		runDetailFile(detailPath)
	}
	if runErr != nil {
		return runErr
	}
	return selectIncompleteErr(scan)
}

// ---------------------------------------------------------------------------
// Action: hash
// ---------------------------------------------------------------------------

func runSelectHash(o *selectOpts, scan *selectScanResult, detailPath string, hl *HistoryLogger) error {
	ho := o.hashOpts
	if ho == nil {
		ho = &selectHashOpts{algo: "sha256"}
	}
	var absWrite string
	if ho.writePath != "" {
		var err error
		absWrite, err = normalizeInspectTarget(ho.writePath)
		if err != nil {
			return err
		}
		if !ho.force {
			if _, serr := inspectLstat(absWrite); serr == nil {
				runNext(outcomeNext{AllowOption: "--force", Hint: "Pass --force to overwrite the existing checksum list."})
				return exitClassf(10, "checksum list %q already exists; pass --force to replace it", absWrite)
			}
		}
	}

	if isDryRun() {
		preview := make([]selectPreviewItem, 0, len(scan.matched))
		detailDoc := newSelectDetailDocument(scan, o, true)
		detailDoc.OutputPath = absWrite
		for _, entry := range scan.matched {
			abs := fsx.Under(scan.absRoot, filepath.FromSlash(entry.Path))
			preview = append(preview, selectPreviewItem{
				Path: abs, RelativePath: entry.Path, SizeBytes: entry.SizeBytes, ModTime: entry.ModTime, Action: "hash",
			})
			detailDoc.Items = append(detailDoc.Items, selectDetailItem{
				Path: abs, RelativePath: entry.Path, SizeBytes: entry.SizeBytes, ModTime: entry.ModTime, Status: "planned",
			})
		}
		inlinePreview, previewTrunc := boundedSelectPreview(preview)
		runNumber("plannedFiles", int64(len(scan.matched)))
		runNumber("plannedBytes", scan.selectedBytes)
		runNumber("hashedFiles", int64(0))
		runNumber("hashedBytes", int64(0))
		data := map[string]interface{}{
			"dryRun":           true,
			"algorithm":        ho.algo,
			"undoFeasible":     false,
			"undoStorage":      "none",
			"preview":          inlinePreview,
			"previewTotal":     len(preview),
			"previewTruncated": previewTrunc,
		}
		if absWrite != "" {
			data["outputPath"] = absWrite
		}
		runSetData(data)
		if detailPath != "" {
			if werr := writeSelectDetailFile(detailPath, o.overwrite, detailDoc); werr != nil {
				return werr
			}
			runDetailFile(detailPath)
		}
		fmt.Printf("Dry run (select hash): would hash %d file(s) (%s, %s); nothing hashed.\n",
			len(scan.matched), formatBytesInt64(scan.selectedBytes), strings.ToUpper(ho.algo))
		return selectIncompleteErr(scan)
	}

	type hashItemRes struct {
		sum    string
		nbytes int64
		err    error
	}
	results := make([]hashItemRes, len(scan.matched))
	workers := workersForPaths(WorkloadCPURead, scan.absRoot)
	bufSize := scaledBufferSize(256<<10, 1<<20, 64<<10)
	runStep("hash", fmt.Sprintf("Computing %s checksums for %d selected file(s)", strings.ToUpper(ho.algo), len(scan.matched)))
	parallelForEach(workers, scan.matched, inspectStopped, func(idx int, entry listFileEntry) {
		abs := fsx.Under(scan.absRoot, filepath.FromSlash(entry.Path))
		buf := make([]byte, bufSize)
		sum, nbytes, err := computeFileChecksum(abs, ho.algo, buf)
		results[idx] = hashItemRes{sum: sum, nbytes: nbytes, err: err}
	})

	if inspectStopped() {
		if guardTimeBudgetExpired() && !runStopRequested() {
			var doneFiles, doneBytes int64
			for _, r := range results {
				if r.err == nil && r.sum != "" {
					doneFiles++
					doneBytes += r.nbytes
				}
			}
			runNumber("hashedFiles", doneFiles)
			runNumber("hashedBytes", doneBytes)
			return guardBudgetErr(fmt.Sprintf("hashed %d of %d selected file(s) (%s)", doneFiles, len(scan.matched), formatBytesInt64(doneBytes)))
		}
		fmt.Println("Stopped before completion.")
		return errRunStopped
	}

	entries := make([]hashFileEntry, 0, len(scan.matched))
	detailDoc := newSelectDetailDocument(scan, o, false)
	detailDoc.OutputPath = absWrite
	var hashedBytes, failedFiles int64
	actionCauses := &causeKeeper{}

	for i, entry := range scan.matched {
		abs := fsx.Under(scan.absRoot, filepath.FromSlash(entry.Path))
		r := results[i]
		if errors.Is(r.err, errRunStopped) {
			return errRunStopped
		}
		if r.err != nil {
			failedFiles++
			runItem("failed", abs, r.err.Error())
			actionCauses.keep(r.err)
			detailDoc.Items = append(detailDoc.Items, selectDetailItem{
				Path: abs, RelativePath: entry.Path, SizeBytes: entry.SizeBytes, ModTime: entry.ModTime,
				Status: "failed", Reason: r.err.Error(),
			})
			continue
		}
		hashedBytes += r.nbytes
		entries = append(entries, hashFileEntry{
			Path:      entry.Path,
			Hash:      r.sum,
			SizeBytes: r.nbytes,
		})
		detailDoc.Items = append(detailDoc.Items, selectDetailItem{
			Path: abs, RelativePath: entry.Path, SizeBytes: r.nbytes, ModTime: entry.ModTime,
			Status: "hashed", Hash: r.sum,
		})
	}

	if absWrite != "" && len(entries) > 0 {
		if err := writeChecksumListAtomic(absWrite, entries, ho.force); err != nil {
			if errors.Is(err, fsx.ErrDestinationExists) {
				runNext(outcomeNext{AllowOption: "--force", Hint: "Pass --force to overwrite the existing checksum list."})
				return exitClassf(10, "checksum list %q already exists; pass --force to replace it", absWrite)
			}
			return fmt.Errorf("cannot write checksum list %q: %w", absWrite, err)
		}
		runArtifact("manifest", absWrite)
		recordReceiptFileFromDisk("written", "", absWrite, isVerifiedMode())
		runReportFile(absWrite)
	}

	inlineFiles := entries
	filesTrunc := false
	if detailPath != "" && len(inlineFiles) > maxSelectInlineItems {
		inlineFiles = inlineFiles[:maxSelectInlineItems]
		filesTrunc = true
	}

	runNumber("hashedFiles", int64(len(entries)))
	runNumber("hashedBytes", hashedBytes)
	runNumber("failedFiles", failedFiles)
	data := map[string]interface{}{
		"algorithm": ho.algo,
		"files":     inlineFiles,
	}
	if filesTrunc {
		data["filesTruncated"] = true
		data["filesTotal"] = len(entries)
	}
	if absWrite != "" {
		data["outputPath"] = absWrite
	}
	runSetData(data)

	for _, e := range entries {
		fmt.Printf("  %s  %s\n", e.Hash, e.Path)
	}
	fmt.Printf("\nHashed %d file(s), %s (%s)\n", len(entries), formatBytesInt64(hashedBytes), strings.ToUpper(ho.algo))
	runSummary(fmt.Sprintf("Hashed (%s): %d file(s), %s", ho.algo, len(entries), formatBytesInt64(hashedBytes)))

	if detailPath != "" {
		if werr := writeSelectDetailFile(detailPath, o.overwrite, detailDoc); werr != nil {
			return werr
		}
		runDetailFile(detailPath)
	}
	if failedFiles > 0 {
		return actionCauses.classify(fmt.Errorf("select hash completed with %d failed file(s)", failedFiles))
	}
	return selectIncompleteErr(scan)
}

// ---------------------------------------------------------------------------
// Action: replace-text
// ---------------------------------------------------------------------------

func runSelectReplaceText(o *selectOpts, scan *selectScanResult, detailPath string, hl *HistoryLogger) error {
	ro := o.replaceOpts
	if ro == nil {
		return exitClassf(10, "select --then replace-text options are missing")
	}
	if isDryRun() {
		ro.dryRun = true
	}

	paths := make([]string, 0, len(scan.matched))
	for _, entry := range scan.matched {
		paths = append(paths, fsx.Under(scan.absRoot, filepath.FromSlash(entry.Path)))
	}
	if !ro.dryRun {
		releaseTurns, lerr := acquireEditTurns(inspectContext(), paths)
		if lerr != nil {
			return lerr
		}
		defer releaseTurns()
	}
	detailDoc := newSelectDetailDocument(scan, o, ro.dryRun)
	var protection wipeProtection // read once for all of them
	for i, entry := range scan.matched {
		abs := paths[i]
		if verr := validateReplaceTextPath(&protection, abs); verr != nil {
			return verr
		}
		status := "selected"
		if ro.dryRun {
			status = "planned"
		}
		detailDoc.Items = append(detailDoc.Items, selectDetailItem{
			Path: abs, RelativePath: entry.Path, SizeBytes: entry.SizeBytes, ModTime: entry.ModTime, Status: status,
		})
	}

	targetSummary := fmt.Sprintf("%s (%d selected)", scan.absRoot, len(paths))
	runErr := runReplaceTextWithTargets(ro, paths, targetSummary, true)
	if detailPath != "" {
		if werr := writeSelectDetailFile(detailPath, o.overwrite, detailDoc); werr != nil && runErr == nil {
			return werr
		}
		runDetailFile(detailPath)
	}
	if runErr != nil {
		return runErr
	}
	return selectIncompleteErr(scan)
}
