//go:build windows

package procinfo

import "context"

// ProcessCounters are the figures the system process list tells for one process
// without opening it.
type ProcessCounters struct {
	PID             uint32
	ParentPID       uint32
	Name            string
	CreatedUnixNano int64 // 0 when not told
	WorkingSetBytes uint64
	PrivateBytes    uint64
	HandleCount     uint32
	ThreadCount     uint32
}

// Counters reads the figures of every running process in one system call, cheap
// enough to repeat at a short interval.
func Counters(ctx context.Context) ([]ProcessCounters, error) {
	raw, err := enumerateRawProcesses(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]ProcessCounters, len(raw))
	for i, r := range raw {
		out[i] = ProcessCounters{
			PID:             r.pid,
			ParentPID:       r.parentPID,
			Name:            r.name,
			CreatedUnixNano: r.createdUnixNano,
			WorkingSetBytes: r.workingSet,
			PrivateBytes:    r.privateBytes,
			HandleCount:     r.handles,
			ThreadCount:     r.threads,
		}
	}
	return out, nil
}
