package main

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
)

// `filedo checkup <drive> [quick|full]` (FILEDO-1290): drive information and
// health counters, speed, capacity, and one verdict. The steps answer into the
// checkup's own values; the process-wide outcome is recorded once, at the end.
// The capacity and speed engines keep their own verdict rules: this file only
// combines what they answered.

const (
	checkupQuickLimitBytes = capGiB
	checkupSpeedSizeMB     = "100"
	checkupMaxFiles        = 100
	// checkupWornPercent is the wear (share of the rated life used) from
	// which a drive is answered as worn.
	checkupWornPercent = 90

	checkupUsage = "usage: filedo checkup <drive> [quick|full] [report <file>]"
)

type checkupVerdict string

const (
	checkupTrustworthy checkupVerdict = "Trustworthy"
	checkupFake        checkupVerdict = "Fake capacity"
	checkupWorn        checkupVerdict = "Worn or failing"
	checkupUnverified  checkupVerdict = "Could not verify"
)

type checkupStep int

const (
	checkupStepNotRun  checkupStep = iota
	checkupStepPassed              // ran to its end
	checkupStepFailed              // could not complete; says nothing about the drive
	checkupStepDefect              // the engine judged the drive: bad data or a device I/O error
	checkupStepStopped             // stopped by the caller
)

// checkupSteps is what the three steps of one run answered.
type checkupSteps struct {
	Full     bool
	Info     checkupStep
	Health   *DriveHealthCounters
	Speed    checkupStep
	Capacity checkupStep
}

// judgeCheckup is the verdict table. A proven defect wins over everything, so
// a later stop does not erase it; without one, only a full run whose every
// step passed is Trustworthy. A speed figure is never read here: only the
// capacity engine can say "Fake capacity".
func judgeCheckup(s checkupSteps) (checkupVerdict, string) {
	if s.Capacity == checkupStepDefect {
		return checkupFake, "the capacity test read back less than the drive took"
	}
	if s.Speed == checkupStepDefect {
		return checkupWorn, "the device reported an I/O error during the speed test"
	}
	if why := checkupWear(s.Health); why != "" {
		return checkupWorn, why
	}
	steps := []struct {
		name  string
		state checkupStep
	}{{"drive information", s.Info}, {"speed test", s.Speed}, {"capacity test", s.Capacity}}
	for _, st := range steps {
		if st.state == checkupStepStopped {
			return checkupUnverified, "the run was stopped"
		}
	}
	for _, st := range steps {
		if st.state != checkupStepPassed {
			return checkupUnverified, "the " + st.name + " did not complete"
		}
	}
	if !s.Full {
		return checkupUnverified, "a quick checkup writes a sample only, which cannot prove the full capacity"
	}
	return checkupTrustworthy, "every step passed and the free space read back intact"
}

// checkupWear names the health counter that says the drive is worn or failing,
// or "". A counter the drive does not report is no evidence.
func checkupWear(h *DriveHealthCounters) string {
	if h == nil {
		return ""
	}
	positive := func(v *uint64) bool { return v != nil && *v > 0 }
	switch {
	case positive(h.ReadErrorsUncorrected):
		return fmt.Sprintf("the drive reports %d uncorrected read errors", *h.ReadErrorsUncorrected)
	case positive(h.WriteErrorsUncorrected):
		return fmt.Sprintf("the drive reports %d uncorrected write errors", *h.WriteErrorsUncorrected)
	case positive(h.MediaErrors):
		return fmt.Sprintf("the drive reports %d media errors", *h.MediaErrors)
	case h.WearPercent != nil && *h.WearPercent >= checkupWornPercent:
		return fmt.Sprintf("the drive reports %d%% of its rated life used", *h.WearPercent)
	}
	return ""
}

// checkupHealthSummary is one line about the counters.
func checkupHealthSummary(h *DriveHealthCounters) string {
	if h == nil || h.Status == HealthStatusNotReported || (h.Status == HealthStatusOK && !h.HasAnyCounter()) {
		return "not reported by this bridge"
	}
	if h.Status != HealthStatusOK {
		return h.DisplayMessage()
	}
	if why := checkupWear(h); why != "" {
		return why
	}
	return "no problem reported"
}

