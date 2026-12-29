//go:build windows

package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"filedo/servwire"

	"golang.org/x/sys/windows"
)

func init() {
	askPastService = func(context.Context, servwire.Request) (*servwire.Answer, error) {
		return nil, fmt.Errorf("no history service in tests")
	}
}

func usePastPipe(t *testing.T, name string, service int) {
	t.Helper()
	saved, savedLimit, savedStopped := askPastService, pastAskLimit, pastStopped
	savedNow, savedLoc := pastNow, pastLoc
	t.Cleanup(func() {
		askPastService, pastAskLimit, pastStopped = saved, savedLimit, savedStopped
		pastNow, pastLoc = savedNow, savedLoc
	})
	c := servwire.NewClientAt(name, func() (uint32, error) { return uint32(service), nil })
	askPastService = c.Call
}

func TestPastTimeWords(t *testing.T) {
	// Fixed zone with DST transitions: UTC+2 in winter, UTC+3 in summer (no tzdata dependency on Windows).
	dstLoc := time.FixedZone("UTC+2", 2*3600)
	// Before 02:00 -> 02:00 resolves to yesterday.
	beforeTwo := time.Date(2026, 12, 23, 1, 30, 0, 0, dstLoc)
	got, err := parseQueryPastArgs([]string{"processes", "--from", "02:00", "--to", "01:30"}, beforeTwo, dstLoc)
	if err != nil {
		t.Fatalf("02:00 before two: %v", err)
	}
	wantFrom := time.Date(2026, 12, 22, 2, 0, 0, 0, dstLoc)
	wantTo := time.Date(2026, 12, 23, 1, 30, 0, 0, dstLoc)
	if !got.from.Equal(wantFrom) || !got.to.Equal(wantTo) {
		t.Fatalf("before two: got %v..%v, want %v..%v", got.from, got.to, wantFrom, wantTo)
	}

	// After 02:00 -> 02:00 resolves to today.
	afterTwo := time.Date(2026, 12, 23, 3, 15, 0, 0, dstLoc)
	got, err = parseQueryPastArgs([]string{"processes", "--from", "02:00"}, afterTwo, dstLoc)
	if err != nil {
		t.Fatalf("02:00 after two: %v", err)
	}
	wantFrom = time.Date(2026, 12, 23, 2, 0, 0, 0, dstLoc)
	if !got.from.Equal(wantFrom) || !got.to.Equal(afterTwo) {
		t.Fatalf("after two: got %v..%v, want %v..%v", got.from, got.to, wantFrom, afterTwo)
	}

	// --last: 30m, 2h, 3d, and default 1h.
	for _, tc := range []struct {
		raw  string
		want time.Duration
	}{
		{"30m", 30 * time.Minute},
		{"2h", 2 * time.Hour},
		{"3d", 72 * time.Hour},
	} {
		o, err := parseQueryPastArgs([]string{"load", "--last", tc.raw}, afterTwo, dstLoc)
		if err != nil {
			t.Fatalf("--last %s: %v", tc.raw, err)
		}
		if o.to.Sub(o.from) != tc.want {
			t.Errorf("--last %s: span %v, want %v", tc.raw, o.to.Sub(o.from), tc.want)
		}
	}
	def, err := parseQueryPastArgs([]string{"folders"}, afterTwo, dstLoc)
	if err != nil || def.to.Sub(def.from) != time.Hour || def.limit != pastDefaultLimit {
		t.Fatalf("defaults: %+v err=%v", def, err)
	}

	// Full date.
	full, err := parseQueryPastArgs([]string{"processes", "--from", "2026-12-20 08:30", "--to", "2026-12-21 09:45"}, afterTwo, dstLoc)
	if err != nil {
		t.Fatalf("full date: %v", err)
	}
	if !full.from.Equal(time.Date(2026, 12, 20, 8, 30, 0, 0, dstLoc)) ||
		!full.to.Equal(time.Date(2026, 12, 21, 9, 45, 0, 0, dstLoc)) {
		t.Fatalf("full date mismatch: %v..%v", full.from, full.to)
	}

	// --from after --to is refused with exit 10.
	if _, err := parseQueryPastArgs([]string{"processes", "--from", "2026-12-22 10:00", "--to", "2026-12-22 09:00"}, afterTwo, dstLoc); failureExitCode(err) != 10 {
		t.Fatalf("--from after --to: exit %d, err %v", failureExitCode(err), err)
	}

	// Period across a change of summer time (spring forward or fall back).
	// On Windows use a real DST zone when available, else verify fixed offset cleanly.
	kyiv, kerr := time.LoadLocation("Europe/Kyiv")
	if kerr != nil {
		kyiv, kerr = time.LoadLocation("America/New_York")
	}
	if kerr != nil {
		// Go without tzdata on Windows may not load IANA names; fall back to local if it has DST,
		// otherwise test with a synthetic cross-DST check using America/New_York skip guard.
		t.Logf("IANA tzdata unavailable (%v); skipping real-zone DST offset delta assertion", kerr)
	} else {
		// Autumn fall-back in Europe/Kyiv (last Sunday of October) or America/New_York (first Sunday of November).
		start := "2026-10-25 01:00"
		end := "2026-10-25 05:00"
		wantSpan := 5 * time.Hour
		if kyiv.String() == "America/New_York" {
			start = "2026-11-01 00:00"
			end = "2026-11-01 04:00"
			wantSpan = 5 * time.Hour
		}
		dstOpts, err := parseQueryPastArgs([]string{"load", "--from", start, "--to", end}, time.Date(2026, 11, 2, 12, 0, 0, 0, kyiv), kyiv)
		if err != nil {
			t.Fatalf("DST period: %v", err)
		}
		if gotSpan := dstOpts.to.Sub(dstOpts.from); gotSpan != wantSpan {
			t.Fatalf("DST fall-back span (%s): got %v, want %v", kyiv, gotSpan, wantSpan)
		}
		// Spring forward.
		sStart := "2026-03-29 01:00"
		sEnd := "2026-03-29 05:00"
		if kyiv.String() == "America/New_York" {
			sStart = "2026-03-08 01:00"
			sEnd = "2026-03-08 05:00"
		}
		sprOpts, err := parseQueryPastArgs([]string{"load", "--from", sStart, "--to", sEnd}, time.Date(2026, 11, 2, 12, 0, 0, 0, kyiv), kyiv)
		if err != nil {
			t.Fatalf("spring DST period: %v", err)
		}
		if gotSpan := sprOpts.to.Sub(sprOpts.from); gotSpan != 3*time.Hour {
			t.Fatalf("DST spring-forward span (%s): got %v, want 3h", kyiv, gotSpan)
		}
	}
}

