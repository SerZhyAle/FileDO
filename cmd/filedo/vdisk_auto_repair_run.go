package main

// Automatic file-system check before a writable mount (FDD-BEHAVIOUR 13,
// FILEDO-1427): planning the check, judging chkdsk's answer, keeping the clean
// marker down after a failed one, and the `vd autorepair` settings verb.

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"filedo/statedir"
	"filedo/vdisk"
)

// vdAutoRepairOptOutWord is the per-mount word of `vd mount` and `vd run`.
const vdAutoRepairOptOutWord = "norepair"

// vdKeepUncleanExt marks a container whose running block server must not set the
// clean marker when it closes.
const vdKeepUncleanExt = ".keepunclean"

const vdAutoRepairTailMax = 2 << 10

// vdAutoRepairRunOptOut carries `vd run ... norepair` to vdMountSession; vd run
// cannot nest, so one value is enough.
var vdAutoRepairRunOptOut bool

// vdAutoRepairResult is what one finished check means.
type vdAutoRepairResult struct {
	Writable bool
	State    string // recovery record state
	Check    string // recovery record check
	Outcome  string // clean, repaired or failed
	Message  string
}

// vdAutoRepairJudge maps chkdsk /f /x. Every code it does not know, and a run
// that did not happen (runErr), is a failure: never read as success.
func vdAutoRepairJudge(code int, runErr string) vdAutoRepairResult {
	if runErr == "" {
		switch code {
		case 0, 2:
			return vdAutoRepairResult{Writable: true, State: vdRecoveryStateRecovered, Check: vdRecoveryCheckClean, Outcome: "clean", Message: "checked, no errors"}
		case 1:
			return vdAutoRepairResult{Writable: true, State: vdRecoveryStateRecovered, Check: vdRecoveryCheckProblems, Outcome: "repaired", Message: "errors found and repaired"}
		}
	}
	return vdAutoRepairResult{State: vdRecoveryStateFailed, Check: vdRecoveryCheckFailed, Outcome: "failed", Message: "repair failed, copy the file first"}
}

// vdPlanAutoRepair decides for one mount of an inspected container file, after a
// stale mount row was cleared and the credential resolved.
func vdPlanAutoRepair(info vdisk.Info, ro, optOut bool) vdAutoRepairDecision {
	last, _ := vdReadRecovery(info.ContainerID)
	return vdShouldAutoRepair(vdAutoRepairInput{
		Settings:       vdLoadAutoRepairSettings(),
		OptOut:         optOut,
		ReadOnlyMount:  ro,
		Profile:        info.Profile,
		VersionMinor:   info.VersionMinor,
		Clean:          info.Clean,
		SaveInProgress: info.SaveInProgress,
		Encrypted:      !info.Obfuscated,
		HasCredential:  true,
		LastRecovery:   last,
	})
}

// vdApplyAutoRepairPlan is the plan as a mount uses it: whether to run the
// check, and the read-only fallback of a container whose last check failed.
func vdApplyAutoRepairPlan(info vdisk.Info, ro, optOut bool) (roOut, run bool) {
	d := vdPlanAutoRepair(info, ro, optOut)
	if d.Reason == vdAutoRepairSkipPreviousFailed {
		fmt.Printf("WARNING: the last automatic check of this disk failed, so it is mounted read-only. Copy the file first, then repair it with: filedo %s chkdsk fix\n", vdQuoteArg(info.Path))
		return true, false
	}
	return ro, d.Run
}

// vdReportTail cuts chkdsk's report to its end, at a line or character start.
func vdReportTail(text string) string {
	s := strings.TrimSpace(text)
	if len(s) <= vdAutoRepairTailMax {
		return s
	}
	s = s[len(s)-vdAutoRepairTailMax:]
	for len(s) > 1 && !utf8.RuneStart(s[0]) {
		s = s[1:]
	}
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[i+1:]
	}
	return s
}

// vdOnSightEnv marks a `chkdsk fix` that the Disk manager started by itself
// ("repair disks as soon as FileDO sees them"); it is not a command word.
const vdOnSightEnv = "FILEDO_VD_ON_SIGHT"

// vdRecordOnSight records the outcome of such a repair, so a failed one is not
// repeated by itself. A repair the user asked for records nothing.
func vdRecordOnSight(containerID, path string, code int, report string) {
	if os.Getenv(vdOnSightEnv) == "1" {
		vdRecordAutoRepair(containerID, path, code, "", report)
	}
}