// checkupStepOf classifies the error of a step that writes to the drive.
func checkupStepOf(err error) checkupStep {
	switch {
	case errors.Is(err, errDefect):
		return checkupStepDefect
	case runStopRequested() || (err != nil && (errors.Is(err, errRunStopped) || isStopError(err))):
		return checkupStepStopped
	case err == nil:
		return checkupStepPassed
	case isDeviceIOError(err):
		return checkupStepDefect
	}
	return checkupStepFailed
}

func parseCheckupArgs(args []string) (drive string, full bool, reportPath string, err error) {
	var words []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if isNoHistToken(a) {
			continue
		}
		if strings.EqualFold(a, "report") {
			if reportPath != "" {
				return "", false, "", exitClassf(10, "report may be given only once - %s", checkupUsage)
			}
			if i+1 >= len(args) {
				return "", false, "", exitClassf(10, "report requires a file path ending in .txt or .html - %s", checkupUsage)
			}
			i++
			reportPath = args[i]
			if _, rerr := checkupReportFormat(reportPath); rerr != nil {
				return "", false, "", rerr
			}
			continue
		}
		words = append(words, a)
	}
	if len(words) < 1 || len(words) > 2 {
		return "", false, reportPath, exitClassf(10, "%s", checkupUsage)
	}
	if len(words) == 2 {
		switch strings.ToLower(words[1]) {
		case "quick":
		case "full":
			full = true
		default:
			return words[0], false, reportPath, exitClassf(10, "unknown depth %q - %s", words[1], checkupUsage)
		}
	}
	kind, target, cerr := classifyTarget(words[0])
	if cerr != nil || kind != "device" {
		return words[0], full, reportPath, exitClassf(10, "checkup takes a drive, such as E: - %s", checkupUsage)
	}
	return deviceRootPath(target), full, reportPath, nil
}

