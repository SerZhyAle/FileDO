// sza250707
// sza250712
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"sort"
	"strings"
	"sync"
	"time"

	"filedo/callstat"
	"filedo/statedir"

	"golang.org/x/term"
)

// This version string is automatically set by the build script
var version = "dev"

var start_time time.Time
var globalInterruptHandler *InterruptHandler

// machineStopChannel records that whoever started this process gave a
// --stop-file, so a graceful "stop now" can arrive without a console. A
// reveal reads it to know that the visible "remove it now" of spec 8.2 exists
// as a window somewhere even though stdin is not a terminal.
var machineStopChannel bool

// noHistoryFlag is --no-history: no history.json for this run.
var noHistoryFlag bool

// logonTaskFlag is --logon-task, the marker the automatic logon mount's task
// carries (vdisk_auto_windows.go). A run it marks uses the logon-mount standing
// consent (APP-BEHAVIOUR 0.13 rule 4), so its log lines name that setting.
var logonTaskFlag bool

func extractGlobalFlags(args []string) (filtered []string, eventsPath string, stopFilePath string, noUI bool, pause bool, jsonMode bool, jsonErr error) {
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
			lower := strings.ToLower(arg)
			if lower == "--events" && i+1 < len(args) {
				eventsPath = args[i+1]
				i++
				continue
			} else if strings.HasPrefix(lower, "--events=") {
				eventsPath = arg[len("--events="):]
				continue
			} else if lower == "--stop-file" && i+1 < len(args) {
				stopFilePath = args[i+1]
				i++
				continue
			} else if strings.HasPrefix(lower, "--stop-file=") {
				stopFilePath = arg[len("--stop-file="):]
				continue
			} else if (lower == "--events" || lower == "--stop-file") && (i < 2 || !optionTakesValue(args[i-1])) {
				if jsonErr == nil {
					jsonErr = exitClassf(10, "%s needs a file: %s <path>", lower, lower)
				}
				continue
			} else if lower == "--no-ui" {
				noUI = true
				continue
			} else if lower == "--pause" || lower == "-pause" || lower == "/pause" {
				pause = true
				continue
			} else if lower == quietFlag && quietBelongsToRun(args, i) {
				quietMode = true
				continue
			} else if lower == "--no-history" {
				noHistoryFlag = true
				continue
			} else if lower == "--logon-task" {
				logonTaskFlag = true
				continue
			} else if lower == "--json" {
				jsonMode = true
				continue
			} else if strings.HasPrefix(lower, "--json=") {
				val := strings.TrimPrefix(arg, arg[:7])
				switch strings.ToLower(val) {
				case "true":
					jsonMode = true
				case "false":
					jsonMode = false
				default:
					jsonMode = true
					if jsonErr == nil {
						jsonErr = exitClassf(10, "--json takes true or false, not %q", val)
					}
				}
				continue
			}
		}
		filtered = append(filtered, arg)
	}
	return filtered, eventsPath, stopFilePath, noUI, pause, jsonMode, jsonErr
}

// pauseOnExit is the --pause flag, and holdConsoleIfAsked is what it buys: a
// window that is still on screen when the work is over.
//
// It exists for the Explorer menu (SP-0005 9.1). Explorer gives a console
// verb its own window and closes it the instant the process ends, so
// "Info" and "Check" would print their answer into a window nobody can read.
// The flag is stripped in extractGlobalFlags before any command sees it, so
// no verb can mistake it for an operation word or a bare password.
//
// Once, because the exit paths overlap: the deferred history flush calls this
// before os.Exit (which would skip every remaining defer), and the normal
// path calls it again after the finish line. A second call is a no-op.
//
// A run whose stdin is not a console - a batch file, a redirected run, the
// GUI's child process - waits for nothing: there would be no one to press the
// key, and the wait would be a hang.
var (
	pauseOnExit bool
	pauseOnce   sync.Once

	afterHoldMu sync.Mutex
	afterHold   []func()
)

func holdConsoleIfAsked() {
	if pauseOnExit {
		pauseOnce.Do(func() {
			if !term.IsTerminal(int(os.Stdin.Fd())) {
				return
			}
			fmt.Print("\nPress Enter to close this window.. ")
			_, _ = readConsoleLine()
		})
	}
	runAfterConsoleHold()
}

// recoverRunPanic is deferred after finishRun, so it executes first while a
// panic unwinds. That ordering turns a panic into the rule-11 Not proven
// outcome before finishRun writes the channel's final result.
func recoverRunPanic() {
	if r := recover(); r != nil {
		runFailure(fmt.Errorf("panic: %v", r))
		fmt.Fprintf(os.Stderr, "\nPanic: %v\n", r)
	}
}

// willHoldConsole answers the one question a caller needs before it schedules
// work for "when the window closes": whether there will be a wait at all. The
// two conditions are exactly holdConsoleIfAsked's own - the flag, and a
// console to hold - so nothing can be queued behind a pause that never
// happens.
func willHoldConsole() bool {
	return pauseOnExit && term.IsTerminal(int(os.Stdin.Fd()))
}

// addAfterConsoleHold queues a function to run the moment that wait ends,
// immediately before the process exits. SP-0008 4.3 is the only caller: an
// `unsecure start` sandbox is removed when the console window Explorer opened
// for it closes, and on that path this is that instant.
func addAfterConsoleHold(fn func()) {
	afterHoldMu.Lock()
	defer afterHoldMu.Unlock()
	afterHold = append(afterHold, fn)
}

// runAfterConsoleHold drains the queue. It is called from every
// holdConsoleIfAsked - including the ones that did not wait for anything -
// and drains rather than iterates, so a second call is a no-op however the
// exit paths overlap.
func runAfterConsoleHold() {
	afterHoldMu.Lock()
	queued := afterHold
	afterHold = nil
	afterHoldMu.Unlock()
	for i := len(queued) - 1; i >= 0; i-- {
		queued[i]()
	}
}

