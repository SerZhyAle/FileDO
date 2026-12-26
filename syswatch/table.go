package syswatch

import (
	"cmp"
	"slices"
	"time"

	"filedo/cmdmask"
	"filedo/histstore"
)

const (
	// endedKept is how long an ended process can still be named as a parent.
	endedKept = int64(time.Minute / time.Millisecond)
	// sameStart is how far the time of a start event and the time the process
	// listing gives for the same process may differ.
	sameStart = int64(time.Second / time.Millisecond)
)

// listed is one process of the listing of all processes.
type listed struct {
	pid, ppid uint32
	start     int64 // Unix ms
	name      string
}

type ended struct {
	p  histstore.Process
	at int64
}

// table holds the running processes and those that ended a moment ago. A process
// is known by pid and start time, never by pid alone. Not safe for concurrent use.
type table struct {
	running map[uint32]histstore.Process
	ended   []ended
}

func newTable() *table { return &table{running: map[uint32]histstore.Process{}} }

func same(a, b int64) bool { return a-b <= sameStart && b-a <= sameStart }

// parent fills the name and start time of the parent of p. A process that
// started after p is another one with the same number: left empty.
func (t *table) parent(p *histstore.Process) {
	best, ok := t.running[p.PPID]
	if !ok || best.Start > p.Start {
		ok = false
		for _, e := range t.ended {
			if e.p.PID == p.PPID && e.p.Start <= p.Start && e.at >= p.Start && (!ok || e.p.Start > best.Start) {
				best, ok = e.p, true
			}
		}
	}
	if ok {
		p.PName, p.PStart = best.Name, best.Start
	}
}

func (t *table) remember(p histstore.Process, at int64) {
	t.ended = slices.DeleteFunc(t.ended, func(e ended) bool { return at-e.at > endedKept })
	t.ended = append(t.ended, ended{p, at})
}

// put makes p the running process of its number. The one that held the number
// has ended without a word: its end line is returned.
func (t *table) put(p histstore.Process, now int64) []histstore.Line {
	var lines []histstore.Line
	if old, ok := t.running[p.PID]; ok && !same(old.Start, p.Start) {
		lines = append(lines, t.lose(old, now))
	}
	t.running[p.PID] = p
	return lines
}

func (t *table) lose(p histstore.Process, now int64) histstore.Line {
	delete(t.running, p.PID)
	t.remember(p, now)
	return histstore.Line{K: histstore.KindEnd, T: now,
		Process: histstore.Process{PID: p.PID, Start: p.Start, State: histstore.EndedInGap}}
}

// make builds the process of an event. The command line is masked here.
func (t *table) make(e procEvent, start int64) histstore.Process {
	p := histstore.Process{PID: e.pid, Start: start, PPID: e.ppid, Name: e.image,
		Cmd: cmdmask.Mask(e.cmdLine), Cut: e.cut}
	t.parent(&p)
	return p
}

// start takes a start event.
func (t *table) start(e procEvent) []histstore.Line {
	p := t.make(e, e.at)
	lines := t.put(p, e.at)
	return append(lines, histstore.Line{K: histstore.KindStart, T: e.at, Process: p})
}

// end takes an end event. An end of a process that was never seen is dropped:
// without its start time it cannot be told from another of the same number.
func (t *table) end(e procEvent) []histstore.Line {
	p, ok := t.running[e.pid]
	if !ok || p.Start > e.at+sameStart {
		return nil
	}
	delete(t.running, e.pid)
	t.remember(p, e.at)
	return []histstore.Line{{K: histstore.KindEnd, T: e.at,
		Process: histstore.Process{PID: p.PID, Start: p.Start, Code: e.code}}}
}

// live adds processes that already run: those of found that the table does not
// hold. A process of events gives the command line; found gives the start time.
func (t *table) live(events []procEvent, found []listed, now int64) []histstore.Line {
	byPID := map[uint32]procEvent{}
	for _, e := range events {
		byPID[e.pid] = e
	}
	// Parents start first, so they are in the table when a child asks.
	found = slices.Clone(found)
	slices.SortFunc(found, func(a, b listed) int { return cmp.Compare(a.start, b.start) })
	var lines []histstore.Line
	for _, f := range found {
		if old, ok := t.running[f.pid]; ok && same(old.Start, f.start) {
			continue
		}
		if old, ok := t.running[f.pid]; ok && old.Start > f.start {
			continue // the listing is older than what the events have told since
		}
		if slices.ContainsFunc(t.ended, func(e ended) bool { return e.p.PID == f.pid && same(e.p.Start, f.start) }) {
			continue // ended while the listing was waiting to be applied
		}
		e, ok := byPID[f.pid]
		if !ok || f.start > e.at+sameStart {
			e = procEvent{pid: f.pid, ppid: f.ppid, image: f.name}
		}
		p := t.make(e, f.start)
		lines = append(lines, t.put(p, now)...)
		lines = append(lines, histstore.Line{K: histstore.KindLive, T: now, Process: p})
	}
	return lines
}

// gone gives the processes of the table that found does not hold.
func (t *table) gone(found []listed) []histstore.Process {
	at := map[uint32]int64{}
	for _, f := range found {
		at[f.pid] = f.start
	}
	var gone []histstore.Process
	for pid, p := range t.running {
		if start, ok := at[pid]; !ok || !same(start, p.Start) {
			gone = append(gone, p)
		}
	}
	return gone
}

// endInGap ends those of gone that no event has ended since.
func (t *table) endInGap(gone []histstore.Process, now int64) []histstore.Line {
	var lines []histstore.Line
	for _, p := range gone {
		if cur, ok := t.running[p.PID]; ok && cur.Start == p.Start {
			lines = append(lines, t.lose(p, now))
		}
	}
	return lines
}

// all gives a live line for every running process.
func (t *table) all(now int64) []histstore.Line {
	lines := make([]histstore.Line, 0, len(t.running))
	for _, p := range t.running {
		lines = append(lines, histstore.Line{K: histstore.KindLive, T: now, Process: p})
	}
	slices.SortFunc(lines, func(a, b histstore.Line) int { return cmp.Compare(a.Start, b.Start) })
	return lines
}
