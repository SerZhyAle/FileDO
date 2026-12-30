//go:build windows

package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

// What a saved chain needs on top of the runner (FILEDO-0427): the selection
// handed in as a list file, the steps no undo can reverse named before the
// first one runs, the undo record of an archive a step creates, and the step a
// job line shows.

// chainItemsToken stands in a saved chain for the list file the caller handed
// to the chain with --items-from.
const chainItemsToken = "{items}"

// chainReplaceItemsToken replaces every unescaped {items} of arg with value and
// reports whether there was one. `{{` and `}}` keep their meaning.
func chainReplaceItemsToken(arg, value string) (string, bool) {
	var b strings.Builder
	found := false
	for i := 0; i < len(arg); {
		switch {
		case strings.HasPrefix(arg[i:], "{{"), strings.HasPrefix(arg[i:], "}}"):
			b.WriteString(arg[i : i+2])
			i += 2
		case strings.HasPrefix(arg[i:], chainItemsToken):
			b.WriteString(value)
			found = true
			i += len(chainItemsToken)
		default:
			b.WriteByte(arg[i])
			i++
		}
	}
	return b.String(), found
}

// bindChainItems puts the chain's list file where the steps name {items}. It
// fails closed both ways: a chain that reads a list and was handed none, and a
// chain that was handed a selection no step reads, run nothing.
func bindChainItems(opts *chainOptions) error {
	needsList := false
	for _, step := range opts.steps {
		for i, a := range step.Args {
			if strings.EqualFold(a, itemsFromFlag+"="+chainItemsToken) ||
				(a == chainItemsToken && i > 0 && strings.EqualFold(step.Args[i-1], itemsFromFlag)) {
				needsList = true
			}
		}
	}
	if opts.itemsFile == "" {
		if needsList {
			return exitClassf(10, "this chain takes its items from a list file: add %s <file> to the chain command", itemsFromFlag)
		}
		return nil
	}

	if opts.itemsFile == itemsFromStdin {
		return exitClassf(10, "chain %s takes a list file: {items} is its path; a single step may read standard input with %s -", itemsFromFlag, itemsFromFlag)
	}

	abs, err := filepath.Abs(opts.itemsFile)
	if err != nil {
		abs = opts.itemsFile
	}
	// The path is data, so its braces are escaped for the placeholder scanner.
	value := strings.NewReplacer("{", "{{", "}", "}}").Replace(abs)
	used := false
	for s := range opts.steps {
		args := make([]string, len(opts.steps[s].Args))
		for i, a := range opts.steps[s].Args {
			replaced, found := chainReplaceItemsToken(a, value)
			args[i] = replaced
			used = used || found
		}
		opts.steps[s].Args = args
	}
	if !used {
		return exitClassf(10, "the chain was given %s but no step reads %s", itemsFromFlag, chainItemsToken)
	}
	if _, err := readItemsFile(abs); err != nil {
		return err
	}
	opts.itemsFile = abs
	return nil
}

// expandChainStepItems gives the preflight of one step the arguments the step
// will really run with when it names its own --items-from. A list an earlier
// step produces is unknown before the start; its value then stands as one item.
func expandChainStepItems(stepIdx int, orig, synth []string, isPlaceholder []bool) ([]string, []string, []bool, error) {
	if len(orig) == 0 || len(orig) != len(synth) || !itemsFromRequested(orig) {
		return orig, synth, isPlaceholder, nil
	}
	verb := verbOf(orig[0])
	if !itemsFromVerbs[verb] {
		return orig, synth, isPlaceholder, nil
	}
	at, width, value := -1, 0, ""
	for i, a := range orig {
		if !isItemsFromToken(a) {
			continue
		}
		if eq := strings.IndexByte(synth[i], '='); eq >= 0 {
			at, width, value = i, 1, synth[i][eq+1:]
		} else if i+1 < len(synth) {
			at, width, value = i, 2, synth[i+1]
		}
		break
	}
	if at < 0 {
		return orig, synth, isPlaceholder, nil // the verb's own parser refuses it
	}
	unknown := at < len(isPlaceholder) && isPlaceholder[at+width-1]
	var items []string
	// Standard input is read once, by the step itself: the preflight takes it
	// for a list not known yet, under a name no verb mistakes for an option.
	if !unknown && value == itemsFromStdin {
		unknown, value = true, chainPlaceholderArg
	}
	if !unknown {
		list, err := readItemsFile(value)
		switch {
		case err == nil:
			items = list
		case stepIdx > 1 && chainPathMissing(value):
			unknown = true
		default:
			return nil, nil, nil, fmt.Errorf("step %d: %w", stepIdx, err)
		}
	}
	if unknown {
		items = []string{value}
	} else if verb == "hash" {
		items = items[:1] // hash takes its list as a selection, one target here
	}

	var o, s []string
	var p []bool
	add := func(a, b string, ph bool) { o, s, p = append(o, a), append(s, b), append(p, ph) }
	for i := 0; i < at; i++ {
		add(orig[i], synth[i], isPlaceholder[i])
	}
	for _, it := range items {
		add(it, it, unknown)
	}
	for i := at + width; i < len(orig); i++ {
		add(orig[i], synth[i], isPlaceholder[i])
	}
	return o, s, p, nil
}

