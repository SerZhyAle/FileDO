package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/blake2b"
	"golang.org/x/term"

	"filedo/callstat"
	"filedo/fdsec"
	"filedo/fsx"
)

// The fdsec command surface (spec 5.1, owner grammar 2026-09-20):
//
//	filedo <file>         secure   [options] [password]
//	filedo <file.fd-sec>  unsecure [options] [password]
//	filedo <file.fd-sec>  reveal   [password] [-rw] [-keep]
//	filedo fdsec info     <file.fd-sec> [password]
//	filedo fdsec verify   <file.fd-sec> [password]
//	filedo fdsec register   [-all-users]
//	filedo fdsec unregister [-all-users]
//
// Unified exit codes (FDSEC-BEHAVIOUR 2.0 sections 7.1 and 24, CLI-EVENT-STREAM 0.19 rule 11).
// finishRun() honours fdsecExitCode after the history entry is flushed.
const (
	fdsecExitUsage              = 10 // usage error, bad option, missing arg
	fdsecExitCredentialOrTamper = 20 // wrong credential, or tamper on an intact file
	fdsecExitDamaged            = 21 // damaged / truncated / impossible container
	fdsecExitIO                 = 14 // hardware/low-level I/O fallback (11..15 via failureExitCode)
	fdsecExitUnsupported        = 22 // unsupported: unknown suite/version/flag, or build capability
)

var fdsecExitCode int

var errFdsecUsage = errors.New("fdsec usage")

// usageError is a refusal of the usage class: errors.Is finds errFdsecUsage, and
// the text is the reason alone, without the name of the class.
type usageError struct{ text string }

func (e *usageError) Error() string { return e.text }
func (e *usageError) Unwrap() error { return errFdsecUsage }

// fdsecEventSafeError keeps the full error for the console while giving the
// event stream a message that cannot contain a sealed filename (rule 13).
type fdsecEventSafeError struct {
	err          error
	eventMessage string
}

func (e *fdsecEventSafeError) Error() string { return e.err.Error() }
func (e *fdsecEventSafeError) Unwrap() error { return e.err }

func fdsecScreenEventError(err error) error {
	if err == nil {
		return nil
	}
	// A destination-name refusal is one sentence that names the rule and never
	// the name, so it is the event text as it stands: a window with no console
	// shows it, where the generic text would send the reader to a console that
	// does not exist (FDSEC-BEHAVIOUR 1.6 section 18).
	var dest *fdsecDestinationNameError
	if errors.As(err, &dest) {
		return err
	}
	return &fdsecEventSafeError{
		err:          err,
		eventMessage: "Could not restore the container to its requested destination; see the console for details.",
	}
}

// fdsecSetExit maps an error to its unified exit class. Wrong-credential-or-tamper
// (20) and damaged (21) never map to each other (invariant 9).
func fdsecSetExit(err error) {
	if err == nil {
		return
	}
	// A stop or a verified-mode read-back mismatch uses the supervisor outcome
	// (Stopped=16, Failed=1) rather than overriding with a container exit class.
	if fdsecStopped(err) || isVerifyMismatch(err) {
		return
	}
	switch {
	case errors.Is(err, fdsec.ErrCredentialOrTamper):
		fdsecExitCode = fdsecExitCredentialOrTamper
	case errors.Is(err, fdsec.ErrDamaged):
		fdsecExitCode = fdsecExitDamaged
	case errors.Is(err, fdsec.ErrUnsupported):
		fdsecExitCode = fdsecExitUnsupported
	case errors.Is(err, errFdsecUsage), errors.Is(err, fdsec.ErrTreeContainer), errors.Is(err, fdsec.ErrFileContainer):
		fdsecExitCode = fdsecExitUsage
	default:
		code := failureExitCode(err)
		if code >= 10 && code <= 15 {
			fdsecExitCode = code
		} else {
			fdsecExitCode = fdsecExitIO
		}
	}
	// The digit is the last container line's; the answer it carries is kept
	// for the whole run, so a batch of several lines still ends Failed (1) on
	// a wrong credential or a damaged container on any line (AUD-29-F1).
	runContainerClass(fdsecExitCode)
}

// reportFdsecError is how a container verb's error ends a run, from either
// entry point - main() and the batch path call the same function, so a line
// in a .lst ends with the same code and verdict as the same command typed
// (CLI-10). A stop is reported as a stop: no failure is recorded, and the
// verdict comes out Stopped (exit 16; reveal clean close exits 0).
func reportFdsecError(err error, hl *HistoryLogger) {
	if err == nil {
		return
	}
	hl.SetError(err)
	if fdsecStopped(err) {
		recordContainerStop()
		fmt.Printf("Stopped: %v\n", err)
		return
	}
	fdsecSetExit(err)
	runFailure(err)
	fmt.Fprintf(os.Stderr, "Error: %v\n", err)
	// The closed token of a destination-name refusal (FDSEC-BEHAVIOUR 2.0
	// section 19, exit 14): a line of its own, exactly, so a wrapper can match it.
	var dest *fdsecDestinationNameError
	if errors.As(err, &dest) {
		fmt.Fprintln(os.Stderr, fdsecReasonLine)
	}
}

func fdsecHumanizeError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, fdsec.ErrUnsupported) {
		msg := err.Error()
		const prefix = "fdsec: unsupported container: "
		if idx := strings.Index(msg, prefix); idx >= 0 {
			detail := msg[idx+len(prefix):]
			return fmt.Errorf("unsupported container (FDSEC %s): written by a newer program - update FileDO to open it: %w", detail, fdsec.ErrUnsupported)
		}
	}
	return err
}

func usagef(format string, args ...interface{}) error {
	return &usageError{fmt.Sprintf(format, args...)}
}

// isFdsecOp reports whether an operation token (target-first grammar,
// position after the file) belongs to the fdsec family.
func isFdsecOp(op string) bool {
	switch strings.ToLower(op) {
	case "secure", "sec", "unsecure", "uns", "unsec", "reveal", "rev":
		return true
	}
	return false
}

// fdsecTypeWord reports whether s is one of the explicit target-type prefixes
// (device / folder / file / network and their aliases).
func fdsecTypeWord(s string) bool {
	l := strings.ToLower(s)
	return contains(list_of_flags_for_device, l) || contains(list_of_flags_for_folder, l) ||
		contains(list_of_flags_for_file, l) || contains(list_of_flags_for_network, l)
}

// fdsecTargetKind classifies a target the way main() would, without letting a
// failed os.Stat decide: a mask target (secure *.txt) never passes os.Stat,
// so the generic path probe can never be what dispatches it.
func fdsecTargetKind(target string) string {
	if len(target) > 2 && (target[0:2] == `\\` || target[0:2] == "//") {
		// A file, or a folder below the root, on a share or spelled \\?\ is
		// what it is; the network refusal is for a share or volume root, a
		// device path and a path that cannot be reached (AUD-03-F2).
		if fi, err := os.Stat(target); err == nil {
			switch {
			case fi.Mode().IsRegular():
				return "file"
			case fi.IsDir() && !fdsecRootTarget(target):
				return "folder"
			}
		}
		return "network"
	}
	// An existing regular file or folder wins over the one-letter drive
	// heuristic: a file or folder called `a` is not drive A: (FDSEC-14, FILEDO-1146).
	if !driveRootSpelling.MatchString(target) {
		if fi, err := os.Stat(target); err == nil {
			if fi.Mode().IsRegular() {
				return "file"
			}
			if fi.IsDir() {
				return "folder"
			}
		}
	}
	if driveRootSpelling.MatchString(target) || (len([]rune(target)) == 1 && isASCIILetter(target)) {
		return "device"
	}
	return "file"
}

// fdsecRootTarget reports whether a \\-spelled folder is a share or volume
// root, by spelling and then by identity; an identity that cannot be read
// counts as a root, so the doubt keeps the refusal.
func fdsecRootTarget(p string) bool {
	if wipeRootBySpelling(p) != "" {
		return true
	}
	id, err := pathIdentityOf(p)
	return err != nil || id.IsVolumeRoot()
}

func isASCIILetter(s string) bool {
	return len(s) == 1 && ((s[0] >= 'a' && s[0] <= 'z') || (s[0] >= 'A' && s[0] <= 'Z'))
}

// fdsecExplicitKind maps an explicit type word to the kind it names.
func fdsecExplicitKind(word string) string {
	l := strings.ToLower(word)
	switch {
	case contains(list_of_flags_for_device, l):
		return "device"
	case contains(list_of_flags_for_folder, l):
		return "folder"
	case contains(list_of_flags_for_network, l):
		return "network"
	default:
		return "file"
	}
}

// fdsecBareContainerArgs gives a .fd-sec file named with no verb the meaning
// the file type carries: `filedo my.fd-sec` is `filedo my.fd-sec unsecure` -
// the password is asked and the original is restored beside the container,
// which is where the user is standing when they typed the name. Only an
// existing regular file with the container extension qualifies, and only with
// nothing after it or a credential token (p:, pf:, pe:, k:), so a verb of the
// generic chain (`my.fd-sec info`) and a bare word that could be a password
// keep their own meaning. The Explorer double-click names its verb itself
// (`unsecure start`) and does not come through here.
func fdsecBareContainerArgs(argv []string) ([]string, bool) {
	if len(argv) < 1 || !strings.EqualFold(filepath.Ext(argv[0]), fdsecExtension) {
		return nil, false
	}
	for _, t := range argv[1:] {
		if !isCredentialToken(t) {
			return nil, false
		}
	}
	if fi, err := os.Stat(argv[0]); err != nil || !fi.Mode().IsRegular() {
		return nil, false
	}
	out := make([]string, 0, len(argv)+1)
	out = append(out, argv[0], "unsecure")
	return append(out, argv[1:]...), true
}

// fdsecDispatchTarget runs the target-first grammar
//
//	<target> secure|unsecure|reveal [options] [password]
//
// for both entry points - main() and executeInternalCommand(), the batch
// path - so one implementation serves the interactive run and the `.lst`
// file alike. It reports whether the line belonged to the fdsec family; the
// caller returns as soon as it did.
func fdsecDispatchTarget(argv []string, hl *HistoryLogger) (bool, error) {
	// The explicit type prefix this repo documents for every other operation
	// (filedo file data.zip info) reaches the same place - but only when
	// dropping it actually yields an fdsec op, so a file literally named
	// "file" is still its own target. An explicit type word wins over every
	// guess (FDSEC-14): `file a secure` packs the file a.
	explicitKind := ""
	if len(argv) > 2 && isFdsecOp(argv[2]) && fdsecTypeWord(argv[0]) {
		explicitKind = fdsecExplicitKind(argv[0])
		argv = argv[1:]
	}
	// A verb with nothing after it is a usage error, not silence - unless a
	// path of that name actually exists, in which case it is somebody's file
	// and the ordinary target dispatch owns it.
	if len(argv) == 1 && isFdsecOp(argv[0]) {
		if _, err := os.Stat(argv[0]); err != nil {
			return true, usagef("%s needs a target: filedo <file> %s [options] [password]", argv[0], strings.ToLower(argv[0]))
		}
	}
	if bare, ok := fdsecBareContainerArgs(argv); ok {
		argv = bare
	}
	if len(argv) < 2 || !isFdsecOp(argv[1]) {
		return false, nil
	}
	target := argv[0]
	opArgs := make([]string, 0, len(argv)-1)
	opArgs = append(opArgs, strings.ToLower(argv[1]))
	opArgs = append(opArgs, argv[2:]...)
	kind := explicitKind
	if kind == "" {
		kind = fdsecTargetKind(target)
	}
	return true, runFdsecTargetOp(kind, target, opArgs, hl)
}

// runFdsecTargetOp is the target-first entry. A file is a valid source, and so
// is an ordinary folder for `secure` - it packs to one container holding the
// whole tree (SP-0009, FDSEC-FORMAT suite 3). A drive or a network share is
// refused: a whole volume is not a folder anybody means to pack in one go.
func runFdsecTargetOp(cmdTypeName, path string, opArgs []string, hl *HistoryLogger) error {
	op := strings.ToLower(opArgs[0])
	normOp := op
	switch op {
	case "sec":
		normOp = "secure"
	case "uns", "unsec":
		normOp = "unsecure"
	case "rev":
		normOp = "reveal"
	}
	hl.SetTargetKind(cmdTypeName)
	hl.SetCommand(normOp, path, "fdsec-"+op)
	beginRun(runActs, normOp, path, opArgs)
	restoreModes, rmErr := applyPendingRunModes(normOp)
	if rmErr != nil {
		return usagef("%v", rmErr)
	}
	defer restoreModes()
	if perr := refusePlanOutUnsupported(normOp); perr != nil {
		return perr
	}
	if rerr := refuseUnsupportedResume(normOp, activeResume()); rerr != nil {
		return rerr
	}
	if isAtomicMode() {
		return refuseAtomicIrreversible(normOp, "sealed container operations do not support --atomic rollback")
	}
	secureOp := op == "secure" || op == "sec"
	switch {
	case cmdTypeName == "folder" && !secureOp:
		return fmt.Errorf("%s is a folder, not a container: %s opens a .fd-sec file (a folder is packed with: filedo %s secure)", path, op, path)
	case cmdTypeName != "file" && cmdTypeName != "folder":
		return fmt.Errorf("%s is a %s: secure packs one file or one folder into a container, never a whole drive or a network share", path, cmdTypeName)
	}
	var err error
	switch op {
	case "secure", "sec":
		err = fdsecSecure(path, opArgs[1:], hl)
	case "unsecure", "uns", "unsec":
		err = fdsecUnsecure(path, opArgs[1:], hl)
	default: // reveal, rev
		err = fdsecReveal(path, opArgs[1:], hl)
	}
	return fdsecHumanizeError(err)
}

