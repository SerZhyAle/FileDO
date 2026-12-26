package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"filedo/hvguests"
	"filedo/servwire"

	"golang.org/x/sys/windows/registry"
)

// The Hyper-V side of `query vm` and `vm start|stop|save|restart|resume`
// (FILEDO-0362, FILEDO-1440).
//
// Guests are read and moved through the Hyper-V PowerShell module over the same
// bridge the virtual-disk verbs use (vdPowerShellCtx), so the answers are the
// ones Get-VM, Start-VM, Stop-VM, Save-VM, Resume-VM and Restart-VM give. A guest name travels as an encoded
// literal (psDataExpr), never as script text, and is matched with -ieq, never
// with -Name, which takes wildcards. The scripts themselves are in hvguests,
// which filedoserv runs too.

// Exit codes of the scripts (hvguests), mapped to FileDO's exit classes by
// vmMapError.
const (
	vmExitNoHyperV   = hvguests.ExitNoHyperV
	vmExitPermission = hvguests.ExitPermission
	vmExitNoGuest    = hvguests.ExitNoGuest
	vmExitAmbiguous  = hvguests.ExitAmbiguous
)

const (
	// vmDefaultWait bounds how long a state change waits for the new state.
	vmDefaultWait = 120 * time.Second

	// vmSwitchValue is the value the window program's Settings page keeps the
	// owner's switch in (filedo_wpf ShellSettings.AcceptsRestrictedCommands:
	// APP-COMMANDS rule 13), under vmSettingsKey. It is off until the person turns
	// it on; nothing here ever writes it.
	vmSwitchValue = hvguests.SwitchValue

	// vmSwitchLabel is the Settings text of that switch (English).
	vmSwitchLabel = "Let other programs ask FileDO to work with my files, screen, clipboard or the network"

	reasonSwitchOff  = "switch-off"
	reasonNoHyperV   = "no-hyper-v"
	reasonPermission = "permission"
	reasonAmbiguous  = "ambiguous"
)

// vmSettingsKey is the HKCU key of the owner's switch. A variable so a test can
// point it at a scratch key.
var vmSettingsKey = hvguests.SwitchKey

// vmReadTimeout bounds one read of the guest list. A variable so a test can shorten it.
var vmReadTimeout = 60 * time.Second

// vmRunScript runs a Hyper-V script and returns its output. A variable so a test
// answers without PowerShell.
var vmRunScript = func(ctx context.Context, script string, timeout time.Duration) (string, error) {
	return vdPowerShellCtx(ctx, script, timeout)
}

// vmSwitchOn reports whether the owner has turned on "let other programs ask
// FileDO to work with my files, screen, clipboard or the network". It only reads.
func vmSwitchOn() bool {
	return hvguests.SwitchOn(registry.CURRENT_USER, vmSettingsKey)
}

// vmRefuseSwitchOff is the refusal of a state change while the owner's switch is
// off: exit 12, reason switch-off, a sentence that names the setting.
func vmRefuseSwitchOff(command string) error {
	return &jsonRefusalError{
		code:   12,
		reason: reasonSwitchOff,
		err: fmt.Errorf("%s is refused: it works only while \"%s\" is turned on in FileDO Settings; only the person at the computer can turn it on",
			command, vmSwitchLabel),
	}
}

// vmGuest is one Hyper-V guest; the service answers with the same shape.
type vmGuest = hvguests.Guest

// vmListScript prints the guests (or the one named) as a JSON array.
func vmListScript(name string, filter bool) string {
	return hvguests.NameLine(name, filter) + hvguests.Prelude + hvguests.ListBody
}

// vmChangeScript changes the state of the one guest with that name; the service
// runs the same script.
func vmChangeScript(op, name string) string {
	return hvguests.ChangeScript(op, name)
}

// vmMapError turns a failed script into FileDO's exit classes. The PowerShell
// text is kept to its first line: a stack of cmdlet noise helps nobody.
func vmMapError(err error, out string) error {
	if errors.Is(err, errRunStopped) {
		return err
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		if refusal := vmExitRefusal(exitErr.ExitCode()); refusal != nil {
			return refusal
		}
	}
	text := hvguests.FirstLine(out)
	if text == "" {
		text = err.Error()
	}
	return fmt.Errorf("Hyper-V: %s", text)
}

