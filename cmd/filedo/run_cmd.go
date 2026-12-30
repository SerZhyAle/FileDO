//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"filedo/coordlock"
	"filedo/fsx"
	"filedo/sandbox"
	"filedo/supervise"
)

// Supervised run of a long command (FILEDO-1077):
//
//	filedo run [--timeout <dur>] [--silence-timeout <dur>] [--log <path>] [--err-log <path>] [--max-log-bytes <size>]
//	           [--tail <N>] [--max-errors <N>] [--error-pattern <regex>]... [--cwd <dir>]
//	           [--keep-descendants] [--echo] [--detach|-d|--detached] [--lock <file> [--lock-wait <dur>] [--lock-reason <text>]]
//	           [--sandbox <none|light|strict|vm> [--sandbox-ro <path>].. [--sandbox-rw <path>].. [--sandbox-net]
//	           [--sandbox-max-memory <size>] [--sandbox-max-processes <N>] [--sandbox-cpu <1-100>]]
//	           [--json] [nohist] -- <program> [args...]
//	filedo run status <id> | wait <id> [--timeout <dur>] | cancel|stop <id> | list [--running] [--limit <N>]
//
// The engine and the detached store are the supervise package; this file is the words and the answer.

type runVerbOptions struct {
	action  string // start, status, wait, cancel, list
	id      int
	detach  bool
	echo    bool
	running bool
	limit   int
	wait    time.Duration
	cfg     supervise.Config

	// The coordination lock held around a foreground run (FILEDO-1250).
	lockPath   string
	lockReason string
	lockWait   time.Duration
}

