package main

import (
	"errors"
	"fmt"
	"net"
	"os"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/term"

	"filedo/supervise"
)

// `filedo power <action>` changes the power state of this computer or, with
// --host, of another one (FILEDO-1906). A change asked by another program - with
// --yes, --json or without a console - works only while the owner's switch "let
// other programs ask FileDO to work with my files, screen, clipboard or the
// network" is on; a person who answers the question needs no switch. Programs are
// closed by force only with --force, which replaces neither the question nor the
// switch.

const (
	powerUsage = "Expected power status|shutdown|restart|sleep|hibernate|screen-off|screen-on|wake|cancel. " +
		"shutdown, restart, sleep and hibernate take [--delay <dur>] [--no-wait], shutdown and restart also [--force], restart [--reopen-apps], sleep and hibernate [--wake-after <dur>], wake --mac <address>. Run filedo help"

	powerDefaultShutdownDelay = 15 * time.Second
	powerNoWaitDelay          = 5 * time.Second // time for the answer to reach a caller on another computer
	powerMaxDelay             = 30 * 24 * time.Hour
	powerMinWakeAfter         = 30 * time.Second
	powerWaitStep             = 200 * time.Millisecond

	reasonUsersSignedIn   = "users-signed-in"
	reasonShutdownPending = "shutdown-pending"

	powerForceWarning = "Programs are closed by force: unsaved work is lost, also the work of other signed-in users."
	powerBlockNote    = "A program with unsaved work can hold it; then only the person at the screen can go on or cancel."
	powerCancelNote   = " `filedo power cancel` stops it while it waits."
)

// powerActions are the actions; the value says whether the action takes the
// computer or its screen away from the person at it.
var powerActions = map[string]bool{
	"status": false, "shutdown": true, "restart": true, "sleep": true, "hibernate": true,
	"screen-off": true, "screen-on": false, "wake": false, "cancel": false,
}

type powerArgs struct {
	action     string
	delay      time.Duration
	hasDelay   bool
	wakeAfter  time.Duration
	mac        net.HardwareAddr
	force      bool
	reopenApps bool
	noWait     bool
	yes        bool
	noHist     bool
}

func parsePowerArgs(args []string) (powerArgs, error) {
	var p powerArgs
	var used []string // the options given, by the actions they belong to
	allow := func(option string, actions ...string) {
		if !slices.Contains(actions, p.action) {
			used = append(used, option+" applies to power "+strings.Join(actions, " and ")+" only")
		}
	}
	// The action first: every option is checked against it.
	for _, tok := range args {
		if _, ok := powerActions[strings.ToLower(tok)]; ok {
			p.action = strings.ToLower(tok)
			break
		}
	}
	seenAction := false
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if isNoHistToken(tok) {
			p.noHist = true
			continue
		}
		key, val, hasVal := splitFlagToken(tok)
		if !strings.HasPrefix(tok, "-") {
			if seenAction || strings.ToLower(tok) != p.action {
				return p, exitClassf(10, "Unknown power action %q. %s", tok, powerUsage)
			}
			seenAction = true
			continue
		}
		switch key {
		case "--yes", "-y", "--force", "--reopen-apps", "--no-wait":
			if hasVal {
				return p, exitClassf(10, "%s takes no value. %s", key, powerUsage)
			}
			switch key {
			case "--force":
				p.force = true
				allow(key, "shutdown", "restart")
			case "--reopen-apps":
				p.reopenApps = true
				allow(key, "restart")
			case "--no-wait":
				p.noWait = true
				allow(key, "shutdown", "restart", "sleep", "hibernate")
			default:
				p.yes = true
			}
		case "--delay", "--wake-after", "--mac":
			v, err := consumeFlagValue(args, &i, key, val, hasVal)
			if err != nil {
				return p, err
			}
			switch key {
			case "--mac":
				mac, merr := net.ParseMAC(v)
				if merr != nil || len(mac) != 6 {
					return p, exitClassf(10, "--mac: %q is not a network adapter address such as 00-11-22-AA-BB-CC", v)
				}
				p.mac = mac
				allow(key, "wake")
			case "--delay":
				d, derr := parseWaitDelay(v)
				if derr != nil {
					return p, exitClassf(10, "--delay: %v", derr)
				}
				p.delay, p.hasDelay = d, true
				allow(key, "shutdown", "restart", "sleep", "hibernate")
			default:
				d, derr := parseWaitDuration(v)
				if derr != nil {
					return p, exitClassf(10, "--wake-after: %v", derr)
				}
				if d < powerMinWakeAfter {
					return p, exitClassf(10, "--wake-after must be at least %s", powerMinWakeAfter)
				}
				p.wakeAfter = d
				allow(key, "sleep", "hibernate")
			}
			if p.delay > powerMaxDelay || p.wakeAfter > powerMaxDelay {
				return p, exitClassf(10, "%s must be at most 30 days", key)
			}
		default:
			return p, exitClassf(10, "Unknown power option %q. %s", tok, powerUsage)
		}
	}
	switch {
	case !seenAction:
		return p, exitClassf(10, "%s", powerUsage)
	case len(used) > 0:
		return p, exitClassf(10, "%s. %s", used[0], powerUsage)
	case p.action == "wake" && p.mac == nil:
		return p, exitClassf(10, "power wake needs --mac <address>: the network adapter address of the computer to wake (`filedo query adapters` on it shows one)")
	}
	if !p.hasDelay && (p.action == "shutdown" || p.action == "restart") {
		p.delay = powerDefaultShutdownDelay
	}
	return p, nil
}

