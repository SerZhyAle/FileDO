package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"
)

// Machine-readable one-line JSON answer for every FileDO console operation
// (FILEDO-0297). Activated by the same --json switch the window commands accept.
//
// When jsonOutputMode is true:
//   - main() saves the real stdout to jsonAnswerOut and redirects os.Stdout and
//     os.Stderr to os.DevNull so nothing beside the one answer line appears.
//   - Banner, finish line and --pause are suppressed.
//   - finishRun / finishForcedRun write exactly one UTF-8 JSON line to
//     jsonAnswerOut, carrying status, verdict, exitCode, reason, message,
//     numbers, bounded items + moreItems, and any structured data.
//   - Interactive prompts are refused instead of reading stdin, naming the
//     option that allows proceeding (or reason "needs-person" where no option
//     may bypass a destructive guardrail).
//   - --events (CLI-EVENT-STREAM) and all process exit codes stay unchanged.

const (
	// maxOutcomeItems bounds the inline skipped/failed item list; excess items
	// are counted in moreItems.
	maxOutcomeItems = 20

	// Machine-answer refusal reasons kept separate from CLI-EVENT-STREAM rule 17
	// tokens so the --events channel vocabulary is never altered.
	reasonNeedsConfirmation  = "needs-confirmation"
	reasonNeedsPerson        = "needs-person"
	reasonUnsupportedJSON    = "unsupported-json"
	reasonBadArgument        = "bad-argument"
	reasonUnknownVerb        = "unknown-verb"
	reasonCannotUndo         = "cannot-undo"
	reasonProtectedTarget    = "protected-target"
	reasonCountMismatch      = "count-mismatch"
	reasonBinaryFile         = "binary-file"
	reasonShrinkRefused      = "shrink-refused"
	reasonEmptyResultRefused = "empty-result-refused"
	reasonEmptySourceRefused = "empty-source-refused"
	reasonEncodingRefused    = "encoding-refused"
	reasonLineEndingsRefused = "line-endings-refused"
	reasonFileTooLarge       = "file-too-large"
	reasonTimeout            = "timeout"
	reasonConflict           = "conflict"
	reasonSkippedLinks       = "skipped-links"
	reasonSourceChanged      = "source-changed"
	reasonGateNotMet         = "gate-not-met"
	reasonMissingBinding     = "missing-binding"
	reasonNameMismatch       = "name-mismatch"
	reasonStartTimeMismatch  = "start-time-mismatch"
	reasonProcessExited      = "process-exited"
	reasonNotConfigured      = "not-configured"
	reasonUnreadable         = "unreadable"
)

var (
	// jsonOutputMode is true when the caller passed --json (or --json=true).
	jsonOutputMode bool

	// jsonAnswerOut is where emitMachineAnswer writes the single JSON line.
	// main() pins it to the real os.Stdout before silencing stdout/stderr; tests
	// swap it to a bytes.Buffer.
	jsonAnswerOut io.Writer = os.Stdout

	// jsonAnswerErr holds the real os.Stderr pinned before main() silences
	// stdout/stderr in --json mode, so `filedo run --echo --json` can still
	// stream live child output to stderr while stdout keeps only JSON.
	jsonAnswerErr io.Writer = os.Stderr
)

// outcomeItem is one skipped, failed, kept, damaged, or differing entry
// reported in the machine-readable answer line.
type outcomeItem struct {
	Kind       string       `json:"kind"`
	Path       string       `json:"path,omitempty"`
	NewPath    string       `json:"newPath,omitempty"`
	Policy     string       `json:"policy,omitempty"`
	Reason     string       `json:"reason,omitempty"`
	ReasonCode string       `json:"reasonCode,omitempty"`
	Holders    []waitHolder `json:"holders,omitempty"`
	Retries    int          `json:"retries,omitempty"`
}