func parseRunArgs(args []string) (runVerbOptions, error) {
	o := runVerbOptions{action: "start"}
	var positionals []string
	given := map[string]bool{}
	i := 0
	for ; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			i++
			break
		}
		if isNoHistToken(a) {
			continue
		}
		if !strings.HasPrefix(a, "-") {
			if o.action == "start" && len(given) == 0 {
				switch w := strings.ToLower(a); w {
				case "status", "wait", "cancel", "stop", "list":
					if w == "stop" {
						w = "cancel"
					}
					o.action = w
					continue
				}
			}
			if o.action == "start" {
				break // the program and its own arguments
			}
			positionals = append(positionals, a)
			continue
		}
		key, val, inline := splitFlagToken(a)
		key = strings.ToLower(key)
		switch key {
		case "--detach", "-d", "--detached", "--running", "--keep-descendants", "--echo", "--sandbox-net":
			if inline {
				return o, exitClassf(10, "%s does not take a value", key)
			}
			switch key {
			case "--running":
				o.running = true
			case "--keep-descendants":
				o.cfg.KeepDescendants = true
			case "--echo":
				o.echo = true
			case "--sandbox-net":
				o.cfg.Sandbox.AllowNetwork = true
			default:
				key, o.detach = "--detach", true
			}
			given[key] = true
			continue
		case "--timeout", "--silence-timeout", "--log", "--err-log", "--max-log-bytes", "--tail", "--max-errors", "--error-pattern", "--cwd", "--limit", "--lock", "--lock-wait", "--lock-reason":
		case "--sandbox", "--sandbox-ro", "--sandbox-rw", "--sandbox-max-memory", "--sandbox-max-processes", "--sandbox-cpu":
		default:
			return o, exitClassf(10, "unknown option %q for run (the program's own options go after --)", a)
		}
		if !inline {
			if i+1 >= len(args) || args[i+1] == "--" {
				return o, exitClassf(10, "%s requires a value", key)
			}
			i++
			val = args[i]
		}
		if strings.TrimSpace(val) == "" {
			return o, exitClassf(10, "%s requires a value", key)
		}
		given[key] = true
		var err error
		switch key {
		case "--timeout":
			o.cfg.Timeout, err = parseGuardDuration(val)
			o.wait = o.cfg.Timeout
		case "--silence-timeout":
			o.cfg.SilenceTimeout, err = parseGuardDuration(val)
		case "--max-log-bytes":
			o.cfg.MaxLogBytes, err = parseGuardBytes(val)
		case "--log":
			o.cfg.LogPath = val
		case "--err-log":
			o.cfg.ErrLogPath = val
		case "--cwd":
			o.cfg.Dir = val
		case "--lock":
			o.lockPath = val
		case "--lock-wait":
			o.lockWait, err = parseGuardDuration(val)
		case "--lock-reason":
			o.lockReason = val
		case "--error-pattern":
			_, err = regexp.Compile(val)
			o.cfg.ErrorPatterns = append(o.cfg.ErrorPatterns, val)
		case "--tail", "--max-errors", "--limit":
			n, perr := strconv.Atoi(val)
			if perr != nil || n <= 0 {
				return o, exitClassf(10, "%s expects a positive whole number, not %q", key, val)
			}
			switch key {
			case "--tail":
				o.cfg.TailLines = n
			case "--max-errors":
				o.cfg.MaxErrorLines = n
			default:
				o.limit = n
			}
		}
		if err != nil {
			return o, exitClassf(10, "invalid %s value: %v", key, err)
		}
		if err := setRunSandboxFlag(&o.cfg.Sandbox, key, val); err != nil {
			return o, err
		}
	}
	rest := args[i:]

	allowed := map[string][]string{"status": nil, "cancel": nil, "wait": {"--timeout"}, "list": {"--running", "--limit"}}
	if o.action == "start" {
		if given["--running"] || given["--limit"] {
			return o, exitClassf(10, "--running and --limit go with run list")
		}
		if len(rest) == 0 || strings.TrimSpace(rest[0]) == "" {
			return o, exitClassf(10, "run needs -- and then the program, as in: filedo run -- go test ./...")
		}
		if o.lockPath == "" && (given["--lock-wait"] || given["--lock-reason"]) {
			return o, exitClassf(10, "--lock-wait and --lock-reason go with --lock")
		}
		if o.lockPath != "" && o.detach {
			return o, exitClassf(10, "run: --lock does not go with --detach")
		}
		if o.echo && o.detach {
			return o, exitClassf(10, "run: --echo does not go with --detach")
		}
		if sameLogFile(o.cfg.LogPath, o.cfg.ErrLogPath) {
			return o, exitClassf(10, "--log and --err-log name the same file")
		}
		if err := checkRunSandbox(&o, given); err != nil {
			return o, err
		}
		o.cfg.Program, o.cfg.Args = rest[0], rest[1:]
		return o, nil
	}
	for flag := range given {
		if !contains(allowed[o.action], flag) {
			return o, exitClassf(10, "run %s does not take %s", o.action, flag)
		}
	}
	for _, r := range rest {
		if !isNoHistToken(r) {
			positionals = append(positionals, r)
		}
	}
	if o.action == "list" {
		if len(positionals) != 0 {
			return o, exitClassf(10, "run list takes no run number")
		}
		return o, nil
	}
	if len(positionals) != 1 {
		return o, exitClassf(10, "run %s takes one run number", o.action)
	}
	id, err := strconv.Atoi(positionals[0])
	if err != nil || id <= 0 {
		return o, exitClassf(10, "run %s: %q is not a run number", o.action, positionals[0])
	}
	o.id = id
	return o, nil
}

// sameLogFile reports that both logs would be one file, by name or, when they exist, by identity.
func sameLogFile(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	absA, errA := filepath.Abs(a)
	absB, errB := filepath.Abs(b)
	if errA == nil && errB == nil && strings.EqualFold(absA, absB) {
		return true
	}
	infoA, errA := os.Stat(a)
	infoB, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(infoA, infoB)
}

