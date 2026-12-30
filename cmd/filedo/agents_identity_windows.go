//go:build windows

package main

import (
	"context"

	"filedo/procinfo"
)

func defaultAgentAncestors(pid int) ([]agentAncestorProcess, error) {
	if pid <= 0 {
		return nil, nil
	}
	entries, err := procinfo.Ancestors(context.Background(), uint32(pid), agentHostWalkMaxDepth)
	if err != nil {
		return nil, err
	}
	out := make([]agentAncestorProcess, 0, len(entries))
	for _, e := range entries {
		out = append(out, agentAncestorProcess{
			PID:        e.PID,
			Name:       e.Name,
			StartTicks: e.StartTicks,
		})
	}
	return out, nil
}