// outcomeUndo describes whether and how a mutating operation can be undone.
// Omitted on read-only operations, dry runs, zero-change runs, and early
// refusals; explicitly sets available=false on permanent mutations (FILEDO-0313).
type outcomeUndo struct {
	Available bool   `json:"available"`
	Storage   string `json:"storage"`
	RunID     int64  `json:"runId,omitempty"`
	Command   string `json:"command,omitempty"`
}

// outcomeNext carries structured follow-up guidance when an operation stops
// short, refuses for lack of confirmation, leaves files behind, or encounters
// a retryable error (FILEDO-0313).
type outcomeNext struct {
	Retryable        bool   `json:"retryable,omitempty"`
	Resumable        bool   `json:"resumable,omitempty"`
	AllowOption      string `json:"allowOption,omitempty"`
	SuggestedCommand string `json:"suggestedCommand,omitempty"`
	SuggestedMode    string `json:"suggestedMode,omitempty"`
	Hint             string `json:"hint,omitempty"`
}

func (n *outcomeNext) isEmpty() bool {
	if n == nil {
		return true
	}
	return !n.Retryable && !n.Resumable && n.AllowOption == "" &&
		n.SuggestedCommand == "" && n.SuggestedMode == "" && n.Hint == ""
}

// machineAnswerExtras carries additive timing, artifacts, undo and next-step
// metadata collected during the run for emitMachineAnswerFull.
type machineAnswerExtras struct {
	elapsedMs          int64
	startedAt          string
	finishedAt         string
	artifacts          map[string]string
	undo               *outcomeUndo
	next               *outcomeNext
	detailFile         string
	host               string
	deviceLeaseWarning *deviceLeaseWarning
}

// machineAnswer is the single JSON line emitted on stdout when --json is set.
type machineAnswer struct {
	SchemaVersion      int                    `json:"schemaVersion"`
	Command            string                 `json:"command,omitempty"`
	Host               string                 `json:"host,omitempty"`
	Status             string                 `json:"status"`
	Verdict            string                 `json:"verdict"`
	ExitCode           int                    `json:"exitCode"`
	Reason             string                 `json:"reason,omitempty"`
	Message            string                 `json:"message,omitempty"`
	ElapsedMs          int64                  `json:"elapsedMs"`
	StartedAt          string                 `json:"startedAt,omitempty"`
	FinishedAt         string                 `json:"finishedAt,omitempty"`
	Numbers            map[string]interface{} `json:"numbers,omitempty"`
	Artifacts          map[string]string      `json:"artifacts,omitempty"`
	Undo               *outcomeUndo           `json:"undo,omitempty"`
	Next               *outcomeNext           `json:"next,omitempty"`
	Items              []outcomeItem          `json:"items,omitempty"`
	MoreItems          int                    `json:"moreItems,omitempty"`
	Data               map[string]interface{} `json:"data,omitempty"`
	FilesLeft          []string               `json:"filesLeft,omitempty"`
	Reports            []string               `json:"reports,omitempty"`
	DetailFile         string                 `json:"detailFile,omitempty"`
	DeviceLeaseWarning *deviceLeaseWarning    `json:"deviceLeaseWarning,omitempty"`
}

// jsonRefusalError tags an error with an exit class, a machine-answer reason
// token, and an optional flag/keyword that allows proceeding without a prompt,
// without adding unpublished tokens to CLI-EVENT-STREAM details.reason.
type jsonRefusalError struct {
	code        int
	reason      string
	allowOption string
	err         error
}

func (e *jsonRefusalError) Error() string { return e.err.Error() }
func (e *jsonRefusalError) Unwrap() error { return e.err }

// refuseInteractivePrompt returns a refusal for a prompt that cannot wait on a
// person in --json mode. When allowOption is non-empty, exit code is 10 and
// reason is "needs-confirmation" with the option named. When allowOption is
// empty (no option may bypass the guardrail, e.g. wipe on a dangerous target),
// exit code is 12 and reason is "needs-person".
func refuseInteractivePrompt(action, allowOption string) error {
	if allowOption != "" {
		return &jsonRefusalError{
			code:        10,
			reason:      reasonNeedsConfirmation,
			allowOption: allowOption,
			err:         fmt.Errorf("%s; pass %s to proceed without a prompt", action, allowOption),
		}
	}
	return &jsonRefusalError{
		code:   12,
		reason: reasonNeedsPerson,
		err:    fmt.Errorf("%s; this requires interactive confirmation at a console", action),
	}
}