// vdRecordAutoRepair records and logs the outcome of one check.
func vdRecordAutoRepair(containerID, path string, code int, runErr, report string) (vdAutoRepairResult, string) {
	out := vdAutoRepairJudge(code, runErr)
	rec := vdSnapRecovery{Kind: vdRecoveryKindAutoRepair, State: out.State, Check: out.Check,
		At: vdStamp(time.Now()), Attempts: 1, Reason: runErr}
	if out.Outcome != "clean" {
		rec.ReportTail = vdReportTail(report)
	}
	if err := vdWriteRecovery(containerID, rec); err != nil {
		vdLogf("auto repair %s: the outcome could not be recorded: %v", path, err)
	}
	vdLogf("auto repair %s: %s (chkdsk exit %d) %s", path, out.Message, code, runErr)
	if rec.ReportTail != "" {
		vdLogf("auto repair %s: report:\n%s", path, rec.ReportTail)
	}
	return out, rec.ReportTail
}

// vdFinishAutoRepair records, logs and prints the outcome of a mount's check.
func vdFinishAutoRepair(containerID, path string, code int, runErr, report string) vdAutoRepairResult {
	out, tail := vdRecordAutoRepair(containerID, path, code, runErr, report)
	fmt.Printf("Automatic check: %s.\n", out.Message)
	if tail != "" {
		fmt.Println(tail)
	}
	if runErr != "" {
		fmt.Println(runErr)
	}
	return out
}

func vdSetKeepUnclean(containerID string) error {
	p, err := vdSidePath(containerID, vdKeepUncleanExt)
	if err != nil {
		return err
	}
	return statedir.WriteFileAtomic(p, []byte("auto repair not passed\n"), 0o600)
}

func vdClearKeepUnclean(containerID string) error {
	p, err := vdSidePath(containerID, vdKeepUncleanExt)
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func vdKeepsUnclean(containerID string) bool {
	p, err := vdSidePath(containerID, vdKeepUncleanExt)
	if err != nil {
		return false
	}
	_, err = os.Stat(p)
	return err == nil
}

// vdFailedAutoRepair reports a failed check that only a manual repair clears.
func vdFailedAutoRepair(containerID string) bool {
	rec, ok := vdReadRecovery(containerID)
	return ok && rec.Kind == vdRecoveryKindAutoRepair && rec.State == vdRecoveryStateFailed
}

// vdClearRecoveryKeepFailed is the clearing a mount or unmount does: a failed
// check outlives both.
func vdClearRecoveryKeepFailed(containerID string) {
	if !vdFailedAutoRepair(containerID) {
		vdClearRecovery(containerID)
	}
}

// vdParseAutoRepair reads `vd autorepair [status] [mount on|off] [sight on|off]`.
func vdParseAutoRepair(args []string, current vdAutoRepairSettings) (next vdAutoRepairSettings, set bool, err error) {
	next = current
	if len(args) == 1 && strings.EqualFold(args[0], "status") {
		return next, false, nil
	}
	usage := vdUsagef("want: filedo vd autorepair [status] [mount on|off] [sight on|off]")
	for i := 0; i < len(args); i += 2 {
		if i+1 >= len(args) {
			return current, false, usage
		}
		var on bool
		switch strings.ToLower(args[i+1]) {
		case "on":
			on = true
		case "off":
			on = false
		default:
			return current, false, usage
		}
		switch strings.ToLower(args[i]) {
		case "mount":
			next.RepairOnMount = on
		case "sight":
			next.RepairOnSight = on
		default:
			return current, false, usage
		}
		set = true
	}
	return next, set, nil
}

// vdAutoRepairVerb: filedo vd autorepair ..
func vdAutoRepairVerb(args []string) error {
	s, set, err := vdParseAutoRepair(args, vdLoadAutoRepairSettings())
	if err != nil {
		return err
	}
	if set {
		if err := vdSaveAutoRepairSettings(s); err != nil {
			return err
		}
	}
	onOff := map[bool]string{true: "on", false: "off"}
	fmt.Printf("Repair a disk when mounting it: %s\n", onOff[s.RepairOnMount])
	fmt.Printf("Repair disks as soon as FileDO sees them: %s\n", onOff[s.RepairOnSight])
	runSetData(map[string]interface{}{"repairOnMount": s.RepairOnMount, "repairOnSight": s.RepairOnSight})
	return nil
}