func handlePowerCommand(args []string, hl *HistoryLogger) error {
	p, err := parsePowerArgs(args)
	if err != nil {
		usageFailure("power", append([]string{"power"}, args...), "%v", err)
		return err
	}
	if (p.noHist || p.action == "status") && hl != nil {
		hl.enabled = false
	}
	command := "power " + p.action
	hl.SetCommand("power", p.action, command)
	// The command database knows one command, `power`; the action is its target.
	beginRun(runActs, "power", p.action, append([]string{"power"}, args...))
	if isDryRun() {
		return powerRefusal(10, reasonBadArgument, "--dry-run does not apply to power: it changes the state of the computer and has no preview")
	}
	if perr := refusePlanOutUnsupported("power"); perr != nil {
		return perr
	}
	restoreModes, rmErr := applyPendingRunModes("power")
	if rmErr != nil {
		return rmErr
	}
	defer restoreModes()

	if powerActions[p.action] && !powerPersonAsks(p) && !vmSwitchOn() {
		return vmRefuseSwitchOff(command)
	}
	switch p.action {
	case "status":
		return powerStatus()
	case "shutdown", "restart":
		return powerShutdown(command, p)
	case "sleep", "hibernate":
		return powerSleep(command, p)
	case "screen-off", "screen-on":
		return powerScreen(command, p.action == "screen-on")
	case "wake":
		return powerWake(command, p.mac)
	default:
		return powerCancel(command)
	}
}

func powerRefusal(code int, reason, format string, a ...any) error {
	return &jsonRefusalError{code: code, reason: reason, err: fmt.Errorf(format, a...)}
}

// powerPersonAsks reports whether a person at a console gives this command and
// answers its question. A variable so a test answers without a console.
var powerPersonAsks = func(p powerArgs) bool {
	return !p.yes && !p.noWait && !jsonOutputMode && os.Getenv("FILEDO_AUTO_CONFIRM") != "1" && term.IsTerminal(int(os.Stdin.Fd()))
}

func powerStatus() error {
	caps, err := powerReadCaps()
	if err != nil {
		return err
	}
	on := vmSwitchOn()
	runSetData(map[string]any{
		"action": "status", "sleep": caps.Sleep, "hibernate": caps.Hibernate, "modernStandby": caps.ModernStandby,
		"wakeTimers": caps.WakeTimers, "screen": powerInUserSession(), "switchOn": on,
	})
	if !jsonOutputMode {
		yesNo := map[bool]string{true: "yes", false: "no"}
		fmt.Printf("Sleep: %s\nHibernation: %s\nModern Standby: %s\nWake timers: %s\nOther programs may change the power state: %s\n",
			yesNo[caps.Sleep], yesNo[caps.Hibernate], yesNo[caps.ModernStandby], caps.WakeTimers, yesNo[on])
	}
	return nil
}

func powerShutdownFlags(p powerArgs) uint32 {
	flags := uint32(powerShutdownPowerOff)
	if p.action == "restart" {
		flags = powerShutdownRestart
	}
	if p.reopenApps {
		flags |= powerShutdownRestartApps | powerShutdownARSO
	}
	if p.force {
		flags |= powerShutdownForceOthers
		if powerInUserSession() {
			flags |= powerShutdownForceSelf // Windows refuses it (87) from a session without a screen
		}
	}
	return flags
}