// wrapInteractiveRefusal wraps an existing typed error (such as errFdsecUsage
// or a vdisk usage error) so it keeps its original error chain and exit class
// while carrying reason "needs-confirmation" in the JSON answer line.
func wrapInteractiveRefusal(err error) error {
	if err == nil {
		return nil
	}
	return wrapInteractiveRefusalOption(err, inferAllowOptionFromMessage(err.Error()))
}

// wrapInteractiveRefusalOption wraps err as a confirmation refusal with an
// explicit structured allowOption for next.allowOption.
func wrapInteractiveRefusalOption(err error, allowOption string) error {
	if err == nil {
		return nil
	}
	if allowOption == "" {
		allowOption = inferAllowOptionFromMessage(err.Error())
	}
	return &jsonRefusalError{
		code:        failureExitCode(err),
		reason:      reasonNeedsConfirmation,
		allowOption: allowOption,
		err:         err,
	}
}

// confirmDeclinedError wraps a declined or unanswered interactive confirmation
// as exit class 10 with reason "needs-confirmation" in both text and --json modes.
func confirmDeclinedError(msg string) error {
	return &jsonRefusalError{
		code:        10,
		reason:      reasonNeedsConfirmation,
		allowOption: inferAllowOptionFromMessage(msg),
		err:         errors.New(msg),
	}
}

// refuseUnsupportedJSON records a refusal for an operation or command form that
// does not support --json (exit 10, reason "unsupported-json").
func refuseUnsupportedJSON(command string, args []string, message string) error {
	beginRun(runActs, command, "", args)
	err := &jsonRefusalError{
		code:   10,
		reason: reasonUnsupportedJSON,
		err:    fmt.Errorf("%s", message),
	}
	runFailure(err)
	fmt.Fprintf(os.Stderr, "Error: %s\n", formatCLIError(err))
	return err
}

func jsonRefusalReason(err error) string {
	var jr *jsonRefusalError
	if errors.As(err, &jr) {
		return jr.reason
	}
	return ""
}

func jsonRefusalAllowOption(err error) string {
	var jr *jsonRefusalError
	if errors.As(err, &jr) {
		return jr.allowOption
	}
	return ""
}

// inferAllowOptionFromMessage extracts the documented non-interactive option
// keyword from an existing confirmation or refusal message when no explicit
// allowOption was passed.
func inferAllowOptionFromMessage(msg string) string {
	low := strings.ToLower(msg)
	switch {
	case strings.Contains(low, "pe:<var>") || strings.Contains(low, "pass pe:"):
		return "pe:<VAR>"
	case strings.Contains(low, "--stop-file"):
		return "--stop-file <path>"
	case strings.Contains(low, "--permanent"):
		return "--permanent"
	case strings.Contains(low, "--yes"):
		return "--yes"
	case strings.Contains(low, "pass -y") || strings.Contains(low, "with -y") || strings.Contains(low, "no -y"):
		return "-y"
	case strings.Contains(low, "--force"):
		return "--force"
	case strings.Contains(low, "says force") || strings.Contains(low, "pass force"):
		return "force"
	case strings.Contains(low, "pass suffix"):
		return "suffix"
	case strings.Contains(low, "pass y ") || strings.HasSuffix(low, "pass y"):
		return "y"
	}
	return ""
}