// findUIExecutable finds the GUI beside this executable - through a winget
// Links symlink to the real install folder when there is one - or on PATH.
// Never in the current directory: a filedo_win.exe planted in a folder the
// user runs FileDO from would otherwise be launched (CLI-26); exec.LookPath's
// ErrDot answer is refused for the same reason.
func findUIExecutable() string {
	if exePath, err := os.Executable(); err == nil {
		dirs := []string{filepath.Dir(exePath)}
		if real, rerr := filepath.EvalSymlinks(exePath); rerr == nil {
			dirs = append(dirs, filepath.Dir(real))
		}
		for _, dir := range dirs {
			target := filepath.Join(dir, "filedo_win.exe")
			if _, err := os.Stat(target); err == nil {
				return target
			}
		}
	}
	if path, err := exec.LookPath("filedo_win.exe"); err == nil && filepath.IsAbs(path) {
		return path
	}
	return ""
}

func launchUI(args ...string) error {
	uiPath := findUIExecutable()
	if uiPath == "" {
		return fmt.Errorf("filedo_win.exe not found")
	}
	cmd := exec.Command(uiPath, args...)
	setDetachedProcess(cmd)
	return cmd.Start()
}

// uiLauncher is the seam the verb tests swap out, so dispatching `ui` or `dm`
// in a test never starts a real window.
var uiLauncher = launchUI

var (
	machineOutputMode   bool
	activeHistoryLogger *HistoryLogger
)

type HistoryEntry struct {
	Timestamp     time.Time              `json:"timestamp"`
	Command       string                 `json:"command"`
	Target        string                 `json:"target"`
	Operation     string                 `json:"operation"`
	TargetKind    string                 `json:"targetKind,omitempty"`
	FullCommand   string                 `json:"fullCommand"`
	Parameters    map[string]interface{} `json:"parameters"`
	Results       map[string]interface{} `json:"results"`
	ResultSummary string                 `json:"resultSummary,omitempty"`
	Duration      string                 `json:"duration"`
	ElapsedMs     int64                  `json:"elapsedMs"`
	Artifacts     map[string]string      `json:"artifacts,omitempty"`
	Undo          *outcomeUndo           `json:"undo,omitempty"`
	DetailFile    string                 `json:"detailFile,omitempty"`
	Success       bool                   `json:"success"`
	ExitCode      int                    `json:"exitCode"`
	Verdict       string                 `json:"verdict,omitempty"`
	Reason        string                 `json:"reason,omitempty"`
	ErrorMsg      string                 `json:"error,omitempty"`
	// Run identity (FILEDO-0415): the run id of the run card, the link to the
	// run's events file (or its detail file when it had none) and who ran it
	// (owner, schedule, agent, script).
	RunID  string `json:"runId,omitempty"`
	Link   string `json:"link,omitempty"`
	Origin string `json:"origin,omitempty"`
	// Remote computer name when a call ran on another host (FILEDO-1796).
	Host string `json:"host,omitempty"`
}

type HistoryLogger struct {
	enabled      bool
	startTime    time.Time
	entry        HistoryEntry
	originalArgs []string
	finished     bool
	hasElapsed   bool
	// touched records that the run did something worth a history line. A
	// run that only printed help, listed the history or opened the window
	// writes nothing at all - not even an empty file (CLI-31).
	touched bool
}

func isNoHistToken(arg string) bool {
	return strings.EqualFold(arg, "nohist") || strings.EqualFold(arg, "no_history")
}

func NewHistoryLogger(args []string) *HistoryLogger {
	// Check for nohist/no_history flags to disable history logging
	enabled := !noHistoryFlag
	for _, arg := range args {
		if isNoHistToken(arg) {
			enabled = false
			break
		}
	}

	// Create full command string from args. Credential material of the fdsec
	// family is redacted HERE, before anything is written: a password that
	// reaches history.json is on the user's disk permanently (spec 12).
	fullCommand := strings.Join(redactCredentialArgs(args), " ")

	// Nothing touches the disk here: the file is located, created and
	// written only by Finish, and only for a run that did something.
	return &HistoryLogger{
		enabled:      enabled,
		startTime:    time.Now(),
		originalArgs: args,
		entry: HistoryEntry{
			Timestamp:   time.Now(),
			FullCommand: fullCommand,
			Parameters:  make(map[string]interface{}),
			Results:     make(map[string]interface{}),
		},
	}
}

func (hl *HistoryLogger) SetCommand(command, target, operation string) {
	if !hl.enabled {
		return
	}
	hl.touched = true
	hl.entry.Command = command
	// A credential-shaped p: token named as the target is still a password
	// (AUD-09-F3): the field gets the redacted form, like the command line.
	hl.entry.Target = redactCredentialTarget(target)
	hl.entry.Operation = operation
}

func (hl *HistoryLogger) SetTargetKind(kind string) {
	if !hl.enabled || kind == "" {
		return
	}
	hl.entry.TargetKind = kind
}

// SetHost records the configured remote computer name on the history entry
// without marking an untouched run as worth logging (FILEDO-1796).
func (hl *HistoryLogger) SetHost(host string) {
	if !hl.enabled {
		return
	}
	h := strings.TrimSpace(host)
	if h == "" {
		return
	}
	hl.entry.Host = h
}

func (hl *HistoryLogger) SetOutcome(command, verdict string, exitCode int, reason, errMsg string) {
	if !hl.enabled || !hl.touched {
		return
	}
	hl.entry.ExitCode = exitCode
	hl.entry.Verdict = verdict
	hl.entry.Reason = reason
	hl.entry.Success = exitCode == 0
	if command != "" && (hl.entry.Command == "" || hl.entry.Command == "device" || hl.entry.Command == "folder" || hl.entry.Command == "file" || hl.entry.Command == "network") {
		hl.entry.Command = command
	}
	if exitCode != 0 && hl.entry.ErrorMsg == "" && errMsg != "" {
		hl.entry.ErrorMsg = errMsg
	}
}

// HideTarget replaces the target - in the target field and in the recorded
// command line - with the folder that holds it. `secure rename` exists so
// that nothing links the anonymous blob to the original's name, and a history
// line saying "salary-2026.xlsx -> QgTZ.." was exactly that link (CLI-21).
func (hl *HistoryLogger) HideTarget(path string) {
	if !hl.enabled {
		return
	}
	dir := filepath.Dir(path)
	if abs, err := filepath.Abs(path); err == nil {
		dir = filepath.Dir(abs)
	}
	hl.entry.Target = dir
	args := redactCredentialArgs(hl.originalArgs)
	for i, a := range args {
		if a == path {
			args[i] = dir
		}
	}
	hl.entry.FullCommand = strings.Join(args, " ")
}

