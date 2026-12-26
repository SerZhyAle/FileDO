package main

// `filedo strategy-bench` (FILEDO-0601, FILEDO-0602) is a developer command,
// not a verb: it is intercepted in main before the run machinery, has no
// catalog row, no help card and no history. It builds its own workload, runs
// the shipped verbs as child processes of this executable across a bounded
// strategy matrix (carried only via FILEDO_BENCH_STRATEGY), byte-checks every
// result, computes noise bands and winners per class, optionally compares
// against a previous report, and writes a JSON report
// (strategy_bench_report.schema.json).
//
//	filedo strategy-bench <sourceDir> <targetDir> [--seed N] [--repeat N]
//	    [--profile standard|smoke] [--classes list] [--mode matrix|baseline]
//	    [--strategies list] [--verbs list] [--cache bypass|none]
//	    [--compare prev.json] [--report file]
//
// Both folders must be empty or absent: the bench works only inside a folder it
// creates there and deletes only that.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"filedo/statedir"
)

const strategyBenchWord = "strategy-bench"

// benchBaseline is today's defaults. benchBaselinePermanent is delete on a
// volume without a Recycle Bin, where the default refuses and names --permanent.
const (
	benchBaseline          = "baseline"
	benchBaselinePermanent = "baseline-permanent"
)

type benchOptions struct {
	source, target string
	seed           uint64
	repeat         int
	profile        string
	mode           string
	cache          string
	classes        []benchClass
	strategies     []benchStrategySpec
	verbs          []string
	comparePath    string
	report         string
}

func (o benchOptions) usesCacheBypass() bool {
	return strings.ToLower(strings.TrimSpace(o.cache)) != "none"
}

func (o benchOptions) effectiveStrategies() []benchStrategySpec {
	if len(o.strategies) > 0 {
		return o.strategies
	}
	if strings.EqualFold(o.mode, benchModeMatrix) {
		return benchMatrixStrategies()
	}
	return []benchStrategySpec{benchBaselineStrategy()}
}

func (o benchOptions) effectiveVerbs() []string {
	if len(o.verbs) > 0 {
		return o.verbs
	}
	return append([]string(nil), benchAllVerbs...)
}

// benchChild is what one child process run gives back.
type benchChild struct {
	exitCode  int
	wall, cpu time.Duration
	stdout    []byte
}

// benchExec runs one filedo command line in dir with optional extra env vars;
// tests put a fake here.
type benchExec func(ctx context.Context, dir string, env []string, args ...string) (benchChild, error)

func parseBenchArgs(args []string) (benchOptions, error) {
	o := benchOptions{}
	fl := flag.NewFlagSet(strategyBenchWord, flag.ContinueOnError)
	fl.SetOutput(io.Discard)
	fl.Uint64Var(&o.seed, "seed", 1, "")
	fl.IntVar(&o.repeat, "repeat", 3, "")
	fl.StringVar(&o.profile, "profile", "standard", "")
	fl.StringVar(&o.mode, "mode", benchModeMatrix, "")
	fl.StringVar(&o.cache, "cache", "bypass", "")
	classes := fl.String("classes", "", "")
	strategies := fl.String("strategies", "", "")
	verbs := fl.String("verbs", "", "")
	fl.StringVar(&o.comparePath, "compare", "", "")
	fl.StringVar(&o.report, "report", "", "")
	var pos []string
	for rest := args; ; {
		if err := fl.Parse(rest); err != nil {
			return o, err
		}
		if fl.NArg() == 0 {
			break
		}
		pos = append(pos, fl.Arg(0))
		rest = fl.Args()[1:]
	}
	if len(pos) != 2 {
		return o, errors.New("usage: filedo strategy-bench <sourceDir> <targetDir> [--seed N] [--repeat N] [--profile standard|smoke] [--classes list] [--mode matrix|baseline] [--strategies list] [--verbs list] [--cache bypass|none] [--compare prev.json] [--report file]")
	}
	o.source, o.target = pos[0], pos[1]
	if o.repeat < 1 {
		return o, errors.New("--repeat must be 1 or more")
	}
	switch strings.ToLower(strings.TrimSpace(o.cache)) {
	case "bypass", "none":
	default:
		return o, fmt.Errorf("unknown --cache %q (bypass or none)", o.cache)
	}
	all, err := benchProfileClasses(o.profile)
	if err != nil {
		return o, err
	}
	if o.classes, err = selectBenchClasses(all, *classes); err != nil {
		return o, err
	}
	if o.strategies, err = selectBenchStrategies(o.mode, *strategies); err != nil {
		return o, err
	}
	if o.verbs, err = selectBenchVerbs(*verbs); err != nil {
		return o, err
	}
	return o, nil
}