// isRefusalReason reports whether a closed failure reason means the operation
// was refused before/without completing work rather than failing verification.
func isRefusalReason(reason string) bool {
	switch reason {
	case reasonNeedsConfirmation,
		reasonNeedsPerson,
		reasonUnsupportedJSON,
		reasonBadArgument,
		reasonCannotUndo,
		reasonProtectedTarget,
		reasonCountMismatch,
		reasonBinaryFile,
		reasonShrinkRefused,
		reasonEmptyResultRefused,
		reasonEmptySourceRefused,
		reasonEncodingRefused,
		reasonLineEndingsRefused,
		reasonFileTooLarge,
		reasonConflict,
		reasonSkippedLinks,
		reasonSourceChanged,
		reasonGateNotMet,
		reasonMissingBinding,
		reasonNameMismatch,
		reasonStartTimeMismatch,
		reasonBackupSourceRefused,
		reasonBackupDestinationRefused,
		fdsecReasonDestinationName,
		reasonFillInsufficientSpace,
		reasonTestInsufficientSpace,
		reasonContainerInsufficientSpace:
		return true
	}
	return false
}

// machineStatusAndReason maps the run's verdict, exit code and recorded reason
// tokens to the closed status word (done, defect, not-proven, refused, stopped)
// and short fixed reason token of the --json answer line and text outcome line.
func machineStatusAndReason(v Verdict, exitCode int, defectReason, failureReason string, hasItems bool) (string, string) {
	switch v {
	case VerdictDone, VerdictPassed:
		return "done", ""
	case VerdictFailed:
		if defectReason != "" {
			return "defect", defectReason
		}
		switch exitCode {
		case fdsecExitCredentialOrTamper:
			return "defect", reasonCredentialOrTamper
		case fdsecExitDamaged:
			return "defect", reasonDamaged
		}
		return "defect", "defect"
	case VerdictStopped:
		return "stopped", "stopped"
	default: // VerdictNotProven
		if isRefusalReason(failureReason) {
			return "refused", failureReason
		}
		switch exitCode {
		case 10:
			if failureReason != "" {
				return "refused", failureReason
			}
			return "refused", reasonBadArgument
		case 12:
			if failureReason != "" {
				return "refused", failureReason
			}
			return "refused", "permission"
		case 11:
			if failureReason != "" {
				return "not-proven", failureReason
			}
			return "not-proven", "target-missing"
		case 13:
			if failureReason != "" {
				return "not-proven", failureReason
			}
			return "not-proven", "no-space"
		case 14:
			if failureReason != "" {
				return "not-proven", failureReason
			}
			return "not-proven", "io-error"
		case 15:
			if failureReason != "" {
				return "not-proven", failureReason
			}
			return "not-proven", "network"
		case 22:
			if failureReason != "" {
				return "not-proven", failureReason
			}
			return "not-proven", reasonUnsupported
		case 23:
			if failureReason != "" {
				return "not-proven", failureReason
			}
			return "not-proven", reasonTransportUnavailable
		case 24:
			if failureReason != "" {
				return "not-proven", failureReason
			}
			return "not-proven", reasonContainerBusy
		default:
			if failureReason != "" {
				return "not-proven", failureReason
			}
			if hasItems {
				return "not-proven", "incomplete"
			}
			return "not-proven", "not-proven"
		}
	}
}

// errorReasonToken maps err to FileDO's closed machine reason token (the same
// vocabulary as machineAnswer.reason and catalog/commands.json reasonCatalog),
// or "" when err is nil.
func errorReasonToken(err error) string {
	if err == nil {
		return ""
	}
	var dest *fdsecDestinationNameError
	if errors.As(err, &dest) {
		return fdsecReasonDestinationName
	}
	reasonTok := jsonRefusalReason(err)
	if reasonTok == "" {
		if details := failureDetails(err); details != nil {
			if r, ok := details["reason"].(string); ok {
				reasonTok = r
			}
		}
	}
	code := failureExitCode(err)
	_, tok := machineStatusAndReason(VerdictNotProven, code, "", reasonTok, false)
	return tok
}

