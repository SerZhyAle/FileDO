//go:build windows

package procwatch

import (
	"context"

	"filedo/procinfo"
)

// System reads the running processes of this computer.
type System struct{}

// Processes lists every process with the figures the system list tells.
func (System) Processes(ctx context.Context) ([]Process, error) {
	all, err := procinfo.Counters(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Process, len(all))
	for i, c := range all {
		working, private := c.WorkingSetBytes, c.PrivateBytes
		handles, threads := uint64(c.HandleCount), uint64(c.ThreadCount)
		out[i] = Process{
			PID:             c.PID,
			ParentPID:       c.ParentPID,
			Name:            c.Name,
			CreatedUnixNano: c.CreatedUnixNano,
			WorkingSetBytes: &working,
			PrivateBytes:    &private,
			Handles:         &handles,
			Threads:         &threads,
		}
	}
	return out, nil
}

// GUIObjects leaves a count the process did not give as nil.
func (System) GUIObjects(pid uint32) (gdi, user *uint64) {
	counts, _ := procinfo.GUIResources(pid) // the nil count is the report
	widen := func(n *uint32) *uint64 {
		if n == nil {
			return nil
		}
		v := uint64(*n)
		return &v
	}
	return widen(counts.GDIObjects), widen(counts.UserObjects)
}
