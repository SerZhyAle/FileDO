package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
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
		{"prune", list_of_flags_for_prune},
		{"move", list_of_flags_for_move},
		{"undo", list_of_flags_for_undo},
		{"replace-text", list_of_flags_for_replace_text},
		{"text-info", list_of_flags_for_text_info},
		{"read-text", list_of_flags_for_read_text},
		{"write-text", list_of_flags_for_write_text},
		{"find-text", list_of_flags_for_find_text},
		{"data", list_of_flags_for_data},
		{"wait", list_of_flags_for_wait},
		{"probe", list_of_flags_for_probe},
		{"ping", list_of_flags_for_ping},
		{"checkup", list_of_flags_for_checkup},
		{"fetch", list_of_flags_for_fetch},
		{"run", list_of_flags_for_run},
		{"query", list_of_flags_for_query},
		{"apply", list_of_flags_for_apply},
		{"receipt", list_of_flags_for_receipt},
		{"vm", list_of_flags_for_vm},
		{"power", list_of_flags_for_power},
		{"mkdir", list_of_flags_for_mkdir},
		{"link", list_of_flags_for_link},
		{"split", list_of_flags_for_split},
		{"combine", list_of_flags_for_combine},
		{"eject", list_of_flags_for_eject},
		{"attrib", list_of_flags_for_attrib},
		{"touch", list_of_flags_for_touch},
		{"unblock", list_of_flags_for_unblock},
		{"assistant", list_of_flags_for_assistant},
		{"holders", list_of_flags_for_holders},
		{"lock", list_of_flags_for_lock},
		{"watch", list_of_flags_for_watch},
		{"tail", list_of_flags_for_tail},
		{"exists", list_of_flags_for_exists},
		{"tempdir", list_of_flags_for_tempdir},
		{"process", list_of_flags_for_process},
		{"android", list_of_flags_for_android},
		{"agents", list_of_flags_for_agents},
		{"session", list_of_flags_for_session},
		{"devices", list_of_flags_for_devices},
		{"gateway", list_of_flags_for_gateway},
		{"priv", list_of_flags_for_priv},
		{"shell", list_of_flags_for_shell},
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
//   - Only an ASCII letter, alone (when no folder or file of that name exists
//     in the current directory) or followed by `:`, `:\` or `:/`, is a device.
//     `.` is a folder, and a one-character name in another script is a name,
//     not a drive (the old byte test panicked on `я`).
//   - Anything else is a folder or a file if it exists.
//
// A word that names nothing is an error: "does not exist" when it looks like
// a path, "unknown command" when it does not.
// isRawDevicePath reports whether word names a raw device or device object
// in the Windows device namespace (\\.\PhysicalDrive0, \\?\PhysicalDrive99,
// \\.\NUL, \\.\pipe\..., \\?\GLOBALROOT\..., \\.\X:, \\?\X:, or
// \\?\Volume{guid} without a trailing separator). Mounted paths
// (\\?\X:\..., \\.\X:\..., \\?\UNC\..., \\?\Volume{guid}\...) return false.
func isRawDevicePath(word string) bool {
	p := strings.TrimSpace(word)
	if len(p) < 4 {
		return false
	}
	normPrefix := strings.ReplaceAll(p[:4], "/", `\`)
	if normPrefix != `\\.\` && normPrefix != `\\?\` {
		return false
	}
	rest := strings.ReplaceAll(p[4:], "/", `\`)
	if len(rest) >= 3 && isASCIILetter(rest[:1]) && rest[1] == ':' && rest[2] == '\\' {
		return false
	}
	if hasPrefixFold(rest, `UNC\`) {
		return false
	}
	if normPrefix == `\\?\` && hasPrefixFold(rest, `Volume{`) && strings.Contains(rest, `}\`) {
		return false
	}
	return true
}

func refuseRawDevicePath(word string) error {
	if !isRawDevicePath(word) {
		return nil
	}
	return exitClassf(10, "%s names a raw device or a device object; FileDO works on drive letters, folders, files and shares", word)
}

func refuseRawDeviceOrAbs(word string) error {
	if strings.TrimSpace(word) == "" {
		return nil
	}
	if err := refuseRawDevicePath(word); err != nil {
		return err
	}
	if abs, err := filepath.Abs(word); err == nil && isRawDevicePath(abs) {
		return exitClassf(10, "%s names a raw device or a device object; FileDO works on drive letters, folders, files and shares", word)
	}
	return nil
}

func classifyTarget(word string) (kind, target string, err error) {
	switch {
	case hasPrefixFold(word, `\\?\UNC\`) || hasPrefixFold(word, `//?/UNC/`):
		return "network", word, nil
	case strings.HasPrefix(word, `\\?\`) || strings.HasPrefix(word, `\\.\`) ||
		strings.HasPrefix(word, `//?/`) || strings.HasPrefix(word, `//./`):
		rest := word[4:]
		if driveRootSpelling.MatchString(rest) {
			return "device", deviceRootPath(rest), nil
		}
		if len(rest) >= 3 && isASCIILetter(rest[:1]) && rest[1] == ':' && (rest[2] == '\\' || rest[2] == '/') {
			return statKind(word)
		}
		if !isRawDevicePath(word) {
			return statKind(word)
		}
		return "", word, refuseRawDevicePath(word)
	case strings.HasPrefix(word, `\\`) || strings.HasPrefix(word, "//"):
		return "network", word, nil
	case isASCIILetter(word):
		if info, statErr := os.Stat(word); statErr == nil {
			if info.IsDir() {
				return "folder", word, nil
			}
			return "file", word, nil
		}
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
	return false, nil
}

// targetReadVerbs read a target and change nothing, so the word order cannot
// name a wrong target: `filedo <path> check` is `filedo check <path>`.
var targetReadVerbs = map[string]bool{"list": true, "sizes": true, "check": true, "hash": true, "text-info": true,
	"read-text": true, "find-text": true, "wait": true, "holders": true, "exists": true}

// readVerbFirst puts such a verb before its target, or returns nil.
func readVerbFirst(args []string) []string {
	if len(args) < 2 || verbOf(args[0]) != "" || !targetReadVerbs[verbOf(args[1])] || isOperationWord(args[1]) || isFdsecOp(args[1]) || vdClaims(args) {
		return nil
	}
	if _, err := os.Stat(args[0]); err != nil {
		return nil
	}
	return append([]string{args[1], args[0]}, args[2:]...)
}

func isInfoModifierWord(w string) bool {
	switch strings.ToLower(w) {
	case "short", "s", "health", "json":
		return true
	}
	return false
}

// normalizeAliasArgs rewrites unambiguous shorthand invocations into their
// canonical forms before help, guardrail, resume, and verb dispatch:
//   - `processes [opts]` -> `query processes [opts]`
//   - `query load [opts]` -> `query past load [opts]`
//   - `dir ...` -> `list ...` unless using the legacy `dir <path> <folder-op>` prefix form
func normalizeAliasArgs(args []string) []string {
	if len(args) == 0 {
		return args
	}
	switch strings.ToLower(args[0]) {
	case "processes":
		return append([]string{"query", "processes"}, args[1:]...)
	case "query":
		if len(args) >= 2 && strings.EqualFold(args[1], "load") {
			return append([]string{"query", "past", "load"}, args[2:]...)
		}
	case "dir":
		if len(args) >= 3 && !strings.HasPrefix(args[1], "-") && !isNoHistToken(args[1]) {
			if (isOperationWord(args[2]) && !isNoHistToken(args[2])) || isFdsecOp(args[2]) {
				return args
			}
		}
		return append([]string{"list"}, args[1:]...)
	}
	return args
}

// infoTargetFirst turns `info <target> ..` into `<target> info ..`: the other
// reading verbs take the word first (FILEDO-1169). A file or a folder called
// info stays the target it always was. nil means the line is something else.
func infoTargetFirst(args []string) []string {
	if len(args) < 2 || !strings.EqualFold(args[0], "info") {
		return nil
	}
	if _, err := os.Lstat(args[0]); err == nil {
		if (isOperationWord(args[1]) && !isInfoOptionToken(args[1]) && !isInfoModifierWord(args[1]) && !isNoHistToken(args[1])) ||
			isFdsecOp(args[1]) || targetReadVerbs[verbOf(args[1])] || vdClaims(args) {
			return nil
		}
	}
	rest := args[1:]
	for i := 0; i < len(rest); i++ {
		a := rest[i]
		if a == "--" {
			if i+1 < len(rest) {
				out := append([]string{rest[i+1], args[0]}, rest[:i]...)
				return append(out, rest[i+2:]...)
			}
			return nil
		}
		if isNoHistToken(a) || isInfoModifierWord(a) {
			continue
		}
		if strings.HasPrefix(a, "-") {
			if (strings.EqualFold(a, "--also") || strings.EqualFold(a, "-also")) && i+1 < len(rest) {
				i++
			}
			continue
		}
		out := append([]string{a, args[0]}, rest[:i]...)
		return append(out, rest[i+1:]...)
	}
	return nil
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

	// Extract --from-host / --to-host (always) and --host (except on `query ports`,
	// which owns --host for bind-address selection) before local flag extractors
	// so remote options like --max-bytes / --max-files are forwarded verbatim.
	crossArgs, crossOpts, chErr := extractCrossHostFlags(args, !argsTargetQueryPorts(args))
	if chErr != nil {
		usageFailure("unknown", args, "%v", chErr)
		return errLineFailed
	}
	if crossOpts.HasFrom || crossOpts.HasTo {
		if handled, err := dispatchCrossHostCLI(crossArgs, crossOpts, receiptOpts, hl, batch); handled {
			return err
		}
		args = crossArgs
	} else if crossOpts.HasHost {
		return dispatchRemoteCLI(crossArgs, crossOpts.Host, receiptOpts, hl, batch)
	}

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
		if !lineIsUTF8(strings.Join(args, " ")) {
			usageFailure("batch", args, "%s", notUTF8Text)
			return errLineFailed
		}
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
		args = slices.DeleteFunc(slices.Clone(args), isNoHistSwitch) // help is never recorded
		if len(args) > 1 {
			if jsonOutputMode {
				found, err := recordHelpQueryJSON(args[1:], args)
				if err != nil {
					return err
				}
				if found {
					return nil
				}
				usageFailure("help", args, "Unknown command %q. Run 'filedo -?' or 'filedo commands' to list commands.", strings.Join(args[1:], " "))
				return errUnknownCommand
			}
			if text, ok := renderHelpForQuery(args[1:]); ok {
				fmt.Println(text)
				return nil
			}
			usageFailure("help", args, "Unknown command %q. Run 'filedo -?' or 'filedo commands' to list commands.", strings.Join(args[1:], " "))
			return errUnknownCommand
		}
		if jsonOutputMode {
			return recordHelpOverviewJSON(contains(list_fo_flags_for_short_help, lower), args)
		}
		if contains(list_fo_flags_for_short_help, lower) {
			fmt.Println(shortUsage)
		} else {
			fmt.Println(fullUsageText())
		}
		return nil
	}

	// `task help` is the help of the task commands.
	if taskClaims(args) && strings.EqualFold(args[1], "help") && !slices.ContainsFunc(args[2:], func(a string) bool { return !isNoHistToken(a) }) {
		args = []string{"task", "show", "--help"}
	}
	args = normalizeAliasArgs(args)
	first, lower = args[0], strings.ToLower(args[0])

	if helpQuery, ok := extractCommandHelpQuery(args); ok {
		if blocked, err := refuseCrossCuttingOnHelp(args, receiptOpts, rOpts, gCaps, dryOpts, hl); blocked {
			return err
		}
		if jsonOutputMode {
			found, err := recordHelpQueryJSON(helpQuery, args)
			if err != nil {
				return err
			}
			if found {
				return nil
			}
			usageFailure("help", args, "Unknown command %q. Run 'filedo -?' or 'filedo commands' to list commands.", strings.Join(helpQuery, " "))
			return errUnknownCommand
		}
		if text, found := renderHelpForQuery(helpQuery); found {
			fmt.Println(text)
			return nil
		}
		usageFailure("help", args, "Unknown command %q. Run 'filedo -?' or 'filedo commands' to list commands.", strings.Join(helpQuery, " "))
		return errUnknownCommand
	}

	// `task` is a verb only before its own subcommands (taskClaims), so it is
	// not in verbOf: a folder of that name stays a target.
	if taskClaims(args) {
		if gErr := refuseUnsupportedGuardrails("task", gCaps); gErr != nil {
			usageFailure("task", args, "%v", gErr)
			return errLineFailed
		}
		if rErr := refuseUnsupportedResume("task", rOpts); rErr != nil {
			usageFailure("task", args, "%v", rErr)
			return errLineFailed
		}
		if strings.EqualFold(args[1], "show") {
			if aErr := refuseAtomicOnReadOnly("task", "reading a scheduled task is read-only"); aErr != nil {
				beginRun(runActs, "task", "", args)
				reportRunError(aErr, hl)
				return aErr
			}
		}
		return finishVerb(handleTaskCommand(args[1:], hl), hl)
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

	// Several items, a list file, --only or --allow-missing answer in rows.
	if line := infoBatchLine(args); line != nil {
		return finishVerb(runInfoBatch(line, args, hl), hl)
	}
	t := infoTargetFirst(args)
	if t == nil {
		t = readVerbFirst(args)
	}
	if t != nil {
		args = t
		first, lower = args[0], strings.ToLower(args[0])
	}

	if rOpts.Any() && verbOf(first) == "" {
		if verbOf(first) != "shell" && len(args) >= 2 && isFdsecOp(args[1]) {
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
	// (`*.txt secure`) never passes os.Stat. `filedo shell reveal <path>` is
	// the shell verb, never a target-first fdsec reveal.
	if verbOf(first) != "shell" {
		if handled, err := fdsecDispatchTarget(args, hl); handled {
			if err != nil {
				reportFdsecError(err, hl)
				return err
			}
			hl.SetSuccess()
			return nil
		}
	}

	if itemsFromRequested(args[1:]) {
		switch {
		case verbOf(first) == "hash":
			return dispatchItemSelection("hash", args, hl)
		case lower == "secure" || lower == "sec":
			return dispatchItemSelection("secure", args, hl)
		case contains(list_of_flags_for_wipe, lower):
			return dispatchItemSelection("wipe", args, hl)
		}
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
	// A list file of items (FILEDO-0413) becomes the verb's own item list
	// here, in-process, so a selection of any size never meets the Windows
	// command-line limit and stays one run, one undo and one Recycle Bin batch.
	// `chain` hands its list file to its steps itself (chain_saved.go).
	// A pair manifest (FILEDO-1606) carries its own paths, so it is taken before
	// the positional forms of copy and move.
	if (verb == "move" || verb == "balanced" || strings.HasSuffix(verb, "copy")) && mapFromRequested(rest) {
		return finishVerb(runMapFrom(verb, rest, args, hl), hl)
	}
	if verb == "list" && queriesFromRequested(rest) {
		return finishVerb(runListQueries(rest, args, hl), hl)
	}
	listUsed := verb != "chain" && verb != "fetch" && itemsFromRequested(args)
	if listUsed {
		if verb == "" {
			xerr := exitClassf(10, "%s goes with the command word first: filedo copy %s <file> <dst>, filedo delete %s <file>", itemsFromFlag, itemsFromFlag, itemsFromFlag)
			beginRun(runActs, lower, "", args)
			reportRunError(xerr, hl)
			return xerr
		}
		expanded, xerr := expandItemsFrom(verb, rest)
		if xerr != nil {
			beginRun(runActs, verb, "", args)
			reportRunError(xerr, hl)
			return xerr
		}
		rest = expanded
		if listSelectionVerbs[verb] {
			// Move, delete and archive list a missing or refused item of the
			// list and go on with the rest (items_from_select.go).
			defer beginListSelection(verb)()
		}
	}
	// The verbs of the command manifest (appcmd.go) are reserved first words:
	// a folder of that name is not their target. They ask the running window
	// program and answer with an exit code of their own, so a batch line
	// cannot carry one.
	if verb == "" && batch && isAppCommandWord(first) {
		usageFailure(lower, args, "%s is a command for the running FileDO window program; run filedo %s on its own, not from a batch file", lower, lower)
		return errLineFailed
	}
	// `can` and `copies` answer outside the run machinery (can_cmd.go), so a batch
	// line cannot carry one either.
	if verb == "" && batch && isProbeWord(first) {
		usageFailure(lower, args, "%s answers about FileDO itself; run filedo %s on its own, not from a batch file", lower, lower)
		return errLineFailed
	}
	if verb == "" && !batch && (isProbeWord(first) || (first == mcpWord && len(args) == 1)) {
		usageFailure(lower, args, "%s does not take run options in front of it; run filedo %s with its own options", lower, lower)
		return errUnknownCommand
	}
	if verb == "" {
		if handled, err := dispatchRegistryACL(args, hl); handled {
			return err
		}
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
				if len(args) >= 2 && isOperationWord(args[1]) && !isNoHistToken(args[1]) { // a history switch is no operation, so `zzqqnone nohist` is an unknown command (FILEDO-0462)
					op, rk := canonicalGenericOp(args[1], args[2:])
					beginRun(rk, op, first, args)
					hl.SetCommand(op, first, op)
					missErr := exitClassf(11, "target %q does not exist", first)
					reportRunError(missErr, hl)
					return missErr
				}
				if (isOperationWord(first) || isFdsecOp(first)) && !isNoHistToken(first) {
					named := "<target>"
					if len(args) >= 2 && !isNoHistSwitch(args[1]) {
						named = quoteCommandArg(args[1])
					}
					usageFailure(lower, args, "%s goes after its target: filedo %s %s (filedo help %s)", lower, named, lower, lower)
					return err
				}
				// A reserved first word with no verb behind it (`job`, `tray`) is
				// an unknown verb of the app commands (APP-COMMANDS item A.1).
				reason := reasonBadArgument
				if appCmdFirstWords[lower] {
					reason = reasonUnknownVerb
				}
				usageRefusal(lower, args, reason, "Unknown command %q. Run 'filedo -?' or 'filedo commands' for help.", first)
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
		if verb == "fetch" && len(rest) >= 1 {
			capVerb = "fetch " + strings.ToLower(rest[0])
		}
		if verb == "shell" && len(rest) >= 2 && strings.EqualFold(rest[0], "clipboard") {
			capVerb = "shell clipboard " + strings.ToLower(rest[1])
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

	rest = wholeDrives(verb, rest)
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
		if len(rest) >= 1 && isRawDevicePath(rest[0]) {
			allowedDriveRoot := false
			if verb == "device" && len(rest[0]) >= 4 {
				prefix := strings.ReplaceAll(rest[0][:4], "/", `\`)
				if (prefix == `\\.\` || prefix == `\\?\`) && driveRootSpelling.MatchString(rest[0][4:]) {
					allowedDriveRoot = true
				}
			}
			if !allowedDriveRoot {
				opName, rk := "info", runActs
				if len(rest) >= 2 && isOperationWord(rest[1]) {
					opName, rk = canonicalGenericOp(rest[1], rest[2:])
				}
				err := refuseRawDevicePath(rest[0])
				beginRun(rk, opName, rest[0], args)
				hl.SetCommand(opName, rest[0], opName)
				reportRunError(err, hl)
				return err
			}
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
		for _, root := range roots {
			if err := refuseRawDeviceOrAbs(root); err != nil {
				reportRunError(err, hl)
				return err
			}
		}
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
		return finishVerb(finishListSelection(handleArchiveCommand(rest, hl)), hl)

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
		return finishVerb(handleListCommand(rest, listUsed, hl), hl)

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

	case "checkup":
		if isAtomicMode() {
			aErr := refuseAtomicIrreversible("checkup", "written test data cannot be rolled back")
			beginRun(runJudges, "checkup", "", args)
			reportRunError(aErr, hl)
			return aErr
		}
		return finishVerb(handleCheckupCommand(rest, hl), hl)

	case "exists":
		if aErr := refuseAtomicOnReadOnly("exists", "asking whether a path exists is read-only"); aErr != nil {
			beginRun(runActs, "exists", "", args)
			reportRunError(aErr, hl)
			return aErr
		}
		return finishVerb(handleExistsCommand(rest, hl), hl)

	case "tempdir":
		if aErr := refuseAtomicOnReadOnly("tempdir", "TEMP settings are not a file transaction"); aErr != nil {
			beginRun(runActs, "tempdir", "", args)
			reportRunError(aErr, hl)
			return aErr
		}
		return finishVerb(handleTempdirCommand(rest, hl), hl)

	case "holders":
		if aErr := refuseAtomicOnReadOnly("holders", "looking up who holds a file is read-only"); aErr != nil {
			beginRun(runActs, "holders", "", args)
			reportRunError(aErr, hl)
			return aErr
		}
		return finishVerb(handleHoldersCommand(rest, hl), hl)

	case "lock":
		if aErr := refuseAtomicOnReadOnly("lock", "a lock is taken and released on its own, not as a file transaction"); aErr != nil {
			beginRun(runActs, "lock", "", args)
			reportRunError(aErr, hl)
			return aErr
		}
		return finishVerb(handleLockCommand(rest, hl), hl)

	case "agents":
		if aErr := refuseAtomicOnReadOnly("agents", "agent coordination messages are not an atomic file transaction"); aErr != nil {
			beginRun(runActs, "agents", "", args)
			reportRunError(aErr, hl)
			return aErr
		}
		return finishVerb(handleAgentsCommand(rest, hl), hl)

	case "session":
		if aErr := refuseAtomicOnReadOnly("session", "managed process sessions are not an atomic file transaction"); aErr != nil {
			beginRun(runActs, "session", "", args)
			reportRunError(aErr, hl)
			return aErr
		}
		return finishVerb(handleSessionCommand(rest, hl), hl)

	case "gateway":
		if aErr := refuseAtomicOnReadOnly("gateway", "the resident engine is not an atomic file transaction"); aErr != nil {
			beginRun(runActs, "gateway", "", args)
			reportRunError(aErr, hl)
			return aErr
		}
		return finishVerb(handleGatewayCommand(rest, hl), hl)

	case "priv":
		if aErr := refuseAtomicOnReadOnly("priv", "privileged service operations use their own rollback snapshots, not --atomic"); aErr != nil {
			beginRun(runActs, "priv", "", args)
			reportRunError(aErr, hl)
			return aErr
		}
		return finishVerb(handlePrivCommand(rest, hl), hl)

	case "shell":
		if aErr := refuseAtomicOnReadOnly("shell", "desktop shell operations are not an atomic file transaction"); aErr != nil {
			beginRun(runActs, "shell", "", args)
			reportRunError(aErr, hl)
			return aErr
		}
		return finishVerb(handleShellCommand(rest, hl), hl)

	case "devices":
		if aErr := refuseAtomicOnReadOnly("devices", "device operations are not an atomic file transaction"); aErr != nil {
			beginRun(runActs, "devices", "", args)
			reportRunError(aErr, hl)
			return aErr
		}
		return finishVerb(handleDevicesCommand(rest, hl), hl)

	case "watch", "tail":
		verb := verbOf(lower)
		if aErr := refuseAtomicOnReadOnly(verb, "watching changes is read-only"); aErr != nil {
			beginRun(runActs, verb, "", args)
			reportRunError(aErr, hl)
			return aErr
		}
		if verb == "watch" {
			return finishVerb(handleWatchCommand(rest, hl), hl)
		}
		return finishVerb(handleTailCommand(rest, hl), hl)

	case "process":
		if aErr := refuseAtomicOnReadOnly("process", "stopping processes cannot be rolled back as a file transaction"); aErr != nil {
			beginRun(runActs, "process", "", args)
			reportRunError(aErr, hl)
			return aErr
		}
		return finishVerb(handleProcessCommand(rest, hl), hl)

	case "delete":
		defer beginTargetSelection("delete")()
		return finishVerb(finishListSelection(handleDeleteCommand(rest, hl)), hl)

	case "prune":
		if isAtomicMode() {
			aErr := refuseAtomicIrreversible("prune", "a retention cleanup is not an atomic file transaction")
			beginRun(runActs, "prune", "", args)
			reportRunError(aErr, hl)
			return aErr
		}
		return finishVerb(handlePruneCommand(rest, hl), hl)

	case "mkdir":
		return finishVerb(handleMkdirCommand(rest, hl), hl)

	case "link":
		return finishVerb(handleLinkCommand(rest, hl), hl)

	case "split":
		return finishVerb(handleSplitCommand(rest, hl), hl)

	case "combine":
		return finishVerb(handleCombineCommand(rest, hl), hl)

	case "eject":
		return finishVerb(handleEjectCommand(rest, hl), hl)

	case "attrib":
		return finishVerb(handleAttribCommand(rest, hl), hl)

	case "touch":
		return finishVerb(handleTouchCommand(rest, hl), hl)

	case "unblock":
		return finishVerb(handleUnblockCommand(rest, hl), hl)

	case "assistant":
		if isAtomicMode() {
			aErr := refuseAtomicIrreversible("assistant", "starting an assistant cannot be rolled back")
			beginRun(runActs, "assistant", "", args)
			reportRunError(aErr, hl)
			return aErr
		}
		return finishVerb(handleAssistantCommand(rest, hl), hl)

	case "move":
		return finishVerb(finishListSelection(handleMoveCommand(rest, hl)), hl)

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

	case "write-text":
		return finishVerb(handleWriteTextCommand(rest, hl), hl)

	case "find-text":
		if aErr := refuseAtomicOnReadOnly("find-text", "searching text files is read-only"); aErr != nil {
			beginRun(runActs, "find-text", "", args)
			reportRunError(aErr, hl)
			return aErr
		}
		return finishVerb(handleFindTextCommand(rest, hl), hl)

	case "data":
		return finishVerb(handleDataCommand(rest, hl), hl)

	case "wait":
		if aErr := refuseAtomicOnReadOnly("wait", "waiting on locks is read-only"); aErr != nil {
			beginRun(runActs, "wait", "", args)
			reportRunError(aErr, hl)
			return aErr
		}
		return finishVerb(handleWaitCommand(rest, hl), hl)
	case "probe":
		if aErr := refuseAtomicOnReadOnly("probe", "probing TCP ports is read-only"); aErr != nil {
			beginRun(runJudges, "probe", "", args)
			reportRunError(aErr, hl)
			return aErr
		}
		return finishVerb(handleProbeCommand(rest, hl), hl)
	case "ping":
		if aErr := refuseAtomicOnReadOnly("ping", "pinging a host is read-only"); aErr != nil {
			beginRun(runJudges, "ping", "", args)
			reportRunError(aErr, hl)
			return aErr
		}
		return finishVerb(handlePingCommand(rest, hl), hl)
	case "fetch":
		return finishVerb(handleFetchCommand(rest, hl), hl)
	case "run":
		if aErr := refuseAtomicOnReadOnly("run", "what an external program changes cannot be rolled back"); aErr != nil {
			beginRun(runActs, "run", "", args)
			reportRunError(aErr, hl)
			return aErr
		}
		return finishVerb(handleRunCommand(rest, hl), hl)
	case "query":
		if aErr := refuseAtomicOnReadOnly("query", "querying host or drive state is read-only"); aErr != nil {
			beginRun(runActs, "query", "", args)
			reportRunError(aErr, hl)
			return aErr
		}
		return finishVerb(handleQueryCommand(rest, hl), hl)
	case "android":
		usageRefusal("android", args, reasonBadArgument,
			"android commands require --host naming an Android device (adb, adb:<serial>, or configured Android host name); supported subcommands: log, packages. Nothing was run locally.")
		return errLineFailed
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
	case "power":
		if aErr := refuseAtomicOnReadOnly("power", "the power state of a computer cannot be rolled back"); aErr != nil {
			beginRun(runActs, "power", "", args)
			reportRunError(aErr, hl)
			return aErr
		}
		return finishVerb(handlePowerCommand(rest, hl), hl)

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
		if err := refuseRawDeviceOrAbs(rest[0]); err != nil {
			reportRunError(err, hl)
			return err
		}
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
			defer allowShadowRead()()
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
		targetMode := copyTargetAuto
		if verb != "compare" {
			filtered, mode, _, tErr := extractCopyTargetMode(verb, rest)
			if tErr != nil {
				beginRun(runActs, tp.op, "", args)
				reportRunError(tErr, hl)
				return tErr
			}
			rest = filtered
			targetMode = mode
			pos, extras := splitCopyPositionals(rest)
			if targetMode == copyTargetExact {
				if len(pos) < 2 {
					usageFailure(lower, args, "%s requires source and target paths", verb)
					return errLineFailed
				}
				if vErr := validateCopyExactTarget(verb, pos[:len(pos)-1], listUsed, pos[len(pos)-1]); vErr != nil {
					beginRun(runActs, tp.op, pos[0], args)
					reportRunError(vErr, hl)
					return vErr
				}
			} else if targetMode == copyTargetInto && len(pos) < 2 {
				usageFailure(lower, args, "%s requires source and target paths", verb)
				return errLineFailed
			}
			expanded, used, err := expandCopyMasks(verb, pos)
			if err != nil {
				beginRun(runActs, tp.op, summarizeTargetList(pos), args)
				reportRunError(err, hl)
				return err
			}
			if used {
				rest, listUsed = append(expanded, extras...), true
			}
		}
		if pos, extras := splitCopyPositionals(rest); verb != "compare" && wantsManySourceCopy(listUsed, pos) {
			sources, dst := pos[:len(pos)-1], pos[len(pos)-1]
			hl.SetCommand(tp.op, summarizeTargetList(sources), tp.op)
			beginRun(runActs, tp.op, summarizeTargetList(sources), args)
			for _, p := range sources {
				if err := refuseRawDeviceOrAbs(p); err != nil {
					return finishVerb(err, hl)
				}
			}
			if err := refuseRawDeviceOrAbs(dst); err != nil {
				return finishVerb(err, hl)
			}
			restoreModes, rmErr := applyPendingRunModes(tp.op)
			if rmErr != nil {
				reportRunError(rmErr, hl)
				return rmErr
			}
			defer restoreModes()
			return finishVerb(runCopyMany(verb, tp.op, tp.run, sources, dst, extras), hl)
		} else if listUsed && verb != "compare" {
			err := exitClassf(10, "%s needs a destination folder after the list file: filedo %s %s <file> <dst>", verb, verb, itemsFromFlag)
			beginRun(runActs, tp.op, "", args)
			reportRunError(err, hl)
			return err
		}
		if len(rest) < 2 {
			usageFailure(lower, args, "%s requires source and target paths", verb)
			return errLineFailed
		}
		dstArg := rest[1]
		if verb != "compare" && targetMode == copyTargetInto {
			resolvedDst, rErr := resolveCopyIntoSingleTarget(verb, rest[0], dstArg)
			if rErr != nil {
				beginRun(runActs, tp.op, rest[0], args)
				reportRunError(rErr, hl)
				return rErr
			}
			dstArg = resolvedDst
		}
		hl.SetCommand(tp.op, rest[0], tp.op)
		kind := runActs
		if tp.judge != nil && tp.judge(rest[2:]) {
			kind = runJudges
		}
		beginRun(kind, tp.op, rest[0], args)
		if err := refuseRawDeviceOrAbs(rest[0]); err != nil {
			return finishVerb(err, hl)
		}
		if err := refuseRawDeviceOrAbs(dstArg); err != nil {
			return finishVerb(err, hl)
		}
		restoreModes, rmErr := applyPendingRunModes(tp.op)
		if rmErr != nil {
			reportRunError(rmErr, hl)
			return rmErr
		}
		defer restoreModes()
		return finishVerb(tp.run(rest[0], dstArg, rest[2:]), hl)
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
	if copyKeepTree {
		return exitClassf(10, "%s --keep-tree takes more than one source; give several paths or --items-from <file>", verb)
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
	return runKeepingFolderDates(s, d, func() error {
		if copyConflictPolicy != ConflictDefault && copyConflictPolicy != ConflictKeep {
			return runCopyWithPolicy(verb, s, d, copyConflictPolicy, copyAllowPermanent)
		}
		return direct(s, d)
	})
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
	args = normalizeAliasArgs(args)
	first := args[0]
	lower := strings.ToLower(first)
	if isHelpWord(first) {
		return "help"
	}
	if verbOf(first) != "shell" && len(args) >= 2 && isFdsecOp(args[1]) {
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
		case "agents":
			if len(args) >= 2 {
				return "agents " + redactCredentialTarget(strings.ToLower(args[1]))
			}
			return "agents"
		case "session":
			if len(args) >= 2 {
				return "session " + redactCredentialTarget(strings.ToLower(args[1]))
			}
			return "session"
		case "gateway":
			if len(args) >= 2 {
				return "gateway " + redactCredentialTarget(strings.ToLower(args[1]))
			}
			return "gateway"
		case "priv":
			if len(args) >= 2 {
				return "priv " + redactCredentialTarget(strings.ToLower(args[1]))
			}
			return "priv"
		case "shell":
			if len(args) >= 3 {
				sub := strings.ToLower(args[1])
				if sub == "shortcut" || sub == "recycle" || sub == "drive" || sub == "clipboard" {
					return "shell " + sub + " " + redactCredentialTarget(strings.ToLower(args[2]))
				}
			}
			if len(args) >= 2 {
				return "shell " + redactCredentialTarget(strings.ToLower(args[1]))
			}
			return "shell"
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
	// nohist on the chain or list covers its steps; each recorded step rewrites the history file (FILEDO-1196).
	if savedHist != nil && !savedHist.enabled {
		internalLogger.enabled = false
	}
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
	copyKeepTree = false
	copyBaseRoot = ""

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
