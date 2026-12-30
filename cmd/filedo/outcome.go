package main

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"syscall"
	"time"

	"filedo/callstat"
	"filedo/fdsec"
	"filedo/fileduplicates"
	"filedo/vdisk"
)

// The run outcome: the one place where what a verb found becomes a verdict, a
// `result` event, a machine/text answer, a history outcome and a process exit code.
//
// CLI-EVENT-STREAM 0.19, FDSEC-BEHAVIOUR 2.0, FDD-BEHAVIOUR 2.0 and APP-COMMANDS 0.6
// converge on one exit-code vocabulary across all verbs:
//   0        passed or done (also reveal clean sandbox removal on stop)
//   1        defect found or operation failed
//   2        could not verify (unclassified failure, timeout, panic)
//   10-15    could not verify for a stated reason (10 usage/declined confirmation,
//            11 target missing/not ready, 12 permission/needs-person, 13 storage,
//            14 hardware I/O / destination-name, 15 network)
//   16       stopped by the caller without a proven defect
//   20-24    container outcomes (20 wrong credential/tamper, 21 damaged,
//            22 unsupported, 23 transport unavailable, 24 busy)
//
// Everything a verb does is a recording - beginRun, runStep, runDefect,
// runFailure, runNumber. Nothing outside finishRun decides a verdict and
// nothing outside setExitCode writes the process code, so the vocabulary has
// exactly one site to read and exactly one site to change.

// Verdict is the closed word list of CLI-EVENT-STREAM rule 10.
type Verdict string

const (
	VerdictPassed    Verdict = "Passed"
	VerdictFailed    Verdict = "Failed"
	VerdictDone      Verdict = "Done"
	VerdictStopped   Verdict = "Stopped"
	VerdictNotProven Verdict = "Not proven"
)

// errDefect marks an error that is a judgement about the target rather than a
// failure to reach one. A fake-capacity test that concluded the device lies is
// a defect and exits 1; a test that could not open the device at all proved
// nothing and exits 2. Without the distinction both are "an error" and the
// caller cannot tell the two apart - which is the whole of rule 11.
var errDefect = errors.New("defect found")

// defectf wraps a message as a defect. It reads like fmt.Errorf on purpose:
// the call sites are the lines that already printed "TEST FAILED".
func defectf(format string, args ...interface{}) error {
	return fmt.Errorf("%w: %s", errDefect, fmt.Sprintf(format, args...))
}

// recordedDefectError is a defect the verb has already recorded with its own
// finding type and details (recordedDefect). It still satisfies
// errors.Is(err, errDefect), so every caller reads it as a defect; runFailure
// alone knows not to record it again.
type recordedDefectError struct{ error }

func (e recordedDefectError) Unwrap() error { return e.error }

// recordedDefect records a finding of the given type and returns the defect
// error the verb hands back up.
func recordedDefect(findingType, message string, details map[string]interface{}) error {
	runDefect(findingType, message, details)
	return recordedDefectError{defectf("%s", message)}
}

// runKind separates a verb that answers a question about its target from one
// that acts on it. It is the difference between `Passed` and `Done`, and
// nothing else depends on it.
type runKind int

const (
	runActs runKind = iota
	runJudges
)

type runOutcome struct {
	mu             sync.Mutex
	begun          bool
	finished       bool
	kind           runKind
	defects        int
	notProven      bool
	failureCode    int
	revealClosed   bool
	stoppedByError bool
	// failures counts every runFailure; a batch compares it before and after
	// a line to know whether that line failed (CLI-12).
	failures int
	// batchLines counts the command lines a `from` batch has run (nested
	// batches included). A run of more than one line aggregates container
	// outcomes per CLI-EVENT-STREAM 0.19 rule 12.
	batchLines int
	// containerNo records that a container line answered "no" - a wrong
	// credential, tampering or damage (20 or 21) - so a batch keeps that
	// answer after a later container line overwrote fdsecExitCode.
	containerNo        bool
	command            string
	host               string
	deviceLeaseWarning *deviceLeaseWarning
	defectReason       string
	failureReason      string
	failureMessage     string
	numbers            map[string]interface{}
	items              []outcomeItem
	moreItems          int
	data               map[string]interface{}
	filesLeft          []string
	reports            []string
	startedAt          time.Time
	artifacts          map[string]string
	historyArtifacts   map[string]string
	undo               *outcomeUndo
	next               *outcomeNext
	detailFile         string
	summary            string
	windowsOwn         []string // left out at a drive root, see leaveOutWindowsOwn
	lockStats          lockRetryStats
	receiptPath        string
	receiptItems       []ProofReceiptItem
	hiddenTargets      []string
	rawArgs            []string
	batchSteps         []batchStepResult
	line               *lineOutcome
}

// batchStepResult is the isolated outcome snapshot of one command line executed
// (or skipped after a stop) inside a `from` batch (FILEDO-0318).
type batchStepResult struct {
	Step       int                    `json:"step"`
	Name       string                 `json:"name,omitempty"`
	Command    string                 `json:"command"`
	Verb       string                 `json:"verb,omitempty"`
	Status     string                 `json:"status"`
	Verdict    string                 `json:"verdict"`
	ExitCode   int                    `json:"exitCode"`
	Reason     string                 `json:"reason,omitempty"`
	Message    string                 `json:"message,omitempty"`
	Gates      []string               `json:"gates,omitempty"`
	ElapsedMs  int64                  `json:"elapsedMs"`
	Numbers    map[string]interface{} `json:"numbers,omitempty"`
	Artifacts  map[string]string      `json:"artifacts,omitempty"`
	Undo       *outcomeUndo           `json:"undo,omitempty"`
	Next       *outcomeNext           `json:"next,omitempty"`
	Items      []outcomeItem          `json:"items,omitempty"`
	MoreItems  int                    `json:"moreItems,omitempty"`
	Data       map[string]interface{} `json:"data,omitempty"`
	FilesLeft  []string               `json:"filesLeft,omitempty"`
	Reports    []string               `json:"reports,omitempty"`
	DetailFile string                 `json:"detailFile,omitempty"`
	Steps      []batchStepResult      `json:"steps,omitempty"`
}

// compactBatchStep returns the compact inline summary of a batch step for
// stdout `--json`, omitting bulky per-step `data`, `items`, `next`, and nested
// `steps` arrays while keeping step identity, status, timing, numbers,
// primary artifacts, and undo metadata (FILEDO-0318).
func compactBatchStep(s batchStepResult) batchStepResult {
	s.Next = nil
	s.Items = nil
	s.MoreItems = 0
	s.Data = nil
	s.Steps = nil
	return s
}

// lineOutcome captures the isolated per-line outcome slice for a batch
// sub-command (executeBatchStep) so sequential steps never clobber one
// another's counts, artifacts, undo descriptors, or data in either `--json`
// stdout or history.json (FILEDO-0316, FILEDO-0318).
type lineOutcome struct {
	parent           *lineOutcome
	command          string
	kind             runKind
	defects          int
	notProven        bool
	failureCode      int
	containerCode    int
	containerNo      bool
	stoppedByError   bool
	revealClosed     bool
	subBatchLines    int
	defectReason     string
	failureReason    string
	failureMessage   string
	numbers          map[string]interface{}
	artifacts        map[string]string
	historyArtifacts map[string]string
	undo             *outcomeUndo
	next             *outcomeNext
	items            []outcomeItem
	moreItems        int
	data             map[string]interface{}
	filesLeft        []string
	reports          []string
	detailFile       string
	summary          string
	lockStats        lockRetryStats
	steps            []batchStepResult
}

// historyOutcomeSnapshot is the single unified payload handed from runOutcome
// to HistoryLogger so --json stdout and history.json share one recorder
// (FILEDO-0316).
type historyOutcomeSnapshot struct {
	command      string
	verdict      Verdict
	exitCode     int
	reason       string
	errorMessage string
	elapsedMs    int64
	hasElapsed   bool
	numbers      map[string]interface{}
	artifacts    map[string]string
	undo         *outcomeUndo
	detailFile   string
	summary      string
}

var currentRun = &runOutcome{numbers: make(map[string]interface{})}

// noteBatchLine counts one line of a `from` batch; executeBatchStep is
// its only caller.
func noteBatchLine() {
	currentRun.mu.Lock()
	currentRun.batchLines++
	for ln := currentRun.line; ln != nil; ln = ln.parent {
		ln.subBatchLines++
	}
	currentRun.mu.Unlock()
}