// handleFdsecCommand is the verb-first entry: filedo fdsec <sub-verb> ..
// info and verify read a container; register and unregister write and remove
// the Explorer integration (fdsec_register.go).
func handleFdsecCommand(args []string, hl *HistoryLogger) error {
	if len(args) < 1 {
		return usagef("fdsec needs a sub-verb: info <container> [password], verify <container> [password], list <container>, extract <container> (to <folder> | --temp), register, unregister")
	}
	sub := strings.ToLower(args[0])
	if rerr := refuseUnsupportedResume("fdsec "+sub, activeResume()); rerr != nil {
		beginRun(runActs, "fdsec "+sub, "", append([]string{"fdsec"}, args...))
		return rerr
	}
	switch sub {
	case "list", "extract":
		if len(args) < 2 {
			return usagef("fdsec %s needs a container path", sub)
		}
		path := args[1]
		if fdsecCredentialToken(path) || fdsecContainerSlotUnrecognised(path, len(args) > 2) {
			return usagef("fdsec %s: the container path comes first: filedo fdsec %s <container>; a path on drive P: is written in full (P:\\folder\\file.fd-sec)", sub, sub)
		}
		hl.SetCommand("fdsec "+sub, path, sub)
		kind := runActs
		if sub == "list" {
			kind = runJudges
		}
		beginRun(kind, "fdsec "+sub, path, append([]string{"fdsec"}, args...))
		if isAtomicMode() {
			return refuseAtomicIrreversible("fdsec "+sub, "a container is only read, and every extracted file is verified before it takes its name")
		}
		if isDryRun() {
			return refuseDryRunOnReadOnly("fdsec "+sub, "fdsec list shows what a container holds without writing anything")
		}
		if perr := refusePlanOutUnsupported("fdsec " + sub); perr != nil {
			return perr
		}
		restoreModes, rmErr := applyPendingRunModes("fdsec " + sub)
		if rmErr != nil {
			return usagef("%v", rmErr)
		}
		defer restoreModes()
		if sub == "list" {
			return fdsecHumanizeError(fdsecList(path, args[2:], hl))
		}
		return fdsecHumanizeError(fdsecExtract(path, args[2:], hl))
	case "info", "verify":
		if len(args) < 2 {
			return usagef("fdsec %s needs a container path", sub)
		}
		path := args[1]
		// A credential in the container slot is the slip of order
		// `fdsec verify p:<password> <container>`. It is refused before
		// anything is opened or recorded as a target, and the message quotes
		// neither token: either one may be the password (AUD-09-F3,
		// FDSEC-BEHAVIOUR 1.4 section 8.2). A drive-relative path on P: is
		// written in full instead.
		if fdsecCredentialToken(path) || fdsecContainerSlotUnrecognised(path, len(args) > 2) {
			return usagef("fdsec %s: the container path comes first: filedo fdsec %s <container> [p:<password>]; a path on drive P: is written in full (P:\\folder\\file.fd-sec)", sub, sub)
		}
		hl.SetCommand("fdsec "+sub, path, sub)
		// info and verify answer a question about the container, so their
		// success is `Passed` rather than `Done` (rule 10); their digits stay
		// FDSEC-BEHAVIOUR's (rule 12). The arguments go to the `run` event
		// with the family word in front, so the redactor knows the line is a
		// container command and screens the password after the path - without
		// it `verify <path> <password>` reached the event file in clear
		// (FDSEC-04).
		beginRun(runJudges, "fdsec "+sub, path, append([]string{"fdsec"}, args...))
		if aerr := refuseAtomicOnReadOnly("fdsec "+sub, "inspecting or verifying a container is read-only"); aerr != nil {
			return aerr
		}
		if isDryRun() {
			return refuseDryRunOnReadOnly("fdsec "+sub, "inspecting or verifying a container is read-only")
		}
		if perr := refusePlanOutUnsupported("fdsec " + sub); perr != nil {
			return perr
		}
		restoreModes, rmErr := applyPendingRunModes("fdsec " + sub)
		if rmErr != nil {
			return usagef("%v", rmErr)
		}
		defer restoreModes()
		var credArgs []string
		if len(args) > 2 {
			credArgs = args[2:]
		}
		if sub == "info" {
			return fdsecHumanizeError(fdsecInfo(path, credArgs, hl))
		}
		return fdsecHumanizeError(fdsecVerify(path, credArgs, hl))
	case "register", "unregister":
		hl.SetCommand("fdsec "+sub, "", sub)
		beginRun(runActs, "fdsec "+sub, "", append([]string{"fdsec"}, args...))
		if isAtomicMode() {
			return refuseAtomicIrreversible("fdsec "+sub, "shell registration does not support --atomic rollback")
		}
		if perr := refusePlanOutUnsupported("fdsec " + sub); perr != nil {
			return perr
		}
		restoreModes, rmErr := applyPendingRunModes("fdsec " + sub)
		if rmErr != nil {
			return usagef("%v", rmErr)
		}
		defer restoreModes()
		if isDryRun() {
			return runFdsecRegisterDryRun(sub, args[1:])
		}
		return handleFdsecRegister(sub, args[1:])
	}
	return usagef("unknown fdsec sub-verb %q: want info, verify, list, extract, register or unregister", sub)
}

// fdsecSecureSummary is the structured machine-readable summary for one packed container.
type fdsecSecureSummary struct {
	Container           string `json:"container"`
	ContainerBytes      int64  `json:"containerBytes"`
	SourceBytes         int64  `json:"sourceBytes"`
	Chunks              int64  `json:"chunks"`
	Suite               uint8  `json:"suite"`
	FormatVersion       uint8  `json:"formatVersion"`
	IsTree              bool   `json:"isTree"`
	Entries             int64  `json:"entries"`
	Files               int    `json:"files,omitempty"`
	Folders             int    `json:"folders,omitempty"`
	OriginalDisposition string `json:"originalDisposition"`
}

// fdsecOpts is the parsed, order-independent option set (spec 5.1).
type fdsecOpts struct {
	del          bool
	wipe         bool
	rename       bool
	here         bool
	rw           bool // reveal: not a writable sandbox - the ordinary restore
	keep         bool // reveal: leave the copy for the next start's sweep
	suite2       bool // secure: write the quiet suite 2 instead of suite 1 (SP-0019 D2, D6)
	start        bool // unsecure: hand the restored file to its registered handler
	assumeYes    bool
	permanent    bool
	conflict     ConflictPolicy
	haveConflict bool
	to           string
	haveTo       bool
	credSrc      string // "", "p", "pf", "pe", "k", "bare"
	credVal      string
	// produced holds the containers this run has written so far (a mask
	// writes several), so the collision rule never offers one of them for
	// overwrite (FDSEC-03).
	produced map[string]bool
	// secureResults collects per-container summaries during a masked secure run.
	secureResults *[]fdsecSecureSummary
	undoJournal   *undoJournalWriter
	undoSeq       int
	undoFiles     int64
	undoBytes     int64
	undoSummary   string
}

func parseFdsecArgs(args []string, verb string) (*fdsecOpts, error) {
	o := &fdsecOpts{}
	bare := ""
	for i := 0; i < len(args); i++ {
		t := args[i]
		lt := strings.ToLower(t)
		if isFlag, _, _ := isConflictFlagToken(t); isFlag {
			if verb != "unsecure" {
				return nil, usagef("--on-conflict is an unsecure option")
			}
			p, perr := consumeConflictFlag(args, &i)
			if perr != nil {
				return nil, perr
			}
			merged, merr := mergeConflictPolicy(o.conflict, p, t)
			if merr != nil {
				return nil, merr
			}
			o.conflict = merged
			o.haveConflict = true
			continue
		}
		switch {
		case lt == "nohist" || lt == "no_history":
			// History modifier, not an option or a password (same as fdsec list/extract).
		case fdsecOptionWords[lt]:
			// One vocabulary for the parser and the redactor (FDSEC-18).
			switch lt {
			case "del", "delete":
				o.del = true
			case "wipe":
				o.wipe = true
			case "rename", "ren":
				o.rename = true
			case "here":
				o.here = true
			case "suite2":
				o.suite2 = true
			case "start":
				o.start = true
			case "-rw", "rw":
				o.rw = true
			case "-keep", "keep":
				o.keep = true
			case "-y", "y", "--force", "force":
				o.assumeYes = true
			case "--permanent", "--no-undo":
				o.permanent = true
			}
		case lt == "to":
			if i+1 >= len(args) {
				return nil, usagef("to requires a destination")
			}
			o.to, o.haveTo = args[i+1], true
			i++
		case isCredentialToken(t):
			// The shared grammar (credential_args.go).
			a, _ := credentialToken(t)
			o.credSrc, o.credVal = a.src, a.val
		default:
			if bare != "" {
				// Neither token is quoted back: either one may be the password,
				// and this message reaches history.json and the event file
				// (FDSEC-05).
				return nil, usagef("two words that are not options: a bare password is valid only as the single trailing token; use p:<password> when anything else is present")
			}
			bare = t
		}
	}
	hasOption := o.del || o.wipe || o.rename || o.here || o.haveTo || o.assumeYes || o.rw || o.keep || o.start || o.suite2 || o.permanent || o.haveConflict || activeResume().Explicit
	if bare != "" {
		// p: is required whenever any option is present, so a password that
		// happens to equal an option word is not eaten as that option.
		if hasOption || o.credSrc != "" {
			return nil, usagef("a bare password is valid only as the sole trailing token; use p:<password>")
		}
		o.credSrc, o.credVal = "bare", bare
	}
	if verb == "secure" && o.here {
		return nil, usagef("here is an unsecure option")
	}
	if verb == "unsecure" && o.wipe {
		return nil, usagef("wipe is a secure option; unsecure del removes the container (a normal, recoverable unlink)")
	}
	// The suite is the writer's choice and named nowhere on disk: a reader
	// finds it by opening (FDSEC-FORMAT.md section 13.4), so there is
	// nothing for any other verb to select.
	if verb != "secure" && o.suite2 {
		return nil, usagef("suite2 is a secure option: every other verb finds the suite by opening the container")
	}
	if verb != "unsecure" && o.start {
		return nil, usagef("start is an unsecure option: it hands the restored file to its registered handler")
	}
	if verb == "verify" && (o.del || o.wipe || o.rename || o.here || o.haveTo || o.permanent) {
		return nil, usagef("verify takes a password, not options")
	}
	if verb == "reveal" && o.permanent {
		return nil, usagef("reveal does not delete files; --permanent/--no-undo is not used")
	}
	// -rw and -keep belong to reveal and to nothing else: they describe where
	// the plaintext lives and how long, which is a question only a reveal
	// asks.
	if verb != "reveal" && (o.rw || o.keep) {
		which := "-rw"
		if o.keep {
			which = "-keep"
		}
		return nil, usagef("%s is a reveal option; %s does not open a sandbox", which, verb)
	}
	if o.rw && o.keep {
		return nil, usagef("-rw and -keep do not combine: -rw leaves no sandbox copy for -keep to keep")
	}
	if o.rename && o.haveTo {
		return nil, usagef("rename and to do not combine: rename writes a random name beside the source; to names the destination exactly")
	}
	if !o.permanent && (verb == "secure" || verb == "unsecure") && envNoRecycle() {
		o.permanent = true
	}
	return o, nil
}

// resolveFdsecCredential resolves the credential from its source, prompting
// without echo when none was given - twice on secure, because a typo would
// lock the data behind a password the owner never meant. An empty credential
// is accepted; the honest label is printed by the caller.
func resolveFdsecCredential(o *fdsecOpts, confirm bool) (fdsec.Credential, error) {
	return resolveCredential(credArg{o.credSrc, o.credVal}, confirm, "Password (no echo; empty = obfuscation only, no secrecy): ")
}

// fdsecOpenPrompt builds the plain password prompt for opening an existing
// container, showing only its base file name instead of creation-time jargon
// or a full local path.
func fdsecOpenPrompt(path string) string {
	name := filepath.Base(path)
	if name == "" || name == "." || name == ".." || name == "/" || name == string(filepath.Separator) {
		return "Enter password to open container (input is hidden): "
	}
	return fmt.Sprintf("Enter password to open %s (input is hidden): ", name)
}

// resolveFdsecOpenCredential resolves the credential for opening an existing
// container with a plain file-named prompt.
func resolveFdsecOpenCredential(o *fdsecOpts, path string) (fdsec.Credential, error) {
	return resolveCredential(credArg{o.credSrc, o.credVal}, false, fdsecOpenPrompt(path))
}

// fdsecConsumedEnv keeps the value of every variable a pe: credential has
// already taken out of the environment, keyed by its upper-cased name (Windows
// names are case-insensitive), so a later line of the same batch that names it
// again resolves to the same password (AUD-03-F5).
var (
	fdsecConsumedEnvMu sync.Mutex
	fdsecConsumedEnv   = map[string]string{}
)

// fdsecLookupCredentialEnv reads a pe: variable. The variable leaves this
// process's environment the moment it is read, before anything can start a
// child: a reveal or `unsecure start` hands the copy to Word or a player, and
// every program those start would otherwise inherit the password (FDSEC-07).
// The value stays in this process only, for the next line of a batch.
func fdsecLookupCredentialEnv(name string) (string, bool) {
	fdsecConsumedEnvMu.Lock()
	defer fdsecConsumedEnvMu.Unlock()
	key := strings.ToUpper(name)
	if v, ok := fdsecConsumedEnv[key]; ok {
		return v, true
	}
	v, ok := os.LookupEnv(name)
	if ok {
		_ = os.Unsetenv(name)
		fdsecConsumedEnv[key] = v
	}
	return v, ok
}

func fdsecCredentialFromFile(path string, keyfile bool) (fdsec.Credential, error) {
	if keyfile {
		// The keyfile's credential is the digest of its bytes (spec 5.1):
		// hex-encoded it is 64 characters, high-entropy - the fast branch of
		// the threshold derivation takes it by design. The bytes are
		// streamed into the hash rather than read whole, so a multi-gigabyte
		// keyfile costs a buffer, not the address space (FDSEC-16); the
		// digest is the same.
		sum, err := fdsecKeyfileDigest(path)
		if err != nil {
			return nil, fmt.Errorf("read keyfile: %w", err)
		}
		return fdsec.NewCredential(fmt.Sprintf("%x", sum)), nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read password file: %w", err)
	}
	defer clear(b)
	// One trailing newline is the convention of generated password files and
	// almost never part of the intended password; anything more is kept.
	s := strings.TrimSuffix(strings.TrimSuffix(string(b), "\n"), "\r")
	return fdsec.NewCredential(s), nil
}