// benchSpace is the only part of the disk the bench writes to and deletes.
type benchSpace struct {
	source, target string   // the chosen folders, absolute
	srcRun, dstRun string   // this run's own folder inside each
	created        []string // chosen folders that did not exist before
}

func newBenchSpace(source, target string) (s *benchSpace, err error) {
	s = &benchSpace{}
	defer func() {
		if err != nil {
			_ = s.cleanup()
			s = nil
		}
	}()
	for i, dir := range []string{source, target} {
		abs, aerr := filepath.Abs(dir)
		if aerr != nil {
			return s, aerr
		}
		entries, rerr := os.ReadDir(abs)
		switch {
		case errors.Is(rerr, os.ErrNotExist):
			if merr := os.MkdirAll(abs, 0o755); merr != nil {
				return s, merr
			}
			s.created = append(s.created, abs)
		case rerr != nil:
			return s, rerr
		case len(entries) > 0:
			return s, fmt.Errorf("%s is not empty: the bench takes only an empty or new folder", abs)
		}
		if i == 0 {
			s.source = abs
		} else {
			s.target = abs
		}
	}
	overlap, err := pathsOverlap(s.source, s.target)
	if err != nil {
		return s, err
	}
	if overlap {
		return s, errors.New("source and target overlap")
	}
	name := fmt.Sprintf("filedo-bench-%d-%d", os.Getpid(), time.Now().UnixNano())
	for _, p := range []struct {
		dir string
		out *string
	}{{s.source, &s.srcRun}, {s.target, &s.dstRun}} {
		run := filepath.Join(p.dir, name)
		if err = os.Mkdir(run, 0o755); err != nil {
			return s, err
		}
		*p.out = run
	}
	return s, nil
}

