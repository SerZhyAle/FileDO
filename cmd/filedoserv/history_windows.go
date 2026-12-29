//go:build windows

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"filedo/diskfollow"
	"filedo/histstore"
	"filedo/servwire"
	"filedo/syswatch"

	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

const (
	historyFolder = "history"
	erasedFile    = "history-erased.json"

	defaultFlushEvery = 10 * time.Second
	defaultRetryEvery = time.Minute
	expireEvery       = time.Hour
	historyMaxAge     = 14 * 24 * time.Hour

	stateRunning  = "running"
	stateWaiting  = "waiting"
	stateDegraded = "degraded"
	stateFailed   = "failed"
)

// procCollector watches process starts and ends.
type procCollector interface {
	Run(ctx context.Context) error
	Watching() bool
	Live() []histstore.Line
}

// loadCollector samples computer load and the heaviest processes.
type loadCollector interface {
	Sample(now int64) (histstore.Line, error)
}

// folderState is the live state of one followed volume.
type folderState struct {
	root  string
	state diskfollow.State
}

// procHolder lets Head read the current collector without locking.
type procHolder struct{ c procCollector }

// erasedMark records a period erased by erase-history so the next recorder
// run writes it as a gap with reason "erased".
type erasedMark struct {
	From int64 `json:"from"`
	To   int64 `json:"to"`
}

// recorderOptions configures a recorder. Zero values take production defaults.
type recorderOptions struct {
	now        func() time.Time
	flushEvery time.Duration
	retryEvery time.Duration
	newProc    func(onLine func(histstore.Line), onLost func(from, to time.Time)) procCollector
	newLoad    func() loadCollector
	storeOpt   histstore.Options
}

// recorder runs the three history collectors, writes lines every 10 s and on
// stop, and records coverage only for what worked.
type recorder struct {
	data    string
	dir     string
	skipDir string
	logf    func(format string, args ...any)
	volumes func() []folderState
	opt     recorderOptions
	store   *histstore.Store

	proc atomic.Pointer[procHolder]

	mu            sync.Mutex
	procState     string
	loadState     string
	folderState   string
	procFailSince time.Time
	loadFailSince time.Time
	loadNextTry   time.Time
	erasedFolder  *erasedMark
	erasedVols    map[string]bool
}

func openRecorder(dataDir string, logf func(format string, args ...any), volumes func() []folderState, opt recorderOptions) (*recorder, error) {
	if opt.now == nil {
		opt.now = time.Now
	}
	if opt.flushEvery <= 0 {
		opt.flushEvery = defaultFlushEvery
	}
	if opt.retryEvery <= 0 {
		opt.retryEvery = defaultRetryEvery
	}
	if opt.newProc == nil {
		opt.newProc = func(onLine func(histstore.Line), onLost func(from, to time.Time)) procCollector {
			return syswatch.New(syswatch.Options{Line: onLine, Lost: onLost})
		}
	}
	if opt.newLoad == nil {
		opt.newLoad = func() loadCollector { return syswatch.NewSampler() }
	}
	if logf == nil {
		logf = func(string, ...any) {}
	}
	if volumes == nil {
		volumes = func() []folderState { return nil }
	}

	dir := filepath.Join(dataDir, historyFolder)
	if _, err := present(dir); err != nil {
		return nil, err
	}
	r := &recorder{
		data:        dataDir,
		dir:         dir,
		skipDir:     normalizeDir(dataDir),
		logf:        logf,
		volumes:     volumes,
		opt:         opt,
		procState:   stateWaiting,
		loadState:   stateWaiting,
		folderState: stateWaiting,
		erasedVols:  map[string]bool{},
	}
	storeOpt := opt.storeOpt
	if storeOpt.Head == nil {
		storeOpt.Head = func(stream string) []histstore.Line {
			if stream != histstore.Proc {
				return nil
			}
			if p := r.proc.Load(); p != nil {
				return p.c.Live()
			}
			return nil
		}
	}
	store, err := histstore.Open(dir, opt.now, storeOpt)
	if err != nil {
		return nil, fmt.Errorf("open store: %w", err)
	}
	r.store = store
	return r, nil
}

