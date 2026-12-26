//go:build windows

package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"filedo/drivehealth"
	"filedo/hvguests"
	"filedo/servwire"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// The log of the questions that need administrator rights: one file a day, one
// line a question. A line holds no path, no file name and no part of an answer.
const (
	questionsFolder = "questions"
	questionDay     = "20060102"
	questionExt     = ".jsonl"
	overExt         = ".over" // how many questions came after a day's file was full
	questionDays    = 14
	questionLimit   = 5 << 20
	fullReserve     = 200 // room kept for the line that says the file is full

	outcomeFull     = "log-full"
	outcomeAnswered = "answered"
	outcomeAsked    = "asked" // a change that is about to be made
	kindUnknown     = "unknown"
	kindLog         = "log" // a line the log writes about itself
)

var errLogFull = errors.New("the questions log of this day is full")

// questionLine is one line of the log.
type questionLine struct {
	T       time.Time `json:"t"`
	Kind    string    `json:"kind"`
	Program string    `json:"program,omitempty"` // image name and process number of the caller
	Outcome string    `json:"outcome"`
	Skipped int       `json:"skipped,omitempty"` // questions an earlier day had no room for
}

type questionLog struct {
	dir   string
	now   func() time.Time
	limit int64

	mu  sync.Mutex
	day string // the day already tidied
}

// openQuestionLog tidies the folder. The log is returned also with an error:
// every add tries again.
func openQuestionLog(dir string, now func() time.Time) (*questionLog, error) {
	l := &questionLog{dir: dir, now: now, limit: questionLimit}
	return l, l.tidy()
}

func (l *questionLog) tidy() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.newDay(l.now())
}

// run tidies the folder at the change of the day, also when nothing is asked.
func (l *questionLog) run(ctx context.Context) {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			_ = l.tidy() // a failure shows at the next question
		}
	}
}

// newDay removes the files older than the kept days and carries the count of a
// full day into the file of this one. The caller holds mu.
func (l *questionLog) newDay(now time.Time) error {
	day := now.Format(questionDay)
	if day == l.day {
		return nil
	}
	if err := os.MkdirAll(l.dir, 0o700); err != nil {
		return err
	}
	entries, err := os.ReadDir(l.dir)
	if err != nil {
		return err
	}
	oldest := now.AddDate(0, 0, -questionDays).Format(questionDay)
	for _, e := range entries {
		ext := filepath.Ext(e.Name())
		of := strings.TrimSuffix(e.Name(), ext)
		if _, err := time.Parse(questionDay, of); err != nil || (ext != questionExt && ext != overExt) {
			continue
		}
		path := filepath.Join(l.dir, e.Name())
		switch {
		case of < oldest:
			if err := os.Remove(path); err != nil {
				return err
			}
		case ext == overExt && of < day:
			if n := readCount(path); n > 0 {
				if err := l.write(day, questionLine{T: now, Kind: kindLog, Outcome: outcomeFull, Skipped: n}); err != nil {
					return err
				}
			}
			if err := os.Remove(path); err != nil {
				return err
			}
		}
	}
	l.day = day
	return nil
}

// add notes one question. An error means that no line of it was written, and
// then the question must not be answered.
func (l *questionLog) add(kind, program, outcome string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if err := l.newDay(now); err != nil {
		return err
	}
	day := now.Format(questionDay)
	line := questionLine{T: now, Kind: kind, Program: program, Outcome: outcome}
	data, err := json.Marshal(line)
	if err != nil {
		return err
	}
	var size int64
	switch st, err := os.Stat(filepath.Join(l.dir, day+questionExt)); {
	case err == nil:
		size = st.Size()
	case !errors.Is(err, fs.ErrNotExist):
		return err
	}
	over := filepath.Join(l.dir, day+overExt)
	_, overErr := os.Stat(over)
	full := overErr == nil
	if !full && size+int64(len(data))+1 <= l.limit-fullReserve {
		return l.write(day, line)
	}
	n := 0
	if full {
		n = readCount(over)
	} else if err := l.write(day, questionLine{T: now, Kind: kindLog, Outcome: outcomeFull}); err != nil {
		return err
	}
	if err := os.WriteFile(over, []byte(strconv.Itoa(n+1)), 0o600); err != nil {
		return err
	}
	return errLogFull
}

func (l *questionLog) write(day string, line questionLine) error {
	data, err := json.Marshal(line)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(l.dir, day+questionExt), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(append(data, '\n'))
	return errors.Join(err, f.Close())
}