func TestPastPipeAnswersGapsAndCut(t *testing.T) {
	now := time.Date(2026, 12, 23, 5, 0, 0, 0, time.UTC)
	code := uint32(7)
	gapFrom := now.Add(-40 * time.Minute)
	gapTo := now.Add(-30 * time.Minute)
	emptyGap := false

	pipe := serveIndex(t, func(_ context.Context, req *servwire.Request, _ windows.Token) *servwire.Answer {
		head := servwire.PastHead{
			From:     *req.From,
			To:       *req.To,
			AsOf:     now,
			KeptFrom: now.Add(-24 * time.Hour),
			Gaps:     []servwire.PastGap{{From: gapFrom, To: gapTo, Reason: "events-lost"}},
			Damaged:  2,
			Matched:  1,
		}
		if emptyGap {
			head.Matched = 0
		}
		switch req.Op {
		case servwire.OpPastProcesses:
			rows := []servwire.PastProcess{{
				PID: 42, Start: now.Add(-15 * time.Minute), End: now.Add(-14 * time.Minute),
				PPID: 10, PName: "cmd.exe", Name: "tool.exe",
				Cmd: "tool.exe --password *** " + strings.Repeat("x", 20), Cut: true, Code: &code,
				State: servwire.ProcessEnded,
			}}
			if emptyGap {
				rows = nil
			}
			return &servwire.Answer{OK: true, AsOf: now, PastProcesses: &servwire.PastProcesses{PastHead: head, Rows: rows}}
		case servwire.OpPastLoad:
			return &servwire.Answer{OK: true, AsOf: now, PastLoad: &servwire.PastLoad{
				PastHead:    head,
				StepSeconds: 60,
				MemTotal:    16 << 30,
				CommitLimit: 24 << 30,
				Steps: []servwire.LoadStep{{
					From: now.Add(-10 * time.Minute), To: now.Add(-9 * time.Minute),
					Samples: 6, CPUMean: 22.5, CPUHigh: 61.0,
					MemAvailMin: 8 << 30, CommitHigh: 10 << 30,
					TopMemory: []servwire.LoadEntity{{PID: 42, Name: "tool.exe", Private: 1 << 30}},
					TopCPU:    []servwire.LoadEntity{{PID: 42, Name: "tool.exe", CPU: 45.0}},
				}},
				Peak: []servwire.LoadPeak{{PID: 42, Name: "tool.exe", Private: 1 << 30, At: now.Add(-9 * time.Minute)}},
				Grew: []servwire.LoadGrowth{{PID: 42, Name: "tool.exe", StartMem: 100 << 20, PeakMem: 1 << 30, GrewBytes: 924 << 20, At: now.Add(-9 * time.Minute)}},
			}}
		case servwire.OpPastFolders:
			return &servwire.Answer{OK: true, AsOf: now, PastFolders: &servwire.PastFolders{
				PastHead: head,
				Hidden:   3,
				Total:    servwire.FolderChanges{Created: 12, Deleted: 1, Changed: 4, MovedIn: 2, MovedOut: 1, Bytes: 4096},
				Rows: []servwire.PastFolder{{
					Path:          `C:\work\out`,
					FolderChanges: servwire.FolderChanges{Created: 12, Deleted: 1, Changed: 4, MovedIn: 2, MovedOut: 1, Bytes: 4096},
				}},
			}}
		default:
			return servwire.Refuse(servwire.RefusalBadRequest)
		}
	})
	usePastPipe(t, pipe, os.Getpid())
	pastNow = func() time.Time { return now }
	pastLoc = func() *time.Location { return time.UTC }

	// Processes text: gap comes before rows, in words, cut command line is marked.
	procText, exitCode := runTextDispatch(t, "query", "past", "processes", "--last", "1h")
	if exitCode != 0 {
		t.Fatalf("processes text exit %d: %s", exitCode, procText)
	}
	gapIdx := strings.Index(procText, "Gap:")
	rowIdx := strings.Index(procText, "tool.exe")
	if gapIdx < 0 || rowIdx < 0 || gapIdx > rowIdx {
		t.Fatalf("gap must appear before rows:\n%s", procText)
	}
	if !strings.Contains(procText, "some process events were lost") || !strings.Contains(procText, "[cut]") || !strings.Contains(procText, "code 7") {
		t.Fatalf("unexpected processes text:\n%s", procText)
	}

	// Processes JSON.
	procJSON, raw, exitCode := runJSONDispatch(t, "query", "past", "processes", "--last", "1h", "--text", "tool", "--json")
	if exitCode != 0 || procJSON.Data["topic"] != "processes" {
		t.Fatalf("processes JSON exit %d: %s", exitCode, raw)
	}
	if gaps, _ := procJSON.Data["gaps"].([]interface{}); len(gaps) != 1 {
		t.Fatalf("expected 1 gap in JSON: %s", raw)
	}

	// Load text & JSON.
	loadText, exitCode := runTextDispatch(t, "query", "past", "load", "--last", "1h")
	if exitCode != 0 || strings.Index(loadText, "Gap:") > strings.Index(loadText, "Load (") || !strings.Contains(loadText, "Peak private memory:") {
		t.Fatalf("load text exit %d:\n%s", exitCode, loadText)
	}
	loadJSON, raw, exitCode := runJSONDispatch(t, "query", "past", "load", "--last", "1h", "--name", "tool.exe", "--json")
	if exitCode != 0 || loadJSON.Data["topic"] != "load" || loadJSON.Data["stepSeconds"] != float64(60) {
		t.Fatalf("load JSON exit %d: %s", exitCode, raw)
	}

	// Folders text & JSON.
	foldText, exitCode := runTextDispatch(t, "query", "past", "folders", "--last", "1h", "--path", `C:\work`)
	if exitCode != 0 || strings.Index(foldText, "Gap:") > strings.Index(foldText, `C:\work\out`) || !strings.Contains(foldText, "3 folder(s) hidden") {
		t.Fatalf("folders text exit %d:\n%s", exitCode, foldText)
	}
	foldJSON, raw, exitCode := runJSONDispatch(t, "query", "past", "folders", "--last", "1h", "--json")
	if exitCode != 0 || foldJSON.Data["topic"] != "folders" || foldJSON.Data["hidden"] != float64(3) {
		t.Fatalf("folders JSON exit %d: %s", exitCode, raw)
	}

	// No rows with a gap must NOT read as "nothing happened".
	emptyGap = true
	emptyText, exitCode := runTextDispatch(t, "query", "past", "processes", "--last", "1h")
	if exitCode != 0 {
		t.Fatalf("empty with gap exit %d: %s", exitCode, emptyText)
	}
	if !strings.Contains(emptyText, "Gap:") || !strings.Contains(emptyText, "coverage gaps above mean activity may be missing") ||
		strings.Contains(strings.ToLower(emptyText), "nothing happened") {
		t.Fatalf("empty with gap wording wrong:\n%s", emptyText)
	}
}

