//go:build windows

// Package callstat is the diagnostic statistics mode of filedo.exe and
// filedoserv.exe (FILEDO-1156): where the time of one call goes.
//
// It is OFF unless this PC switched it on, and then every call appends one JSON
// line to a local file: how long Windows took to start the process, the stages
// of the call, the waits for the disk and for the service, the processor time
// and the input/output counters. A call that runs longer than sampleAfter also
// samples its own stacks, so a slow place is named even when nobody marked it.
//
// A line holds no path, no file name, no password and no part of an answer: only
// verbs and options the program knows, function names and numbers. A word it does
// not know could be a name or a password, so it is not recorded. Nothing is ever
// sent anywhere.
package callstat

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"filedo/regread"

	"golang.org/x/sys/windows"
)

const (
	// EnvSwitch overrides the switch of the PC for one process: "1" or "0".
	EnvSwitch = "FILEDO_CALL_STATISTICS"
	// EnvDir moves the folder of the lines; the tests use it.
	EnvDir = "FILEDO_CALL_STATISTICS_DIR"
	// EnvSample samples from the start on, every so many milliseconds: many runs
	// of one short call then show where its time goes.
	EnvSample = "FILEDO_CALL_STATISTICS_SAMPLE_MS"

	switchKey   = `Software\FileDO`
	switchValue = "CallStatistics"

	keepDays   = 14
	fastCallMs = 10.0
)

// A busy day of agents made 610,000 calls, 512 MB of lines, by 22:55 (FILEDO-1185).
// scripts/call-statistics.ps1 names the first limit in its status.
var (
	segmentLimit int64 = 8 << 20
	dayLimit     int64 = 2 << 30
	folderLimit  int64 = 6 << 30 // of the days before the new one
)

// Stage is the total of one named stage of a call.
type Stage struct {
	N   int64   `json:"n"`
	Ms  float64 `json:"ms"`
	Max float64 `json:"max,omitempty"`
}

// Line is one call. StartMs is the time from the creation of the process to
// Begin; Ms is the whole call from that creation to Finish; OwnMs is what reading
// the counters added after that, so it is no part of the call. A stage whose name has no dot
// is a part of the call and does not overlap another one; a name with a dot is a
// detail inside them. Spare says the process was started ahead of its call, so
// StartMs is no process start. Console is what was measured at the end of any
// other call: "none" (no console), "alone" (no other process in it) or "shared".
// A line of an older build has neither.
type Line struct {
	V       int              `json:"v"`
	T       time.Time        `json:"t"`
	Program string           `json:"program"`
	Version string           `json:"version"`
	PID     int              `json:"pid"`
	Parent  int              `json:"parent,omitempty"`
	Verb    string           `json:"verb"`
	Options []string         `json:"options,omitempty"`
	Exit    int              `json:"exit"`
	Reason  string           `json:"reason,omitempty"`
	StartMs float64          `json:"startMs"`
	Ms      float64          `json:"ms"`
	OwnMs   float64          `json:"ownMs"`
	Stages  map[string]Stage `json:"stages,omitempty"`
	Process Usage            `json:"process"`
	Hot     []Hot            `json:"hot,omitempty"`
	Samples int              `json:"samples,omitempty"`
	Spare   bool             `json:"spare,omitempty"`
	Console string           `json:"console,omitempty"`
	// Route is set on a line of a call that a resident server answered inside its
	// own process (RouteInproc, FILEDO-1682); a line of a process has none.
	Route string `json:"route,omitempty"`
}

type recorder struct {
	begun   time.Time
	created time.Time
	line    Line
	args    []string
	known   func(string) bool
	sampler *Sampler
	exiting atomic.Int64 // ticks at the start of the "exit" stage

	mu     sync.Mutex
	stages map[string]Stage
	reason string
	done   bool
}

var current atomic.Pointer[recorder]

