//go:build windows

package supervise

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"

	"filedo/sandbox"
	"filedo/statedir"
)

// The store is <state dir>\runs\: next.seq (the run counter), and per run <id>.json (the record), <id>.log (the
// default log) and <id>.stop (the cancel request). Every read and write of a record or the counter happens under
// an exclusive lock on .lock, which Windows drops by itself if the holder dies.

const (
	// StatusRunning is the status of a recorded run that has not ended.
	StatusRunning Status = "running"

	// InternalWord is the second argument of the detached supervisor's command line, "run _supervise <id>".
	InternalWord = "_supervise"

	runsDirName = "runs"
	lockName    = ".lock"
	seqName     = "next.seq"

	stopPoll = 100 * time.Millisecond
	waitPoll = 100 * time.Millisecond
	// startGrace is how long a record may exist before any supervisor has put its identity into it.
	startGrace = 30 * time.Second
)

// ErrUnknownRun marks a run number the store has no record of.
var ErrUnknownRun = errors.New("unknown run")

var (
	// ErrInvalidEnvName marks an invalid environment variable name or value containing NUL or '='.
	ErrInvalidEnvName = errors.New("invalid environment variable name")
	// ErrMissingSecretEnv marks a requested secretEnv variable that is not set in the caller environment.
	ErrMissingSecretEnv = errors.New("secret environment variable is not set")
)

// SupervisorExecutable returns the binary launched for detached supervision ("<exe> run _supervise <id>").
// Defaults to os.Executable; tests in other packages may swap it to a built filedo binary.
var SupervisorExecutable = os.Executable

// MergeEnv builds a child environment slice from base (or os.Environ() when nil), applying non-secret
// overrides and resolving secretNames strictly from the current process environment.
// Returned secretValues holds non-empty resolved secret values so callers can mask them in logs/history.
func MergeEnv(base []string, overrides map[string]string, secretNames []string) (env []string, secretValues []string, err error) {
	if base == nil {
		base = os.Environ()
	}
	out := make([]string, len(base), len(base)+len(overrides)+len(secretNames))
	copy(out, base)

	overrideKeys := make([]string, 0, len(overrides))
	overrideSet := make(map[string]struct{}, len(overrides))
	for k, v := range overrides {
		if k == "" || strings.ContainsAny(k, "=\x00") {
			return nil, nil, fmt.Errorf("%w: %q", ErrInvalidEnvName, k)
		}
		if strings.ContainsRune(v, '\x00') {
			return nil, nil, fmt.Errorf("%w: value for %q contains NUL", ErrInvalidEnvName, k)
		}
		upper := strings.ToUpper(k)
		if _, dup := overrideSet[upper]; dup {
			return nil, nil, fmt.Errorf("%w: duplicate key %q", ErrInvalidEnvName, k)
		}
		overrideSet[upper] = struct{}{}
		overrideKeys = append(overrideKeys, k)
	}
	slices.Sort(overrideKeys)

	secretSeen := make(map[string]struct{}, len(secretNames))
	secretPairs := make([]struct{ key, val string }, 0, len(secretNames))
	for _, name := range secretNames {
		if name == "" || strings.ContainsAny(name, "=\x00") {
			return nil, nil, fmt.Errorf("%w: %q", ErrInvalidEnvName, name)
		}
		upper := strings.ToUpper(name)
		if _, clash := overrideSet[upper]; clash {
			return nil, nil, fmt.Errorf("%w: %q specified in both env and secretEnv", ErrInvalidEnvName, name)
		}
		if _, dup := secretSeen[upper]; dup {
			continue
		}
		secretSeen[upper] = struct{}{}
		val, ok := os.LookupEnv(name)
		if !ok {
			return nil, nil, fmt.Errorf("%w: %s", ErrMissingSecretEnv, name)
		}
		if strings.ContainsRune(val, '\x00') {
			return nil, nil, fmt.Errorf("%w: value for %q contains NUL", ErrInvalidEnvName, name)
		}
		secretPairs = append(secretPairs, struct{ key, val string }{key: name, val: val})
		if val != "" {
			secretValues = append(secretValues, val)
		}
	}

	for _, k := range overrideKeys {
		out = setEnvEntryFold(out, k, overrides[k])
	}
	for _, p := range secretPairs {
		out = setEnvEntryFold(out, p.key, p.val)
	}
	return out, secretValues, nil
}

