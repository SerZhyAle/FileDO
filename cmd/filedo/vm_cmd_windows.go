package main

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"filedo/hvguests"
)

// `filedo vm start|stop|save|restart|resume <guest> [--wait <dur>]` changes the
// state of one Hyper-V guest (FILEDO-0362, FILEDO-1440). It works only while the
// owner's switch "let other programs ask FileDO to work with my files, screen,
// clipboard or the network" is on. A guest's power is cut only by "restart
// --force"; without it stop and restart go through the guest's own shutdown. A
// change Hyper-V refuses to the caller is asked of filedoserv.

const vmUsage = "Expected vm start|stop|save|restart|resume <guest> [--wait <dur>] (restart also takes --force). Run filedo help"

// vmOpForced is the operation of "restart --force": the hard restart.
const vmOpForced = hvguests.ChangeRestartForce

// parseVMArgs reads the operation, the guest name and --wait. A name that starts
// with a hyphen is given after "--".
func parseVMArgs(args []string) (op, name string, wait time.Duration, err error) {
	op, name, wait, _, err = parseVMArgsFull(args)
	return op, name, wait, err
}

// parseVMArgsFull reads the operation, the guest name, --wait and bare
// nohist/no_history tokens before "--". A name that starts with a hyphen or
// equals nohist/no_history is given after "--".
func parseVMArgsFull(args []string) (op, name string, wait time.Duration, noHist bool, err error) {
	wait = vmDefaultWait
	seenWait, force := false, false
	endOpts := false
	var words []string
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if !endOpts && tok == "--" {
			endOpts = true
			continue
		}
		if !endOpts && len(tok) > 1 && strings.HasPrefix(tok, "-") {
			key, val, hasVal := strings.Cut(tok, "=")
			if strings.EqualFold(tok, "--force") && !force {
				force = true
				continue
			}
			if !strings.EqualFold(key, "--wait") || seenWait {
				return "", "", 0, false, exitClassf(10, "%s", vmUsage)
			}
			seenWait = true
			if !hasVal {
				if i+1 >= len(args) {
					return "", "", 0, false, exitClassf(10, "%s", vmUsage)
				}
				i++
				val = args[i]
			}
			d, perr := parseWaitDuration(val)
			if perr != nil {
				return "", "", 0, false, exitClassf(10, "--wait: %v", perr)
			}
			wait = d
			continue
		}
		if !endOpts && isNoHistToken(tok) {
			noHist = true
			continue
		}
		words = append(words, tok)
	}
	if len(words) != 2 {
		return "", "", 0, false, exitClassf(10, "%s", vmUsage)
	}
	op = strings.ToLower(words[0])
	switch op {
	case "start", "stop", "save", "restart", "resume":
	default:
		return "", "", 0, false, exitClassf(10, "Unknown vm operation %q. %s", words[0], vmUsage)
	}
	if force {
		if op != "restart" {
			return "", "", 0, false, exitClassf(10, "--force applies to vm restart only. %s", vmUsage)
		}
		op = vmOpForced
	}
	name = strings.TrimSpace(words[1])
	if name == "" {
		return "", "", 0, false, exitClassf(10, "%s", vmUsage)
	}
	return op, name, wait, noHist, nil
}

func handleVMCommand(args []string, hl *HistoryLogger) error {
	op, name, wait, noHist, err := parseVMArgsFull(args)
	if err != nil {
		usageFailure("vm", append([]string{"vm"}, args...), "%v", err)
		return err
	}
	if noHist && hl != nil {
		hl.enabled = false
	}
	force := op == vmOpForced
	if force {
		op = "restart"
	}
	command := "vm " + op
	hl.SetCommand("vm", name, command)
	beginRun(runActs, command, name, append([]string{"vm"}, args...))
	if isDryRun() {
		return &jsonRefusalError{
			code:   10,
			reason: reasonBadArgument,
			err:    errors.New("--dry-run does not apply to vm: it changes a guest's state and has no preview"),
		}
	}
	if perr := refusePlanOutUnsupported("vm"); perr != nil {
		return perr
	}
	restoreModes, rmErr := applyPendingRunModes(command)
	if rmErr != nil {
		return rmErr
	}
	defer restoreModes()

	// The owner's switch is checked before anything touches Hyper-V, and a guest
	// name that does not exist is refused the same way.
	if !vmSwitchOn() {
		return vmRefuseSwitchOff(command)
	}

	runStep(command, fmt.Sprintf("%s the guest %q (wait up to %s)", op, name, wait))
	change := op
	if force {
		change = vmOpForced
	}
	res, err := vmChangeState(inspectContext(), change, name, wait)
	if jsonRefusalReason(err) == reasonPermission {
		res, err = askVMChange(change, name, wait, err)
	}
	if err != nil {
		return err
	}
	data := map[string]any{"name": res.Name, "id": res.ID, "state": res.State, "changed": res.Changed}
	if res.Was != "" {
		data["was"] = res.Was
	}
	runSetData(data)
	if res.TimedOut {
		return &jsonRefusalError{
			code:   2,
			reason: reasonTimeout,
			err:    fmt.Errorf("%s did not reach the state asked for within %s; it is %s", res.Name, wait, res.State),
		}
	}
	if !jsonOutputMode {
		if res.Changed {
			fmt.Printf("%s: %s (was %s)\n", res.Name, res.State, res.Was)
		} else {
			fmt.Printf("%s: already %s, nothing changed\n", res.Name, res.State)
		}
	}
	return nil
}