func handleRunCommand(args []string, hl *HistoryLogger) error {
	opts, err := parseRunArgs(args)
	if err != nil {
		usageFailure("run", append([]string{"run"}, args...), "%v", err)
		return err
	}
	target := opts.cfg.Program
	if opts.id > 0 {
		target = strconv.Itoa(opts.id)
	}
	hl.SetCommand("run", target, opts.action)
	beginRun(runActs, "run", target, append([]string{"run"}, args...))
	if isDryRun() {
		return &jsonRefusalError{code: 10, reason: reasonBadArgument,
			err: errors.New("--dry-run does not apply to run: the program cannot be previewed")}
	}
	if perr := refusePlanOutUnsupported("run"); perr != nil {
		return perr
	}
	restoreModes, rmErr := applyPendingRunModes("run")
	if rmErr != nil {
		return rmErr
	}
	defer restoreModes()
	runStep("run", "Supervised run: "+opts.action)

	ctx := inspectContext()
	switch opts.action {
	case "start":
		if err := runSandboxRefusal(opts.cfg.Sandbox); err != nil {
			return err
		}
		if opts.detach {
			return startDetachedRun(opts.cfg)
		}
		if opts.lockPath != "" {
			return runUnderLock(ctx, opts)
		}
		return runForeground(ctx, opts.cfg, opts.echo)
	case "list":
		return listSupervisedRuns(opts)
	}

	var rec supervise.Record
	switch opts.action {
	case "status":
		rec, err = supervise.LoadRun(opts.id)
	case "cancel":
		rec, err = supervise.CancelRun(ctx, opts.id)
	case "wait":
		waitCtx := ctx
		if opts.wait > 0 {
			var done context.CancelFunc
			waitCtx, done = context.WithTimeout(ctx, opts.wait)
			defer done()
		}
		rec, err = supervise.WaitRun(waitCtx, opts.id)
	}
	switch {
	case err != nil && ctx.Err() != nil:
		recordContainerStop()
		return fmt.Errorf("%w: run %d goes on; use run cancel %d to stop it", errRunStopped, opts.id, opts.id)
	case errors.Is(err, context.DeadlineExceeded):
		answerRunRecord(rec)
		return &jsonRefusalError{code: 2, reason: reasonTimeout,
			err: fmt.Errorf("run %d is still running after %s", opts.id, opts.wait)}
	case errors.Is(err, supervise.ErrUnknownRun):
		return exitClassf(11, "there is no run %d", opts.id)
	case err != nil:
		return err
	}
	answerRunRecord(rec)
	if opts.action != "wait" {
		return nil
	}
	if rec.Result == nil {
		return recordedDefect("run-failed", fmt.Sprintf("run %d: %s", rec.ID, rec.Error), nil)
	}
	switch rec.Status {
	case supervise.StatusDidNotStart:
		if recorded := errors.New(rec.Error); sandboxTierUnavailable(rec.Status, recorded) {
			return sandboxUnavailableError(recorded)
		}
		return exitClassf(11, "run %d did not start: %s", rec.ID, rec.Error)
	case supervise.StatusCancelled:
		recordContainerStop()
		return fmt.Errorf("%w: run %d was cancelled", errRunStopped, rec.ID)
	}
	return runVerdict(*rec.Result, rec.Error)
}

// runVerdict turns how the program ended into the verb's error.
func runVerdict(res supervise.Result, runErr string) error {
	var message string
	switch res.Status {
	case supervise.StatusPassed:
		if runErr != "" {
			return errors.New(runErr)
		}
		return nil
	case supervise.StatusFailed:
		message = fmt.Sprintf("the program failed with exit code %d", res.ExitCode)
	case supervise.StatusTimedOut:
		message = "the program was stopped at the time limit"
	case supervise.StatusWentSilent:
		message = "the program was stopped after printing nothing for the silence limit"
	default:
		return fmt.Errorf("run ended as %s", res.Status)
	}
	return recordedDefect("run-"+string(res.Status), message, map[string]interface{}{"logPath": res.LogPath})
}

// foregroundLog names a log in the run store for a foreground run without --log; retention removes it by age.
func foregroundLog() (string, error) {
	dir, err := supervise.RunsDir()
	if err != nil {
		return "", err
	}
	_ = supervise.PruneExpired(dir, supervise.Retention, time.Now()) // housekeeping never blocks a start
	return filepath.Join(dir, fmt.Sprintf("%s%d-%d.log", supervise.ForegroundLogPrefix, time.Now().UnixNano(), os.Getpid())), nil
}

func runForeground(ctx context.Context, cfg supervise.Config, echo bool) error {
	if cfg.LogPath == "" {
		path, err := foregroundLog()
		if err != nil {
			return err
		}
		cfg.LogPath = path
	} else if abs, err := filepath.Abs(cfg.LogPath); err == nil {
		cfg.LogPath = abs
	}
	if cfg.ErrLogPath != "" {
		if abs, err := filepath.Abs(cfg.ErrLogPath); err == nil {
			cfg.ErrLogPath = abs
		}
	}
	if echo {
		if jsonOutputMode {
			cfg.EchoStdout = jsonAnswerErr
			cfg.EchoStderr = jsonAnswerErr
		} else {
			cfg.EchoStdout = os.Stdout
			if cfg.ErrLogPath != "" {
				cfg.EchoStderr = os.Stderr
			}
		}
	}
	res, err := supervise.Run(ctx, cfg)
	runSetData(runResultData(res))
	if !jsonOutputMode {
		printRunResult(res, echo)
	}
	switch {
	case sandboxTierUnavailable(res.Status, err):
		return sandboxUnavailableError(err)
	case errors.Is(err, fs.ErrPermission):
		return exitClassf(12, "%v", err)
	case errors.Is(err, supervise.ErrDidNotStart):
		return exitClassf(11, "%v", err)
	case res.Status == supervise.StatusCancelled:
		recordContainerStop()
		return fmt.Errorf("%w: the program and everything it started were stopped", errRunStopped)
	case err != nil && res.Status == supervise.StatusDidNotStart:
		return err
	}
	runErr := ""
	if err != nil {
		runErr = err.Error()
	}
	return runVerdict(res, runErr)
}