// powerShutdown waits here unless --force is given: Windows closes programs by
// force after any waiting time of its own, even without the force flags
// (measured on Windows 11, 2026-12-29). Only a shutdown asked for "now" lets a
// program with unsaved work hold it.
func powerShutdown(command string, p powerArgs) error {
	if powerChangeWaits() {
		return powerPendingError(command)
	}
	// Asked before the waiting time: Windows refuses only at its end, when a
	// --no-wait answer has long been given.
	if !p.force && powerOthersSignedIn() {
		return powerShutdownError(command, errnoShutdownUsersLogged)
	}
	verb := map[string]string{"shutdown": "shuts down", "restart": "restarts"}[p.action]
	seconds := uint32((p.delay + time.Second - 1) / time.Second)
	when := "now"
	if seconds > 0 {
		when = fmt.Sprintf("in %s", time.Duration(seconds)*time.Second)
	}
	note := powerBlockNote
	if p.force {
		note = powerForceWarning
	}
	if err := confirmUndoableOp(command, fmt.Sprintf("This computer %s %s. %s", verb, when, note), p.yes); err != nil {
		return err
	}
	notice := fmt.Sprintf("FileDO: this computer %s %s.", verb, when)
	if seconds > 0 && (p.force || p.noWait) {
		note += powerCancelNote
	}
	grace := seconds
	if !p.force && seconds > 0 {
		if p.noWait {
			p.delay, p.hasDelay = time.Duration(seconds)*time.Second, true
			if err := powerDetached(command, p); err != nil {
				return err
			}
			return powerShutdownAnswer(p, seconds, verb, when, note)
		}
		powerNotify(notice+powerCancelNote, seconds)
		if err := powerWaitDelay(command, time.Duration(seconds)*time.Second); err != nil {
			return err
		}
		grace, when = 0, "now"
	}
	runStep(command, fmt.Sprintf("Windows %s the computer %s", verb, when))
	if err := powerInitiateShutdown(notice, grace, powerShutdownFlags(p)); err != nil {
		return powerShutdownError(command, err)
	}
	return powerShutdownAnswer(p, seconds, verb, when, note)
}

func powerShutdownAnswer(p powerArgs, seconds uint32, verb, when, note string) error {
	runSetData(map[string]any{
		"action": p.action, "accepted": true, "delayMs": int64(seconds) * 1000,
		"forced": p.force, "reopenApps": p.reopenApps, "note": note,
	})
	if !jsonOutputMode {
		fmt.Printf("This computer %s %s. %s\n", verb, when, note)
	}
	return nil
}

func powerShutdownError(command string, err error) error {
	switch {
	case errors.Is(err, errnoShutdownUsersLogged):
		return powerRefusal(12, reasonUsersSignedIn, "%s was not started: somebody is signed in in another session of this computer (for a command over the network that is whoever is at its screen). --force signs them out and loses their unsaved work", command)
	case errors.Is(err, errnoShutdownInProgress), errors.Is(err, errnoShutdownScheduled):
		return powerPendingError(command)
	}
	return powerCallError(command, err)
}

func powerPendingError(command string) error {
	return powerRefusal(12, reasonShutdownPending, "%s was not started: a shutdown, restart or sleep already waits; `filedo power cancel` stops it", command)
}

// powerCallError names a missing right apart from everything else.
func powerCallError(command string, err error) error {
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, windows.ERROR_PRIVILEGE_NOT_HELD) {
		return powerRefusal(12, reasonPermission, "%s: Windows does not let this account change the power state: %w", command, err)
	}
	return exitClassf(2, "%s: Windows refused: %v", command, err)
}

func powerSleep(command string, p powerArgs) error {
	hibernate := p.action == "hibernate"
	caps, err := powerReadCaps()
	if err != nil {
		return err
	}
	switch {
	case hibernate && !caps.Hibernate:
		return powerRefusal(2, reasonUnsupported, "%s: hibernation is not available on this computer; when it is only turned off, `powercfg /hibernate on` as administrator turns it on", command)
	case !hibernate && !caps.Sleep && caps.ModernStandby:
		return powerRefusal(2, reasonUnsupported, "%s: this computer has Modern Standby and goes to sleep by itself after its screen is off; use power screen-off or power hibernate", command)
	case !hibernate && !caps.Sleep:
		return powerRefusal(2, reasonUnsupported, "%s: this computer has no sleep state", command)
	case p.wakeAfter > 0 && caps.WakeTimers == powerTimersBlocked:
		return powerRefusal(2, reasonUnsupported, "%s: --wake-after would not wake this computer: its clock cannot, or \"Allow wake timers\" is off in the active power plan. Nothing was done", command)
	}
	if powerChangeWaits() {
		return powerPendingError(command)
	}
	summary := "This computer goes to sleep."
	if hibernate {
		summary = "This computer hibernates."
	}
	if err := confirmUndoableOp(command, summary, p.yes); err != nil {
		return err
	}
	if p.noWait {
		if !p.hasDelay {
			p.delay = powerNoWaitDelay
		}
		if err := powerDetached(command, p); err != nil {
			return err
		}
		runSetData(map[string]any{"action": p.action, "accepted": true, "delayMs": p.delay.Milliseconds()})
		if !jsonOutputMode {
			fmt.Printf("The computer goes to sleep in %s.%s\n", p.delay, powerCancelNote)
		}
		return nil
	}
	if err := powerWaitDelay(command, p.delay); err != nil {
		return err
	}
	var wakeAt time.Time
	if p.wakeAfter > 0 {
		wakeAt = time.Now().Add(p.wakeAfter)
		release, terr := powerArmWakeTimer(wakeAt)
		if terr != nil {
			return powerRefusal(2, reasonUnsupported, "%s: Windows did not take the wake timer: %v. Nothing was done", command, terr)
		}
		defer release()
	}
	runStep(command, summary)
	all, awake := powerClocks()
	started := time.Now()
	if err := powerSuspend(hibernate); err != nil {
		return powerCallError(command, err)
	}
	all2, awake2 := powerClocks()
	slept := (all2 - all) - (awake2 - awake)
	if slept < time.Second {
		return exitClassf(2, "%s: Windows took the request, but the computer did not go to sleep", command)
	}
	data := map[string]any{
		"action": p.action, "sleptMs": slept.Milliseconds(),
		"startedAt": started.UTC().Format(time.RFC3339), "wokeAt": time.Now().UTC().Format(time.RFC3339),
	}
	if !wakeAt.IsZero() {
		data["wakeAt"] = wakeAt.UTC().Format(time.RFC3339)
	}
	runSetData(data)
	if !jsonOutputMode {
		fmt.Printf("The computer slept for %s\n", slept.Round(time.Second))
	}
	return nil
}