// deriveDefaultNext builds the final structured next-step hint from any
// verb-recorded hint plus standard retryable/actionable defaults for non-zero
// endings. Returns nil when no guidance applies.
func deriveDefaultNext(v Verdict, exitCode int, reason, message string, existing *outcomeNext) *outcomeNext {
	var out outcomeNext
	if existing != nil {
		out = *existing
	}
	switch {
	case v == VerdictStopped || exitCode == 16:
		out.Retryable = true
		if out.Hint == "" {
			out.Hint = "Re-run the command to complete the work."
		}
	case reason == reasonFileInUse:
		out.Retryable = true
		if out.AllowOption == "" {
			out.AllowOption = "--retry-locked <duration>"
		}
		if out.Hint == "" {
			out.Hint = "Close the program holding the file and retry, or pass --retry-locked <duration> for transient locks."
		}
	case reason == reasonContainerBusy || exitCode == 24:
		out.Retryable = true
		if out.Hint == "" {
			out.Hint = "Close open handles or unmount the container and retry."
		}
	case reason == reasonTimeout:
		out.Retryable = true
		if out.Hint == "" {
			out.Hint = "Retry or increase the timeout."
		}
	case exitCode == 15:
		out.Retryable = true
		if out.Hint == "" {
			out.Hint = "Check network connectivity and retry."
		}
	case exitCode == 13:
		if out.Hint == "" {
			out.Hint = "Free disk space or choose another destination and retry."
		}
	case reason == reasonNeedsConfirmation:
		if out.AllowOption == "" {
			out.AllowOption = inferAllowOptionFromMessage(message)
		}
		if out.Hint == "" && out.AllowOption == "" {
			out.Hint = "Pass the required confirmation option to proceed without a prompt."
		}
	case reason == reasonNeedsPerson:
		if out.Hint == "" {
			out.Hint = "Run interactively at a console; this safety check cannot be bypassed by flags."
		}
	case reason == reasonUnsupportedJSON:
		if out.SuggestedCommand == "" {
			out.SuggestedCommand = "filedo commands --json"
		}
	case reason == reasonFileTooLarge:
		if out.AllowOption == "" {
			out.AllowOption = "--max-bytes <size>"
		}
		if out.Hint == "" {
			if out.AllowOption == "--max-file-bytes <size>" {
				out.Hint = "Raise --max-file-bytes <size>."
			} else {
				out.Hint = "Raise --max-bytes <size> or select a subset with --lines, --head, or --tail."
			}
		}
	case reason == reasonBadArgument || reason == reasonUnknownVerb:
		if out.AllowOption == "" && out.SuggestedCommand == "" && out.Hint == "" {
			out.SuggestedCommand = "filedo commands --json"
		}
	case reason == "target-missing" || reason == reasonArchiveMissing:
		if out.Hint == "" {
			out.Hint = targetMissingHint
		}
	}
	if out.isEmpty() {
		return nil
	}
	return &out
}

// emitMachineAnswer writes one compact UTF-8 JSON line to jsonAnswerOut when
// jsonOutputMode is active. Never writes a second line.
func emitMachineAnswer(command string, v Verdict, exitCode int, defectReason, failureReason, message string, numbers map[string]interface{}, items []outcomeItem, moreItems int, data map[string]interface{}, filesLeft, reports []string) {
	emitMachineAnswerFull(command, v, exitCode, defectReason, failureReason, message, numbers, items, moreItems, data, filesLeft, reports, machineAnswerExtras{})
}

// emitMachineAnswerFull writes one compact UTF-8 JSON line carrying the base
// envelope plus timing, artifacts, undo descriptor, and next-step hints.
func emitMachineAnswerFull(command string, v Verdict, exitCode int, defectReason, failureReason, message string, numbers map[string]interface{}, items []outcomeItem, moreItems int, data map[string]interface{}, filesLeft, reports []string, extras machineAnswerExtras) {
	if !jsonOutputMode || jsonAnswerOut == nil {
		return
	}
	ans := newMachineAnswer(command, v, exitCode, defectReason, failureReason, message, numbers, items, moreItems, data, filesLeft, reports, extras)
	// The encoder writes the line to jsonAnswerOut in one Write; no copy is kept here.
	ow := &answerWriter{w: jsonAnswerOut}
	enc := json.NewEncoder(ow)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(ans); err != nil && !ow.started {
		// Only a marshal error gets here: nothing reached stdout yet, so the fallback
		// is the one line. A failed write after the start must not add a second line.
		fallback := machineAnswer{
			SchemaVersion: SchemaVersion,
			Command:       ans.Command,
			Status:        ans.Status,
			Verdict:       ans.Verdict,
			ExitCode:      ans.ExitCode,
			Reason:        ans.Reason,
			ElapsedMs:     ans.ElapsedMs,
		}
		enc = json.NewEncoder(ow)
		enc.SetEscapeHTML(false)
		_ = enc.Encode(fallback)
	}
}

