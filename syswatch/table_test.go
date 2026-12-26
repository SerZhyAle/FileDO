package syswatch

import (
	"strings"
	"testing"

	"filedo/histstore"
)

func begin(pid, ppid uint32, at int64, name string) procEvent {
	return procEvent{op: opStart, at: at, pid: pid, ppid: ppid, image: name}
}

func stop(pid uint32, at int64, code uint32) procEvent {
	return procEvent{op: opEnd, at: at, pid: pid, code: code}
}

func last(lines []histstore.Line) histstore.Line { return lines[len(lines)-1] }

func TestStartLineIsMasked(t *testing.T) {
	e := begin(10, 0, 1000, "a.exe")
	e.cmdLine, e.cut = "a.exe --password Zq7xMadeUp99", true
	l := last(newTable().start(e))
	if l.K != histstore.KindStart || l.Cmd != "a.exe --password ***" || !l.Cut {
		t.Errorf("%+v", l)
	}
}

// The search for a value in the history is a process too (FILEDO-1095).
func TestSearchedValueIsMasked(t *testing.T) {
	e := begin(10, 0, 1000, "filedo.exe")
	e.cmdLine = `"C:\Program Files\FileDO\filedo.exe" query past processes --text Zq7xMadeUp99 --json`
	if l := last(newTable().start(e)); l.Cmd != `"C:\Program Files\FileDO\filedo.exe" query past processes --text *** --json` {
		t.Errorf("%+v", l)
	}
}

func TestReusedPidIsANewProcess(t *testing.T) {
	tab := newTable()
	tab.start(begin(10, 0, 1000, "old.exe"))
	lines := tab.start(begin(10, 0, 9000, "new.exe"))
	if len(lines) != 2 || lines[0].K != histstore.KindEnd || lines[0].State != histstore.EndedInGap || lines[0].Start != 1000 {
		t.Fatalf("%+v", lines)
	}
	if l := last(tab.end(stop(10, 9500, 3))); l.Start != 9000 || l.Code != 3 {
		t.Errorf("%+v", l)
	}
	if tab.end(stop(10, 9600, 0)) != nil {
		t.Error("an end of an unknown process gave a line")
	}
}

func TestParent(t *testing.T) {
	tab := newTable()
	tab.start(begin(5, 0, 1000, "shell.exe"))
	if l := last(tab.start(begin(6, 5, 2000, "child.exe"))); l.PName != "shell.exe" || l.PStart != 1000 {
		t.Errorf("running parent: %+v", l)
	}
	tab.end(stop(5, 3000, 0))
	// the child's event came after the parent's end
	if l := last(tab.start(begin(7, 5, 2500, "late.exe"))); l.PName != "shell.exe" {
		t.Errorf("ended parent: %+v", l)
	}
	tab.start(begin(5, 0, 8000, "other.exe"))
	found := []listed{{pid: 8, ppid: 5, start: 4000, name: "orphan.exe"}}
	if l := last(tab.live(nil, found, 9000)); l.PName != "" || l.PStart != 0 || l.PPID != 5 {
		t.Errorf("a parent that started later: %+v", l)
	}
}

func TestLiveAndGap(t *testing.T) {
	tab := newTable()
	rundown := []procEvent{{op: opRunning, at: 5000, pid: 20, ppid: 1, image: "a.exe", cmdLine: "a.exe -x"}}
	found := []listed{{pid: 20, ppid: 1, start: 100, name: "a.exe"}, {pid: 21, ppid: 20, start: 200, name: "b.exe"}}
	lines := tab.live(rundown, found, 6000)
	if len(lines) != 2 || lines[0].K != histstore.KindLive || lines[0].Start != 100 || lines[0].Cmd != "a.exe -x" ||
		lines[1].PName != "a.exe" || strings.Contains(lines[1].Cmd, "a.exe") {
		t.Fatalf("%+v", lines)
	}
	if tab.live(rundown, found, 6500) != nil || len(tab.all(7000)) != 2 {
		t.Error("known processes came twice")
	}
	ends := tab.endInGap(tab.gone(found[:1]), 8000)
	if len(ends) != 1 || ends[0].PID != 21 || ends[0].State != histstore.EndedInGap || ends[0].Code != 0 {
		t.Fatalf("%+v", ends)
	}
	// an end that arrived in time wins, and the older list does not bring it back
	gone := tab.gone(nil)
	tab.end(stop(20, 8500, 1))
	if tab.endInGap(gone, 9000) != nil || tab.live(rundown, found[:1], 9000) != nil {
		t.Error("an ended process gave a line again")
	}
}
