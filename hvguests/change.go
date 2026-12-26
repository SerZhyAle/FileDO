package hvguests

// The state changes of "filedo vm start|stop|save|restart|resume" as both
// programs run them: the client in its own process, the filedoserv service for
// a caller Hyper-V refuses (FILEDO-1440). The script, its exit codes, the
// encoded guest name and the owner's switch are here once.

import (
	"encoding/base64"
	"strings"
	"unicode/utf16"
)

// Exit codes of the scripts. They sit clear of the ones PowerShell itself uses
// (0, 1).
const (
	ExitNoHyperV   = 81 // no Hyper-V module or no vmms service on this computer
	ExitPermission = 82 // the caller may not manage Hyper-V
	ExitNoGuest    = 83 // no guest has that name
	ExitAmbiguous  = 84 // two or more guests have that name
)

// The state changes; there are no others.
const (
	ChangeStart        = "start"
	ChangeStop         = "stop"
	ChangeSave         = "save"
	ChangeResume       = "resume"
	ChangeRestart      = "restart"
	ChangeRestartForce = "restart-force" // the hard restart of "restart --force"
)

// The owner's switch "let other programs ask FileDO to work with my files,
// screen, clipboard or the network", in the account's own registry hive. The
// window program writes it; nothing here does.
const (
	SwitchKey   = `Software\FileDO`
	SwitchValue = "ShellCommandsRestricted"
)

// IsChange reports whether op is one of the state changes.
func IsChange(op string) bool {
	switch op {
	case ChangeStart, ChangeStop, ChangeSave, ChangeResume, ChangeRestart, ChangeRestartForce:
		return true
	}
	return false
}

// Literal is the PowerShell expression that gives s: an encoded literal, so s
// is never script text.
func Literal(s string) string {
	u := utf16.Encode([]rune(s))
	raw := make([]byte, 0, len(u)*2)
	for _, c := range u {
		raw = append(raw, byte(c), byte(c>>8))
	}
	return "[Text.Encoding]::Unicode.GetString([Convert]::FromBase64String('" + base64.StdEncoding.EncodeToString(raw) + "'))"
}

// NameLine is the line that sets $n: the one guest wanted, or $null when the
// caller asked for every guest.
func NameLine(name string, filter bool) string {
	if !filter {
		return "$n = $null\n"
	}
	return "$n = " + Literal(name) + "\n"
}

// Change is what a state change left behind. Was is empty when the bound passed
// before the script answered.
type Change struct {
	Name     string `json:"name"`
	ID       string `json:"id"`
	Was      string `json:"was"`
	State    string `json:"state"`
	Changed  bool   `json:"changed"`
	TimedOut bool   `json:"timedOut,omitempty"`
}

// Outcome is a state change as the service answers it: the change, or how the
// script failed - its exit code and the first line of what it said.
type Outcome struct {
	Change
	Exit int    `json:"exit,omitempty"` // 0: the change is the answer
	Text string `json:"text,omitempty"`
}

// ChangeScript changes the state of the one guest with that name, and prints
// what it was and what it is. A guest already in the wanted state is left alone.
// The stop is the guest's own shutdown: no -Force, no -TurnOff, so a guest that
// holds unsaved work is asked, never cut off. Restart-VM is a hard restart (a
// power cut), so only the forced restart runs it; a plain restart is that same
// shutdown followed by a start. op must be one IsChange accepts.
func ChangeScript(op, name string) string {
	const (
		start    = "Start-VM -VM $v -ErrorAction Stop | Out-Null"
		shutdown = "Stop-VM -VM $v -Confirm:$false -ErrorAction Stop | Out-Null"
	)
	// An empty skipState means the operation is done whatever the state is, and
	// then it counts as a change although the guest may end as it began.
	var skipState, command string
	switch op {
	case ChangeStart:
		skipState, command = "Running", start
	case ChangeStop:
		skipState, command = "Off", shutdown
	case ChangeSave:
		skipState, command = "Saved", "Save-VM -VM $v -Confirm:$false -ErrorAction Stop | Out-Null"
	case ChangeResume:
		// Resume-VM is for a paused guest; a saved one is woken by a start.
		skipState = "Running"
		command = "if ($was -eq 'Paused') { Resume-VM -VM $v -Confirm:$false -ErrorAction Stop | Out-Null } " +
			"elseif ($was -eq 'Saved') { " + start + " } " +
			"else { throw \"the guest is $was, not paused or saved\" }"
	case ChangeRestart:
		command = "if ($was -eq 'Running') { " + shutdown + "; " + start + " } " +
			"elseif ($was -eq 'Off') { " + start + " } " +
			"else { throw \"the guest is $was; resume it before a restart\" }"
	case ChangeRestartForce:
		command = "Restart-VM -VM $v -Force -ErrorAction Stop | Out-Null"
	default:
		panic("hvguests: unknown operation " + op)
	}
	return NameLine(name, true) + Prelude + `try { $all = @(Get-VM) } catch { Fail-Vm $_ }
$all = @($all | Where-Object { $_.Name -ieq $n })
if ($all.Count -eq 0) { exit 83 }
if ($all.Count -gt 1) { exit 84 }
$v = $all[0]
$was = [string]$v.State
$skip = '` + skipState + `'
if ($was -ne $skip) { ` + command + ` }
$v = Get-VM -Id $v.Id
[pscustomobject]@{ name = [string]$v.Name; id = [string]$v.Id; was = $was; state = [string]$v.State; changed = ($skip -eq '' -or $was -ne [string]$v.State) } | ConvertTo-Json -Compress
`
}

// FirstLine keeps the first line of what PowerShell said: a stack of cmdlet
// noise helps nobody.
func FirstLine(out string) string {
	text := strings.TrimSpace(out)
	if i := strings.IndexByte(text, '\n'); i >= 0 {
		text = strings.TrimSpace(text[:i])
	}
	return text
}
