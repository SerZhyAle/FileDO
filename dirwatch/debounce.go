//go:build windows

package dirwatch

import (
	"slices"
	"strings"
	"time"
)

type pending struct {
	event       Event
	first, last time.Time
	seq         uint64
}

// debouncer merges the changes of one path. It has no clock of its own: every
// call is told the time.
type debouncer struct {
	window time.Duration
	paths  map[string]*pending // by lower-case path
	seq    uint64
}

func newDebouncer(window time.Duration) *debouncer {
	return &debouncer{window: window, paths: map[string]*pending{}}
}

// add takes a change and returns it at once when the window is off.
func (d *debouncer) add(e Event, now time.Time) []Event {
	if d.window <= 0 {
		return []Event{e}
	}
	if e.Kind == Renamed {
		d.rename(e, now)
		return nil
	}
	d.merge(e, now)
	return nil
}

func (d *debouncer) put(key string, e Event, first, now time.Time) {
	d.seq++
	d.paths[key] = &pending{event: e, first: first, last: now, seq: d.seq}
}

func (d *debouncer) merge(e Event, now time.Time) {
	key := strings.ToLower(e.Path)
	p := d.paths[key]
	if p == nil {
		d.put(key, e, now, now)
		return
	}
	p.last = now
	switch old := p.event.Kind; {
	case old == Created && e.Kind == Deleted:
		delete(d.paths, key)
	case old == Created:
	case old == Deleted && e.Kind == Created:
		p.event = Event{Kind: Modified, Path: e.Path, IsDir: e.IsDir}
	case old == Renamed && e.Kind == Deleted:
		// What is gone is the entry under its former name.
		delete(d.paths, key)
		d.merge(Event{Kind: Deleted, Path: p.event.OldPath, IsDir: p.event.IsDir}, now)
	case old == Renamed:
	default:
		p.event = e
	}
}

func (d *debouncer) rename(e Event, now time.Time) {
	from, to := strings.ToLower(e.OldPath), strings.ToLower(e.Path)
	first := now
	if p := d.paths[from]; p != nil {
		delete(d.paths, from)
		first = p.first
		switch p.event.Kind {
		case Created:
			// Never reported under the former name: it is new under this one.
			d.merge(Event{Kind: Created, Path: e.Path, IsDir: e.IsDir}, now)
			return
		case Renamed:
			e.OldPath = p.event.OldPath
			if e.OldPath == e.Path {
				d.put(to, Event{Kind: Modified, Path: e.Path, IsDir: e.IsDir}, first, now)
				return
			}
		}
	}
	// A rename still waiting on this name is overwritten: its source is gone.
	if q := d.paths[to]; q != nil && q.event.Kind == Renamed {
		delete(d.paths, to)
		d.merge(Event{Kind: Deleted, Path: q.event.OldPath, IsDir: q.event.IsDir}, now)
	}
	d.put(to, e, first, now)
}

func (d *debouncer) dueAt(p *pending) time.Time {
	quiet, limit := p.last.Add(d.window), p.first.Add(maxWindows*d.window)
	if limit.Before(quiet) {
		return limit
	}
	return quiet
}

// next is the earliest time at which something is due.
func (d *debouncer) next() (at time.Time, ok bool) {
	for _, p := range d.paths {
		if t := d.dueAt(p); !ok || t.Before(at) {
			at, ok = t, true
		}
	}
	return at, ok
}

// due returns what has been quiet for a window, or has waited long enough, in
// the order of arrival.
func (d *debouncer) due(now time.Time) []Event {
	return d.take(func(p *pending) bool { return !d.dueAt(p).After(now) })
}

// flush returns everything that waits.
func (d *debouncer) flush() []Event {
	return d.take(func(*pending) bool { return true })
}

func (d *debouncer) take(ready func(*pending) bool) []Event {
	var found []*pending
	for key, p := range d.paths {
		if ready(p) {
			found = append(found, p)
			delete(d.paths, key)
		}
	}
	slices.SortFunc(found, func(a, b *pending) int { return int(a.seq) - int(b.seq) })
	var out []Event
	for _, p := range found {
		out = append(out, p.event)
	}
	return out
}
