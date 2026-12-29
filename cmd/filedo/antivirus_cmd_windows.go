package main

import (
	"errors"
	"fmt"
)

// The verbs `antivirus status`, `antivirus add` and `antivirus remove` (APP-COMMANDS section 22,
// FILEDO-1870): run by the process that received them, never forwarded, not offered through
// REMOTE-CONTROL and not gated by the external-control switch. A command line never raises an elevation
// prompt: a caller that may not change Defender is refused.

const (
	avStatusVerb = "antivirus status"
	avAddVerb    = "antivirus add"
	avRemoveVerb = "antivirus remove"
)

// The seams the tests swap: the Defender side and the choice of targets.
var (
	avCmdEngine  = avSystemEngine
	avCmdTargets = func() (avTargets, error) {
		in, err := avInstallFromSystem()
		if err != nil {
			return avTargets{}, err
		}
		return avSystemSelector().targets(in)
	}
)

func runAntivirusAppCmd(e *appCmdEntry, args []string, reqID string, jsonOut bool) int {
	var targets avTargets
	// An answer that carries a state carries the targets it speaks about.
	answer := func(status string, code int, reason, message string, state avState) int {
		resp := appCmdResponse{
			SchemaVersion: appCmdSchemaVersion,
			RequestID:     reqID,
			Command:       e.Name,
			Status:        status,
			Verdict:       appCmdVerdict(status, code),
			ExitCode:      code,
			Reason:        reason,
			Message:       message,
		}
		if state != "" {
			resp.Data = map[string]interface{}{
				"state":     string(state),
				"paths":     append([]string{}, targets.Paths...),
				"processes": append([]string{}, targets.Processes...),
			}
		}
		return printAppCmdResponse(resp, jsonOut)
	}

	opts, problem := parseAppCmdArgs(e, args)
	if problem != "" {
		return answer("refused", 10, reasonBadArgument, problem, "")
	}
	// The manifest requires --yes to be present; --yes=false is present and confirms nothing.
	if e.Name == avAddVerb && opts["yes"] != "true" {
		return answer("refused", 10, reasonBadArgument, "antivirus add changes the Microsoft Defender exclusions and needs --yes.", "")
	}
	engine := avCmdEngine()
	if e.Name != avStatusVerb && !engine.elevated() {
		return answer("refused", 12, reasonNeedsPerson, fmt.Sprintf("%s: %v.", e.Name, errAvNotElevated), "")
	}
	targets, err := avCmdTargets()
	if err != nil {
		return answer("failed", 1, "not-proven", fmt.Sprintf("%s: the program's own files could not be chosen: %v.", e.Name, err), "")
	}

	var state avState
	switch e.Name {
	case avStatusVerb:
		state, err = engine.Status(targets)
	case avAddVerb:
		state, err = engine.Add(targets)
	case avRemoveVerb:
		state, err = engine.Remove(targets)
	default:
		return answer("refused", 10, reasonUnknownVerb, fmt.Sprintf("%s is not an antivirus verb.", e.Name), "")
	}
	switch {
	case errors.Is(err, errAvInactive):
		return answer("failed", 11, "target-missing", fmt.Sprintf("%s: %v.", e.Name, err), state)
	case errors.Is(err, errAvReadBack):
		return answer("failed", 1, "verify-mismatch", fmt.Sprintf("%s: %v.", e.Name, err), state)
	case err != nil:
		return answer("failed", 1, "not-proven", fmt.Sprintf("%s: %v.", e.Name, err), state)
	}
	message := fmt.Sprintf("Defender exclusions of FileDO: %s (%d path(s), %d process(es)).", state, len(targets.Paths), len(targets.Processes))
	if state == avUnknown {
		message = "Defender exclusions of FileDO: unknown; Windows shows the list to administrators only."
	}
	return answer("done", 0, "", message, state)
}
