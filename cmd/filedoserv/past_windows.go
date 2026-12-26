//go:build windows

package main

import (
	"cmp"
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"filedo/diskfollow"
	"filedo/diskindex"
	"filedo/diskvolume"
	"filedo/histstore"
	"filedo/procinfo"
	"filedo/servwire"

	"golang.org/x/sys/windows"
)

const (
	loadMinStepSec = int64(10)
	loadMaxSteps   = int64(60)
	loadStepTop    = 10
	minuteMillis   = int64(time.Minute / time.Millisecond)
)

// folderAccess checks which folder paths the caller may list. Returning an
// error aborts the query (for example, when an indexed volume is not ready).
type folderAccess func(ctx context.Context, paths []string) ([]bool, error)

func (v *volumeSet) handlePast(ctx context.Context, req *servwire.Request, caller windows.Token) *servwire.Answer {
	if v.rec == nil || v.rec.store == nil {
		return servwire.Refuse(servwire.RefusalNoHistory)
	}
	switch req.Op {
	case servwire.OpPastProcesses:
		res, err := queryPastProcesses(ctx, v.rec.store, *req.From, *req.To, req.Program, req.Text, req.Limit)
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			v.logf("history: query: %v", err)
			return servwire.Refuse(servwire.RefusalNoHistory)
		}
		return &servwire.Answer{OK: true, AsOf: res.AsOf, PastProcesses: res}
	case servwire.OpPastLoad:
		res, err := queryPastLoad(ctx, v.rec.store, *req.From, *req.To, req.Program, req.Limit)
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			v.logf("history: query: %v", err)
			return servwire.Refuse(servwire.RefusalNoHistory)
		}
		return &servwire.Answer{OK: true, AsOf: res.AsOf, PastLoad: res}
	case servwire.OpPastFolders:
		res, err := queryPastFolders(ctx, v.rec.store, *req.From, *req.To, req.Path, req.Limit, v.checkFolders(caller))
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			v.logf("history: query: %v", err)
			if errors.Is(err, diskfollow.ErrNotReady) || errors.Is(err, diskfollow.ErrBehind) {
				return servwire.Refuse(servwire.RefusalNotReady)
			}
			return servwire.Refuse(servwire.RefusalNoHistory)
		}
		return &servwire.Answer{OK: true, AsOf: res.AsOf, PastFolders: res}
	}
	return servwire.Refuse(servwire.RefusalBadRequest)
}

// checkFolders checks each path's nearest existing folder in the volume index
// against caller's token. Paths on unindexed volumes are refused (hidden).
func (v *volumeSet) checkFolders(caller windows.Token) folderAccess {
	return func(ctx context.Context, paths []string) ([]bool, error) {
		allowed := make([]bool, len(paths))
		type item struct {
			idx  int
			rest string
		}
		byVol := map[*followed][]item{}
		for i, p := range paths {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			f, rest, ok := v.route(p)
			if !ok {
				continue // unindexed volume: fail closed
			}
			byVol[f] = append(byVol[f], item{idx: i, rest: rest})
		}
		for f, items := range byVol {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			err := f.follower.AnswerIn(diskfollow.Scope{NoFiles: true}, func(snap diskfollow.Snapshot) error {
				cache := map[uint32]bool{}
				may := func(desc uint32) bool {
					if ok, seen := cache[desc]; seen {
						return ok
					}
					sd, ok := snap.Table.Get(desc)
					if !ok {
						cache[desc] = false
						return false
					}
					read, err := diskvolume.MayRead(caller, sd)
					ok = err == nil && read
					cache[desc] = ok
					return ok
				}
				for _, it := range items {
					if err := ctx.Err(); err != nil {
						return err
					}
					allowed[it.idx] = allowedByNearest(snap.Index, it.rest, may)
				}
				return nil
			})
			if err != nil {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				return nil, errors.Join(diskfollow.ErrNotReady, err)
			}
		}
		return allowed, nil
	}
}