func envEntryKey(entry string) string {
	if idx := strings.IndexByte(entry, '='); idx >= 0 {
		return entry[:idx]
	}
	return entry
}

func hasEnvEntryFold(env []string, key string) bool {
	for _, entry := range env {
		if strings.EqualFold(envEntryKey(entry), key) {
			return true
		}
	}
	return false
}

func setEnvEntryFold(env []string, key, value string) []string {
	pair := key + "=" + value
	replaced := false
	out := env[:0:0]
	for _, entry := range env {
		if strings.EqualFold(envEntryKey(entry), key) {
			if !replaced {
				out = append(out, pair)
				replaced = true
			}
			continue
		}
		out = append(out, entry)
	}
	if !replaced {
		out = append(out, pair)
	}
	return out
}

func validateStdinConfig(cfg Config) error {
	if len(cfg.StdinData) > 0 && cfg.StdinPath != "" {
		return errors.New("supervise: both StdinData and StdinPath are set")
	}
	if int64(len(cfg.StdinData)) > MaxStdinBytes {
		return fmt.Errorf("%w: %d bytes (max %d)", ErrStdinTooLarge, len(cfg.StdinData), MaxStdinBytes)
	}
	return nil
}

func cleanupRunStdin(dir string, id int, rec Record) {
	_ = os.Remove(runFile(dir, id, ".stdin"))
	if isInsideDir(dir, rec.Config.StdinPath) && strings.HasSuffix(strings.ToLower(rec.Config.StdinPath), ".stdin") {
		_ = os.Remove(rec.Config.StdinPath)
	}
	if rec.MCP != nil {
		for _, p := range rec.MCP.InputFiles {
			if isInsideDir(dir, p) && strings.HasSuffix(strings.ToLower(p), ".stdin") {
				_ = os.Remove(p)
			}
		}
	}
}

// MCPMeta holds optional metadata for a detached run started by `filedo mcp`.
type MCPMeta struct {
	Tool       string   `json:"tool,omitempty"`
	Command    string   `json:"command,omitempty"`
	InputFiles []string `json:"inputFiles,omitempty"`
}

// Record is the persisted state of one run.
type Record struct {
	ID     int    `json:"id"`
	Status Status `json:"status"`
	// Config is what the supervisor runs. Its Env is never stored: the supervisor inherits the caller's.
	Config      Config `json:"config"`
	ExternalLog bool   `json:"externalLog"`

	SupervisorPID int `json:"supervisorPid"`
	// SupervisorCreatedAt is the creation time from GetProcessTimes (100 ns since 1601); with the pid it names one
	// process, so a reused pid is not taken for the supervisor.
	SupervisorCreatedAt int64 `json:"supervisorCreatedAt"`

	CreatedAt  time.Time `json:"createdAt"`
	FinishedAt time.Time `json:"finishedAt,omitzero"`
	Result     *Result   `json:"result,omitempty"`
	Error      string    `json:"error,omitempty"`
	MCP        *MCPMeta  `json:"mcp,omitempty"`
}

// RunsDir returns the store's folder, creating it on first use.
func RunsDir() (string, error) {
	root, err := statedir.Dir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(root, runsDirName)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return filepath.Abs(dir)
}

func runFile(dir string, id int, ext string) string {
	return filepath.Join(dir, strconv.Itoa(id)+ext)
}

