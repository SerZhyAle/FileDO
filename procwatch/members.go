package procwatch

import "time"

// members is the watched set. A process is known by its PID together with its
// creation time, so a number Windows handed out again never joins by itself.
type members struct {
	root        uint32
	rootCreated int64
	tree        bool
	created     map[uint32]int64 // PID -> creation time of every member still alive
}

// update drops the members that ended, adds the new descendants when the tree
// is watched and returns the living members. alive is false once the root ended.
func (m *members) update(list []Process) (live []Process, alive bool) {
	byPID := make(map[uint32]Process, len(list))
	for _, p := range list {
		byPID[p.PID] = p
	}
	if root, ok := byPID[m.root]; !ok || root.CreatedUnixNano != m.rootCreated {
		return nil, false
	}
	for pid, created := range m.created {
		if p, ok := byPID[pid]; !ok || p.CreatedUnixNano != created {
			delete(m.created, pid)
		}
	}
	for added := m.tree; added; {
		added = false
		for _, p := range list {
			if _, known := m.created[p.PID]; known || p.PID == 0 || p.ParentPID == p.PID {
				continue
			}
			parent, ok := m.created[p.ParentPID]
			// A child older than its parent belonged to an earlier holder of that number.
			if !ok || (parent > 0 && p.CreatedUnixNano > 0 && p.CreatedUnixNano < parent) {
				continue
			}
			m.created[p.PID] = p.CreatedUnixNano
			added = true
		}
	}
	for _, p := range list {
		if _, ok := m.created[p.PID]; ok {
			live = append(live, p)
		}
	}
	return live, true
}

// measure sums the members. A figure one member does not tell is absent for the
// whole sample: a partial sum would read as a smaller program.
func measure(src Source, at time.Time, live []Process) Sample {
	var ws, private, handles, threads, gdi, user total
	for _, p := range live {
		ws.add(p.WorkingSetBytes)
		private.add(p.PrivateBytes)
		handles.add(p.Handles)
		threads.add(p.Threads)
		g, u := src.GUIObjects(p.PID)
		gdi.add(g)
		user.add(u)
	}
	return Sample{
		Time:            at,
		Members:         len(live),
		WorkingSetBytes: ws.value(),
		PrivateBytes:    private.value(),
		Handles:         handles.value(),
		Threads:         threads.value(),
		GDIObjects:      gdi.value(),
		UserObjects:     user.value(),
	}
}

type total struct {
	sum     uint64
	missing bool
}

func (t *total) add(v *uint64) {
	if v == nil {
		t.missing = true
		return
	}
	t.sum += *v
}

func (t total) value() *uint64 {
	if t.missing {
		return nil
	}
	return &t.sum
}
