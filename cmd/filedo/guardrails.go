package main

// Uniform execution caps - FILEDO-0324.
//
// Three flags bound a run before and while it works, on the whole command line
// of every verb that can honour them (a batch line inherits the batch's own
// `--max-duration`, like the other cross-cutting flags of dispatch.go):
//
//	--max-files <N>		 mutating verbs: refuse up front when more than N files
//	                	 	 match (nothing is touched); read-only scans: stop cap.
//	--max-bytes <size>	 mutating verbs: refuse up front when the matched bytes
//	                	 	 exceed the cap. 50MB, 2GB or an exact byte count.
//	--max-duration <dur>	 a time budget. The run stops through the standard stop
//	                         path at the deadline, flushes what it proved, reports
//	                         the partial counts and ends "Not proven", exit 2.
//
// A cap on a verb that cannot honour it is refused, never ignored: a caller who
// bounded a run must never learn the bound was dropped. The capability table at
// the bottom of this file is the one place that says which verb takes what.

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"filedo/fsx"
)

// guardrailCaps is one command line's three caps; zero means "not asked for".
type guardrailCaps struct {
	MaxFiles    int64
	MaxBytes    int64
	MaxDuration time.Duration
}

func (c guardrailCaps) any() bool {
	return c.MaxFiles > 0 || c.MaxBytes > 0 || c.MaxDuration > 0
}

func (c guardrailCaps) scope() guardrailCaps {
	return guardrailCaps{MaxFiles: c.MaxFiles, MaxBytes: c.MaxBytes}
}

// parseGuardBytes reads a --max-bytes word: an exact byte count or a size with
// the same binary units parseSize takes (1KB = 1024), from bytes to tebibytes.
func parseGuardBytes(word string) (int64, error) {
	s := strings.TrimSpace(strings.ToLower(word))
	if s == "" {
		return 0, fmt.Errorf("no size in %q", word)
	}
	units := []struct {
		suffix string
		kib    float64
	}{
		{"tb", 1024 * 1024 * 1024 * 1024}, {"tib", 1024 * 1024 * 1024 * 1024},
		{"t", 1024 * 1024 * 1024 * 1024},
		{"gb", 1024 * 1024 * 1024}, {"gib", 1024 * 1024 * 1024},
		{"g", 1024 * 1024 * 1024},
		{"mb", 1024 * 1024}, {"mib", 1024 * 1024},
		{"m", 1024 * 1024},
		{"kb", 1024}, {"kib", 1024}, {"k", 1024},
		{"b", 1},
	}
	unit := 1.0
	for _, u := range units {
		if strings.HasSuffix(s, u.suffix) {
			s, unit = strings.TrimSpace(strings.TrimSuffix(s, u.suffix)), u.kib
			break
		}
	}
	if s == "" {
		return 0, fmt.Errorf("no number in %q", word)
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || v <= 0 || v != v || v > 9.2e18/1024 {
		return 0, fmt.Errorf("%q is not a positive size", word)
	}
	n := int64(v * unit)
	if n <= 0 {
		return 0, fmt.Errorf("%q is not a positive size", word)
	}
	return n, nil
}

// parseGuardDuration reads a --max-duration word: a Go duration (500ms, 30s,
// 1h30m) or a bare number of seconds, matching check's --max-seconds.
func parseGuardDuration(word string) (time.Duration, error) {
	s := strings.TrimSpace(strings.ToLower(word))
	if s == "" {
		return 0, fmt.Errorf("no duration in %q", word)
	}
	if d, err := time.ParseDuration(s); err == nil {
		if d <= 0 {
			return 0, fmt.Errorf("duration %q must be positive", word)
		}
		return d, nil
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || v <= 0 {
		return 0, fmt.Errorf("%q is not a duration (use 500ms, 30s, 5m, 1h30m or seconds)", word)
	}
	return time.Duration(v * float64(time.Second)), nil
}

// argsTargetPrune reports whether args invoke the prune verb (or its alias).
// For prune, --max-files is a retention count cap (like --max-size), not the
// uniform pre-flight abort guardrail, so extractGuardrailFlags leaves it for
// parsePruneArgs while still extracting --max-bytes and --max-duration.
func argsTargetPrune(args []string) bool {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			return false
		}
		if strings.HasPrefix(arg, "-") {
			key, _, hasEq := splitFlagToken(arg)
			if !hasEq && (key == "--max-files" || key == "-max-files" ||
				key == "--max-bytes" || key == "-max-bytes" ||
				key == "--max-duration" || key == "-max-duration") {
				i++
			}
			continue
		}
		return verbOf(arg) == "prune"
	}
	return false
}

