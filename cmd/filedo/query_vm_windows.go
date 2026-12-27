package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"filedo/hvguests"
	"filedo/servwire"
)

// vmReadDirect lists every guest directly through WMI without PowerShell. A
// variable so tests can exercise each path deterministically.
var vmReadDirect = hvguests.ReadDirect

// queryVM lists the Hyper-V guests of this computer, or the one named by
// --name (exact, case-insensitive): state, uptime, memory, processors, network
// addresses and the disk files each guest uses (FILEDO-0362). Read-only.
//
// It tries the direct WMI reader first; on permission refusal it asks
// filedoserv without starting PowerShell, and runs the PowerShell script only
// as the last fallback (FILEDO-1627).
func queryVM(ctx context.Context, args []string) (map[string]any, []string, error) {
	name, err := queryFilter(args, "--name")
	if err != nil {
		return nil, nil, err
	}
	guests, err := vmReadDirect(ctx)
	switch {
	case err == nil:
		guests, err = filterGuests(guests, name)
	case errors.Is(err, hvguests.ErrPermission):
		permErr := err
		guests, err = askGuests(name, permErr)
		if errors.Is(err, permErr) {
			guests, err = vmReadGuests(ctx, name, name != "")
		}
	case ctx.Err() != nil:
		return nil, nil, err
	default:
		guests, err = vmReadGuests(ctx, name, name != "")
		if jsonRefusalReason(err) == reasonPermission {
			guests, err = askGuests(name, err)
		}
	}
	if err != nil {
		return nil, nil, err
	}
	runNumber("guests", len(guests))
	lines := []string{fmt.Sprintf("%d guests", len(guests))}
	for _, g := range guests {
		line := fmt.Sprintf("%-24s %-10s", g.Name, g.State)
		if g.MemoryBytes > 0 {
			line += " " + formatBytesShort(uint64(g.MemoryBytes))
		}
		if g.UptimeSeconds > 0 {
			line += " up " + (time.Duration(g.UptimeSeconds) * time.Second).String()
		}
		if len(g.Addresses) > 0 {
			line += "  " + strings.Join(g.Addresses, ", ")
		}
		lines = append(lines, strings.TrimRight(line, " "))
	}
	return map[string]any{"guests": guests}, lines, nil
}

// filterGuests selects the guest named by name (exact, case-insensitive), or
// all guests when name is empty.
func filterGuests(guests []vmGuest, name string) ([]vmGuest, error) {
	found := make([]vmGuest, 0, len(guests))
	for _, g := range guests {
		if name == "" || strings.EqualFold(g.Name, name) {
			found = append(found, g)
		}
	}
	if name != "" && len(found) == 0 {
		return nil, &jsonRefusalError{code: 11, reason: "target-missing", err: errors.New("no Hyper-V guest has that name")}
	}
	return found, nil
}

// askGuests asks filedoserv for the list Hyper-V refused to this caller
// (FILEDO-1107). Without an answer the refusal stands. The service is sent no
// name: it lists every guest and the choice is made here.
func askGuests(name string, refusal error) ([]vmGuest, error) {
	a, err := askServiceWithin(vmReadTimeout, servwire.Request{Op: servwire.OpVMs})
	if errors.Is(err, errRunStopped) {
		return nil, err
	}
	if err != nil || a.VMs == nil {
		return nil, refusal
	}
	return filterGuests(a.VMs.Guests, name)
}