// Called is set by a process that was started ahead of its call (FILEDO-1184): the
// moment the call came. The wait before it is no part of the call.
var Called time.Time

// Begin starts the statistics of this process when the mode is on. known reports
// whether a word is a verb or an option of the program.
func Begin(program, version string, args []string, known func(string) bool) {
	if !SwitchedOn() {
		return
	}
	now := time.Now()
	from := ticks()
	created := Called
	if created.IsZero() {
		created = processCreated(now)
	}
	r := &recorder{begun: now, created: created, args: args, known: known, stages: map[string]Stage{}}
	r.line = Line{
		V: 1, T: r.created, Program: program, Version: version, PID: os.Getpid(), Parent: parent(),
		StartMs: ms(now.Sub(r.created)),
		Spare:   !Called.IsZero(),
	}
	r.sampler = StartSampler()
	current.Store(r)
	r.add("begin", sinceTicks(from), 1)
}

func nothing() {}

// Start marks the start of a stage; the returned function ends it. Stages of one
// name add up, also from several goroutines.
func Start(name string) func() {
	r := current.Load()
	if r == nil {
		return nothing
	}
	from := ticks()
	return func() { r.add(name, sinceTicks(from), 1) }
}

// Exiting marks the start of the "exit" stage: what a call still does after its
// last named stage. Finish ends it.
func Exiting() {
	if r := current.Load(); r != nil {
		r.exiting.CompareAndSwap(0, ticks())
	}
}

// SetReason records the fixed catalog reason word for a non-zero exit
// (FILEDO-1778). Only a known catalog word matching reasonWord is kept; paths,
// file names and unknown text are ignored.
func SetReason(reason string) {
	r := current.Load()
	if r == nil || !reasonWord(reason) || r.known == nil || !r.known(reason) {
		return
	}
	r.mu.Lock()
	r.reason = reason
	r.mu.Unlock()
}

// reasonWord reports a closed catalog reason token (lowercase ASCII letters,
// digits, hyphens and underscores, starting with a letter, up to 48 bytes).
func reasonWord(s string) bool {
	if len(s) < 2 || len(s) > 48 {
		return false
	}
	if s[0] < 'a' || s[0] > 'z' {
		return false
	}
	for i := 1; i < len(s); i++ {
		c := s[i]
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' && c != '_' {
			return false
		}
	}
	return true
}

// Stages are timed on the performance counter: the clock of time.Now steps by
// about 0.5 ms. StartMs and Ms compare with the creation time of the process and
// stay on the wall clock; no interval takes one end from each.
func ticks() int64 {
	var t int64
	_, _, _ = procQueryCounter.Call(uintptr(unsafe.Pointer(&t)))
	return t
}

var ticksPerSecond = sync.OnceValue(func() int64 {
	var f int64
	_, _, _ = procQueryFrequency.Call(uintptr(unsafe.Pointer(&f)))
	return f
})

func sinceTicks(from int64) time.Duration {
	f := ticksPerSecond()
	if f <= 0 {
		return 0
	}
	return time.Duration(float64(ticks()-from) / float64(f) * float64(time.Second))
}

// consoleKind asks the console host, so it runs only for a measured call; a test
// counts the calls.
var consoleKind = func() string {
	if cp, _, _ := procGetConsoleCP.Call(); cp == 0 {
		return "none"
	}
	var pids [2]uint32 // the answer is the count, also when the list does not fit
	n, _, _ := procGetConsoleList.Call(uintptr(unsafe.Pointer(&pids[0])), uintptr(len(pids)))
	switch n {
	case 0:
		return ""
	case 1:
		return "alone"
	}
	return "shared"
}

// Sync flushes f to the disk and counts the wait as a stage.
func Sync(name string, f interface{ Sync() error }) error {
	defer Start(name)()
	return f.Sync()
}

func (r *recorder) add(name string, d time.Duration, n int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.stages[name]
	s.N += n
	s.Ms = round(s.Ms + float64(d)/float64(time.Millisecond))
	s.Max = max(s.Max, ms(d))
	r.stages[name] = s
}

