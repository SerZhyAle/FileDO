package main

import (
	"errors"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

const avFakeEnd = "FDAV|end\r\n"

// avFakeDefender answers the scripts from a list in memory; nothing here runs PowerShell.
type avFakeDefender struct {
	listed   []string // "path|X" and "process|X"
	inactive bool
	ignore   []string // what the next change leaves listed or not listed
	changes  int
	fail     error
}

func (f *avFakeDefender) run(script string) (string, error) {
	if strings.Contains(script, "Add-MpPreference") || strings.Contains(script, "Remove-MpPreference") {
		f.changes++
		return "", f.fail
	}
	if f.inactive {
		return "FDAV|inactive\r\n" + avFakeEnd, nil
	}
	out := ""
	if strings.Contains(script, "Get-MpPreference") {
		for _, l := range f.listed {
			out += "FDAV|" + l + "\r\n"
		}
	}
	return out + avFakeEnd, nil
}

func (f *avFakeDefender) engine(elevated bool) avEngine {
	return avEngine{run: f.run, elevated: func() bool { return elevated }}
}

func TestAvDefenderStates(t *testing.T) {
	targets := avTargets{Paths: []string{`C:\P\FileDO`}, Processes: []string{`C:\P\FileDO\filedo.exe`},
		Stale: []string{`C:\P\FileDO\FileDOShell.dll`}}
	path, process := `path|c:\p\filedo\`, `process|C:\P\FileDO\filedo.exe`
	for _, c := range []struct {
		name   string
		listed []string
		want   avState
	}{
		{"all", []string{path, process}, avExcluded},
		{"one", []string{path}, avPartial},
		{"none", []string{`path|C:\Else`}, avNotExcluded},
		{"a leftover only", []string{`path|C:\P\FileDO\FileDOShell.dll`}, avPartial},
		{"withheld", []string{"path|N/A: Must be an administrator to view exclusions"}, avUnknown},
	} {
		f := &avFakeDefender{listed: c.listed}
		if got, err := f.engine(true).Status(targets); got != c.want || err != nil {
			t.Errorf("%s: %s, %v; want %s", c.name, got, err, c.want)
		}
	}

	f := &avFakeDefender{listed: []string{path, process}}
	if got, err := f.engine(false).Status(targets); got != avUnknown || err != nil {
		t.Errorf("status, not elevated: %s, %v", got, err)
	}
	if _, err := f.engine(false).Add(targets); !errors.Is(err, errAvNotElevated) || f.changes != 0 {
		t.Errorf("add, not elevated: %v, %d changes", err, f.changes)
	}

	f = &avFakeDefender{inactive: true}
	for _, elevated := range []bool{true, false} {
		if _, err := f.engine(elevated).Status(targets); !errors.Is(err, errAvInactive) {
			t.Errorf("status of an inactive Defender, elevated %v: %v", elevated, err)
		}
	}
	_, addErr := f.engine(true).Add(targets)
	_, removeErr := f.engine(true).Remove(targets)
	if !errors.Is(addErr, errAvInactive) || !errors.Is(removeErr, errAvInactive) || f.changes != 0 {
		t.Errorf("change of an inactive Defender: %v, %v, %d changes", addErr, removeErr, f.changes)
	}
}

func TestAvDefenderReadBack(t *testing.T) {
	targets := avTargets{Paths: []string{`C:\P\FileDO`}, Processes: []string{`C:\P\FileDO\filedo.exe`}}
	both := []string{`path|C:\P\FileDO`, `process|C:\P\FileDO\filedo.exe`}
	// The cmdlet says nothing and changes nothing, as under tamper protection.
	if got, err := (&avFakeDefender{}).engine(true).Add(targets); got != avNotExcluded || !errors.Is(err, errAvReadBack) {
		t.Errorf("ignored add: %s, %v", got, err)
	}
	if got, err := (&avFakeDefender{listed: both[:1]}).engine(true).Remove(targets); got != avPartial || !errors.Is(err, errAvReadBack) {
		t.Errorf("ignored remove: %s, %v", got, err)
	}
	// The list decides, whatever the cmdlet said.
	failed := errors.New("exit status 1")
	if got, err := (&avFakeDefender{listed: both, fail: failed}).engine(true).Add(targets); got != avExcluded || err != nil {
		t.Errorf("listed add: %s, %v", got, err)
	}
	if _, err := (&avFakeDefender{fail: failed}).engine(true).Add(targets); !errors.Is(err, errAvReadBack) {
		t.Errorf("failed add: %v", err)
	}
	cut := avEngine{run: func(string) (string, error) { return "", nil }, elevated: func() bool { return true }}
	if got, err := cut.Status(targets); got != avUnknown || err == nil {
		t.Errorf("an answer without its end: %s, %v", got, err)
	}
}

// avShadowDefender replaces the Defender cmdlets with functions over a list in the script's own process:
// the real scripts run in Windows PowerShell and the machine's settings are not touched.
const avShadowDefender = `$script:paths = @(); $script:procs = @()
function Get-MpComputerStatus { [pscustomobject]@{ AntivirusEnabled = $true; AMRunningMode = 'Normal' } }
function Get-MpPreference { [pscustomobject]@{ ExclusionPath = $script:paths; ExclusionProcess = $script:procs } }
function Add-MpPreference { param($ExclusionPath, $ExclusionProcess) $script:paths += $ExclusionPath; $script:procs += $ExclusionProcess }
function Remove-MpPreference { param($ExclusionPath, $ExclusionProcess) }
`

func TestAvDefenderScriptsInPowerShell(t *testing.T) {
	// A misspelt shadow would reach the real cmdlet, which changes nothing for a caller that is not elevated.
	if windows.GetCurrentProcessToken().IsElevated() {
		t.Skip("runs only without administrator rights")
	}
	var changes []string
	e := avEngine{elevated: func() bool { return true }, run: func(script string) (string, error) {
		if strings.Contains(script, "Add-MpPreference") {
			changes = append(changes, script)
		}
		// Every run is its own process, so a read replays the changes before it.
		if strings.Contains(script, "Get-MpPreference") {
			script = strings.Join(changes, "") + script
		}
		return vdPowerShell(avShadowDefender + script)
	}}
	targets := avTargets{Paths: []string{`C:\Fake\Ünï ’quoted’; $x`}, Processes: []string{`C:\Fake\filedo.exe`}}
	if got, err := e.Add(targets); got != avExcluded || err != nil {
		t.Fatalf("add: %s, %v", got, err)
	}
}