// cleanup removes this run's folders, then the chosen folders the bench itself
// created, if they are empty. It is safe to call twice.
func (s *benchSpace) cleanup() error {
	var errs []error
	for _, dir := range []string{s.srcRun, s.dstRun} {
		if dir != "" {
			errs = append(errs, os.RemoveAll(dir))
		}
	}
	for _, dir := range s.created {
		if err := os.Remove(dir); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

type benchRunner struct {
	ctx         context.Context
	space       *benchSpace
	exec        benchExec
	report      *benchReport
	work        string // child working directory: report files verbs write land here
	cacheBypass bool
	prevReport  *benchReport
	prevPath    string
}

// runStrategyBench runs the whole bench, cleans up on every way out and fills
// the report. The returned code is the process exit code: 0 every row checked
// ok, 1 a byte check failed, 2 the bench could not finish, 16 stopped.
func runStrategyBench(ctx context.Context, o benchOptions, space *benchSpace, run benchExec) (report *benchReport, code int) {
	return runStrategyBenchWithBaseline(ctx, o, space, run, nil, "")
}

func runStrategyBenchWithBaseline(ctx context.Context, o benchOptions, space *benchSpace, run benchExec, prev *benchReport, prevPath string) (report *benchReport, code int) {
	report = newBenchReport(o, space)
	r := &benchRunner{
		ctx:         ctx,
		space:       space,
		exec:        run,
		report:      report,
		work:        filepath.Join(space.srcRun, "work"),
		cacheBypass: o.usesCacheBypass(),
		prevReport:  prev,
		prevPath:    prevPath,
	}
	var failure error
	defer func() {
		if p := recover(); p != nil {
			failure = fmt.Errorf("panic: %v", p)
		}
		if err := space.cleanup(); err != nil {
			failure = errors.Join(failure, fmt.Errorf("cleanup: %w", err))
		}
		code = report.finish(ctx, failure)
		if prev != nil {
			report.Comparison = compareBenchReports(prev, report, prevPath)
		}
	}()
	if failure = os.MkdirAll(r.work, 0o755); failure != nil {
		return
	}
	for _, class := range o.classes {
		if failure = r.runClass(o, class); failure != nil {
			return
		}
	}
	return
}

// runClass generates the class once for copy, compare and hash, and fresh per
// repeat for move/delete; the trees are removed before the next class so the
// peak disk use is one class.
func (r *benchRunner) runClass(o benchOptions, c benchClass) error {
	src := filepath.Join(r.space.srcRun, c.Name, "source")
	moveSrc := filepath.Join(r.space.srcRun, c.Name, "tomove")
	dstBase := filepath.Join(r.space.dstRun, c.Name)
	cmpDst := filepath.Join(dstBase, "compare-ref")

	manifest, err := generateBenchTree(r.ctx, src, o.seed, c)
	if err != nil {
		return fmt.Errorf("%s: generate: %w", c.Name, err)
	}
	r.report.Classes = append(r.report.Classes, benchClassLayout{benchClass: c, TotalBytes: manifest.bytes(), TreeSHA256: manifest.digest()})

	verbs := o.effectiveVerbs()
	wantVerb := make(map[string]bool, len(verbs))
	for _, v := range verbs {
		wantVerb[v] = true
	}
	strategies := o.effectiveStrategies()

	needCompareRef := false
	if wantVerb["compare"] {
		for _, st := range strategies {
			if st.supportsVerb("compare") && !st.supportsVerb("copy") {
				needCompareRef = true
				break
			}
		}
		if !wantVerb["copy"] {
			needCompareRef = true
		}
	}
	if needCompareRef {
		if _, err := generateBenchTree(r.ctx, cmpDst, o.seed, c); err != nil {
			return fmt.Errorf("%s: generate compare target: %w", c.Name, err)
		}
	}

	for _, st := range strategies {
		knobs := effectiveBenchKnobs(st, r.cacheBypass)
		var env []string
		if encoded, err := encodeBenchStrategyKnobs(knobs); err != nil {
			return fmt.Errorf("%s: encode strategy %s: %w", c.Name, st.ID, err)
		} else if encoded != "" {
			env = []string{benchStrategyEnv + "=" + encoded}
		}

		for n := 1; n <= o.repeat; n++ {
			copyDst := filepath.Join(dstBase, "copy")
			moveDst := filepath.Join(dstBase, "moved")
			moved := filepath.Join(moveDst, filepath.Base(moveSrc))
			row := benchRow{Class: c.Name, Strategy: st.ID, Repeat: n}

			didCopy := false
			if wantVerb["copy"] && st.supportsVerb("copy") {
				if err := r.copyRow(row, st, env, src, copyDst, manifest); err != nil {
					return err
				}
				didCopy = true
			}
			if wantVerb["compare"] && st.supportsVerb("compare") {
				compareTarget := cmpDst
				if didCopy {
					compareTarget = copyDst
				}
				if err := r.compareRow(row, env, src, compareTarget, manifest); err != nil {
					return err
				}
			}
			if wantVerb["hash"] && st.supportsVerb("hash") {
				if err := r.hashRow(row, env, src, manifest); err != nil {
					return err
				}
			}
			didMove := false
			if wantVerb["move"] && st.supportsVerb("move") {
				if _, err := generateBenchTree(r.ctx, moveSrc, o.seed, c); err != nil {
					return fmt.Errorf("%s: generate: %w", c.Name, err)
				}
				if err := os.MkdirAll(moveDst, 0o755); err != nil {
					return err
				}
				if err := r.moveRow(row, env, moveSrc, moveDst, moved, manifest); err != nil {
					return err
				}
				didMove = true
			}
			if wantVerb["delete"] && st.supportsVerb("delete") {
				if !didMove {
					if _, err := generateBenchTree(r.ctx, moved, o.seed, c); err != nil {
						return fmt.Errorf("%s: generate delete target: %w", c.Name, err)
					}
				}
				if err := r.deleteRow(row, env, moved, manifest); err != nil {
					return err
				}
			}
			for _, dir := range []string{copyDst, moveDst, moveSrc} {
				if err := os.RemoveAll(dir); err != nil {
					return err
				}
			}
		}
	}
	if err := os.RemoveAll(dstBase); err != nil {
		return err
	}
	return os.RemoveAll(filepath.Join(r.space.srcRun, c.Name))
}

// measure runs one verb and starts its row. An error means the bench itself
// cannot go on (stopped, or the child did not start).
func (r *benchRunner) measure(row benchRow, verb string, env []string, m benchManifest, args ...string) (benchRow, benchChild, error) {
	if err := r.ctx.Err(); err != nil {
		return row, benchChild{}, err
	}
	res, err := r.exec(r.ctx, r.work, env, args...)
	if err == nil {
		err = r.ctx.Err()
	}
	if err != nil {
		return row, res, fmt.Errorf("%s %s (%s): %w", verb, row.Class, row.Strategy, err)
	}
	row.Verb = verb
	row.ExitCode = res.exitCode
	row.WallMs = millis(res.wall)
	row.CPUMs = millis(res.cpu)
	if seconds := res.wall.Seconds(); seconds > 0 {
		row.ThroughputMiBps = float64(m.bytes()) / (1 << 20) / seconds
		row.FilesPerSecond = float64(len(m)) / seconds
	}
	return row, res, nil
}

// add records a row. problem is what the byte check found; a failed command is
// not checked at all.
func (r *benchRunner) add(row benchRow, problem string) {
	switch {
	case row.ExitCode != 0:
		row.ByteCheck, row.Detail = benchCheckNotRun, fmt.Sprintf("exit code %d", row.ExitCode)
	case problem != "":
		row.ByteCheck, row.Detail = benchCheckMismatch, problem
	default:
		row.ByteCheck = benchCheckOK
	}
	r.report.Runs = append(r.report.Runs, row)
	fmt.Printf("%-18s %-18s %-8s #%d %9.0f ms %s\n", row.Class, row.Strategy, row.Verb, row.Repeat, row.WallMs, row.ByteCheck)
}

func (r *benchRunner) checkTree(root string, want benchManifest) string {
	got, err := readBenchTree(r.ctx, root)
	if err != nil {
		return err.Error()
	}
	return diffBenchManifests(want, got)
}

func (r *benchRunner) copyRow(row benchRow, st benchStrategySpec, env []string, src, dst string, m benchManifest) error {
	// Planning cost: feedback skips the up-front analysis (0 ms); other
	// strategies time the analysis `copy` runs before its first byte.
	if st.Knobs.Scheduler == benchSchedFeedback {
		zero := 0.0
		row.PlanningMs = &zero
	} else {
		start := time.Now()
		if _, err := AnalyzeCopyStrategyQuiet(src, dst); err == nil {
			ms := millis(time.Since(start))
			row.PlanningMs = &ms
		}
	}
	row, _, err := r.measure(row, "copy", env, m, "copy", src, dst)
	if err != nil {
		return err
	}
	r.add(row, r.checkTree(dst, m))
	return nil
}

func (r *benchRunner) compareRow(row benchRow, env []string, src, dst string, m benchManifest) error {
	row, _, err := r.measure(row, "compare", env, m, "compare", src, dst)
	if err != nil {
		return err
	}
	problem := r.checkTree(src, m)
	if problem == "" {
		problem = r.checkTree(dst, m)
	}
	r.add(row, problem)
	return nil
}

func (r *benchRunner) hashRow(row benchRow, env []string, src string, m benchManifest) error {
	list := filepath.Join(r.work, fmt.Sprintf("%s-%s-%d.sha256", row.Class, row.Strategy, row.Repeat))
	row, _, err := r.measure(row, "hash", env, m, "hash", src, "--write", list)
	if err != nil {
		return err
	}
	problem := ""
	if row.ExitCode == 0 {
		rows, _, perr := parseChecksumManifest(list, "sha256", false)
		if perr != nil {
			problem = perr.Error()
		} else {
			got := benchManifest{}
			for _, line := range rows {
				rel := filepath.ToSlash(line.rel)
				got[rel] = benchEntry{Size: m[rel].Size, SHA256: strings.ToLower(line.hash)}
			}
			problem = diffBenchManifests(m, got)
		}
	}
	r.add(row, problem)
	return nil
}

func (r *benchRunner) moveRow(row benchRow, env []string, src, dstDir, moved string, m benchManifest) error {
	row, _, err := r.measure(row, "move", env, m, "move", src, dstDir, "--yes")
	if err != nil {
		return err
	}
	problem := r.checkTree(moved, m)
	if _, serr := os.Lstat(src); problem == "" && !errors.Is(serr, os.ErrNotExist) {
		problem = "source still there after move"
	}
	r.add(row, problem)
	return nil
}

// deleteRow measures the default delete (to the Recycle Bin), then restores the
// run with `undo` so the bench leaves nothing in the bin; the restored tree is
// removed with the rest of the class.
func (r *benchRunner) deleteRow(row benchRow, env []string, dir string, m benchManifest) error {
	if _, err := os.Lstat(dir); err != nil {
		// A failed move left nothing to delete.
		row.Verb, row.ExitCode = "delete", 2
		r.add(row, "")
		return nil
	}
	permanentFallback := false
	row, res, err := r.measure(row, "delete", env, m, "delete", dir, "--yes", "--json")
	if err == nil && res.exitCode == 10 && bytes.Contains(res.stdout, []byte(`"--permanent"`)) {
		permanentFallback = true
		if row.Strategy == benchBaseline {
			row.Strategy = benchBaselinePermanent
		}
		row, res, err = r.measure(row, "delete", env, m, "delete", dir, "--yes", "--permanent", "--json")
	}
	problem := ""
	if err == nil {
		if _, serr := os.Lstat(dir); !errors.Is(serr, os.ErrNotExist) {
			problem = "still there after delete"
		}
	}
	// Restore even when the run is being stopped, using shipped defaults (no knob env).
	var answer struct {
		Undo *outcomeUndo `json:"undo"`
	}
	if json.Unmarshal(bytes.TrimSpace(res.stdout), &answer) == nil && answer.Undo != nil && answer.Undo.Available && answer.Undo.RunID != 0 {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.ctx), 5*time.Minute)
		defer cancel()
		_, _ = r.exec(ctx, r.work, nil, "undo", strconv.FormatInt(answer.Undo.RunID, 10))
	}
	// The tree being back is the proof that nothing stayed in the bin.
	if _, serr := os.Lstat(dir); serr != nil && !permanentFallback {
		r.report.Warnings = append(r.report.Warnings, fmt.Sprintf("%s %s #%d: the deleted tree was not restored, bench files may remain in the Recycle Bin", row.Class, row.Strategy, row.Repeat))
	}
	if err != nil {
		return err
	}
	r.add(row, problem)
	return nil
}