// runUnderLock holds the coordination lock around the supervised run. This process owns the lock, so a killed
// filedo leaves a record the next taker reclaims; every other ending releases it here.
func runUnderLock(ctx context.Context, opts runVerbOptions) (err error) {
	if rerr := refuseRawDeviceOrAbs(opts.lockPath); rerr != nil {
		return rerr
	}
	path, err := filepath.Abs(fsx.Typed(opts.lockPath))
	if err != nil {
		return preRunError(fmt.Errorf("run: %q is not a path: %w", opts.lockPath, err))
	}
	rec, err := coordlock.Acquire(ctx, path, coordlock.Options{OwnerPID: os.Getpid(), Reason: opts.lockReason, Wait: opts.lockWait})
	switch {
	case errors.Is(err, context.Canceled):
		recordContainerStop()
		return fmt.Errorf("%w: stopped before the lock was taken; the program was not started", errRunStopped)
	case err != nil:
		return lockError(path, err)
	}
	defer func() {
		_, rerr := coordlock.Release(path, coordlock.Proof{Token: rec.Token})
		if rerr == nil {
			return
		}
		// The verdict of the program comes first; a lost or stuck lock is never silent.
		if err == nil {
			err = lockError(path, rerr)
		} else {
			fmt.Fprintf(os.Stderr, "run: the lock %s was not released: %v\n", path, rerr)
		}
	}()
	data := map[string]interface{}{"path": path}
	if from := rec.RecoveredFrom; from != nil {
		data["recoveredFrom"] = lockHolderData(from)
		if !jsonOutputMode {
			fmt.Println("Recovered a lock of an ended process: " + lockHolderLine(from, coordlock.OwnerGone))
		}
	}
	runData("lock", data)
	return runForeground(ctx, opts.cfg, opts.echo)
}

// checkRunProgram finds, before a detached start answers "running", what would make it not start at all.
func checkRunProgram(cfg supervise.Config) error {
	if cfg.Dir != "" {
		if info, err := os.Stat(cfg.Dir); err != nil || !info.IsDir() {
			return exitClassf(11, "did not start: %q is not a folder", cfg.Dir)
		}
	}
	program := cfg.Program
	if strings.ContainsAny(program, `\/`) && !filepath.IsAbs(program) && cfg.Dir != "" {
		program = filepath.Join(cfg.Dir, program)
	}
	if cfg.Sandbox.Tier == sandbox.TierVM && strings.EqualFold(filepath.Ext(program), ".ps1") {
		info, err := os.Stat(program)
		if err != nil || !info.Mode().IsRegular() {
			return exitClassf(11, "did not start: %q is not a script file", program)
		}
		return nil
	}
	if _, err := exec.LookPath(program); err != nil {
		return exitClassf(11, "did not start: %v", err)
	}
	return nil
}

func startDetachedRun(cfg supervise.Config) error {
	if err := checkRunProgram(cfg); err != nil {
		return err
	}
	rec, err := supervise.StartDetached(cfg)
	switch {
	case sandboxTierUnavailable(supervise.StatusDidNotStart, err):
		return recordSandboxRefusal(cfg.Sandbox.Tier, err)
	case errors.Is(err, fs.ErrPermission):
		return exitClassf(12, "%v", err)
	case errors.Is(err, supervise.ErrDidNotStart):
		return exitClassf(11, "%v", err)
	case err != nil:
		return err
	}
	runSetData(runRecordData(rec))
	if !jsonOutputMode {
		fmt.Printf("Run %d started\nLog: %s\n", rec.ID, rec.Config.LogPath)
		printErrLog(rec.Config.ErrLogPath)
	}
	return nil
}