// answerWriter records whether the encoder has started to write: a marshal error
// leaves it false, a failed write after the start leaves it true.
type answerWriter struct {
	w       io.Writer
	started bool
}

func (a *answerWriter) Write(p []byte) (int, error) {
	a.started = true
	return a.w.Write(p)
}

// newMachineAnswer is the envelope of one ended run: the line a child writes and
// what a resident process answers without one.
func newMachineAnswer(command string, v Verdict, exitCode int, defectReason, failureReason, message string, numbers map[string]interface{}, items []outcomeItem, moreItems int, data map[string]interface{}, filesLeft, reports []string, extras machineAnswerExtras) machineAnswer {
	if strings.TrimSpace(command) == "" {
		command = "unknown"
	}
	status, reason := machineStatusAndReason(v, exitCode, defectReason, failureReason, len(items) > 0 || moreItems > 0)
	trimmedMsg := strings.TrimSpace(message)
	elapsedMs := extras.elapsedMs
	if elapsedMs < 0 {
		elapsedMs = 0
	}
	ans := machineAnswer{
		SchemaVersion:      SchemaVersion,
		Command:            command,
		Host:               extras.host,
		Status:             status,
		Verdict:            string(v),
		ExitCode:           exitCode,
		Reason:             reason,
		Message:            trimmedMsg,
		ElapsedMs:          elapsedMs,
		StartedAt:          extras.startedAt,
		FinishedAt:         extras.finishedAt,
		Undo:               extras.undo,
		Next:               deriveDefaultNext(v, exitCode, reason, trimmedMsg, extras.next),
		Items:              items,
		MoreItems:          moreItems,
		FilesLeft:          filesLeft,
		Reports:            reports,
		DetailFile:         redactCredentialText(extras.detailFile),
		DeviceLeaseWarning: extras.deviceLeaseWarning,
	}
	if len(extras.artifacts) > 0 {
		arts := make(map[string]string, len(extras.artifacts))
		for k, val := range extras.artifacts {
			if k != "" && val != "" {
				arts[k] = redactCredentialText(val)
			}
		}
		if len(arts) > 0 {
			ans.Artifacts = arts
		}
	}
	if len(numbers) > 0 {
		if safe, ok := jsonSafe(numbers).(map[string]interface{}); ok && len(safe) > 0 {
			ans.Numbers = safe
		}
	}
	if len(data) > 0 {
		if safe, ok := jsonSafe(data).(map[string]interface{}); ok && len(safe) > 0 {
			ans.Data = safe
		}
	}
	return ans
}

// resetRunOutcome resets process-wide outcome state for in-process unit tests.
func resetRunOutcome() {
	currentRun = &runOutcome{numbers: make(map[string]interface{})}
	globalExitCode = 0
	fdsecExitCode = 0
	machineOutputMode = false
	activeHistoryLogger = nil
	setActiveReceipt(ReceiptOptions{})
}

// Structured info recorders so `<target> info --json` populates both `numbers`
// and `data` uniformly across device, folder, file, and network targets.