// runIDs lists the numbers that have a record file, in ascending order.
func runIDs(dir string) ([]int, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var ids []int
	for _, e := range entries {
		name, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok {
			continue
		}
		if id, err := strconv.Atoi(name); err == nil && id > 0 {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids, nil
}

func withLock(dir string, fn func() error) error {
	f, err := os.OpenFile(filepath.Join(dir, lockName), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	var at windows.Overlapped
	if err := windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK, 0, 1, 0, &at); err != nil {
		return fmt.Errorf("lock run store: %w", err)
	}
	defer windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, &at)
	return fn()
}

// writeAtomic replaces path through a temporary file. A scanner may hold the old file for a moment, so the replace
// is retried.
func writeAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	_, err = tmp.Write(data)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		for attempt := 0; ; attempt++ {
			err = os.Rename(tmp.Name(), path)
			if err == nil {
				return nil
			}
			if attempt >= 20 || !errors.Is(err, fs.ErrPermission) {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	os.Remove(tmp.Name())
	return err
}

// nextID takes the next run number. The lock is held. A lost or damaged counter never hands out a number that
// still has a record.
func nextID(dir string) (int, error) {
	path := filepath.Join(dir, seqName)
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return 0, err
	}
	id, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || id < 1 {
		id = 1
	}
	ids, err := runIDs(dir)
	if err != nil {
		return 0, err
	}
	if len(ids) > 0 {
		id = max(id, ids[len(ids)-1]+1)
	}
	return id, writeAtomic(path, []byte(strconv.Itoa(id+1)))
}

func readRecord(dir string, id int) (Record, error) {
	var rec Record
	data, err := os.ReadFile(runFile(dir, id, ".json"))
	if errors.Is(err, fs.ErrNotExist) {
		return rec, fmt.Errorf("%w %d", ErrUnknownRun, id)
	}
	if err != nil {
		return rec, err
	}
	if err := json.Unmarshal(data, &rec); err != nil {
		return rec, fmt.Errorf("run record %d: %w", id, err)
	}
	return rec, nil
}

func writeRecord(dir string, rec Record) error {
	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomic(runFile(dir, rec.ID, ".json"), data)
}

func samePath(a, b string) bool {
	absA, errA := filepath.Abs(a)
	absB, errB := filepath.Abs(b)
	if errA != nil || errB != nil {
		return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
	}
	return strings.EqualFold(filepath.Clean(absA), filepath.Clean(absB))
}

func initRecord(dir string, id int, cfg Config) (Record, error) {
	if _, err := compilePatterns(cfg.ErrorPatterns); err != nil {
		return Record{}, err
	}
	normSandbox, sandboxActive, err := prepareSandboxConfig(cfg)
	if err != nil {
		return Record{}, err
	}
	if sandboxActive {
		cfg.Sandbox = normSandbox
	} else {
		cfg.Sandbox = sandbox.Config{}
	}
	defaultLog := runFile(dir, id, ".log")
	external := cfg.LogPath != "" && !samePath(cfg.LogPath, defaultLog)
	rec := Record{ID: id, Status: StatusRunning, ExternalLog: external, CreatedAt: time.Now().UTC()}
	cfg.Env = nil
	cfg.StdinData = nil
	if cfg.LogPath == "" {
		cfg.LogPath = defaultLog
	} else if cfg.LogPath, err = filepath.Abs(cfg.LogPath); err != nil {
		return Record{}, err
	}
	if cfg.StdinPath != "" {
		if cfg.StdinPath, err = filepath.Abs(cfg.StdinPath); err != nil {
			return Record{}, err
		}
	}
	if cfg.ErrLogPath != "" {
		if cfg.ErrLogPath, err = filepath.Abs(cfg.ErrLogPath); err != nil {
			return Record{}, err
		}
	}
	if cfg.StopFilePath != "" {
		if cfg.StopFilePath, err = filepath.Abs(cfg.StopFilePath); err != nil {
			return Record{}, err
		}
	}
	if cfg.Dir != "" || !(sandboxActive && normSandbox.Tier == sandbox.TierStrict) {
		if cfg.Dir, err = filepath.Abs(cfg.Dir); err != nil { // "" is the current directory
			return Record{}, err
		}
	}
	rec.Config = cfg
	return rec, nil
}

// newRecord allocates a number and fills in what does not depend on the supervisor. The lock is held.
func newRecord(dir string, cfg Config) (Record, error) {
	id, err := nextID(dir)
	if err != nil {
		return Record{}, err
	}
	return initRecord(dir, id, cfg)
}

// creationTime returns the creation time of a live process. ok is false when no live process has this pid, or it
// belongs to someone this user may not even query (never our supervisor).
func creationTime(pid int) (int64, bool) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return 0, false
	}
	defer windows.CloseHandle(h)
	const stillActive = 259
	var code uint32
	if windows.GetExitCodeProcess(h, &code) != nil || code != stillActive {
		return 0, false
	}
	var created, exited, kernel, user windows.Filetime
	if windows.GetProcessTimes(h, &created, &exited, &kernel, &user) != nil {
		return 0, false
	}
	return int64(created.HighDateTime)<<32 | int64(created.LowDateTime), true
}

