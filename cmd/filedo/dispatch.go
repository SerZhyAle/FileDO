package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// The one verb dispatch (CLI-30).
//
// There used to be two copies of the verb switch - main() for the command line
// and executeInternalCommand for each line of a `.lst` - and they drifted:
// verb-first lines never opened a run (CLI-11), `fdsec info` from a batch lost
// its exit class (CLI-10), a failed target was counted as a success (CLI-12),
// a mask or an unknown word was run as an external program (CLI-13), help
// words worked in one and ran help.exe in the other. dispatchLine is now the
// only switch: main() calls it with the command line, the batch calls it with
// each line, and a new verb is one alias slice plus one case below.

// verbOf maps an alias to its canonical verb, or "" when the word is not a
// verb. The alias slices in main.go stay the vocabulary; this is the one
// place they are read to dispatch.
func verbOf(word string) string {
	w := strings.ToLower(word)
	for _, v := range []struct {
		name    string
		aliases []string
	}{
		{"device", list_of_flags_for_device},
		{"folder", list_of_flags_for_folder},
		{"file", list_of_flags_for_file},
		{"network", list_of_flags_for_network},
		{"from", list_of_flags_for_from},
		{"chain", list_of_flags_for_chain},
		{"hist", list_of_flags_for_hist},
		{"check-duplicates", list_of_flags_for_duplicates},
		{"compare", list_of_flags_for_compare},
		{"copy", list_of_flags_for_copy},
		{"fastcopy", list_of_flags_for_fastcopy},
		{"synccopy", list_of_flags_for_synccopy},
		{"balanced", list_of_flags_for_balanced},
		{"maxcopy", list_of_flags_for_maxcopy},
		{"smartcopy", list_of_flags_for_smartcopy},
		{"safecopy", list_of_flags_for_safecopy},
		{"check", list_of_flags_for_check},
		{"fdsec", list_of_flags_for_fdsec},
		{"vd", list_of_flags_for_vd},
		{"ui", list_of_flags_for_ui},
		{"dm", list_of_flags_for_dm},
		{"backup", list_of_flags_for_backup},
		{"archive", list_of_flags_for_archive},
		{"offload", list_of_flags_for_offload},
		{"mirror", list_of_flags_for_mirror},
		{"restore", list_of_flags_for_restore},
		{"rehash", list_of_flags_for_rehash},
		{"list", list_of_flags_for_list},
		{"select", list_of_flags_for_select},
		{"sizes", list_of_flags_for_sizes},
		{"hash", list_of_flags_for_hash},
		{"delete", list_of_flags_for_delete},
		{"move", list_of_flags_for_move},
		{"undo", list_of_flags_for_undo},
		{"replace-text", list_of_flags_for_replace_text},
		{"text-info", list_of_flags_for_text_info},
		{"read-text", list_of_flags_for_read_text},
		{"wait", list_of_flags_for_wait},
		{"query", list_of_flags_for_query},
		{"apply", list_of_flags_for_apply},
		{"receipt", list_of_flags_for_receipt},
		{"vm", list_of_flags_for_vm},
		{"mkdir", list_of_flags_for_mkdir},
	} {
		if contains(v.aliases, w) {
			return v.name
		}
	}
	return ""
}

// isHelpWord reports whether a first word asks for help.
func isHelpWord(word string) bool {
	return contains(list_fo_flags_for_help, strings.ToLower(word))
}