// Finish writes the line of this call; a second Finish does nothing. A failure
// is silent: statistics never change the result of a call.
func Finish(exit int) {
	r := current.Load()
	if r == nil {
		return
	}
	r.mu.Lock()
	if r.done {
		r.mu.Unlock()
		return
	}
	r.done = true
	r.mu.Unlock()
	// Both belong to the call, so they come before its end is taken.
	var console string
	if !r.line.Spare {
		console = consoleKind()
	}
	if from := r.exiting.Load(); from != 0 {
		r.add("exit", sinceTicks(from), 1)
	}
	ended := time.Now()
	r.mu.Lock()
	l := r.line
	l.Console = console
	l.Stages = r.stages
	reason := r.reason
	r.stages = map[string]Stage{} // a goroutine that still runs writes here
	r.mu.Unlock()
	l.Hot, l.Samples = r.sampler.Stop()
	l.Exit = exit
	if exit != 0 {
		l.Reason = reason
	}
	l.Process = ReadUsage()
	l.Verb, l.Options = shape(r.args, r.known)
	l.Ms = ms(ended.Sub(r.created))
	l.OwnMs = ms(time.Since(ended))
	if exit == 0 && l.Ms < fastCallMs && l.Samples == 0 && len(l.Hot) == 0 {
		pruneZeroStages(&l)
	}
	if dir, err := Folder(); err == nil {
		_ = Append(dir, l.T, l)
	}
}

func pruneZeroStages(l *Line) {
	for name, st := range l.Stages {
		if st.Ms == 0 && st.Max == 0 {
			delete(l.Stages, name)
		}
	}
	if len(l.Stages) == 0 {
		l.Stages = nil
	}
}

// SwitchedOn reads the switch: the environment of the process, else the value of
// the signed-in user.
func SwitchedOn() bool {
	switch os.Getenv(EnvSwitch) {
	case "1":
		return true
	case "0":
		return false
	}
	k, err := regread.OpenUser(switchKey)
	if err != nil {
		return false
	}
	defer k.Close()
	v, err := k.Uint32(switchValue)
	return err == nil && v == 1
}

// Folder is where the lines of filedo.exe go. It is not the state folder: the
// switch is of the PC, so a host that moves that folder is measured as well, by
// design (FILEDO-1645). A host opts its child out with EnvSwitch "0" or moves the
// lines with EnvDir.
func Folder() (string, error) {
	if d := os.Getenv(EnvDir); d != "" {
		return d, nil
	}
	base, err := os.UserCacheDir() // %LOCALAPPDATA%
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "FileDO", "callstat"), nil
}

// Append adds v as one line to the file of the day of t. The line goes out in one
// append write, so lines of processes that end together do not mix. When the
// active file reaches segmentLimit it is rotated and gzip-compressed under a
// non-blocking lock. A full day takes no more lines, and the first line of a
// day removes the old files.
func Append(dir string, t time.Time, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return appendLines(dir, t, [][]byte{append(data, '\n')})
}

// appendLines writes lines, each ending in a newline, to the file of the day of t
// with one open for all of them (FILEDO-1682).
func appendLines(dir string, t time.Time, lines [][]byte) error {
	day := t.Format("20060102")
	path := filepath.Join(dir, "calls-"+day+".jsonl")
	st, err := os.Stat(path)
	if err != nil {
		if !os.IsNotExist(err) {
			return err
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
		archived := dayArchivedBytes(dir, day)
		if archived == 0 {
			tidy(dir, t)
		} else if archived >= dayLimit {
			return nil
		}
	} else {
		if st.Size() > dayLimit {
			return nil
		}
		if segmentLimit > 0 && segmentLimit <= dayLimit && st.Size() >= segmentLimit {
			if maybeRotate(dir, day, path) {
				return nil
			}
		}
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(bytes.Join(lines, nil))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

func tryLockFile(path string) (*os.File, bool) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, false
	}
	var ov windows.Overlapped
	err = windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &ov)
	if err != nil {
		_ = f.Close()
		return nil, false
	}
	return f, true
}

