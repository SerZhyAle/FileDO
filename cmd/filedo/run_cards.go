package main

// Run cards (FILEDO-0415, phase P05 of FILEDO-0382).
//
// Every run started with an events file leaves one small card in FileDO's
// state folder (run-cards\<runId>.json): the run id, the verb, when it started,
// its process, its events and stop files, the disk it works on, who ran it and
// its arguments with every secret redacted. The card is marked done when the
// run ends. Any window - FileDO's shell, Commander, a script - reads the cards
// through `filedo job list --json` (APP-COMMANDS 0.10 section 14), and one run
// is stopped by its id through its stop file (`job stop --id`).
//
// The card is FileDO's own versioned state file, not a contract: the Store
// and the desktop builds share one state folder, so a reader skips a card of
// a schema it does not know instead of misreading it.

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"filedo/statedir"
)

const (
	runCardSchemaVersion = 1
	runCardsDirName      = "run-cards"
	// Done cards are kept this long, like the window program's run files.
	runCardRetention = 7 * 24 * time.Hour
	// At most this many done cards are kept, newest first.
	runCardMaxDone = 200

	runCardStateRunning = "running"
	runCardStateDone    = "done"
	// A queued card is written by the window program's job host
	// (FILEDO-0416) when it accepts a job that waits; its pid is the host's.
	// The run takes the card over when the host starts it.
	runCardStateQueued = "queued"
)

// runOrigins is the closed set of CLI-EVENT-STREAM 0.20 rule 18.
var runOrigins = []string{"owner", "schedule", "agent", "script"}

var runIDPattern = newLazyRegexp(`^[A-Za-z0-9_-]{1,64}$`)

// runCard is one run as it is kept on disk.
type runCard struct {
	SchemaVersion int      `json:"schemaVersion"`
	RunID         string   `json:"runId"`
	Verb          string   `json:"verb"`
	State         string   `json:"state"`
	StartedAt     string   `json:"startedAt"`
	FinishedAt    string   `json:"finishedAt,omitempty"`
	PID           int      `json:"pid"`
	PIDStart      int64    `json:"pidStart,omitempty"`
	EventsPath    string   `json:"eventsPath"`
	StopPath      string   `json:"stopPath"`
	OwnStopFile   bool     `json:"ownStopFile,omitempty"`
	Disk          string   `json:"disk,omitempty"`
	Origin        string   `json:"origin"`
	Args          []string `json:"args"`
	NoHistory     bool     `json:"noHistory,omitempty"`
	Verdict       string   `json:"verdict,omitempty"`
	ExitCode      *int     `json:"exitCode,omitempty"`
	Reason        string   `json:"reason,omitempty"`
	ClashList     string   `json:"clashList,omitempty"`
	FailedList    string   `json:"failedList,omitempty"`
}

// runIdentityState is this process's run id, origin and card.
type runIdentityState struct {
	runID       string
	runIDGiven  bool
	origin      string
	originGiven bool
	eventsPath  string
	stopPath    string
	ownStop     bool
	cardPath    string
	card        *runCard
}

var runIdentity runIdentityState

func validRunOrigin(s string) bool {
	for _, o := range runOrigins {
		if s == o {
			return true
		}
	}
	return false
}

// defaultRunOrigin is who ran it when nobody said: a logon task is a
// schedule, a known agent's environment is an agent, anything else is a
// script. A window of the product says `owner` itself with --origin.
func defaultRunOrigin() string {
	if logonTaskFlag {
		return "schedule"
	}
	for _, v := range []string{"CLAUDECODE", "CLAUDE_CODE_ENTRYPOINT", "CODEX_SANDBOX", "CURSOR_AGENT", "GEMINI_CLI"} {
		if os.Getenv(v) != "" {
			return "agent"
		}
	}
	return "script"
}