// powerStartDetached starts the copy that carries out a change nobody waits for.
var powerStartDetached = startDetachedRun

// powerDetached gives the change to a copy of this program: the caller, often on
// another computer, gets its answer before the computer goes.
func powerDetached(command string, p powerArgs) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	words := []string{"power", p.action, "--yes", "--delay=" + p.delay.String()}
	if p.reopenApps {
		words = append(words, "--reopen-apps")
	}
	if p.wakeAfter > 0 {
		words = append(words, "--wake-after="+p.wakeAfter.String())
	}
	if p.noHist {
		words = append(words, "nohist")
	}
	runStep(command, fmt.Sprintf("starts in %s in a copy of its own", p.delay))
	return powerStartDetached(supervise.Config{Program: exe, Args: words})
}

var powerNow = time.Now // a test moves the clock itself

// powerWaitDelay waits before a change; `power cancel`, Ctrl+C and the stop file end it.
func powerWaitDelay(command string, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	cancelled, closeFn, err := powerOpenCancelEvent()
	if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return powerPendingError(command)
	}
	if err != nil {
		return exitClassf(2, "%s: the waiting time cannot be made cancellable: %v", command, err)
	}
	defer closeFn()
	runStep(command, fmt.Sprintf("waits %s; power cancel stops it", d))
	for end := powerNow().Add(d); ; {
		left := end.Sub(powerNow())
		if left <= 0 {
			return nil
		}
		if cancelled(min(left, powerWaitStep)) || inspectStopped() {
			recordContainerStop()
			return errRunStopped
		}
	}
}

func powerScreen(command string, on bool) error {
	if !powerInUserSession() {
		return powerRefusal(2, reasonUnsupported, "%s: this copy runs in a background session, such as a service or SSH, which has no screen", command)
	}
	if err := powerSetScreen(on); err != nil {
		return powerCallError(command, err)
	}
	runSetData(map[string]any{"action": strings.TrimPrefix(command, "power "), "accepted": true})
	if !jsonOutputMode {
		fmt.Println(map[bool]string{true: "The screen is on", false: "The screen is off; any key or mouse move turns it on"}[on])
	}
	return nil
}

func powerWake(command string, mac net.HardwareAddr) error {
	n, err := powerSendWake(mac)
	if err != nil {
		return exitClassf(2, "%s: the packet could not be sent: %v", command, err)
	}
	if n == 0 {
		return exitClassf(15, "%s: this computer is in no network, nothing was sent", command)
	}
	note := "Nobody answers this packet. Wait for the computer itself, for example with `filedo wait --port <address>:<port>`."
	runSetData(map[string]any{"action": "wake", "accepted": true, "mac": mac.String(), "networks": n, "note": note})
	if !jsonOutputMode {
		fmt.Printf("Wake packet for %s sent into %d network(s). %s\n", mac, n, note)
	}
	return nil
}

func powerCancel(command string) error {
	waiting, werr := powerSignalCancel()
	shutdown, serr := powerAbortShutdown()
	if err := errors.Join(werr, serr); err != nil && !waiting && !shutdown {
		return powerCallError(command, err)
	}
	runSetData(map[string]any{"action": "cancel", "cancelled": waiting || shutdown})
	if !jsonOutputMode {
		if waiting || shutdown {
			fmt.Println("Cancelled")
		} else {
			fmt.Println("Nothing was waiting")
		}
	}
	return nil
}
