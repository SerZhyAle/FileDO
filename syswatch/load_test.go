package syswatch

import (
	"math"
	"testing"

	"filedo/histstore"
)

const (
	testMB  = 1 << 20
	testNCP = 4
	// testSec is one second of Unix ms.
	testSec = 1000
)

// lp makes a process of a made-up listing.
func lp(pid uint32, start int64, private uint64, cpuTime uint64) loadProc {
	return loadProc{loadKey: loadKey{pid: pid, start: start}, name: "p.exe", private: private, cpuTime: cpuTime}
}

// pids returns the PIDs of the rows, and fails when one PID is named twice.
func pids(t *testing.T, rows []histstore.LoadProc) map[uint32]histstore.LoadProc {
	t.Helper()
	got := map[uint32]histstore.LoadProc{}
	for _, r := range rows {
		if _, dup := got[r.PID]; dup {
			t.Fatalf("pid %d named twice", r.PID)
		}
		got[r.PID] = r
	}
	return got
}

// TestTopTenByMemory: with processor use in the same order as memory, the ten by memory and
// the ten by processor use are the same ten.
func TestTopTenByMemory(t *testing.T) {
	var cur []loadProc
	for i := uint32(1); i <= 15; i++ {
		cur = append(cur, lp(i, 1000, uint64(i)*100*testMB, uint64(i)*1_000_000))
	}
	st := &loadState{}
	smp := build(10*testSec, loadMem{}, loadSys{}, cur, st, testNCP)
	got := pids(t, smp.Procs)
	if len(got) != 10 {
		t.Fatalf("rows: %d, want 10", len(got))
	}
	for i := uint32(6); i <= 15; i++ {
		if _, ok := got[i]; !ok {
			t.Errorf("pid %d (top by memory) not named", i)
		}
	}
	if smp.Procs[0].PID != 15 {
		t.Errorf("first row pid %d, want 15 (largest first)", smp.Procs[0].PID)
	}
}

// TestTopTenByProcessor: the processor order is the reverse of the memory order, so the two
// lists share five processes and name fifteen in all, each once.
func TestTopTenByProcessor(t *testing.T) {
	var cur []loadProc
	for i := uint32(1); i <= 15; i++ {
		cur = append(cur, lp(i, 1000, uint64(i)*100*testMB, uint64(16-i)*1_000_000))
	}
	st := &loadState{}
	smp := build(10*testSec, loadMem{}, loadSys{}, cur, st, testNCP)
	got := pids(t, smp.Procs)
	if len(got) != 15 {
		t.Fatalf("rows: %d, want 15 (ten by memory, ten by processor, five shared)", len(got))
	}
	// Second sample: the processor use is measured against the first one.
	cur2 := make([]loadProc, 0, len(cur))
	for _, p := range cur {
		p.cpuTime += uint64(16-p.pid) * 1_000_000
		cur2 = append(cur2, p)
	}
	smp = build(20*testSec, loadMem{}, loadSys{}, cur2, st, testNCP)
	got = pids(t, smp.Procs)
	for i := uint32(1); i <= 10; i++ {
		if _, ok := got[i]; !ok {
			t.Errorf("pid %d (top by processor) not named", i)
		}
	}
}

// TestGrewBy64MB: a process outside both top lists is named once it gained 64 MB; one that
// gained 60 MB is not.
func TestGrewBy64MB(t *testing.T) {
	var big []loadProc
	for i := uint32(1); i <= 12; i++ {
		big = append(big, lp(i, 1000, uint64(500+i)*testMB, 1_000_000*uint64(i)))
	}
	st := &loadState{}
	first := append(append([]loadProc{}, big...), lp(98, 1000, 100*testMB, 0), lp(99, 1000, 100*testMB, 0))
	build(10*testSec, loadMem{}, loadSys{}, first, st, testNCP)

	second := make([]loadProc, 0, len(big)+2)
	for _, p := range big {
		p.cpuTime += 1_000_000 * uint64(p.pid)
		second = append(second, p)
	}
	second = append(second, lp(98, 1000, 160*testMB, 0), lp(99, 1000, 170*testMB, 0))
	smp := build(20*testSec, loadMem{}, loadSys{}, second, st, testNCP)
	got := pids(t, smp.Procs)
	if _, ok := got[99]; !ok {
		t.Errorf("pid 99 grew by 70 MB and is not named")
	}
	if _, ok := got[98]; ok {
		t.Errorf("pid 98 grew by 60 MB and is named")
	}
}