func unlockFile(f *os.File) {
	var ov windows.Overlapped
	_ = windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, &ov)
	_ = f.Close()
}

// maybeRotate rolls path into calls-<day>.<NNNN>.jsonl.rot and compresses it to
// .jsonl.gz. Returns true when the day's total budget is already full.
func maybeRotate(dir, day, path string) (full bool) {
	lock, ok := tryLockFile(filepath.Join(dir, "callstat.rot.lock"))
	if !ok {
		return false
	}
	defer unlockFile(lock)

	compressOrphans(dir, day)

	st, err := os.Stat(path)
	if err != nil || st.Size() < segmentLimit {
		return dayArchivedBytes(dir, day) >= dayLimit
	}
	archived := dayArchivedBytes(dir, day)
	if archived >= dayLimit || archived+st.Size() >= dayLimit {
		return true
	}

	seq := nextSegmentSeq(dir, day)
	rotPath := filepath.Join(dir, fmt.Sprintf("calls-%s.%04d.jsonl.rot", day, seq))
	gzPath := filepath.Join(dir, fmt.Sprintf("calls-%s.%04d.jsonl.gz", day, seq))
	if err := renameWithRetry(path, rotPath); err != nil {
		return false
	}
	_ = compressSegment(rotPath, gzPath)
	return false
}

func renameWithRetry(oldPath, newPath string) error {
	var err error
	for range 5 {
		if err = os.Rename(oldPath, newPath); err == nil {
			return nil
		}
		time.Sleep(2 * time.Millisecond)
	}
	return err
}

func nextSegmentSeq(dir, day string) int {
	prefix := "calls-" + day + "."
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 1
	}
	maxSeq := 0
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, prefix) {
			continue
		}
		rest := strings.TrimPrefix(name, prefix)
		numStr, _, ok := strings.Cut(rest, ".")
		if !ok {
			continue
		}
		if seq, err := strconv.Atoi(numStr); err == nil && seq > maxSeq {
			maxSeq = seq
		}
	}
	return maxSeq + 1
}

func compressOrphans(dir, day string) {
	rots, _ := filepath.Glob(filepath.Join(dir, "calls-"+day+".*.jsonl.rot"))
	for _, rot := range rots {
		gz := strings.TrimSuffix(rot, ".rot") + ".gz"
		_ = os.Remove(gz + ".tmp")
		_ = compressSegment(rot, gz)
	}
}

func compressSegment(rotPath, gzPath string) error {
	in, err := os.Open(rotPath)
	if err != nil {
		return err
	}
	tmpPath := gzPath + ".tmp"
	out, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		_ = in.Close()
		return err
	}
	gw := gzip.NewWriter(out)
	_, copyErr := io.Copy(gw, in)
	gwErr := gw.Close()
	outErr := out.Close()
	inErr := in.Close()
	if copyErr != nil || gwErr != nil || outErr != nil || inErr != nil {
		_ = os.Remove(tmpPath)
		if copyErr != nil {
			return copyErr
		}
		if gwErr != nil {
			return gwErr
		}
		if outErr != nil {
			return outErr
		}
		return inErr
	}
	if err := os.Rename(tmpPath, gzPath); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	_ = os.Remove(rotPath)
	return nil
}

func dayArchivedBytes(dir, day string) int64 {
	var total int64
	matches, _ := filepath.Glob(filepath.Join(dir, "calls-"+day+".*.jsonl.gz"))
	for _, m := range matches {
		if st, err := os.Stat(m); err == nil {
			total += st.Size()
		}
	}
	if st, err := os.Stat(filepath.Join(dir, "calls-"+day+".jsonl.gz")); err == nil {
		total += st.Size()
	}
	return total
}