func allowedByNearest(ix *diskindex.Index, rest string, may diskindex.Access) bool {
	parts := strings.FieldsFunc(rest, func(r rune) bool { return r == '\\' || r == '/' })
	for i := len(parts); i >= 0; i-- {
		id, err := ix.Resolve(strings.Join(parts[:i], `\`))
		if err != nil {
			continue
		}
		desc, _, _, _, err := ix.Content(id)
		return err == nil && may(desc)
	}
	return false
}

func pastHead(res histstore.Result, matched int) servwire.PastHead {
	gaps := make([]servwire.PastGap, len(res.Gaps))
	for i, g := range res.Gaps {
		gaps[i] = servwire.PastGap{
			From:   time.UnixMilli(g.From).UTC(),
			To:     time.UnixMilli(g.To).UTC(),
			Reason: g.Reason,
			Vol:    g.Vol,
		}
	}
	h := servwire.PastHead{
		From:    time.UnixMilli(res.From).UTC(),
		To:      time.UnixMilli(res.To).UTC(),
		Gaps:    gaps,
		Damaged: res.Damaged,
		Matched: matched,
	}
	if res.AsOf > 0 {
		h.AsOf = time.UnixMilli(res.AsOf).UTC()
	}
	if res.KeptFrom > 0 {
		h.KeptFrom = time.UnixMilli(res.KeptFrom).UTC()
	}
	return h
}

type procKey struct {
	pid   uint32
	start int64
}

type procEntry struct {
	pid      uint32
	start    int64
	end      int64
	touchEnd int64
	ppid     uint32
	pname    string
	pstart   int64
	name     string
	cmd      string
	cut      bool
	code     uint32
	hasCode  bool
	state    string
}

func queryPastProcesses(ctx context.Context, store *histstore.Store, from, to time.Time, program, text string, limit int) (*servwire.PastProcesses, error) {
	if limit < 1 {
		limit = 1
	}
	lowerText := strings.ToLower(text)
	procs := map[procKey]*procEntry{}
	res, err := store.Read(ctx, histstore.Proc, from, to, func(l histstore.Line) {
		switch l.K {
		case histstore.KindStart, histstore.KindLive:
			start := l.Start
			if start == 0 {
				start = l.T
			}
			k := procKey{pid: l.PID, start: start}
			e, ok := procs[k]
			if !ok {
				e = &procEntry{pid: l.PID, start: start, touchEnd: l.T, state: servwire.ProcessRunning}
				procs[k] = e
			}
			if e.name == "" && l.Name != "" {
				e.name = l.Name
			}
			if e.cmd == "" && l.Cmd != "" {
				e.cmd, e.cut = l.Cmd, l.Cut
			}
			if e.pname == "" && l.PName != "" {
				e.ppid, e.pname, e.pstart = l.PPID, l.PName, l.PStart
			} else if e.ppid == 0 && l.PPID != 0 {
				e.ppid = l.PPID
			}
			if l.T > e.touchEnd {
				e.touchEnd = l.T
			}
		case histstore.KindEnd:
			k := procKey{pid: l.PID, start: l.Start}
			e, ok := procs[k]
			if !ok {
				e = &procEntry{pid: l.PID, start: l.Start}
				procs[k] = e
			}
			if l.State == histstore.EndedInGap {
				e.state = servwire.ProcessEndedInGap
				e.end = 0
				e.hasCode = false
				if l.T > e.touchEnd {
					e.touchEnd = l.T
				}
			} else {
				e.state = servwire.ProcessEnded
				e.end = l.T
				e.touchEnd = l.T
				e.code = l.Code
				e.hasCode = true
			}
		}
	})
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	matched := make([]*procEntry, 0, len(procs))
	for _, e := range procs {
		if e.start > res.To {
			continue
		}
		if e.state == servwire.ProcessEnded && e.end < res.From {
			continue
		}
		if e.state == servwire.ProcessEndedInGap && e.touchEnd < res.From {
			continue
		}
		if program != "" && !procinfo.MatchName(e.name, program) {
			continue
		}
		if lowerText != "" && !strings.Contains(strings.ToLower(e.cmd), lowerText) {
			continue
		}
		matched = append(matched, e)
	}
	slices.SortFunc(matched, func(a, b *procEntry) int {
		return cmp.Or(cmp.Compare(b.start, a.start), cmp.Compare(b.pid, a.pid))
	})
	show := matched[:min(len(matched), limit)]
	rows := make([]servwire.PastProcess, len(show))
	for i, e := range show {
		row := servwire.PastProcess{
			PID:   e.pid,
			Start: time.UnixMilli(e.start).UTC(),
			PPID:  e.ppid,
			PName: e.pname,
			Name:  e.name,
			Cmd:   e.cmd,
			Cut:   e.cut,
			State: e.state,
		}
		if e.end > 0 {
			row.End = time.UnixMilli(e.end).UTC()
		}
		if e.pstart > 0 {
			row.PStart = time.UnixMilli(e.pstart).UTC()
		}
		if e.hasCode {
			c := e.code
			row.Code = &c
		}
		rows[i] = row
	}
	return &servwire.PastProcesses{
		PastHead: pastHead(res, len(matched)),
		Rows:     rows,
	}, nil
}

type loadBucket struct {
	samples     int
	cpuSum      float64
	cpuHigh     float64
	memAvailMin uint64
	commitHigh  uint64
	procs       map[procKey]*loadProcPeak
}

type loadProcPeak struct {
	pid     uint32
	start   int64
	name    string
	private uint64
	working uint64
	cpu     float64
}

type loadPeriodProc struct {
	pid      uint32
	start    int64
	name     string
	firstAt  int64
	firstMem uint64
	peakMem  uint64
	working  uint64
	peakAt   int64
}

func loadStepWindow(from, to time.Time) (spanStartMs, toMs, stepSec int64, numSteps int) {
	spanStart := from
	if minStart := to.Add(-historyMaxAge); spanStart.Before(minStart) {
		spanStart = minStart
	}
	spanStartMs = spanStart.UnixMilli()
	toMs = to.UnixMilli()
	spanMs := max(int64(0), toMs-spanStartMs)
	spanSec := (spanMs + 999) / 1000
	stepSec = max(loadMinStepSec, (spanSec+loadMaxSteps-1)/loadMaxSteps)
	stepMs := stepSec * 1000
	if spanMs == 0 {
		numSteps = 1
	} else {
		numSteps = int(min(loadMaxSteps, (spanMs+stepMs-1)/stepMs))
	}
	return spanStartMs, toMs, stepSec, max(1, numSteps)
}

func queryPastLoad(ctx context.Context, store *histstore.Store, from, to time.Time, program string, limit int) (*servwire.PastLoad, error) {
	if limit < 1 {
		limit = 1
	}
	spanStartMs, toMs, stepSec, numSteps := loadStepWindow(from, to)
	stepMs := stepSec * 1000
	buckets := make([]loadBucket, numSteps)
	allProcs := map[procKey]*loadPeriodProc{}
	var (
		memTotal    uint64
		commitLimit uint64
		latestMeta  int64
	)

	res, err := store.Read(ctx, histstore.Load, from, to, func(l histstore.Line) {
		if l.K != histstore.KindLoad || l.T < spanStartMs || l.T > toMs {
			return
		}
		idx := int((l.T - spanStartMs) / stepMs)
		if idx >= numSteps {
			idx = numSteps - 1
		}
		b := &buckets[idx]
		b.samples++
		b.cpuSum += l.CPU
		if l.CPU > b.cpuHigh {
			b.cpuHigh = l.CPU
		}
		if b.samples == 1 || l.MemAvail < b.memAvailMin {
			b.memAvailMin = l.MemAvail
		}
		if l.Commit > b.commitHigh {
			b.commitHigh = l.Commit
		}
		if l.T >= latestMeta && (l.MemTotal > 0 || l.CommitLimit > 0) {
			latestMeta = l.T
			if l.MemTotal > 0 {
				memTotal = l.MemTotal
			}
			if l.CommitLimit > 0 {
				commitLimit = l.CommitLimit
			}
		}
		for _, p := range l.Procs {
			if program != "" && !procinfo.MatchName(p.Name, program) {
				continue
			}
			if b.procs == nil {
				b.procs = map[procKey]*loadProcPeak{}
			}
			k := procKey{pid: p.PID, start: p.Start}
			if bp, ok := b.procs[k]; ok {
				if p.Private > bp.private {
					bp.private, bp.working = p.Private, p.Working
				}
				if p.CPU > bp.cpu {
					bp.cpu = p.CPU
				}
				if bp.name == "" && p.Name != "" {
					bp.name = p.Name
				}
			} else {
				b.procs[k] = &loadProcPeak{
					pid: p.PID, start: p.Start, name: p.Name,
					private: p.Private, working: p.Working, cpu: p.CPU,
				}
			}
			if ap, ok := allProcs[k]; ok {
				if l.T < ap.firstAt {
					ap.firstAt, ap.firstMem = l.T, p.Private
				}
				if p.Private > ap.peakMem || (p.Private == ap.peakMem && l.T < ap.peakAt) {
					ap.peakMem, ap.working, ap.peakAt = p.Private, p.Working, l.T
				}
				if ap.name == "" && p.Name != "" {
					ap.name = p.Name
				}
			} else {
				allProcs[k] = &loadPeriodProc{
					pid: p.PID, start: p.Start, name: p.Name,
					firstAt: l.T, firstMem: p.Private,
					peakMem: p.Private, working: p.Working, peakAt: l.T,
				}
			}
		}
	})
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	stepCap := min(limit, loadStepTop)
	steps := make([]servwire.LoadStep, 0, numSteps)
	for i := range buckets {
		b := &buckets[i]
		if b.samples == 0 {
			continue
		}
		ents := make([]servwire.LoadEntity, 0, len(b.procs))
		for _, p := range b.procs {
			ents = append(ents, servwire.LoadEntity{
				PID: p.pid, Start: time.UnixMilli(p.start).UTC(), Name: p.name,
				Private: p.private, Working: p.working, CPU: p.cpu,
			})
		}
		byMem := slices.Clone(ents)
		slices.SortFunc(byMem, func(a, b servwire.LoadEntity) int {
			return cmp.Or(cmp.Compare(b.Private, a.Private), cmp.Compare(a.PID, b.PID), a.Start.Compare(b.Start))
		})
		byCPU := slices.Clone(ents)
		slices.SortFunc(byCPU, func(a, b servwire.LoadEntity) int {
			return cmp.Or(cmp.Compare(b.CPU, a.CPU), cmp.Compare(a.PID, b.PID), a.Start.Compare(b.Start))
		})
		stepFrom := spanStartMs + int64(i)*stepMs
		stepTo := stepFrom + stepMs
		if toMs > spanStartMs && stepTo > toMs {
			stepTo = toMs
		}
		steps = append(steps, servwire.LoadStep{
			From:        time.UnixMilli(stepFrom).UTC(),
			To:          time.UnixMilli(stepTo).UTC(),
			Samples:     b.samples,
			CPUMean:     b.cpuSum / float64(b.samples),
			CPUHigh:     b.cpuHigh,
			MemAvailMin: b.memAvailMin,
			CommitHigh:  b.commitHigh,
			TopMemory:   byMem[:min(len(byMem), stepCap)],
			TopCPU:      byCPU[:min(len(byCPU), stepCap)],
		})
	}

	peaks := make([]servwire.LoadPeak, 0, len(allProcs))
	grew := make([]servwire.LoadGrowth, 0, len(allProcs))
	for _, p := range allProcs {
		peaks = append(peaks, servwire.LoadPeak{
			PID: p.pid, Start: time.UnixMilli(p.start).UTC(), Name: p.name,
			Private: p.peakMem, Working: p.working, At: time.UnixMilli(p.peakAt).UTC(),
		})
		if p.peakMem > p.firstMem {
			grew = append(grew, servwire.LoadGrowth{
				PID: p.pid, Start: time.UnixMilli(p.start).UTC(), Name: p.name,
				StartMem: p.firstMem, PeakMem: p.peakMem,
				GrewBytes: p.peakMem - p.firstMem, At: time.UnixMilli(p.peakAt).UTC(),
			})
		}
	}
	slices.SortFunc(peaks, func(a, b servwire.LoadPeak) int {
		return cmp.Or(cmp.Compare(b.Private, a.Private), a.At.Compare(b.At), cmp.Compare(a.PID, b.PID))
	})
	slices.SortFunc(grew, func(a, b servwire.LoadGrowth) int {
		return cmp.Or(cmp.Compare(b.GrewBytes, a.GrewBytes), a.At.Compare(b.At), cmp.Compare(a.PID, b.PID))
	})

	return &servwire.PastLoad{
		PastHead:    pastHead(res, len(allProcs)),
		StepSeconds: int(stepSec),
		MemTotal:    memTotal,
		CommitLimit: commitLimit,
		Steps:       steps,
		Peak:        peaks[:min(len(peaks), limit)],
		Grew:        grew[:min(len(grew), limit)],
	}, nil
}

func queryPastFolders(ctx context.Context, store *histstore.Store, from, to time.Time, pathFilter string, limit int, check folderAccess) (*servwire.PastFolders, error) {
	if limit < 1 {
		limit = 1
	}
	if check == nil {
		return nil, errors.New("folder access check is required")
	}
	fromMs, toMs := from.UnixMilli(), to.UnixMilli()
	fromMin := fromMs
	if fromMin > 0 {
		fromMin -= fromMin % minuteMillis
	}
	var filterKey string
	if pathFilter != "" {
		filterKey = normalizeDir(pathFilter)
	}
	sums := map[string]*servwire.PastFolder{}

	res, err := store.Read(ctx, histstore.Folder, from, to, func(l histstore.Line) {
		if l.K != histstore.KindFolder || l.T < fromMin || l.T > toMs || l.Path == "" {
			return
		}
		if filterKey != "" && !isInsideDir(l.Path, filterKey) {
			return
		}
		ch := servwire.FolderChanges{
			Created:  l.Created,
			Deleted:  l.Deleted,
			Changed:  l.Changed,
			MovedIn:  l.MovedIn,
			MovedOut: l.MovedOut,
			Bytes:    l.Bytes,
		}
		if ch == (servwire.FolderChanges{}) {
			return
		}
		key := normalizeDir(l.Path)
		row, ok := sums[key]
		if !ok {
			row = &servwire.PastFolder{Path: displayFolderPath(l.Path)}
			sums[key] = row
		}
		row.Created += ch.Created
		row.Deleted += ch.Deleted
		row.Changed += ch.Changed
		row.MovedIn += ch.MovedIn
		row.MovedOut += ch.MovedOut
		row.Bytes += ch.Bytes
	})
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	candidates := make([]servwire.PastFolder, 0, len(sums))
	paths := make([]string, 0, len(sums))
	for _, row := range sums {
		candidates = append(candidates, *row)
		paths = append(paths, row.Path)
	}

	var (
		hidden int
		total  servwire.FolderChanges
		kept   []servwire.PastFolder
	)
	if len(paths) > 0 {
		allowed, err := check(ctx, paths)
		if err != nil {
			return nil, err
		}
		if len(allowed) != len(candidates) {
			return nil, errors.New("folder access check returned wrong count")
		}
		kept = make([]servwire.PastFolder, 0, len(candidates))
		for i, row := range candidates {
			if !allowed[i] {
				hidden++
				continue
			}
			total.Created += row.Created
			total.Deleted += row.Deleted
			total.Changed += row.Changed
			total.MovedIn += row.MovedIn
			total.MovedOut += row.MovedOut
			total.Bytes += row.Bytes
			kept = append(kept, row)
		}
	}
	slices.SortFunc(kept, func(a, b servwire.PastFolder) int {
		return cmp.Or(
			cmp.Compare(folderChangeCount(b.FolderChanges), folderChangeCount(a.FolderChanges)),
			cmp.Compare(abs64(b.Bytes), abs64(a.Bytes)),
			strings.Compare(strings.ToLower(a.Path), strings.ToLower(b.Path)),
		)
	})
	rows := make([]servwire.PastFolder, 0, min(len(kept), limit))
	rows = append(rows, kept[:min(len(kept), limit)]...)
	return &servwire.PastFolders{
		PastHead: pastHead(res, len(kept)),
		Hidden:   hidden,
		Total:    total,
		Rows:     rows,
	}, nil
}

func displayFolderPath(path string) string {
	clean := filepath.Clean(path)
	if len(clean) == 3 && clean[1] == ':' && clean[2] == '\\' {
		return clean
	}
	return strings.TrimRight(clean, `\`)
}

func folderChangeCount(c servwire.FolderChanges) int64 {
	return c.Created + c.Deleted + c.Changed + c.MovedIn + c.MovedOut
}

func abs64(n int64) int64 {
	if n < 0 {
		return -n
	}
	return n
}