func chainPathMissing(path string) bool {
	_, err := os.Stat(path)
	return errors.Is(err, fs.ErrNotExist)
}

// chainUndoGap is one step the chain's undo will not reverse, in whole or part.
type chainUndoGap struct {
	Step    int    `json:"step"`
	Name    string `json:"name,omitempty"`
	Command string `json:"command"`
	Reason  string `json:"reason"`
}

// chainUndoGaps names, before anything runs, the steps the chain's undo will
// not reverse. It also says for which steps a created archive may be recorded:
// only when every later step can be undone, or undo could remove the only copy
// of what a later step destroyed.
func chainUndoGaps(steps []chainStepSpec) (gaps []chainUndoGap, journalArchive map[int]bool) {
	journalArchive = make(map[int]bool)
	laterGap := false
	for i := len(steps) - 1; i >= 0; i-- {
		spec := steps[i]
		reason := chainStepUndoGap(spec.Args)
		if reason == "" && chainStepCreatesArchive(spec.Args) {
			if laterGap {
				reason = "the new archive stays: a later step cannot be undone"
			} else {
				journalArchive[spec.Index] = true
			}
		}
		if reason != "" {
			laterGap = true
			gaps = append(gaps, chainUndoGap{
				Step:    spec.Index,
				Name:    spec.Name,
				Command: strings.Join(redactCredentialArgs(spec.Args), " "),
				Reason:  reason,
			})
		}
	}
	for l, r := 0, len(gaps)-1; l < r; l, r = l+1, r-1 {
		gaps[l], gaps[r] = gaps[r], gaps[l]
	}
	return gaps, journalArchive
}

// chainStepBareArgs drops the global modifiers, so the first word is the verb.
func chainStepBareArgs(args []string) (bare []string, dryRun bool) {
	bare = args
	if f, o, err := extractDryRunFlags(bare); err == nil {
		bare, dryRun = f, o.DryRun
	}
	if f, _, err := extractLockRetryFlags(bare); err == nil {
		bare = f
	}
	if f, _, err := extractAtomicFlags(bare); err == nil {
		bare = f
	}
	if f, _, err := extractGuardrailFlags(bare); err == nil {
		bare = f
	}
	if f, _, err := extractResumeFlags(bare); err == nil {
		bare = f
	}
	if f, _, err := extractRunModeFlags(bare); err == nil {
		bare = f
	}
	return bare, dryRun
}

func chainHasWord(args []string, words ...string) bool {
	for _, a := range args {
		low := strings.ToLower(a)
		if key, _, ok := strings.Cut(low, "="); ok {
			low = key
		}
		if contains(words, low) {
			return true
		}
	}
	return false
}

func chainStepCreatesArchive(args []string) bool {
	bare, dry := chainStepBareArgs(args)
	if dry || len(bare) < 2 || verbOf(bare[0]) != "archive" {
		return false
	}
	return !chainHasWord(bare[1:2], "list", "extract", "add")
}

