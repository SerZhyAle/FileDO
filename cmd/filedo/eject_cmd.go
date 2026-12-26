//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"golang.org/x/sys/windows"

	"filedo/driveeject"
	"filedo/fileholders"
	"filedo/procinfo"
)

// `filedo eject <drive>` lets a USB stick, a memory card or an external disk go,
// as the "Safely remove hardware" icon does, and names the programs that keep
// it when Windows says no (FILEDO-1067). It never closes a program and never
// takes a drive away by force.

const (
	ejectUsage = "filedo eject <drive> [--retry-locked <duration>] [--dry-run] [--json]"

	// ejectTime bounds the request: a driver or a program that does not answer
	// must not hang the command.
	ejectTime = 30 * time.Second

	systemPID = 4
)

// ejectDevice is what the command needs of driveeject.Device; the tests put
// their own in.
type ejectDevice struct {
	name      string
	letters   []string
	removable bool
	eject     func(context.Context) error
}

var (
	findEjectDevice = func(letter byte) (*ejectDevice, error) {
		d, err := driveeject.Find(letter)
		if err != nil {
			return nil, err
		}
		return &ejectDevice{name: d.Name, letters: d.Letters, removable: d.Removable, eject: d.Eject}, nil
	}
	ejectMounts    = ejectOwnMounts
	ejectProcesses = func() ([]procinfo.ProcessEntry, error) {
		all, _, err := procinfo.Snapshot(context.Background(), procinfo.SnapshotOptions{
			IncludeDetails: true,
			Want: func(_ uint32, name string) bool {
				return strings.HasPrefix(strings.ToLower(name), "filedo")
			},
		})
		return all, err
	}
)

func ejectOwnMounts() ([]vdMountRow, error) {
	s, err := vdLoadState()
	if err != nil {
		return nil, err
	}
	return s.Mounts, nil
}

func parseEjectArgs(args []string) (byte, error) {
	target := ""
	for _, arg := range args {
		switch strings.ToLower(arg) {
		case "nohist", "no_history", "--":
			continue
		}
		if strings.HasPrefix(arg, "-") {
			return 0, exitClassf(10, "unknown option %q for eject (supported: --retry-locked, --dry-run, --json)", arg)
		}
		if target != "" {
			return 0, exitClassf(10, "eject takes one drive at a time: %s", ejectUsage)
		}
		target = arg
	}
	t := strings.TrimRight(strings.TrimSpace(target), `\/`)
	if len(t) == 2 && t[1] == ':' {
		t = t[:1]
	}
	if len(t) != 1 || !isASCIILetter(t) {
		if target == "" {
			return 0, exitClassf(10, "eject needs a drive letter: %s", ejectUsage)
		}
		return 0, exitClassf(10, "eject takes a drive letter such as E:, not %q", target)
	}
	return strings.ToUpper(t)[0], nil
}

// ejectBusyJobs names the running FileDO programs whose command line has a path
// on one of the drives.
func ejectBusyJobs(all []procinfo.ProcessEntry, letters []string, self uint32) []procinfo.ProcessEntry {
	// The FileDO window or Commander that asks for the eject may have been
	// started on this drive; that is not a job on it.
	var asker uint32
	for _, p := range all {
		if p.PID == self {
			asker = p.ParentPID
		}
	}
	var busy []procinfo.ProcessEntry
	for _, p := range all {
		if p.PID == asker && isFileDoWindow(p.Name) {
			continue
		}
		if p.PID == self {
			continue
		}
		for _, letter := range letters {
			if namesDrive(p.CommandLine, letter) {
				busy = append(busy, p)
				break
			}
		}
	}
	return busy
}

func isFileDoWindow(name string) bool {
	return strings.EqualFold(name, "filedo_win.exe") || strings.EqualFold(name, "filedo_commander.exe")
}

// namesDrive finds "E:" as the beginning of a path, not as the end of a word.
func namesDrive(line, drive string) bool {
	line, drive = strings.ToUpper(line), strings.ToUpper(drive)
	for from := 0; ; {
		i := strings.Index(line[from:], drive)
		if i < 0 {
			return false
		}
		i += from
		if i == 0 || !isASCIILetter(line[i-1:i]) && line[i-1] != '-' {
			return true
		}
		from = i + len(drive)
	}
}