func recordDeviceInfoOutcome(di DeviceInfo) {
	doc := di.ToJSONDoc()
	if doc.VolumeName != "" {
		runNumber("volumeName", doc.VolumeName)
	}
	if doc.FileSystem != "" {
		runNumber("fileSystem", doc.FileSystem)
	}
	if doc.DiskModel != "" {
		runNumber("diskModel", doc.DiskModel)
	}
	if doc.SubstTarget != "" {
		runNumber("substTarget", doc.SubstTarget)
	}
	runNumber("totalBytes", doc.TotalBytes)
	runNumber("freeBytes", doc.FreeBytes)
	runNumber("availableBytes", doc.AvailableBytes)
	runNumber("usagePercent", doc.UsagePercent)
	if doc.FileCount > 0 || doc.FolderCount > 0 {
		runNumber("fileCount", doc.FileCount)
		runNumber("folderCount", doc.FolderCount)
	}
	runSetData(deviceInfoData(doc))
}

// deviceInfoData is the `data` of the info answer about one device.
func deviceInfoData(doc DeviceInfoJSON) map[string]interface{} {
	data := map[string]interface{}{
		"type":           "device",
		"path":           doc.Path,
		"volumeName":     doc.VolumeName,
		"serialNumber":   doc.SerialNumber,
		"fileSystem":     doc.FileSystem,
		"totalBytes":     doc.TotalBytes,
		"freeBytes":      doc.FreeBytes,
		"availableBytes": doc.AvailableBytes,
		"usagePercent":   doc.UsagePercent,
		"canRead":        doc.CanRead,
		"canWrite":       doc.CanWrite,
		"readOnlyVolume": doc.ReadOnlyVolume,
		"health":         doc.Health,
	}
	if doc.SubstTarget != "" {
		data["substTarget"] = doc.SubstTarget
	}
	if doc.DiskModel != "" {
		data["diskModel"] = doc.DiskModel
	}
	if doc.DiskSerialNumber != "" {
		data["diskSerialNumber"] = doc.DiskSerialNumber
	}
	if doc.DiskInterface != "" {
		data["diskInterface"] = doc.DiskInterface
	}
	return data
}

func recordDriveHealthOutcome(d DriveHealthJSON) {
	runSetData(map[string]interface{}{"type": "device", "path": d.Path, "health": d.Health})
}

func recordFolderInfoOutcome(fi FolderInfo) {
	if fi.VolumeName != "" {
		runNumber("volumeName", fi.VolumeName)
	}
	if fi.FileSystem != "" {
		runNumber("fileSystem", fi.FileSystem)
	}
	if fi.SubstTarget != "" {
		runNumber("substTarget", fi.SubstTarget)
	}
	if fi.TotalBytes > 0 {
		usage := fi.usage()
		runNumber("totalBytes", fi.TotalBytes)
		runNumber("freeBytes", fi.FreeBytes)
		runNumber("availableBytes", fi.AvailableBytes)
		runNumber("usagePercent", usage)
	}
	runNumber("sizeBytes", fi.Size)
	runNumber("fileCount", fi.FileCount)
	runNumber("folderCount", fi.FolderCount)
	runSetData(folderInfoData(fi))
}

// folderInfoData is the `data` of the info answer about one folder.
func folderInfoData(fi FolderInfo) map[string]interface{} {
	data := map[string]interface{}{
		"type":         "folder",
		"path":         fi.Path,
		"sizeBytes":    fi.Size,
		"fileCount":    fi.FileCount,
		"folderCount":  fi.FolderCount,
		"fullScan":     fi.FullScan,
		"accessErrors": fi.AccessErrors,
		"canRead":      fi.CanRead,
		"canWrite":     fi.CanWrite,
	}
	if fi.VolumeName != "" {
		data["volumeName"] = fi.VolumeName
	}
	if fi.FileSystem != "" {
		data["fileSystem"] = fi.FileSystem
	}
	if fi.SubstTarget != "" {
		data["substTarget"] = fi.SubstTarget
	}
	if fi.TotalBytes > 0 {
		data["totalBytes"] = fi.TotalBytes
		data["freeBytes"] = fi.FreeBytes
		data["availableBytes"] = fi.AvailableBytes
		data["usagePercent"] = fi.usage()
	}
	// The fraction is kept, as in the list answer: callers compare within a second.
	if !fi.ModTime.IsZero() {
		data["modTime"] = fi.ModTime.Format(time.RFC3339Nano)
	}
	if !fi.CreationTime.IsZero() {
		data["creationTime"] = fi.CreationTime.Format(time.RFC3339Nano)
	}
	if fi.IsLink {
		data["isLink"] = true
		data["linkKind"] = fi.LinkKind
		if fi.LinkTarget != "" {
			data["linkTarget"] = fi.LinkTarget
		}
	}
	return data
}