// fdsecKeyfileDigest is BLAKE2b-256 of a keyfile's bytes, streamed.
func fdsecKeyfileDigest(path string) ([32]byte, error) {
	var sum [32]byte
	f, err := os.Open(path)
	if err != nil {
		return sum, err
	}
	defer f.Close()
	h, err := blake2b.New256(nil)
	if err != nil {
		return sum, err
	}
	if _, err := io.Copy(h, f); err != nil {
		return sum, err
	}
	copy(sum[:], h.Sum(nil))
	return sum, nil
}

// fdsecSecure packs one file or folder (or every one a mask matches - one
// container per target, Q10; a folder is one target, packed whole) into a
// verified container. The credential is resolved once
// for the whole mask, after every target has been screened: a prompt that
// repeats per file would train the user to type the password into whatever
// asks, and a refusal that arrives after the password was typed is a refusal
// that wasted a secret.
func fdsecSecure(path string, args []string, hl *HistoryLogger) error {
	return fdsecSecureTargets(path, nil, args, hl)
}

func fdsecSecureTargets(path string, selection, args []string, hl *HistoryLogger) error {
	o, err := parseFdsecArgs(args, "secure")
	if err == nil && o.credSrc == "bare" && strings.HasPrefix(o.credVal, "-") {
		// FD-SEC-CONTRACT: a lone last word is the password. One that looks like an option may be a typo, and
		// then nobody knows the password of the container.
		fmt.Fprintln(os.Stderr, "Warning: the last word is not an option of secure, so it is the password of the container.")
	}
	if err != nil {
		return err
	}
	listed := selection != nil
	if listed && o.credSrc == "bare" {
		return usagef("secure with --items-from requires an explicit credential such as pe:<VAR> or pf:<file>")
	}
	masked := !listed && strings.ContainsAny(filepath.Base(path), "*?")
	multi := listed || masked
	targets := []string{path}
	if listed {
		targets = selection
	} else if masked {
		matches, gerr := fdsecExpandMask(path)
		if gerr != nil {
			return fmt.Errorf("expand mask %s: %w", path, gerr)
		}
		if len(matches) == 0 {
			return fmt.Errorf("no file matches %s", path)
		}
		targets = matches
	}
	if multi && o.haveTo {
		if st, err := os.Stat(o.to); err != nil || !st.IsDir() {
			return usagef("a selection packs one container per target, so to must name an existing folder, not %s", o.to)
		}
	}

	var firstErr error
	skipped := 0
	screened := make([]string, 0, len(targets))
	seen := make(map[string]bool)
	var parents map[string]bool
	if listed && (o.del || o.wipe) {
		parents = selectedParents(targets)
	}
	for _, t := range targets {
		if listed {
			if runStopRequested() {
				return errFdsecStopped
			}
			key := strings.ToLower(filepath.Clean(t))
			if seen[key] {
				continue
			}
			seen[key] = true
		}
		serr := fdsecScreenSource(t)
		if listed && serr == nil {
			if fdsecRootTarget(t) {
				serr = exitClassf(12, "%s is a drive or share root; select files or ordinary folders", t)
			} else if o.suite2 && fdsecIsDir(t) {
				serr = usagef("suite2 only seals files: %s is a folder", t)
			} else if parents[strings.ToLower(filepath.Clean(t))] {
				serr = usagef("%s contains another selected target; remove the child from the list or keep originals", t)
			}
		}
		if serr != nil {
			if !multi {
				return serr
			}
			if firstErr == nil {
				firstErr = serr
			}
			skipped++
			runItem("skipped", t, serr.Error())
			fmt.Fprintf(os.Stderr, "Skipped: %v\n", serr)
			continue
		}
		screened = append(screened, t)
	}
	if len(screened) == 0 {
		return fmt.Errorf("nothing to pack under %s: %w", path, firstErr)
	}

	if isDryRun() {
		var plannedFiles, plannedBytes int64
		dryByVol := make(map[string]int64)
		for _, t := range screened {
			fi, serr := os.Stat(t)
			if serr != nil {
				return serr
			}
			volRoot, _ := volumeRootForUndoPath(t)
			if fi.IsDir() {
				if o.suite2 {
					return usagef("%s is a folder, and suite 2 seals exactly one file; a folder packs as suite 3 - drop suite2", t)
				}
				abs, aerr := fsx.Abs(t)
				if aerr != nil {
					return aerr
				}
				tree, terr := fdsecScanTree(abs)
				if terr != nil {
					return terr
				}
				plannedFiles += int64(len(tree.Entries))
				plannedBytes += tree.Meta.TotalSize
				dryByVol[volRoot] += tree.Meta.TotalSize
			} else {
				plannedFiles++
				plannedBytes += fi.Size()
				dryByVol[volRoot] += fi.Size()
			}
		}
		canUndo := false
		undoStorage := "none"
		undoReason := ""
		if o.del && !o.wipe && !o.permanent {
			ok, reason, perr := checkRecyclePreflight(dryByVol)
			if perr != nil {
				return perr
			}
			if ok {
				canUndo = true
				undoStorage = "recycle-bin"
			} else {
				undoReason = reason
			}
		}
		runNumber("plannedFiles", plannedFiles)
		runNumber("plannedBytes", plannedBytes)
		runNumber("plannedTransferBytes", plannedBytes)
		runNumber("skippedFiles", int64(skipped))
		dryData := map[string]interface{}{
			"dryRun":               true,
			"targets":              len(screened),
			"suite2":               o.suite2,
			"deleteOriginal":       o.del,
			"wipeOriginal":         o.wipe,
			"undoFeasible":         canUndo,
			"undoStorage":          undoStorage,
			"requiresConfirmation": (o.del || o.wipe) && !o.assumeYes,
		}
		if undoReason != "" {
			dryData["undoReason"] = undoReason
		}
		if o.haveConflict {
			dryData["conflictPolicy"] = string(o.conflict)
		}
		runSetData(dryData)
		if o.del && !o.wipe && !canUndo && !o.permanent && undoReason != "" {
			runNext(outcomeNext{
				AllowOption: "--permanent",
				Hint:        undoReason + "; pass --permanent to delete originals permanently without undo.",
			})
		}
		fmt.Printf("Dry run (secure): would pack %d file(s) (%s) from %d target(s), skipped %d; nothing written.\n",
			plannedFiles, formatBytesInt64(plannedBytes), len(screened), skipped)
		if listed {
			return firstErr
		}
		return nil
	}

	if o.del && !o.wipe && !o.permanent {
		byVol := make(map[string]int64)
		for _, t := range screened {
			absT, aerr := fsx.Abs(t)
			if aerr != nil {
				absT = t
			}
			fi, serr := os.Stat(absT)
			if serr != nil {
				continue
			}
			sz := fi.Size()
			if fi.IsDir() {
				if _, tb, cerr := countFolderForUndo(absT); cerr == nil {
					sz = tb
				}
			}
			volRoot, _ := volumeRootForUndoPath(absT)
			byVol[volRoot] += sz
		}
		ok, reason, perr := checkRecyclePreflight(byVol)
		if perr != nil {
			return perr
		}
		if !ok {
			return undoPreflightRefusal(reason, "pass --permanent to delete originals permanently without undo")
		}
	}
	o.undoSummary = "secure del " + summarizeTargetList(screened)

	cred, err := resolveFdsecCredential(o, true)
	if err != nil {
		return err
	}
	if len(cred) == 0 {
		fmt.Println("Note: the password is EMPTY - the container is obfuscation only, with no secrecy: anyone can open it.")
	}

	packed := 0
	resumedMask := 0
	failed := 0
	o.produced = map[string]bool{}
	var maskResults []fdsecSecureSummary

	type fdsecMaskCheckpointItem struct {
		SourceFpHash      string `json:"sourceFpHash"`
		ContainerPathHash string `json:"containerPathHash"`
	}
	type fdsecMaskCheckpointState struct {
		Schema      string                             `json:"schema"`
		Version     int                                `json:"version"`
		MaskKeyHash string                             `json:"maskKeyHash"`
		Items       map[string]fdsecMaskCheckpointItem `json:"items"`
		UpdatedAt   time.Time                          `json:"updatedAt"`
	}
	const (
		fdsecMaskCheckpointSchema  = "filedo.fdsec-mask-checkpoint"
		fdsecMaskCheckpointVersion = 1
	)
	resumeMode := isResumeMode()
	resetMode := isResetMode()
	if resumeMode || resetMode {
		sweepExpiredCheckpoints()
	}
	var maskCPPath, maskKeyHash string
	maskItems := make(map[string]fdsecMaskCheckpointItem)
	if multi {
		sourceKey := strings.ToLower(canonicalResumePath(filepath.Dir(path))) + "\x00" + strings.ToLower(filepath.Base(path))
		if listed {
			sourceKey = itemSelectionKey(selection)
		}
		maskKey := sourceKey + "\x00" +
			strings.ToLower(o.to) + "\x00" +
			fmt.Sprintf("s2=%v;ren=%v", o.suite2, o.rename)
		maskKeyHash = sha256HexString(maskKey)
		maskCPPath, _ = checkpointPath("fdsec-mask", maskKeyHash)
		if resetMode {
			removeCheckpoint(maskCPPath)
		} else if resumeMode && maskCPPath != "" {
			var st fdsecMaskCheckpointState
			if lerr := loadCheckpointJSON(maskCPPath, &st); lerr == nil &&
				st.Schema == fdsecMaskCheckpointSchema &&
				st.Version == fdsecMaskCheckpointVersion &&
				st.MaskKeyHash == maskKeyHash &&
				!st.UpdatedAt.IsZero() &&
				checkpointNow().Sub(st.UpdatedAt) <= checkpointRetention {
				for k, v := range st.Items {
					maskItems[k] = v
				}
			} else if !errors.Is(lerr, os.ErrNotExist) {
				removeCheckpoint(maskCPPath)
			}
		}
	}
	saveMaskCP := func() {
		if !multi || maskCPPath == "" || len(maskItems) == 0 {
			return
		}
		_ = saveCheckpointJSON(maskCPPath, fdsecMaskCheckpointState{
			Schema:      fdsecMaskCheckpointSchema,
			Version:     fdsecMaskCheckpointVersion,
			MaskKeyHash: maskKeyHash,
			Items:       maskItems,
			UpdatedAt:   checkpointNow().UTC(),
		})
	}

	if multi {
		maskResults = make([]fdsecSecureSummary, 0, len(screened))
		o.secureResults = &maskResults
	}
	for _, t := range screened {
		// No further target is started after a stop (FDSEC-02).
		if runStopRequested() {
			saveMaskCP()
			recordResumeNext("Re-run with --resume to continue sealing remaining files.")
			fmt.Printf("Stopped: %d of %d packed; the rest were not touched.\n", packed, len(screened))
			if multi {
				recordFdsecMaskSummary(maskResults, packed, skipped, failed)
			}
			finishFdsecSecureUndo(o, true, failed > 0)
			return errFdsecStopped
		}
		var srcHash, srcFpHash, expectedDstHash string
		if multi {
			srcHash = sha256HexString(strings.ToLower(canonicalResumePath(t)))
			if fi, serr := os.Stat(t); serr == nil {
				if !fi.IsDir() {
					if fp, ferr := computeFileFingerprint(t, fi); ferr == nil {
						srcFpHash = hashFileFingerprint(fp)
					}
					if !o.rename {
						if dstCand, derr := fdsecContainerPath(t, fi.Name(), o); derr == nil {
							expectedDstHash = sha256HexString(strings.ToLower(canonicalResumePath(dstCand)))
							if resumeMode && !resetMode && srcFpHash != "" {
								if prev, ok := maskItems[srcHash]; ok && prev.SourceFpHash == srcFpHash && prev.ContainerPathHash == expectedDstHash {
									if _, dstErr := os.Stat(dstCand); dstErr == nil {
										resumedMask++
										packed++
										continue
									}
								}
							}
						}
					}
				}
			}
		}
		if perr := fdsecSecureOne(t, o, cred, hl); perr != nil {
			if fdsecStopped(perr) {
				saveMaskCP()
				recordResumeNext("Re-run with --resume to continue sealing remaining files.")
				fmt.Printf("Stopped: %d of %d packed; the rest were not touched.\n", packed, len(screened))
				if multi {
					recordFdsecMaskSummary(maskResults, packed, skipped, failed)
				}
				finishFdsecSecureUndo(o, true, failed > 0)
				return perr
			}
			if !multi {
				finishFdsecSecureUndo(o, false, true)
				return perr
			}
			if firstErr == nil {
				firstErr = perr
			}
			failed++
			runItem("failed", t, perr.Error())
			fmt.Fprintf(os.Stderr, "Error: %v\n", perr)
			continue
		}
		if masked && srcHash != "" && srcFpHash != "" && expectedDstHash != "" {
			maskItems[srcHash] = fdsecMaskCheckpointItem{
				SourceFpHash:      srcFpHash,
				ContainerPathHash: expectedDstHash,
			}
			saveMaskCP()
		}
		packed++
	}
	if multi {
		if resumedMask > 0 {
			runNumber("resumedFiles", int64(resumedMask))
			runData("resumed", true)
		}
		if firstErr == nil {
			removeCheckpoint(maskCPPath)
		} else {
			saveMaskCP()
			recordResumeNext("Re-run with --resume to retry failed files without re-sealing completed ones.")
		}
		recordFdsecMaskSummary(maskResults, packed, skipped, failed)
	}
	finishFdsecSecureUndo(o, false, firstErr != nil)
	if firstErr != nil {
		return fmt.Errorf("%d of %d files packed; first failure: %w", packed, len(targets), firstErr)
	}
	return nil
}