func (hl *HistoryLogger) SetParameter(key string, value interface{}) {
	if !hl.enabled {
		return
	}
	hl.entry.Parameters[key] = value
}

func (hl *HistoryLogger) SetResult(key string, value interface{}) {
	if !hl.enabled {
		return
	}
	hl.entry.Results[key] = value
}

func (hl *HistoryLogger) SetError(err error) {
	if !hl.enabled {
		return
	}
	hl.touched = true
	hl.entry.Success = false
	// The same screened message the event stream gets: an error that carries
	// a container's sealed name keeps it on the console and out of this
	// permanent file (FDSEC-06).
	hl.entry.ErrorMsg = eventSafeErrorMessage(err)
}

func (hl *HistoryLogger) SetSuccess() {
	if !hl.enabled {
		return
	}
	hl.touched = true
	hl.entry.Success = true
}

func (hl *HistoryLogger) SetResultSummary(summary string) {
	if !hl.enabled {
		return
	}
	hl.entry.ResultSummary = summary
}

// formatHistoryDuration formats a run's elapsed time for history.json and
// `filedo hist` without truncating sub-second runs to "0s" (FILEDO-0316).
func formatHistoryDuration(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	if d < time.Second {
		return fmt.Sprintf("%dms", d.Milliseconds())
	}
	if d < time.Minute {
		return fmt.Sprintf("%.2fs", d.Seconds())
	}
	return formatDurationDetailed(d)
}

// ApplyOutcomeSnapshot feeds the shared outcome recorder's numbers, artifacts,
// undo descriptor, detail-file path, summary, timing, and final status into
// the pending history entry in one place (FILEDO-0316).
func (hl *HistoryLogger) ApplyOutcomeSnapshot(snap historyOutcomeSnapshot) {
	if !hl.enabled || !hl.touched {
		return
	}
	hl.SetOutcome(snap.command, string(snap.verdict), snap.exitCode, snap.reason, snap.errorMessage)
	if len(snap.numbers) > 0 {
		if safe, ok := jsonSafe(snap.numbers).(map[string]interface{}); ok {
			if hl.entry.Results == nil {
				hl.entry.Results = make(map[string]interface{}, len(safe))
			}
			for k, v := range safe {
				if _, exists := hl.entry.Results[k]; !exists {
					if s, isStr := v.(string); isStr {
						hl.entry.Results[k] = redactCredentialText(s)
					} else {
						hl.entry.Results[k] = v
					}
				}
			}
		}
	}
	if len(snap.artifacts) > 0 {
		arts := make(map[string]string, len(snap.artifacts))
		for k, v := range snap.artifacts {
			if k != "" && v != "" {
				arts[k] = redactCredentialText(v)
			}
		}
		if len(arts) > 0 {
			hl.entry.Artifacts = arts
		}
	}
	if snap.undo != nil {
		u := *snap.undo
		hl.entry.Undo = &u
	}
	if snap.detailFile != "" {
		hl.entry.DetailFile = redactCredentialText(snap.detailFile)
	}
	if hl.entry.ResultSummary == "" && snap.summary != "" {
		hl.entry.ResultSummary = redactCredentialText(snap.summary)
	}
	if snap.hasElapsed {
		ms := snap.elapsedMs
		if ms < 0 {
			ms = 0
		}
		hl.entry.ElapsedMs = ms
		hl.entry.Duration = formatHistoryDuration(time.Duration(ms) * time.Millisecond)
		hl.hasElapsed = true
	}
}

func (hl *HistoryLogger) Finish() {
	if !hl.enabled || hl.finished || !hl.touched {
		return
	}
	hl.finished = true

	if !hl.hasElapsed {
		elapsed := time.Since(hl.startTime)
		if elapsed < 0 {
			elapsed = 0
		}
		hl.entry.ElapsedMs = elapsed.Milliseconds()
		hl.entry.Duration = formatHistoryDuration(elapsed)
	}

	// Generate result summary if not already set
	if hl.entry.ResultSummary == "" && hl.entry.Success {
		hl.entry.ResultSummary = hl.generateResultSummary()
	}
	applyRunIdentityToHistory(&hl.entry)

	if err := saveToHistory(hl.entry); err != nil {
		fmt.Fprintf(os.Stderr, "Warning: history not saved: %v\n", err)
	}
}

// resultInt64 extracts an integer count from a HistoryEntry.Results map,
// accepting both in-memory Go integer types and JSON-unmarshaled float64.
func resultInt64(m map[string]interface{}, key string) (int64, bool) {
	v, ok := m[key]
	if !ok || v == nil {
		return 0, false
	}
	switch n := v.(type) {
	case int:
		return int64(n), true
	case int64:
		return n, true
	case int32:
		return int64(n), true
	case uint64:
		return int64(n), true
	case uint32:
		return int64(n), true
	case float64:
		return int64(n), true
	case json.Number:
		i, err := n.Int64()
		return i, err == nil
	default:
		return 0, false
	}
}

