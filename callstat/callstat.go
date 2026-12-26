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
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"runtime"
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

	keepDays = 14
)

// A busy day of agents made 610,000 calls, 512 MB of lines, by 22:55 (FILEDO-1185).
// scripts/call-statistics.ps1 names the first limit in its status.
var (
	dayLimit    int64 = 2 << 30
	folderLimit int64 = 6 << 30 // of the days before the new one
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
// detail inside them.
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
	StartMs float64          `json:"startMs"`
	Ms      float64          `json:"ms"`
	OwnMs   float64          `json:"ownMs"`
	Stages  map[string]Stage `json:"stages,omitempty"`
	Process Usage            `json:"process"`
	Hot     []Hot            `json:"hot,omitempty"`
	Samples int              `json:"samples,omitempty"`
}

type recorder struct {
	begun   time.Time
	created time.Time
	line    Line
	args    []string
	known   func(string) bool
	sampler *Sampler

	mu     sync.Mutex
	stages map[string]Stage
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
	created := Called
	if created.IsZero() {
		created = processCreated(now)
	}
	r := &recorder{begun: now, created: created, args: args, known: known, stages: map[string]Stage{}}
	r.line = Line{
		V: 1, T: r.created, Program: program, Version: version, PID: os.Getpid(), Parent: parent(),
		StartMs: ms(now.Sub(r.created)),
	}
	r.sampler = StartSampler()
	current.Store(r)
}

func nothing() {}

// Start marks the start of a stage; the returned function ends it. Stages of one
// name add up, also from several goroutines.
func Start(name string) func() {
	r := current.Load()
	if r == nil {
		return nothing
	}
	from := time.Now()
	return func() { r.add(name, time.Since(from), 1) }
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
	ended := time.Now()
	r.mu.Lock()
	if r.done {
		r.mu.Unlock()
		return
	}
	r.done = true
	l := r.line
	l.Stages = r.stages
	r.stages = map[string]Stage{} // a goroutine that still runs writes here
	r.mu.Unlock()
	l.Hot, l.Samples = r.sampler.Stop()
	l.Exit = exit
	l.Process = ReadUsage()
	l.Verb, l.Options = shape(r.args, r.known)
	l.Ms = ms(ended.Sub(r.created))
	l.OwnMs = ms(time.Since(ended))
	if dir, err := Folder(); err == nil {
		_ = Append(dir, l.T, l)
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

// Folder is where the lines of filedo.exe go. It is not the state folder: a host
// that moves that folder is measured as well.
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
// append write, so lines of processes that end together do not mix. A full day
// takes no more lines, and the first line of a day removes the old files.
func Append(dir string, t time.Time, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	path := filepath.Join(dir, "calls-"+t.Format("20060102")+".jsonl")
	st, err := os.Stat(path)
	if err != nil {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
		tidy(dir, t)
	} else if st.Size() > dayLimit {
		return nil
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(append(data, '\n'))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// tidy removes the days past keepDays, and the oldest ones while the rest is
// larger than folderLimit.
func tidy(dir string, now time.Time) {
	oldest := "calls-" + now.AddDate(0, 0, -keepDays).Format("20060102") + ".jsonl"
	files, _ := filepath.Glob(filepath.Join(dir, "calls-????????.jsonl")) // sorted: the oldest day first
	var total int64
	for i := len(files) - 1; i >= 0; i-- {
		if st, err := os.Stat(files[i]); err == nil {
			total += st.Size()
		}
		if filepath.Base(files[i]) < oldest || total > folderLimit {
			_ = os.Remove(files[i])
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
}

// groups are the verbs whose next word names the operation.
var groups = map[string]bool{"query": true, "archive": true, "vd": true, "job": true, "run": true, "undo": true}

// shared are the options any call may put before its verb; true: a value follows.
var shared = map[string]bool{
	"--json": false, "nohist": false, "--record-history": false, "--events": false, "--no-ui": false, "--no-history": false, "--quiet": false,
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
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	u.GCs, u.GCPauseMs = m.NumGC, ms(time.Duration(m.PauseTotalNs))
	return u
}

// ticksMs reads a FILETIME that is a length of time, in 100 ns ticks.
func ticksMs(t windows.Filetime) float64 {
	return round(float64(uint64(t.HighDateTime)<<32|uint64(t.LowDateTime)) / 1e4)
}