func listSupervisedRuns(opts runVerbOptions) error {
	recs, err := supervise.ListRuns()
	if err != nil {
		return err
	}
	kept := []map[string]interface{}{}
	var shown []supervise.Record
	for _, rec := range recs {
		if !opts.running || rec.Status == supervise.StatusRunning {
			shown = append(shown, rec)
		}
	}
	if opts.limit > 0 && len(shown) > opts.limit {
		shown = shown[len(shown)-opts.limit:]
	}
	for _, rec := range shown {
		kept = append(kept, runRecordData(rec))
		if !jsonOutputMode {
			fmt.Printf("%d  %-13s %s  %s\n", rec.ID, rec.Status, rec.CreatedAt.Local().Format("2006-01-02 15:04:05"),
				strings.Join(append([]string{rec.Config.Program}, rec.Config.Args...), " "))
		}
	}
	if len(shown) == 0 && !jsonOutputMode {
		fmt.Println("No runs.")
	}
	runData("runs", kept)
	return nil
}

func runResultData(res supervise.Result) map[string]interface{} {
	data := map[string]interface{}{
		"status": string(res.Status), "exitCode": res.ExitCode, "durationMs": res.DurationMs, "cpuMs": res.CPUMs,
		"peakMemoryBytes": res.PeakMemoryBytes, "tail": res.Tail, "errors": res.Errors, "errorCount": res.ErrorCount,
		"logPath": res.LogPath, "logTruncated": res.LogTruncated, "killedCount": res.KilledCount,
		"killedDescendants": res.KilledDescendants,
	}
	if res.ErrLogPath != "" {
		data["errLogPath"] = res.ErrLogPath
	}
	addSandboxData(data, res)
	return data
}

func runRecordData(rec supervise.Record) map[string]interface{} {
	data := map[string]interface{}{"status": string(rec.Status), "logPath": rec.Config.LogPath}
	if rec.Result != nil {
		data = runResultData(*rec.Result)
	} else if rec.Config.ErrLogPath != "" {
		data["errLogPath"] = rec.Config.ErrLogPath
	}
	if rec.Result == nil && rec.Config.Sandbox.Tier.Active() {
		data["sandboxTier"] = string(rec.Config.Sandbox.Tier)
	}
	data["id"] = rec.ID
	data["program"] = rec.Config.Program
	if rec.Error != "" {
		data["error"] = rec.Error
	}
	return data
}

func answerRunRecord(rec supervise.Record) {
	runSetData(runRecordData(rec))
	if jsonOutputMode {
		return
	}
	fmt.Printf("Run %d: %s\n", rec.ID, rec.Status)
	if rec.Error != "" {
		fmt.Println(rec.Error)
	}
	if rec.Result != nil {
		printRunResult(*rec.Result, false)
		return
	}
	fmt.Printf("Log: %s\n", rec.Config.LogPath)
	printErrLog(rec.Config.ErrLogPath)
}

func printRunResult(res supervise.Result, echoed bool) {
	fmt.Printf("Status: %s, exit code %d, time %s, CPU %s, peak memory %s\n", res.Status, res.ExitCode,
		time.Duration(res.DurationMs)*time.Millisecond, time.Duration(res.CPUMs)*time.Millisecond, formatBytes(res.PeakMemoryBytes))
	if res.KilledDescendants {
		fmt.Printf("Stopped %d process(es) left in the tree\n", res.KilledCount)
	}
	if res.SandboxTier != "" {
		fmt.Printf("Sandbox: %s\n", res.SandboxTier)
	}
	if res.SandboxNote != "" {
		fmt.Println(res.SandboxNote)
	}
	if res.ErrorCount > 0 {
		fmt.Printf("Error lines: %d\n", res.ErrorCount)
		for _, e := range res.Errors {
			if e.Stream != "" {
				fmt.Printf("  %s %d: %s\n", e.Stream, e.Line, e.Text)
				continue
			}
			fmt.Printf("  %d: %s\n", e.Line, e.Text)
		}
	}
	if !echoed && len(res.Tail) > 0 {
		fmt.Println("Last lines:")
		for _, line := range res.Tail {
			fmt.Println("  " + line)
		}
	}
	truncated := ""
	if res.LogTruncated {
		truncated = " (truncated)"
	}
	fmt.Printf("Log: %s%s\n", res.LogPath, truncated)
	printErrLog(res.ErrLogPath)
}

func printErrLog(path string) {
	if path != "" {
		fmt.Printf("Error log: %s\n", path)
	}
}