// summarizeHistoryResults creates a concise one-line summary from recorded
// operation numbers so both HistoryLogger.Finish and ShowLastHistory share one
// formatter across legacy and unified entries (FILEDO-0316).
func summarizeHistoryResults(results map[string]interface{}) string {
	if len(results) == 0 {
		return ""
	}
	var details []string

	if size, ok := results["totalSize"].(string); ok && size != "" {
		details = append(details, "Size: "+size)
	} else if b, ok := resultInt64(results, "totalBytes"); ok {
		details = append(details, "Size: "+formatBytes(uint64(maxInt64(0, b))))
	} else if b, ok := resultInt64(results, "sizeBytes"); ok {
		details = append(details, "Size: "+formatBytes(uint64(maxInt64(0, b))))
	}
	if files, ok := resultInt64(results, "copiedFiles"); ok {
		details = append(details, fmt.Sprintf("Copied: %d", files))
	} else if files, ok := resultInt64(results, "movedFiles"); ok {
		details = append(details, fmt.Sprintf("Moved: %d", files))
	} else if files, ok := resultInt64(results, "deletedFiles"); ok {
		details = append(details, fmt.Sprintf("Deleted: %d", files))
	} else if files, ok := resultInt64(results, "filesChanged"); ok {
		if reps, ok2 := resultInt64(results, "replacements"); ok2 {
			details = append(details, fmt.Sprintf("Changed: %d files (%d replacements)", files, reps))
		} else {
			details = append(details, fmt.Sprintf("Changed: %d files", files))
		}
	} else if files, ok := resultInt64(results, "hashedFiles"); ok {
		details = append(details, fmt.Sprintf("Hashed: %d", files))
	} else if files, ok := resultInt64(results, "totalFiles"); ok {
		details = append(details, fmt.Sprintf("Files: %d", files))
	} else if files, ok := resultInt64(results, "fileCount"); ok {
		details = append(details, fmt.Sprintf("Files: %d", files))
	} else if files, ok := resultInt64(results, "files"); ok {
		details = append(details, fmt.Sprintf("Files: %d", files))
	}
	if b, ok := resultInt64(results, "copiedBytes"); ok && b > 0 {
		details = append(details, "Bytes: "+formatBytes(uint64(b)))
	} else if b, ok := resultInt64(results, "archiveBytes"); ok && b > 0 {
		details = append(details, "Archive: "+formatBytes(uint64(b)))
	}
	if speed, ok := results["uploadSpeed"].(string); ok && speed != "" {
		details = append(details, "Speed: "+speed)
	}
	if totalCmds, ok := resultInt64(results, "totalCommands"); ok {
		if successCmds, ok2 := resultInt64(results, "successfulCommands"); ok2 {
			details = append(details, fmt.Sprintf("Batch: %d/%d", successCmds, totalCmds))
		}
	} else if totalSteps, ok := resultInt64(results, "totalSteps"); ok {
		if successSteps, ok2 := resultInt64(results, "succeededSteps"); ok2 {
			details = append(details, fmt.Sprintf("Chain: %d/%d", successSteps, totalSteps))
		}
	}
	if duplicates, ok := resultInt64(results, "duplicatesFound"); ok {
		details = append(details, fmt.Sprintf("Duplicates: %d", duplicates))
	}
	if freed, ok := results["spaceFreed"].(string); ok && freed != "" {
		details = append(details, "Freed: "+freed)
	} else if freedB, ok := resultInt64(results, "freedBytes"); ok && freedB > 0 {
		details = append(details, "Freed: "+formatBytes(uint64(freedB)))
	}

	return strings.Join(details, ", ")
}

// generateResultSummary creates a short summary of the operation results
func (hl *HistoryLogger) generateResultSummary() string {
	return summarizeHistoryResults(hl.entry.Results)
}

// historyFilePath is where history.json lives: the state root, with a
// one-time import of the file earlier versions left in the current directory
// or beside the executable (SP-0024 section 4).
func historyFilePath() (string, error) {
	return statedir.Path("history.json", statedir.LegacyInCwd("history.json"), statedir.LegacyBesideExe("history.json"))
}

// saveToHistory commits undoable runs before the GUI reads history.json.
// When the resident gateway history writer is active, writes are serialized
// through it; standalone one-shot CLI runs continue writing directly.
func saveToHistory(entry HistoryEntry) error {
	if w := activeGatewayHistoryWriter(); w != nil {
		if err := w.Submit(entry); !errors.Is(err, errGatewayHistoryClosed) {
			return err
		}
	}
	return saveToHistoryDirect(entry)
}

func saveToHistoryDirect(entry HistoryEntry) error {
	historyFile, err := historyFilePath()
	if err != nil {
		return err
	}
	if entry.Undo != nil && entry.Undo.Available && entry.Undo.RunID > 0 {
		return foldPendingHistory(historyFile, &entry, true)
	}
	due, err := appendPendingHistory(historyFile, entry)
	if err != nil || !due {
		return err
	}
	return foldPendingHistory(historyFile, nil, false)
}

var shortUsage = fmt.Sprintf(catalogShortUsageTemplate, version)