// classifyTarget decides what kind of target a first word names when it is
// not a verb (CLI-17, CLI-19, CLI-22). The rules, in order:
//
//   - `\\?\UNC\srv\share` and `\\srv\share` (or `//srv/share`) are network.
//   - `\\?\X:\..` and `\\.\X:\..` name a local path: the drive root is the
//     device X:, anything below it is the folder or file it names. `\\.\`
//     followed by anything else (a raw disk, a device object) is refused.
//   - Only an ASCII letter, alone or followed by `:`, `:\` or `:/`, is a
//     device. `.` is a folder, and a one-character name in another script
//     is a name, not a drive (the old byte test panicked on `я`).
//   - Anything else is a folder or a file if it exists.
//
// A word that names nothing is an error: "does not exist" when it looks like
// a path, "unknown command" when it does not.
func classifyTarget(word string) (kind, target string, err error) {
	switch {
	case hasPrefixFold(word, `\\?\UNC\`):
		return "network", word, nil
	case strings.HasPrefix(word, `\\?\`) || strings.HasPrefix(word, `\\.\`):
		rest := word[4:]
		if driveRootSpelling.MatchString(rest) {
			return "device", deviceRootPath(rest), nil
		}
		if len(rest) >= 3 && isASCIILetter(rest[:1]) && rest[1] == ':' && (rest[2] == '\\' || rest[2] == '/') {
			return statKind(word)
		}
		if strings.HasPrefix(word, `\\?\`) && hasPrefixFold(rest, `Volume{`) {
			return statKind(word)
		}
		return "", word, exitClassf(10, "%s names a raw device or a device object; FileDO works on drive letters, folders, files and shares", word)
	case strings.HasPrefix(word, `\\`) || strings.HasPrefix(word, "//"):
		return "network", word, nil
	case isASCIILetter(word):
		return "device", word + ":", nil
	case driveRootSpelling.MatchString(word):
		return "device", word, nil
	}
	return statKind(word)
}

func statKind(word string) (string, string, error) {
	info, statErr := os.Stat(word)
	if statErr == nil {
		if info.IsDir() {
			return "folder", word, nil
		}
		return "file", word, nil
	}
	switch {
	case strings.HasSuffix(word, "/") || strings.HasSuffix(word, `\`):
		return "", word, preRunError(fmt.Errorf("the folder %q does not exist: %w", word, statErr))
	case strings.ContainsAny(word, `.:\/`):
		return "", word, preRunError(fmt.Errorf("the path %q does not exist: %w", word, statErr))
	}
	return "", word, errUnknownCommand
}

var errUnknownCommand = errors.New("unknown command")

func refuseCrossCuttingOnHelp(args []string, receiptOpts ReceiptOptions, rOpts ResumeOptions, gCaps guardrailCaps, dryOpts DryRunOptions, hl *HistoryLogger) (bool, error) {
	if receiptOpts.Explicit {
		setRunReceiptPath("")
		setActiveReceipt(ReceiptOptions{})
		usageFailure("help", args, "--receipt is not supported on help")
		return true, errLineFailed
	}
	if rErr := refuseUnsupportedResume("help", rOpts); rErr != nil {
		beginRun(runActs, "help", "", args)
		reportRunError(rErr, hl)
		return true, rErr
	}
	if gErr := refuseUnsupportedGuardrails("help", gCaps); gErr != nil {
		beginRun(runActs, "help", "", args)
		reportRunError(gErr, hl)
		return true, gErr
	}
	if aErr := refuseAtomicOnReadOnly("help", "displaying usage help is read-only"); aErr != nil {
		beginRun(runActs, "help", "", args)
		reportRunError(aErr, hl)
		return true, aErr
	}
	if dryOpts.DryRun {
		err := refuseDryRunOnReadOnly("help", "displaying usage help is read-only")
		if err != nil {
			beginRun(runActs, "help", "", args)
			reportRunError(err, hl)
			return true, err
		}
		return true, nil
	}
	if dryOpts.PlanOut != "" {
		err := refusePlanOutUnsupported("help")
		beginRun(runActs, "help", "", args)
		reportRunError(err, hl)
		return true, err
	}
	if !pendingRunModes.IsDefault() {
		if err := validateRunModes("help", pendingRunModes); err != nil {
			usageFailure("help", args, "%v", err)
			return true, errLineFailed
		}
	}
	if jsonOutputMode {
		return true, refuseUnsupportedJSON("help", args, "help does not support --json; run filedo commands --json instead")
	}
	return false, nil
}

// dispatchLine runs one command line - the arguments after the program name,
// typed at the console or read from a `.lst` - and records its outcome with
// the recorders of outcome.go. It returns a non-nil error when the line did
// not succeed; the error has already been reported, and a batch uses it only
// to count.
func dispatchLine(args []string, hl *HistoryLogger, batch bool) error {
	if len(args) == 0 {
		return nil
	}
	savedDry := activeDryRun()
	savedLockRetry := activeLockRetry()
	savedAtomic := activeAtomic()
	savedResume := activeResume()
	savedRawArgs := setActiveRawDispatchArgs(args)
	savedHistEnabled := hl.enabled
	if !batch {
		setRunRawArgs(args)
	}
	defer func() {
		setActiveDryRun(savedDry)
		setActiveLockRetry(savedLockRetry)
		setActiveAtomic(savedAtomic)
		setActiveResume(savedResume)
		setActiveRawDispatchArgs(savedRawArgs)
		hl.enabled = savedHistEnabled
	}()

	filteredReceipt, receiptOpts, rcptErr := extractReceiptFlags(args)
	if rcptErr != nil {
		usageFailure("unknown", args, "%v", rcptErr)
		return errLineFailed
	}
	if batch && receiptOpts.Explicit {
		usageFailure("batch", args, "--receipt applies to the outer filedo command, not to individual batch lines")
		return errLineFailed
	}
	if !batch && receiptOpts.Explicit {
		cleanReceipt, verr := validateReceiptPath(receiptOpts.Path)
		if verr != nil {
			usageFailure("unknown", args, "%v", verr)
			return errLineFailed
		}
		receiptOpts.Path = cleanReceipt
		setActiveReceipt(receiptOpts)
		setRunReceiptPath(cleanReceipt)
	}
	args = filteredReceipt

	filteredDry, dryOpts, dErr := extractDryRunFlags(args)
	if dErr != nil {
		usageFailure("unknown", args, "%v", dErr)
		return errLineFailed
	}
	if batch && savedDry.DryRun {
		if !dryOpts.DryRun {
			dryOpts.DryRun = true
			dryOpts.InheritedFromBatch = true
		}
		if savedDry.RecordHistory {
			dryOpts.RecordHistory = true
		}
	}
	setActiveDryRun(dryOpts)
	if dryOpts.DryRun && !dryOpts.RecordHistory {
		hl.enabled = false
	}
	filteredLock, lockOpts, lErr := extractLockRetryFlags(filteredDry)
	if lErr != nil {
		usageFailure("unknown", args, "%v", lErr)
		return errLineFailed
	}
	if batch && savedLockRetry.Budget > 0 && !lockOpts.Explicit {
		lockOpts.Budget = savedLockRetry.Budget
		lockOpts.InheritedFromBatch = true
	}
	setActiveLockRetry(lockOpts)
	filteredAtomic, atomicOpts, aErr := extractAtomicFlags(filteredLock)
	if aErr != nil {
		usageFailure("unknown", args, "%v", aErr)
		return errLineFailed
	}
	if batch && savedAtomic.Atomic && !atomicOpts.Explicit {
		atomicOpts.Atomic = true
		atomicOpts.InheritedFromBatch = true
	}
	setActiveAtomic(atomicOpts)
	args = filteredAtomic
	// The uniform execution caps (FILEDO-0324). They are cross-cutting like the
	// flags above: one extraction for every verb, a batch line inherits the
	// batch's --max-duration deadline, and a cap a verb cannot honour is
	// refused below - never dropped.
	filteredGuard, gCaps, gErr := extractGuardrailFlags(args)
	if gErr != nil {
		usageFailure("unknown", args, "%v", gErr)
		return errLineFailed
	}
	savedGuard := pendingGuardrails
	defer func() { pendingGuardrails = savedGuard }()
	pendingGuardrails = gCaps
	if gCaps.MaxDuration > 0 {
		parent := context.Background()
		if globalInterruptHandler != nil {
			parent = globalInterruptHandler.Context()
		}
		restoreBudget := armGuardBudget(parent, gCaps.MaxDuration)
		defer restoreBudget()
	}
	args = filteredGuard
	filteredResume, rOpts, rErr := extractResumeFlags(args)
	if rErr != nil {
		usageFailure("unknown", args, "%v", rErr)
		return errLineFailed
	}
	setActiveResume(rOpts)
	args = filteredResume
	if len(args) == 0 {
		usageFailure("unknown", args, "no command given")
		return errLineFailed
	}

	if batch {
		for _, a := range args {
			low := strings.ToLower(a)
			if low == "--json" || strings.HasPrefix(low, "--json=") {
				usageFailure("batch", args, "--json applies to the outer filedo command, not to individual batch lines")
				return errLineFailed
			}
		}
	}
	first := args[0]
	lower := strings.ToLower(first)

	if isHelpWord(first) {
		if blocked, err := refuseCrossCuttingOnHelp(args, receiptOpts, rOpts, gCaps, dryOpts, hl); blocked {
			return err
		}
		if len(args) > 1 {
			if text, ok := renderHelpForQuery(args[1:]); ok {
				fmt.Println(text)
				return nil
			}
			usageFailure("help", args, "Unknown command %q. Run 'filedo -?' or 'filedo commands' to list commands.", strings.Join(args[1:], " "))
			return errUnknownCommand
		}
		if contains(list_fo_flags_for_short_help, lower) {
			fmt.Println(shortUsage)
		} else {
			fmt.Println(fullUsageText())
		}
		return nil
	}

	if helpQuery, ok := extractCommandHelpQuery(args); ok {
		if blocked, err := refuseCrossCuttingOnHelp(args, receiptOpts, rOpts, gCaps, dryOpts, hl); blocked {
			return err
		}
		if text, found := renderHelpForQuery(helpQuery); found {
			fmt.Println(text)
			return nil
		}
		usageFailure("help", args, "Unknown command %q. Run 'filedo -?' or 'filedo commands' to list commands.", strings.Join(helpQuery, " "))
		return errUnknownCommand
	}

	// Target-first caps: a cap is never dropped silently (FILEDO-0324). The
	// container verbs take none; a generic op takes what its verb-first form
	// takes.
	if gCaps.any() && verbOf(first) == "" {
		if len(args) < 2 {
			usageFailure(lower, args, "%v", refuseUnsupportedGuardrails("info", gCaps))
			return errLineFailed
		}
		if isFdsecOp(args[1]) {
			usageFailure(lower, args, "%v", refuseUnsupportedGuardrails("container", gCaps))
			return errLineFailed
		}
		if vdClaims(args) {
			capVerb := "container"
			if len(args) >= 2 && strings.EqualFold(args[1], "run") {
				capVerb = "vd run"
			}
			if gErr := refuseUnsupportedGuardrails(capVerb, gCaps); gErr != nil {
				usageFailure(capVerb, args, "%v", gErr)
				return errLineFailed
			}
		} else if isOperationWord(args[1]) {
			opName, _ := canonicalGenericOp(args[1], args[2:])
			if gErr := refuseUnsupportedGuardrails(opName, gCaps); gErr != nil {
				usageFailure(opName, args, "%v", gErr)
				return errLineFailed
			}
		} else {
			usageFailure(lower, args, "%v", refuseUnsupportedGuardrails("info", gCaps))
			return errLineFailed
		}
	}

	if rOpts.Any() && verbOf(first) == "" {
		if len(args) >= 2 && isFdsecOp(args[1]) {
			op := strings.ToLower(args[1])
			if op == "reveal" || op == "rev" {
				usageFailure(op, args, "%v", refuseUnsupportedResume("reveal", rOpts))
				return errLineFailed
			}
		} else if !vdClaims(args) {
			opName := lower
			if len(args) >= 2 && isOperationWord(args[1]) {
				opName, _ = canonicalGenericOp(args[1], args[2:])
			}
			if rErr := refuseUnsupportedResume(opName, rOpts); rErr != nil {
				usageFailure(opName, args, "%v", rErr)
				return errLineFailed
			}
		}
	}

	// Target-first container verbs run ahead of any path probe: a mask target
	// (`*.txt secure`) never passes os.Stat.
	if handled, err := fdsecDispatchTarget(args, hl); handled {
		if err != nil {
			reportFdsecError(err, hl)
			return err
		}
		hl.SetSuccess()
		return nil
	}

	// Virtual disks claim every container verb on a .fdd target (`x.fdd info`,
	// `*.fdd verify`, ..) and `X: unmount|save` before the generic chain reads
	// a sub-operation (SP-0004 spec 5.3 row 3; the verbs are vdisk_verbs.go's).
	if handled, err := vdDispatchTarget(args, hl, batch); handled {
		if err != nil {
			reportVdError(err, hl)
			return err
		}
		hl.SetSuccess()
		return nil
	}

	verb := verbOf(first)
	var kind, target string
	rest := args[1:]
	// The verbs of the command manifest (appcmd.go) are reserved first words:
	// a folder of that name is not their target. They ask the running window
	// program and answer with an exit code of their own, so a batch line
	// cannot carry one.
	if verb == "" && batch && isAppCommandWord(first) {
		usageFailure(lower, args, "%s is a command for the running FileDO window program; run filedo %s on its own, not from a batch file", lower, lower)
		return errLineFailed
	}
	if verb == "" {
		// `wipe` and `w` take their target first. A folder of that name is
		// its own target; otherwise the word is a mistyped order.
		if contains(list_of_flags_for_wipe, lower) {
			if isAtomicMode() {
				beginRun(runActs, "wipe", "", args)
				err := refuseAtomicIrreversible("wipe", "wiped data cannot be rolled back")
				reportRunError(err, hl)
				return err
			}
			if _, err := os.Stat(first); err != nil {
				usageFailure("wipe", args, "wipe takes its target first: filedo <target> wipe [--force]")
				return errUnknownCommand
			}
		}
		var err error
		kind, target, err = classifyTarget(first)
		if err != nil {
			if errors.Is(err, errUnknownCommand) {
				if len(args) >= 2 && isOperationWord(args[1]) {
					op, rk := canonicalGenericOp(args[1], args[2:])
					beginRun(rk, op, first, args)
					hl.SetCommand(op, first, op)
					missErr := exitClassf(11, "target %q does not exist", first)
					reportRunError(missErr, hl)
					return missErr
				}
				usageFailure(lower, args, "Unknown command %q. Run 'filedo -?' or 'filedo commands' for help.", first)
				return err
			}
			op, rk := "info", runActs
			if len(args) >= 2 && isOperationWord(args[1]) {
				op, rk = canonicalGenericOp(args[1], args[2:])
			}
			beginRun(rk, op, first, args)
			hl.SetCommand(op, first, op)
			reportRunError(err, hl)
			return err
		}
		verb = kind
		rest = append([]string{target}, args[1:]...)
	}

	// A cap on a verb that cannot honour it is a usage error, never a silent
	// drop (FILEDO-0324: a copy that ignores --max-files is the bug this
	// ends). The four target verbs are checked in their own case below, where
	// their operation word is known.
	if verb != "" && verb != "device" && verb != "folder" && verb != "file" && verb != "network" {
		capVerb := verb
		if verb == "vd" && len(rest) >= 1 && strings.EqualFold(rest[0], "run") {
			capVerb = "vd run"
		}
		if gErr := refuseUnsupportedGuardrails(capVerb, gCaps); gErr != nil {
			usageFailure(capVerb, args, "%v", gErr)
			return errLineFailed
		}
		if verb != "fdsec" && verb != "vd" && verb != "backup" {
			if rErr := refuseUnsupportedResume(verb, rOpts); rErr != nil {
				usageFailure(verb, args, "%v", rErr)
				return errLineFailed
			}
		}
	}

	switch verb {
	case "device", "folder", "file", "network":
		// `folder <src> copy <dst>` is a copy: the operation says what can
		// resume, not the word that names the kind of target.
		resumeVerb := verb
		if len(rest) >= 2 && isOperationWord(rest[1]) {
			resumeVerb, _ = canonicalGenericOp(rest[1], rest[2:])
		}
		if rErr := refuseUnsupportedResume(resumeVerb, rOpts); rErr != nil {
			usageFailure(resumeVerb, args, "%v", rErr)
			return errLineFailed
		}
		cmdType := map[string]CommandType{"device": CommandDevice, "folder": CommandFolder, "file": CommandFile, "network": CommandNetwork}[verb]
		if len(rest) >= 2 {
			if opName, _ := canonicalGenericOp(rest[1], rest[2:]); opName != "info" {
				if gErr := refuseUnsupportedGuardrails(opName, gCaps); gErr != nil {
					usageFailure(opName, args, "%v", gErr)
					return errLineFailed
				}
			} else if gErr := refuseUnsupportedGuardrails("info", gCaps); gErr != nil {
				usageFailure(opName, args, "%v", gErr)
				return errLineFailed
			}
		} else if gErr := refuseUnsupportedGuardrails("info", gCaps); gErr != nil {
			usageFailure(verb, args, "%v", gErr)
			return errLineFailed
		}
		// No flag of the set is defined, and ExitOnError used to exit past the
		// result, the history and --pause on a folder named `-old` (CLI-23).
		fs := flag.NewFlagSet(verb, flag.ContinueOnError)
		fs.SetOutput(os.Stdout)
		before := runProblemCount()
		runGenericCommand(fs, cmdType, rest, hl)
		if runProblemCount() > before {
			return errLineFailed
		}
		return nil

	case "fdsec":
		if err := handleFdsecCommand(rest, hl); err != nil {
			reportFdsecError(err, hl)
			return err
		}
		hl.SetSuccess()
		return nil

	case "vd":
		if err := handleVdCommand(rest, hl, batch); err != nil {
			reportVdError(err, hl)
			return err
		}
		hl.SetSuccess()
		return nil

	case "check-duplicates":
		if len(rest) < 1 {
			usageFailure("check-duplicates", args, "usage: filedo cd <dir1> [<dir2>...] [options], filedo <target> cd [options], or filedo cd from list|plan <file> [options]")
			return errLineFailed
		}
		if strings.EqualFold(rest[0], "from") {
			hl.SetCommand("check-duplicates", "from", "check-duplicates")
			beginRun(runActs, "check-duplicates", "from", args)
			restoreModes, rmErr := applyPendingRunModes("check-duplicates")
			if rmErr != nil {
				reportRunError(rmErr, hl)
				return rmErr
			}
			defer restoreModes()
			if err := handleCheckDuplicatesCommand(args); err != nil {
				reportRunError(err, hl)
				return err
			}
			hl.SetSuccess()
			return nil
		}
		roots, dupOpts, splitErr := splitVerbFirstDupArgs(rest)
		if splitErr != nil {
			usageFailure("check-duplicates", args, "%v", splitErr)
			return errLineFailed
		}
		targetLabel := summarizeTargetList(roots)
		if targetLabel == "" {
			targetLabel = "multi-root"
		}
		hl.SetCommand("check-duplicates", targetLabel, "check-duplicates")
		hl.SetParameter("args", redactCredentialArgs(args))
		beginRun(runJudges, "check-duplicates", targetLabel, args)
		restoreModes, rmErr := applyPendingRunModes("check-duplicates")
		if rmErr != nil {
			reportRunError(rmErr, hl)
			return rmErr
		}
		defer restoreModes()
		if err := findDuplicatesUsingPackageRoots(roots, dupOpts); err != nil {
			reportRunError(err, hl)
			return err
		}
		hl.SetSuccess()
		return nil

	case "hist":
		if aErr := refuseAtomicOnReadOnly("hist", "listing command history is read-only"); aErr != nil {
			beginRun(runActs, "hist", "", args)
			reportRunError(aErr, hl)
			return aErr
		}
		if dryOpts.DryRun {
			err := refuseDryRunOnReadOnly("hist", "listing command history is read-only")
			if err != nil {
				beginRun(runActs, "hist", "", args)
				reportRunError(err, hl)
				return err
			}
			return nil
		}
		if dryOpts.PlanOut != "" {
			err := refusePlanOutUnsupported("hist")
			beginRun(runActs, "hist", "", args)
			reportRunError(err, hl)
			return err
		}
		if !pendingRunModes.IsDefault() {
			err := validateRunModes("hist", pendingRunModes)
			beginRun(runActs, "hist", "", args)
			reportRunError(err, hl)
			return err
		}
		if jsonOutputMode || isReceiptEnabled() {
			beginRun(runActs, "hist", "", args)
			if err := handleHistoryCommandJSON(args); err != nil {
				reportRunError(err, hl)
				return err
			}
			if !jsonOutputMode {
				_ = handleHistoryCommand(args)
			}
			return nil
		}
		// Listing the history is not a run: no history line, no events.
		if err := handleHistoryCommand(args); err != nil {
			beginRun(runActs, "hist", "", args)
			reportRunError(err, hl)
			return err
		}
		return nil

	case "from":
		filePath, opts, parseErr := parseBatchArgs(rest)
		if parseErr != nil {
			beginRun(runActs, "batch", filePath, args)
			hl.SetCommand("batch", filePath, "batch")
			reportRunError(parseErr, hl)
			return parseErr
		}
		hl.SetCommand("batch", filePath, "batch")
		beginRun(runActs, "batch", filePath, args)
		restoreModes, rmErr := applyPendingRunModes("from")
		if rmErr != nil {
			reportRunError(rmErr, hl)
			return rmErr
		}
		defer restoreModes()
		if err := executeFromFileWithOptions(filePath, opts, hl); err != nil {
			reportRunError(err, hl)
			return err
		}
		return nil

	case "chain":
		if err := handleChainCommand(rest, hl); err != nil {
			reportRunError(err, hl)
			return err
		}
		return nil

	case "ui", "dm":
		if aErr := refuseAtomicOnReadOnly(verb, "launching the window is not an atomic file transaction"); aErr != nil {
			beginRun(runActs, verb, "", args)
			reportRunError(aErr, hl)
			return aErr
		}
		if dryOpts.DryRun {
			err := refuseDryRunOnReadOnly(verb, "launching the window is not a dry-runnable file mutation")
			if err != nil {
				beginRun(runActs, verb, "", args)
				reportRunError(err, hl)
				return err
			}
			return nil
		}
		if dryOpts.PlanOut != "" {
			err := refusePlanOutUnsupported(verb)
			beginRun(runActs, verb, "", args)
			reportRunError(err, hl)
			return err
		}
		if !pendingRunModes.IsDefault() {
			err := validateRunModes(verb, pendingRunModes)
			beginRun(runActs, verb, "", args)
			reportRunError(err, hl)
			return err
		}
		if jsonOutputMode {
			alt := "filedo show --json"
			if verb == "dm" {
				alt = "filedo disk-manager show --json"
			}
			return refuseUnsupportedJSON(verb, args, fmt.Sprintf("%s does not support --json; run %s instead", verb, alt))
		}
		// `dm` is the Disk Manager window of the same shell: filedo_win.exe
		// --disks (SP-0063). Both spell the GUI out beside this executable;
		// -ui and -dm are the dashed spellings of the same two verbs.
		launchArgs := rest
		what := "the UI shell"
		if verb == "dm" {
			launchArgs = append([]string{"--disks"}, rest...)
			what = "the Disk Manager"
		}
		if batch {
			usageFailure(verb, args, "cannot launch %s from a batch file", what)
			return errLineFailed
		}
		hl.SetCommand(verb, "", verb)
		beginRun(runActs, verb, "", args)
		if err := uiLauncher(launchArgs...); err != nil {
			fmt.Fprintf(os.Stderr, "GUI is available as filedo_win.exe (download from https://github.com/SerZhyAle/FileDO/releases)\n")
			reportRunError(err, hl)
			return err
		}
		hl.SetSuccess()
		return nil

	case "backup":
		// A restorable copy of a folder, a drive or a share (SP-0198); the
		// verbs record through outcome.go like every other.
		return finishVerb(handleBackupCommand(rest, hl), hl)

	case "archive":
		return finishVerb(handleArchiveCommand(rest, hl), hl)

	case "offload":
		return finishVerb(handleOffloadCommand(rest, hl), hl)

	case "mirror":
		return finishVerb(handleMirrorCommand(rest, hl), hl)

	case "restore":
		return finishVerb(handleRestoreCommand(rest, hl), hl)

	case "rehash":
		return finishVerb(handleRehashCommand(rest, hl), hl)

	case "list":
		if aErr := refuseAtomicOnReadOnly("list", "listing directory contents is read-only"); aErr != nil {
			beginRun(runActs, "list", "", args)
			reportRunError(aErr, hl)
			return aErr
		}
		return finishVerb(handleListCommand(rest, hl), hl)

	case "select":
		return finishVerb(handleSelectCommand(rest, hl), hl)

	case "sizes":
		if aErr := refuseAtomicOnReadOnly("sizes", "measuring directory sizes is read-only"); aErr != nil {
			beginRun(runActs, "sizes", "", args)
			reportRunError(aErr, hl)
			return aErr
		}
		return finishVerb(handleSizesCommand(rest, hl), hl)

	case "hash":
		if aErr := refuseAtomicOnReadOnly("hash", "hashing files is read-only"); aErr != nil {
			beginRun(runActs, "hash", "", args)
			reportRunError(aErr, hl)
			return aErr
		}
		return finishVerb(handleHashCommand(rest, hl), hl)

	case "delete":
		return finishVerb(handleDeleteCommand(rest, hl), hl)

	case "mkdir":
		return finishVerb(handleMkdirCommand(rest, hl), hl)

	case "move":
		return finishVerb(handleMoveCommand(rest, hl), hl)

	case "undo":
		if aErr := refuseAtomicOnReadOnly("undo", "undo itself reverses an earlier run; it does not take --atomic"); aErr != nil {
			beginRun(runActs, "undo", "", args)
			reportRunError(aErr, hl)
			return aErr
		}
		return finishVerb(handleUndoCommand(rest, hl), hl)

	case "replace-text":
		return finishVerb(handleReplaceTextCommand(rest, hl), hl)

	case "text-info":
		if aErr := refuseAtomicOnReadOnly("text-info", "inspecting text encoding is read-only"); aErr != nil {
			beginRun(runActs, "text-info", "", args)
			reportRunError(aErr, hl)
			return aErr
		}
		return finishVerb(handleTextInfoCommand(rest, hl), hl)

	case "read-text":
		if aErr := refuseAtomicOnReadOnly("read-text", "reading a text file is read-only"); aErr != nil {
			beginRun(runActs, "read-text", "", args)
			reportRunError(aErr, hl)
			return aErr
		}
		return finishVerb(handleReadTextCommand(rest, hl), hl)

	case "wait":
		if aErr := refuseAtomicOnReadOnly("wait", "waiting on locks is read-only"); aErr != nil {
			beginRun(runActs, "wait", "", args)
			reportRunError(aErr, hl)
			return aErr
		}
		return finishVerb(handleWaitCommand(rest, hl), hl)
	case "query":
		if aErr := refuseAtomicOnReadOnly("query", "querying host or drive state is read-only"); aErr != nil {
			beginRun(runActs, "query", "", args)
			reportRunError(aErr, hl)
			return aErr
		}
		return finishVerb(handleQueryCommand(rest, hl), hl)
	case "apply":
		return finishVerb(handleApplyCommand(rest, hl), hl)
	case "receipt":
		return finishVerb(handleReceiptCommand(rest, hl), hl)
	case "vm":
		if aErr := refuseAtomicOnReadOnly("vm", "a guest's power state cannot be rolled back"); aErr != nil {
			beginRun(runActs, "vm", "", args)
			reportRunError(aErr, hl)
			return aErr
		}
		return finishVerb(handleVMCommand(rest, hl), hl)

	case "check":
		if len(rest) < 1 {
			usageFailure(lower, args, "CHECK command requires a folder or a file path")
			return errLineFailed
		}
		if aErr := refuseAtomicOnReadOnly("check", "check is a read sweep, not an atomic write transaction"); aErr != nil {
			beginRun(runJudges, "check", rest[0], args)
			reportRunError(aErr, hl)
			return aErr
		}
		if err := refusePlanOutUnsupported("check"); err != nil {
			beginRun(runJudges, "check", rest[0], args)
			reportRunError(err, hl)
			return err
		}
		hl.SetCommand("check", rest[0], "check")
		beginRun(runJudges, "check", rest[0], args)
		restoreModes, rmErr := applyPendingRunModes("check")
		if rmErr != nil {
			reportRunError(rmErr, hl)
			return rmErr
		}
		defer restoreModes()
		checkArgs := rest[1:]
		if dryOpts.DryRun {
			checkArgs = append(append([]string{}, checkArgs...), "--dry-run")
		}
		// The uniform caps reach check through its own flags: --max-files keeps
		// today's stop-cap behaviour, --max-duration is the honest budget
		// (FILEDO-0324 3.2/3.4).
		if g := activeGuardrails(); g.MaxFiles > 0 {
			checkArgs = append(checkArgs, "--max-files", fmt.Sprintf("%d", g.MaxFiles))
		}
		if g := activeGuardrails(); g.MaxDuration > 0 {
			checkArgs = append(checkArgs, "--max-duration", g.MaxDuration.String())
		}
		return finishVerb(HandleCheckArgs(rest[0], checkArgs), hl)
	}

	// The two-path verbs. judge marks a verb's opt-in judging mode: when it
	// returns true for the extra words the run opens as runJudges and the
	// verdict can be Passed or Failed - compare's is --strict (SP-0130 D1).
	twoPath := map[string]struct {
		op    string
		judge func(extra []string) bool
		run   func(src, dst string, extra []string) error
	}{
		"compare": {"compare", compareStrictRequested, func(s, d string, x []string) error { return handleCompareCommand(s, d, x...) }},
		"copy": {"auto-copy", nil, func(s, d string, x []string) error {
			return runTwoPathCopy("copy", s, d, x, handleAutoCopyCommand)
		}},
		"fastcopy": {"fastcopy", nil, func(s, d string, x []string) error {
			return runTwoPathCopy("fastcopy", s, d, x, handleFastCopyCommand)
		}},
		"synccopy": {"synccopy", nil, func(s, d string, x []string) error {
			return runTwoPathCopy("synccopy", s, d, x, handleSyncCopyCommand)
		}},
		"balanced": {"balanced", nil, func(s, d string, x []string) error {
			return runTwoPathCopy("balanced", s, d, x, handleBalancedCopyCommand)
		}},
		"maxcopy": {"maxcopy", nil, func(s, d string, x []string) error {
			return runTwoPathCopy("maxcopy", s, d, x, handleMaxCopyCommand)
		}},
		"smartcopy": {"smartcopy", nil, func(s, d string, x []string) error {
			return runTwoPathCopy("smartcopy", s, d, x, handleSmartCopyCommand)
		}},
		"safecopy": {"safecopy", nil, func(s, d string, x []string) error {
			return runTwoPathCopy("safecopy", s, d, x, SafeCopy)
		}},
	}
	if tp, ok := twoPath[verb]; ok {
		if len(rest) < 2 {
			usageFailure(lower, args, "%s requires source and target paths", verb)
			return errLineFailed
		}
		hl.SetCommand(tp.op, rest[0], tp.op)
		kind := runActs
		if tp.judge != nil && tp.judge(rest[2:]) {
			kind = runJudges
		}
		beginRun(kind, tp.op, rest[0], args)
		restoreModes, rmErr := applyPendingRunModes(tp.op)
		if rmErr != nil {
			reportRunError(rmErr, hl)
			return rmErr
		}
		defer restoreModes()
		return finishVerb(tp.run(rest[0], rest[1], rest[2:]), hl)
	}

	usageFailure(lower, args, "Unknown command %q", first)
	return errUnknownCommand
}

func runTwoPathCopy(verb, s, d string, x []string, direct func(string, string) error) error {
	if err := validatePlanOutForNonCD(verb); err != nil {
		return err
	}
	if err := parseCopyFlags(verb, x); err != nil {
		return err
	}
	if scope := activeGuardrails().scope(); scope.MaxFiles > 0 || scope.MaxBytes > 0 {
		files, bytes, cerr := countGuardTreeFiltered(s, copyExcludes)
		if cerr != nil {
			return cerr
		}
		if gerr := refuseGuardrailPreflight(verb, files, bytes, scope); gerr != nil {
			return gerr
		}
	}
	if isDryRun() {
		return runCopyDryRun(verb, s, d, copyConflictPolicy, copyAllowPermanent, activeDryRun().PlanOut)
	}
	if copyConflictPolicy != ConflictDefault && copyConflictPolicy != ConflictKeep {
		return runCopyWithPolicy(verb, s, d, copyConflictPolicy, copyAllowPermanent)
	}
	return direct(s, d)
}

var errLineFailed = errors.New("the command failed")

// finishVerb ends a verb that returned an error or nil.
func finishVerb(err error, hl *HistoryLogger) error {
	if err != nil {
		reportRunError(err, hl)
		return err
	}
	hl.SetSuccess()
	return nil
}

// canonicalBatchVerb resolves the canonical FileDO verb name for a batch line
// without executing it (used as a fallback for skipped lines and early-exit
// lines that returned before calling beginRun) (FILEDO-0318).
func canonicalBatchVerb(args []string) string {
	if len(args) == 0 {
		return ""
	}
	if filtered, _, err := extractReceiptFlags(args); err == nil && len(filtered) > 0 {
		args = filtered
	}
	if filtered, _, err := extractDryRunFlags(args); err == nil && len(filtered) > 0 {
		args = filtered
	}
	if filtered, _, err := extractLockRetryFlags(args); err == nil && len(filtered) > 0 {
		args = filtered
	}
	if filtered, _, err := extractAtomicFlags(args); err == nil && len(filtered) > 0 {
		args = filtered
	}
	if filtered, _, err := extractRunModeFlags(args); err == nil && len(filtered) > 0 {
		args = filtered
	}
	if filtered, _, err := extractGuardrailFlags(args); err == nil && len(filtered) > 0 {
		args = filtered
	}
	first := args[0]
	lower := strings.ToLower(first)
	if isHelpWord(first) {
		return "help"
	}
	if len(args) >= 2 && isFdsecOp(args[1]) {
		switch strings.ToLower(args[1]) {
		case "secure", "sec":
			return "secure"
		case "unsecure", "uns", "unsec":
			return "unsecure"
		case "reveal", "rev":
			return "reveal"
		}
	}
	if vdClaims(args) {
		if v, ok := vdVerbOf(args[1]); ok {
			return "vd " + v.name
		}
	}
	if v := verbOf(first); v != "" {
		switch v {
		case "from":
			return "batch"
		case "copy":
			return "auto-copy"
		case "fdsec":
			if len(args) >= 2 {
				return "fdsec " + redactCredentialTarget(strings.ToLower(args[1]))
			}
			return "fdsec"
		case "vd":
			if len(args) >= 2 {
				if vv, ok := vdVerbOf(args[1]); ok {
					return "vd " + vv.name
				}
				return "vd " + redactCredentialTarget(strings.ToLower(args[1]))
			}
			return "vd"
		case "device", "folder", "file", "network":
			if len(args) >= 3 && isOperationWord(args[2]) {
				op, _ := canonicalGenericOp(args[2], args[3:])
				return op
			}
			return "info"
		default:
			return v
		}
	}
	if len(args) >= 2 && isOperationWord(args[1]) {
		op, _ := canonicalGenericOp(args[1], args[2:])
		return op
	}
	return redactCredentialTarget(lower)
}

// executeInternalCommand runs one batch line through the one dispatch, with a
// history entry of its own.
func executeInternalCommand(args []string) error {
	_, err := executeBatchStep(0, args)
	return err
}

// executeBatchStep runs one batch line inside an isolated lineOutcome, records
// its per-line history entry, and returns the step's structured outcome
// snapshot (FILEDO-0318).
func executeBatchStep(stepNum int, args []string) (batchStepResult, error) {
	step, _, err := executeBatchStepWithHistory(stepNum, args, nil)
	return step, err
}

// executeBatchStepWithHistory runs one batch or chain step inside an isolated
// lineOutcome, masks any sealed/hidden bound paths from history and echoes, and
// returns both the structured step result and its privacy-safe history snapshot.
func executeBatchStepWithHistory(stepNum int, args []string, hiddenPaths []string) (batchStepResult, historyOutcomeSnapshot, error) {
	if len(args) == 0 {
		return batchStepResult{}, historyOutcomeSnapshot{}, fmt.Errorf("empty command")
	}
	rememberCredentialValues(args)
	redactedCmd := strings.Join(redactCredentialArgs(args), " ")
	for _, hp := range hiddenPaths {
		if hp != "" {
			redactedCmd = strings.ReplaceAll(redactedCmd, hp, filepath.Dir(hp))
		}
	}
	fallbackVerb := canonicalBatchVerb(args)

	// A batch of several lines ends with rule 11's digit (AUD-29-F1).
	noteBatchLine()
	internalLogger := NewHistoryLogger(append([]string{"filedo"}, args...))
	for _, hp := range hiddenPaths {
		if hp != "" {
			internalLogger.HideTarget(hp)
			runHideTargetPath(hp)
		}
	}
	savedHist := activeHistoryLogger
	activeHistoryLogger = internalLogger
	defer func() {
		activeHistoryLogger = savedHist
		internalLogger.Finish()
	}()

	savedPending := pendingRunModes
	savedActive := activeRunModes()
	savedDry := activeDryRun()
	savedLockRetry := activeLockRetry()
	savedAtomic := activeAtomic()
	savedResume := activeResume()
	defer func() {
		pendingRunModes = savedPending
		setActiveRunModes(savedActive)
		setActiveDryRun(savedDry)
		setActiveLockRetry(savedLockRetry)
		setActiveAtomic(savedAtomic)
		setActiveResume(savedResume)
	}()

	// Each batch line asks for --precount, --resume, --reset, --on-conflict, replace and --permanent on its own; none inherits them.
	copyPrecount = false
	copyResume = false
	copyReset = false
	copyReplace = false
	copyConflictPolicy = ConflictDefault
	copyAllowPermanent = false

	beginBatchLine()
	var lineErr error
	filteredArgs, lineModes, rmErr := extractRunModeFlags(args)
	if rmErr != nil {
		usageFailure("batch", args, "%v", rmErr)
		internalLogger.SetCommand("batch", "", "batch")
		internalLogger.SetError(rmErr)
		lineErr = errLineFailed
	} else if mergedModes, mergeErr := savedPending.Merge(lineModes); mergeErr != nil {
		usageFailure("batch", args, "%v", mergeErr)
		internalLogger.SetCommand("batch", "", "batch")
		internalLogger.SetError(mergeErr)
		lineErr = errLineFailed
	} else {
		pendingRunModes = mergedModes
		lineErr = dispatchLine(filteredArgs, internalLogger, true)
	}

	elapsed := time.Since(internalLogger.startTime)
	if elapsed < 0 {
		elapsed = 0
	}
	step, histSnap := finishBatchLine(stepNum, redactedCmd, fallbackVerb, elapsed.Milliseconds(), lineErr)
	internalLogger.ApplyOutcomeSnapshot(histSnap)

	if lineErr != nil {
		return step, histSnap, lineErr
	}
	if step.ExitCode != 0 {
		return step, histSnap, errLineFailed
	}
	return step, histSnap, nil
}