// extractRunIdentityFlags takes --run-id and --origin out of the arguments
// (before any "--"), falling back to FILEDO_RUN_ID and FILEDO_ORIGIN. A bad
// value is a usage error (exit 10); the arguments come back without them.
func extractRunIdentityFlags(args []string) ([]string, error) {
	out := make([]string, 0, len(args))
	var idVal, originVal string
	var idSet, originSet bool
	var problem error
	endOpts := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !endOpts && a == "--" {
			endOpts = true
		}
		if !endOpts && i > 0 {
			lower := strings.ToLower(a)
			switch {
			case lower == "--run-id" || lower == "--origin":
				if i+1 >= len(args) {
					if problem == nil {
						problem = exitClassf(10, "%s needs a value", lower)
					}
					continue
				}
				if lower == "--run-id" {
					idVal, idSet = args[i+1], true
				} else {
					originVal, originSet = args[i+1], true
				}
				i++
				continue
			case strings.HasPrefix(lower, "--run-id="):
				idVal, idSet = a[len("--run-id="):], true
				continue
			case strings.HasPrefix(lower, "--origin="):
				originVal, originSet = a[len("--origin="):], true
				continue
			}
		}
		out = append(out, a)
	}
	if !idSet {
		if v := strings.TrimSpace(os.Getenv("FILEDO_RUN_ID")); v != "" {
			idVal, idSet = v, true
		}
	}
	if !originSet {
		if v := strings.TrimSpace(os.Getenv("FILEDO_ORIGIN")); v != "" {
			originVal, originSet = v, true
		}
	}
	runIdentity.runID, runIdentity.runIDGiven = "", false
	runIdentity.origin, runIdentity.originGiven = defaultRunOrigin(), false
	if idSet {
		if runIDPattern.MatchString(idVal) {
			runIdentity.runID, runIdentity.runIDGiven = idVal, true
		} else if problem == nil {
			problem = exitClassf(10, "--run-id takes 1 to 64 characters from A-Z a-z 0-9 - _, not %q", idVal)
		}
	}
	if originSet {
		o := strings.ToLower(strings.TrimSpace(originVal))
		if validRunOrigin(o) {
			runIdentity.origin, runIdentity.originGiven = o, true
		} else if problem == nil {
			problem = exitClassf(10, "--origin takes owner, schedule, agent or script, not %q", originVal)
		}
	}
	return out, problem
}

func runCardsDirPath() (string, error) {
	root, err := statedir.Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, runCardsDirName), nil
}

func runCardsDir() (string, error) {
	dir, err := runCardsDirPath()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return dir, nil
}

// prepareRunCard decides this run's card when it has an events file: the run
// id (the caller's, or one FileDO makes for the card only - the stream never
// carries an invented one), and a stop file of its own when the caller gave
// none. Nothing is written until the run begins (startRunCard).
func prepareRunCard(eventsPath, stopPath string) {
	if eventsPath == "" {
		return
	}
	dir, err := runCardsDir()
	if err != nil {
		return
	}
	id := runIdentity.runID
	if id == "" {
		id = fmt.Sprintf("r%s-%d", time.Now().Format("20060102T150405.000000000"), os.Getpid())
		id = strings.ReplaceAll(id, ".", "")
	}
	card := filepath.Join(dir, id+".json")
	// The job host's queued card of this run (FILEDO-0416) is taken over;
	// any other card of the id belongs to an earlier run.
	prev, readable := readRunCard(card)
	takeOver := readable && prev.State == runCardStateQueued
	if _, err := os.Stat(card); err == nil && !takeOver {
		// One run id names one run for ever (rule 18): a reused id keeps the
		// first run's card and this run goes without one.
		fmt.Fprintf(os.Stderr, "Warning: run id %s was used before; this run leaves no run card.\n", id)
		return
	}
	runIdentity.eventsPath = eventsPath
	if abs, err := filepath.Abs(eventsPath); err == nil {
		runIdentity.eventsPath = abs
	}
	if stopPath == "" {
		stopPath = filepath.Join(dir, id+".stop")
		_ = os.Remove(stopPath)
		runIdentity.ownStop = true
		if globalInterruptHandler != nil {
			globalInterruptHandler.WatchStopFile(stopPath)
		}
	} else if abs, err := filepath.Abs(stopPath); err == nil {
		stopPath = abs
	}
	runIdentity.stopPath = stopPath
	runIdentity.cardPath = card
	if runIdentity.runID == "" {
		runIdentity.runID = id
	}
}