// argsTargetSessionOutput reports whether args invoke `session output`, where
// --max-bytes is a byte-read cap rather than the uniform pre-flight guardrail.
func argsTargetSessionOutput(args []string) bool {
	seenSession := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			return false
		}
		if isNoHistToken(arg) {
			continue
		}
		if strings.HasPrefix(arg, "-") {
			key, _, hasEq := splitFlagToken(arg)
			if !hasEq && (key == "--max-files" || key == "-max-files" ||
				key == "--max-bytes" || key == "-max-bytes" ||
				key == "--max-duration" || key == "-max-duration") {
				i++
			}
			continue
		}
		if !seenSession {
			if verbOf(arg) != "session" {
				return false
			}
			seenSession = true
			continue
		}
		return strings.EqualFold(arg, "output")
	}
	return false
}

// extractGuardrailFlags strips the three cap words (with their values, inline
// `--flag=value` included) from args, stopping at `--`, and validates them.
func extractGuardrailFlags(args []string) (filtered []string, caps guardrailCaps, err error) {
	keepMaxFiles := argsTargetPrune(args)
	keepMaxBytes := argsTargetSessionOutput(args)
	filtered = make([]string, 0, len(args))
	endOpts := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if !endOpts && arg == "--" {
			endOpts = true
			filtered = append(filtered, arg)
			continue
		}
		if endOpts {
			filtered = append(filtered, arg)
			continue
		}
		key, inlineVal, hasEq := splitFlagToken(arg)
		take := func(parse func(string) (int64, error)) (int64, bool, error) {
			if hasEq {
				v := strings.TrimSpace(inlineVal)
				if v == "" {
					return 0, false, exitClassf(10, "%s requires a value", key)
				}
				n, perr := parse(v)
				if perr != nil {
					return 0, false, exitClassf(10, "invalid %s value: %v", key, perr)
				}
				return n, false, nil
			}
			if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" {
				return 0, false, exitClassf(10, "%s requires a value", key)
			}
			n, perr := parse(strings.TrimSpace(args[i+1]))
			if perr != nil {
				return 0, false, exitClassf(10, "invalid %s value: %v", key, perr)
			}
			return n, true, nil
		}
		switch key {
		case "--max-files", "-max-files":
			if keepMaxFiles {
				filtered = append(filtered, arg)
				if !hasEq && i+1 < len(args) {
					filtered = append(filtered, args[i+1])
					i++
				}
				continue
			}
			n, consumedNext, terr := take(func(w string) (int64, error) {
				n, perr := strconv.ParseInt(w, 10, 64)
				if perr != nil || n <= 0 {
					return 0, fmt.Errorf("%q is not a positive whole number of files", w)
				}
				return n, nil
			})
			if terr != nil {
				return nil, guardrailCaps{}, terr
			}
			if consumedNext {
				i++
			}
			caps.MaxFiles = n
			continue
		case "--max-bytes", "-max-bytes":
			if keepMaxBytes {
				filtered = append(filtered, arg)
				if !hasEq && i+1 < len(args) {
					filtered = append(filtered, args[i+1])
					i++
				}
				continue
			}
			n, consumedNext, terr := take(parseGuardBytes)
			if terr != nil {
				return nil, guardrailCaps{}, terr
			}
			if consumedNext {
				i++
			}
			caps.MaxBytes = n
			continue
		case "--max-duration", "-max-duration":
			word := ""
			if hasEq {
				word = strings.TrimSpace(inlineVal)
			} else if i+1 < len(args) {
				word = args[i+1]
			}
			if strings.TrimSpace(word) == "" {
				return nil, guardrailCaps{}, exitClassf(10, "%s requires a value", key)
			}
			d, perr := parseGuardDuration(word)
			if perr != nil {
				return nil, guardrailCaps{}, exitClassf(10, "invalid %s value: %v", key, perr)
			}
			caps.MaxDuration = d
			if !hasEq {
				i++
			}
			continue
		}
		filtered = append(filtered, arg)
	}
	return filtered, caps, nil
}

