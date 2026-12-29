package main

import (
	"encoding/json"
	"errors"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"filedo/supervise"
)

// powerFake stands in for Windows: no test of `power` may reach a real call.
type powerFake struct {
	calls     []string
	flags     uint32
	seconds   uint32
	failWith  error
	caps      powerCaps
	slept     time.Duration
	session   bool
	cancelled bool
	waiting   bool          // another change already waits
	others    bool          // somebody is signed in in another session
	waited    time.Duration // by FileDO itself
	detached  []string
	timerAt   time.Time
}

func fakePower(t *testing.T, switchOn bool) *powerFake {
	t.Helper()
	t.Setenv("FILEDO_AUTO_CONFIRM", "")
	f := &powerFake{caps: powerCaps{Sleep: true, Hibernate: true, WakeTimers: powerTimersAllowed}, slept: time.Minute, session: true}
	oldShutdown, oldAbort, oldSuspend, oldClocks, oldCaps := powerInitiateShutdown, powerAbortShutdown, powerSuspend, powerClocks, powerReadCaps
	oldTimer, oldSession, oldScreen, oldOpen, oldSignal := powerArmWakeTimer, powerInUserSession, powerSetScreen, powerOpenCancelEvent, powerSignalCancel
	oldWake, oldPerson, oldDetached := powerSendWake, powerPersonAsks, powerStartDetached
	oldNow, oldNotify, oldWaits, oldOthers := powerNow, powerNotify, powerChangeWaits, powerOthersSignedIn
	t.Cleanup(func() {
		powerInitiateShutdown, powerAbortShutdown, powerSuspend, powerClocks, powerReadCaps = oldShutdown, oldAbort, oldSuspend, oldClocks, oldCaps
		powerArmWakeTimer, powerInUserSession, powerSetScreen, powerOpenCancelEvent, powerSignalCancel = oldTimer, oldSession, oldScreen, oldOpen, oldSignal
		powerSendWake, powerPersonAsks, powerStartDetached = oldWake, oldPerson, oldDetached
		powerNow, powerNotify, powerChangeWaits, powerOthersSignedIn = oldNow, oldNotify, oldWaits, oldOthers
	})
	did := func(what string) { f.calls = append(f.calls, what) }
	powerInitiateShutdown = func(_ string, s, flags uint32) error {
		did("shutdown")
		f.seconds, f.flags = s, flags
		return f.failWith
	}
	powerAbortShutdown = func() (bool, error) { did("abort"); return f.cancelled, nil }
	suspended := false
	powerSuspend = func(h bool) error {
		did(map[bool]string{true: "hibernate", false: "sleep"}[h])
		suspended = true
		return f.failWith
	}
	powerClocks = func() (time.Duration, time.Duration) {
		if suspended {
			return time.Hour + f.slept, time.Hour
		}
		return time.Hour, time.Hour
	}
	powerReadCaps = func() (powerCaps, error) { return f.caps, nil }
	powerArmWakeTimer = func(at time.Time) (func(), error) { did("timer"); f.timerAt = at; return func() {}, nil }
	powerInUserSession = func() bool { return f.session }
	powerSetScreen = func(on bool) error {
		did(map[bool]string{true: "screen-on", false: "screen-off"}[on])
		return nil
	}
	powerOpenCancelEvent = func() (func(time.Duration) bool, func(), error) {
		return func(d time.Duration) bool { f.waited += d; return f.cancelled }, func() {}, nil
	}
	start := time.Now()
	powerNow = func() time.Time { return start.Add(f.waited) }
	powerNotify = func(string, uint32) { did("notify") }
	powerChangeWaits = func() bool { return f.waiting }
	powerOthersSignedIn = func() bool { return f.others }
	powerSignalCancel = func() (bool, error) { did("signal"); return false, nil }
	powerSendWake = func(net.HardwareAddr) (int, error) { did("wake"); return 2, nil }
	powerPersonAsks = func(powerArgs) bool { return false }
	powerStartDetached = func(cfg supervise.Config) error { did("detached"); f.detached = cfg.Args; return nil }

	vmSwitchSeam(t, switchOn, 1) // a scratch key, never the owner's
	return f
}