// startRunCard writes the card when the run begins (beginRun's first call).
func startRunCard(command, target string, args []string) {
	if runIdentity.cardPath == "" || runIdentity.card != nil {
		return
	}
	safeArgs := redactCredentialArgs(args)
	noHist := noHistoryFlag
	for _, a := range args {
		if isNoHistToken(a) {
			noHist = true
		}
	}
	c := &runCard{
		SchemaVersion: runCardSchemaVersion,
		RunID:         runIdentity.runID,
		Verb:          command,
		State:         runCardStateRunning,
		StartedAt:     time.Now().Format(time.RFC3339),
		PID:           os.Getpid(),
		PIDStart:      ownProcessStartTime(),
		EventsPath:    runIdentity.eventsPath,
		StopPath:      runIdentity.stopPath,
		OwnStopFile:   runIdentity.ownStop,
		Disk:          runCardDisk(redactCredentialTarget(target)),
		Origin:        runIdentity.origin,
		Args:          safeArgs,
		NoHistory:     noHist,
	}
	if c.Args == nil {
		c.Args = []string{}
	}
	runIdentity.card = c
	_ = writeRunCard(runIdentity.cardPath, c)
}

// cardRunList names a list file of this run in its card. A window that started
// the run reads it there: the `result` event has no member for it, and the
// --json answer goes to the job host alone (FILEDO-0382).
func cardRunList(field, path string) {
	c := runIdentity.card
	if c == nil {
		return
	}
	switch field {
	case "clashList":
		c.ClashList = path
	case "failedList":
		c.FailedList = path
	}
}

// finishRunCard marks the card done with the run's verdict.
func finishRunCard(verdict string, exitCode int, reason string) {
	c := runIdentity.card
	if c == nil || c.State == runCardStateDone {
		return
	}
	c.State = runCardStateDone
	c.FinishedAt = time.Now().Format(time.RFC3339)
	c.Verdict = verdict
	code := exitCode
	c.ExitCode = &code
	c.Reason = reason
	_ = writeRunCard(runIdentity.cardPath, c)
	if c.OwnStopFile {
		_ = os.Remove(c.StopPath)
	}
}

// runCardDisk is the volume a target lives on ("D:", or the share of a UNC
// path); empty when the run named no path.
func runCardDisk(target string) string {
	t := strings.TrimSpace(target)
	if t == "" {
		return ""
	}
	if abs, err := filepath.Abs(t); err == nil && (len(t) >= 2 && t[1] == ':' || strings.HasPrefix(t, `\\`)) {
		t = abs
	}
	return filepath.VolumeName(t)
}

func writeRunCard(path string, c *runCard) error {
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return statedir.WriteFileAtomic(path, data, 0o600)
}

// readRunCard reads one card; a card of another schema is skipped.
func readRunCard(path string) (*runCard, bool) {
	data, err := statedir.ReadFile(path)
	if err != nil {
		return nil, false
	}
	var c runCard
	if json.Unmarshal(data, &c) != nil || c.SchemaVersion != runCardSchemaVersion || c.RunID == "" {
		return nil, false
	}
	return &c, true
}

// runCardAlive says whether the card's process is still the one that wrote it.
func runCardAlive(c *runCard) bool {
	if c.PID == os.Getpid() && c.PIDStart == ownProcessStartTime() {
		return true
	}
	if !isWindowsProcessAlive(c.PID) {
		return false
	}
	if c.PIDStart != 0 {
		if st := processStartTime(c.PID); st != 0 && st != c.PIDStart {
			return false
		}
	}
	return true
}