func supervisorGone(rec Record) bool {
	if rec.SupervisorPID == 0 {
		return time.Since(rec.CreatedAt) > startGrace
	}
	created, ok := creationTime(rec.SupervisorPID)
	return !ok || created != rec.SupervisorCreatedAt
}

// loadLocked reads a record and, when it says running but its supervisor is gone, records the run as failed. The
// lock is held, so a supervisor cannot write between the read and the check.
func loadLocked(dir string, id int) (Record, error) {
	rec, err := readRecord(dir, id)
	if err != nil || rec.Status != StatusRunning || !supervisorGone(rec) {
		return rec, err
	}
	rec.Status = StatusFailed
	rec.Error = "the supervisor ended without recording a result"
	rec.FinishedAt = time.Now().UTC()
	if err := writeRecord(dir, rec); err != nil {
		return rec, err
	}
	_ = os.Remove(runFile(dir, id, ".stop"))
	cleanupRunStdin(dir, id, rec)
	return rec, nil
}

// StartDetached records a run and starts a supervisor process for it that outlives the caller and its console.
// An empty cfg.LogPath means <id>.log in the store. It also prunes expired runs.
func StartDetached(cfg Config) (Record, error) {
	if err := validateStdinConfig(cfg); err != nil {
		return Record{}, err
	}
	if _, _, err := prepareSandboxConfig(cfg); err != nil {
		return Record{}, notStarted(err)
	}
	dir, err := RunsDir()
	if err != nil {
		return Record{}, err
	}
	exe, err := SupervisorExecutable()
	if err != nil {
		return Record{}, err
	}
	_ = PruneExpired(dir, Retention, time.Now()) // housekeeping never blocks a start

	supervisorEnv := cfg.Env
	stdinData := cfg.StdinData
	var rec Record
	err = withLock(dir, func() error {
		id, err := nextID(dir)
		if err != nil {
			return err
		}
		var stagedStdin string
		if len(stdinData) > 0 {
			stagedStdin = runFile(dir, id, ".stdin")
			if err := os.WriteFile(stagedStdin, stdinData, 0o600); err != nil {
				return fmt.Errorf("write stdin file: %w", err)
			}
			cfg.StdinPath = stagedStdin
			cfg.StdinData = nil
		}
		if rec, err = initRecord(dir, id, cfg); err != nil {
			if stagedStdin != "" {
				_ = os.Remove(stagedStdin)
			}
			return err
		}
		if err := writeRecord(dir, rec); err != nil {
			if stagedStdin != "" {
				_ = os.Remove(stagedStdin)
			}
			return err
		}
		// The lock stays held until the supervisor's identity is written, so nobody sees the record without it.
		cmd, err := startSupervisor(exe, rec.ID, supervisorEnv)
		if err != nil {
			rec.Status, rec.Error, rec.FinishedAt = StatusDidNotStart, err.Error(), time.Now().UTC()
			if stagedStdin != "" {
				_ = os.Remove(stagedStdin)
			}
			return errors.Join(notStarted(err), writeRecord(dir, rec))
		}
		rec.SupervisorPID = cmd.Process.Pid
		rec.SupervisorCreatedAt, _ = creationTime(cmd.Process.Pid)
		_ = cmd.Process.Release()
		return writeRecord(dir, rec)
	})
	return rec, err
}