func fdsecRecycleEntry(o *fdsecOpts, absPath string, isDir bool, size int64, modTime time.Time, mode uint32, fileCount int64) error {
	cleanPath := filepath.Clean(absPath)
	if a, aerr := fsx.Abs(cleanPath); aerr == nil {
		cleanPath = a
	}
	if !isDir && modTime.IsZero() {
		if fi, serr := os.Lstat(cleanPath); serr == nil {
			if size == 0 {
				size = fi.Size()
			}
			modTime = fi.ModTime()
			mode = uint32(fi.Mode().Perm())
		}
	}
	volRoot, _ := volumeRootForUndoPath(cleanPath)
	if o.undoJournal == nil {
		summary := o.undoSummary
		if summary == "" {
			summary = "secure del " + filepath.Base(cleanPath)
		}
		j, jerr := openUndoJournal(undoRunHeader{
			Operation: "secure-del",
			Summary:   summary,
			Undoable:  true,
			Storage:   "recycle-bin",
		})
		if jerr != nil {
			return fmt.Errorf("cannot open undo journal: %w", jerr)
		}
		o.undoJournal = j
	}
	opName := undoOpDelete
	if isDir {
		opName = undoOpDeleteDir
	}
	if fileCount <= 0 {
		fileCount = 1
	}
	o.undoSeq++
	seq := o.undoSeq
	if werr := o.undoJournal.recordEntry(undoJournalLine{
		Seq:        seq,
		Op:         opName,
		Phase:      undoPhaseIntent,
		Src:        cleanPath,
		IsDir:      isDir,
		Size:       size,
		Mtime:      formatUndoTime(modTime),
		Mode:       mode,
		FileCount:  fileCount,
		VolumeRoot: volRoot,
	}); werr != nil {
		return werr
	}
	rec, rerr := recycleWithLockRetry(nil, cleanPath)
	if rerr != nil {
		_ = o.undoJournal.recordEntry(undoJournalLine{Seq: seq, Op: opName, Phase: undoPhaseAborted})
		return rerr
	}
	_ = o.undoJournal.recordEntry(undoJournalLine{
		Seq:         seq,
		Op:          opName,
		Phase:       undoPhaseDone,
		VolumeRoot:  rec.VolumeRoot,
		RecycleInfo: rec.InfoPath,
		RecycleData: rec.DataPath,
	})
	o.undoFiles += fileCount
	o.undoBytes += size
	return nil
}

func finishFdsecSecureUndo(o *fdsecOpts, stopped, hadErr bool) {
	if o == nil || o.undoJournal == nil {
		return
	}
	j := o.undoJournal
	o.undoJournal = nil
	status := "completed"
	if stopped {
		status = "stopped"
	} else if hadErr {
		if o.undoFiles > 0 {
			status = "partial"
		} else {
			status = "failed"
		}
	}
	_ = j.closeFinish(status, o.undoFiles, o.undoBytes, o.undoBytes)
	if o.undoFiles > 0 {
		runNumber("runId", j.runID)
		runData("runId", j.runID)
		runData("undoable", true)
		runData("storage", "recycle-bin")
		runUndo(true, "recycle-bin", j.runID)
		fmt.Printf("run %d: original(s) moved to Recycle Bin (%s), can be undone with: filedo undo %d\n",
			j.runID, formatBytesInt64(o.undoBytes), j.runID)
	}
}

func recordFdsecMaskSummary(results []fdsecSecureSummary, packed, skipped, failed int) {
	if results == nil {
		results = []fdsecSecureSummary{}
	}
	var totalContainer, totalSource, totalEntries int64
	for _, r := range results {
		totalContainer += r.ContainerBytes
		totalSource += r.SourceBytes
		totalEntries += r.Entries
	}
	runNumber("packed", packed)
	runNumber("skipped", skipped)
	runNumber("failed", failed)
	runNumber("containerBytes", totalContainer)
	runNumber("sourceBytes", totalSource)
	runNumber("entries", totalEntries)
	runSetData(map[string]interface{}{
		"packed":         packed,
		"skipped":        skipped,
		"failed":         failed,
		"containerBytes": totalContainer,
		"sourceBytes":    totalSource,
		"entries":        totalEntries,
		"containers":     results,
	})
}

func recordFdsecSecureOutcome(o *fdsecOpts, s fdsecSecureSummary) {
	if o != nil && o.secureResults != nil {
		*o.secureResults = append(*o.secureResults, s)
		return
	}
	runNumber("containerBytes", s.ContainerBytes)
	runNumber("sourceBytes", s.SourceBytes)
	runNumber("chunks", s.Chunks)
	runNumber("suite", s.Suite)
	runNumber("formatVersion", s.FormatVersion)
	runNumber("entries", s.Entries)
	data := map[string]interface{}{
		"container":           s.Container,
		"containerBytes":      s.ContainerBytes,
		"sourceBytes":         s.SourceBytes,
		"chunks":              s.Chunks,
		"suite":               s.Suite,
		"formatVersion":       s.FormatVersion,
		"isTree":              s.IsTree,
		"entries":             s.Entries,
		"originalDisposition": s.OriginalDisposition,
	}
	if s.IsTree {
		runNumber("files", s.Files)
		runNumber("folders", s.Folders)
		data["files"] = s.Files
		data["folders"] = s.Folders
	}
	runSetData(data)
}

func setFdsecOriginalDisposition(o *fdsecOpts, disp string) {
	if o != nil && o.secureResults != nil {
		rs := *o.secureResults
		if len(rs) > 0 {
			rs[len(rs)-1].OriginalDisposition = disp
		}
		return
	}
	runData("originalDisposition", disp)
}

