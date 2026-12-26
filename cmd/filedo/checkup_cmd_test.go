package main

import "testing"

func TestJudgeCheckup(t *testing.T) {
	const (
		ok      = checkupStepPassed
		failed  = checkupStepFailed
		defect  = checkupStepDefect
		stopped = checkupStepStopped
		notRun  = checkupStepNotRun
	)
	one, zero := uint64(1), uint64(0)
	worn, fresh := 90, 89
	cases := []struct {
		name string
		in   checkupSteps
		want checkupVerdict
	}{
		{"full all passed", checkupSteps{Full: true, Info: ok, Speed: ok, Capacity: ok}, checkupTrustworthy},
		{"quick all passed", checkupSteps{Info: ok, Speed: ok, Capacity: ok}, checkupUnverified},
		{"quick capacity defect", checkupSteps{Info: ok, Speed: ok, Capacity: defect}, checkupFake},
		{"defect wins over wear and stop", checkupSteps{Full: true, Info: ok, Speed: stopped, Capacity: defect, Health: &DriveHealthCounters{MediaErrors: &one}}, checkupFake},
		{"speed device error", checkupSteps{Full: true, Info: ok, Speed: defect, Capacity: ok}, checkupWorn},
		{"uncorrected reads", checkupSteps{Full: true, Info: ok, Speed: ok, Capacity: ok, Health: &DriveHealthCounters{ReadErrorsUncorrected: &one}}, checkupWorn},
		{"uncorrected writes", checkupSteps{Full: true, Info: ok, Speed: ok, Capacity: ok, Health: &DriveHealthCounters{WriteErrorsUncorrected: &one}}, checkupWorn},
		{"media errors, stopped", checkupSteps{Info: ok, Speed: stopped, Health: &DriveHealthCounters{MediaErrors: &one}}, checkupWorn},
		{"wear at the limit", checkupSteps{Full: true, Info: ok, Speed: ok, Capacity: ok, Health: &DriveHealthCounters{WearPercent: &worn}}, checkupWorn},
		{"healthy counters", checkupSteps{Full: true, Info: ok, Speed: ok, Capacity: ok, Health: &DriveHealthCounters{WearPercent: &fresh, MediaErrors: &zero}}, checkupTrustworthy},
		{"counters not reported", checkupSteps{Full: true, Info: ok, Speed: ok, Capacity: ok, Health: &DriveHealthCounters{Status: HealthStatusNotReported}}, checkupTrustworthy},
		{"info failed", checkupSteps{Full: true, Info: failed, Speed: ok, Capacity: ok}, checkupUnverified},
		{"speed failed", checkupSteps{Full: true, Info: ok, Speed: failed, Capacity: ok}, checkupUnverified},
		{"capacity failed", checkupSteps{Full: true, Info: ok, Speed: ok, Capacity: failed}, checkupUnverified},
		{"capacity stopped", checkupSteps{Full: true, Info: ok, Speed: ok, Capacity: stopped}, checkupUnverified},
		{"capacity not run", checkupSteps{Full: true, Info: ok, Speed: ok, Capacity: notRun}, checkupUnverified},
	}
	for _, c := range cases {
		if got, reason := judgeCheckup(c.in); got != c.want || reason == "" {
			t.Errorf("%s: got %q (%q), want %q", c.name, got, reason, c.want)
		}
	}
}

func TestParseCheckupArgs(t *testing.T) {
	if d, full, rp, err := parseCheckupArgs([]string{"Q:"}); err != nil || full || rp != "" || d != `Q:\` {
		t.Fatalf("Q: = %q %v %q %v", d, full, rp, err)
	}
	if _, full, rp, err := parseCheckupArgs([]string{"Q:", "FULL", "nohist"}); err != nil || !full || rp != "" {
		t.Fatalf("full = %v %q %v", full, rp, err)
	}
	if d, full, rp, err := parseCheckupArgs([]string{"Q:", "report", "check.html", "full"}); err != nil || !full || d != `Q:\` || rp != "check.html" {
		t.Fatalf("report before depth = %q %v %q %v", d, full, rp, err)
	}
	if d, full, rp, err := parseCheckupArgs([]string{"Q:", "quick", "REPORT", "check.txt"}); err != nil || full || d != `Q:\` || rp != "check.txt" {
		t.Fatalf("report after depth = %q %v %q %v", d, full, rp, err)
	}
	for _, args := range [][]string{
		nil,
		{"Q:", "deep"},
		{"Q:", "full", "x"},
		{t.TempDir()},
		{"Q:", "report"},
		{"Q:", "report", "out.json"},
		{"Q:", "report", "a.txt", "report", "b.html"},
	} {
		if _, _, _, err := parseCheckupArgs(args); err == nil {
			t.Errorf("%q was accepted", args)
		}
	}
}