var list_of_flags_for_device = []string{"device", "dev", "disk", "d"}
var list_of_flags_for_folder = []string{"folder", "fold", "dir", "fld"}
var list_of_flags_for_file = []string{"file", "fl", "f"}
var list_of_flags_for_network = []string{"network", "net", "n"}
var list_of_flags_for_from = []string{"from", "batch", "script"}
var list_of_flags_for_chain = []string{"chain"}
var list_of_flags_for_hist = []string{"hist", "history"}
var list_of_flags_for_duplicates = []string{"check-duplicates", "cd", "duplicate"}
var list_of_flags_for_compare = []string{"compare", "cmp"}
var list_of_flags_for_copy = []string{"copy", "cp"}
var list_of_flags_for_fastcopy = []string{"fastcopy", "fcopy", "fc"}
var list_of_flags_for_synccopy = []string{"synccopy", "scopy", "sc"}
var list_of_flags_for_balanced = []string{"balanced", "bcopy", "bc"}
var list_of_flags_for_maxcopy = []string{"maxcopy", "mcopy", "max", "turbo"}
var list_of_flags_for_smartcopy = []string{"smartcopy", "smart", "auto"}
var list_of_flags_for_safecopy = []string{"safecopy", "safe", "rescue", "damaged"}
var list_of_flags_for_check = []string{"check"}
var list_of_flags_for_wipe = []string{"wipe", "w"}
var list_of_flags_for_fdsec = []string{"fdsec", "fds"}
var list_of_flags_for_ui = []string{"ui", "gui", "-ui"}
var list_of_flags_for_dm = []string{"dm", "-dm"}
var list_of_flags_for_backup = []string{"backup", "-backup"}
var list_of_flags_for_archive = []string{"archive", "pack"}
var list_of_flags_for_offload = []string{"offload"}
var list_of_flags_for_mirror = []string{"mirror"}
var list_of_flags_for_restore = []string{"restore", "-restore"}
var list_of_flags_for_rehash = []string{"rehash", "re-hash"}
var list_of_flags_for_list = []string{"list", "ls"}
var list_of_flags_for_select = []string{"select"}
var list_of_flags_for_prune = []string{"prune", "retention"}
var list_of_flags_for_sizes = []string{"sizes", "size", "du"}
var list_of_flags_for_query = []string{"query"}
var list_of_flags_for_hash = []string{"hash", "checksum"}
var list_of_flags_for_delete = []string{"delete", "del", "rm"}
var list_of_flags_for_move = []string{"move", "mv"}
var list_of_flags_for_undo = []string{"undo"}
var list_of_flags_for_replace_text = []string{"replace-text", "text-replace", "treplace", "replace"}
var list_of_flags_for_text_info = []string{"text-info", "textinfo", "tinfo"}
var list_of_flags_for_read_text = []string{"read-text", "readtext", "rtext"}
var list_of_flags_for_write_text = []string{"write-text", "writetext", "wtext"}
var list_of_flags_for_find_text = []string{"find-text", "search-text", "findtext", "ftext", "find", "search"}
var list_of_flags_for_data = []string{"data", "struct", "sdata"}
var list_of_flags_for_wait = []string{"wait", "wait-for", "waitfor"}
var list_of_flags_for_probe = []string{"probe", "probe-port"}
var list_of_flags_for_ping = []string{"ping"}
var list_of_flags_for_fetch = []string{"fetch"}
var list_of_flags_for_run = []string{"run"}
var list_of_flags_for_apply = []string{"apply", "apply-plan"}
var list_of_flags_for_receipt = []string{"receipt"}
var list_of_flags_for_vm = []string{"vm"}
var list_of_flags_for_power = []string{"power"}
var list_of_flags_for_mkdir = []string{"mkdir", "md"}
var list_of_flags_for_link = []string{"link"}
var list_of_flags_for_split = []string{"split"}
var list_of_flags_for_combine = []string{"combine"}
var list_of_flags_for_eject = []string{"eject"}
var list_of_flags_for_attrib = []string{"attrib", "attr"}
var list_of_flags_for_touch = []string{"touch"}
var list_of_flags_for_unblock = []string{"unblock"}
var list_of_flags_for_assistant = []string{"assistant"}
var list_of_flags_for_checkup = []string{"checkup"}
var list_of_flags_for_exists = []string{"exists"}
var list_of_flags_for_tempdir = []string{"tempdir"}
var list_of_flags_for_holders = []string{"holders"}
var list_of_flags_for_lock = []string{"lock"}
var list_of_flags_for_watch = []string{"watch"}
var list_of_flags_for_tail = []string{"tail"}
var list_of_flags_for_process = []string{"process", "proc"}
var list_of_flags_for_android = []string{"android"}
var list_of_flags_for_agents = []string{"agents"}
var list_of_flags_for_session = []string{"session"}
var list_of_flags_for_devices = []string{"devices"}
var list_of_flags_for_gateway = []string{"gateway"}
var list_of_flags_for_priv = []string{"priv"}
var list_of_flags_for_shell = []string{"shell"}
var list_fo_flags_for_help = []string{"?", "/?", "-?", "--help", "help", "h", "/help"}
var list_fo_flags_for_short_help = []string{"?", "/?", "-?", "--help"}
var list_fo_flags_for_full_help = []string{"help", "h", "/help"}
var list_of_flags_for_all = append(append(append(append(append(append(append(append(append(append(append(append(append(append(append(append(append(append(append(append(append(append(append(append(append(append(append(append(append(append(append(append(append(append(append(append(append(append(append(append(append(append(append(append(append(append(append(append(append(append(append(append(append(append(append(append(append(append(append(append(append(append(append(append(append(append(append(append(append(append(list_of_flags_for_device, list_of_flags_for_folder...), list_of_flags_for_file...), list_of_flags_for_network...), list_of_flags_for_from...), list_of_flags_for_chain...), list_of_flags_for_hist...), list_of_flags_for_duplicates...), list_of_flags_for_compare...), list_of_flags_for_copy...), list_of_flags_for_fastcopy...), list_of_flags_for_synccopy...), list_of_flags_for_balanced...), list_of_flags_for_maxcopy...), list_of_flags_for_smartcopy...), list_of_flags_for_safecopy...), list_of_flags_for_check...), list_of_flags_for_wipe...), list_of_flags_for_fdsec...), list_of_flags_for_ui...), list_of_flags_for_dm...), list_of_flags_for_vd...), list_of_flags_for_backup...), list_of_flags_for_archive...), list_of_flags_for_offload...), list_of_flags_for_mirror...), list_of_flags_for_restore...), list_of_flags_for_rehash...), list_of_flags_for_list...), list_of_flags_for_select...), list_of_flags_for_sizes...), list_of_flags_for_hash...), list_of_flags_for_delete...), list_of_flags_for_move...), list_of_flags_for_undo...), list_of_flags_for_replace_text...), list_of_flags_for_text_info...), list_of_flags_for_read_text...), list_of_flags_for_write_text...), list_of_flags_for_find_text...), list_of_flags_for_data...), list_of_flags_for_wait...), list_of_flags_for_probe...), list_of_flags_for_ping...), list_of_flags_for_query...), list_of_flags_for_apply...), list_of_flags_for_receipt...), list_of_flags_for_vm...), list_of_flags_for_mkdir...), list_of_flags_for_attrib...), list_of_flags_for_touch...), list_of_flags_for_assistant...), list_of_flags_for_holders...), list_of_flags_for_process...), list_of_flags_for_android...), list_of_flags_for_link...), list_of_flags_for_unblock...), list_of_flags_for_run...), list_of_flags_for_prune...), list_of_flags_for_fetch...), list_of_flags_for_lock...), list_of_flags_for_split...), list_of_flags_for_combine...), list_of_flags_for_eject...), list_of_flags_for_power...), list_of_flags_for_agents...), list_of_flags_for_session...), list_of_flags_for_devices...), list_of_flags_for_gateway...), list_of_flags_for_priv...), list_of_flags_for_shell...)

func contains(slice []string, item string) bool {
	for _, s := range slice {
		if s == item {
			return true
		}
	}
	return false
}

// handleFastCopyCommand handles the fastcopy command with optimized performance
func handleFastCopyCommand(sourcePath, targetPath string) error {
	return FastCopy(sourcePath, targetPath)
}

// handleSyncCopyCommand handles the synccopy command with synchronized I/O
func handleSyncCopyCommand(sourcePath, targetPath string) error {
	return FastCopySync(sourcePath, targetPath)
}

// handleBalancedCopyCommand handles the balanced copy command optimized for HDD-to-HDD
func handleBalancedCopyCommand(sourcePath, targetPath string) error {
	return FastCopyBalanced(sourcePath, targetPath)
}

// handleMaxCopyCommand handles the maxcopy command with maximum CPU utilization
func handleMaxCopyCommand(sourcePath, targetPath string) error {
	return FastCopyMax(sourcePath, targetPath)
}