// runContainerClass records the answer a container line's exit class carries
// (fdsecSetExit and reportVdError are its callers).
func runContainerClass(code int) {
	if code == 0 {
		return
	}
	failed := verdictForFdsecExit(code) == VerdictFailed
	currentRun.mu.Lock()
	if failed {
		currentRun.containerNo = true
	}
	for ln := currentRun.line; ln != nil; ln = ln.parent {
		if ln == currentRun.line {
			ln.containerCode = code
		}
		if failed {
			ln.containerNo = true
		}
	}
	currentRun.mu.Unlock()
}

// recordContainerStop marks that a container verb ended with a stop error.
func recordContainerStop() {
	currentRun.mu.Lock()
	currentRun.stoppedByError = true
	for ln := currentRun.line; ln != nil; ln = ln.parent {
		ln.stoppedByError = true
	}
	currentRun.mu.Unlock()
}

// containerSingleRun reports whether the run is a single container command
// (typed, or the sole line of a batch) carrying a 20-24 container exit class.
// The caller holds ro.mu.
func (ro *runOutcome) containerSingleRun() bool {
	return fdsecExitCode != 0 && ro.batchLines <= 1
}

// beginRun opens the run: the first call emits `run`, every later one emits a
// `step`. The second shape is the batch path - `filedo from list.lst` runs many
// commands inside one process, and one process is one stream whose `run` comes
// first and whose `result` comes last (rule 9).
func beginRun(kind runKind, command, target string, args []string) {
	rememberCredentialValues(args)
	currentRun.mu.Lock()
	defer currentRun.mu.Unlock()

	if currentRun.begun {
		if kind == runJudges {
			currentRun.kind = runJudges
		}
		if currentRun.line != nil {
			if currentRun.line.command == "" && strings.TrimSpace(command) != "" {
				currentRun.line.command = command
			}
			if kind == runJudges {
				currentRun.line.kind = runJudges
			}
		}
		EmitStepEvent(command, redactCredentialTarget(target))
		return
	}
	currentRun.begun = true
	currentRun.kind = kind
	currentRun.command = command
	currentRun.startedAt = time.Now()
	if len(currentRun.rawArgs) == 0 && len(args) > 0 {
		cp := make([]string, len(args))
		copy(cp, args)
		currentRun.rawArgs = cp
	}
	EmitRunEvent(version, command, target, args)
	startRunCard(command, target, args)
}

// runStep names a phase of the work - what a window shows above the bar.
func runStep(name, description string) {
	EmitStepEvent(name, description)
}

// runDefect records a judgement against the target: the run ran and the answer
// is no. It is what turns a verdict into `Failed` and an exit code into 1.
func runDefect(findingType, message string, details map[string]interface{}) {
	ensureRunForFinding()
	currentRun.mu.Lock()
	currentRun.defects++
	safeMsg := redactCredentialText(message)
	if currentRun.defectReason == "" && findingType != "" && findingType != "defect" {
		currentRun.defectReason = findingType
	}
	if currentRun.failureMessage == "" && safeMsg != "" {
		currentRun.failureMessage = safeMsg
	}
	for ln := currentRun.line; ln != nil; ln = ln.parent {
		ln.defects++
		if ln.defectReason == "" && findingType != "" && findingType != "defect" {
			ln.defectReason = findingType
		}
		if ln.failureMessage == "" && safeMsg != "" {
			ln.failureMessage = safeMsg
		}
	}
	currentRun.mu.Unlock()
	EmitFindingEvent(findingType, message, details)
}

// runFailure records an error. A defect-marked error is a judgement and goes to
// runDefect; anything else means the run could not judge, which is `Not proven`
// and an informative exit class, falling back to 2.
func runFailure(err error) {
	if err == nil {
		return
	}
	// A defect whose finding the verb already recorded, with its own type
	// and details, is not recorded a second time.
	var rd recordedDefectError
	if errors.As(err, &rd) {
		return
	}
	if errors.Is(err, errDefect) {
		runDefect("defect", redactCredentialText(err.Error()), nil)
		return
	}
	ensureRunForFinding()
	// A refusal the user can act on says why in a closed token (CLI-EVENT-STREAM
	// rule 17), so a window with no console can show a sentence of its own.
	var details map[string]interface{}
	var dest *fdsecDestinationNameError
	if errors.As(err, &dest) {
		details = map[string]interface{}{"reason": fdsecReasonDestinationName}
	} else {
		details = failureDetails(err)
	}
	reasonTok := jsonRefusalReason(err)
	if reasonTok == "" && details != nil {
		if r, ok := details["reason"].(string); ok {
			reasonTok = r
		}
	}
	safeMsg := eventSafeErrorMessage(err)
	allowOpt := jsonRefusalAllowOption(err)
	var lcErr *lockConflictError
	hasLockErr := errors.As(err, &lcErr)

	currentRun.mu.Lock()
	currentRun.notProven = true
	code := failureExitCode(err)
	mergeFailure(&currentRun.failureCode, &currentRun.failureReason, &currentRun.failureMessage, code, reasonTok, safeMsg)
	var lockNext outcomeNext
	if hasLockErr {
		lockNext.Retryable = true
		if activeLockRetryBudget() <= 0 {
			lockNext.AllowOption = "--retry-locked <duration>"
		}
		if len(lcErr.Holders) > 0 {
			lockNext.Hint = fmt.Sprintf("Close %s and retry, or pass --retry-locked <duration> for transient locks.", formatWaitHolders(lcErr.Holders))
		}
	}
	if currentRun.line == nil {
		if allowOpt != "" {
			mergeNext(&currentRun.next, outcomeNext{AllowOption: allowOpt})
		}
		if !lockNext.isEmpty() {
			mergeNext(&currentRun.next, lockNext)
		}
	} else {
		for ln := currentRun.line; ln != nil; ln = ln.parent {
			ln.notProven = true
			mergeFailure(&ln.failureCode, &ln.failureReason, &ln.failureMessage, code, reasonTok, safeMsg)
		}
		if allowOpt != "" {
			mergeNext(&currentRun.line.next, outcomeNext{AllowOption: allowOpt})
		}
		if !lockNext.isEmpty() {
			mergeNext(&currentRun.line.next, lockNext)
		}
	}
	currentRun.failures++
	currentRun.mu.Unlock()
	EmitFindingEvent("error", safeMsg, details)
}

// mergeFailure adds one more failure to a run. The first one with an exit class
// of its own counts, and code, reason and message are always of the same one
// (FILEDO-1384).
func mergeFailure(code *int, reason, message *string, newCode int, newReason, newMessage string) {
	if *code == 0 || (*code == 2 && newCode != 2) {
		if *code != 0 || *reason == "" {
			*reason = newReason
		}
		if newMessage != "" && (*code != 0 || *message == "") {
			*message = newMessage
		}
		*code = newCode
		return
	}
	if *reason == "" && newCode == *code {
		*reason = newReason
	}
	if *message == "" {
		*message = newMessage
	}
}

// failureExitCode classifies typed errors, never the wording of a message.
// An unknown error stays at the conservative fallback.
func failureExitCode(err error) int {
	var marked *exitClassError
	if errors.As(err, &marked) {
		return marked.code
	}
	var jr *jsonRefusalError
	if errors.As(err, &jr) && jr.code != 0 {
		return jr.code
	}
	if errors.Is(err, errFdsecUsage) || errors.Is(err, vdisk.ErrUsage) ||
		errors.Is(err, fdsec.ErrTreeContainer) || errors.Is(err, fdsec.ErrFileContainer) ||
		fileduplicates.IsUsageError(err) {
		return 10
	}
	if errors.Is(err, fdsec.ErrCredentialOrTamper) || errors.Is(err, vdisk.ErrCredential) {
		return fdsecExitCredentialOrTamper
	}
	if errors.Is(err, fdsec.ErrDamaged) || errors.Is(err, vdisk.ErrDamaged) {
		return fdsecExitDamaged
	}
	if errors.Is(err, fdsec.ErrUnsupported) || errors.Is(err, vdisk.ErrUnsupported) {
		return fdsecExitUnsupported
	}
	if errors.Is(err, errVdTransport) {
		return vdExitTransport
	}
	if errors.Is(err, vdisk.ErrBusy) {
		return vdisk.ExitBusy
	}
	var dest *fdsecDestinationNameError
	if errors.As(err, &dest) {
		return 14
	}
	if errors.Is(err, errVdPartNotConnected) {
		return 11
	}
	if errors.Is(err, errVdPartAmbiguous) || errors.Is(err, errVdPartChanged) {
		return 14
	}
	if rd := reasonDetails(err); rd != nil && rd["reason"] == reasonContainerInsufficientSpace {
		return 13
	}
	var n syscall.Errno
	if errors.As(err, &n) {
		switch n {
		case errBadNetPath, errNetworkBusy, errDevNotExist, errUnexpNetErr, errNetnameDeleted, errNetworkAccessDenied, errBadNetName, errNetworkUnreachable, errHostUnreachable, errConnectionAborted:
			return 15
		case errInvalidHandle:
			if isInvalidHandleOnNetwork(err) {
				return 15
			}
		case errAccessDenied, errWriteProtect:
			return 12
		case errDiskFull, errHandleDiskFull, errNotEnoughQuota:
			return 13
		case errDeviceNotConnected, errCRC, errSeek, errSectorNotFound, errWriteFault, errReadFault, errGenFailure, errDeviceHardwareError, errIODevice, errDiskOperationFailed:
			return 14
		case errInvalidName, errBadPathname:
			return 10
		case errFileNotFound, errPathNotFound, errInvalidDrive, errNotReady, errNoMediaInDrive, errCantAccessFile:
			return 11
		}
	}
	if errors.Is(err, os.ErrNotExist) {
		return 11
	}
	if errors.Is(err, os.ErrPermission) {
		return 12
	}
	return 2
}