func fileDay(base string) (string, bool) {
	if !strings.HasPrefix(base, "calls-") || len(base) < len("calls-20060102.") {
		return "", false
	}
	day := base[len("calls-") : len("calls-")+8]
	if base[len("calls-")+8] != '.' {
		return "", false
	}
	for i := range 8 {
		if day[i] < '0' || day[i] > '9' {
			return "", false
		}
	}
	return day, true
}

func isCallstatFile(name string) bool {
	if _, ok := fileDay(name); !ok {
		return false
	}
	return strings.HasSuffix(name, ".jsonl") ||
		strings.HasSuffix(name, ".jsonl.gz") ||
		strings.HasSuffix(name, ".jsonl.rot") ||
		strings.HasSuffix(name, ".jsonl.gz.tmp")
}

// tidy removes the days past keepDays, and the oldest ones while the rest is
// larger than folderLimit.
func tidy(dir string, now time.Time) {
	oldestDay := now.AddDate(0, 0, -keepDays).Format("20060102")
	today := now.Format("20060102")
	entries, err := os.ReadDir(dir) // sorted: oldest day first
	if err != nil {
		return
	}
	var total int64
	for i := len(entries) - 1; i >= 0; i-- {
		name := entries[i].Name()
		if !isCallstatFile(name) {
			continue
		}
		day, _ := fileDay(name)
		if day >= today {
			continue
		}
		full := filepath.Join(dir, name)
		if strings.HasSuffix(name, ".jsonl.gz.tmp") {
			_ = os.Remove(full)
			continue
		}
		if info, err := entries[i].Info(); err == nil {
			total += info.Size()
		}
		if day < oldestDay || total > folderLimit {
			_ = os.Remove(full)
		}
	}
}

// bareWords are the words without dashes that are options, not names.
var bareWords = map[string]bool{
	"to": true, "replace": true, "nohist": true, "json": true, "info": true, "short": true, "health": true, "y": true,
	"level": true, "status": true, "del": true, "all": true,
}

// hostOptions are the options of a host program, which the catalog does not list.
var hostOptions = map[string]bool{
	"--events": true, "--no-ui": true, "--pause": true, "--no-history": true, "--logon-task": true,
	"--run-id": true, "--origin": true,
}

// groups are the verbs whose next word names the operation.
var groups = map[string]bool{"query": true, "archive": true, "vd": true, "job": true, "run": true, "undo": true}

// shared are the options any call may put before its verb; true: a value follows.
var shared = map[string]bool{
	"--json": false, "nohist": false, "--record-history": false, "--events": true, "--run-id": true, "--origin": true, "--pause": false, "--no-ui": false, "--no-history": false, "--quiet": false,
	"--yes": false, "--dry-run": false, "--stop-file": true, "--receipt": true, "--max-files": true, "--max-bytes": true,
	"--max-duration": true, "--retry-locked": true,
}

// verbFirst puts the shared options that stand before the verb behind it.
func verbFirst(args []string) []string {
	var before []string
	for i := 0; i < len(args); i++ {
		name, _, valued := strings.Cut(args[i], "=")
		follows, ok := shared[name]
		if !ok {
			return append(args[i:len(args):len(args)], before...)
		}
		before = append(before, name)
		if follows && !valued {
			i++
		}
	}
	return args // options only
}

// shape is the call without anything the user named: the verb and the options. An
// option nobody knows is "--?": a password may begin with dashes.
func shape(args []string, known func(string) bool) (verb string, options []string) {
	if len(args) == 0 {
		return "", nil
	}
	args = verbFirst(args)
	verb = "(target)" // `filedo <path> info`: the first word is a name
	rest := args
	if word(args[0]) && known(args[0]) {
		verb, rest = args[0], args[1:]
		if groups[verb] && len(rest) > 0 && word(rest[0]) && known(verb+" "+rest[0]) {
			verb, rest = verb+" "+rest[0], rest[1:]
		}
	}
	for _, a := range rest {
		if name, _, _ := strings.Cut(a, "="); strings.HasPrefix(name, "--") && word(name[2:]) {
			if !known(name) && !hostOptions[name] {
				name = "--?"
			}
			options = append(options, name)
		} else if bareWords[a] {
			options = append(options, a)
		}
	}
	return verb, options
}