// fdsecScreenSource refuses everything that is not a plain, not-yet-packed
// file or an ordinary folder, naming the alternative rather than the rule
// (invariant 5). A folder's own entries are screened by the walk
// (fdsec.ScanTree), which refuses a reparse point anywhere inside it; here the
// folder itself is screened, the way a file is.
func fdsecScreenSource(path string) error {
	fi, err := os.Stat(path)
	if err != nil {
		return err
	}
	if fi.IsDir() {
		if fdsecRefusedReparse(path) {
			return fmt.Errorf("%s is a reparse point (junction/symlink/mount point) and is refused as a source", path)
		}
		if vol := filepath.VolumeName(path); vol != "" {
			if abs, aerr := fsx.Abs(path); aerr == nil && filepath.Clean(abs) == filepath.Clean(vol+`\`) {
				return fmt.Errorf("%s is the root of a drive: secure packs one folder, never a whole drive", path)
			}
		}
		return nil
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", path)
	}
	if fdsecRefusedReparse(path) {
		return fmt.Errorf("%s is a reparse point (junction/symlink/mount point) and is refused as a source", path)
	}
	if strings.EqualFold(filepath.Ext(path), ".fd-sec") {
		return fmt.Errorf("%s is already a .fd-sec container: packing a container again is refused; unsecure it first if that is what you meant", path)
	}
	return nil
}

func fdsecSecureOne(path string, o *fdsecOpts, cred fdsec.Credential, hl *HistoryLogger) error {
	if jsonOutputMode && (o.del || o.wipe) && !o.assumeYes {
		return wrapInteractiveRefusal(usagef("removing or wiping the original requires confirmation; pass -y to proceed without a prompt"))
	}
	fi, err := os.Stat(path)
	if err != nil {
		return err
	}
	if fi.IsDir() {
		if o.suite2 {
			return usagef("%s is a folder, and suite 2 seals exactly one file; a folder packs as suite 3 - drop suite2", path)
		}
		return fdsecSecureTree(path, o, cred, hl)
	}

	// Destination: beside the source by default, original extension dropped
	// from the visible name (Q3); rename = a random name with no extension at
	// all - a nameless blob (spec 5.6).
	dstPath, err := fdsecContainerPath(path, fi.Name(), o)
	if err != nil {
		return err
	}
	// The container can never be the original itself: `secure to <source>`
	// used to delete the only copy on "o = overwrite" and then fail to open
	// it (FDSEC-03). Refused before a byte moves.
	if same, _ := sameFilePaths(path, dstPath); same {
		return usagef("the destination %s is the file being packed; name another destination", dstPath)
	}
	snapshot := takeFdsecSnapshot(path, fi)

	// Force exit only: a graceful stop ends PackFile at a chunk boundary and
	// PackFile removes its own temporary file after closing it, so the
	// cleanup never acts on a handle the pack still owns (FDSEC-02). The
	// registration ends with this file.
	removeCleanup := globalInterruptHandler.AddCleanup(func() {
		if globalInterruptHandler.IsForceExit() {
			removeFdsecPartials(dstPath)
		}
	})
	defer removeCleanup()

	meta := fdsecMetadataFromStat(fi)
	suite := uint8(fdsec.SuiteID1)
	var info fdsec.Info
	// The collision rule runs before the pack and again whenever the name
	// turns out to be taken at the final rename - another secure of a file
	// with the same stem (IMG_0001.JPG and IMG_0001.CR2 from one Explorer
	// multi-select) may have claimed it in the meantime. The rename never
	// replaces what it finds (FDSEC-01); only an overwrite the user chose for
	// that exact path does, and only after the new container verified
	// (FDSEC-03).
	for attempt := 0; ; attempt++ {
		var replace bool
		dstPath, replace, err = fdsecResolveCollision(dstPath, o, false)
		if err != nil {
			return err
		}
		removeOldFdsecPartials(dstPath)
		opts := []fdsec.StreamOption{newFdsecTracker("secure", fi.Size()), fdsecStreamStop(), fdsecReadBackVerifyOpt()}
		if replace {
			opts = append(opts, fdsec.AllowReplace())
		}
		if o.suite2 {
			// Suite 2 seals the name, the size and the time of encryption only;
			// the original's own timestamps are not carried (FDSEC-FORMAT.md 18.9).
			suite = fdsec.SuiteID2
			info, err = fdsec.PackFileSuite2(dstPath, path, meta, cred, opts...)
		} else {
			info, err = fdsec.PackFile(dstPath, path, meta, cred, fdsec.Params{}, opts...)
		}
		if errors.Is(err, fdsec.ErrExists) && attempt < 5 {
			fmt.Printf("%s%s was created by something else while this pack ran; choosing again.\n", fdsecEndProgress(), dstPath)
			continue
		}
		if fdsecStopped(err) {
			recordResumeNext("Re-run with --resume to continue sealing.")
			fmt.Printf("%sStopped: nothing was written for %s; the original is untouched.\n", fdsecEndProgress(), path)
			return errFdsecStopped
		}
		if err != nil {
			return err
		}
		break
	}
	if o.produced != nil {
		o.produced[fdsecPathKey(dstPath)] = true
	}

	secrecy := "encrypted"
	if len(cred) == 0 {
		secrecy = "obfuscation only - NO SECRECY (empty password)"
	}
	fmt.Printf("%sOK %s -> %s (suite %d, %s, %s, %d chunks, container %s)\n",
		fdsecEndProgress(), path, dstPath, suite, secrecy, formatBytes(uint64(info.Size)), info.Chunks, formatBytes(uint64(info.TotalLen)))
	if o.rename {
		runArtifactWithHistory("container", dstPath, filepath.Dir(dstPath))
	} else {
		runArtifact("container", dstPath)
	}
	recordFdsecSecureOutcome(o, fdsecSecureSummary{
		Container:           dstPath,
		ContainerBytes:      info.TotalLen,
		SourceBytes:         info.Size,
		Chunks:              info.Chunks,
		Suite:               suite,
		FormatVersion:       fdsec.FormatVersion,
		IsTree:              false,
		Entries:             1,
		OriginalDisposition: "kept",
	})
	if o.rename {
		// Neither the original's name nor the blob's: the folder is all the
		// history may know, or it becomes the map from one to the other
		// (CLI-21, decision recorded 2026-09-25).
		hl.HideTarget(path)
		runHideTargetPath(path)
		recordReceiptSecuredContainer(dstPath, info.TotalLen, true)
		hl.SetResult("container", filepath.Dir(dstPath))
	} else {
		recordReceiptSecuredContainer(dstPath, info.TotalLen, false)
		hl.SetResult("container", dstPath)
	}
	hl.SetResult("suite", suite)
	hl.SetResult("secrecy", secrecy)

	// Disposition of the original - only now: PackFile already reopened the
	// container and verified every chunk against the original's own digest
	// (invariant 1). Offered, prompted, never assumed (Q9).
	if o.del || o.wipe {
		kept := func(reason string) {
			fmt.Printf("Original kept (%s): %s\n", reason, path)
			setFdsecOriginalDisposition(o, "kept")
		}
		if fdsecBeforeDisposition != nil {
			fdsecBeforeDisposition(path)
		}
		// Nothing is deleted under a Stopped verdict (FDSEC-02).
		if runStopRequested() {
			kept("stopped before the original was removed; the container is complete and verified")
			hl.SetResult("original", "kept")
			return errFdsecStopped
		}
		// The container holds the original as it was when it was packed; an
		// edit made since - during the read-back, or while the question below
		// waits - would be deleted with it (FDSEC-12). Checked here and again
		// right before the removal.
		if why := snapshot.changedSince(path); why != "" {
			kept(why)
			hl.SetResult("original", "kept")
			return nil
		}
		// lastCheck is the same two questions asked immediately before the
		// removal, after any prompt: the answer it returns is what the run
		// reports when the original is kept.
		lastCheck := func() (proceed bool, err error) {
			if runStopRequested() {
				kept("stopped before the original was removed; the container is complete and verified")
				hl.SetResult("original", "kept")
				return false, errFdsecStopped
			}
			if why := snapshot.changedSince(path); why != "" {
				kept(why)
				hl.SetResult("original", "kept")
				return false, nil
			}
			return true, nil
		}
		// keptForLinks is the answer to an original with another name: the
		// overwrite would reach every name, so the container stands and the
		// original stays exactly as it was (AUD-03-F1).
		keptForLinks := func(e *hardLinkedError) {
			kept(fmt.Sprintf("it has %d hard links and an overwrite would destroy the other names too; remove the extra links, or use del", e.Links))
			hl.SetResult("original", "kept")
		}
		switch {
		case o.wipe:
			if refusal, lerr := wipeLinkRefusal(path); lerr != nil {
				return lerr
			} else if refusal != nil {
				keptForLinks(refusal)
				return nil
			}
			// The caveat is information, not a prompt, so -y does not skip it
			// (invariant 9): a user who automates the wipe still has to be
			// told what an overwrite-in-place is worth on modern storage.
			fmt.Printf("\nThe container was verified against the original's digest.\n")
			fmt.Printf("WIPE will overwrite and remove the original %s.\n", path)
			fmt.Printf("Honest caveat: on SSDs, copy-on-write and journaled volumes, overwrite-in-place\nlowers the odds of recovery but does not guarantee erasure.\n")
			if !o.assumeYes {
				fmt.Printf("Type WIPE to continue: ")
				line, rerr := readConsoleLine()
				if rerr != nil {
					// Nobody could answer - not a refusal: the original stays,
					// the container stands, and the run is not a success
					// (SP-0126 R1). A typed word short of WIPE is a refusal,
					// and that stays Done.
					kept("nobody could answer the question")
					setFdsecOriginalDisposition(o, "not-asked")
					hl.SetResult("original", "not-asked")
					return usagef("the wipe needs a confirmation: nobody could answer the prompt, nothing wiped - pass -y to wipe without a prompt")
				}
				if strings.TrimSpace(line) != "WIPE" {
					kept("wipe not confirmed")
					hl.SetResult("original", "kept")
					return nil
				}
			}
			if ok, cerr := lastCheck(); !ok {
				return cerr
			}
			if werr := wipeFileInPlace(path); werr != nil {
				var linked *hardLinkedError
				if errors.As(werr, &linked) {
					keptForLinks(linked)
					return nil
				}
				return werr
			}
			fmt.Printf("Original overwritten and removed: %s\n", path)
			runNumber("freedBytes", info.Size)
			runData("artifactsRemaining", false)
			setFdsecOriginalDisposition(o, "wiped")
			runUndo(false, "none", 0)
			if !o.rename {
				recordReceiptDeleted("wiped", path, info.Size)
			}
			hl.SetResult("original", "wiped")
		case o.del:
			if !o.assumeYes {
				fmt.Printf("\nThe container was verified against the original's digest.\n")
				fmt.Printf("Delete the original %s? This is a normal delete - the bytes stay recoverable until reused (y/N): ", path)
				line, rerr := readConsoleLine()
				if rerr != nil {
					// Nobody could answer - not a refusal: the original stays,
					// the container stands, and the run is not a success
					// (SP-0126 R1). A typed "n" is a refusal, and that stays
					// Done.
					kept("nobody could answer the question")
					setFdsecOriginalDisposition(o, "not-asked")
					hl.SetResult("original", "not-asked")
					return usagef("the delete needs a confirmation: nobody could answer the prompt, nothing deleted - pass -y to delete without a prompt")
				}
				if ans := strings.ToLower(strings.TrimSpace(line)); ans != "y" && ans != "yes" {
					kept("delete not confirmed")
					hl.SetResult("original", "kept")
					return nil
				}
			}
			if ok, cerr := lastCheck(); !ok {
				return cerr
			}
			if !o.permanent {
				if rerr := fdsecRecycleEntry(o, path, false, info.Size, time.Time{}, 0, 1); rerr != nil {
					return rerr
				}
				fmt.Printf("Original moved to Recycle Bin (undoable): %s\n", path)
				runNumber("freedBytes", info.Size)
				runData("artifactsRemaining", false)
				setFdsecOriginalDisposition(o, "deleted")
				if !o.rename {
					recordReceiptDeleted("deleted", path, info.Size)
				}
				hl.SetResult("original", "deleted")
			} else {
				if rerr := removeWithLockRetry(nil, path); rerr != nil {
					return rerr
				}
				fmt.Printf("Original removed permanently (cannot be undone): %s\n", path)
				runNumber("freedBytes", info.Size)
				runData("artifactsRemaining", false)
				setFdsecOriginalDisposition(o, "deleted")
				runData("undoable", false)
				runData("storage", "none")
				runUndo(false, "none", 0)
				if !o.rename {
					recordReceiptDeleted("deleted", path, info.Size)
				}
				hl.SetResult("original", "deleted")
			}
		}
	}
	return nil
}

// fdsecContainerPath resolves where a container lands: beside the source
// (default), inside `to <dir>`, or exactly at `to <path>` whose parent must
// exist - a folder is never guessed into being (spec 5.6).
func fdsecContainerPath(srcPath, srcName string, o *fdsecOpts) (string, error) {
	return fdsecContainerPathFor(srcPath, strings.TrimSuffix(srcName, filepath.Ext(srcName)), o)
}

// fdsecContainerPathFor is fdsecContainerPath with the visible stem already
// chosen: a file drops its extension, a folder keeps its whole name - a
// folder's name has no extension to drop (FDSEC-FORMAT section 1).
func fdsecContainerPathFor(srcPath, stem string, o *fdsecOpts) (string, error) {
	if stem == "" {
		stem = "_"
	}
	name := stem + ".fd-sec"
	if o.rename {
		name = fdsecRandomName()
	}
	if !o.haveTo {
		return filepath.Join(filepath.Dir(srcPath), name), nil
	}
	if st, err := os.Stat(o.to); err == nil {
		if st.IsDir() {
			return filepath.Join(o.to, name), nil
		}
		return o.to, nil // exact container path; the caller's collision check handles existence
	}
	if _, perr := os.Stat(filepath.Dir(o.to)); perr != nil {
		return "", fmt.Errorf("destination parent %s does not exist; refusing to invent a folder (create it first if you want it)", filepath.Dir(o.to))
	}
	return o.to, nil
}

// fdsecResolveCollision never clobbers silently (invariant 2, spec 5.6):
// under -y the name gains a numeric suffix; interactively the user may
// overwrite, suffix or cancel.
//
// "Overwrite" deletes nothing here. It returns replace=true, and the caller
// hands that to the one rename that puts the new, verified bytes in place -
// so a pack that fails after the answer, a source that cannot be opened, or a
// destination that is the source itself costs the user nothing (FDSEC-03).
// A container this very run produced (the first match of a mask whose second
// match has the same stem) is never offered for overwrite: its original may
// already be gone. With hideName the message names the folder rather than the
// file, because a restored file's name is the container's sealed name
// (FDSEC-06).
func fdsecResolveCollision(dstPath string, o *fdsecOpts, hideName bool) (string, bool, error) {
	return fdsecResolveCollisionWith(dstPath, o, hideName, fdsecAskCollision)
}

// fdsecAskCollision is the console half of the collision rule, a variable so
// the rule can be tested without a console.
var fdsecAskCollision = func(shown string) (string, error) {
	if jsonOutputMode {
		return "", wrapInteractiveRefusal(usagef("%s already exists; pass -y to write a suffixed name, or name another destination with to <path>", shown))
	}
	// Off a terminal there is nobody to answer, and an unanswerable prompt
	// must not come back as an I/O error: say what to pass instead.
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return "", usagef("%s already exists and stdin is not a terminal, so the overwrite question cannot be asked; pass -y to write a suffixed name instead, or name the destination with to <path>", shown)
	}
	fmt.Printf("\n%s already exists.\n  o = overwrite it, s = write a suffixed name (default), anything else cancels: ", shown)
	line, err := readConsoleLine()
	if err != nil {
		return "", fmt.Errorf("collision at %s: %w", shown, err)
	}
	return line, nil
}

func fdsecResolveCollisionWith(dstPath string, o *fdsecOpts, hideName bool, ask func(shown string) (string, error)) (string, bool, error) {
	shown := dstPath
	if hideName {
		shown = "a file with the restored name in " + filepath.Dir(dstPath)
	}
	if _, err := os.Lstat(dstPath); os.IsNotExist(err) {
		return dstPath, false, nil
	} else if err != nil {
		if hideName {
			return "", false, fmt.Errorf("cannot examine the destination in %s: %w", filepath.Dir(dstPath), errors.Unwrap(err))
		}
		return "", false, err
	}
	producedHere := o != nil && o.produced != nil && o.produced[fdsecPathKey(dstPath)]
	if (o != nil && o.assumeYes) || producedHere {
		suffixed, err := fdsecSuffixedName(dstPath, false)
		if err != nil {
			return "", false, err
		}
		if hideName {
			fmt.Printf("Exists, -y given: writing a suffixed name in %s instead\n", filepath.Dir(dstPath))
		} else {
			fmt.Printf("Exists, -y given: writing %s instead\n", suffixed)
		}
		return suffixed, false, nil
	}
	line, err := ask(shown)
	if err != nil {
		return "", false, err
	}
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "o":
		return dstPath, true, nil
	case "s", "":
		suffixed, err := fdsecSuffixedName(dstPath, false)
		return suffixed, false, err
	default:
		return "", false, fmt.Errorf("cancelled: %s exists", shown)
	}
}

func fdsecIsDir(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

// fdsecPathKey is a path in the form two spellings of one path share.
func fdsecPathKey(p string) string {
	if abs, err := fsx.Abs(p); err == nil {
		p = abs
	}
	return strings.ToLower(filepath.Clean(p))
}

// fdsecRandomName: Latin letters and digits, up to 24 characters, no
// extension (spec 5.1, the rename option).
func fdsecRandomName() string {
	const alphabet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	b := make([]byte, 24)
	for i := range b {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(alphabet))))
		if err != nil {
			panic("fdsec: crypto/rand failed: " + err.Error())
		}
		b[i] = alphabet[n.Int64()]
	}
	return string(b)
}

// fdsecRefuseMask turns a wildcard target into the usage error it actually is.
// Only `secure` takes a mask (Q10: one container per matched file); every verb
// that *opens* a container takes exactly one. Without this the mask reaches
// the filesystem and comes back as "The filename, directory name, or volume
// label syntax is incorrect" at exit 5 - an I/O class for what is plainly a
// usage error, which is the one thing the error taxonomy exists to prevent.
//
// For `reveal` there is a second reason, and it is not ergonomics: a batch of
// reveals would put many plaintext copies on disk at once, which is the shape
// of malware staging rather than of opening a file. The reveal is deliberately
// one file at a time.
func fdsecRefuseMask(path, verb string) error {
	// The volume name is not part of a mask: the ? of a \\?\ prefix is the
	// long-path spelling, not a wildcard (AUD-03-F2).
	if !strings.ContainsAny(path[len(filepath.VolumeName(path)):], "*?") {
		return nil
	}
	if verb == "reveal" {
		return usagef("%s is a mask, and reveal takes exactly one container. A reveal writes a readable copy, so a batch of them would put many plaintext copies on disk at once - that is deliberately not offered. Reveal them one at a time", path)
	}
	return usagef("%s is a mask, and %s takes exactly one container (a mask is a secure option: one container per matched file). Name the container, or loop over them from a .lst batch file", path, verb)
}

// fdsecScreenContainer is the screening every path that opens a container
// performs before it asks for a credential: a folder is not a container, a
// reparse point is refused as a source (invariant 6), and a file too small or
// wrongly sized to hold one is refused before a password is ever asked for.
// That length test is all the screening there can be: a container carries no
// marker, so nothing short of the password can say whether this file is one.
// Shared by unsecure and reveal so the two cannot drift apart on what they
// accept.
func fdsecScreenContainer(path, verb string) error {
	if err := fdsecRefuseMask(path, verb); err != nil {
		return err
	}
	fi, err := os.Stat(path)
	if err != nil {
		return err
	}
	if fi.IsDir() {
		return fmt.Errorf("%s is a folder, not a container", path)
	}
	if fdsecRefusedReparse(path) {
		return fmt.Errorf("%s is a reparse point (junction/symlink/mount point) and is refused as a source", path)
	}
	if err := fdsec.ScreenLength(fi.Size()); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

// fdsecUnsecure restores the original from a verified container.
func fdsecUnsecure(path string, args []string, hl *HistoryLogger) error {
	o, err := parseFdsecArgs(args, "unsecure")
	if err != nil {
		return err
	}
	if err := fdsecScreenContainer(path, "unsecure"); err != nil {
		return err
	}
	fi, err := os.Stat(path)
	if err != nil {
		return err
	}
	// The restored file can never land on the container itself: `unsecure to
	// <the container> del` answered "o" then "y" used to remove both
	// (FDSEC-03). Refused before a byte moves.
	if o.haveTo {
		if same, _ := sameFilePaths(path, o.to); same {
			return usagef("the destination %s is the container being restored; name another destination", o.to)
		}
	}

	// SP-0008: `start` restores into a protected per-run sandbox and removes
	// the copy when the console window closes, instead of leaving the
	// decrypted original beside the container for good. `here` and `to` are
	// the user naming a destination of their own, so those keep the ordinary
	// restore - a permanent file where they asked for it - and only the
	// default location changes.
	sandboxed := o.start && !o.here && !o.haveTo
	if sandboxed && o.del {
		return usagef("start and del do not combine: start now restores into a temporary sandbox and removes the copy when the window closes, so deleting the container would leave you with neither. Name a destination you keep - unsecure <container> to <dest> start del - or unsecure it first and start it yourself")
	}

	if isDryRun() {
		var plannedFiles int64 = 1
		var plannedBytes int64 = fi.Size()
		credSupplied := o.credSrc != ""
		isTree := false
		if credSupplied {
			cred, cerr := resolveFdsecOpenCredential(o, path)
			if cerr != nil {
				return cerr
			}
			defer clear(cred)
			src, oerr := os.Open(path)
			if oerr != nil {
				return oerr
			}
			defer src.Close()
			c, oerr := fdsec.Open(src, cred)
			if oerr != nil {
				return oerr
			}
			if c.IsTree() {
				if o.start {
					return usagef("%s holds a folder, and start hands one file to its registered handler. Restore the folder instead: filedo %s unsecure [here | to <dest>]", path, path)
				}
				isTree = true
				tm, tentries, terr := c.VerifyTree(fdsecStreamStop())
				if terr != nil {
					return terr
				}
				plannedFiles = 0
				for _, te := range tentries {
					if !te.IsDir() {
						plannedFiles++
					}
				}
				plannedBytes = tm.TotalSize
			} else {
				meta, uerr := c.Unpack(io.Discard, fdsecStreamStop())
				if uerr != nil {
					return uerr
				}
				plannedFiles = 1
				plannedBytes = meta.Size
			}
		}
		canUndo := false
		undoStorage := "none"
		undoReason := ""
		if o.del && !o.permanent {
			volRoot, _ := volumeRootForUndoPath(path)
			ok, reason, perr := checkRecyclePreflight(map[string]int64{volRoot: fi.Size()})
			if perr != nil {
				return perr
			}
			if ok {
				canUndo = true
				undoStorage = "recycle-bin"
			} else {
				undoReason = reason
			}
		}
		runNumber("plannedFiles", plannedFiles)
		runNumber("plannedBytes", plannedBytes)
		runNumber("containerBytes", fi.Size())
		dryData := map[string]interface{}{
			"dryRun":               true,
			"container":            path,
			"isTree":               isTree,
			"credentialRequired":   !credSupplied,
			"deleteContainer":      o.del,
			"undoFeasible":         canUndo,
			"undoStorage":          undoStorage,
			"requiresConfirmation": o.del && !o.assumeYes,
		}
		if undoReason != "" {
			dryData["undoReason"] = undoReason
		}
		if o.haveConflict {
			dryData["conflictPolicy"] = string(o.conflict)
		}
		runSetData(dryData)
		if o.del && !canUndo && !o.permanent && undoReason != "" {
			runNext(outcomeNext{
				AllowOption: "--permanent",
				Hint:        undoReason + "; pass --permanent to delete the container permanently without undo.",
			})
		}
		fmt.Printf("Dry run (unsecure): container %s (%s); nothing restored.\n",
			path, formatBytes(uint64(fi.Size())))
		return nil
	}
	if o.del && !o.permanent {
		volRoot, _ := volumeRootForUndoPath(path)
		ok, reason, perr := checkRecyclePreflight(map[string]int64{volRoot: fi.Size()})
		if perr != nil {
			return perr
		}
		if !ok {
			return undoPreflightRefusal(reason, "pass --permanent to delete the container permanently without undo")
		}
	}
	var startRoot string
	if sandboxed {
		startRoot, err = fdsecStartRoot(fi.Size())
		if err != nil {
			return err
		}
	}

	if jsonOutputMode && o.del && !o.assumeYes {
		return wrapInteractiveRefusal(usagef("deleting the container after unsecure requires confirmation; pass -y to proceed without a prompt"))
	}
	cred, err := resolveFdsecOpenCredential(o, path)
	if err != nil {
		return err
	}

	// One key derivation opens the head, and only then is it known whether the
	// container holds one file or a folder (the suite is inside the mask).
	src, err := os.Open(path)
	if err != nil {
		return err
	}
	defer src.Close()
	hl.SetResult("container", path)
	c, err := fdsec.Open(src, cred)
	if err != nil {
		return err
	}
	if c.IsTree() {
		if o.start {
			return usagef("%s holds a folder, and start hands one file to its registered handler. Restore the folder instead: filedo %s unsecure [here | to <dest>]", path, path)
		}
		return fdsecUnsecureTree(path, c, src, fi.Size(), o, hl)
	}

	// Restore to a temporary sibling, then rename into the final name once
	// every chunk and the final digest have verified (invariant 3: an
	// interrupted restore leaves nothing that looks complete). The sibling is
	// inside the sandbox for a `start`: a temporary plaintext beside the
	// container would leak exactly what the sandbox exists to hide, however
	// briefly.
	var dir string
	var sb *fdsecStartSandbox
	if sandboxed {
		sb, err = fdsecStartSandboxOpen(startRoot)
		if err != nil {
			return err
		}
		defer sb.closeUnlessScheduled()
		dir = sb.dir
	} else {
		dir, err = fdsecRestoreDir(o, path)
		if err != nil {
			return err
		}
		removeDeadFdsecRestores(dir)
	}
	tmp, err := os.CreateTemp(dir, fdsecRestorePattern())
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	remove := true
	defer func() {
		if remove {
			tmp.Close()
			os.Remove(tmpPath)
		}
	}()
	// A graceful stop ends the unpack at a chunk boundary and the defer above
	// closes and removes the temporary file. A forced exit skips every defer,
	// so this cleanup closes the handle itself - an open file cannot be
	// deleted on Windows, which is how a second Ctrl+C used to leave a
	// plaintext .fdsec-restore-* beside the container (FDSEC-02).
	removeCleanup := globalInterruptHandler.AddCleanup(func() {
		if globalInterruptHandler.IsForceExit() {
			tmp.Close()
			os.Remove(tmpPath)
		}
	})
	defer removeCleanup()

	// The sealed name is checked against the destination before the first chunk
	// is written (FDSEC-BEHAVIOUR 1.6 section 18): a name the format accepts and
	// Windows cannot create stops the restore here, as an I/O-class refusal with
	// nothing written, and never as damage. rename and an exact to <path> do not
	// use the sealed name, so they pass.
	var unpackSink io.Writer = tmp
	var unpackHasher interface {
		io.Writer
		Sum([]byte) []byte
	}
	var unpackBytes int64
	if isVerifiedMode() {
		h := sha256.New()
		unpackHasher = h
		unpackSink = &countingHashWriter{w: tmp, h: h, n: &unpackBytes}
	}
	meta, err := c.Unpack(unpackSink, newFdsecTracker("unsecure", fi.Size()), fdsecStreamStop(),
		fdsecNameGate(fdsecUseFile, fdsecSealedNameIsUsed(o, sandboxed)))
	if fdsecStopped(err) {
		recordResumeNext("Re-run unsecure with --resume to retry.")
		fmt.Printf("%sStopped: nothing was restored and the container is untouched.\n", fdsecEndProgress())
		return errFdsecStopped
	}
	if err != nil {
		return err
	}
	if err := callstat.Sync("flush.file", tmp); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if isVerifiedMode() {
		var sum [sha256.Size]byte
		copy(sum[:], unpackHasher.Sum(nil))
		if err := verifyWrittenFile(context.Background(), tmpPath, sum, unpackBytes); err != nil {
			return err
		}
	}
	if runStopRequested() {
		fmt.Printf("%sStopped: nothing was restored and the container is untouched.\n", fdsecEndProgress())
		return errFdsecStopped
	}

	// Final name: the true name by default (here = the current directory,
	// rename = a random one, to = an exact path or directory). A sandboxed
	// start resolves its own, because the sealed name has to be screened
	// before it names anything - see fdsecStartSandbox.path.
	var finalPath string
	var origDest string
	var conflictRenamed, conflictReplaced bool
	var appliedPolicy, replaceReason string
	var replaceUndoRunID int64
	var replaceUndoStorage string
	if sandboxed {
		finalPath, err = sb.path(meta.Name, o.rename)
		if err != nil {
			return err
		}
		if err := renameNoReplace(tmpPath, finalPath); err != nil {
			return fdsecScreenEventError(fdsecRenameError(err))
		}
	} else {
		finalPath, err = fdsecRestorePath(path, meta.Name, o)
		if err != nil {
			return fdsecScreenEventError(err)
		}
		origDest = finalPath
		if o.haveConflict {
			srcMtime := fi.ModTime()
			if !meta.ModifiedAt.IsZero() {
				srcMtime = meta.ModifiedAt
			}
			for attempt := 0; ; attempt++ {
				dstInfo, lerr := os.Lstat(finalPath)
				if errors.Is(lerr, os.ErrNotExist) {
					if same, _ := sameFilePaths(finalPath, path); same {
						return usagef("the restored file would replace the container it comes from; name another destination with to <path>")
					}
					err = renameNoReplace(tmpPath, finalPath)
					if errors.Is(err, errDestinationExists) && attempt < 5 {
						continue
					}
					if err != nil {
						return fdsecScreenEventError(fdsecRenameError(err))
					}
					break
				}
				if lerr != nil {
					return fdsecScreenEventError(fmt.Errorf("cannot examine the destination in %s: %w", filepath.Dir(finalPath), errors.Unwrap(lerr)))
				}
				// Collision at finalPath.
				if same, _ := sameFilePaths(finalPath, path); same {
					return usagef("the restored file would replace the container it comes from; name another destination with to <path>")
				}
				producedHere := o.produced != nil && o.produced[fdsecPathKey(finalPath)]
				if producedHere && (o.conflict == ConflictReplace || o.conflict == ConflictNewer) {
					return usagef("destination was produced in this run; refusing to overwrite it")
				}
				switch o.conflict {
				case ConflictFail:
					runConflictItem("conflict", finalPath, "", string(ConflictFail), "destination already exists")
					runData("conflictPolicy", string(ConflictFail))
					return fdsecScreenEventError(conflictError("a file with the restored name in "+filepath.Dir(finalPath), ""))

				case ConflictKeep:
					runNumber("restoredBytes", int64(0))
					runNumber("containerBytes", fi.Size())
					runNumber("suite", c.Suite())
					runNumber("formatVersion", c.FormatVersion())
					runNumber("entries", int64(0))
					runNumber("keptFiles", int64(1))
					runConflictItem("kept", finalPath, "", string(ConflictKeep), "destination already exists; preserved existing destination")
					runSetData(map[string]interface{}{
						"isTree":                 false,
						"entries":                0,
						"suite":                  c.Suite(),
						"formatVersion":          c.FormatVersion(),
						"restoredBytes":          int64(0),
						"containerBytes":         fi.Size(),
						"conflictPolicy":         string(ConflictKeep),
						"skipped":                true,
						"containerDisposition":   "kept",
						"sourceContainerRemoved": false,
						"artifactsRemaining":     true,
					})
					hl.SetResult("restored", dir)
					fmt.Printf("%sKept existing destination in %s (--on-conflict keep); container untouched.\n", fdsecEndProgress(), dir)
					return nil

				case ConflictNewer:
					switch newerCompare(srcMtime, dstInfo.ModTime()) {
					case newerSrcOlder:
						runNumber("restoredBytes", int64(0))
						runNumber("containerBytes", fi.Size())
						runNumber("suite", c.Suite())
						runNumber("formatVersion", c.FormatVersion())
						runNumber("entries", int64(0))
						runNumber("skippedOlderFiles", int64(1))
						runConflictItem("skipped", finalPath, "", string(ConflictNewer), "skipped-older")
						runSetData(map[string]interface{}{
							"isTree":                 false,
							"entries":                0,
							"suite":                  c.Suite(),
							"formatVersion":          c.FormatVersion(),
							"restoredBytes":          int64(0),
							"containerBytes":         fi.Size(),
							"conflictPolicy":         string(ConflictNewer),
							"skipped":                true,
							"containerDisposition":   "kept",
							"sourceContainerRemoved": false,
							"artifactsRemaining":     true,
						})
						hl.SetResult("restored", dir)
						fmt.Printf("%sSkipped restore in %s (--on-conflict newer, skipped-older); container untouched.\n", fdsecEndProgress(), dir)
						return nil
					case newerTie:
						runNumber("restoredBytes", int64(0))
						runNumber("containerBytes", fi.Size())
						runNumber("suite", c.Suite())
						runNumber("formatVersion", c.FormatVersion())
						runNumber("entries", int64(0))
						runNumber("skippedTieFiles", int64(1))
						runConflictItem("skipped", finalPath, "", string(ConflictNewer), "skipped-tie")
						runSetData(map[string]interface{}{
							"isTree":                 false,
							"entries":                0,
							"suite":                  c.Suite(),
							"formatVersion":          c.FormatVersion(),
							"restoredBytes":          int64(0),
							"containerBytes":         fi.Size(),
							"conflictPolicy":         string(ConflictNewer),
							"skipped":                true,
							"containerDisposition":   "kept",
							"sourceContainerRemoved": false,
							"artifactsRemaining":     true,
						})
						hl.SetResult("restored", dir)
						fmt.Printf("%sSkipped restore in %s (--on-conflict newer, skipped-tie); container untouched.\n", fdsecEndProgress(), dir)
						return nil
					}
					appliedPolicy = string(ConflictNewer)
					replaceReason = "replaced older destination"
					fallthrough

				case ConflictReplace:
					if appliedPolicy == "" {
						appliedPolicy = string(ConflictReplace)
						replaceReason = "replaced existing destination"
					}
					if err := checkUndoProtectedPath(finalPath); err != nil {
						return err
					}
					if dstInfo.IsDir() || !dstInfo.Mode().IsRegular() || isInspectReparseLink(finalPath, dstInfo) {
						return fdsecScreenEventError(exitClassf(10, "cannot replace non-file destination in %s", filepath.Dir(finalPath)))
					}
					if err := fsx.KeepWhenReplaced(finalPath, tmpPath); err != nil {
						return fdsecScreenEventError(err)
					}
					if !o.permanent {
						volRoot, _ := volumeRootForUndoPath(finalPath)
						ok, reason, perr := checkRecyclePreflight(map[string]int64{volRoot: dstInfo.Size()})
						if perr != nil {
							return perr
						}
						if !ok {
							return undoPreflightRefusal(reason, "pass --permanent to replace without Recycle Bin protection")
						}
						j, jerr := openUndoJournal(undoRunHeader{
							Operation:    "unsecure-replace",
							Summary:      fmt.Sprintf("unsecure -> %s", filepath.Dir(finalPath)),
							Undoable:     true,
							Storage:      "recycle-bin",
							PlannedFiles: 1,
							PlannedBytes: meta.Size,
						})
						if jerr != nil {
							return fmt.Errorf("cannot open undo journal: %w", jerr)
						}
						_ = j.recordEntry(undoJournalLine{
							Seq:        1,
							Op:         undoOpReplace,
							Phase:      undoPhaseIntent,
							Src:        path,
							Dst:        finalPath,
							Size:       dstInfo.Size(),
							Mtime:      formatUndoTime(dstInfo.ModTime()),
							Mode:       uint32(dstInfo.Mode().Perm()),
							FileCount:  1,
							VolumeRoot: volRoot,
						})
						rec, rerr := recycleWithLockRetry(nil, finalPath)
						if rerr != nil {
							_ = j.recordEntry(undoJournalLine{Seq: 1, Op: undoOpReplace, Phase: undoPhaseAborted})
							_ = j.closeFinish("failed", 0, 0, 0)
							return fdsecScreenEventError(rerr)
						}
						_ = j.recordEntry(undoJournalLine{
							Seq:         1,
							Op:          undoOpReplace,
							Phase:       undoPhaseRecycled,
							VolumeRoot:  rec.VolumeRoot,
							RecycleInfo: rec.InfoPath,
							RecycleData: rec.DataPath,
						})
						if cerr := renameNoReplace(tmpPath, finalPath); cerr != nil {
							_ = j.closeFinish("partial", 0, 0, dstInfo.Size())
							return fdsecScreenEventError(fdsecRenameError(cerr))
						}
						fdsecRestoreTimes(finalPath, meta)
						_ = j.recordEntry(undoJournalLine{
							Seq:       1,
							Op:        undoOpReplace,
							Phase:     undoPhaseDone,
							NewSize:   meta.Size,
							NewMtime:  formatUndoTime(srcMtime),
							NewSha256: hashFileHexIfSmall(finalPath, meta.Size),
						})
						_ = j.closeFinish("completed", 1, meta.Size, dstInfo.Size())
						replaceUndoRunID = j.runID
						replaceUndoStorage = "recycle-bin"
					} else {
						clearReadOnlyIfNeeded(finalPath)
						if cerr := renameReplace(tmpPath, finalPath); cerr != nil {
							return fdsecScreenEventError(fdsecRenameError(cerr))
						}
					}
					conflictReplaced = true
					break

				case ConflictRename:
					chosen, rerr := conflictRenamePath(origDest, false, nil)
					if rerr != nil {
						return fdsecScreenEventError(rerr)
					}
					if same, _ := sameFilePaths(chosen, path); same {
						return usagef("the restored file would replace the container it comes from; name another destination with to <path>")
					}
					cerr := renameNoReplace(tmpPath, chosen)
					if errors.Is(cerr, errDestinationExists) && attempt < 5 {
						continue
					}
					if cerr != nil {
						return fdsecScreenEventError(fdsecRenameError(cerr))
					}
					finalPath = chosen
					conflictRenamed = true
					break
				}
				break
			}
		} else {
			// The collision rule, the same-file refusal and a rename that never
			// replaces what it finds: a name that appeared since the question was
			// asked sends the rule round again rather than being overwritten
			// (FDSEC-01).
			for attempt := 0; ; attempt++ {
				var replace bool
				finalPath, replace, err = fdsecResolveCollision(finalPath, o, true)
				if err != nil {
					return fdsecScreenEventError(err)
				}
				if same, _ := sameFilePaths(finalPath, path); same {
					return usagef("the restored file would replace the container it comes from; name another destination with to <path>")
				}
				if replace {
					if err = fsx.KeepWhenReplaced(finalPath, tmpPath); err == nil {
						err = renameReplace(tmpPath, finalPath)
					}
				} else {
					err = renameNoReplace(tmpPath, finalPath)
				}
				if errors.Is(err, errDestinationExists) && attempt < 5 {
					continue
				}
				if err != nil {
					return fdsecScreenEventError(fdsecRenameError(err))
				}
				break
			}
		}
	}
	remove = false
	fdsecRestoreTimes(finalPath, meta)

	fmt.Printf("%sOK %s -> %s (%s, %s)\n", fdsecEndProgress(), path, finalPath, meta.Name, formatBytes(uint64(meta.Size)))
	runNumber("restoredBytes", meta.Size)
	runNumber("containerBytes", fi.Size())
	runNumber("suite", c.Suite())
	runNumber("formatVersion", c.FormatVersion())
	runNumber("entries", 1)
	if conflictRenamed {
		runNumber("renamedFiles", int64(1))
		runConflictItem("renamed", origDest, finalPath, string(ConflictRename), "destination existed; restored to numbered path")
	} else if conflictReplaced {
		runNumber("replacedFiles", int64(1))
		runConflictItem("replaced", finalPath, "", appliedPolicy, replaceReason)
	}
	unsecData := map[string]interface{}{
		"isTree":                 false,
		"entries":                1,
		"suite":                  c.Suite(),
		"formatVersion":          c.FormatVersion(),
		"restoredBytes":          meta.Size,
		"containerBytes":         fi.Size(),
		"containerDisposition":   "kept",
		"sourceContainerRemoved": false,
		"artifactsRemaining":     true,
	}
	if o.haveConflict {
		unsecData["conflictPolicy"] = string(o.conflict)
	}
	if replaceUndoRunID > 0 {
		runNumber("runId", replaceUndoRunID)
		unsecData["runId"] = replaceUndoRunID
		unsecData["undoable"] = true
		unsecData["storage"] = replaceUndoStorage
		runUndo(true, replaceUndoStorage, replaceUndoRunID)
	}
	if sandboxed {
		sb.copyPath = finalPath
		// The sandbox directory, never the copy's name. The true name is
		// sealed metadata and history.json is a permanent file on the user's
		// disk, while this copy is meant to last minutes - the same rule
		// reveal already follows (SP-0008 5).
		runArtifact("sandbox", sb.dir)
		unsecData["sandboxPath"] = sb.dir
		hl.SetResult("restored", sb.dir)
	} else {
		// BEHAVIOUR §6.8: never write the sealed true name into a log.
		// Record the destination folder rather than finalPath in history.json.
		runArtifactWithHistory("restored", finalPath, dir)
		if isReceiptEnabled() {
			runReceiptItem(ProofReceiptItem{
				Action: "unsecured",
				Source: receiptAbsPath(path),
				Status: "ok",
			})
		}
		unsecData["restored"] = finalPath
		hl.SetResult("restored", dir)
	}
	runSetData(unsecData)

	// start hands the restored file straight to its registered handler - the
	// owner's choice (2026-09-22) is to launch it exactly as a double-click
	// would, with no executable/script refusal: this is the file the user
	// just chose to unpack, not reveal's not-quite-trusted sandbox copy, so
	// the same trust decision as an ordinary double-click applies.
	if o.start {
		// Nothing is launched after a stop (FDSEC-02); the copy goes the way
		// every unlaunched sandbox copy goes.
		if runStopRequested() {
			fmt.Printf("Stopped: the copy was not handed to any program.\n")
			runData("launched", false)
			hl.SetResult("launched", false)
			sb.scheduleClose()
			return errFdsecStopped
		}
		if lerr := fdsecLaunchCopy(finalPath); lerr != nil {
			fmt.Printf("Could not hand %s to a registered handler (%v).\n", finalPath, lerr)
			runData("launched", false)
			hl.SetResult("launched", false)
		} else {
			runData("launched", true)
			hl.SetResult("launched", true)
		}
		// One attempt, made when the window that started this closes
		// (SP-0008 4.3). It follows the launch either way: a copy nothing
		// could open is exactly the one with no reason to survive the run.
		sb.scheduleClose()
	}

	// The container is removed only after the restored file verified (the
	// digest check inside Unpack is that verification).
	if o.del {
		return fdsecDeleteContainer(path, src, o, hl, "The restored file was verified against the packed digest.")
	}
	return nil
}

// fdsecDeleteContainer is unsecure's `del`: offered after the restore
// verified, prompted unless -y, a normal unlink.
func fdsecDeleteContainer(path string, src *os.File, o *fdsecOpts, hl *HistoryLogger, verified string) error {
	var containerSize int64
	var containerMod time.Time
	var containerMode uint32
	if fi, serr := src.Stat(); serr == nil {
		containerSize = fi.Size()
		containerMod = fi.ModTime()
		containerMode = uint32(fi.Mode().Perm())
	}
	// Windows refuses to unlink a file this process still holds open.
	src.Close()
	// Nothing is deleted under a Stopped verdict (FDSEC-02).
	if runStopRequested() {
		fmt.Printf("Stopped: container kept: %s\n", path)
		return errFdsecStopped
	}
	if !o.assumeYes {
		if jsonOutputMode {
			return wrapInteractiveRefusal(usagef("deleting the container requires confirmation; pass -y to proceed without a prompt"))
		}
		fmt.Printf("\n%s\n", verified)
		fmt.Printf("Delete the container %s? (y/N): ", path)
		line, rerr := readConsoleLine()
		if rerr != nil {
			// Nobody could answer - not a refusal: the container stays, the
			// restored file stands, and the run is not a success (SP-0126 R1).
			fmt.Printf("Container kept (nobody could answer the question): %s\n", path)
			runData("containerDisposition", "not-asked")
			hl.SetResult("container", "not-asked")
			return usagef("the delete needs a confirmation: nobody could answer the prompt, nothing deleted - pass -y to delete without a prompt")
		}
		if ans := strings.ToLower(strings.TrimSpace(line)); ans != "y" && ans != "yes" {
			fmt.Printf("Container kept: %s\n", path)
			runData("containerDisposition", "kept")
			hl.SetResult("container", "kept")
			return nil
		}
	}
	if runStopRequested() {
		fmt.Printf("Stopped: container kept: %s\n", path)
		return errFdsecStopped
	}
	if !o.permanent {
		absContainer := filepath.Clean(path)
		if a, aerr := fsx.Abs(absContainer); aerr == nil {
			absContainer = a
		}
		volRoot, _ := volumeRootForUndoPath(absContainer)
		j, jerr := openUndoJournal(undoRunHeader{
			Operation:    "unsecure-del",
			Summary:      "unsecure del " + filepath.Base(absContainer),
			Undoable:     true,
			Storage:      "recycle-bin",
			PlannedFiles: 1,
			PlannedBytes: containerSize,
		})
		if jerr != nil {
			return fmt.Errorf("cannot open undo journal: %w", jerr)
		}
		if werr := j.recordEntry(undoJournalLine{
			Seq:        1,
			Op:         undoOpDelete,
			Phase:      undoPhaseIntent,
			Src:        absContainer,
			Size:       containerSize,
			Mtime:      formatUndoTime(containerMod),
			Mode:       containerMode,
			FileCount:  1,
			VolumeRoot: volRoot,
		}); werr != nil {
			_ = j.closeFinish("failed", 0, 0, 0)
			return werr
		}
		rec, rerr := recycleWithLockRetry(nil, absContainer)
		if rerr != nil {
			_ = j.recordEntry(undoJournalLine{Seq: 1, Op: undoOpDelete, Phase: undoPhaseAborted})
			_ = j.closeFinish("failed", 0, 0, 0)
			return rerr
		}
		_ = j.recordEntry(undoJournalLine{
			Seq:         1,
			Op:          undoOpDelete,
			Phase:       undoPhaseDone,
			VolumeRoot:  rec.VolumeRoot,
			RecycleInfo: rec.InfoPath,
			RecycleData: rec.DataPath,
		})
		_ = j.closeFinish("completed", 1, containerSize, containerSize)
		fmt.Printf("run %d: container moved to Recycle Bin (%s), can be undone with: filedo undo %d\n",
			j.runID, absContainer, j.runID)
		runNumber("freedBytes", containerSize)
		runNumber("runId", j.runID)
		runData("runId", j.runID)
		runData("containerDisposition", "removed")
		runData("sourceContainerRemoved", true)
		runData("artifactsRemaining", false)
		runData("undoable", true)
		runData("storage", "recycle-bin")
		runUndo(true, "recycle-bin", j.runID)
		hl.SetResult("container", "removed")
		return nil
	}
	if rerr := removeWithLockRetry(nil, path); rerr != nil {
		return rerr
	}
	fmt.Printf("Container removed permanently (cannot be undone): %s\n", path)
	runNumber("freedBytes", containerSize)
	runData("containerDisposition", "removed")
	runData("sourceContainerRemoved", true)
	runData("artifactsRemaining", false)
	runData("undoable", false)
	runData("storage", "none")
	runUndo(false, "none", 0)
	hl.SetResult("container", "removed")
	return nil
}

// fdsecRestoreDir resolves the destination directory for the restored file
// before unpacking, so temporary files are always created on the target volume.
func fdsecRestoreDir(o *fdsecOpts, containerPath string) (string, error) {
	switch {
	case o.here:
		return os.Getwd()
	case o.haveTo:
		if st, err := os.Stat(o.to); err == nil && st.IsDir() {
			return o.to, nil
		}
		parent := filepath.Dir(o.to)
		if _, perr := os.Stat(parent); perr != nil {
			return "", fmt.Errorf("destination parent %s does not exist; refusing to invent a folder (create it first if you want it)", parent)
		}
		return parent, nil
	default:
		return filepath.Dir(containerPath), nil
	}
}

// fdsecRestorePath resolves where the restored original lands.
func fdsecRestorePath(containerPath, trueName string, o *fdsecOpts) (string, error) {
	name := trueName
	if o.rename {
		name = fdsecRandomName()
	} else if fdsecSealedNameIsUsed(o, false) {
		// A sealed name this destination cannot create - one of the four
		// characters, or longer than 255 UTF-16 units - would fail at the rename
		// with the name in the message (FDSEC-06). It is refused here, unnamed,
		// as the destination failure it is (FDSEC-BEHAVIOUR 1.6 section 18);
		// the sealed name was already valid for the format. The early gate in
		// fdsecUnsecure usually got there first; this is the same check where the
		// name becomes a path, for the folder root and for any caller that did
		// not pass the gate.
		if err := fdsecDestinationNameCheck(name, fdsecUseFile); err != nil {
			return "", err
		}
	}
	switch {
	case o.here:
		wd, err := os.Getwd()
		if err != nil {
			return "", err
		}
		return filepath.Join(wd, name), nil
	case o.haveTo:
		if st, err := os.Stat(o.to); err == nil && st.IsDir() {
			return filepath.Join(o.to, name), nil
		}
		if _, perr := os.Stat(filepath.Dir(o.to)); perr != nil {
			return "", fmt.Errorf("destination parent %s does not exist; refusing to invent a folder (create it first if you want it)", filepath.Dir(o.to))
		}
		return o.to, nil
	default:
		return filepath.Join(filepath.Dir(containerPath), name), nil
	}
}

// fdsecInfo reports the container's layout. It asks for the password like
// every other read: a container carries no marker and its head is masked, so
// there is nothing a password-free look could report - not even whether the
// file is a container at all.
func fdsecInfo(path string, args []string, hl *HistoryLogger) error {
	o, err := parseFdsecArgs(args, "info") // password only: info writes nothing
	if err != nil {
		return err
	}
	if err := fdsecRefuseMask(path, "info"); err != nil {
		return err
	}
	if _, err := os.Stat(path); err != nil {
		return err
	}
	cred, err := resolveFdsecOpenCredential(o, path)
	if err != nil {
		return err
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	hi, err := fdsec.ReadHeaderInfo(f, cred)
	if err != nil {
		return err
	}
	fmt.Printf("FileDO container (suite %d, format version %d)\n", hi.SuiteID, hi.FormatVersion)
	fmt.Printf("  file:            %s (%s)\n", path, formatBytes(uint64(hi.ContainerSize)))
	if hi.IsTree {
		fmt.Printf("  holds:           a folder - %d entries, %s in files\n", hi.TreeEntries, formatBytes(uint64(hi.TreeSize)))
	} else {
		fmt.Printf("  holds:           one file\n")
	}
	if hi.SuiteID == fdsec.SuiteID2 {
		// Suite 2 has no head to report: its frame is a suite constant and its
		// profile is the try-list entry that opened it (FDSEC-FORMAT.md 18).
		fmt.Printf("  frame:           %s, no cluster alignment\n", formatBytes(uint64(hi.ChunkSize)))
		fmt.Printf("  KDF (suite 2 try-list, the profile that opened it): pepper fold, then Argon2id %d MiB, T=%d, P=%d; no fast branch\n", hi.KDFMemoryKiB/1024, hi.KDFTime, hi.KDFLanes)
	} else {
		fmt.Printf("  chunk slot:      %s, cluster alignment %s\n", formatBytes(uint64(hi.ChunkSize)), formatBytes(uint64(hi.ClusterAlignment)))
		fmt.Printf("  KDF (fixed by format version %d): Argon2id %d MiB, T=%d, P=%d; fast branch at %d password bytes\n", hi.FormatVersion, hi.KDFMemoryKiB/1024, hi.KDFTime, hi.KDFLanes, hi.Threshold)
	}
	switch {
	case hi.SuiteID == fdsec.SuiteID2:
		fmt.Printf("  sealed (needs the password): true name, real size, time of encryption - suite 2 does not carry the original's timestamps\n")
	case hi.IsTree:
		fmt.Printf("  sealed (needs the password): the folder's name, every entry's path, size and timestamps\n")
		hl.SetResult("folder", true)
		hl.SetResult("entries", hi.TreeEntries)
	default:
		fmt.Printf("  sealed (needs the password): true name, real size, timestamps\n")
	}
	fmt.Printf("  nothing in the file says it is one: no marker, no version in the clear\n")
	fmt.Printf("  an EMPTY password means obfuscation only, no secrecy\n")
	hl.SetResult("suite", hi.SuiteID)
	runNumber("suite", hi.SuiteID)
	runNumber("formatVersion", hi.FormatVersion)
	runNumber("containerBytes", hi.ContainerSize)
	if hi.IsTree {
		runNumber("treeEntries", hi.TreeEntries)
		runNumber("treeBytes", hi.TreeSize)
	}
	runSetData(map[string]interface{}{
		"suite":          hi.SuiteID,
		"formatVersion":  hi.FormatVersion,
		"containerBytes": hi.ContainerSize,
		"isTree":         hi.IsTree,
		"chunkSize":      hi.ChunkSize,
	})
	return nil
}

// fdsecVerify proves a container end to end: every chunk authenticated and
// the recovered bytes hashed to the packed digest.
func fdsecVerify(path string, args []string, hl *HistoryLogger) error {
	o, err := parseFdsecArgs(args, "verify") // password only: verify writes nothing
	if err != nil {
		return err
	}
	if err := fdsecRefuseMask(path, "verify"); err != nil {
		return err
	}
	fi, err := os.Stat(path)
	if err != nil {
		return err
	}
	containerSize := fi.Size()
	cred, err := resolveFdsecOpenCredential(o, path)
	if err != nil {
		return err
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	started := time.Now()
	c, err := fdsec.Open(f, cred)
	if err != nil {
		return err
	}
	if c.IsTree() {
		// A verify observes a stop at every chunk boundary like pack and
		// unpack, and a stopped one claims nothing (AUD-03-F4).
		tm, entries, err := c.VerifyTree(fdsecStreamStop())
		if fdsecStopped(err) || (err == nil && runStopRequested()) {
			return errFdsecStopped
		}
		if err != nil {
			return err
		}
		files := 0
		for _, e := range entries {
			if !e.IsDir() {
				files++
			}
		}
		folders := len(entries) - files
		chunks := c.VerifiedChunks()
		fmt.Printf("OK %s verified in %s: the manifest and every entry authenticated, every file hashes to its packed digest\n", path, formatDuration(time.Since(started)))
		fmt.Printf("  folder: %s\n  entries: %d (%d files, %d folders)\n  total size: %s\n", tm.Name, tm.Entries, files, folders, formatBytes(uint64(tm.TotalSize)))
		runNumber("suite", c.Suite())
		runNumber("formatVersion", c.FormatVersion())
		runNumber("containerBytes", containerSize)
		runNumber("chunksVerified", chunks)
		runNumber("entries", tm.Entries)
		runNumber("files", files)
		runNumber("folders", folders)
		runNumber("payloadBytes", tm.TotalSize)
		runSetData(map[string]interface{}{
			"verified":       true,
			"suite":          c.Suite(),
			"formatVersion":  c.FormatVersion(),
			"containerBytes": containerSize,
			"chunksVerified": chunks,
			"isTree":         true,
			"entries":        tm.Entries,
			"files":          files,
			"folders":        folders,
			"payloadBytes":   tm.TotalSize,
		})
		hl.SetResult("verified", true)
		hl.SetResult("folder", true)
		hl.SetResult("entries", tm.Entries)
		return nil
	}
	meta, err := c.Unpack(io.Discard, fdsecStreamStop())
	if fdsecStopped(err) || (err == nil && runStopRequested()) {
		return errFdsecStopped
	}
	if err != nil {
		return err
	}
	if c.Suite() == fdsec.SuiteID2 {
		// Suite 2 stores no digest: every frame's tag, the index and the
		// last-frame flag bound into each, are the whole proof (18.6).
		fmt.Printf("OK %s verified in %s: suite 2, every frame authenticated in order through the flagged last one\n", path, formatDuration(time.Since(started)))
	} else {
		fmt.Printf("OK %s verified in %s: every chunk authenticated, the recovered bytes hash to the packed digest\n", path, formatDuration(time.Since(started)))
	}
	fmt.Printf("  true name: %s\n  real size: %s\n", meta.Name, formatBytes(uint64(meta.Size)))
	chunks := c.VerifiedChunks()
	runNumber("suite", c.Suite())
	runNumber("formatVersion", c.FormatVersion())
	runNumber("containerBytes", containerSize)
	runNumber("chunksVerified", chunks)
	runNumber("entries", 1)
	runNumber("payloadBytes", meta.Size)
	runSetData(map[string]interface{}{
		"verified":       true,
		"suite":          c.Suite(),
		"formatVersion":  c.FormatVersion(),
		"containerBytes": containerSize,
		"chunksVerified": chunks,
		"isTree":         false,
		"entries":        1,
		"payloadBytes":   meta.Size,
	})
	hl.SetResult("verified", true)
	return nil
}

// wipeFileInPlace overwrites the file's bytes with one pass of random data,
// syncs, and removes it - the single-file form of the wipe persona (spec
// 5.5), with the honest caveat printed by the caller.
func wipeFileInPlace(path string) error {
	fi, err := os.Stat(path)
	if err != nil {
		return err
	}
	f, err := openForWipe(path)
	if err != nil {
		return err
	}
	// Asked on the handle that is about to be written, so a link made after
	// the caller's own check is caught too: the overwrite reaches every name
	// of the file, not the one that was typed (AUD-03-F1).
	links, err := hardLinkCount(f)
	if err != nil {
		f.Close()
		return err
	}
	if links > 1 {
		f.Close()
		return &hardLinkedError{Path: path, Links: links}
	}
	block := make([]byte, scaledBufferSize(1<<20, 16<<20, 256<<10))
	if _, err := io.ReadFull(rand.Reader, block); err != nil {
		f.Close()
		return err
	}
	var h interface {
		io.Writer
		Sum([]byte) []byte
	}
	if isVerifiedMode() {
		h = sha256.New()
	}
	written := int64(0)
	for written < fi.Size() {
		n := int64(len(block))
		if rem := fi.Size() - written; rem < n {
			n = rem
		}
		if _, err := f.Write(block[:n]); err != nil {
			f.Close()
			return err
		}
		if h != nil {
			_, _ = h.Write(block[:n])
		}
		written += n
	}
	if err := callstat.Sync("flush.file", f); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if h != nil {
		var sum [sha256.Size]byte
		copy(sum[:], h.Sum(nil))
		if err := verifyWrittenFile(context.Background(), path, sum, written); err != nil {
			return err
		}
	}
	return os.Remove(path)
}

func fdsecReadBackVerifyOpt() fdsec.StreamOption {
	if !isVerifiedMode() {
		return fdsec.WithReadBackVerify(nil)
	}
	return fdsec.WithReadBackVerify(func(tmpPath string, sum [sha256.Size]byte, size int64) error {
		return verifyWrittenFile(context.Background(), tmpPath, sum, size)
	})
}

// fdsecRenameError says what failed without repeating the two paths: the
// destination carries the restored file's sealed name.
func fdsecRenameError(err error) error {
	var le *os.LinkError
	if errors.As(err, &le) {
		return fmt.Errorf("could not move the restored file into place: %w", le.Err)
	}
	return fmt.Errorf("could not move the restored file into place: %w", err)
}

// removeFdsecPartials removes the temporary files PackFile may have left at
// an interrupted destination (registered as a Ctrl+C cleanup).
func removeFdsecPartials(dstPath string) {
	matches, _ := fdsecExpandMask(dstPath + ".fdsec-partial-*")
	for _, m := range matches {
		os.Remove(m)
	}
}

// fdsecExpandMask lists the entries of the mask's folder whose names match its
// last component. The folder part is literal, and in the name only * and ? are
// wildcards: filepath.Glob reads [..] in every component as a character class,
// so "a[1]\*.txt" once packed - and with del removed - the files of a1, a
// folder nobody named (AUD-03-F3). A folder that does not exist matches
// nothing, as it did under Glob.
func fdsecExpandMask(mask string) ([]string, error) {
	dir, pattern := filepath.Split(mask)
	listDir := dir
	if listDir == "" {
		listDir = "."
	}
	entries, err := os.ReadDir(listDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if fsx.MatchName(pattern, e.Name()) {
			out = append(out, fsx.Child(dir, e.Name()))
		}
	}
	return out, nil
}

// readConsoleLine reads one answer from stdin. It is a variable so a test can
// answer or make the read fail, the way cleanConfirm and compareConfirm are:
// the disposition prompts below are the one place a closed stdin must be told
// apart from a typed refusal (SP-0126).
var readConsoleLine = func() (string, error) {
	var line string
	if _, err := fmt.Scanln(&line); err != nil && err.Error() != "unexpected newline" {
		return "", err
	}
	return line, nil
}

// fdsecProgressThreshold is the size below which a progress line is noise:
// the operation is over before the first update would be due.
const fdsecProgressThreshold = 16 << 20

// fdsecProgressShown records whether the progress line was engaged, so the
// result line opens with the newline that clears it - and only then.
var fdsecProgressShown bool

// newFdsecTracker wires the shared progress line (progress.go) to a pack or
// unpack stream, reusing the repository's tracker rather than a second format.
func newFdsecTracker(op string, total int64) fdsec.StreamOption {
	if total < fdsecProgressThreshold {
		return fdsec.WithProgress(nil)
	}
	fdsecProgressShown = true
	return fdsec.WithProgress(fdsecProgressFunc(op, total))
}

// fdsecProgressFunc is the callback newFdsecTracker hands to the stream. The
// item count is derived from the bytes done, never from the number of calls: a
// folder container calls back once per chunk of every entry, so a tree of many
// small files makes far more calls than it has chunks (AUD-29-F4).
func fdsecProgressFunc(op string, total int64) func(done, total int64) {
	capacity := int64(fdsec.DefaultChunkSize) - 16
	chunks := (total + capacity - 1) / capacity
	if chunks < 1 {
		chunks = 1
	}
	pt := NewProgressTrackerWithInterval(chunks, total, 500*time.Millisecond)
	return func(done, _ int64) {
		i := (done + capacity - 1) / capacity
		if i > chunks {
			i = chunks
		}
		pt.Update(i, done)
		pt.PrintProgress(op)
	}
}

// fdsecEndProgress closes the progress line if there was one, so a small file
// does not get a stray blank line before its result.
func fdsecEndProgress() string {
	if fdsecProgressShown {
		fdsecProgressShown = false
		return "\n"
	}
	return ""
}