func joinAnd(words []string) string {
	if len(words) < 2 {
		return strings.Join(words, "")
	}
	return strings.Join(words[:len(words)-1], ", ") + " and " + words[len(words)-1]
}

// planEject checks everything that can be known before Windows is asked.
func planEject(letter byte) (*ejectDevice, error) {
	drive := string(rune(letter)) + ":"
	root, err := windows.UTF16PtrFromString(drive + `\`)
	if err != nil {
		return nil, err
	}
	kind := windows.GetDriveType(root)
	if mounts, merr := ejectMounts(); merr == nil {
		for _, m := range mounts {
			if m.Letter != "" && strings.EqualFold(m.Letter[:1], drive[:1]) {
				return nil, linkRefusal(10, reasonBadArgument, "%s is a FileDO virtual disk; unmount it with: filedo vd unmount %s", drive, drive)
			}
		}
	}
	switch kind {
	case windows.DRIVE_NO_ROOT_DIR:
		if mask, merr := windows.GetLogicalDrives(); merr != nil || mask&(1<<(letter-'A')) == 0 {
			return nil, exitClassf(11, "there is no drive %s", drive)
		}
	case windows.DRIVE_REMOTE:
		return nil, linkRefusal(10, reasonBadArgument, "%s is a network drive, not a removable one", drive)
	case windows.DRIVE_CDROM:
		return nil, linkRefusal(10, reasonBadArgument, "%s is an optical drive, not a removable one", drive)
	}
	if isSystemVolumeRoot(drive + `\`) {
		return nil, linkRefusal(12, reasonProtectedTarget, "%s holds Windows and is never removed", drive)
	}
	d, err := findEjectDevice(letter)
	if errors.Is(err, driveeject.ErrNotDisk) {
		return nil, linkRefusal(10, reasonBadArgument, "%s is not a drive of its own (a folder or a virtual drive stands behind the letter)", drive)
	} else if err != nil {
		return nil, preRunError(fmt.Errorf("eject: cannot ask Windows about %s: %w", drive, err))
	}
	for _, l := range d.letters {
		if isSystemVolumeRoot(l + `\`) {
			return nil, linkRefusal(12, reasonProtectedTarget, "%s is on the same disk as Windows (%s) and is never removed", drive, l)
		}
	}
	if !d.removable && kind != windows.DRIVE_REMOVABLE {
		return nil, linkRefusal(12, reasonProtectedTarget, "%s (%s) is an internal drive: Windows does not expect it to be taken out", drive, d.name)
	}
	return d, nil
}

func ejectHolders(letters []string) []fileholders.Holder {
	var files []string
	for _, l := range letters {
		if found, _, _, err := holdersFiles(l+`\`, holdersDefaultMaxFiles); err == nil {
			files = append(files, found...)
		}
	}
	if len(files) == 0 {
		return nil
	}
	holders, refused, err := fileholders.FindAll(files)
	if err != nil {
		return nil
	}
	if len(refused) > 0 {
		holders, _ = askHolders(holders, refused)
	}
	return holders
}

const ejectNobodyNamed = "no program could be named; a console or an Explorer window that stands in a folder of the drive keeps it too"

// ejectRefused turns the answer of Windows into one for a person.
func ejectRefused(drive string, letters []string, err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return exitClassf(2, "Windows did not answer within %d s whether %s may go; do not pull it out yet - try the \"Safely remove hardware\" icon by the clock", int(ejectTime.Seconds()), drive)
	}
	var r *driveeject.Refusal
	if !errors.As(err, &r) || !r.InUse() {
		return fmt.Errorf("drive %s was not removed: %w. Do not pull it out yet - try the \"Safely remove hardware\" icon by the clock", drive, err)
	}
	var holders []fileholders.Holder
	for _, h := range ejectHolders(letters) {
		if h.PID != systemPID { // Windows itself keeps files on every drive and lets them go
			holders = append(holders, h)
		}
	}
	runData("holders", append([]fileholders.Holder{}, holders...))
	if r.By != "" {
		runData("refusedBy", r.By)
	}
	if len(holders) == 0 {
		return linkRefusal(12, reasonFileInUse, "%s is still in use, so Windows keeps it: %s. Close it and try again", drive, ejectNobodyNamed)
	}
	names := make([]string, len(holders))
	for i, h := range holders {
		names[i] = fmt.Sprintf("%s (PID %d)", h.Name, h.PID)
	}
	word := "holds"
	if len(names) > 1 {
		word = "hold"
	}
	return linkRefusal(12, reasonFileInUse, "%s is still in use: %s %s a file there. Close it and try again", drive, joinAnd(names), word)
}

// ejectJob is a running FileDO program that works on the drive.
type ejectJob struct {
	PID         uint32 `json:"pid"`
	CommandLine string `json:"commandLine"`
}

// refuseBusyDrive names a FileDO job that still works on one of the drives. A
// process list Windows does not give is no reason to stay: the open files of
// the job keep the drive then.
func refuseBusyDrive(letters []string) ([]ejectJob, error) {
	all, _ := ejectProcesses()
	jobs := ejectBusyJobs(all, letters, windows.GetCurrentProcessId())
	if len(jobs) == 0 {
		return nil, nil
	}
	list, first := []ejectJob{}, jobs[0]
	for _, j := range jobs {
		list = append(list, ejectJob{j.PID, j.CommandLine})
	}
	return list, linkRefusal(12, reasonFileInUse, "a FileDO job is still working on drive %s - %s (PID %d). Wait for its end or stop it, then try again",
		joinAnd(letters), first.CommandLine, first.PID)
}

// release asks Windows to let the drive go, again and again within the time of
// --retry-locked while something still uses it. Only the last answer names the
// holders: finding them reads the whole drive.
func (d *ejectDevice) release(drive string) error {
	until := time.Now().Add(activeLockRetryBudget())
	for {
		jobs, err := refuseBusyDrive(d.letters)
		inUse := err != nil
		if !inUse {
			ctx, cancel := context.WithTimeout(context.Background(), ejectTime)
			eerr := d.eject(ctx)
			cancel()
			if eerr == nil {
				return nil
			}
			var r *driveeject.Refusal
			inUse = errors.As(eerr, &r) && r.InUse()
			if !inUse || !time.Now().Before(until) {
				return ejectRefused(drive, d.letters, eerr)
			}
		}
		if !time.Now().Before(until) {
			runData("jobs", jobs)
			return err
		}
		if runStopRequested() {
			return errRunStopped
		}
		time.Sleep(min(time.Second, max(time.Until(until), 10*time.Millisecond)))
	}
}

func handleEjectCommand(args []string, hl *HistoryLogger) error {
	letter, err := parseEjectArgs(args)
	if err != nil {
		usageFailure("eject", append([]string{"eject"}, args...), "%v", err)
		return err
	}
	drive := string(rune(letter)) + ":"
	hl.SetCommand("eject", drive, "eject")
	beginRun(runActs, "eject", drive, append([]string{"eject"}, args...))
	if err := validatePlanOutForNonCD("eject"); err != nil {
		return err
	}
	restoreModes, err := applyPendingRunModes("eject")
	if err != nil {
		return err
	}
	defer restoreModes()

	d, err := planEject(letter)
	if err != nil {
		return err
	}
	runData("drive", drive)
	runData("drives", d.letters)
	runData("device", d.name)
	what := joinAnd(d.letters)
	if d.name != "" {
		what += " (" + d.name + ")"
	}

	if isDryRun() {
		if jobs, err := refuseBusyDrive(d.letters); err != nil {
			runData("jobs", jobs)
			return err
		}
		summary := fmt.Sprintf("Dry run (eject): would ask Windows to let %s go; nothing was removed.", what)
		runData("dryRun", true)
		runData("summary", summary)
		runSummary(summary)
		fmt.Println(summary)
		return nil
	}
	if runStopRequested() {
		return errRunStopped
	}

	// This program must not hold the drive itself by standing on it.
	if dir, werr := windows.GetSystemDirectory(); werr == nil {
		_ = os.Chdir(dir)
	}
	if err := d.release(drive); err != nil {
		return err
	}
	word := "is"
	if len(d.letters) > 1 {
		word = "are"
	}
	summary := fmt.Sprintf("%s %s removed; it is safe to unplug it now.", what, word)
	runData("removed", true)
	runData("summary", summary)
	runSummary(summary)
	fmt.Println(summary)
	return nil
}
