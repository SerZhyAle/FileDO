package main

import (
	"strings"
	"testing"

	"filedo/statedir"
)

func TestVD_AutoRepairVerbWords(t *testing.T) {
	def := vdDefaultAutoRepairSettings()
	for _, args := range [][]string{nil, {"status"}} {
		got, set, err := vdParseAutoRepair(args, def)
		if err != nil || set || got != def {
			t.Fatalf("%v: got %+v set=%v err=%v", args, got, set, err)
		}
	}
	got, set, err := vdParseAutoRepair([]string{"Mount", "off", "sight", "ON"}, def)
	if err != nil || !set || got != (vdAutoRepairSettings{RepairOnMount: false, RepairOnSight: true}) {
		t.Fatalf("set both: got %+v set=%v err=%v", got, set, err)
	}
	for _, bad := range [][]string{{"mount"}, {"mount", "maybe"}, {"hunter2", "on"}, {"status", "on"}} {
		if got, _, err := vdParseAutoRepair(bad, def); err == nil || got != def || strings.Contains(err.Error(), "hunter2") {
			t.Fatalf("%v: got %+v err=%v", bad, got, err)
		}
	}
}

func TestVD_AutoRepairVerbData(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	beginRun(runActs, "vd autorepair", "", []string{"vd", "autorepair"})
	if err := vdAutoRepairVerb([]string{"mount", "off"}); err != nil {
		t.Fatal(err)
	}
	if s := vdLoadAutoRepairSettings(); s.RepairOnMount || s.RepairOnSight {
		t.Fatalf("saved %+v", s)
	}
	currentRun.mu.Lock()
	defer currentRun.mu.Unlock()
	data := currentRun.data
	if currentRun.line != nil {
		data = currentRun.line.data
	}
	if data["repairOnMount"] != false || data["repairOnSight"] != false {
		t.Fatalf("answer data missing: %+v", data)
	}
}

func TestVD_AutoRepairOptOutWord(t *testing.T) {
	o, err := vdParseMountOpts([]string{"a.fdd", "NoRepair"})
	if err != nil || !o.NoRepair || o.Cred.given() {
		t.Fatalf("mount: %+v %v", o, err)
	}
	r, err := parseVdRunArgs([]string{"a.fdd", "norepair", "info"})
	if err != nil || !r.noRepair {
		t.Fatalf("run: noRepair=%v err=%v", r.noRepair, err)
	}
	if !vdMountOptionWord("norepair") || !vdMountWordSet("norepair") {
		t.Fatal("norepair must be an option word, never a password")
	}
	for _, line := range [][]string{
		{"vd", "mount", "a.fdd", "norepair"},
		{"vd", "autorepair", "mount", "off", "sight", "on"},
	} {
		if got := redactCredentialArgs(line); strings.Join(got, " ") != strings.Join(line, " ") {
			t.Fatalf("redacted %v to %v", line, got)
		}
	}
}

func TestVD_AutoRepairOutcomes(t *testing.T) {
	for _, c := range []struct {
		code     int
		runErr   string
		writable bool
		outcome  string
		check    string
	}{
		{0, "", true, "clean", vdRecoveryCheckClean},
		{2, "", true, "clean", vdRecoveryCheckClean},
		{1, "", true, "repaired", vdRecoveryCheckProblems},
		{3, "", false, "failed", vdRecoveryCheckFailed},
		{87, "", false, "failed", vdRecoveryCheckFailed},
		{-1, "chkdsk could not be run", false, "failed", vdRecoveryCheckFailed},
		{0, "chkdsk could not be run", false, "failed", vdRecoveryCheckFailed},
	} {
		t.Setenv(statedir.EnvOverride, t.TempDir())
		const id = "0f0e0d0c-0b0a-4908-8706-050403020100"
		out := vdFinishAutoRepair(id, "a.fdd", c.code, c.runErr, "first\ntail line")
		if out.Writable != c.writable || out.Outcome != c.outcome || out.Check != c.check {
			t.Fatalf("exit %d %q: %+v", c.code, c.runErr, out)
		}
		rec, ok := vdReadRecovery(id)
		if !ok || rec.Kind != vdRecoveryKindAutoRepair || rec.State != out.State {
			t.Fatalf("exit %d: record %+v", c.code, rec)
		}
		if has := strings.Contains(rec.ReportTail, "tail line"); has != (c.outcome != "clean") {
			t.Fatalf("exit %d: report tail %q", c.code, rec.ReportTail)
		}
		// A failed check survives other recovery records and a mount's clearing.
		if err := vdWriteRecovery(id, vdSnapRecovery{Kind: vdRecoveryKindRemount, State: vdRecoveryStateRecovered}); err != nil {
			t.Fatal(err)
		}
		vdClearRecoveryKeepFailed(id)
		if got := vdFailedAutoRepair(id); got != !c.writable {
			t.Fatalf("exit %d: failed record kept = %v", c.code, got)
		}
		vdClearRecovery(id) // a manual repair
		if vdFailedAutoRepair(id) {
			t.Fatal("manual repair must clear the failed record")
		}
	}
}

func TestVD_AutoRepairOnSightRecord(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	const id = "0f0e0d0c-0b0a-4908-8706-050403020100"
	t.Setenv(vdOnSightEnv, "")
	vdRecordOnSight(id, "a.fdd", 3, "report")
	if _, ok := vdReadRecovery(id); ok {
		t.Fatal("a repair the user asked for records nothing")
	}
	t.Setenv(vdOnSightEnv, "1")
	vdRecordOnSight(id, "a.fdd", 3, "report")
	if !vdFailedAutoRepair(id) {
		t.Fatal("a failed repair on sight must be on record")
	}
}

func TestVD_AutoRepairKeepUncleanMark(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	const id = "0f0e0d0c-0b0a-4908-8706-050403020100"
	if vdKeepsUnclean(id) {
		t.Fatal("no mark yet")
	}
	if err := vdSetKeepUnclean(id); err != nil || !vdKeepsUnclean(id) {
		t.Fatalf("set: %v", err)
	}
	for i := 0; i < 2; i++ {
		if err := vdClearKeepUnclean(id); err != nil || vdKeepsUnclean(id) {
			t.Fatalf("clear: %v", err)
		}
	}
}
