package main

import (
	"encoding/xml"
	"strings"
	"testing"
	"time"
)

func TestFormatTaskDuration(t *testing.T) {
	cases := []struct {
		in   time.Duration
		want string
	}{
		{0, "PT0S"},
		{-time.Second, "PT0S"},
		{45 * time.Second, "PT45S"},
		{10 * time.Minute, "PT10M"},
		{time.Hour, "PT1H"},
		{90 * time.Minute, "PT1H30M"},
		{23 * time.Hour, "PT23H"},
		{24 * time.Hour, "P1D"},
		{25*time.Hour + 30*time.Minute + 5*time.Second, "P1DT1H30M5S"},
		{48*time.Hour + 15*time.Second, "P2DT15S"},
	}
	for _, tc := range cases {
		if got := formatTaskDuration(tc.in); got != tc.want {
			t.Errorf("formatTaskDuration(%v) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestParseTaskRegisterSettings(t *testing.T) {
	p, err := parseTaskRegister([]string{
		"filedo-1726-probe",
		"--daily", "02:00",
		"--start-when-available",
		"--time-limit", "1h30m",
		"--priority", "0",
		"--description=Idle check & test=1",
		"--run-level", "HIGHEST",
		"--",
		"cmd.exe", "/c", "exit", "0", "--priority", "99",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !p.startWhenAvailable {
		t.Error("startWhenAvailable = false, want true")
	}
	if !p.hasTimeLimit || p.timeLimit != 90*time.Minute {
		t.Errorf("timeLimit = (%v, %v), want (true, 1h30m0s)", p.hasTimeLimit, p.timeLimit)
	}
	if !p.hasPriority || p.priority != 0 {
		t.Errorf("priority = (%v, %d), want (true, 0)", p.hasPriority, p.priority)
	}
	if !p.hasDescription || p.description != "Idle check & test=1" {
		t.Errorf("description = (%v, %q), want (true, %q)", p.hasDescription, p.description, "Idle check & test=1")
	}
	if p.runLevel != taskRunLevelHighest {
		t.Errorf("runLevel = %q, want %q", p.runLevel, taskRunLevelHighest)
	}
	if len(p.args) != 5 || p.args[3] != "--priority" || p.args[4] != "99" {
		t.Errorf("args after -- = %q", p.args)
	}

	pZero, err := parseTaskRegister([]string{"probe", "--logon", "--time-limit", "0", "--priority=10", "--run-level=Limited", "--", "cmd.exe"})
	if err != nil {
		t.Fatalf("zero/max valid args failed: %v", err)
	}
	if !pZero.hasTimeLimit || pZero.timeLimit != 0 || !pZero.hasPriority || pZero.priority != 10 || pZero.runLevel != taskRunLevelLimited {
		t.Errorf("unexpected plan: %+v", pZero)
	}

	pDef, err := parseTaskRegister([]string{"probe", "--logon", "--time-limit", "0s", "--", "cmd.exe"})
	if err != nil {
		t.Fatalf("0s valid args failed: %v", err)
	}
	if pDef.startWhenAvailable || pDef.hasPriority || pDef.hasDescription || pDef.runLevel != taskRunLevelLimited || !pDef.hasTimeLimit || pDef.timeLimit != 0 {
		t.Errorf("unexpected defaults: %+v", pDef)
	}

	badCases := []struct {
		name string
		args []string
	}{
		{"dup start-when-available", []string{"n", "--logon", "--start-when-available", "--start-when-available", "--", "cmd.exe"}},
		{"val on start-when-available", []string{"n", "--logon", "--start-when-available=true", "--", "cmd.exe"}},
		{"dup time-limit", []string{"n", "--logon", "--time-limit", "0", "--time-limit", "1h", "--", "cmd.exe"}},
		{"missing time-limit", []string{"n", "--logon", "--time-limit", "--", "cmd.exe"}},
		{"empty time-limit", []string{"n", "--logon", "--time-limit=", "--", "cmd.exe"}},
		{"negative time-limit", []string{"n", "--logon", "--time-limit", "-5m", "--", "cmd.exe"}},
		{"negative zero time-limit", []string{"n", "--logon", "--time-limit", "-0s", "--", "cmd.exe"}},
		{"malformed time-limit", []string{"n", "--logon", "--time-limit", "soon", "--", "cmd.exe"}},
		{"subsecond time-limit", []string{"n", "--logon", "--time-limit", "500ms", "--", "cmd.exe"}},
		{"fractional time-limit", []string{"n", "--logon", "--time-limit", "1.5s", "--", "cmd.exe"}},
		{"dup priority", []string{"n", "--logon", "--priority", "7", "--priority", "7", "--", "cmd.exe"}},
		{"missing priority", []string{"n", "--logon", "--priority", "--", "cmd.exe"}},
		{"empty priority", []string{"n", "--logon", "--priority=", "--", "cmd.exe"}},
		{"priority -1", []string{"n", "--logon", "--priority", "-1", "--", "cmd.exe"}},
		{"priority 11", []string{"n", "--logon", "--priority", "11", "--", "cmd.exe"}},
		{"priority non-int", []string{"n", "--logon", "--priority", "high", "--", "cmd.exe"}},
		{"priority float", []string{"n", "--logon", "--priority", "7.0", "--", "cmd.exe"}},
		{"priority plus sign", []string{"n", "--logon", "--priority", "+7", "--", "cmd.exe"}},
		{"dup description", []string{"n", "--logon", "--description", "a", "--description", "b", "--", "cmd.exe"}},
		{"missing description", []string{"n", "--logon", "--description", "--", "cmd.exe"}},
		{"empty description", []string{"n", "--logon", "--description=", "--", "cmd.exe"}},
		{"description NUL", []string{"n", "--logon", "--description", "a\x00b", "--", "cmd.exe"}},
		{"description ctrl", []string{"n", "--logon", "--description", "a\x1fb", "--", "cmd.exe"}},
		{"description FFFE", []string{"n", "--logon", "--description", "a\uFFFEb", "--", "cmd.exe"}},
		{"description bad utf8", []string{"n", "--logon", "--description", "a\xffb", "--", "cmd.exe"}},
		{"dup run-level", []string{"n", "--logon", "--run-level", "limited", "--run-level", "limited", "--", "cmd.exe"}},
		{"missing run-level", []string{"n", "--logon", "--run-level", "--", "cmd.exe"}},
		{"empty run-level", []string{"n", "--logon", "--run-level=", "--", "cmd.exe"}},
		{"bad run-level system", []string{"n", "--logon", "--run-level", "system", "--", "cmd.exe"}},
		{"bad spelling underscore", []string{"n", "--logon", "--start_when_available", "--", "cmd.exe"}},
		{"bad spelling timelimit", []string{"n", "--logon", "--timelimit", "1h", "--", "cmd.exe"}},
		{"bad spelling runlevel", []string{"n", "--logon", "--runlevel", "limited", "--", "cmd.exe"}},
		{"bad spelling single dash", []string{"n", "--logon", "-priority", "7", "--", "cmd.exe"}},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseTaskRegister(tc.args)
			if err == nil {
				t.Fatalf("expected error for %v, got nil", tc.args)
			}
			if got := failureExitCode(err); got != 10 {
				t.Errorf("exit code = %d, want 10 (err: %v)", got, err)
			}
		})
	}
}

func TestTaskPlanXMLSettingsAndMetadata(t *testing.T) {
	const sid = "S-1-5-21-1-2-3-1001"
	now := time.Date(2026, 12, 27, 2, 0, 0, 0, time.Local)

	p, err := parseTaskRegister([]string{
		"filedo-1726-probe",
		"--daily", "02:00",
		"--start-when-available",
		"--time-limit", "1h",
		"--priority", "7",
		"--run-level", "limited",
		"--description", "Idle check & test",
		"--",
		"cmd.exe", "/c", "exit", "0",
	})
	if err != nil {
		t.Fatalf("parseTaskRegister failed: %v", err)
	}
	out := p.xml(sid, now)
	if err := xml.Unmarshal([]byte(out), new(struct{})); err != nil {
		t.Fatalf("generated XML is invalid: %v\n%s", err, out)
	}
	wantReg := "<RegistrationInfo><Description>Idle check &amp; test</Description></RegistrationInfo>"
	regIdx := strings.Index(out, wantReg)
	trigIdx := strings.Index(out, "<Triggers>")
	if regIdx < 0 || trigIdx < 0 || regIdx >= trigIdx {
		t.Errorf("expected %q before <Triggers>, got:\n%s", wantReg, out)
	}
	for _, want := range []string{
		"<LogonType>InteractiveToken</LogonType>",
		"<RunLevel>LeastPrivilege</RunLevel>",
		"<StartWhenAvailable>true</StartWhenAvailable>",
		"<ExecutionTimeLimit>PT1H</ExecutionTimeLimit>",
		"<Priority>7</Priority>",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("XML missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "<Password>") {
		t.Errorf("XML must not contain <Password>:\n%s", out)
	}

	pZero, err := parseTaskRegister([]string{"probe", "--daily", "02:00", "--time-limit", "0", "--run-level", "highest", "--", "cmd.exe"})
	if err != nil {
		t.Fatalf("parseTaskRegister failed: %v", err)
	}
	outZero := pZero.xml(sid, now)
	if err := xml.Unmarshal([]byte(outZero), new(struct{})); err != nil {
		t.Fatalf("highest/PT0S XML is invalid: %v\n%s", err, outZero)
	}
	for _, want := range []string{
		"<ExecutionTimeLimit>PT0S</ExecutionTimeLimit>",
		"<LogonType>InteractiveToken</LogonType>",
		"<RunLevel>HighestAvailable</RunLevel>",
	} {
		if !strings.Contains(outZero, want) {
			t.Errorf("XML missing %q:\n%s", want, outZero)
		}
	}

	pPlain, err := parseTaskRegister([]string{"probe", "--daily", "02:00", "--", "cmd.exe"})
	if err != nil {
		t.Fatalf("parseTaskRegister failed: %v", err)
	}
	outPlain := pPlain.xml(sid, now)
	for _, absent := range []string{"<RegistrationInfo>", "<StartWhenAvailable>", "<ExecutionTimeLimit>", "<Priority>"} {
		if strings.Contains(outPlain, absent) {
			t.Errorf("default XML unexpectedly contains %q:\n%s", absent, outPlain)
		}
	}
	if !strings.Contains(outPlain, "<RunLevel>LeastPrivilege</RunLevel>") {
		t.Errorf("default XML missing LeastPrivilege:\n%s", outPlain)
	}
}

func TestCheckTaskRegisterElevation(t *testing.T) {
	origElev := undoProcessElevated
	origDry := currentDryRun
	t.Cleanup(func() {
		undoProcessElevated = origElev
		currentDryRun = origDry
	})

	highestPlan, err := parseTaskRegister([]string{"probe", "--daily", "02:00", "--run-level", "highest", "--", "cmd.exe"})
	if err != nil {
		t.Fatal(err)
	}
	limitedPlan, err := parseTaskRegister([]string{"probe", "--daily", "02:00", "--run-level", "limited", "--", "cmd.exe"})
	if err != nil {
		t.Fatal(err)
	}

	undoProcessElevated = func() bool { return false }
	currentDryRun.DryRun = false

	err = checkTaskRegisterElevation(highestPlan)
	if err == nil || failureExitCode(err) != 12 || jsonRefusalReason(err) != reasonPermission {
		t.Fatalf("non-elevated highest: err=%v code=%d reason=%q, want code=12 reason=%q",
			err, failureExitCode(err), jsonRefusalReason(err), reasonPermission)
	}
	if err := registerTask([]string{"probe", "--daily", "02:00", "--run-level", "highest", "--", "cmd.exe", "/c", "exit", "0"}); err == nil || failureExitCode(err) != 12 || jsonRefusalReason(err) != reasonPermission {
		t.Fatalf("registerTask non-elevated highest: err=%v code=%d reason=%q, want code=12 reason=%q",
			err, failureExitCode(err), jsonRefusalReason(err), reasonPermission)
	}
	if err := checkTaskRegisterElevation(limitedPlan); err != nil {
		t.Errorf("non-elevated limited refused: %v", err)
	}

	currentDryRun.DryRun = true
	if err := checkTaskRegisterElevation(highestPlan); err != nil {
		t.Errorf("dry-run highest refused: %v", err)
	}

	currentDryRun.DryRun = false
	undoProcessElevated = func() bool { return true }
	if err := checkTaskRegisterElevation(highestPlan); err != nil {
		t.Errorf("elevated highest refused: %v", err)
	}
}

func TestTaskRegisterIdleOptions(t *testing.T) {
	const sid = "S-1-5-21-1-2-3-1001"
	now := time.Date(2026, 12, 27, 2, 0, 0, 0, time.Local)
	render := func(opts ...string) string {
		t.Helper()
		args := append([]string{"probe", "--daily", "02:00"}, opts...)
		p, err := parseTaskRegister(append(args, "--", "cmd.exe"))
		if err != nil {
			t.Fatalf("parse %v: %v", opts, err)
		}
		out := p.xml(sid, now)
		if err := xml.Unmarshal([]byte(out), new(struct{})); err != nil {
			t.Fatalf("generated XML is invalid: %v\n%s", err, out)
		}
		return out
	}

	full := render("--run-only-if-idle", "--idle-duration", "10m", "--idle-wait=23h", "--no-stop-on-idle-end", "--no-restart-on-idle")
	for _, want := range []string{
		"<RunOnlyIfIdle>true</RunOnlyIfIdle>",
		"<IdleSettings>",
		"<Duration>PT10M</Duration>",
		"<WaitTimeout>PT23H</WaitTimeout>",
		"<StopOnIdleEnd>false</StopOnIdleEnd>",
		"<RestartOnIdle>false</RestartOnIdle>",
	} {
		if !strings.Contains(full, want) {
			t.Errorf("XML missing %q:\n%s", want, full)
		}
	}
	on := render("--idle-wait", "0", "--stop-on-idle-end", "--restart-on-idle")
	for _, want := range []string{
		"<WaitTimeout>PT0S</WaitTimeout>",
		"<StopOnIdleEnd>true</StopOnIdleEnd>",
		"<RestartOnIdle>true</RestartOnIdle>",
	} {
		if !strings.Contains(on, want) {
			t.Errorf("XML missing %q:\n%s", want, on)
		}
	}
	if only := render("--run-only-if-idle"); strings.Contains(only, "<IdleSettings>") {
		t.Errorf("--run-only-if-idle alone wrote IdleSettings:\n%s", only)
	}
	plain := render()
	for _, absent := range []string{"<RunOnlyIfIdle>", "<IdleSettings>"} {
		if strings.Contains(plain, absent) {
			t.Errorf("default XML unexpectedly contains %q:\n%s", absent, plain)
		}
	}

	for _, opts := range [][]string{
		{"--run-only-if-idle", "--run-only-if-idle"},
		{"--run-only-if-idle=true"},
		{"--idle-duration", "0s"},
		{"--idle-duration", "-1m"},
		{"--idle-duration", "500ms"},
		{"--idle-duration", "soon"},
		{"--idle-duration="},
		{"--idle-duration", "1m", "--idle-duration", "1m"},
		{"--idle-wait", "-1m"},
		{"--idle-wait", "-0s"},
		{"--idle-wait", "1.5s"},
		{"--idle-wait", "0", "--idle-wait", "0"},
		{"--stop-on-idle-end", "--no-stop-on-idle-end"},
		{"--restart-on-idle", "--no-restart-on-idle"},
		{"--stop-on-idle-end", "--stop-on-idle-end"},
		{"--no-restart-on-idle=false"},
	} {
		args := append([]string{"probe", "--logon"}, opts...)
		_, err := parseTaskRegister(append(args, "--", "cmd.exe"))
		if err == nil || failureExitCode(err) != 10 {
			t.Errorf("%v: err = %v, want exit 10", opts, err)
		}
	}
}