// StartDetachedMCP allocates a run id under the store lock, lets setup materialize run-owned input files in
// runsDir (such as <id>.input.*) and build the command configuration, defaults LogPath (<id>.log), ErrLogPath
// (<id>.err.log), and StopFilePath (<id>.child.stop), records optional MCP metadata, and starts the detached
// supervisor. setup runs while the store lock is held and must not call back into store functions.
// Caller-provided cfg.Env is handed strictly through the supervisor's process environment and never persisted.
func StartDetachedMCP(meta MCPMeta, setup func(id int, runsDir string) (Config, []string, error)) (Record, error) {
	if setup == nil {
		return Record{}, errors.New("supervise: setup function is required")
	}
	dir, err := RunsDir()
	if err != nil {
		return Record{}, err
	}
	exe, err := SupervisorExecutable()
	if err != nil {
		return Record{}, err
	}
	_ = PruneExpired(dir, Retention, time.Now()) // housekeeping never blocks a start

	var rec Record
	err = withLock(dir, func() error {
		id, err := nextID(dir)
		if err != nil {
			return err
		}
		cfg, inputFiles, err := setup(id, dir)
		if err != nil {
			removeInsideDir(dir, inputFiles)
			return err
		}
		if err := validateStdinConfig(cfg); err != nil {
			removeInsideDir(dir, inputFiles)
			return err
		}
		if _, _, err := prepareSandboxConfig(cfg); err != nil {
			removeInsideDir(dir, inputFiles)
			return notStarted(err)
		}
		supervisorEnv := cfg.Env
		if len(cfg.StdinData) > 0 {
			stdinPath := runFile(dir, id, ".stdin")
			if err := os.WriteFile(stdinPath, cfg.StdinData, 0o600); err != nil {
				removeInsideDir(dir, inputFiles)
				return fmt.Errorf("write stdin file: %w", err)
			}
			cfg.StdinPath = stdinPath
			cfg.StdinData = nil
			inputFiles = append(inputFiles, stdinPath)
		} else if cfg.StdinPath != "" && isInsideDir(dir, cfg.StdinPath) {
			inputFiles = append(inputFiles, cfg.StdinPath)
		}
		rec, err = initRecord(dir, id, cfg)
		if err != nil {
			removeInsideDir(dir, inputFiles)
			return err
		}
		if rec.Config.ErrLogPath == "" {
			rec.Config.ErrLogPath = runFile(dir, id, ".err.log")
		}
		if rec.Config.StopFilePath == "" {
			rec.Config.StopFilePath = runFile(dir, id, ".child.stop")
		}
		merged := append([]string(nil), meta.InputFiles...)
		merged = append(merged, inputFiles...)
		var absInputs []string
		for _, p := range merged {
			if p == "" {
				continue
			}
			candidate := p
			if abs, aerr := filepath.Abs(p); aerr == nil {
				candidate = abs
			}
			dup := false
			for _, existing := range absInputs {
				if samePath(existing, candidate) {
					dup = true
					break
				}
			}
			if !dup {
				absInputs = append(absInputs, candidate)
			}
		}
		m := meta
		m.InputFiles = absInputs
		if m.Command == "" {
			m.Command = strings.Join(append([]string{rec.Config.Program}, rec.Config.Args...), " ")
		}
		rec.MCP = &m
		if err := writeRecord(dir, rec); err != nil {
			removeInsideDir(dir, m.InputFiles)
			return err
		}
		cmd, err := startSupervisor(exe, rec.ID, supervisorEnv)
		if err != nil {
			rec.Status, rec.Error, rec.FinishedAt = StatusDidNotStart, err.Error(), time.Now().UTC()
			removeInsideDir(dir, m.InputFiles)
			return errors.Join(notStarted(err), writeRecord(dir, rec))
		}
		rec.SupervisorPID = cmd.Process.Pid
		rec.SupervisorCreatedAt, _ = creationTime(cmd.Process.Pid)
		_ = cmd.Process.Release()
		return writeRecord(dir, rec)
	})
	return rec, err
}

// startSupervisor launches "<exe> run _supervise <id>" without a console. It first asks to leave the caller's job
// object, so closing a terminal that owns one does not take the run with it; a job that forbids that refuses the
// creation, and the second try stays inside it. When env is non-nil it is passed strictly via the process
// environment (preserving FILEDO_STATE_DIR when set in the caller process).
func startSupervisor(exe string, id int, env []string) (*exec.Cmd, error) {
	const flags = windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP | windows.CREATE_UNICODE_ENVIRONMENT
	var launchEnv []string
	if env != nil {
		launchEnv = slices.Clone(env)
		if stateDir, ok := os.LookupEnv(statedir.EnvOverride); ok && !hasEnvEntryFold(launchEnv, statedir.EnvOverride) {
			launchEnv = append(launchEnv, statedir.EnvOverride+"="+stateDir)
		}
	}
	var cmd *exec.Cmd
	var err error
	for _, extra := range []uint32{windows.CREATE_BREAKAWAY_FROM_JOB, 0} {
		cmd = exec.Command(exe, "run", InternalWord, strconv.Itoa(id))
		cmd.Env = launchEnv
		cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: flags | extra}
		if err = cmd.Start(); !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			break
		}
	}
	return cmd, err
}