// chainStepUndoGap says why a step cannot be undone, or "" when it can or
// changes nothing. A verb it does not know is named: silence must mean proven.
func chainStepUndoGap(args []string) string {
	bare, dry := chainStepBareArgs(args)
	if dry || len(bare) == 0 {
		return ""
	}
	rest := bare[1:]
	permanent := chainHasWord(rest, "--permanent", "--no-undo")
	const permanentReason = "--permanent leaves nothing to restore"
	removes := []string{"del", "delete", "--del", "--delete", "--delete-sources"}
	wipes := []string{"wipe", "--wipe", "--wipe-sources"}
	noRecord := func(what string) string { return what + " keeps no undo record" }
	journaled := func() string {
		if permanent {
			return permanentReason
		}
		return ""
	}

	if len(bare) >= 2 && isFdsecOp(bare[1]) {
		switch {
		case canonicalFdsecOp(bare[1]) == "reveal":
			return ""
		case chainHasWord(rest[1:], wipes...):
			return "a wiped source cannot be restored"
		case chainHasWord(rest[1:], removes...) && !permanent:
			return "only the removed source comes back; the new file stays"
		}
		return noRecord(canonicalFdsecOp(bare[1]))
	}
	if vdClaims(bare) {
		if chainHasWord(bare[1:2], "list", "status", "info", "verify", "disks") {
			return ""
		}
		return noRecord("a virtual disk change")
	}

	verb := verbOf(bare[0])
	switch verb {
	case "", "device", "folder", "file", "network":
		i := 1
		if verb != "" {
			i = 2
		}
		if len(bare) <= i {
			return ""
		}
		op, _ := canonicalGenericOp(bare[i], bare[i+1:])
		switch op {
		case "info", "speed", "fill-verify":
			return ""
		case "copy":
			return journaled()
		case "check-duplicates":
			if chainHasWord(bare[i+1:], "archive-del", "--archive-del", "archive-delete", "--archive-delete") {
				return "only the removed duplicates come back; the new archive stays"
			}
			return journaled()
		case "probe":
			if !chainHasWord(bare[i+1:], "fix", "repair", "format") {
				return ""
			}
		}
		return noRecord(op)
	case "lock":
		if len(rest) > 0 && strings.EqualFold(rest[0], "status") {
			return ""
		}
		return noRecord("lock")
	case "agents":
		if len(rest) > 0 && strings.EqualFold(rest[0], "list") {
			return ""
		}
		return noRecord("agents")
	case "session":
		if len(rest) > 0 && (strings.EqualFold(rest[0], "list") || strings.EqualFold(rest[0], "status") || strings.EqualFold(rest[0], "output") || strings.EqualFold(rest[0], "resources")) {
			return ""
		}
		return noRecord("session")
	case "list", "sizes", "holders", "exists", "wait", "watch", "tail", "query", "text-info", "read-text", "find-text", "check", "hist", "receipt":
		return ""
	case "compare", "delete", "move", "copy", "fastcopy", "synccopy", "balanced", "maxcopy", "smartcopy", "safecopy",
		"mkdir", "replace-text", "rehash", "mirror", "offload", "apply", "attrib", "touch", "unblock", "split", "combine":
		return journaled()
	case "write-text":
		return noRecord("write-text")
	case "power":
		if chainHasWord(rest, "status") {
			return ""
		}
		return noRecord("power")
	case "eject":
		return "a removed drive comes back only when it is plugged in again"
	case "data":
		if len(rest) > 0 && chainHasWord(rest[:1], "validate", "get", "query") {
			return ""
		}
		if len(rest) > 0 && strings.EqualFold(rest[0], "append") {
			return noRecord("data append")
		}
		return noRecord("data")
	case "restore":
		if chainHasWord(rest, removes...) {
			return "restore del removes the backup it read"
		}
		return journaled()
	case "check-duplicates":
		if chainHasWord(rest, "archive-del", "--archive-del", "archive-delete", "--archive-delete") {
			return "only the removed duplicates come back; the new archive stays"
		}
		return journaled()
	case "hash":
		if chainHasWord(rest, "--write") {
			return "the manifest it writes stays"
		}
		return ""
	case "backup":
		if len(rest) > 0 && strings.EqualFold(rest[0], "verify") {
			return ""
		}
		return noRecord("backup")
	case "fdsec":
		if len(rest) > 0 && chainHasWord(rest[:1], "info", "verify") {
			return ""
		}
		return noRecord("fdsec")
	case "vd":
		if len(rest) > 0 && chainHasWord(rest[:1], "list", "status", "info", "verify", "disks") {
			return ""
		}
		return noRecord("a virtual disk change")
	case "select":
		so, err := parseSelectArgs(rest, time.Now())
		if err != nil {
			return noRecord("select")
		}
		switch so.action {
		case "hash":
			return chainStepUndoGap(append([]string{"hash"}, rest...))
		case "read-text", "text-info":
			return ""
		case "copy", "move", "delete", "replace-text":
			return journaled()
		}
		return noRecord("select " + so.action)
	case "archive":
		if len(rest) > 0 {
			switch strings.ToLower(rest[0]) {
			case "list":
				return ""
			case "extract":
				return journaled()
			case "add":
				return noRecord("archive add")
			}
		}
		switch {
		case chainHasWord(rest, wipes...):
			return "wiped sources cannot be restored"
		case chainHasWord(rest, "gen", "keep-days"):
			return "generations retire older archives"
		case chainHasWord(rest, removes...):
			if permanent {
				return permanentReason
			}
			return "only the removed sources come back; the new archive stays"
		}
		return ""
	case "from", "chain":
		return "the steps of a nested run are not checked before the start"
	}
	return noRecord(verb)
}