// reconcileInterruptedRunCards turns every card whose process is gone without
// a result into a done card (Not proven, no-result) and writes one
// "interrupted" history line for it. The card is marked under its lock before
// the line is written, so two FileDO starts never write the line twice.
// Old done cards are swept here too.
func reconcileInterruptedRunCards() {
	dir, err := runCardsDirPath()
	if err != nil {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type doneCard struct {
		path string
		at   time.Time
	}
	var done []doneCard
	now := time.Now()
	seen := loadSeenRunCards()
	current := make(map[string]seenRunCard, len(entries))
	learned := false
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".json") {
			continue
		}
		path := filepath.Join(dir, name)
		// The folder listing carries size and time, so a finished card that has
		// not changed since an earlier start is not opened again (FILEDO-1144).
		info, ierr := e.Info()
		if known, ok := seen[name]; ok && ierr == nil && known.matches(info) {
			at := time.Unix(known.FinishedAt, 0)
			if now.Sub(at) <= runCardRetention {
				current[name] = known
				done = append(done, doneCard{path, at})
				continue
			}
		}
		c, ok := readRunCard(path)
		if !ok {
			continue
		}
		if c.State == runCardStateRunning && !runCardAlive(c) {
			markRunCardInterrupted(path)
			continue
		}
		if c.State == runCardStateQueued && !runCardAlive(c) {
			markQueuedCardEnded(path)
			continue
		}
		if c.State == runCardStateDone {
			at, perr := time.Parse(time.RFC3339, c.FinishedAt)
			if perr != nil {
				at, _ = time.Parse(time.RFC3339, c.StartedAt)
			}
			if now.Sub(at) > runCardRetention {
				removeRunCard(path, c)
				continue
			}
			done = append(done, doneCard{path, at})
			if ierr == nil {
				current[name] = newSeenRunCard(info, at)
				learned = true
			}
		}
	}
	if learned {
		saveSeenRunCards(current)
	}
	if len(done) > runCardMaxDone {
		sort.Slice(done, func(i, j int) bool { return done[i].at.After(done[j].at) })
		for _, d := range done[runCardMaxDone:] {
			if c, ok := readRunCard(d.path); ok {
				removeRunCard(d.path, c)
			}
		}
	}
}

func removeRunCard(path string, c *runCard) {
	_ = os.Remove(path)
	if c.OwnStopFile && c.StopPath != "" {
		_ = os.Remove(c.StopPath)
	}
}

// markQueuedCardEnded ends a queued card whose job host is gone: the job never
// ran, so the card says done, Not proven, no-result (APP-COMMANDS 0.10 item
// AG.2) and no history line is written - there was no run to record.
func markQueuedCardEnded(path string) {
	unlock, err := statedir.Lock(path, 2*time.Second)
	if err != nil {
		return
	}
	defer unlock()
	c, ok := readRunCard(path)
	if !ok || c.State != runCardStateQueued || runCardAlive(c) {
		return
	}
	c.State = runCardStateDone
	c.FinishedAt = time.Now().Format(time.RFC3339)
	c.Verdict = string(VerdictNotProven)
	code := 2
	c.ExitCode = &code
	c.Reason = "no-result"
	_ = writeRunCard(path, c)
}