// TestNewProcessCountsFromItsStart: a process that starts between two samples has its
// processor time measured from its start, not from the earlier sample.
func TestNewProcessCountsFromItsStart(t *testing.T) {
	st := &loadState{}
	build(10*testSec, loadMem{}, loadSys{}, nil, st, testNCP)
	// Started at 15 s, 2 s of processor time by 20 s: 2 s over 5 s of its own life on 4 processors.
	cur := []loadProc{lp(7, 15*testSec, 10*testMB, 20_000_000)}
	smp := build(20*testSec, loadMem{}, loadSys{}, cur, st, testNCP)
	got := pids(t, smp.Procs)
	if math.Abs(got[7].CPU-10) > 1e-9 {
		t.Errorf("cpu of the new process %.4f, want 10 (time since its start)", got[7].CPU)
	}
	if got[7].Private != 10*testMB {
		t.Errorf("new process private %d, want its full size", got[7].Private)
	}
}

// TestReusedPidIsNotTheOldProcess: pid 42 of the second sample is another process. Its memory
// is measured from zero, not against the old process (which would wrap below zero and name nothing).
func TestReusedPidIsNotTheOldProcess(t *testing.T) {
	st := &loadState{}
	var first []loadProc
	for i := uint32(1); i <= 12; i++ {
		first = append(first, lp(i, 1000, uint64(500+i)*testMB, 1_000_000*uint64(i)))
	}
	first = append(first, lp(42, 1000, 900*testMB, 0))
	build(10*testSec, loadMem{}, loadSys{}, first, st, testNCP)

	var second []loadProc
	for i := uint32(1); i <= 12; i++ {
		second = append(second, lp(i, 1000, uint64(500+i)*testMB, 2_000_000*uint64(i)))
	}
	second = append(second, lp(42, 5*testSec, 100*testMB, 0))
	smp := build(20*testSec, loadMem{}, loadSys{}, second, st, testNCP)
	got := pids(t, smp.Procs)
	r, ok := got[42]
	if !ok {
		t.Fatalf("the reused pid 42 (100 MB, 64 MB or more) is not named")
	}
	if r.Start != 5*testSec {
		t.Errorf("pid 42 start %d, want the new process", r.Start)
	}
}

// TestSystemCPUFromTimes: the processor use of the computer is the busy part of the time between samples.
func TestSystemCPUFromTimes(t *testing.T) {
	st := &loadState{}
	// The first sample is all idle. Between the samples 100 units pass, 50 of them busy: 50 %.
	build(10*testSec, loadMem{}, loadSys{idle: 100, kernel: 100, user: 0}, nil, st, testNCP)
	smp := build(20*testSec, loadMem{}, loadSys{idle: 150, kernel: 200, user: 0}, nil, st, testNCP)
	if math.Abs(smp.CPU-50) > 1e-9 {
		t.Errorf("system cpu %.4f, want 50", smp.CPU)
	}
}

// TestPercentIsHeldBetween0And100: a counter that ran backwards or ran ahead of the wall time
// gives 0 or 100, never a value outside.
func TestPercentIsHeldBetween0And100(t *testing.T) {
	if got := percentOf(10, 0, 4); got != 0 {
		t.Errorf("zero wall: %v", got)
	}
	if got := percentOf(1_000_000_000, 100, 1); got != 100 {
		t.Errorf("above wall: %v, want 100", got)
	}
	if got := sub(5, 9); got != 0 {
		t.Errorf("backwards counter: %v, want 0", got)
	}
}