func runPower(words ...string) error {
	return handlePowerCommand(words, &HistoryLogger{})
}

func TestPowerRefusesEveryChangeWhileTheSwitchIsOff(t *testing.T) {
	for action, changes := range powerActions {
		t.Run(action, func(t *testing.T) {
			f := fakePower(t, false)
			words := []string{action}
			if action == "wake" {
				words = append(words, "--mac", "00-11-22-AA-BB-CC")
			}
			if changes && action != "screen-off" {
				words = append(words, "--yes")
			}
			err := runPower(words...)
			if !changes {
				if err != nil {
					t.Fatalf("%s is refused: %v", action, err)
				}
				return
			}
			if failureExitCode(err) != 12 || jsonRefusalReason(err) != reasonSwitchOff || len(f.calls) != 0 {
				t.Fatalf("err %v, calls %v", err, f.calls)
			}
		})
	}
}

func TestPowerShutdownAndRestart(t *testing.T) {
	const force = powerShutdownForceSelf | powerShutdownForceOthers
	for _, c := range []struct {
		words   []string
		flags   uint32
		seconds uint32        // the waiting time given to Windows: it closes programs by force after one
		waited  time.Duration // the waiting time FileDO keeps itself
	}{
		{[]string{"shutdown"}, powerShutdownPowerOff, 0, 15 * time.Second},
		{[]string{"restart", "--delay", "0"}, powerShutdownRestart, 0, 0},
		{[]string{"restart", "--reopen-apps", "--delay=1500ms"}, powerShutdownRestart | powerShutdownRestartApps | powerShutdownARSO, 0, 2 * time.Second},
		{[]string{"shutdown", "--force"}, powerShutdownPowerOff | force, 15, 0},
		{[]string{"restart", "--force", "--delay", "2m", "--no-wait"}, powerShutdownRestart | force, 120, 0},
	} {
		f := fakePower(t, true)
		if err := runPower(append(c.words, "--yes")...); err != nil {
			t.Fatalf("%v: %v", c.words, err)
		}
		calls := []string{"shutdown"}
		if c.waited > 0 {
			calls = []string{"notify", "shutdown"}
		}
		if f.flags != c.flags || f.seconds != c.seconds || f.waited != c.waited || !slices.Equal(f.calls, calls) {
			t.Errorf("%v: flags %#x, %d s, waited %v, calls %v", c.words, f.flags, f.seconds, f.waited, f.calls)
		}
	}
	copied := fakePower(t, true)
	if err := runPower("restart", "--yes", "--no-wait", "--reopen-apps"); err != nil || !slices.Equal(copied.calls, []string{"detached"}) ||
		!slices.Equal(copied.detached, []string{"power", "restart", "--yes", "--delay=15s", "--reopen-apps"}) {
		t.Fatalf("%v, calls %v, copy %v", err, copied.calls, copied.detached)
	}
	for _, words := range [][]string{{"restart", "--yes", "--no-wait"}, {"restart", "--yes"}, {"restart", "--yes", "--force"}} {
		remote, forced := fakePower(t, true), slices.Contains(words, "--force")
		remote.others, remote.session = true, false
		err := runPower(words...)
		if forced != (err == nil) || !forced && (jsonRefusalReason(err) != reasonUsersSignedIn || len(remote.calls) != 0) {
			t.Errorf("%v with another session signed in: %v, calls %v", words, err, remote.calls)
		}
		if forced && remote.flags != powerShutdownRestart|powerShutdownForceOthers {
			t.Errorf("--force from a session without a screen: flags %#x", remote.flags)
		}
	}
	stopped := fakePower(t, true)
	stopped.cancelled = true
	if err := runPower("shutdown", "--yes"); !errors.Is(err, errRunStopped) || slices.Contains(stopped.calls, "shutdown") {
		t.Fatalf("a cancelled wait: %v, calls %v", err, stopped.calls)
	}
	for _, action := range []string{"shutdown", "restart", "sleep", "hibernate"} {
		second := fakePower(t, true)
		second.waiting = true
		if err := runPower(action, "--yes"); jsonRefusalReason(err) != reasonShutdownPending || len(second.calls) != 0 {
			t.Errorf("a second %s: %v, calls %v", action, err, second.calls)
		}
	}
	// --force does not answer the question.
	f := fakePower(t, true)
	if err := runPower("shutdown", "--force"); err == nil || len(f.calls) != 0 {
		t.Fatalf("shutdown --force without --yes: %v, calls %v", err, f.calls)
	}
	for errno, want := range map[error]string{
		errnoShutdownUsersLogged: reasonUsersSignedIn, errnoShutdownInProgress: reasonShutdownPending, errnoShutdownScheduled: reasonShutdownPending,
		windows.ERROR_ACCESS_DENIED: reasonPermission,
	} {
		f := fakePower(t, true)
		f.failWith = errno
		if err := runPower("shutdown", "--yes", "--delay", "0"); failureExitCode(err) != 12 || jsonRefusalReason(err) != want {
			t.Errorf("%v: %v, want %s", errno, err, want)
		}
	}
}