func markRunCardInterrupted(path string) {
	unlock, err := statedir.Lock(path, 2*time.Second)
	if err != nil {
		return
	}
	c, ok := readRunCard(path)
	if !ok || c.State != runCardStateRunning || runCardAlive(c) {
		unlock()
		return
	}
	c.State = runCardStateDone
	c.FinishedAt = time.Now().Format(time.RFC3339)
	c.Verdict = string(VerdictNotProven)
	code := 2
	c.ExitCode = &code
	c.Reason = "no-result"
	werr := writeRunCard(path, c)
	unlock()
	if werr != nil || c.NoHistory || noHistoryFlag {
		return
	}
	full := "filedo"
	if len(c.Args) > 0 {
		full += " " + strings.Join(c.Args, " ")
	}
	entry := HistoryEntry{
		Timestamp:     time.Now(),
		Command:       c.Verb,
		Target:        c.Disk,
		Operation:     "interrupted",
		FullCommand:   full,
		Parameters:    map[string]interface{}{},
		Results:       map[string]interface{}{},
		ResultSummary: "interrupted: the run ended without a result (its process is gone)",
		Success:       false,
		ExitCode:      2,
		Verdict:       string(VerdictNotProven),
		Reason:        "interrupted",
		ErrorMsg:      "The run was cut off before it wrote a result.",
		RunID:         c.RunID,
		Link:          c.EventsPath,
		Origin:        c.Origin,
	}
	if st, perr := time.Parse(time.RFC3339, c.StartedAt); perr == nil {
		d := time.Since(st)
		entry.ElapsedMs = d.Milliseconds()
		entry.Duration = formatHistoryDuration(d)
	}
	if err := saveToHistory(entry); err != nil {
		fmt.Fprintf(os.Stderr, "Warning: history not saved: %v\n", err)
	}
}

// applyRunIdentityToHistory stamps the run id, the link and who ran it on the
// history line of this run.
func applyRunIdentityToHistory(e *HistoryEntry) {
	if runIdentity.card != nil {
		e.RunID = runIdentity.card.RunID
	} else if runIdentity.runIDGiven {
		e.RunID = runIdentity.runID
	}
	if runIdentity.eventsPath != "" {
		e.Link = runIdentity.eventsPath
	} else if e.DetailFile != "" {
		e.Link = e.DetailFile
	}
	if runIdentity.origin != "" {
		e.Origin = runIdentity.origin
	} else {
		e.Origin = defaultRunOrigin()
	}
}

// listRunCards reads every card, newest first, after reconciling the ones
// whose process is gone.
func listRunCards() []*runCard {
	reconcileInterruptedRunCards()
	dir, err := runCardsDirPath()
	if err != nil {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var cards []*runCard
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		if c, ok := readRunCard(filepath.Join(dir, e.Name())); ok {
			cards = append(cards, c)
		}
	}
	sort.SliceStable(cards, func(i, j int) bool { return cards[i].StartedAt > cards[j].StartedAt })
	return cards
}

// runCardJob is a card as `job list` answers it (APP-COMMANDS 0.10 section
// 14): no stop path, no pid and no arguments.
func runCardJob(c *runCard) map[string]interface{} {
	j := map[string]interface{}{
		"where":      "run",
		"runId":      c.RunID,
		"state":      c.State,
		"origin":     c.Origin,
		"verb":       c.Verb,
		"eventsPath": c.EventsPath,
	}
	// startedAt is absent while the job waits (item AG.2).
	if c.StartedAt != "" {
		j["startedAt"] = c.StartedAt
	}
	// FileDO's --background / --bg keeps its meaning, low priority, and a
	// window shows it as such on the job (FILEDO-0416).
	if runCardLowPriority(c.Args) {
		j["lowPriority"] = true
	}
	if c.State == runCardStateDone {
		j["verdict"] = c.Verdict
		if c.Reason != "" {
			j["reason"] = c.Reason
		}
	} else if c.State == runCardStateRunning {
		if left, ok := lastSecondsLeft(c.EventsPath); ok {
			j["secondsLeft"] = left
		}
	}
	return j
}

// runCardLowPriority says whether the arguments ask for low priority.
func runCardLowPriority(args []string) bool {
	for _, a := range args {
		if a == "--" {
			return false
		}
		switch strings.ToLower(a) {
		case "--background", "--bg", "-background", "-bg":
			return true
		}
	}
	return false
}