// expireHistory keeps the age limit on the history kept from before recording
// was switched off: at once and then every step, until ctx ends.
func expireHistory(ctx context.Context, dataDir string, now func() time.Time, every time.Duration, logf func(format string, args ...any)) {
	dir := filepath.Join(dataDir, historyFolder)
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		there, err := present(dir) // a link in place of the folder is refused
		if err == nil && there {
			err = histstore.Expire(dir, now, histstore.Options{MaxAge: historyMaxAge})
		}
		if err != nil {
			logf("history: expire: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// run starts all collectors, flushes every flushEvery, and writes the last lines
// before returning when ctx ends.
func (r *recorder) run(ctx context.Context) {
	r.applyErased()

	procDone := make(chan struct{})
	go func() {
		defer close(procDone)
		r.runProc(ctx)
	}()

	load := r.opt.newLoad()
	r.sampleLoad(load, r.opt.now())
	r.step(load, r.opt.now(), false)

	tick := time.NewTicker(r.opt.flushEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			<-procDone
			now := r.opt.now()
			r.mu.Lock()
			if !r.procFailSince.IsZero() {
				r.store.Gap(histstore.Proc, "", r.procFailSince, now, histstore.NotRunning)
				r.procFailSince = time.Time{}
			}
			if !r.loadFailSince.IsZero() {
				r.store.Gap(histstore.Load, "", r.loadFailSince, now, histstore.NotRunning)
				r.loadFailSince = time.Time{}
			}
			r.mu.Unlock()
			if err := r.store.Close(); err != nil {
				r.logf("history: flush on stop: %v", err)
			}
			return
		case <-tick.C:
			r.step(load, r.opt.now(), true)
		}
	}
}

func (r *recorder) runProc(ctx context.Context) {
	onLine := func(l histstore.Line) {
		_ = r.store.Add(histstore.Proc, l)
	}
	onLost := func(from, to time.Time) {
		r.store.Gap(histstore.Proc, "", from, to, histstore.EventsLost)
	}
	for ctx.Err() == nil {
		c := r.opt.newProc(onLine, onLost)
		r.proc.Store(&procHolder{c: c})
		err := c.Run(ctx)
		if ctx.Err() != nil {
			return
		}
		now := r.opt.now()
		r.mu.Lock()
		if r.procFailSince.IsZero() {
			r.procFailSince = now
		}
		r.procState = stateFailed
		r.mu.Unlock()
		if err != nil {
			r.logf("history: %s: %v", histstore.Proc, err)
		} else {
			r.logf("history: %s: stopped", histstore.Proc)
		}
		timer := time.NewTimer(r.opt.retryEvery)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func (r *recorder) sampleLoad(load loadCollector, now time.Time) {
	r.mu.Lock()
	due := !now.Before(r.loadNextTry)
	r.mu.Unlock()
	if !due {
		return
	}
	line, err := load.Sample(now.UnixMilli())
	r.mu.Lock()
	defer r.mu.Unlock()
	if err != nil {
		if r.loadFailSince.IsZero() {
			r.loadFailSince = now
		}
		r.loadState = stateFailed
		r.loadNextTry = now.Add(r.opt.retryEvery)
		r.logf("history: %s: %v", histstore.Load, err)
		return
	}
	if !r.loadFailSince.IsZero() {
		r.store.Gap(histstore.Load, "", r.loadFailSince, now, histstore.NotRunning)
		r.loadFailSince = time.Time{}
	}
	r.loadNextTry = time.Time{}
	r.loadState = stateRunning
	_ = r.store.Add(histstore.Load, line)
	r.store.Cover(histstore.Load, "")
}

func (r *recorder) step(load loadCollector, now time.Time, tryLoad bool) {
	if p := r.proc.Load(); p != nil && p.c.Watching() {
		r.mu.Lock()
		if !r.procFailSince.IsZero() {
			r.store.Gap(histstore.Proc, "", r.procFailSince, now, histstore.NotRunning)
			r.procFailSince = time.Time{}
		}
		r.procState = stateRunning
		r.mu.Unlock()
		r.store.Cover(histstore.Proc, "")
	} else {
		r.mu.Lock()
		if r.procState != stateFailed {
			r.procState = stateWaiting
		}
		r.mu.Unlock()
	}

	if tryLoad {
		r.sampleLoad(load, now)
	}

	vols := r.volumes()
	var ready, failed int
	for _, vol := range vols {
		r.mu.Lock()
		if r.erasedFolder != nil && !r.erasedVols[vol.root] {
			r.store.Gap(histstore.Folder, vol.root, time.UnixMilli(r.erasedFolder.From), time.UnixMilli(r.erasedFolder.To), histstore.Erased)
			r.erasedVols[vol.root] = true
		}
		r.mu.Unlock()
		switch vol.state {
		case diskfollow.Ready:
			ready++
			r.store.Cover(histstore.Folder, vol.root)
		case diskfollow.Failed:
			failed++
		}
	}
	var fState string
	switch {
	case ready > 0 && failed > 0:
		fState = stateDegraded
	case ready > 0:
		fState = stateRunning
	case failed > 0:
		fState = stateFailed
	default:
		fState = stateWaiting
	}
	r.mu.Lock()
	r.folderState = fState
	r.mu.Unlock()

	if err := r.store.Flush(); err != nil {
		r.logf("history: flush: %v", err)
	}
}

func (r *recorder) applyErased() {
	mark, ok, err := readErasedMark(r.data)
	if err != nil {
		r.logf("history: erased mark: %v", err)
		return
	}
	if !ok {
		return
	}
	from, to := time.UnixMilli(mark.From), time.UnixMilli(mark.To)
	r.store.Gap(histstore.Proc, "", from, to, histstore.Erased)
	r.store.Gap(histstore.Load, "", from, to, histstore.Erased)
	vols := r.volumes()
	r.mu.Lock()
	r.erasedFolder = &mark
	for _, vol := range vols {
		if !r.erasedVols[vol.root] {
			r.store.Gap(histstore.Folder, vol.root, from, to, histstore.Erased)
			r.erasedVols[vol.root] = true
		}
	}
	r.mu.Unlock()
	if err := r.store.Flush(); err != nil {
		r.logf("history: flush erased gap: %v", err)
		return
	}
	if err := os.Remove(filepath.Join(r.data, erasedFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		r.logf("history: remove erased mark: %v", err)
	}
}

// folderChangesFunc returns a non-blocking callback for diskfollow.Options.Changes.
func (r *recorder) folderChangesFunc(volRoot string) func(diskfollow.FolderChange) {
	return func(c diskfollow.FolderChange) {
		full := fullFolderPath(volRoot, c.Path)
		if isInsideDir(full, r.skipDir) {
			return
		}
		when := c.Time
		if when.IsZero() {
			when = r.opt.now()
		}
		_ = r.store.Add(histstore.Folder, histstore.Line{
			K: histstore.KindFolder,
			T: when.UnixMilli(),
			Changes: histstore.Changes{
				Path:     full,
				Created:  c.Created,
				Deleted:  c.Deleted,
				Changed:  c.Changed,
				MovedIn:  c.MovedIn,
				MovedOut: c.MovedOut,
				Bytes:    c.Bytes,
			},
		})
	}
}

// folderLostFunc returns a non-blocking callback for diskfollow.Options.Lost.
func (r *recorder) folderLostFunc(volRoot string) func(from, to time.Time, reason string) {
	return func(from, to time.Time, reason string) {
		r.store.Gap(histstore.Folder, volRoot, from, to, reason)
	}
}

func (r *recorder) status() *servwire.HistoryStatus {
	keptMs, size := historyDiskStats(r.dir, r.opt.now())
	var kept time.Time
	if keptMs > 0 {
		kept = time.UnixMilli(keptMs)
	}
	r.mu.Lock()
	ps, ls, fs := r.procState, r.loadState, r.folderState
	r.mu.Unlock()
	return &servwire.HistoryStatus{
		Enabled:   true,
		KeptFrom:  kept,
		SizeBytes: size,
		Collectors: []servwire.CollectorStatus{
			{Name: histstore.Proc, State: ps},
			{Name: histstore.Load, State: ls},
			{Name: histstore.Folder, State: fs},
		},
	}
}

func fullFolderPath(volRoot, rel string) string {
	root := strings.TrimRight(volRoot, `\/`) + `\`
	if rel == "" {
		return root
	}
	return filepath.Clean(filepath.Join(root, filepath.FromSlash(rel)))
}

func normalizeDir(path string) string {
	return strings.ToLower(strings.TrimRight(filepath.Clean(path), `\`))
}

func isInsideDir(path, skipDir string) bool {
	if skipDir == "" {
		return false
	}
	cand := normalizeDir(path)
	return cand == skipDir || strings.HasPrefix(cand, skipDir+`\`)
}

// historyDiskStats returns the earliest segment timestamp (Unix ms, clamped to
// historyMaxAge) and total byte size of regular files inside dir.
func historyDiskStats(dir string, now time.Time) (keptFrom int64, sizeBytes int64) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, 0
	}
	for _, e := range entries {
		if !e.Type().IsRegular() {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		sizeBytes += info.Size()
		name := e.Name()
		base, ok := strings.CutSuffix(name, ".jsonl.gz")
		if !ok {
			if base, ok = strings.CutSuffix(name, ".jsonl"); !ok {
				continue
			}
		}
		stream, num, ok := strings.Cut(base, "-")
		if !ok || (stream != histstore.Proc && stream != histstore.Load && stream != histstore.Folder) {
			continue
		}
		start, err := strconv.ParseInt(num, 10, 64)
		if err != nil || start <= 0 {
			continue
		}
		if keptFrom == 0 || start < keptFrom {
			keptFrom = start
		}
	}
	if keptFrom > 0 && !now.IsZero() {
		cutoff := now.Add(-historyMaxAge).UnixMilli()
		if keptFrom < cutoff {
			keptFrom = cutoff
		}
	}
	return keptFrom, sizeBytes
}

func readErasedMark(dataDir string) (erasedMark, bool, error) {
	var m erasedMark
	data, err := os.ReadFile(filepath.Join(dataDir, erasedFile))
	if errors.Is(err, fs.ErrNotExist) {
		return m, false, nil
	}
	if err != nil {
		return m, false, err
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return m, false, fmt.Errorf("%s: %w", erasedFile, err)
	}
	if m.From <= 0 || m.To < m.From {
		return m, false, nil
	}
	return m, true, nil
}

func saveErasedMark(dataDir string, from, to int64) error {
	if from <= 0 || to < from {
		return nil
	}
	if old, ok, err := readErasedMark(dataDir); err == nil && ok {
		from = min(from, old.From)
		to = max(to, old.To)
	}
	data, err := json.Marshal(erasedMark{From: from, To: to})
	if err != nil {
		return err
	}
	return replaceFile(filepath.Join(dataDir, erasedFile), data)
}

// serviceControl abstracts stopping and starting the service around erase-history.
type serviceControl interface {
	stopIfRunning() (wasRunning bool, err error)
	start() error
}

type scmControl struct{ s *mgr.Service }

func (c scmControl) stopIfRunning() (bool, error) {
	if c.s == nil {
		return false, nil
	}
	st, err := c.s.Query()
	if err != nil {
		return false, fmt.Errorf("query the service: %w", err)
	}
	wasRunning := st.State == svc.Running || st.State == svc.StartPending
	if st.State != svc.Stopped {
		if err := stopService(c.s); err != nil {
			return wasRunning, err
		}
	}
	return wasRunning, nil
}

func (c scmControl) start() error {
	if c.s == nil {
		return nil
	}
	if err := c.s.Start(); err != nil {
		return fmt.Errorf("start the service: %w", err)
	}
	return waitState(c.s, svc.Running)
}

func eraseHistory(out io.Writer) error {
	dirs, err := fixedFolders()
	if err != nil {
		return err
	}
	haveData, err := present(dirs.data)
	if err != nil {
		return err
	}
	if !haveData {
		fmt.Fprintln(out, "There is no history to erase.")
		return nil
	}
	histDir := filepath.Join(dirs.data, historyFolder)
	if _, err := present(histDir); err != nil {
		return err
	}
	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("service manager: %w", err)
	}
	defer m.Disconnect()
	s, err := openService(m)
	if err != nil {
		return err
	}
	if s != nil {
		defer s.Close()
	}
	return eraseHistoryWith(dirs.data, scmControl{s: s}, time.Now, out)
}

func eraseHistoryWith(dataDir string, ctl serviceControl, now func() time.Time, out io.Writer) error {
	if now == nil {
		now = time.Now
	}
	haveData, err := present(dataDir)
	if err != nil {
		return err
	}
	if !haveData {
		fmt.Fprintln(out, "There is no history to erase.")
		return nil
	}
	histDir := filepath.Join(dataDir, historyFolder)
	if _, err := present(histDir); err != nil {
		return err
	}
	wasRunning, err := ctl.stopIfRunning()
	if err != nil {
		return err
	}
	restart := func() error {
		if !wasRunning {
			return nil
		}
		if err := ctl.start(); err != nil {
			return err
		}
		fmt.Fprintln(out, "The service is running.")
		return nil
	}
	// Check both folders again after the service stopped.
	if _, err := present(dataDir); err != nil {
		return errors.Join(err, restart())
	}
	if haveHistory, err := present(histDir); err != nil {
		return errors.Join(err, restart())
	} else if haveHistory {
		t := now()
		oldest, _ := historyDiskStats(histDir, t)
		if err := os.RemoveAll(histDir); err != nil {
			return errors.Join(err, restart())
		}
		if oldest > 0 {
			if err := saveErasedMark(dataDir, oldest, t.UnixMilli()); err != nil {
				return errors.Join(err, restart())
			}
		}
		fmt.Fprintln(out, "History erased.")
	} else {
		fmt.Fprintln(out, "There is no history to erase.")
	}
	return restart()
}