func millis(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

// benchSelfExec runs this executable with its state kept inside the bench
// folder, so a bench run adds nothing to the user's history or undo journal.
func benchSelfExec(exe, stateDir string) benchExec {
	return func(ctx context.Context, dir string, extraEnv []string, args ...string) (benchChild, error) {
		var out bytes.Buffer
		cmd := exec.CommandContext(ctx, exe, append(args, "--no-history", "--no-ui")...)
		cmd.Dir = dir
		env := append(os.Environ(), statedir.EnvOverride+"="+stateDir, "FILEDO_NO_UI=1")
		env = append(env, extraEnv...)
		cmd.Env = env
		cmd.Stdout = &out
		// Ctrl+C reaches the child through the console and it stops itself;
		// it is killed only if it has not left after the delay.
		cmd.Cancel = func() error { return nil }
		cmd.WaitDelay = 10 * time.Second
		start := time.Now()
		err := cmd.Run()
		res := benchChild{wall: time.Since(start), stdout: out.Bytes()}
		var exit *exec.ExitError
		if err != nil && !errors.As(err, &exit) {
			return res, err
		}
		res.exitCode = cmd.ProcessState.ExitCode()
		res.cpu = cmd.ProcessState.UserTime() + cmd.ProcessState.SystemTime()
		return res, nil
	}
}

func strategyBenchMain(args []string, handler *InterruptHandler) int {
	o, err := parseBenchArgs(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		return 10
	}
	var prevReport *benchReport
	if o.comparePath != "" {
		o.comparePath, err = filepath.Abs(o.comparePath)
		if err != nil {
			fmt.Fprintln(os.Stderr, "Error:", err)
			return 10
		}
		prevReport, err = loadBenchReport(o.comparePath)
		if err != nil {
			fmt.Fprintln(os.Stderr, "Error: cannot load --compare report:", err)
			return 10
		}
	}
	exe, err := os.Executable()
	if err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		return 2
	}
	if o.report == "" {
		o.report = "strategy-bench_" + time.Now().Format("20060102-150405") + ".json"
	}
	if o.report, err = filepath.Abs(o.report); err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		return 10
	}
	space, err := newBenchSpace(o.source, o.target)
	if err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		return 10
	}
	for _, dir := range []string{space.source, space.target} {
		if rel, rerr := filepath.Rel(dir, o.report); rerr == nil && filepath.IsLocal(rel) {
			_ = space.cleanup()
			fmt.Fprintln(os.Stderr, "Error: --report must be outside the source and target folders")
			return 10
		}
	}
	// A second Ctrl+C exits without unwinding; the folders are removed even so.
	remove := handler.AddCriticalCleanup(func() {
		if handler.IsForceExit() {
			_ = space.cleanup()
		}
	})
	defer remove()

	fmt.Printf("strategy-bench: seed %d, %d class(es), %d strategy(ies), repeat %d, %s, %s, %s\n",
		o.seed, len(o.classes), len(o.effectiveStrategies()), o.repeat, runtime.GOARCH, o.profile, o.mode)
	report, code := runStrategyBenchWithBaseline(handler.Context(), o, space, benchSelfExec(exe, filepath.Join(space.srcRun, "state")), prevReport, o.comparePath)
	if err := report.write(o.report); err != nil {
		fmt.Fprintln(os.Stderr, "Error: cannot write the report:", err)
		return 2
	}
	for _, line := range append(report.Warnings, report.Error) {
		if line != "" {
			fmt.Fprintln(os.Stderr, "Warning:", line)
		}
	}
	for _, w := range report.Winners {
		fmt.Printf("winner %-18s %-8s -> %s (median %.1f ms, band %.1f%%)\n", w.Class, w.Verb, w.Verdict, w.MedianMs, w.NoiseBand*100)
	}
	if report.Comparison != nil {
		fmt.Printf("comparison vs %s: %d cell(s), %d slower, %d faster, median ratio %.2fx\n",
			o.comparePath, report.Comparison.ComparedCells, report.Comparison.SlowerCells, report.Comparison.FasterCells, report.Comparison.MedianRatio)
	}
	fmt.Printf("strategy-bench: %s, report %s\n", report.Status, o.report)
	return code
}