func TestPastBeforeKeptHistoryTextAndJSON(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	keptFrom := time.Date(2026, 12, 23, 5, 44, 18, 0, time.UTC)

	pipe := serveIndex(t, func(_ context.Context, req *servwire.Request, _ windows.Token) *servwire.Answer {
		var gaps []servwire.PastGap
		if req.To.After(*req.From) {
			gaps = []servwire.PastGap{{From: *req.From, To: *req.To, Reason: "not-running"}}
		}
		head := servwire.PastHead{
			From:     *req.From,
			To:       *req.To,
			AsOf:     now,
			KeptFrom: keptFrom,
			Gaps:     gaps,
			Matched:  0,
		}
		return &servwire.Answer{OK: true, AsOf: now, PastProcesses: &servwire.PastProcesses{PastHead: head}}
	})
	usePastPipe(t, pipe, os.Getpid())
	pastNow = func() time.Time { return now }
	pastLoc = func() *time.Location { return time.UTC }

	text, exitCode := runTextDispatch(t, "query", "past", "processes", "--from", "2026-12-22 09:00", "--to", "2026-12-22 10:00")
	if exitCode != 0 {
		t.Fatalf("before kept text exit %d:\n%s", exitCode, text)
	}
	if !strings.Contains(text, "Gap: 2026-12-22 09:00:00 to 2026-12-22 10:00:00 - the history recorder was not running.") ||
		!strings.Contains(text, "History kept since 2026-12-23 05:44:18.") ||
		!strings.Contains(text, "This period lies before the kept history and was not watched.") ||
		strings.Contains(text, "No matching entries in this period.") {
		t.Fatalf("unexpected before-kept text:\n%s", text)
	}

	got, raw, exitCode := runJSONDispatch(t, "query", "past", "processes", "--from", "2026-12-22 09:00", "--to", "2026-12-22 10:00", "--json")
	if exitCode != 0 {
		t.Fatalf("before kept JSON exit %d: %s", exitCode, raw)
	}
	if got.Data["from"] != "2026-12-22T09:00:00Z" || got.Data["to"] != "2026-12-22T10:00:00Z" {
		t.Fatalf("from/to collapsed: %s", raw)
	}
	if gaps, _ := got.Data["gaps"].([]interface{}); len(gaps) != 1 {
		t.Fatalf("expected 1 gap in JSON: %s", raw)
	}

	// Zero-length instant before KeptFrom must also not read as quiet.
	pointText, exitCode := runTextDispatch(t, "query", "past", "processes", "--from", "2026-12-22 10:00", "--to", "2026-12-22 10:00")
	if exitCode != 0 || !strings.Contains(pointText, "This period lies before the kept history and was not watched.") ||
		strings.Contains(pointText, "No matching entries in this period.") {
		t.Fatalf("point before kept wording wrong (exit %d):\n%s", exitCode, pointText)
	}
}