func readCount(path string) int {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(string(data))
	return n
}

// withoutPath drops the path of a file error: the service log holds no names.
func withoutPath(err error) error {
	var p *fs.PathError
	if errors.As(err, &p) {
		return p.Err
	}
	return err
}

// callerProgram is the image name and number of the process at the other end of
// the pipe. It is for the reader of the log only and decides nothing.
func callerProgram(pid uint32) string {
	name := kindUnknown
	if pid != 0 {
		if h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid); err == nil {
			defer windows.CloseHandle(h)
			buf := make([]uint16, 32768)
			n := uint32(len(buf))
			if windows.QueryFullProcessImageName(h, 0, &buf[0], &n) == nil {
				name = filepath.Base(windows.UTF16ToString(buf[:n]))
			}
		}
	}
	return fmt.Sprintf("%s (%d)", name, pid)
}

// note writes the line of a question and reports whether it is there.
func (v *volumeSet) note(ctx context.Context, kind, outcome string) bool {
	if v.questions == nil {
		return false
	}
	err := v.questions.add(kind, callerProgram(servwire.ClientPID(ctx)), outcome)
	if err != nil && v.logf != nil {
		v.logf("questions: %v", withoutPath(err))
	}
	return err == nil
}

// handleQuestion answers a question that needs administrator rights. None is
// answered without its line in the log.
func (v *volumeSet) handleQuestion(ctx context.Context, req *servwire.Request) *servwire.Answer {
	return v.question(ctx, req, 0)
}