func recordFileInfoOutcome(fi FileInfo) {
	runNumber("sizeBytes", fi.Size)
	runSetData(fileInfoData(fi))
}

// fileInfoData is the `data` of the info answer about one file.
func fileInfoData(fi FileInfo) map[string]interface{} {
	data := map[string]interface{}{
		"type":         "file",
		"path":         fi.Path,
		"sizeBytes":    fi.Size,
		"extension":    fi.Extension,
		"isExecutable": fi.IsExecutable,
		"isHidden":     fi.IsHidden,
		"isReadOnly":   fi.IsReadOnly,
		"isSystem":     fi.IsSystem,
		"isArchive":    fi.IsArchive,
		"isCompressed": fi.IsCompressed,
		"isEncrypted":  fi.IsEncrypted,
	}
	if fi.MimeType != "" {
		data["mimeType"] = fi.MimeType
	}
	// The fraction is kept, as in the list answer: callers compare within a second.
	if !fi.ModTime.IsZero() {
		data["modTime"] = fi.ModTime.Format(time.RFC3339Nano)
	}
	if !fi.CreationTime.IsZero() {
		data["creationTime"] = fi.CreationTime.Format(time.RFC3339Nano)
	}
	if fi.IsLink {
		data["isLink"] = true
		data["linkKind"] = fi.LinkKind
		if fi.LinkTarget != "" {
			data["linkTarget"] = fi.LinkTarget
		}
	}
	if fi.Checksum != nil {
		data["checksum"] = fi.Checksum
	}
	if fi.Text != nil {
		data["text"] = fi.Text
	}
	if fi.Image != nil {
		data["image"] = fi.Image
	}
	if fi.Binary != nil {
		data["binary"] = fi.Binary
	}
	if fi.Signature != nil {
		data["signature"] = fi.Signature
	}
	if fi.DownloadMark != nil {
		data["downloadMark"] = fi.DownloadMark
	}
	if fi.Access != nil {
		data["access"] = fi.Access
	}
	return data
}

func recordNetworkInfoOutcome(ni NetworkInfo) {
	runNumber("sizeBytes", ni.Size)
	runNumber("fileCount", ni.FileCount)
	runNumber("folderCount", ni.FolderCount)
	runSetData(map[string]interface{}{
		"type":         "network",
		"path":         ni.Path,
		"sizeBytes":    ni.Size,
		"fileCount":    ni.FileCount,
		"folderCount":  ni.FolderCount,
		"fullScan":     ni.FullScan,
		"accessErrors": ni.AccessErrors,
		"canRead":      ni.CanRead,
		"canWrite":     ni.CanWrite,
	})
}

// handleHistoryCommandJSON serves `filedo hist [N] --json` using the uniform
// answer envelope.
func handleHistoryCommandJSON(args []string) error {
	count := 10
	for i := 1; i < len(args); i++ {
		low := strings.ToLower(args[i])
		if low == "nohist" || low == "no_history" {
			continue
		}
		n, err := strconv.Atoi(args[i])
		if err != nil || n < 1 {
			return exitClassf(10, "hist expects a positive count, not %q", args[i])
		}
		count = n
	}
	historyFile, err := historyFilePath()
	if err != nil {
		return err
	}
	history, err := readMergedHistory(historyFile)
	if err != nil {
		return err
	}
	start := len(history) - count
	if start < 0 {
		start = 0
	}
	shown := history[start:]
	if shown == nil {
		shown = []HistoryEntry{}
	}
	runNumber("count", len(shown))
	runNumber("total", len(history))
	runData("entries", shown)
	return nil
}