func TestPowerSleep(t *testing.T) {
	f := fakePower(t, true)
	if err := runPower("sleep", "--yes"); err != nil || !slices.Equal(f.calls, []string{"sleep"}) {
		t.Fatalf("%v, calls %v", err, f.calls)
	}
	f = fakePower(t, true)
	if err := runPower("hibernate", "--yes", "--wake-after", "10m"); err != nil || !slices.Equal(f.calls, []string{"timer", "hibernate"}) {
		t.Fatalf("%v, calls %v", err, f.calls)
	}
	if d := time.Until(f.timerAt); d < 9*time.Minute || d > 10*time.Minute {
		t.Errorf("the timer is %v away", d)
	}
	f = fakePower(t, true)
	f.slept = 0
	if err := runPower("sleep", "--yes"); failureExitCode(err) != 2 {
		t.Errorf("a computer that did not sleep: %v", err)
	}
	f = fakePower(t, true)
	if err := runPower("sleep", "--yes", "--no-wait", "--wake-after", "1h"); err != nil || !slices.Equal(f.calls, []string{"detached"}) ||
		!slices.Equal(f.detached, []string{"power", "sleep", "--yes", "--delay=5s", "--wake-after=1h0m0s"}) {
		t.Fatalf("%v, calls %v, copy %v", err, f.calls, f.detached)
	}
	// The words of the copy are words the command takes.
	if p, err := parsePowerArgs(f.detached[1:]); err != nil || p.delay != 5*time.Second || p.wakeAfter != time.Hour || !p.yes {
		t.Fatalf("%+v, %v", p, err)
	}
	f = fakePower(t, true)
	f.cancelled = true
	if err := runPower("sleep", "--yes", "--delay", "1h"); !errors.Is(err, errRunStopped) || len(f.calls) != 0 {
		t.Fatalf("a cancelled wait: %v, calls %v", err, f.calls)
	}
	for name, c := range map[string]struct {
		caps  powerCaps
		words []string
	}{
		"no sleep":        {powerCaps{Hibernate: true}, []string{"sleep", "--yes"}},
		"modern standby":  {powerCaps{ModernStandby: true}, []string{"sleep", "--yes"}},
		"no hibernation":  {powerCaps{Sleep: true}, []string{"hibernate", "--yes"}},
		"blocked timers":  {powerCaps{Sleep: true, WakeTimers: powerTimersBlocked}, []string{"sleep", "--yes", "--wake-after", "1h"}},
		"refused at once": {powerCaps{}, []string{"sleep", "--yes", "--no-wait"}},
	} {
		f := fakePower(t, true)
		f.caps = c.caps
		if err := runPower(c.words...); jsonRefusalReason(err) != reasonUnsupported || len(f.calls) != 0 {
			t.Errorf("%s: %v, calls %v", name, err, f.calls)
		}
	}
}