// question is handleQuestion with the caller's token, which "locked-file" needs.
func (v *volumeSet) question(ctx context.Context, req *servwire.Request, caller windows.Token) *servwire.Answer {
	if req.Op == servwire.OpVMChange && !v.noAdmin {
		return v.changeGuest(ctx, req, caller) // it acts, so it notes before it does
	}
	a := servwire.Refuse(servwire.RefusalBadRequest) // this question has no answer yet
	switch {
	case v.noAdmin:
		a.Refusal = servwire.RefusalSwitchedOff
	case req.Op == servwire.OpHealth && servwire.IsDriveName(req.Drive):
		a = &servwire.Answer{Protocol: servwire.Protocol, OK: true, Health: v.driveHealth(ctx, req.Drive+`\`)}
	case req.Op == servwire.OpProcesses:
		if found, err := processes(ctx, req.Processes); err != nil {
			a.Refusal = servwire.RefusalFailed
		} else {
			a = &servwire.Answer{Protocol: servwire.Protocol, OK: true, Processes: found}
		}
	case req.Op == servwire.OpHolders && req.Path != "":
		a = v.holders(ctx, req.Path)
	case req.Op == servwire.OpEvents && req.Channel != "":
		a = v.events(ctx, req)
	case req.Op == servwire.OpLockedFile && req.FileID != "":
		a = v.lockedFile(ctx, req, caller)
	case req.Op == servwire.OpVMs:
		a = v.guests(ctx)
	}
	outcome := a.Refusal
	if a.OK {
		outcome = outcomeAnswered
	}
	if !v.note(ctx, req.Op, outcome) {
		if a.Body != nil {
			a.Body.Close()
		}
		return servwire.Refuse(servwire.RefusalFailed)
	}
	return a
}

// driveHealth reads the counters with the service's own rights.
func (v *volumeSet) driveHealth(ctx context.Context, root string) *drivehealth.Counters {
	if v.readHealth != nil {
		return v.readHealth(ctx, root)
	}
	return drivehealth.Query(ctx, root)
}

// changeGuest changes the state of one Hyper-V guest for the allowed account
// (FILEDO-1440). The client's own check of the owner's switch can be skipped by
// writing to the pipe, so the service reads the switch of the calling account
// itself. A change that cannot be noted is not made: the line comes before the
// act, and the line about how it ended is kept when there is room for it. No
// line holds the guest's name.
func (v *volumeSet) changeGuest(ctx context.Context, req *servwire.Request, caller windows.Token) *servwire.Answer {
	kind := "vm-" + req.Change
	on := v.ownerSwitch
	if on == nil {
		on = callerSwitchOn
	}
	if !on(caller) {
		if !v.note(ctx, kind, servwire.RefusalNotAllowed) {
			return servwire.Refuse(servwire.RefusalFailed)
		}
		return servwire.Refuse(servwire.RefusalNotAllowed)
	}
	if !v.note(ctx, kind, outcomeAsked) {
		return servwire.Refuse(servwire.RefusalFailed)
	}
	apply := v.applyGuest
	if apply == nil {
		apply = hvguests.Apply
	}
	o := apply(ctx, req.Change, req.Guest, time.Duration(req.WaitSeconds)*time.Second)
	outcome := outcomeAnswered
	if o.Exit != 0 {
		outcome = servwire.RefusalFailed
	}
	v.note(ctx, kind, outcome) // the change is made: its answer is not withheld
	return &servwire.Answer{Protocol: servwire.Protocol, OK: true, VMChange: &o}
}

// switchKeyPath is the key of the owner's switch in an account's hive. A
// variable so a test can point it at a scratch key.
var switchKeyPath = hvguests.SwitchKey

// callerSwitchOn reads the owner's switch in the registry hive of the account
// that asked. Nothing is written there; what cannot be read is off.
func callerSwitchOn(caller windows.Token) bool {
	if caller == 0 {
		return false
	}
	user, err := caller.GetTokenUser()
	if err != nil {
		return false
	}
	return hvguests.SwitchOn(registry.USERS, user.User.Sid.String()+`\`+switchKeyPath)
}

// guests lists the Hyper-V guests; nothing here acts on one (FILEDO-1107).
func (v *volumeSet) guests(ctx context.Context) *servwire.Answer {
	read := v.readGuests
	if read == nil {
		read = hvguests.Read
	}
	found, err := read(ctx)
	if err != nil {
		return servwire.Refuse(servwire.RefusalFailed)
	}
	return &servwire.Answer{Protocol: servwire.Protocol, OK: true, VMs: &servwire.VMs{Guests: found}}
}

// refused notes a request the channel refused by itself. Only a name of the
// closed list is ever written, never the caller's own words.
func (v *volumeSet) refused(ctx context.Context, op, refusal string, _ windows.Token) {
	switch {
	case servwire.IsBaseOp(op):
		return
	case servwire.IsAdminOp(op):
	case op == "":
		op = servwire.RefusalBadRequest
	default:
		op = kindUnknown
	}
	v.note(ctx, op, refusal)
}

// readQuestions returns the kept lines, oldest first, and how many cannot be read.
func readQuestions(dir string) (lines []questionLine, damaged int, err error) {
	lines = []questionLine{}
	names, err := filepath.Glob(filepath.Join(dir, "*"+questionExt))
	if err != nil {
		return lines, 0, err
	}
	slices.Sort(names)
	for _, name := range names {
		f, err := os.Open(name)
		if errors.Is(err, fs.ErrNotExist) {
			continue // the service removed it meanwhile
		}
		if err != nil {
			return lines, damaged, err
		}
		s := bufio.NewScanner(f)
		for s.Scan() {
			var line questionLine
			if json.Unmarshal(s.Bytes(), &line) != nil {
				damaged++
				continue
			}
			lines = append(lines, line)
		}
		if err := errors.Join(s.Err(), f.Close()); err != nil {
			return lines, damaged, err
		}
	}
	return lines, damaged, nil
}

func questions(asJSON bool, out io.Writer) error {
	dirs, err := fixedFolders()
	if err != nil {
		return err
	}
	there, err := present(dirs.data)
	if err != nil {
		return err
	}
	if !there {
		return failf(exitNotReady, "the service is not installed")
	}
	return printQuestions(filepath.Join(dirs.data, questionsFolder), asJSON, out)
}

func printQuestions(dir string, asJSON bool, out io.Writer) error {
	lines, damaged, err := readQuestions(dir)
	if err != nil {
		return err
	}
	if asJSON {
		e := json.NewEncoder(out)
		e.SetIndent("", "  ")
		return e.Encode(lines)
	}
	if len(lines) == 0 {
		fmt.Fprintln(out, "No question was noted.")
	}
	for _, l := range lines {
		fmt.Fprintf(out, "%s  %-11s %-12s %s", l.T.Local().Format("2006-01-02 15:04:05"), l.Kind, l.Outcome, l.Program)
		if l.Skipped > 0 {
			fmt.Fprintf(out, "%d question(s) of an earlier day had no room", l.Skipped)
		}
		fmt.Fprintln(out)
	}
	if damaged > 0 {
		fmt.Fprintf(out, "%d damaged line(s) left out.\n", damaged)
	}
	return nil
}