// handleAutoCopyCommand provides simple copy with automatic optimization (user-friendly)
func handleAutoCopyCommand(sourcePath, targetPath string) error {
	if err := refuseCopyPaths("copy", sourcePath, targetPath); err != nil {
		return err
	}
	if isTurboMode() {
		cfg := NewMaxPerformanceConfig()
		cfg.MaxConcurrentFiles = workersForPaths(WorkloadCPURead, sourcePath, targetPath)
		cfg.MaxBufferSize = copyBufferCap()
		return copyWithSafeFallback("copy", sourcePath, targetPath, cfg)
	}
	if isBackgroundMode() {
		cfg := NewSafeConfig()
		cfg.MaxConcurrentFiles = 1
		cfg.MaxBufferSize = copyBufferCap()
		return copyWithSafeFallback("copy", sourcePath, targetPath, cfg)
	}
	if benchWantsFeedback() {
		cfg := applyBenchCopyConfig(NewFastCopyConfig())
		return copyWithSafeFallback("copy", sourcePath, targetPath, cfg)
	}
	// Perform silent advanced strategy analysis
	analysis, err := AnalyzeCopyStrategyQuiet(sourcePath, targetPath)
	if err != nil {
		// Fallback to basic smart copy if advanced analysis fails
		notef("🔄 Starting intelligent copy...\n")
		return handleSmartCopyCommand(sourcePath, targetPath)
	}

	// Execute optimal strategy with minimal output
	notef("🔄 Starting copy with auto-optimization (%s)...\n", analysis.StrategyName)
	return ExecuteSelectedStrategy(analysis, sourcePath, targetPath)
}

// handleSmartCopyCommand analyzes drives and selects optimal copy strategy
func handleSmartCopyCommand(sourcePath, targetPath string) error {
	// Perform advanced strategy analysis with drive detection
	analysis, err := AnalyzeCopyStrategyAdvanced(sourcePath, targetPath)
	if err != nil {
		return fmt.Errorf("failed to analyze copy strategy: %v", err)
	}

	// Execute selected strategy
	return ExecuteSelectedStrategy(analysis, sourcePath, targetPath)
}

func ShowLastHistory(count int) error {
	historyFile, perr := historyFilePath()
	if perr != nil {
		fmt.Printf("Error locating history: %v\n", perr)
		return perr
	}

	history, err := readMergedHistory(historyFile)
	if err != nil {
		fmt.Printf("Error reading history: %v\n", err)
		return err
	}

	if len(history) == 0 {
		if _, err := os.Stat(historyFile); os.IsNotExist(err) {
			fmt.Println("No history found")
			return nil
		}
		fmt.Println("No history entries found")
		return nil
	}

	start := len(history) - count
	if start < 0 {
		start = 0
	}

	fmt.Printf("Last %d history entries:\n\n", len(history)-start)

	for i, entry := range history[start:] {
		num := start + i + 1
		status := "✓"
		if !entry.Success {
			status = "✗"
		}
		if entry.Verdict != "" {
			if entry.ExitCode != 0 && entry.Reason != "" {
				status = fmt.Sprintf("%s (exit %d, %s, %s)", status, entry.ExitCode, entry.Verdict, entry.Reason)
			} else {
				status = fmt.Sprintf("%s (exit %d, %s)", status, entry.ExitCode, entry.Verdict)
			}
		}

		timeStr := entry.Timestamp.Format("15:04:05")

		// Use full command if available, otherwise reconstruct from parts
		var cmdDisplay string
		if entry.FullCommand != "" {
			cmdDisplay = entry.FullCommand
			// Remove "filedo" prefix if present
			if strings.HasPrefix(cmdDisplay, "filedo ") {
				cmdDisplay = cmdDisplay[7:]
			}
			if strings.HasPrefix(cmdDisplay, "filedo.exe ") {
				cmdDisplay = cmdDisplay[11:]
			}
			if strings.HasPrefix(cmdDisplay, "./filedo.exe ") {
				cmdDisplay = cmdDisplay[13:]
			}
		} else {
			// Fallback to old reconstruction method
			cmd := entry.Command
			if entry.Target != "" {
				cmd += " " + entry.Target
			}
			if entry.Operation != "" && entry.Operation != "info" {
				cmd += " " + entry.Operation
			}

			if params, ok := entry.Parameters["args"].([]interface{}); ok && len(params) > 2 {
				for _, p := range params[2:] {
					if str, ok := p.(string); ok && str != "hist" && str != "history" {
						cmd += " " + str
					}
				}
			}

			// Fallback for empty commands - try to reconstruct from args
			if cmd == "" && entry.Parameters != nil {
				if params, ok := entry.Parameters["args"].([]interface{}); ok && len(params) > 0 {
					var parts []string
					for _, p := range params {
						if str, ok := p.(string); ok && str != "hist" && str != "history" {
							parts = append(parts, str)
						}
					}
					cmd = strings.Join(parts, " ")
				}
			}
			cmdDisplay = cmd
		}

		durDisplay := entry.Duration
		if durDisplay == "" && entry.ElapsedMs > 0 {
			durDisplay = formatHistoryDuration(time.Duration(entry.ElapsedMs) * time.Millisecond)
		}
		fmt.Printf("[%d] %s %s %s (%s)\n", num, status, timeStr, cmdDisplay, durDisplay)

		if !entry.Success && entry.ErrorMsg != "" {
			fmt.Printf("    Error: %s\n", entry.ErrorMsg)
		}

		summary := entry.ResultSummary
		if summary == "" {
			summary = summarizeHistoryResults(entry.Results)
		}
		if summary != "" {
			fmt.Printf("    %s\n", summary)
		}
		if len(entry.Artifacts) > 0 {
			roles := make([]string, 0, len(entry.Artifacts))
			for k := range entry.Artifacts {
				roles = append(roles, k)
			}
			sort.Strings(roles)
			parts := make([]string, 0, len(roles))
			for _, role := range roles {
				parts = append(parts, fmt.Sprintf("%s=%s", role, entry.Artifacts[role]))
			}
			fmt.Printf("    Artifacts: %s\n", strings.Join(parts, ", "))
		}
		if entry.Undo != nil && entry.Undo.Available && entry.Undo.RunID > 0 {
			if entry.Undo.Command != "" {
				fmt.Printf("    Undo: #%d (%s)\n", entry.Undo.RunID, entry.Undo.Command)
			} else {
				fmt.Printf("    Undo: #%d\n", entry.Undo.RunID)
			}
		}
		if entry.DetailFile != "" {
			fmt.Printf("    Detail file: %s\n", entry.DetailFile)
		}
		if entry.Host != "" {
			fmt.Printf("    Host: %s\n", entry.Host)
		}
		if entry.Origin != "" {
			fmt.Printf("    Origin: %s\n", entry.Origin)
		}

		if i < len(history[start:])-1 {
			fmt.Println()
		}
	}
	return nil
}