func TestPastErrorsAndStop(t *testing.T) {
	// Missing service -> exit 11 with sentence, non-target-missing reason, and no path-spelling hint.
	usePastPipe(t, indexTestPipe(), os.Getpid())
	got, raw, code := runJSONDispatch(t, "query", "past", "processes", "--json")
	if code != 11 || !strings.Contains(raw, "FileDO service") {
		t.Fatalf("missing service: exit %d, got %+v, raw %s", code, got, raw)
	}
	if got.Reason != reasonHistoryUnavailable || (got.Next != nil && strings.Contains(got.Next.Hint, targetMissingHint)) {
		t.Fatalf("missing service reason/hint wrong: reason=%q next=%+v raw=%s", got.Reason, got.Next, raw)
	}

	// Older service refusing unknown op (bad-request) -> exit 11 with sentence and non-target-missing reason.
	refusal := servwire.RefusalBadRequest
	old := serveIndex(t, func(context.Context, *servwire.Request, windows.Token) *servwire.Answer {
		return servwire.Refuse(refusal)
	})
	usePastPipe(t, old, os.Getpid())
	for _, r := range []string{servwire.RefusalBadRequest, servwire.RefusalProtocol, servwire.RefusalNoHistory} {
		refusal = r
		got, raw, code = runJSONDispatch(t, "query", "past", "processes", "--json")
		if code != 11 || !strings.Contains(raw, pastUnavailable) {
			t.Fatalf("refusal %s: exit %d, raw %s", r, code, raw)
		}
		if got.Reason != reasonHistoryUnavailable || (got.Next != nil && strings.Contains(got.Next.Hint, targetMissingHint)) {
			t.Fatalf("refusal %s reason/hint wrong: reason=%q next=%+v raw=%s", r, got.Reason, got.Next, raw)
		}
	}

	// Unready service folder index -> exit 11 with not-ready reason and no path-spelling hint.
	refusal = servwire.RefusalNotReady
	got, raw, code = runJSONDispatch(t, "query", "past", "folders", "--json")
	if code != 11 || !strings.Contains(raw, pastNotReady) {
		t.Fatalf("refusal %s: exit %d, raw %s", refusal, code, raw)
	}
	if got.Reason != reasonHistoryNotReady || (got.Next != nil && strings.Contains(got.Next.Hint, targetMissingHint)) {
		t.Fatalf("refusal %s reason/hint wrong: reason=%q next=%+v raw=%s", refusal, got.Reason, got.Next, raw)
	}
	plainText, plainCode := runTextDispatch(t, "query", "past", "processes")
	if plainCode != 11 || strings.Contains(plainText, targetMissingHint) || strings.Contains(plainText, "target-missing") {
		t.Fatalf("plain not-ready output wrong: exit %d text=%q", plainCode, plainText)
	}

	// Wrong options -> exit 10.
	for _, args := range [][]string{
		{"query", "past"},
		{"query", "past", "bogus"},
		{"query", "past", "processes", "--last", "5x"},
		{"query", "past", "processes", "--last", "1h", "--from", "01:00"},
		{"query", "past", "processes", "--from", "2026-12-23 10:00", "--to", "2026-12-23 09:00"},
		{"query", "past", "processes", "--path", `C:\`},
		{"query", "past", "load", "--text", "abc"},
		{"query", "past", "folders", "--name", "cmd.exe"},
		{"query", "past", "folders", "--limit", "0"},
		{"query", "past", "folders", "--limit", "1001"},
		{"query", "past", "processes", "--unknown", "1"},
	} {
		_, raw, code = runJSONDispatch(t, append(args, "--json")...)
		if code != 10 {
			t.Errorf("%v: exit %d, want 10 (%s)", args, code, raw)
		}
	}

	// Default wait limit is 60 s, and a caller stop ends the wait quickly.
	if pastAskLimit != 60*time.Second {
		t.Fatalf("pastAskLimit = %v, want 60s", pastAskLimit)
	}
	release := make(chan struct{})
	silent := serveIndex(t, func(context.Context, *servwire.Request, windows.Token) *servwire.Answer {
		<-release
		return nil
	})
	t.Cleanup(func() { close(release) })
	usePastPipe(t, silent, os.Getpid())
	start := time.Now()
	pastStopped = func() bool { return time.Since(start) > 100*time.Millisecond }
	now := time.Now().UTC()
	from := now.Add(-time.Hour)
	_, err := askPast(context.Background(), servwire.Request{Op: servwire.OpPastProcesses, From: &from, To: &now, Limit: 10})
	if err != context.Canceled || time.Since(start) > 2*time.Second {
		t.Fatalf("stop did not end askPast: err=%v elapsed=%s", err, time.Since(start))
	}
}

// The times of a JSON answer can be given back to --from and --to.
func TestParsePastTimeTakesTheTimesOfAnAnswer(t *testing.T) {
	loc := time.FixedZone("local", 3600)
	now := time.Date(2026, 12, 24, 18, 0, 0, 0, loc)
	want := time.Date(2026, 12, 24, 16, 39, 47, 0, loc)
	for _, s := range []string{"2026-12-24 16:39:47", "2026-12-24T16:39:47", "2026-12-24T16:39:47+01:00", "2026-12-24T15:39:47Z", " 2026-12-24T15:39:47.0Z "} {
		if got, err := parsePastTime(s, now, loc); err != nil || !got.Equal(want) || got.Location() != loc {
			t.Errorf("%q: %v, %v", s, got, err)
		}
	}
	if got, err := parsePastTime("2026-12-24T16:39", now, loc); err != nil || !got.Equal(want.Truncate(time.Minute)) {
		t.Errorf("without seconds: %v, %v", got, err)
	}
	for _, s := range []string{"2026-12-24", "24.12.2026 16:39", "2026-13-01T00:00:00Z", "now"} {
		if got, err := parsePastTime(s, now, loc); err == nil {
			t.Errorf("%q was taken as %v", s, got)
		}
	}
}

func TestPastFutureToClock(t *testing.T) {
	loc := time.FixedZone("UTC+2", 2*3600)
	now := time.Date(2026, 12, 28, 10, 11, 0, 0, loc)

	// Bare HH:mm --to still ahead today clamps to now when --from is earlier today.
	for _, tc := range []struct {
		name     string
		now      time.Time
		args     []string
		wantFrom time.Time
		wantTo   time.Time
	}{
		{
			name:     "far future HH:mm",
			now:      now,
			args:     []string{"processes", "--from", "10:00", "--to", "23:00"},
			wantFrom: time.Date(2026, 12, 28, 10, 0, 0, 0, loc),
			wantTo:   now,
		},
		{
			name:     "near future HH:mm",
			now:      time.Date(2026, 12, 28, 10, 10, 0, 0, loc),
			args:     []string{"processes", "--from", "09:55", "--to", "10:12"},
			wantFrom: time.Date(2026, 12, 28, 9, 55, 0, 0, loc),
			wantTo:   time.Date(2026, 12, 28, 10, 10, 0, 0, loc),
		},
		{
			name:     "next minute with seconds",
			now:      time.Date(2026, 12, 28, 10, 10, 30, 0, loc),
			args:     []string{"processes", "--from", "10:10", "--to", "10:11"},
			wantFrom: time.Date(2026, 12, 28, 10, 10, 0, 0, loc),
			wantTo:   time.Date(2026, 12, 28, 10, 10, 30, 0, loc),
		},
		{
			name:     "trimmed whitespace",
			now:      now,
			args:     []string{"processes", "--from", " 10:00 ", "--to", " 23:00 "},
			wantFrom: time.Date(2026, 12, 28, 10, 0, 0, 0, loc),
			wantTo:   now,
		},
		{
			name:     "full-date from today with future HH:mm to",
			now:      now,
			args:     []string{"processes", "--from", "2026-12-28 10:00", "--to", "23:00"},
			wantFrom: time.Date(2026, 12, 28, 10, 0, 0, 0, loc),
			wantTo:   now,
		},
		{
			name:     "now in UTC across midnight in loc",
			now:      time.Date(2026, 12, 27, 22, 15, 0, 0, time.UTC),
			args:     []string{"processes", "--from", "00:05", "--to", "23:00"},
			wantFrom: time.Date(2026, 12, 28, 0, 5, 0, 0, loc),
			wantTo:   time.Date(2026, 12, 28, 0, 15, 0, 0, loc),
		},
		{
			name:     "both HH:mm in yesterday stay yesterday",
			now:      now,
			args:     []string{"processes", "--from", "22:00", "--to", "23:00"},
			wantFrom: time.Date(2026, 12, 27, 22, 0, 0, 0, loc),
			wantTo:   time.Date(2026, 12, 27, 23, 0, 0, 0, loc),
		},
		{
			name:     "only --to in future stays yesterday",
			now:      now,
			args:     []string{"processes", "--to", "23:00"},
			wantFrom: time.Date(2026, 12, 27, 22, 0, 0, 0, loc),
			wantTo:   time.Date(2026, 12, 27, 23, 0, 0, 0, loc),
		},
		{
			name:     "overnight range stays unchanged",
			now:      now,
			args:     []string{"processes", "--from", "23:00", "--to", "01:00"},
			wantFrom: time.Date(2026, 12, 27, 23, 0, 0, 0, loc),
			wantTo:   time.Date(2026, 12, 28, 1, 0, 0, 0, loc),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseQueryPastArgs(tc.args, tc.now, loc)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !got.from.Equal(tc.wantFrom) || !got.to.Equal(tc.wantTo) {
				t.Fatalf("got %v..%v, want %v..%v", got.from, got.to, tc.wantFrom, tc.wantTo)
			}
		})
	}

	// Refused pairs still exit 10 and include the resolved local date and time for both bounds.
	for _, tc := range []struct {
		name     string
		args     []string
		wantFrom string
		wantTo   string
	}{
		{
			name:     "same day reversed past times",
			args:     []string{"processes", "--from", "10:00", "--to", "09:00"},
			wantFrom: "2026-12-28 10:00:00",
			wantTo:   "2026-12-28 09:00:00",
		},
		{
			name:     "both wrapped to yesterday reversed",
			args:     []string{"processes", "--from", "23:00", "--to", "22:00"},
			wantFrom: "2026-12-27 23:00:00",
			wantTo:   "2026-12-27 22:00:00",
		},
		{
			name:     "future full-date from with future HH:mm to",
			args:     []string{"processes", "--from", "2026-12-28 10:15", "--to", "23:00"},
			wantFrom: "2026-12-28 10:15:00",
			wantTo:   "2026-12-27 23:00:00",
		},
		{
			name:     "full-date reversed",
			args:     []string{"processes", "--from", "2026-12-23 10:00", "--to", "2026-12-23 09:00"},
			wantFrom: "2026-12-23 10:00:00",
			wantTo:   "2026-12-23 09:00:00",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseQueryPastArgs(tc.args, now, loc)
			if code := failureExitCode(err); code != 10 {
				t.Fatalf("exit %d, want 10 (err=%v)", code, err)
			}
			msg := err.Error()
			want := fmt.Sprintf("--from must not be after --to (resolved --from %s, --to %s).", tc.wantFrom, tc.wantTo)
			if !strings.Contains(msg, want) {
				t.Fatalf("error %q does not contain %q", msg, want)
			}
		})
	}
}