// vmExitRefusal is the refusal a script's own exit code stands for, nil for any
// other code.
func vmExitRefusal(code int) error {
	switch code {
	case vmExitNoHyperV:
		return &jsonRefusalError{code: 11, reason: reasonNoHyperV, err: errors.New("this computer has no Hyper-V")}
	case vmExitPermission:
		return &jsonRefusalError{code: 12, reason: reasonPermission,
			err: errors.New("the caller may not manage Hyper-V guests; run FileDO elevated or as a member of Hyper-V Administrators")}
	case vmExitNoGuest:
		return &jsonRefusalError{code: 11, reason: "target-missing", err: errors.New("no Hyper-V guest has that name")}
	case vmExitAmbiguous:
		return &jsonRefusalError{code: 10, reason: reasonAmbiguous, err: errors.New("more than one Hyper-V guest has that name")}
	}
	return nil
}

// vmReadGuests lists the guests, or the one named when filter is set.
func vmReadGuests(ctx context.Context, name string, filter bool) ([]vmGuest, error) {
	out, err := vmRunScript(ctx, vmListScript(name, filter), vmReadTimeout)
	if err != nil {
		return nil, vmMapError(err, out)
	}
	guests, err := hvguests.Parse(out)
	if err != nil {
		return nil, errors.New("Hyper-V answered in a form FileDO cannot read")
	}
	return guests, nil
}

// vmChange is what a state change left behind; the service answers with the same
// shape.
type vmChange = hvguests.Change

// vmChangeState changes the guest's state and waits up to wait for the new one.
// When the bound passes the request has already been made to the guest; the state
// seen then is read again and returned with TimedOut set.
func vmChangeState(ctx context.Context, op, name string, wait time.Duration) (vmChange, error) {
	wctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	out, err := vmRunScript(wctx, vmChangeScript(op, name), wait+time.Minute)
	if err != nil {
		if ctx.Err() != nil {
			return vmChange{}, err
		}
		if errors.Is(wctx.Err(), context.DeadlineExceeded) {
			seen, rerr := vmReadGuests(ctx, name, true)
			if rerr != nil {
				return vmChange{}, rerr
			}
			if len(seen) != 1 {
				return vmChange{}, errors.New("more than one Hyper-V guest has that name")
			}
			return vmChange{Name: seen[0].Name, ID: seen[0].ID, State: seen[0].State, TimedOut: true}, nil
		}
		return vmChange{}, vmMapError(err, out)
	}
	var res vmChange
	if jerr := json.Unmarshal([]byte(strings.TrimSpace(out)), &res); jerr != nil {
		return vmChange{}, errors.New("Hyper-V answered in a form FileDO cannot read")
	}
	return res, nil
}

// askVMChange asks filedoserv to make the change Hyper-V refused to this caller
// (FILEDO-1440). The service checks the owner's switch of this account again.
// Without its answer the refusal stands, except when the request was sent and
// nothing came back: then the guest may have changed, and that is what is said.
func askVMChange(op, name string, wait time.Duration, refusal error) (vmChange, error) {
	seconds := int(min((wait+time.Second-1)/time.Second, servwire.MaxVMWaitSeconds))
	// The service reads the state once more after its wait ran out.
	a, err := askServiceWithin(time.Duration(seconds)*time.Second+2*vmReadTimeout,
		servwire.Request{Op: servwire.OpVMChange, Guest: name, Change: op, WaitSeconds: seconds})
	switch {
	case errors.Is(err, errRunStopped):
		return vmChange{}, err
	case errors.Is(err, servwire.ErrNoAnswer):
		return vmChange{}, fmt.Errorf("Hyper-V: filedoserv was asked to %s the guest and did not answer; its state may have changed", op)
	case err != nil || a.VMChange == nil:
		return vmChange{}, refusal
	}
	o := a.VMChange
	if o.Exit != 0 {
		if refused := vmExitRefusal(o.Exit); refused != nil {
			return vmChange{}, refused
		}
		return vmChange{}, fmt.Errorf("Hyper-V: %s", o.Text)
	}
	return o.Change, nil
}