func main() {
	if len(os.Args) == 2 && os.Args[1] == mcpSpareWord && !becomeMcpCall() {
		os.Exit(0)
	}
	if len(os.Args) == 2 && os.Args[1] == engineSpareWord && !becomeEngineCall() {
		os.Exit(0)
	}
	start_time = time.Now()
	if code, refused := refuseTooLittleMemory(os.Args[1:]); refused {
		os.Exit(code)
	}
	callstat.Begin("filedo", version, os.Args[1:], catalogWord) // off unless this PC switched it on (FILEDO-1156)
	defer func() { callstat.Finish(globalExitCode) }()
	early := callstat.Start("early")
	rememberCredentialValues(os.Args[1:])

	// Default GC target for one-shot processes, spares, children, and background runs;
	// resident sessions (mcp, engine serve) switch to sessionGCPercent while active.
	debug.SetGCPercent(savingGCPercent)
	runtime.GOMAXPROCS(0) // Use all available CPUs

	// Initialize global interrupt handler first
	globalInterruptHandler = NewInterruptHandler()

	// The internal steps of a virtual-disk mount (the block server and the
	// elevated initiator step) are not runs: no banner, no history, no events.
	if isVdInternal(os.Args) {
		os.Exit(vdInternalMain(os.Args[2:]))
	}
	// The supervisor of a detached run (run_supervisor_windows.go) is internal too.
	if isRunInternal(os.Args) {
		os.Exit(runInternalMain(os.Args[3:]))
	}
	// The per-user resident agent session host (session_host_windows.go) is internal too.
	if isSessionHostInternal(os.Args) {
		os.Exit(sessionHostInternalMain(os.Args[3:]))
	}
	// And so is the resident MCP gateway host (gateway_host_windows.go).
	if isGatewayHostInternal(os.Args) {
		os.Exit(gatewayHostInternalMain(os.Args[3:]))
	}
	// The framed binary SSH transfer helper (remote_xfer_proto_windows.go) owns
	// binary stdin and stdout: no banner, no history, no events.
	if isXferInternal(os.Args) {
		os.Exit(xferInternalMain())
	}
	// The MCP server for agent programs (mcp_server.go) owns stdin and stdout: not a run either. Only the bare
	// word, so a folder of this name stays reachable as `.\mcp` or `mcp info`.
	if code, handled := mcpVerbMain(os.Args[1:]); handled {
		os.Exit(code)
	}
	if code, handled := engineVerbMain(os.Args[1:]); handled {
		os.Exit(code)
	}
	// The developer strategy bench (strategy_bench.go) is not a verb either.
	if len(os.Args) > 1 && os.Args[1] == strategyBenchWord {
		os.Exit(strategyBenchMain(os.Args[2:], globalInterruptHandler))
	}
	deferFirstGC() // from here on the process answers one call
	loadBenchStrategyKnobs()

	// `can` and `copies` (FILEDO-0950) are questions about FileDO itself, not runs: one short answer,
	// no banner, no history, and - like any finder - they write no install record.
	if code, handled := probeVerbMain(os.Args[1:]); handled {
		exitMeasured(code)
	}

	// SIBLING-INVOCATION rule 1 (FILEDO-0567): the first start of a copy, or of a Store build with
	// its execution alias, leaves the per-user install record other programs of the owner read.
	// One registry read when nothing changes; never fails a start; skipped for the `commands` probe.
	early()
	ended := callstat.Start("sibling-record")
	ensureSiblingRecord(os.Args[1:], housekeepingTurnDue(os.Args[1:], statedir.Dir, time.Now()))
	ended()

	// An app command (APP-COMMANDS 0.1, appcmd.go) decides its role before
	// anything else loads: the running window program does the work, this
	// process only carries the command and exits with the answer's code. Its
	// verbs win over a path probe; every other first word goes on below.
	table := callstat.Start("command-table")
	appLine := appCommandLine(os.Args[1:])
	if rmModes, rmFiltered, rmErr := checkAppCommandRunModes(appLine); true {
		if e, rest := appCommandOf(rmFiltered); e != nil {
			if rmErr == nil && !rmModes.IsDefault() {
				rmErr = validateRunModes(e.Name, rmModes)
			}
			if rmErr != nil {
				asJSON, message := wantsJSON(rest), rmErr.Error()
				if !asJSON {
					message = "Error: " + message
				}
				exitMeasured(printAppCmdResponse(appCmdResponse{
					RequestID: newRequestID(), Command: e.Name, Status: "refused", ExitCode: 10,
					Reason: reasonBadArgument, Message: message,
				}, asJSON))
			}
			table()
			if handled, code := tryAppCommandHelp(e, rest); handled {
				exitMeasured(code)
			}
			exitAppCommand(e, rest)
		}
	}
	if e, rest := appCommandOf(appLine); e != nil {
		table()
		exitAppCommand(e, rest)
	}

	table()

	ended = callstat.Start("flags")
	rawArgs := os.Args
	args, eventsPath, stopFilePath, noUI, pause, jsonMode, jsonErr := extractGlobalFlags(rawArgs)
	args, idErr := extractRunIdentityFlags(args)
	if jsonErr == nil {
		jsonErr = idErr
	}
	var rmErr error
	if len(args) > 1 {
		var filteredTail []string
		var parsedModes RunModes
		filteredTail, parsedModes, rmErr = extractRunModeFlags(args[1:])
		if rmErr == nil {
			pendingRunModes = parsedModes
			args = append([]string{args[0]}, filteredTail...)
		}
	} else {
		pendingRunModes = RunModes{}
	}
	// A --jsonl stream of watch or tail owns stdout the way --json does.
	jsonOutputMode = jsonMode || (len(args) > 1 && wantsStreamJSONL(args[1:]))
	if jsonOutputMode {
		// Machine-readable mode owns stdout: one JSON line and nothing else,
		// and never holds the console for --pause (FILEDO-0297).
		pause = false
		jsonAnswerOut = os.Stdout
		jsonAnswerErr = os.Stderr
		if devNull, derr := os.OpenFile(os.DevNull, os.O_WRONLY, 0); derr == nil {
			origOut, origErr := os.Stdout, os.Stderr
			os.Stdout = devNull
			os.Stderr = devNull
			defer func() {
				os.Stdout = origOut
				os.Stderr = origErr
				_ = devNull.Close()
			}()
		}
	}
	pauseOnExit = pause
	ended()

	// Use the same filtered words as dispatch. Sweep notices must stay off JSON
	// stdout, and recovery must finish before this run creates its own card.
	tidyUp(args[min(1, len(args)):])

	// A document for a program (`--json`, FILEDO-0297; `vd status json`, SP-0063 8.1;
	// `<drive> info json`, FILEDO-0295) is the whole of stdout: no banner before it
	// and no finish line after it.
	machineOutput := jsonOutputMode || vdMachineOutput(rawArgs) || driveInfoMachineOutput(rawArgs)
	machineOutputMode = machineOutput

	// Startup banner (ABOUT-PAGE 1.1 rule 6: author name and site, no e-mail).
	hi_message := "\n" + start_time.Format("2006-01-02 15:04:05") + " FileDO " + version + " - Author: Serhii Zhyhunenko - https://sza.od.ua\n"
	if !machineOutput && !quietMode {
		fmt.Print(hi_message)
	}

	// Registered first, so it runs last: --pause holds the window open after
	// the finish line, not before it.
	defer holdConsoleIfAsked()

	// Ensure bue_message is always printed. Panic recovery is registered after
	// finishRun below so it records Not proven before the result is emitted.
	finishSaid := false
	sayFinish := func() {
		if machineOutput || quietMode || finishSaid {
			return
		}
		finishSaid = true
		bue_message := "\n Finish:" + time.Now().Format("2006-01-02 15:04:05") + ", Duration: " + formatDurationDetailed(time.Since(start_time)) + "\n"
		fmt.Print(bue_message)
	}
	defer sayFinish()

	if eventsPath != "" {
		em, err := InitEventManager(eventsPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Warning: failed to initialize events channel: %v\n", err)
		} else {
			defer em.Close()
		}
	}

	if stopFilePath != "" {
		machineStopChannel = true
		globalInterruptHandler.WatchStopFile(stopFilePath)
	}
	// A run with an events file leaves a run card (FILEDO-0415); one started
	// without a stop file gets its own in the state folder, so `job stop --id`
	// can reach it.
	ended = callstat.Start("run-card")
	prepareRunCard(eventsPath, stopFilePath)
	ended()

	// Initialize history logger. The deferred func flushes the history entry
	// and only then honours a nonzero exit code - os.Exit skips defers,
	// so the ordering is deliberate.
	ended = callstat.Start("history-open")
	historyLogger := NewHistoryLogger(args)
	ended()
	activeHistoryLogger = historyLogger
	defer func() {
		activeHistoryLogger = nil
		ended := callstat.Start("history")
		historyLogger.Finish()
		ended()
		callstat.Exiting()
		if globalEventManager != nil {
			globalEventManager.Close()
		}
		// os.Exit skips every remaining defer, so the window has to be held
		// here rather than in the deferred call registered above; so is the finish line.
		if globalExitCode != 0 {
			sayFinish()
			callstat.Finish(globalExitCode) // the wait of --pause is not the call's
			holdConsoleIfAsked()
			os.Exit(globalExitCode)
		}
	}()

	// Registered after the history flush, so it runs before it: the `result`
	// event has to be on disk while the events file is still open, and the
	// exit code has to be decided before the deferred os.Exit reads it.
	// finishRun is the only writer of both (outcome.go).
	defer func() {
		defer callstat.Start("finish")()
		finishRun()
	}()
	defer recoverRunPanic()

	if jsonErr != nil {
		beginRun(runActs, "unknown", "", rawArgs[1:])
		reportRunError(jsonErr, historyLogger)
		return
	}
	if rmErr != nil {
		beginRun(runActs, "unknown", "", rawArgs[1:])
		reportRunError(rmErr, historyLogger)
		return
	}

	if len(args) < 2 {
		if !pendingRunModes.IsDefault() {
			if err := validateRunModes("filedo", pendingRunModes); err != nil {
				beginRun(runActs, "filedo", "", rawArgs[1:])
				reportRunError(err, historyLogger)
				return
			}
		}
		if jsonOutputMode {
			_ = refuseUnsupportedJSON("filedo", rawArgs[1:], "no operation given; run filedo commands --json to list commands and operations")
			return
		}
		fmt.Println(shortUsage)
		if !noUI && os.Getenv("FILEDO_NO_UI") != "1" {
			if err := launchUI(); err != nil {
				fmt.Printf("\nGUI is available as filedo_win.exe (download from https://github.com/SerZhyAle/FileDO/releases)\n")
			}
		}
		return
	}

	// The one dispatch, shared with the batch path (dispatch.go, CLI-30).
	defer callstat.Start("operation")()
	defer heldNotices.hold()()
	dispatchLine(args[1:], historyLogger, false)
}

// exitAppCommand runs an app command as the operation of this call and ends the process.
func exitAppCommand(e *appCmdEntry, rest []string) {
	ended := callstat.Start("operation")
	tell := heldNotices.hold()
	code := appCommandMain(e, rest)
	tell()
	ended()
	callstat.Exiting()
	exitMeasured(code)
}

// catalogWord reports whether the command catalog spells w exactly so, as the byte scan `"w"` of
// command-help.json did. The statistics record no other word: it could be a name or a password.
// A word without a double quote is answered from catalogWordList by binary search (FILEDO-1683). A
// word with one keeps the scan: its match may run across two texts of the catalogue.
func catalogWord(w string) bool {
	if strings.Contains(w, `"`) {
		return bytes.Contains(commandHelpCatalogBytes(), []byte(`"`+w+`"`))
	}
	i := sort.SearchStrings(catalogWordList, w)
	return i < len(catalogWordList) && catalogWordList[i] == w
}

// exitMeasured ends the process after writing its statistics line, when the mode is on.
func exitMeasured(code int) {
	callstat.Finish(code)
	os.Exit(code)
}