// pendingGuardrails are the caps of the command line being dispatched. A batch
// line inherits the outer batch's time budget, and only it: a line decides its
// own blast radius.
var pendingGuardrails guardrailCaps

// activeGuardrails returns the caps of the line being dispatched.
func activeGuardrails() guardrailCaps { return pendingGuardrails }

// guardBudgetState holds one armed --max-duration deadline. A nested dispatch
// (such as a batch line) inherits the active deadline unless it arms its own,
// and restores the previous state when it returns.
type guardBudgetState struct {
	deadline time.Time
	limit    time.Duration
	hit      *atomic.Bool
	ctx      context.Context
	cancel   context.CancelFunc
	timer    *time.Timer
}

var guardBudget *guardBudgetState

// armGuardBudget arms the deadline and a timer that cancels its context and
// marks it hit. The returned restore function stops the timer and restores
// the prior budget state.
func armGuardBudget(parent context.Context, d time.Duration) func() {
	if parent == nil {
		parent = context.Background()
	}
	prev := guardBudget
	// If an outer budget (e.g. a batch) is already armed and has an earlier
	// deadline, respect the tighter parent context too.
	if prev != nil && prev.ctx != nil {
		parent = guardBudgetContext(parent)
	}
	ctx, cancel := context.WithCancel(parent)
	hit := &atomic.Bool{}
	state := &guardBudgetState{
		deadline: time.Now().Add(d),
		limit:    d,
		hit:      hit,
		ctx:      ctx,
		cancel:   cancel,
	}
	state.timer = time.AfterFunc(d, func() {
		hit.Store(true)
		cancel()
	})
	guardBudget = state
	return func() {
		state.timer.Stop()
		cancel()
		guardBudget = prev
	}
}

// guardTimeBudgetExpired reports whether the active --max-duration deadline passed.
func guardTimeBudgetExpired() bool {
	return guardBudget != nil && guardBudget.hit.Load()
}

// guardTimeBudgetArmed reports whether a --max-duration deadline is running.
func guardTimeBudgetArmed() bool {
	return guardBudget != nil && guardBudget.limit > 0
}

// guardBudgetStop is the stop function a budget-honouring loop polls alongside
// the run's own stop: the standard stop path first, then the deadline.
func guardBudgetStop() func() bool {
	if !guardTimeBudgetArmed() {
		return runStopRequested
	}
	return func() bool { return runStopRequested() || guardTimeBudgetExpired() }
}

// guardBudgetContext returns parent cancelled at the --max-duration deadline,
// or parent unchanged when no budget is armed. Engines that already read a
// context mid-file take the stop this way, exactly like a Ctrl+C.
func guardBudgetContext(parent context.Context) context.Context {
	if parent == nil {
		parent = context.Background()
	}
	b := guardBudget
	if b == nil || b.limit <= 0 {
		return parent
	}
	ctx, cancel := context.WithCancel(parent)
	if b.hit.Load() || b.ctx.Err() != nil {
		cancel()
		return ctx
	}
	stop := context.AfterFunc(b.ctx, cancel)
	context.AfterFunc(parent, func() {
		stop()
		cancel()
	})
	return ctx
}

// guardBudgetErr is the honest ending of a budget-stopped run: "Not proven",
// exit 2, with the partial counts in the sentence (FILEDO-0324 3.4). The error
// is untyped on purpose: could-not-verify, not a defect and not a stop.
func guardBudgetErr(partial string) error {
	limit := time.Duration(0)
	if guardBudget != nil {
		limit = guardBudget.limit
	}
	return fmt.Errorf("stopped at the --max-duration limit (%s): %s; re-run without the limit, or resume, to finish the rest", limit, partial)
}