// Supervise is the body of the supervisor process: it runs the recorded command, stops it when <id>.stop appears,
// and writes the outcome into the record.
func Supervise(ctx context.Context, id int) error {
	dir, err := RunsDir()
	if err != nil {
		return err
	}
	var rec Record
	err = withLock(dir, func() error {
		if rec, err = readRecord(dir, id); err != nil {
			return err
		}
		self := os.Getpid()
		if rec.Status != StatusRunning || (rec.SupervisorPID != 0 && rec.SupervisorPID != self) {
			return fmt.Errorf("run %d is not waiting for this supervisor", id)
		}
		rec.SupervisorPID = self
		rec.SupervisorCreatedAt, _ = creationTime(self)
		return writeRecord(dir, rec)
	})
	if err != nil {
		return err
	}

	stopFile := runFile(dir, id, ".stop")
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stopRequested := func() bool {
		_, err := os.Stat(stopFile)
		return err == nil
	}
	if stopRequested() {
		cancel()
	}
	go func() {
		tick := time.NewTicker(stopPoll)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				if stopRequested() {
					cancel()
					return
				}
			}
		}
	}()

	cfg := rec.Config
	cfg.NoWindow = true
	res, runErr := Run(ctx, cfg)
	rec.Status, rec.Result, rec.FinishedAt = res.Status, &res, time.Now().UTC()
	if runErr != nil {
		rec.Error = runErr.Error()
	}
	return withLock(dir, func() error {
		if err := writeRecord(dir, rec); err != nil {
			return err
		}
		_ = os.Remove(stopFile)
		cleanupRunStdin(dir, id, rec)
		return nil
	})
}

// LoadRun returns the current state of a run.
func LoadRun(id int) (Record, error) {
	dir, err := RunsDir()
	if err != nil {
		return Record{}, err
	}
	var rec Record
	err = withLock(dir, func() error {
		rec, err = loadLocked(dir, id)
		return err
	})
	return rec, err
}

// ListRuns returns every recorded run, oldest number first. A damaged record is left out.
func ListRuns() ([]Record, error) {
	dir, err := RunsDir()
	if err != nil {
		return nil, err
	}
	var recs []Record
	err = withLock(dir, func() error {
		ids, err := runIDs(dir)
		if err != nil {
			return err
		}
		for _, id := range ids {
			if rec, err := loadLocked(dir, id); err == nil {
				recs = append(recs, rec)
			}
		}
		return nil
	})
	return recs, err
}

// WaitRun returns when the run is no longer running. When ctx ends first it returns the last state and ctx's error.
func WaitRun(ctx context.Context, id int) (Record, error) {
	tick := time.NewTicker(waitPoll)
	defer tick.Stop()
	for {
		rec, err := LoadRun(id)
		if err != nil || rec.Status != StatusRunning {
			return rec, err
		}
		select {
		case <-ctx.Done():
			return rec, ctx.Err()
		case <-tick.C:
		}
	}
}

// CancelRun asks the supervisor to stop the run and its whole process tree, and waits for it to end. A run that
// has already ended is returned as it is.
func CancelRun(ctx context.Context, id int) (Record, error) {
	dir, err := RunsDir()
	if err != nil {
		return Record{}, err
	}
	var rec Record
	err = withLock(dir, func() error {
		if rec, err = loadLocked(dir, id); err != nil || rec.Status != StatusRunning {
			return err
		}
		return os.WriteFile(runFile(dir, id, ".stop"), nil, 0o600)
	})
	if err != nil || rec.Status != StatusRunning {
		return rec, err
	}
	return WaitRun(ctx, id)
}
