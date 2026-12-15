package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"golang.org/x/sys/windows/registry"
)

// The Hyper-V side of `query vm` and `vm start|stop` (FILEDO-0362).
//
// Guests are read and moved through the Hyper-V PowerShell module over the same
// bridge the virtual-disk verbs use (vdPowerShellCtx), so the answers are the
// ones Get-VM, Start-VM and Stop-VM give. A guest name travels as an encoded
// literal (psDataExpr), never as script text, and is matched with -ieq, never
// with -Name, which takes wildcards.

// Exit codes of the scripts below. They sit clear of the ones PowerShell itself
// uses (0, 1) and are mapped to FileDO's exit classes by vmMapError.
const (
	vmExitNoHyperV   = 81 // no Hyper-V module or no vmms service on this computer
	vmExitPermission = 82 // the caller may not manage Hyper-V
	vmExitNoGuest    = 83 // no guest has that name
	vmExitAmbiguous  = 84 // two or more guests have that name
)

const (
	// vmDefaultWait bounds how long `vm start|stop` waits for the new state.
	vmDefaultWait = 120 * time.Second

	// vmSwitchValue is the value the window program's Settings page keeps the
	// owner's switch in (filedo_wpf ShellSettings.AcceptsRestrictedCommands:
	// APP-COMMANDS rule 13), under vmSettingsKey. It is off until the person turns
	// it on; nothing here ever writes it.
	vmSwitchValue = "ShellCommandsRestricted"

	// vmSwitchLabel is the Settings text of that switch (English).
	vmSwitchLabel = "Let other programs ask FileDO to work with my files, screen, clipboard or the network"

	reasonSwitchOff  = "switch-off"
	reasonNoHyperV   = "no-hyper-v"
	reasonPermission = "permission"
	reasonAmbiguous  = "ambiguous"
)

