//go:build windows

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"filedo/diskfollow"
	"filedo/histstore"
	"filedo/servwire"
)

type fakeProc struct {
	mu       sync.Mutex
	watching atomic.Bool
	run      func(ctx context.Context, onLine func(histstore.Line), onLost func(from, to time.Time)) error
	onLine   func(histstore.Line)
	onLost   func(from, to time.Time)
	live     []histstore.Line
}

func (p *fakeProc) Run(ctx context.Context) error { return p.run(ctx, p.onLine, p.onLost) }
func (p *fakeProc) Watching() bool                { return p.watching.Load() }
func (p *fakeProc) Live() []histstore.Line {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.live
}

type fakeLoad struct {
	sample func(now int64) (histstore.Line, error)
}

func (l *fakeLoad) Sample(now int64) (histstore.Line, error) { return l.sample(now) }

type fakeControl struct {
	wasRunning bool
	stopped    int
	started    int
}

func (c *fakeControl) stopIfRunning() (bool, error) {
	c.stopped++
	return c.wasRunning, nil
}

func (c *fakeControl) start() error {
	c.started++
	return nil
}

func TestConfigHistoryDefault(t *testing.T) {
	dir := t.TempDir()
	// Old config without noHistory means history is enabled.
	if err := os.WriteFile(filepath.Join(dir, configName), []byte(`{"account":"S-1-5-21-1-2-3-1001"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := readConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if c.NoHistory {
		t.Fatal("old config without noHistory disabled history")
	}
	if err := writeConfig(dir, config{Account: c.Account, NoHistory: true}); err != nil {
		t.Fatal(err)
	}
	c2, err := readConfig(dir)
	if err != nil || !c2.NoHistory {
		t.Fatalf("noHistory not saved: %+v %v", c2, err)
	}
}

func TestRecorderRetryGapFlushAndCoverage(t *testing.T) {
	dataDir := t.TempDir()
	base := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	var clockMu sync.Mutex
	now := base
	getNow := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		clockMu.Lock()
		now = now.Add(d)
		clockMu.Unlock()
	}

	var logMu sync.Mutex
	var logs []string
	logf := func(format string, args ...any) {
		logMu.Lock()
		logs = append(logs, fmt.Sprintf(format, args...))
		logMu.Unlock()
	}

	var procAttempts atomic.Int32
	var procReady atomic.Bool
	var loadAttempts atomic.Int32
	var loadHealthy atomic.Bool

	rec, err := openRecorder(dataDir, logf, func() []folderState {
		return []folderState{{root: `C:\`, state: diskfollow.Ready}}
	}, recorderOptions{
		now:        getNow,
		flushEvery: 15 * time.Millisecond,
		retryEvery: 25 * time.Millisecond,
		newProc: func(onLine func(histstore.Line), onLost func(from, to time.Time)) procCollector {
			p := &fakeProc{onLine: onLine, onLost: onLost}
			p.run = func(ctx context.Context, onLine func(histstore.Line), _ func(time.Time, time.Time)) error {
				if procAttempts.Add(1) == 1 {
					return errors.New("access denied")
				}
				p.watching.Store(true)
				procReady.Store(true)
				onLine(histstore.Line{K: histstore.KindStart, T: getNow().UnixMilli(),
					Process: histstore.Process{PID: 42, Start: getNow().UnixMilli(), Name: "secret-prog.exe", Cmd: "secret-cmd --flag"}})
				<-ctx.Done()
				// Write one last line on stop to verify final flush.
				onLine(histstore.Line{K: histstore.KindEnd, T: getNow().UnixMilli(),
					Process: histstore.Process{PID: 42, Start: getNow().UnixMilli(), Code: 0}})
				return nil
			}
			return p
		},
		newLoad: func() loadCollector {
			return &fakeLoad{sample: func(ts int64) (histstore.Line, error) {
				if loadAttempts.Add(1) == 1 {
					return histstore.Line{}, errors.New("temporary failure")
				}
				loadHealthy.Store(true)
				return histstore.Line{K: histstore.KindLoad, T: ts, Sample: histstore.Sample{CPU: 12.5}}, nil
			}}
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		rec.run(ctx)
	}()

	// Wait until both collectors have retried and succeeded.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		advance(5 * time.Millisecond)
		if procReady.Load() && loadHealthy.Load() {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !procReady.Load() || !loadHealthy.Load() {
		cancel()
		<-done
		t.Fatalf("collectors did not recover: procAttempts=%d loadAttempts=%d", procAttempts.Load(), loadAttempts.Load())
	}
	// Let one more tick write coverage and folder lines.
	advance(5 * time.Second)
	time.Sleep(40 * time.Millisecond)
	// Verify folder exclusion: data folder is dropped, sibling and other folders are kept.
	dataVol := filepath.VolumeName(dataDir) + `\`
	dataRel, err := filepath.Rel(dataVol, dataDir)
	if err != nil {
		t.Fatal(err)
	}
	dataChangeFn := rec.folderChangesFunc(dataVol)
	dataChangeFn(diskfollow.FolderChange{Path: filepath.ToSlash(dataRel), Time: getNow(), Created: 1})
	dataChangeFn(diskfollow.FolderChange{Path: filepath.ToSlash(filepath.Join(dataRel, historyFolder)), Time: getNow(), Created: 2})
	dataChangeFn(diskfollow.FolderChange{Path: "Work/Alpha", Time: getNow(), Created: 3})

	cancel()
	<-done

	// Verify stored lines and gaps.
	store, err := histstore.Open(filepath.Join(dataDir, historyFolder), getNow, histstore.Options{})
	if err != nil {
		t.Fatal(err)
	}
	var procKinds []string
	procRes, err := store.Read(context.Background(), histstore.Proc, base, getNow().Add(time.Second), func(l histstore.Line) {
		procKinds = append(procKinds, l.K)
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(procKinds) < 2 || procKinds[0] != histstore.KindStart || procKinds[len(procKinds)-1] != histstore.KindEnd {
		t.Fatalf("expected start and final end flushed on stop, got %v", procKinds)
	}
	if len(procRes.Gaps) == 0 {
		t.Fatalf("expected gap for failed proc collector, got none: %+v", procRes)
	}

	var loadCount int
	loadRes, err := store.Read(context.Background(), histstore.Load, base, getNow().Add(time.Second), func(l histstore.Line) {
		if l.K == histstore.KindLoad {
			loadCount++
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if loadCount == 0 {
		t.Fatal("expected load sample after retry")
	}
	if len(loadRes.Gaps) == 0 {
		t.Fatalf("expected gap for failed load collector, got none: %+v", loadRes)
	}

	var folders []string
	if _, err := store.Read(context.Background(), histstore.Folder, base, getNow().Add(time.Second), func(l histstore.Line) {
		if l.K == histstore.KindFolder {
			folders = append(folders, l.Path)
		}
	}); err != nil {
		t.Fatal(err)
	}
	wantFolder := filepath.Join(dataVol, "Work", "Alpha")
	if len(folders) != 1 || folders[0] != wantFolder {
		t.Fatalf("unexpected folder lines (data folder must be excluded): got %v, want [%s]", folders, wantFolder)
	}

	// Verify status includes keptFrom, sizeBytes and all three collectors.
	st := rec.status()
	if !st.Enabled || st.KeptFrom.IsZero() || st.SizeBytes <= 0 || len(st.Collectors) != 3 {
		t.Fatalf("unexpected history status: %+v", st)
	}

	// Verify the log holds no program name, command line, folder or file name.
	logMu.Lock()
	joined := strings.Join(logs, "\n")
	logMu.Unlock()
	for _, forbidden := range []string{"secret-prog.exe", "secret-cmd", "Work", "Alpha", dataDir} {
		if strings.Contains(joined, forbidden) {
			t.Errorf("log leaked %q: %s", forbidden, joined)
		}
	}
}

func TestIsInsideDir(t *testing.T) {
	skip := normalizeDir(`C:\ProgramData\FileDO Service`)
	for path, want := range map[string]bool{
		`C:\ProgramData\FileDO Service`:                 true,
		`c:\programdata\filedo service\`:                true,
		`C:\ProgramData\FileDO Service\history`:         true,
		`C:\ProgramData\FileDO Service\history\a.jsonl`: true,
		`C:\ProgramData\FileDO Service2`:                false,
		`C:\ProgramData\FileDO Service2\x`:              false,
		`C:\Users\bob`:                                  false,
	} {
		if got := isInsideDir(path, skip); got != want {
			t.Errorf("isInsideDir(%q) = %v, want %v", path, got, want)
		}
	}
}

func TestEraseHistoryLinkRefused(t *testing.T) {
	dataDir := t.TempDir()
	target := t.TempDir()
	sentinel := filepath.Join(target, "keep.txt")
	if err := os.WriteFile(sentinel, []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	histDir := filepath.Join(dataDir, historyFolder)
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", histDir, target).CombinedOutput(); err != nil {
		t.Fatalf("mklink: %v %s", err, out)
	}
	ctl := &fakeControl{wasRunning: true}
	var out bytes.Buffer
	if err := eraseHistoryWith(dataDir, ctl, time.Now, &out); err == nil {
		t.Fatal("junction in place of history folder was accepted")
	}
	if ctl.stopped != 0 || ctl.started != 0 {
		t.Fatalf("service must not be touched when folder is a link: %+v", ctl)
	}
	if _, err := os.Stat(sentinel); err != nil {
		t.Fatalf("link target was modified: %v", err)
	}
}

func TestEraseHistoryRestartAndGap(t *testing.T) {
	dataDir := t.TempDir()
	histDir := filepath.Join(dataDir, historyFolder)
	t0 := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	tErase := t0.Add(30 * time.Minute)

	st, err := histstore.Open(histDir, func() time.Time { return t0 }, histstore.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Add(histstore.Load, histstore.Line{K: histstore.KindLoad, T: t0.UnixMilli(), Sample: histstore.Sample{CPU: 1}}); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	ctl := &fakeControl{wasRunning: true}
	var out bytes.Buffer
	if err := eraseHistoryWith(dataDir, ctl, func() time.Time { return tErase }, &out); err != nil {
		t.Fatalf("eraseHistoryWith: %v", err)
	}
	if ctl.stopped != 1 || ctl.started != 1 {
		t.Fatalf("expected stop and restart when service was running: %+v", ctl)
	}
	if _, err := os.Stat(histDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("history folder still exists: %v", err)
	}

	// Verify stopped service is NOT started.
	ctl2 := &fakeControl{wasRunning: false}
	if err := eraseHistoryWith(dataDir, ctl2, func() time.Time { return tErase }, &out); err != nil {
		t.Fatalf("eraseHistoryWith when stopped: %v", err)
	}
	if ctl2.stopped != 1 || ctl2.started != 0 {
		t.Fatalf("stopped service must not be started: %+v", ctl2)
	}

	// Next recorder run writes the erased time as a gap with reason "erased".
	rec, err := openRecorder(dataDir, nil, func() []folderState {
		return []folderState{{root: `C:\`, state: diskfollow.Ready}}
	}, recorderOptions{
		now:        func() time.Time { return tErase.Add(time.Minute) },
		flushEvery: time.Hour,
		retryEvery: time.Hour,
		newProc: func(onLine func(histstore.Line), onLost func(from, to time.Time)) procCollector {
			p := &fakeProc{onLine: onLine, onLost: onLost}
			p.run = func(ctx context.Context, _ func(histstore.Line), _ func(time.Time, time.Time)) error {
				p.watching.Store(true)
				<-ctx.Done()
				return nil
			}
			return p
		},
		newLoad: func() loadCollector {
			return &fakeLoad{sample: func(ts int64) (histstore.Line, error) {
				return histstore.Line{K: histstore.KindLoad, T: ts}, nil
			}}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		rec.run(ctx)
	}()
	time.Sleep(30 * time.Millisecond)
	cancel()
	<-done

	st2, err := histstore.Open(histDir, func() time.Time { return tErase.Add(time.Minute) }, histstore.Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, stream := range []string{histstore.Proc, histstore.Load, histstore.Folder} {
		res, err := st2.Read(context.Background(), stream, t0, tErase.Add(2*time.Minute), nil)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, g := range res.Gaps {
			if g.Reason == histstore.Erased && g.From == t0.UnixMilli() && g.To == tErase.UnixMilli() {
				found = true
			}
		}
		if !found {
			t.Errorf("stream %s missing erased gap [%d, %d]: %+v", stream, t0.UnixMilli(), tErase.UnixMilli(), res.Gaps)
		}
	}
}

// With history switched off nothing records, and what was kept still ages out.
func TestExpireHistoryWhenOff(t *testing.T) {
	dataDir := t.TempDir()
	histDir := filepath.Join(dataDir, historyFolder)
	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	expireAt := func(now time.Time) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel() // one pass
		expireHistory(ctx, dataDir, func() time.Time { return now }, time.Hour, t.Logf)
	}
	files := func() int {
		entries, err := os.ReadDir(histDir)
		if err != nil {
			t.Fatal(err)
		}
		return len(entries)
	}

	expireAt(t0)
	if _, err := os.Stat(histDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("history folder was made: %v", err)
	}

	st, err := histstore.Open(histDir, func() time.Time { return t0 }, histstore.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Add(histstore.Load, histstore.Line{K: histstore.KindLoad, T: t0.UnixMilli()}); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	expireAt(t0.Add(13 * 24 * time.Hour))
	if n := files(); n != 1 {
		t.Fatalf("after 13 days: %d files, want 1", n)
	}
	expireAt(t0.Add(15 * 24 * time.Hour))
	if n := files(); n != 0 {
		t.Fatalf("after 15 days: %d files, want 0", n)
	}
}

func TestPrintStatusHistory(t *testing.T) {
	kept := time.Date(2026, 12, 23, 8, 15, 0, 0, time.UTC)
	s := &servwire.Status{
		MemoryBytes: 64 << 20,
		History: &servwire.HistoryStatus{
			Enabled:   true,
			KeptFrom:  kept,
			SizeBytes: 2 << 20,
			Collectors: []servwire.CollectorStatus{
				{Name: "proc", State: stateRunning},
				{Name: "load", State: stateFailed},
				{Name: "folder", State: stateRunning},
			},
		},
	}
	var text bytes.Buffer
	if err := printStatus(s, false, &text); err != nil {
		t.Fatal(err)
	}
	got := text.String()
	for _, want := range []string{"History: kept from", "2.0 MB", "proc running", "load failed", "folder running"} {
		if !strings.Contains(got, want) {
			t.Errorf("status text missing %q: %s", want, got)
		}
	}
	var raw bytes.Buffer
	if err := printStatus(s, true, &raw); err != nil {
		t.Fatal(err)
	}
	var decoded servwire.Status
	if err := json.Unmarshal(raw.Bytes(), &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.History == nil || !decoded.History.Enabled || decoded.History.SizeBytes != 2<<20 || len(decoded.History.Collectors) != 3 {
		t.Fatalf("unexpected JSON status: %+v", decoded.History)
	}
}
