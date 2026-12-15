package main

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// queryVM lists the Hyper-V guests of this computer, or the one named by
// --name (exact, case-insensitive): state, uptime, memory, processors, network
// addresses and the disk files each guest uses (FILEDO-0362). Read-only.
func queryVM(ctx context.Context, args []string) (map[string]any, []string, error) {
	name, err := queryFilter(args, "--name")
	if err != nil {
		return nil, nil, err
	}
	guests, err := vmReadGuests(ctx, name, name != "")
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