// word reports a lower-case command word; a path has other characters.
func word(s string) bool {
	if len(s) < 2 || len(s) > 24 {
		return false
	}
	for _, c := range s {
		if (c < 'a' || c > 'z') && c != '-' {
			return false
		}
	}
	return true
}

// parent asks for this process alone; os.Getppid lists every process of the PC, about 6 ms.
func parent() int {
	var info windows.PROCESS_BASIC_INFORMATION
	if windows.NtQueryInformationProcess(windows.CurrentProcess(), windows.ProcessBasicInformation,
		unsafe.Pointer(&info), uint32(unsafe.Sizeof(info)), nil) != nil {
		return 0
	}
	return int(info.InheritedFromUniqueProcessId)
}

func processCreated(now time.Time) time.Time {
	var created, exit, kernel, user windows.Filetime
	if windows.GetProcessTimes(windows.CurrentProcess(), &created, &exit, &kernel, &user) != nil {
		return now
	}
	return time.Unix(0, created.Nanoseconds())
}

func ms(d time.Duration) float64 { return round(float64(d) / float64(time.Millisecond)) }

func round(v float64) float64 { return math.Round(v*1000) / 1000 }

// Usage is what the process has used up to now.
type Usage struct {
	UserMs     float64 `json:"userMs"`
	KernelMs   float64 `json:"kernelMs"`
	Reads      uint64  `json:"reads"`
	ReadBytes  uint64  `json:"readBytes"`
	Writes     uint64  `json:"writes"`
	WriteBytes uint64  `json:"writeBytes"`
	OtherOps   uint64  `json:"otherOps"` // opens, attribute reads, flushes, folder reads
	PeakMB     float64 `json:"peakMB"`
	Faults     uint32  `json:"faults"`
	GCs        uint32  `json:"gcs"`
	GCPauseMs  float64 `json:"gcPauseMs"`
}

var (
	kernel32          = windows.NewLazySystemDLL("kernel32.dll")
	procGetIOCounters = kernel32.NewProc("GetProcessIoCounters")
	procGetMemoryInfo = kernel32.NewProc("K32GetProcessMemoryInfo")

	procQueryCounter   = kernel32.NewProc("QueryPerformanceCounter")
	procQueryFrequency = kernel32.NewProc("QueryPerformanceFrequency")
	procGetConsoleCP   = kernel32.NewProc("GetConsoleCP")
	procGetConsoleList = kernel32.NewProc("GetConsoleProcessList")
)

// ReadUsage reads the counters of this process.
func ReadUsage() Usage {
	var u Usage
	self := windows.CurrentProcess()
	var created, exit, kernel, user windows.Filetime
	if windows.GetProcessTimes(self, &created, &exit, &kernel, &user) == nil {
		u.KernelMs, u.UserMs = ticksMs(kernel), ticksMs(user)
	}
	readCounters(self, &u)
	// debug.ReadGCStats does not stop the world, unlike runtime.ReadMemStats (FILEDO-1683).
	var gc debug.GCStats
	debug.ReadGCStats(&gc)
	u.GCs, u.GCPauseMs = uint32(gc.NumGC), ms(gc.PauseTotal)
	return u
}

// ticksMs reads a FILETIME that is a length of time, in 100 ns ticks.
func ticksMs(t windows.Filetime) float64 {
	return round(float64(uint64(t.HighDateTime)<<32|uint64(t.LowDateTime)) / 1e4)
}
