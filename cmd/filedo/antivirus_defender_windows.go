package main

import (
	"errors"
	"fmt"
	"strings"

	"golang.org/x/sys/windows"
)

// The Microsoft Defender side of the antivirus verbs (APP-COMMANDS section 22, FILEDO-1869): the plain
// preference cmdlets through the Windows PowerShell runner, and every change read back. Nothing here hides
// the call: no encoded command and no policy switch.

type avState string

const (
	avExcluded    avState = "excluded"
	avPartial     avState = "partial"
	avNotExcluded avState = "not-excluded"
	avUnknown     avState = "unknown" // Windows shows the list to administrators only
)

var (
	errAvInactive    = errors.New("Microsoft Defender Antivirus is not the active antivirus")
	errAvNotElevated = errors.New("run it as administrator: only an administrator can change the Defender exclusions")
	errAvReadBack    = errors.New("Defender does not show the change; tamper protection or a policy may ignore it")
)

type avEngine struct {
	run      func(script string) (string, error)
	elevated func() bool
}

func avSystemEngine() avEngine {
	return avEngine{run: vdPowerShell, elevated: func() bool { return windows.GetCurrentProcessToken().IsElevated() }}
}

// avProbeScript says whether Defender is the active antivirus.
const avProbeScript = `$active = $false
try {
    $s = Get-MpComputerStatus
    $active = [bool]$s.AntivirusEnabled -and (-not $s.AMRunningMode -or $s.AMRunningMode -eq 'Normal')
} catch {}
if (-not $active) { Write-Output 'FDAV|inactive'; Write-Output 'FDAV|end'; return }
`

// avListScript prints the two exclusion lists.
const avListScript = `$p = Get-MpPreference
foreach ($e in $p.ExclusionPath) { Write-Output ('FDAV|path|' + $e) }
foreach ($e in $p.ExclusionProcess) { Write-Output ('FDAV|process|' + $e) }
`

const avEndScript = "Write-Output 'FDAV|end'"

type avListed struct {
	paths, processes map[string]bool
	hidden           bool
}

func avKey(path string) string { return strings.ToLower(strings.TrimRight(path, `\`)) }

// read asks Defender; without list it only asks whether Defender is active.
func (e avEngine) read(list bool) (avListed, error) {
	l := avListed{paths: map[string]bool{}, processes: map[string]bool{}}
	script := avProbeScript
	if list {
		script += avListScript
	}
	out, err := e.run(script + avEndScript)
	if err != nil {
		return l, fmt.Errorf("read the Defender settings: %w", avRunError(out, err))
	}
	inactive, complete := false, false
	for _, line := range strings.Split(out, "\n") {
		rest, ok := strings.CutPrefix(strings.TrimRight(line, "\r"), "FDAV|")
		if !ok {
			continue
		}
		kind, value, _ := strings.Cut(rest, "|")
		switch {
		case kind == "inactive":
			inactive = true
		case kind == "end":
			complete = true
		case strings.HasPrefix(value, "N/A:"): // the list is withheld from this caller
			l.hidden = true
		case kind == "path":
			l.paths[avKey(value)] = true
		case kind == "process":
			l.processes[avKey(value)] = true
		}
	}
	if !complete {
		return l, errors.New("read the Defender settings: the answer is not complete")
	}
	if inactive {
		return l, errAvInactive
	}
	return l, nil
}

func avRunError(out string, err error) error {
	if text := strings.TrimSpace(out); text != "" {
		return fmt.Errorf("%s: %w", text, err)
	}
	return err
}

// state counts the targets that are listed. A leftover of an earlier selection makes "nothing" partial:
// something of this program is still excluded.
func (l avListed) state(t avTargets) avState {
	if l.hidden {
		return avUnknown
	}
	listed := 0
	for _, p := range t.Paths {
		if l.paths[avKey(p)] {
			listed++
		}
	}
	for _, p := range t.Processes {
		if l.processes[avKey(p)] {
			listed++
		}
	}
	switch {
	case listed == len(t.Paths)+len(t.Processes):
		return avExcluded
	case listed > 0:
		return avPartial
	}
	for _, p := range t.Stale {
		if l.paths[avKey(p)] {
			return avPartial
		}
	}
	return avNotExcluded
}

// Status says how much of t is excluded; a caller that is not elevated learns only whether Defender is
// active.
func (e avEngine) Status(t avTargets) (avState, error) {
	if !e.elevated() {
		_, err := e.read(false)
		return avUnknown, err
	}
	l, err := e.read(true)
	if err != nil {
		return avUnknown, err
	}
	return l.state(t), nil
}

// Add excludes t and succeeds only when every target is listed afterwards.
func (e avEngine) Add(t avTargets) (avState, error) {
	return e.change("Add-MpPreference", t.Paths, t.Processes, t, avExcluded)
}

// Remove clears t and its leftovers and succeeds only when none of them is listed afterwards.
func (e avEngine) Remove(t avTargets) (avState, error) {
	paths := append(append([]string{}, t.Paths...), t.Stale...)
	return e.change("Remove-MpPreference", paths, t.Processes, t, avNotExcluded)
}

func (e avEngine) change(cmdlet string, paths, processes []string, t avTargets, want avState) (avState, error) {
	if !e.elevated() {
		return avUnknown, errAvNotElevated
	}
	if _, err := e.read(false); err != nil {
		return avUnknown, err
	}
	var script strings.Builder
	for _, part := range []struct {
		option string
		values []string
	}{{"-ExclusionPath", paths}, {"-ExclusionProcess", processes}} {
		if len(part.values) == 0 {
			continue
		}
		items := make([]string, len(part.values))
		for i, v := range part.values {
			items[i] = "(" + psDataExpr(v) + ")"
		}
		fmt.Fprintf(&script, "%s %s @(%s)\n", cmdlet, part.option, strings.Join(items, ", "))
	}
	if script.Len() == 0 {
		return avUnknown, errors.New("there is nothing to change")
	}
	out, runErr := e.run(script.String())
	if errors.Is(runErr, errRunStopped) {
		return avUnknown, runErr
	}
	// The list is the answer, whatever the cmdlet said.
	l, err := e.read(true)
	if err != nil {
		return avUnknown, err
	}
	state := l.state(t)
	if state == want {
		return state, nil
	}
	if runErr != nil {
		return state, fmt.Errorf("%w: %v", errAvReadBack, avRunError(out, runErr))
	}
	return state, errAvReadBack
}