// --- the archive a step creates -------------------------------------------

// undoOperationArchiveCreate is the run of a chain step that made an archive.
// Its entries name the sources in Src, so undo keeps the archive when a source
// is gone - it may then be the only copy.
const undoOperationArchiveCreate = "archive-create"

// chainJournalArchive is set by the chain around the one step whose new archive
// its undo has to remove.
var chainJournalArchive bool

func journalChainArchive(o *archiveOpts, sources []archiveSourceTarget, created ...string) {
	if !chainJournalArchive || o.del || o.wipe || o.gen > 0 || o.keepDays > 0 {
		return
	}
	abs := make([]string, len(sources))
	for i, s := range sources {
		abs[i] = s.Abs
	}
	joined := strings.Join(abs, "|") // '|' cannot occur in a Windows path
	var lines []undoJournalLine
	var total int64
	for _, path := range created {
		if path == "" {
			continue
		}
		info, err := os.Stat(path)
		if err != nil {
			continue
		}
		total += info.Size()
		lines = append(lines, undoJournalLine{
			Kind: undoJournalEntry, Seq: len(lines) + 1, Op: undoOpCreate, Phase: undoPhaseDone,
			Src: joined, Dst: path, Size: info.Size(), FileCount: 1, NewSize: info.Size(),
			NewMtime: formatUndoTime(info.ModTime()), NewSha256: hashFileHexIfSmall(path, info.Size()),
		})
	}
	if len(lines) == 0 {
		return
	}
	j, err := openUndoJournal(undoRunHeader{
		Operation:    undoOperationArchiveCreate,
		Summary:      summarizeTargetList(o.rawSources),
		Undoable:     true,
		Storage:      "in-place",
		PlannedFiles: int64(len(lines)),
		PlannedBytes: total,
	})
	if err == nil {
		err = j.recordEntries(lines)
		if cerr := j.closeFinish("completed", int64(len(lines)), total, 0); err == nil {
			err = cerr
		}
	}
	if err != nil {
		fmt.Printf("Warning: the archive was created but its undo record was not: %v\n", err)
		runUndo(false, "none", 0)
		return
	}
	runUndo(true, "in-place", j.runID)
}

// chainArchiveSourceGone names why undo must keep a chain's archive.
func chainArchiveSourceGone(st *undoRunState, e *undoEntryState) string {
	if st.Header.Operation != undoOperationArchiveCreate {
		return ""
	}
	for _, src := range strings.Split(e.Src, "|") {
		if src != "" && !fileExists(src) {
			return "a source of this archive is no longer there; the archive was kept"
		}
	}
	return ""
}

// --- the step a job line shows --------------------------------------------

// chainStepLabel prefixes every progress message while a chain step runs.
var chainStepLabel atomic.Pointer[string]

// enterChainStep reports step index of total on the event stream and returns
// the function that ends it.
func enterChainStep(index, total int, verb string) func() {
	outer := chainStepLabel.Load()
	label := fmt.Sprintf("Step %d of %d: %s", index, total, verb)
	runStep(verb, label)
	// The chain's own bar: the steps finished so far out of all of them.
	EmitProgressEvent(int64(index-1), int64(total), 0, 0, 0, label)
	if outer != nil {
		label = *outer + " / " + label
	}
	chainStepLabel.Store(&label)
	return func() { chainStepLabel.Store(outer) }
}

func chainProgressMessage(message string) string {
	label := chainStepLabel.Load()
	switch {
	case label == nil:
		return message
	case message == "":
		return *label
	}
	return *label + " - " + message
}
