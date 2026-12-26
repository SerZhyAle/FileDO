//go:build windows

package main

import (
	"context"
	"strings"

	"filedo/cmdmask"
	"filedo/procinfo"
	"filedo/servwire"
)

// processes answers with the service's own rights about the processes the
// caller named. A number that runs another image by now, or none, is left out.
// Command lines are masked: the caller could not have read them, and one may
// hold somebody's password.
func processes(ctx context.Context, asked []servwire.ProcessRef) ([]servwire.Process, error) {
	// Opened before the names are read, so an open number cannot change hands.
	opened := make([]*procinfo.Process, len(asked))
	for i, ref := range asked {
		opened[i], _ = procinfo.Open(ref.PID)
	}
	defer func() {
		for _, p := range opened {
			if p != nil {
				p.Close()
			}
		}
	}()
	names, err := procinfo.Names()
	if err != nil {
		return nil, err
	}
	out := []servwire.Process{}
	for i, ref := range asked {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if name, ok := names[ref.PID]; !ok || !strings.EqualFold(name, ref.Name) {
			continue
		}
		out = append(out, readProcess(ref.PID, opened[i]))
	}
	return out, nil
}

// readProcess reads p, which is nil when the process refused to be opened.
func readProcess(pid uint32, p *procinfo.Process) servwire.Process {
	r := servwire.Process{PID: pid, SessionID: procinfo.SessionID(pid)}
	if p == nil {
		r.Refused = true
		return r
	}
	r.Path = p.Path()
	var createdNano int64
	r.StartedAt, createdNano, r.CPUSeconds = p.TimesDetailed()
	r.StartTicks = procinfo.StartTicks(createdNano)
	r.WorkingSetBytes = p.WorkingSet()
	r.Account = p.Account()
	line, err := p.CommandLine()
	r.CommandLine = cmdmask.Mask(line)
	r.Refused = r.Path == "" || err != nil
	return r
}