func TestPowerScreenWakeAndCancel(t *testing.T) {
	f := fakePower(t, true)
	if err := runPower("screen-off"); err != nil || !slices.Equal(f.calls, []string{"screen-off"}) {
		t.Fatalf("%v, calls %v", err, f.calls)
	}
	f = fakePower(t, true)
	f.session = false
	if err := runPower("screen-off"); jsonRefusalReason(err) != reasonUnsupported || len(f.calls) != 0 {
		t.Fatalf("a background session: %v, calls %v", err, f.calls)
	}
	f = fakePower(t, false)
	if err := runPower("cancel"); err != nil || !slices.Equal(f.calls, []string{"signal", "abort"}) {
		t.Fatalf("%v, calls %v", err, f.calls)
	}
	mac := net.HardwareAddr{0, 0x11, 0x22, 0xAA, 0xBB, 0xCC}
	if p := powerMagicPacket(mac); len(p) != 102 || p[5] != 0xFF || !slices.Equal(p[96:], mac) {
		t.Errorf("packet %x", p)
	}
	if b := powerBroadcastOf(&net.IPNet{IP: net.IPv4(192, 168, 5, 7), Mask: net.CIDRMask(20, 32)}); b.String() != "192.168.15.255" {
		t.Errorf("broadcast %s", b)
	}
}

func TestPowerRefusesWrongWords(t *testing.T) {
	for _, line := range []string{
		"", "off", "shutdown restart", "sleep --force --yes", "hibernate --force --yes", "shutdown --reopen-apps", "restart --wake-after 1h", "screen-off --no-wait",
		"screen-off --delay 5s", "wake", "wake --mac 00-11", "sleep --wake-after 5s", "shutdown --delay -5s", "shutdown --delay 31d", "shutdown --now", "status --force", "shutdown --yes=1",
	} {
		if _, err := parsePowerArgs(strings.Fields(line)); failureExitCode(err) != 10 {
			t.Errorf("%q: %v", line, err)
		}
	}
}

func TestPowerFunctionAndRemoteSpec(t *testing.T) {
	list, err := mcpToolList()
	if err != nil {
		t.Fatal(err)
	}
	at := slices.IndexFunc(list, func(tool mcpTool) bool { return tool.name == "power" })
	if at < 0 {
		t.Fatal("no function power")
	}
	for raw, want := range map[string][]string{
		`{"action":"status"}`:                                    {"power", "status"},
		`{"action":"restart","force":true,"yes":true}`:           {"power", "restart", "--force", "--yes", "--no-wait"},
		`{"action":"sleep","wake-after":"1h","yes":true}`:        {"power", "sleep", "--wake-after=1h", "--yes", "--no-wait"},
		`{"action":"wake","mac":"00-11-22-AA-BB-CC"}`:            {"power", "wake", "--mac=00-11-22-AA-BB-CC"},
		`{"action":"shutdown","delay":"1m","reopen-apps":false}`: {"power", "shutdown", "--delay=1m", "--no-wait"},
	} {
		a, err := list[at].arguments(json.RawMessage(raw))
		if err != nil {
			t.Fatalf("%s: %v", raw, err)
		}
		line, cleanup, err := list[at].commandLine(a, t.TempDir())
		if err != nil {
			t.Fatalf("%s: %v", raw, err)
		}
		cleanup()
		if !slices.Equal(line, want) {
			t.Errorf("%s: %v, want %v", raw, line, want)
		}
	}
	for action, mutating := range map[string]bool{"status": false, "restart": true, "wake": true} {
		args := map[string]json.RawMessage{"action": json.RawMessage(`"` + action + `"`)}
		if mcpRemoteIsMutating("power", args) != mutating {
			t.Errorf("%s: mutating is not %v", action, mutating)
		}
		words := []string{action}
		if action == "wake" {
			words = append(words, "--mac", "00:11:22:aa:bb:cc")
		}
		spec, err := remoteBuildPowerSpec("BoxA", words)
		if err != nil || spec.retryOnDrop == mutating || spec.toolName != "power" {
			t.Errorf("%s: %+v, %v", action, spec, err)
		}
	}
	spec, err := remoteBuildPowerSpec("BoxA", []string{"restart", "--force", "--delay", "1m", "--yes"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := list[at].arguments(mustJSON(t, spec.toolArgs)); err != nil {
		t.Errorf("the other computer would refuse %v: %v", spec.toolArgs, err)
	}
	if string(spec.toolArgs["force"]) != "true" || string(spec.toolArgs["delay"]) != `"1m0s"` || spec.toolArgs["reopen-apps"] != nil {
		t.Errorf("arguments %v", spec.toolArgs)
	}
}

func mustJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