// refuseGuardrailPreflight is the pre-flight refusal of a mutating verb: the
// matched scope against the caps, before anything is touched. Zero counts
// with no cap set pass untouched (4: no cap, no overhead, no walk).
func refuseGuardrailPreflight(verb string, files, bytes int64, caps guardrailCaps) error {
	if caps.MaxFiles <= 0 && caps.MaxBytes <= 0 {
		return nil
	}
	var parts []string
	if caps.MaxFiles > 0 && files > caps.MaxFiles {
		parts = append(parts, fmt.Sprintf("%d file(s) matched, more than --max-files %d", files, caps.MaxFiles))
	}
	if caps.MaxBytes > 0 && bytes > caps.MaxBytes {
		parts = append(parts, fmt.Sprintf("%s matched, more than --max-bytes %s", formatBytesInt64(bytes), formatBytesInt64(caps.MaxBytes)))
	}
	if len(parts) == 0 {
		return nil
	}
	runNumber("matchedFiles", files)
	runNumber("matchedBytes", bytes)
	return exitClassf(10, "refusing to %s: %s; nothing was touched - raise the cap or narrow the target", verb, strings.Join(parts, "; "))
}

// countGuardTree counts the files and bytes under one source path for a
// pre-flight cap. A file is one file; a folder is walked, and Walk never
// descends a reparse point. Unreadable entries fail pre-flight rather than
// silently undercounting before a cap decision. It runs only when a scope cap
// is set.
func countGuardTree(root string) (files, bytes int64, err error) {
	return countGuardWalk(root, nil, func(fn filepath.WalkFunc) filepath.WalkFunc { return fn })
}

// countGuardTreeFiltered counts what a copy would take.
func countGuardTreeFiltered(root string, filter *copyExcludeFilter) (files, bytes int64, err error) {
	return countGuardWalk(root, filter, func(fn filepath.WalkFunc) filepath.WalkFunc { return userTree(root, fn) })
}

func countGuardWalk(root string, filter *copyExcludeFilter, scope func(filepath.WalkFunc) filepath.WalkFunc) (files, bytes int64, err error) {
	info, serr := os.Lstat(root)
	if serr != nil {
		return 0, 0, preRunError(fmt.Errorf("cannot inspect %q: %w", root, serr))
	}
	if !info.IsDir() {
		if filter.matchesFile(info.Name(), info.Name()) {
			return 0, 0, nil
		}
		return 1, info.Size(), nil
	}
	werr := fsx.Walk(root, scope(func(p string, fi os.FileInfo, werr error) error {
		if werr != nil {
			return preRunError(fmt.Errorf("cannot inspect %q: %w", p, werr))
		}
		if fi == nil {
			return nil
		}
		if !filter.empty() {
			rel, _ := fsx.Rel(root, p)
			if fi.IsDir() {
				if filter.matchesDir(fi.Name(), rel) {
					return filepath.SkipDir
				}
				return nil
			}
			if filter.matchesFile(fi.Name(), rel) {
				return nil
			}
		} else if fi.IsDir() {
			return nil
		}
		files++
		bytes += fi.Size()
		return nil
	}))
	if werr != nil {
		return 0, 0, werr
	}
	return files, bytes, nil
}

// guardrailSupport names the caps one verb honours from the generated command
// catalog. Verbs not in the table honour none, and a cap on them is refused by
// refuseUnsupportedGuardrails.
func guardrailSupport(verb string) (files, bytes, duration bool) {
	entry := catalogGuardrailCaps[strings.ToLower(strings.TrimSpace(verb))]
	return entry.MaxFiles, entry.MaxBytes, entry.MaxDuration
}

// refuseUnsupportedGuardrails refuses a cap the verb cannot honour, so a bound
// is never silently dropped (2: a copy that ignores --max-files is the very
// failure this ticket exists to end).
func refuseUnsupportedGuardrails(verb string, caps guardrailCaps) error {
	if !caps.any() {
		return nil
	}
	sf, sb, sd := guardrailSupport(verb)
	var unsupported []string
	if caps.MaxFiles > 0 && !sf {
		unsupported = append(unsupported, "--max-files")
	}
	if caps.MaxBytes > 0 && !sb {
		unsupported = append(unsupported, "--max-bytes")
	}
	if caps.MaxDuration > 0 && !sd {
		unsupported = append(unsupported, "--max-duration")
	}
	if len(unsupported) == 0 {
		return nil
	}
	return exitClassf(10, "%s does not support %s", verb, strings.Join(unsupported, ", "))
}