// preRunError marks an error met while looking for the target, before the verb
// began its work. The target could not be reached, so a device-level errno such
// as "not connected" or "not ready" is the target being absent, class 11, where
// the same errno in the middle of an I/O is class 14 (hardware). Access (12),
// storage (13) and network (15) classes are kept, and so is a class an error
// already carries.
func preRunError(err error) error {
	if err == nil {
		return nil
	}
	code := failureExitCode(err)
	if code == 14 || code == 2 {
		code = 11
	}
	return &exitClassError{code: code, err: err}
}

// causeKeeper remembers the error behind the first problem of a sweep that has a
// specific exit class, or the first error at all when none has (SP-0195). A
// sweep ends in one summary sentence, and its class must come from the types the
// errors had, never from the sentence.
type causeKeeper struct {
	mu    sync.Mutex
	cause error
}

func (k *causeKeeper) keep(err error) {
	if err == nil {
		return
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.cause == nil || (failureExitCode(k.cause) == 2 && failureExitCode(err) != 2) {
		k.cause = err
	}
}

func (k *causeKeeper) get() error {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.cause
}

// classify returns summary carrying the exit class of the kept cause, when that
// has one. The cause itself stays out of the message: it names a path.
func (k *causeKeeper) classify(summary error) error {
	if cause := k.get(); cause != nil {
		if code := failureExitCode(cause); code != 2 {
			if jsonRefusalReason(cause) == reasonConflict {
				return &jsonRefusalError{code: code, reason: reasonConflict, err: summary}
			}
			return &exitClassError{code: code, err: summary}
		}
	}
	return summary
}

type exitClassError struct {
	code int
	err  error
}

func (e *exitClassError) Error() string { return e.err.Error() }
func (e *exitClassError) Unwrap() error { return e.err }
func exitClassf(code int, format string, args ...interface{}) error {
	return &exitClassError{code: code, err: fmt.Errorf(format, args...)}
}

// runProblemCount is how many defects and failures the run has recorded so
// far - what a batch compares across one line.
func runProblemCount() int {
	currentRun.mu.Lock()
	defer currentRun.mu.Unlock()
	return currentRun.defects + currentRun.failures
}

// ensureRunForFinding closes the old gap where a dispatch error could emit a
// lone finding (or only print to the console).  Rule 9 requires run first and
// rule 10 requires result last even when there was no useful work to do.
func ensureRunForFinding() {
	currentRun.mu.Lock()
	begun := currentRun.begun
	currentRun.mu.Unlock()
	if !begun {
		beginRun(runActs, "unknown", "", nil)
	}
}

// eventSafeErrorMessage is deliberately narrower than console/history error
// reporting.  A container's sealed filename is useful on the terminal, but
// CLI-EVENT-STREAM rule 13 says it may never enter the durable event log.
func eventSafeErrorMessage(err error) string {
	var screened *fdsecEventSafeError
	if errors.As(err, &screened) {
		return redactCredentialText(screened.eventMessage)
	}
	return redactCredentialText(formatCLIError(err))
}

// runNumber adds one measurement to `result.numbers`, whose keys belong to the
// verb that filled it (the contract's section 5). Inside a batch step it writes
// strictly to the active lineOutcome so sequential steps never clobber one
// another or pollute top-level batch totals (FILEDO-0318).
func runNumber(key string, value interface{}) {
	currentRun.mu.Lock()
	defer currentRun.mu.Unlock()
	if currentRun.line != nil {
		if currentRun.line.numbers == nil {
			currentRun.line.numbers = make(map[string]interface{})
		}
		currentRun.line.numbers[key] = value
		return
	}
	if currentRun.numbers == nil {
		currentRun.numbers = make(map[string]interface{})
	}
	currentRun.numbers[key] = value
}

// lockRetryStats accumulates lock-retry and holder diagnostic counts for a run
// or batch line (FILEDO-0320).
type lockRetryStats struct {
	retries      int
	waitedMs     int64
	clearedCount int
	failedCount  int
	holders      []waitHolder
	// Files read from a shadow copy (CLI-EVENT-STREAM item AA).
	shadowCount int
	shadowFiles []shadowReadFile
	// Why a locked file was not read from a shadow copy.
	shadowNote string
	// Replacing renames that Windows held (FILEDO-1372).
	replaceWaitCount int
	replaceWaitedMs  int64
	replaceWaits     []replaceWaitFile
}

type shadowReadFile struct {
	Path    string `json:"path"`
	TakenAt string `json:"takenAt"`
}

type shadowReadSummary struct {
	Count int              `json:"count"`
	Files []shadowReadFile `json:"files"`
}

const maxShadowReadFiles = 100

func (s *lockRetryStats) addCleared(retries int, waitedMs int64) {
	if retries > 0 {
		s.retries += retries
	}
	if waitedMs > 0 {
		s.waitedMs += waitedMs
	}
	s.clearedCount++
}

func (s *lockRetryStats) addConflict(holders []waitHolder, retries int, waitedMs int64) {
	if retries > 0 {
		s.retries += retries
	}
	if waitedMs > 0 {
		s.waitedMs += waitedMs
	}
	s.failedCount++
	if len(holders) > 0 {
		seen := make(map[uint32]bool, len(s.holders))
		for _, h := range s.holders {
			seen[h.PID] = true
		}
		for _, h := range holders {
			if h.PID == 0 || seen[h.PID] {
				continue
			}
			seen[h.PID] = true
			s.holders = append(s.holders, h)
		}
	}
}

func (s *lockRetryStats) applyToOutcome(numbers *map[string]interface{}, data *map[string]interface{}, budgetMs int64) {
	if s.shadowCount > 0 {
		if *data == nil {
			*data = make(map[string]interface{})
		}
		(*data)["shadowRead"] = shadowReadSummary{Count: s.shadowCount, Files: append([]shadowReadFile(nil), s.shadowFiles...)}
	}
	if s.shadowNote != "" {
		if *data == nil {
			*data = make(map[string]interface{})
		}
		(*data)["note"] = s.shadowNote
	}
	if s.replaceWaitCount > 0 {
		if *data == nil {
			*data = make(map[string]interface{})
		}
		(*data)["replaceWait"] = replaceWaitSummary{Count: s.replaceWaitCount, WaitedMs: s.replaceWaitedMs,
			Files: append([]replaceWaitFile(nil), s.replaceWaits...)}
	}
	if s.retries == 0 && s.clearedCount == 0 && s.failedCount == 0 {
		return
	}
	if *numbers == nil {
		*numbers = make(map[string]interface{})
	}
	(*numbers)["lockRetries"] = s.retries
	if s.waitedMs > 0 {
		(*numbers)["lockWaitedMs"] = s.waitedMs
	}
	if s.clearedCount > 0 {
		(*numbers)["locksCleared"] = s.clearedCount
	}
	if *data == nil {
		*data = make(map[string]interface{})
	}
	summary := lockRetrySummary{
		BudgetMs:     budgetMs,
		Retries:      s.retries,
		WaitedMs:     s.waitedMs,
		Cleared:      s.clearedCount > 0 && s.failedCount == 0,
		ClearedCount: s.clearedCount,
		FailedCount:  s.failedCount,
	}
	if len(s.holders) > 0 {
		cp := make([]waitHolder, len(s.holders))
		copy(cp, s.holders)
		summary.Holders = cp
	}
	(*data)["lockRetry"] = summary
}

func mergeLockedOutcomeItem(items *[]outcomeItem, moreItems *int, item outcomeItem) {
	if item.Path != "" {
		for i := range *items {
			if strings.EqualFold((*items)[i].Path, item.Path) {
				if (*items)[i].Kind == "locked" && item.Kind != "locked" {
					(*items)[i].Kind = item.Kind
					if item.NewPath != "" {
						(*items)[i].NewPath = item.NewPath
					}
					if item.Policy != "" {
						(*items)[i].Policy = item.Policy
					}
					if item.Reason != "" {
						(*items)[i].Reason = item.Reason
					}
					if item.ReasonCode != "" {
						(*items)[i].ReasonCode = item.ReasonCode
					}
					if len(item.Holders) > 0 {
						(*items)[i].Holders = item.Holders
					}
					if item.Retries > (*items)[i].Retries {
						(*items)[i].Retries = item.Retries
					}
					return
				}
				if item.Kind == "locked" {
					if (*items)[i].ReasonCode == "" && item.ReasonCode != "" {
						(*items)[i].ReasonCode = item.ReasonCode
					}
					if len(item.Holders) > 0 {
						(*items)[i].Holders = item.Holders
					}
					if item.Retries > (*items)[i].Retries {
						(*items)[i].Retries = item.Retries
					}
					return
				}
			}
		}
	}
	if len(*items) < maxOutcomeItems {
		*items = append(*items, item)
	} else {
		*moreItems++
	}
}

// runRecordShadowRead records a file copied from a shadow copy.
func runRecordShadowRead(path string, takenAt time.Time) {
	currentRun.mu.Lock()
	defer currentRun.mu.Unlock()
	s := &currentRun.lockStats
	if currentRun.line != nil {
		s = &currentRun.line.lockStats
	}
	s.shadowCount++
	if len(s.shadowFiles) < maxShadowReadFiles {
		s.shadowFiles = append(s.shadowFiles, shadowReadFile{
			Path:    redactCredentialText(shadowPath(path)),
			TakenAt: takenAt.Format(time.RFC3339),
		})
	}
}

const shadowUnavailableNote = "Locked files were not read: administrator rights needed, only FileDO's service (filedoserv) reads them and it is not available"

// runNoteShadowUnavailable says once per run, or batch line, why a locked file
// stays unread.
func runNoteShadowUnavailable() {
	currentRun.mu.Lock()
	s := &currentRun.lockStats
	if currentRun.line != nil {
		s = &currentRun.line.lockStats
	}
	said := s.shadowNote != ""
	s.shadowNote = shadowUnavailableNote
	currentRun.mu.Unlock()
	if !said {
		fmt.Println(shadowUnavailableNote)
		EmitNoteEvent(shadowUnavailableNote)
	}
}

// runForgetLockConflict takes back the conflict of a file that was copied
// after all, from a shadow copy.
func runForgetLockConflict(path string) {
	currentRun.mu.Lock()
	defer currentRun.mu.Unlock()
	s, items := &currentRun.lockStats, &currentRun.items
	if currentRun.line != nil {
		s, items = &currentRun.line.lockStats, &currentRun.line.items
	}
	want := redactCredentialText(path)
	for i, item := range *items {
		if item.Kind == "locked" && strings.EqualFold(item.Path, want) {
			*items = append((*items)[:i], (*items)[i+1:]...)
			s.failedCount--
			if s.failedCount <= 0 {
				s.failedCount, s.holders = 0, nil
			}
			return
		}
	}
}

// runRecordLockRetryCleared records that a transient file lock cleared within
// the caller's `--retry-locked` budget (FILEDO-0320).
func runRecordLockRetryCleared(path string, retries int, waitedMs int64) {
	currentRun.mu.Lock()
	defer currentRun.mu.Unlock()
	if currentRun.line != nil {
		currentRun.line.lockStats.addCleared(retries, waitedMs)
		return
	}
	currentRun.lockStats.addCleared(retries, waitedMs)
}

// runRecordLockConflict records an unresolved file-lock failure with Restart
// Manager holder diagnostics and retry counts (FILEDO-0320).
func runRecordLockConflict(path string, holders []waitHolder, retries int, waitedMs int64) {
	var holdersCopy []waitHolder
	if len(holders) > 0 {
		holdersCopy = make([]waitHolder, len(holders))
		copy(holdersCopy, holders)
	}
	reason := reasonFileInUse
	if len(holdersCopy) > 0 {
		reason = fmt.Sprintf("locked by %s", formatWaitHolders(holdersCopy))
	}
	item := outcomeItem{
		Kind:    "locked",
		Path:    redactCredentialText(path),
		Reason:  redactCredentialText(reason),
		Holders: holdersCopy,
		Retries: retries,
	}
	currentRun.mu.Lock()
	defer currentRun.mu.Unlock()
	if currentRun.line != nil {
		currentRun.line.lockStats.addConflict(holdersCopy, retries, waitedMs)
		mergeLockedOutcomeItem(&currentRun.line.items, &currentRun.line.moreItems, item)
		return
	}
	currentRun.lockStats.addConflict(holdersCopy, retries, waitedMs)
	mergeLockedOutcomeItem(&currentRun.items, &currentRun.moreItems, item)
}

// runItem records one skipped, failed, kept, damaged, or differing item for the
// machine-readable answer line (FILEDO-0297). Up to maxOutcomeItems are kept in
// full; additional items increment moreItems. Inside a batch step it records on
// the active lineOutcome so step items stay isolated from batch-level items.
func runItem(kind, path, reason string) {
	runItemWithReasonCode(kind, path, reason, "")
}

// runItemWithReasonCode records one item together with an optional closed
// machine reasonCode token beside its human-readable reason text.
func runItemWithReasonCode(kind, path, reason, reasonCode string) {
	item := outcomeItem{
		Kind:       kind,
		Path:       redactCredentialText(path),
		Reason:     redactCredentialText(reason),
		ReasonCode: reasonCode,
	}
	currentRun.mu.Lock()
	defer currentRun.mu.Unlock()
	if currentRun.line != nil {
		mergeLockedOutcomeItem(&currentRun.line.items, &currentRun.line.moreItems, item)
		return
	}
	mergeLockedOutcomeItem(&currentRun.items, &currentRun.moreItems, item)
}

// runConflictItem records one conflict-resolved item (kept, skipped, replaced,
// renamed, or conflict) along with the policy applied and, for rename, the
// actual new destination path (FILEDO-0323).
func runConflictItem(kind, path, newPath, policy, reason string) {
	item := outcomeItem{
		Kind:    kind,
		Path:    redactCredentialText(path),
		NewPath: redactCredentialText(newPath),
		Policy:  policy,
		Reason:  redactCredentialText(reason),
	}
	currentRun.mu.Lock()
	defer currentRun.mu.Unlock()
	if currentRun.line != nil {
		mergeLockedOutcomeItem(&currentRun.line.items, &currentRun.line.moreItems, item)
		return
	}
	mergeLockedOutcomeItem(&currentRun.items, &currentRun.moreItems, item)
}

// runData attaches one structured field to the machine-readable answer's `data`
// object (for operations such as info, hist, or vd status). Inside a batch step
// it writes strictly to the active lineOutcome.
func runData(key string, value interface{}) {
	currentRun.mu.Lock()
	defer currentRun.mu.Unlock()
	if currentRun.line != nil {
		if currentRun.line.data == nil {
			currentRun.line.data = make(map[string]interface{})
		}
		currentRun.line.data[key] = value
		return
	}
	if currentRun.data == nil {
		currentRun.data = make(map[string]interface{})
	}
	currentRun.data[key] = value
}

// runSetData merges structured fields into the machine-readable answer's `data`.
// Inside a batch step it writes strictly to the active lineOutcome.
func runSetData(m map[string]interface{}) {
	if len(m) == 0 {
		return
	}
	currentRun.mu.Lock()
	defer currentRun.mu.Unlock()
	if currentRun.line != nil {
		if currentRun.line.data == nil {
			currentRun.line.data = make(map[string]interface{}, len(m))
		}
		for k, v := range m {
			currentRun.line.data[k] = v
		}
		return
	}
	if currentRun.data == nil {
		currentRun.data = make(map[string]interface{}, len(m))
	}
	for k, v := range m {
		currentRun.data[k] = v
	}
}

// runFilesLeft names files the run deliberately did not remove - the test files
// kept as the evidence for an estimated-real-capacity report, above all.
func runFilesLeft(paths ...string) {
	currentRun.mu.Lock()
	defer currentRun.mu.Unlock()
	currentRun.filesLeft = append(currentRun.filesLeft, paths...)
	if currentRun.line != nil {
		currentRun.line.filesLeft = append(currentRun.line.filesLeft, paths...)
	}
}

// runReportFile names a report the run wrote.
func runReportFile(path string) {
	currentRun.mu.Lock()
	defer currentRun.mu.Unlock()
	currentRun.reports = append(currentRun.reports, path)
	if currentRun.line != nil {
		currentRun.line.reports = append(currentRun.line.reports, path)
	}
}

// runArtifact records the exact disk path of a primary output created or
// restored by the run for both --json stdout and history.json.
func runArtifact(role, path string) {
	runArtifactWithHistory(role, path, path)
}

// runArtifactWithHistory records livePath for --json stdout and historyPath
// for durable history.json (an empty historyPath omits the role from history).
// Security-sensitive fdsec verbs use this so sealed true names and
// secure-rename blob names never enter history.json (CLI-21, FDSEC-BEHAVIOUR 6.8).
// Inside a batch step artifacts stay scoped to the active lineOutcome.
func runArtifactWithHistory(role, livePath, historyPath string) {
	role = strings.TrimSpace(role)
	livePath = strings.TrimSpace(livePath)
	historyPath = strings.TrimSpace(historyPath)
	if role == "" || (livePath == "" && historyPath == "") {
		return
	}
	currentRun.mu.Lock()
	defer currentRun.mu.Unlock()
	if currentRun.line != nil {
		if livePath != "" {
			if currentRun.line.artifacts == nil {
				currentRun.line.artifacts = make(map[string]string)
			}
			currentRun.line.artifacts[role] = redactCredentialText(livePath)
		}
		if historyPath != "" {
			if currentRun.line.historyArtifacts == nil {
				currentRun.line.historyArtifacts = make(map[string]string)
			}
			currentRun.line.historyArtifacts[role] = redactCredentialText(historyPath)
		}
		return
	}
	if livePath != "" {
		if currentRun.artifacts == nil {
			currentRun.artifacts = make(map[string]string)
		}
		currentRun.artifacts[role] = redactCredentialText(livePath)
	}
	if historyPath != "" {
		safeHist := redactCredentialText(historyPath)
		if currentRun.historyArtifacts == nil {
			currentRun.historyArtifacts = make(map[string]string)
		}
		currentRun.historyArtifacts[role] = safeHist
	}
}

// runDetailFile records a caller-named detail-file path so both --json stdout
// and history.json carry it without duplicating full item lists (FILEDO-0316).
func runDetailFile(path string) {
	path = strings.TrimSpace(path)
	if path == "" {
		return
	}
	safe := redactCredentialText(path)
	currentRun.mu.Lock()
	if currentRun.line != nil {
		currentRun.line.detailFile = safe
	} else {
		currentRun.detailFile = safe
	}
	currentRun.mu.Unlock()
}

// runSummary records a concise one-line summary of the operation's outcome
// for the persistent history log (FILEDO-0316).
func runSummary(summary string) {
	summary = strings.TrimSpace(summary)
	if summary == "" {
		return
	}
	safe := redactCredentialText(summary)
	currentRun.mu.Lock()
	if currentRun.line != nil {
		currentRun.line.summary = safe
	} else {
		currentRun.summary = safe
	}
	currentRun.mu.Unlock()
}

// runBatchSteps attaches nested batch step records to the active lineOutcome
// so an outer batch's detail file preserves nested batch steps (FILEDO-0318),
// and records top-level batch steps for proof receipts (FILEDO-0326).
func runBatchSteps(steps []batchStepResult) {
	if len(steps) == 0 {
		return
	}
	currentRun.mu.Lock()
	cp := make([]batchStepResult, len(steps))
	copy(cp, steps)
	if currentRun.line != nil {
		currentRun.line.steps = cp
	} else {
		currentRun.batchSteps = cp
	}
	currentRun.mu.Unlock()
}

// setRunReceiptPath binds the validated caller-named receipt path to the
// current run so finishRun writes it even after dispatchLine returns.
func setRunReceiptPath(path string) {
	currentRun.mu.Lock()
	currentRun.receiptPath = strings.TrimSpace(path)
	currentRun.mu.Unlock()
}

// setRunHost records the remote computer name for top-level JSON attribution.
func setRunHost(name string) {
	currentRun.mu.Lock()
	currentRun.host = strings.TrimSpace(name)
	currentRun.mu.Unlock()
}

// setRunDeviceLeaseWarning records an additive device lease warning for top-level JSON output.
func setRunDeviceLeaseWarning(w *deviceLeaseWarning) {
	currentRun.mu.Lock()
	if w == nil {
		currentRun.deviceLeaseWarning = nil
	} else {
		cp := *w
		currentRun.deviceLeaseWarning = &cp
	}
	currentRun.mu.Unlock()
}

// setRunRawArgs records the outer command's unstripped arguments for proof
// receipt attestation (redacted at receipt-write time).
func setRunRawArgs(args []string) {
	currentRun.mu.Lock()
	if len(args) == 0 {
		currentRun.rawArgs = nil
	} else {
		cp := make([]string, len(args))
		copy(cp, args)
		currentRun.rawArgs = cp
	}
	currentRun.mu.Unlock()
}

// runHideTargetPath records a target path hidden by `secure rename` so the
// proof receipt replaces it with its parent directory just like history.json.
func runHideTargetPath(path string) {
	path = strings.TrimSpace(path)
	if path == "" {
		return
	}
	currentRun.mu.Lock()
	currentRun.hiddenTargets = append(currentRun.hiddenTargets, path)
	currentRun.mu.Unlock()
}

// runReceiptItem appends one per-item attestation entry to the active run's
// proof receipt list (FILEDO-0326).
func runReceiptItem(item ProofReceiptItem) {
	item.Path = redactCredentialText(item.Path)
	item.Source = redactCredentialText(item.Source)
	item.Reason = redactCredentialText(item.Reason)
	currentRun.mu.Lock()
	currentRun.receiptItems = append(currentRun.receiptItems, cloneReceiptItem(item))
	currentRun.mu.Unlock()
}

// clearRunReceiptItems drops recorded receipt items when an atomic rollback
// cleanly reverts all mutations so zero partial outputs are claimed.
func clearRunReceiptItems() {
	currentRun.mu.Lock()
	currentRun.receiptItems = nil
	currentRun.mu.Unlock()
}

// beginBatchLine starts an isolated per-line outcome slice for a batch
// sub-command in executeBatchStep (FILEDO-0318).
func beginBatchLine() {
	currentRun.mu.Lock()
	currentRun.line = &lineOutcome{
		parent:  currentRun.line,
		numbers: make(map[string]interface{}),
	}
	currentRun.mu.Unlock()
}

// beginHistoryLine is a compatibility alias for beginBatchLine (FILEDO-0316).
func beginHistoryLine() {
	beginBatchLine()
}

// finishHistoryLine pops the active per-line outcome slice and returns its
// history snapshot (FILEDO-0316).
func finishHistoryLine() historyOutcomeSnapshot {
	currentRun.mu.Lock()
	ln := currentRun.line
	if ln != nil {
		currentRun.line = ln.parent
	}
	currentRun.mu.Unlock()
	if ln == nil {
		return historyOutcomeSnapshot{}
	}
	return historyOutcomeSnapshot{
		numbers:    ln.numbers,
		artifacts:  ln.historyArtifacts,
		undo:       ln.undo,
		detailFile: ln.detailFile,
		summary:    ln.summary,
	}
}

// finishBatchLine pops the active per-line outcome slice and turns its
// isolated recordings into both a structured batchStepResult (for `--json`
// stdout and `--detail-file`) and a privacy-safe historyOutcomeSnapshot (for
// history.json) (FILEDO-0318).
func finishBatchLine(stepNum int, commandLine, fallbackVerb string, elapsedMs int64, err error) (batchStepResult, historyOutcomeSnapshot) {
	currentRun.mu.Lock()
	ln := currentRun.line
	if ln != nil {
		currentRun.line = ln.parent
	}
	revealClosed := currentRun.revealClosed
	currentRun.mu.Unlock()

	if ln == nil {
		ln = &lineOutcome{}
	}
	if elapsedMs < 0 {
		elapsedMs = 0
	}
	verb := strings.TrimSpace(ln.command)
	if verb == "" {
		verb = strings.TrimSpace(fallbackVerb)
	}

	var (
		v             Verdict
		finalCode     int
		defectReason  string
		failureReason string
		failureMsg    string
	)
	switch {
	case ln.defects > 0 || ln.containerNo || (err != nil && errors.Is(err, errDefect)):
		v = VerdictFailed
		finalCode = 1
		if ln.defects == 0 && ln.subBatchLines <= 1 {
			if ln.containerCode == fdsecExitCredentialOrTamper || ln.containerCode == fdsecExitDamaged {
				finalCode = ln.containerCode
			} else if err != nil {
				if c := failureExitCode(err); c == fdsecExitCredentialOrTamper || c == fdsecExitDamaged {
					finalCode = c
				}
			}
		}
		defectReason = ln.defectReason
		failureReason = ln.failureReason
		failureMsg = ln.failureMessage
		if failureMsg == "" && err != nil {
			failureMsg = eventSafeErrorMessage(err)
		}
	case ln.stoppedByError || (err != nil && (fdsecStopped(err) || errors.Is(err, vdisk.ErrStopped))) || runStopRequested():
		v = VerdictStopped
		if ln.revealClosed || (revealClosed && (verb == "reveal" || verb == "fdsec extract")) {
			finalCode = 0
		} else {
			finalCode = 16
		}
		failureReason = "stopped"
		failureMsg = ln.failureMessage
		if failureMsg == "" && err != nil {
			failureMsg = eventSafeErrorMessage(err)
		}
	case ln.notProven || err != nil:
		v = VerdictNotProven
		switch {
		case ln.subBatchLines <= 1 && ln.containerCode != 0:
			finalCode = ln.containerCode
		case ln.failureCode != 0:
			finalCode = ln.failureCode
		case err != nil:
			finalCode = failureExitCode(err)
		default:
			finalCode = 2
		}
		if ln.subBatchLines > 1 && finalCode >= 20 {
			finalCode = 2
		}
		failureReason = ln.failureReason
		if failureReason == "" && err != nil {
			failureReason = jsonRefusalReason(err)
		}
		failureMsg = ln.failureMessage
		if failureMsg == "" && err != nil {
			failureMsg = eventSafeErrorMessage(err)
		}
	default:
		if ln.kind == runJudges {
			v = VerdictPassed
		} else {
			v = VerdictDone
		}
		finalCode = 0
	}

	ln.lockStats.applyToOutcome(&ln.numbers, &ln.data, activeLockRetryBudget().Milliseconds())
	status, reason := machineStatusAndReason(v, finalCode, defectReason, failureReason, len(ln.items) > 0 || ln.moreItems > 0)
	trimmedMsg := strings.TrimSpace(failureMsg)

	step := batchStepResult{
		Step:       stepNum,
		Command:    commandLine,
		Verb:       verb,
		Status:     status,
		Verdict:    string(v),
		ExitCode:   finalCode,
		Reason:     reason,
		Message:    trimmedMsg,
		ElapsedMs:  elapsedMs,
		Next:       deriveDefaultNext(v, finalCode, reason, trimmedMsg, ln.next),
		Items:      ln.items,
		MoreItems:  ln.moreItems,
		FilesLeft:  ln.filesLeft,
		Reports:    ln.reports,
		DetailFile: redactCredentialText(ln.detailFile),
		Steps:      ln.steps,
	}
	if len(ln.numbers) > 0 {
		if safe, ok := jsonSafe(ln.numbers).(map[string]interface{}); ok && len(safe) > 0 {
			step.Numbers = safe
		}
	}
	if len(ln.artifacts) > 0 {
		arts := make(map[string]string, len(ln.artifacts))
		for k, val := range ln.artifacts {
			if k != "" && val != "" {
				arts[k] = redactCredentialText(val)
			}
		}
		if len(arts) > 0 {
			step.Artifacts = arts
		}
	}
	if ln.undo != nil {
		u := *ln.undo
		step.Undo = &u
	}
	if len(ln.data) > 0 {
		if safe, ok := jsonSafe(ln.data).(map[string]interface{}); ok && len(safe) > 0 {
			step.Data = safe
		}
	}

	histSnap := historyOutcomeSnapshot{
		command:      verb,
		verdict:      v,
		exitCode:     finalCode,
		reason:       reason,
		errorMessage: trimmedMsg,
		elapsedMs:    elapsedMs,
		hasElapsed:   true,
		numbers:      ln.numbers,
		artifacts:    ln.historyArtifacts,
		undo:         ln.undo,
		detailFile:   ln.detailFile,
		summary:      ln.summary,
	}
	return step, histSnap
}

// runUndo records the uniform undo descriptor for a mutating operation
// (FILEDO-0313). Read-only operations, dry runs, zero-change runs, and early
// refusals never call runUndo so the `undo` field stays absent. Inside a batch
// step it records strictly on the active lineOutcome.
func runUndo(available bool, storage string, runID int64) {
	storage = strings.TrimSpace(storage)
	if storage == "" {
		if available {
			storage = "recycle-bin"
		} else {
			storage = "none"
		}
	}
	u := &outcomeUndo{
		Available: available,
		Storage:   storage,
	}
	if available && runID > 0 {
		u.RunID = runID
		u.Command = fmt.Sprintf("filedo undo %d", runID)
	}
	currentRun.mu.Lock()
	if currentRun.line != nil {
		cp := *u
		currentRun.line.undo = &cp
	} else {
		currentRun.undo = u
	}
	currentRun.mu.Unlock()
}

// clearRunUndo removes any previously recorded undo descriptor when an atomic
// rollback reverts all changes cleanly so zero partial changes remain.
func clearRunUndo() {
	currentRun.mu.Lock()
	if currentRun.line != nil {
		currentRun.line.undo = nil
	} else {
		currentRun.undo = nil
	}
	currentRun.mu.Unlock()
}

// mergeNext merges non-empty fields from n into *dst.
func mergeNext(dst **outcomeNext, n outcomeNext) {
	if n.isEmpty() {
		return
	}
	if *dst == nil {
		*dst = &outcomeNext{}
	}
	target := *dst
	if n.Retryable {
		target.Retryable = true
	}
	if n.Resumable {
		target.Resumable = true
	}
	if target.AllowOption == "" && n.AllowOption != "" {
		target.AllowOption = strings.TrimSpace(n.AllowOption)
	}
	if target.SuggestedCommand == "" && n.SuggestedCommand != "" {
		target.SuggestedCommand = redactCredentialText(strings.TrimSpace(n.SuggestedCommand))
	}
	if target.SuggestedMode == "" && n.SuggestedMode != "" {
		target.SuggestedMode = strings.TrimSpace(n.SuggestedMode)
	}
	if target.Hint == "" && n.Hint != "" {
		target.Hint = redactCredentialText(strings.TrimSpace(n.Hint))
	}
}

// mergeNextLocked merges non-empty fields from n into ro.next. Caller holds ro.mu.
func (ro *runOutcome) mergeNextLocked(n outcomeNext) {
	mergeNext(&ro.next, n)
}

// runNext attaches structured next-step guidance for the caller (FILEDO-0313).
// Inside a batch step it writes strictly to the active lineOutcome.
func runNext(n outcomeNext) {
	if n.isEmpty() {
		return
	}
	currentRun.mu.Lock()
	if currentRun.line != nil {
		mergeNext(&currentRun.line.next, n)
	} else {
		mergeNext(&currentRun.next, n)
	}
	currentRun.mu.Unlock()
}

// snapshotExtrasLocked copies timing, artifacts, undo and next metadata under ro.mu.
func (ro *runOutcome) snapshotExtrasLocked(now time.Time) machineAnswerExtras {
	var extras machineAnswerExtras
	if !ro.startedAt.IsZero() {
		ms := now.Sub(ro.startedAt).Milliseconds()
		if ms < 0 {
			ms = 0
		}
		extras.elapsedMs = ms
		extras.startedAt = ro.startedAt.UTC().Format(time.RFC3339Nano)
		extras.finishedAt = now.UTC().Format(time.RFC3339Nano)
	}
	if len(ro.artifacts) > 0 {
		extras.artifacts = make(map[string]string, len(ro.artifacts))
		for k, v := range ro.artifacts {
			extras.artifacts[k] = v
		}
	}
	if ro.undo != nil {
		u := *ro.undo
		extras.undo = &u
	}
	if ro.next != nil && !ro.next.isEmpty() {
		n := *ro.next
		extras.next = &n
	}
	extras.detailFile = ro.detailFile
	extras.host = ro.host
	if ro.deviceLeaseWarning != nil {
		cp := *ro.deviceLeaseWarning
		extras.deviceLeaseWarning = &cp
	}
	return extras
}

// snapshotHistoryLocked copies the durable-log-safe outcome fields under ro.mu
// so HistoryLogger receives the exact same numbers, timing, artifacts, undo
// descriptor, detail-file path and summary as the machine answer (FILEDO-0316).
func (ro *runOutcome) snapshotHistoryLocked(now time.Time) historyOutcomeSnapshot {
	var snap historyOutcomeSnapshot
	if !ro.startedAt.IsZero() {
		ms := now.Sub(ro.startedAt).Milliseconds()
		if ms < 0 {
			ms = 0
		}
		snap.elapsedMs = ms
		snap.hasElapsed = true
	}
	if len(ro.numbers) > 0 {
		snap.numbers = make(map[string]interface{}, len(ro.numbers))
		for k, v := range ro.numbers {
			snap.numbers[k] = v
		}
	}
	if len(ro.historyArtifacts) > 0 {
		snap.artifacts = make(map[string]string, len(ro.historyArtifacts))
		for k, v := range ro.historyArtifacts {
			snap.artifacts[k] = v
		}
	}
	if ro.undo != nil {
		u := *ro.undo
		snap.undo = &u
	}
	snap.detailFile = ro.detailFile
	snap.summary = ro.summary
	return snap
}

// verdict is the decision, and it is made here and nowhere else.
func (ro *runOutcome) verdict() Verdict {
	// A proven defect outranks every other ending. It outranks "could not
	// verify": a batch that found a fake on one line and could not reach a
	// share on the next still found the fake, and losing that answer is the
	// failure mode rule 11 exists to prevent (CLI-06). And it outranks a stop:
	// a check that found damaged files and was then stopped still found them
	// (CLI-EVENT-STREAM 0.11 rule 15, AUD-66-F1).
	// A container "no" (20 wrong credential/tamper, 21 damaged) is a Failed
	// answer like a defect, whether in a single run or a batch.
	if ro.hasAnswerNo() {
		return VerdictFailed
	}
	// A stop with nothing proven is not a failure and it is not a result
	// either: the run ended before it could judge, so it says so (rule 15).
	if ro.stoppedByError || (globalInterruptHandler != nil && globalInterruptHandler.IsInterrupted()) {
		return VerdictStopped
	}
	if ro.containerSingleRun() {
		return verdictForFdsecExit(fdsecExitCode)
	}
	switch {
	case ro.notProven:
		return VerdictNotProven
	case ro.kind == runJudges:
		return VerdictPassed
	default:
		return VerdictDone
	}
}

// hasAnswerNo reports whether the run has already proved a "no" about its
// target - a recorded defect, or a container "no" (20/21). That answer survives
// any later ending, a stop and a forced exit included. The caller holds ro.mu.
func (ro *runOutcome) hasAnswerNo() bool {
	return ro.defects > 0 || ro.containerNo
}

// verdictForFdsecExit reads a container verb's exit class as a verdict. Wrong
// credential, tampering and damage (20, 21) are answers about the container -
// the verb ran and the answer is no (Failed). Usage, I/O, unsupported,
// transport unavailable and busy (10-15, 22-24) are Not proven.
func verdictForFdsecExit(code int) Verdict {
	switch code {
	case fdsecExitCredentialOrTamper, fdsecExitDamaged:
		return VerdictFailed
	default:
		return VerdictNotProven
	}
}

// exitCodeFor maps verdicts into CLI-EVENT-STREAM rule 11. Specific
// unverified classes are selected from recorded errors by finishRun.
func exitCodeFor(v Verdict) int {
	switch v {
	case VerdictFailed:
		return 1
	case VerdictNotProven:
		return 2
	case VerdictStopped:
		return 16
	default: // Passed, Done
		return 0
	}
}

// globalExitCode is what main() hands to os.Exit. setExitCode is its only
// writer and finishRun is setExitCode's only caller.
var globalExitCode int

// setExitCode sets the unified exit code computed by finishRun/finishForcedRun.
func setExitCode(code int) {
	globalExitCode = code
}

// typedCommand is the name a person reads: the word they typed where the run keeps another one. JSON,
// history and events keep the run's own name.
func typedCommand(command string, args []string) string {
	switch command {
	case "auto-copy", "batch", "unknown":
	case "backup-verify", "fill-verify":
		return strings.Replace(command, "-", " ", 1)
	case "undo-list":
		return "undo"
	default:
		return command
	}
	for _, a := range args {
		if strings.HasPrefix(a, "-") || isNoHistToken(a) {
			continue
		}
		if word := strings.ToLower(a); catalogWord(word) {
			return word
		}
		break
	}
	return command
}

// typedSpelling gives the alias or the longer name the person typed (`ls`, `archive list`) for the
// command that ran. The word is looked for first and after a target, never further on.
func typedSpelling(command string, args []string) string {
	for len(args) > 0 && (strings.HasPrefix(args[0], "-") || isNoHistToken(args[0])) {
		args = args[1:]
	}
	const longestName = 3 // words
	for start := range min(2, len(args)) {
		for end := min(start+longestName, len(args)); end > start; end-- {
			typed := strings.ToLower(strings.Join(args[start:end], " "))
			name, ok := catalogSpellings[typed]
			if !ok {
				continue
			}
			if name == command || strings.HasPrefix(name, command+" ") || strings.HasPrefix(name, command+"-") {
				return typed
			}
			if start == 0 {
				return command
			}
		}
	}
	return command
}

func emitTextOutcome(command string, v Verdict, exitCode int, reason, failureMessage string, undo *outcomeUndo) {
	if machineOutputMode || jsonOutputMode || quietMode {
		return
	}
	if strings.TrimSpace(command) == "" {
		command = "unknown"
	}
	command = typedCommand(command, os.Args[1:])
	if exitCode != 0 {
		hint := plainTextErrorHint(command, exitCode, reason, failureMessage)
		if swallowed := swallowedQuoteHint(os.Args[1:]); swallowed != "" && (reason == reasonBadArgument || reason == reasonUnknownVerb || reason == "target-missing" || reason == reasonArchiveMissing) {
			hint = swallowed
		}
		if hint != "" {
			fmt.Printf("Hint: %s\n", hint)
		}
	}
	if exitCode == 0 {
		reason = ""
	}
	for _, p := range currentRun.windowsOwn {
		fmt.Printf("Left out: %s (kept by Windows for itself)\n", p)
	}
	fmt.Printf("Result: %s | %s%s%s\n", typedSpelling(command, os.Args[1:]), v, stepEndText(exitCode, reason), resultTail(time.Since(start_time), undo))
}

// finishRun closes the run: one `result` event, one exit code, once. main()
// defers it so that every path through the program ends here - including the
// ones that print an error and return, which is how a failed verb used to exit
// 0. A run that never began emits nothing at all: a verb this contract has not
// reached yet stays honestly silent, and the supervisor reports *Not proven*
// rather than being told something that was never measured (rule 10).
func finishRun() {
	currentRun.mu.Lock()
	if !currentRun.begun || currentRun.finished {
		currentRun.mu.Unlock()
		return
	}
	currentRun.finished = true
	v := currentRun.verdict()
	command := currentRun.command
	singleContainer := currentRun.containerSingleRun()
	batchLines := currentRun.batchLines
	defects := currentRun.defects
	failureCode := currentRun.failureCode
	defectReason := currentRun.defectReason
	failureReason := currentRun.failureReason
	failureMessage := currentRun.failureMessage
	revealClosed := currentRun.revealClosed
	currentRun.lockStats.applyToOutcome(&currentRun.numbers, &currentRun.data, activeLockRetryBudget().Milliseconds())
	numbers := currentRun.numbers
	items := currentRun.items
	moreItems := currentRun.moreItems
	data := currentRun.data
	filesLeft := currentRun.filesLeft
	reports := currentRun.reports
	now := time.Now()
	startedAt := currentRun.startedAt
	if startedAt.IsZero() {
		startedAt = now
	}
	extras := currentRun.snapshotExtrasLocked(now)
	histSnap := currentRun.snapshotHistoryLocked(now)
	receiptPath := currentRun.receiptPath
	var receiptItems []ProofReceiptItem
	if len(currentRun.receiptItems) > 0 {
		receiptItems = make([]ProofReceiptItem, len(currentRun.receiptItems))
		for i, it := range currentRun.receiptItems {
			receiptItems[i] = cloneReceiptItem(it)
		}
	}
	var receiptHidden []string
	if len(currentRun.hiddenTargets) > 0 {
		receiptHidden = make([]string, len(currentRun.hiddenTargets))
		copy(receiptHidden, currentRun.hiddenTargets)
	}
	var receiptRawArgs []string
	if len(currentRun.rawArgs) > 0 {
		receiptRawArgs = make([]string, len(currentRun.rawArgs))
		copy(receiptRawArgs, currentRun.rawArgs)
	}
	var receiptBatchSteps []batchStepResult
	if len(currentRun.batchSteps) > 0 {
		receiptBatchSteps = make([]batchStepResult, len(currentRun.batchSteps))
		copy(receiptBatchSteps, currentRun.batchSteps)
	}
	var receiptHistArts map[string]string
	if len(currentRun.historyArtifacts) > 0 {
		receiptHistArts = make(map[string]string, len(currentRun.historyArtifacts))
		for k, val := range currentRun.historyArtifacts {
			receiptHistArts[k] = val
		}
	}
	currentRun.mu.Unlock()

	setActiveReceipt(ReceiptOptions{})

	finalCode := exitCodeFor(v)
	switch v {
	case VerdictFailed:
		if singleContainer && defects == 0 && (fdsecExitCode == fdsecExitCredentialOrTamper || fdsecExitCode == fdsecExitDamaged) {
			finalCode = fdsecExitCode
		}
	case VerdictNotProven:
		if singleContainer && fdsecExitCode != 0 {
			finalCode = fdsecExitCode
		} else if failureCode != 0 {
			if batchLines > 1 && failureCode >= 20 {
				finalCode = 2
			} else {
				finalCode = failureCode
			}
		}
	case VerdictStopped:
		if revealClosed {
			finalCode = 0
		} else {
			finalCode = 16
		}
	}

	receiptWrittenPath := ""
	if receiptPath != "" {
		payload := buildReceiptPayload(
			command, receiptRawArgs, receiptHidden,
			startedAt, now, extras.elapsedMs,
			v, finalCode, defectReason, failureReason, failureMessage,
			numbers, receiptHistArts, extras.undo, receiptItems, receiptBatchSteps,
		)
		writtenPath, werr := writeProofReceipt(receiptPath, payload)
		if werr != nil {
			receiptErrMsg := redactCredentialText(fmt.Sprintf("could not write proof receipt: %s", formatCLIError(werr)))
			fmt.Fprintf(os.Stderr, "Error: %s\n", receiptErrMsg)
			if finalCode == 0 {
				v = VerdictNotProven
				finalCode = failureExitCode(werr)
				if finalCode == 0 {
					finalCode = 2
				}
			}
			if failureMessage == "" {
				failureMessage = receiptErrMsg
			} else {
				failureMessage = failureMessage + "; " + receiptErrMsg
			}
			if failureReason == "" {
				failureReason = jsonRefusalReason(werr)
			}
		} else if writtenPath != "" {
			if extras.artifacts == nil {
				extras.artifacts = make(map[string]string)
			}
			extras.artifacts["receipt"] = writtenPath
			if histSnap.artifacts == nil {
				histSnap.artifacts = make(map[string]string)
			}
			histSnap.artifacts["receipt"] = writtenPath
			if data == nil {
				data = make(map[string]interface{})
			}
			data["receiptPath"] = writtenPath
			receiptWrittenPath = writtenPath
		}
	}

	EmitResultEvent(string(v), numbers, filesLeft, reports)
	setExitCode(finalCode)

	_, reason := machineStatusAndReason(v, finalCode, defectReason, failureReason, len(items) > 0 || moreItems > 0)
	if finalCode != 0 && reason != "" {
		callstat.SetReason(reason)
	}
	finishRunCard(string(v), finalCode, reason)
	if activeHistoryLogger != nil {
		histSnap.command = command
		histSnap.verdict = v
		histSnap.exitCode = finalCode
		histSnap.reason = reason
		histSnap.errorMessage = failureMessage
		activeHistoryLogger.ApplyOutcomeSnapshot(histSnap)
	}
	emitMachineAnswerFull(command, v, finalCode, defectReason, failureReason, failureMessage, numbers, items, moreItems, data, filesLeft, reports, extras)
	if receiptWrittenPath != "" && !machineOutputMode && !jsonOutputMode {
		fmt.Printf("Receipt: %s\n", receiptWrittenPath)
	}
	emitTextOutcome(command, v, finalCode, reason, failureMessage, extras.undo)
}

// finishForcedRun is the second-Ctrl+C path.  os.Exit skips normal defers, so
// it cannot rely on finishRun to speak the channel vocabulary.  The outcome is
// not proven: the operation was abandoned before its own finishing code ran -
// unless the run had already proved a defect, which a forced exit does not
// erase any more than a graceful stop does: Failed, exit 1 (CLI-EVENT-STREAM
// 0.11 rule 15, AUD-66-F1).
func finishForcedRun() int {
	ensureRunForFinding()

	currentRun.mu.Lock()
	if currentRun.finished {
		currentRun.mu.Unlock()
		return 2
	}
	currentRun.finished = true
	v, code := VerdictNotProven, 2
	if currentRun.hasAnswerNo() {
		v, code = VerdictFailed, 1
	}
	command := currentRun.command
	defectReason := currentRun.defectReason
	failureReason := currentRun.failureReason
	failureMessage := currentRun.failureMessage
	currentRun.lockStats.applyToOutcome(&currentRun.numbers, &currentRun.data, activeLockRetryBudget().Milliseconds())
	numbers := currentRun.numbers
	items := currentRun.items
	moreItems := currentRun.moreItems
	data := currentRun.data
	filesLeft := currentRun.filesLeft
	reports := currentRun.reports
	now := time.Now()
	extras := currentRun.snapshotExtrasLocked(now)
	histSnap := currentRun.snapshotHistoryLocked(now)
	currentRun.mu.Unlock()

	setActiveReceipt(ReceiptOptions{})

	EmitResultEvent(string(v), numbers, filesLeft, reports)
	_, reason := machineStatusAndReason(v, code, defectReason, failureReason, len(items) > 0 || moreItems > 0)
	if code != 0 && reason != "" {
		callstat.SetReason(reason)
	}
	finishRunCard(string(v), code, reason)
	if activeHistoryLogger != nil {
		histSnap.command = command
		histSnap.verdict = v
		histSnap.exitCode = code
		histSnap.reason = reason
		histSnap.errorMessage = failureMessage
		activeHistoryLogger.ApplyOutcomeSnapshot(histSnap)
	}
	emitMachineAnswerFull(command, v, code, defectReason, failureReason, failureMessage, numbers, items, moreItems, data, filesLeft, reports, extras)
	emitTextOutcome(command, v, code, reason, failureMessage, extras.undo)
	setExitCode(code)
	return code
}

// runStopRequested reports whether the stop channel or a Ctrl+C has asked this
// run to end. Long loops already poll the interrupt handler; this is the same
// question asked in the words of the contract.
func runStopRequested() bool {
	return globalInterruptHandler != nil && globalInterruptHandler.IsInterrupted()
}

// usageFailure ends a run that never started work. The words were wrong, so
// nothing was measured and nothing is claimed: *Not proven*, exit 10. It opens
// the run first, because a stream with no `result` on the end of it is a run
// that said nothing at all (rule 10), and "you typed it wrong" is something.
func usageFailure(command string, args []string, format string, a ...interface{}) {
	beginRun(runActs, command, "", args)
	err := exitClassf(10, format, a...)
	runFailure(err)
	fmt.Fprintf(os.Stderr, "Error: %s\n", formatCLIError(err))
	printedUsageError = err.Error()
}

// usageRefusal is usageFailure with the reason token the answer carries.
func usageRefusal(command string, args []string, reason, format string, a ...interface{}) {
	beginRun(runActs, command, "", args)
	err := &jsonRefusalError{code: 10, reason: reason, err: fmt.Errorf(format, a...)}
	runFailure(err)
	fmt.Fprintf(os.Stderr, "Error: %s\n", formatCLIError(err))
	printedUsageError = err.Error()
}

// printedUsageError is the last usage error on the screen. A verb that reports
// one and returns it as well must not have it printed a second time.
var printedUsageError string

// reportRunError prints an error, records it in the history entry and lets it
// decide the verdict - the three things that used to be done by three separate
// lines of which the last one was missing.
func reportRunError(err error, historyLogger *HistoryLogger) {
	if err == nil {
		return
	}
	if printedUsageError == "" || err.Error() != printedUsageError {
		fmt.Fprintf(os.Stderr, "Error: %s\n", formatCLIError(err))
	}
	printedUsageError = ""
	historyLogger.SetError(err)
	runFailure(err)
}