func handleCheckupCommand(args []string, hl *HistoryLogger) error {
	drive, full, reportPath, err := parseCheckupArgs(args)
	mode := "quick"
	if full {
		mode = "full"
	}
	hl.SetCommand("checkup", drive, "checkup")
	hl.SetParameter("mode", mode)
	beginRun(runJudges, "checkup", drive, append([]string{"checkup"}, args...))
	if err != nil {
		return err
	}
	if isDryRun() {
		return exitClassf(10, "checkup does not support --dry-run")
	}
	if perr := refusePlanOutUnsupported("checkup"); perr != nil {
		return perr
	}
	if reportPath != "" {
		if rerr := validateCheckupReportPath(reportPath); rerr != nil {
			return rerr
		}
	}
	restoreModes, merr := applyPendingRunModes("checkup")
	if merr != nil {
		return merr
	}
	defer restoreModes()
	if _, serr := os.Stat(drive); serr != nil {
		return preRunError(fmt.Errorf("drive %q does not exist or is not accessible: %w", drive, serr))
	}
	// The system drive: the two writing steps follow the rule of `test`.
	writeDir, err := effectiveTarget("test", drive)
	if err != nil {
		return err
	}

	steps := checkupSteps{Full: full}
	var info DeviceInfo
	var speeds speedTestResult
	var capacity *FakeCapacityTestResult
	var cause error
	note := func(name string, e error) {
		if e == nil {
			return
		}
		fmt.Printf("The %s ended: %v\n", name, e)
		// The capacity error wins: it is what a Fake verdict rests on.
		if cause == nil || name == "capacity test" {
			cause = e
		}
	}

	fmt.Printf("Checkup (%s) of %s\n\nStep 1 of 3: drive information and health\n", mode, drive)
	runStep("checkup-info", drive)
	info, infoErr := getDeviceInfo(drive, false)
	steps.Info = checkupStepPassed
	if infoErr != nil {
		steps.Info = checkupStepFailed
		note("drive information", infoErr)
	}
	steps.Health = info.Health
	fmt.Printf("Model: %s\nHealth: %s\n", orNotReported(info.DiskModel), checkupHealthSummary(info.Health))

	if !runStopRequested() {
		fmt.Printf("\nStep 2 of 3: speed\n")
		runStep("checkup-speed", writeDir)
		var speedErr error
		speeds, speedErr = runSpeedTest("Device", writeDir, checkupSpeedSizeMB, false, true, nil)
		steps.Speed = checkupStepOf(speedErr)
		note("speed test", speedErr)
	}

	if !runStopRequested() {
		fmt.Printf("\nStep 3 of 3: capacity\n")
		runStep("checkup-capacity", writeDir)
		limit := checkupQuickLimitBytes
		if full {
			limit = 0
		}
		var capErr error
		capacity, capErr = runSampledFakeCapacityTest(NewDeviceTester(writeDir), true, checkupMaxFiles, limit, nil)
		steps.Capacity = checkupStepOf(capErr)
		// Only the engine says "fake": an error it did not judge (planning, a
		// folder to create) proves nothing about the capacity.
		if steps.Capacity == checkupStepDefect && !errors.Is(capErr, errDefect) {
			steps.Capacity = checkupStepFailed
		}
		note("capacity test", capErr)
	}
	if runStopRequested() {
		for _, s := range []*checkupStep{&steps.Speed, &steps.Capacity} {
			if *s == checkupStepNotRun {
				*s = checkupStepStopped
			}
		}
	}

	verdict, reason := judgeCheckup(steps)
	var verified int64
	if capacity != nil {
		verified = capacity.VerifiedBytes
	}
	report := buildCheckupReport(time.Now().UTC(), drive, mode, info, speeds, verified, verdict, reason)
	recordCheckup(report)
	hl.SetResult("checkupVerdict", report.Verdict)

	fmt.Printf("\nCheckup verdict: %s\n  %s\n", report.Verdict, report.Reason)
	fmt.Printf("  Model:      %s\n  Serial:     %s\n", orNotReported(report.Model), orNotReported(report.SerialNumber))
	fmt.Printf("  Advertised: %.2f GB\n  Verified:   %.2f GB\n", gbOf(int64(report.AdvertisedBytes)), gbOf(report.VerifiedBytes))
	fmt.Printf("  Write:      %.1f MB/s\n  Read:       %.1f MB/s\n", report.WriteMBps, report.ReadMBps)
	fmt.Printf("  Health:     %s\n", report.HealthSummary)

	var reportErr error
	if reportPath != "" {
		reportErr = writeCheckupReport(reportPath, report)
		if reportErr != nil {
			fmt.Printf("Report not saved: %v\n", reportErr)
		} else if !strings.HasSuffix(strings.ToLower(reportPath), checkupCardExt) {
			fmt.Printf("Report saved: %s\n", reportPath)
		}
	}

	switch verdict {
	case checkupTrustworthy:
		return reportErr
	case checkupFake, checkupWorn:
		return recordedDefect("defect", fmt.Sprintf("%s: %s", verdict, reason), map[string]interface{}{"checkupVerdict": string(verdict)})
	}
	if runStopRequested() || steps.Speed == checkupStepStopped || steps.Capacity == checkupStepStopped {
		return fmt.Errorf("could not verify: %w", errRunStopped)
	}
	if cause != nil {
		return fmt.Errorf("could not verify - %s: %w", reason, cause)
	}
	return exitClassf(2, "could not verify - %s; run: filedo checkup %s full", reason, strings.TrimSuffix(drive, `\`))
}

// recordCheckup puts the card into the machine answer (data.checkup).
func recordCheckup(report checkupReport) {
	runNumber("advertisedBytes", report.AdvertisedBytes)
	runNumber("verifiedBytes", report.VerifiedBytes)
	runNumber("writeMBps", report.WriteMBps)
	runNumber("readMBps", report.ReadMBps)
	runData("checkup", report.toJSONMap())
}

func orNotReported(s string) string {
	if strings.TrimSpace(s) == "" {
		return "not reported"
	}
	return s
}