// vmSettingsKey is the HKCU key of the owner's switch. A variable so a test can
// point it at a scratch key.
var vmSettingsKey = `Software\FileDO`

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
	k, err := registry.OpenKey(registry.CURRENT_USER, vmSettingsKey, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	v, _, err := k.GetIntegerValue(vmSwitchValue)
	return err == nil && v == 1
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

// vmGuest is one Hyper-V guest as the scripts print it and the answer carries it.
type vmGuest struct {
	Name           string   `json:"name"`
	ID             string   `json:"id"`
	State          string   `json:"state"`
	UptimeSeconds  int64    `json:"uptimeSeconds"`
	MemoryBytes    int64    `json:"memoryBytes"`
	ProcessorCount int      `json:"processorCount"`
	Generation     int      `json:"generation"`
	Addresses      []string `json:"addresses"`
	Disks          []string `json:"disks"`
}

// vmScriptPrelude opens every script: it stops with 81 when this computer has no
// Hyper-V, and gives the scripts Fail-Vm, which maps "the caller may not manage
// Hyper-V" (a VirtualizationException over a ServerConnectionException) to 82 and
// rethrows anything else.
const vmScriptPrelude = `if (-not (Get-Command Get-VM -ErrorAction SilentlyContinue) -or -not (Get-Service vmms -ErrorAction SilentlyContinue)) { exit 81 }
function Fail-Vm($e) {
  $i = $e.Exception.InnerException
  if ($i -and $i.GetType().Name -eq 'ServerConnectionException') { exit 82 }
  throw $e
}
`

// vmNameLiteral is the PowerShell line that holds the guest name: an encoded
// literal, or $null when the caller asked for every guest.
func vmNameLiteral(name string, filter bool) string {
	if !filter {
		return "$n = $null\n"
	}
	return "$n = " + psDataExpr(name) + "\n"
}

// vmListScript prints the guests (or the one named) as a JSON array.
func vmListScript(name string, filter bool) string {
	return vmNameLiteral(name, filter) + vmScriptPrelude + `try { $all = @(Get-VM) } catch { Fail-Vm $_ }
if ($n -ne $null) {
  $all = @($all | Where-Object { $_.Name -ieq $n })
  if ($all.Count -eq 0) { exit 83 }
}
$out = @(foreach ($v in $all) {
  $ips = @()
  try { $ips = @(Get-VMNetworkAdapter -VM $v | ForEach-Object { $_.IPAddresses } | Where-Object { $_ }) } catch { }
  $disks = @()
  try { $disks = @(Get-VMHardDiskDrive -VM $v | ForEach-Object { $_.Path } | Where-Object { $_ }) } catch { }
  [pscustomobject]@{
    name = [string]$v.Name
    id = [string]$v.Id
    state = [string]$v.State
    uptimeSeconds = [int64]$v.Uptime.TotalSeconds
    memoryBytes = [int64]$v.MemoryAssigned
    processorCount = [int]$v.ProcessorCount
    generation = [int]$v.Generation
    addresses = @($ips | ForEach-Object { [string]$_ })
    disks = @($disks | ForEach-Object { [string]$_ })
  }
})
ConvertTo-Json -InputObject @($out) -Compress -Depth 4
`
}

// vmChangeScript starts or stops the one guest with that name, and prints what it
// was and what it is. A guest already in the wanted state is left alone. The stop
// is the guest's own shutdown: no -Force, no -TurnOff, so a guest that holds
// unsaved work is asked, never cut off.
func vmChangeScript(op, name string) string {
	var skipState, command string
	switch op {
	case "start":
		skipState, command = "Running", "Start-VM -VM $v -ErrorAction Stop | Out-Null"
	case "stop":
		skipState, command = "Off", "Stop-VM -VM $v -Confirm:$false -ErrorAction Stop | Out-Null"
	default:
		panic("vmChangeScript: unknown operation " + op)
	}
	return vmNameLiteral(name, true) + vmScriptPrelude + `try { $all = @(Get-VM) } catch { Fail-Vm $_ }
$all = @($all | Where-Object { $_.Name -ieq $n })
if ($all.Count -eq 0) { exit 83 }
if ($all.Count -gt 1) { exit 84 }
$v = $all[0]
$was = [string]$v.State
if ($was -ne '` + skipState + `') { ` + command + ` }
$v = Get-VM -Id $v.Id
[pscustomobject]@{ name = [string]$v.Name; id = [string]$v.Id; was = $was; state = [string]$v.State; changed = ($was -ne [string]$v.State) } | ConvertTo-Json -Compress
`
}

// vmMapError turns a failed script into FileDO's exit classes. The PowerShell
// text is kept to its first line: a stack of cmdlet noise helps nobody.
func vmMapError(err error, out string) error {
	if errors.Is(err, errRunStopped) {
		return err
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		switch exitErr.ExitCode() {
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
	}
	text := strings.TrimSpace(out)
	if i := strings.IndexByte(text, '\n'); i >= 0 {
		text = strings.TrimSpace(text[:i])
	}
	if text == "" {
		text = err.Error()
	}
	return fmt.Errorf("Hyper-V: %s", text)
}

// vmReadGuests lists the guests, or the one named when filter is set.
func vmReadGuests(ctx context.Context, name string, filter bool) ([]vmGuest, error) {
	out, err := vmRunScript(ctx, vmListScript(name, filter), vmReadTimeout)
	if err != nil {
		return nil, vmMapError(err, out)
	}
	var guests []vmGuest
	if jerr := json.Unmarshal([]byte(strings.TrimSpace(out)), &guests); jerr != nil {
		return nil, errors.New("Hyper-V answered in a form FileDO cannot read")
	}
	for i := range guests {
		if guests[i].Addresses == nil {
			guests[i].Addresses = []string{}
		}
		if guests[i].Disks == nil {
			guests[i].Disks = []string{}
		}
	}
	return guests, nil
}

// vmChange is what a start or a stop left behind. Was is empty when the bound
// passed before the script answered.
type vmChange struct {
	Name     string `json:"name"`
	ID       string `json:"id"`
	Was      string `json:"was"`
	State    string `json:"state"`
	Changed  bool   `json:"changed"`
	TimedOut bool   `json:"-"`
}

// vmChangeState starts or stops the guest and waits up to wait for the new state.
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