// lastSecondsLeft is the last secondsLeft of the run's progress events
// (CLI-EVENT-STREAM rule 19): copied, never estimated. Only the tail of the
// file is read.
func lastSecondsLeft(eventsPath string) (float64, bool) {
	f, err := os.Open(eventsPath)
	if err != nil {
		return 0, false
	}
	defer f.Close()
	const tail = 64 * 1024
	st, err := f.Stat()
	if err != nil {
		return 0, false
	}
	off := st.Size() - tail
	if off < 0 {
		off = 0
	}
	buf := make([]byte, st.Size()-off)
	if _, err := f.ReadAt(buf, off); err != nil && len(buf) == 0 {
		return 0, false
	}
	lines := strings.Split(string(buf), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		l := strings.TrimSpace(lines[i])
		if !strings.Contains(l, `"progress"`) {
			continue
		}
		var ev struct {
			Kind string                 `json:"kind"`
			Data map[string]interface{} `json:"data"`
		}
		if json.Unmarshal([]byte(l), &ev) != nil || ev.Kind != "progress" {
			continue
		}
		if v, ok := ev.Data["secondsLeft"].(float64); ok && v >= 0 {
			return v, true
		}
		return 0, false
	}
	return 0, false
}

// stopRunCardByID asks one run to stop through its stop file. The outcome is
// stop-requested, already-finished (with the card) or unknown-run.
func stopRunCardByID(id string) (string, *runCard) {
	if !runIDPattern.MatchString(id) {
		return "unknown-run", nil
	}
	dir, err := runCardsDirPath()
	if err != nil {
		return "unknown-run", nil
	}
	path := filepath.Join(dir, id+".json")
	c, ok := readRunCard(path)
	if !ok {
		return "unknown-run", nil
	}
	if c.State == runCardStateRunning && !runCardAlive(c) {
		markRunCardInterrupted(path)
		c, _ = readRunCard(path)
	} else if c.State == runCardStateQueued && !runCardAlive(c) {
		markQueuedCardEnded(path)
		c, _ = readRunCard(path)
	}
	if c == nil || c.State == runCardStateDone {
		return "already-finished", c
	}
	// A queued job's stop file is watched by its job host, which takes the
	// job out of its queue and ends the card Stopped (item AG.3).
	if c.StopPath == "" {
		return "unknown-run", c
	}
	if err := os.WriteFile(c.StopPath, []byte("stop requested by job stop --id "+id+"\n"), 0o600); err != nil {
		return "unknown-run", c
	}
	return "stop-requested", c
}

// History length (FILEDO-0415): 1,000 lines by default, a setting in the
// state folder's cli-settings.json ("historyLimit"), FILEDO_HISTORY_LIMIT
// over it. Bounded so a typo cannot keep nothing or grow without end.
const (
	historyLimitDefault = 1000
	historyLimitMin     = 10
	historyLimitMax     = 100000
)

func historyLimit() int {
	clamp := func(n int) int {
		if n < historyLimitMin {
			return historyLimitMin
		}
		if n > historyLimitMax {
			return historyLimitMax
		}
		return n
	}
	if v := strings.TrimSpace(os.Getenv("FILEDO_HISTORY_LIMIT")); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return clamp(n)
		}
	}
	root, err := statedir.Dir()
	if err != nil {
		return historyLimitDefault
	}
	data, err := statedir.ReadFile(filepath.Join(root, "cli-settings.json"))
	if errors.Is(err, os.ErrNotExist) {
		return historyLimitDefault
	}
	if err != nil {
		return historyLimitMax // the owner's limit is unknown: drop nothing by a guess
	}
	var s struct {
		HistoryLimit int `json:"historyLimit"`
	}
	if json.Unmarshal(data, &s) != nil {
		return historyLimitMax
	}
	if s.HistoryLimit <= 0 {
		return historyLimitDefault
	}
	return clamp(s.HistoryLimit)
}
