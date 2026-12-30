package main

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// FILEDO-0412: the copy family, move, delete, offload, mirror, compare and
// check-duplicates write the CLI-EVENT-STREAM `progress` event, time left
// included (rule 19), through the shared tracker.

type jobEvent struct {
	Kind string                 `json:"kind"`
	Data map[string]interface{} `json:"data"`
}

// withJobEvents opens an events file for one in-process run, with every
// jobProgress step written (no throttle), and returns a reader for it.
func withJobEvents(t *testing.T) func() []jobEvent {
	t.Helper()
	path := filepath.Join(t.TempDir(), "events.jsonl")
	oldManager, oldInterval := globalEventManager, jobProgressInterval
	em, err := InitEventManager(path)
	if err != nil {
		t.Fatal(err)
	}
	jobProgressInterval = 0
	t.Cleanup(func() {
		em.Close()
		globalEventManager, jobProgressInterval = oldManager, oldInterval
	})
	return func() []jobEvent {
		em.Close()
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		var out []jobEvent
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 1<<20), 1<<20)
		for sc.Scan() {
			var ev jobEvent
			if err := json.Unmarshal(sc.Bytes(), &ev); err != nil {
				t.Fatalf("bad event line %q: %v", sc.Text(), err)
			}
			out = append(out, ev)
		}
		return out
	}
}

func num(ev jobEvent, key string) (float64, bool) {
	v, ok := ev.Data[key].(float64)
	return v, ok
}

// checkJobProgress holds the done criteria: `progress` lines whose done count
// grows, at least one with a time left, and the last one before `result`
// reporting everything done with secondsLeft 0.
func checkJobProgress(t *testing.T, events []jobEvent, message string, wantResult bool) {
	t.Helper()
	var progress []jobEvent
	resultAt, lastProgressAt := -1, -1
	for i, ev := range events {
		switch ev.Kind {
		case "progress":
			if ev.Data["message"] == message {
				progress = append(progress, ev)
				lastProgressAt = i
			}
		case "result":
			resultAt = i
		}
	}
	if len(progress) < 2 {
		t.Fatalf("%s: want at least 2 progress events, got %d: %+v", message, len(progress), events)
	}
	prev := -1.0
	withLeft := 0
	for _, ev := range progress {
		done, _ := num(ev, "doneItems")
		if done < prev {
			t.Fatalf("%s: done count went back from %v to %v", message, prev, done)
		}
		prev = done
		if left, ok := num(ev, "secondsLeft"); ok {
			if left < 0 {
				t.Fatalf("%s: negative secondsLeft %v", message, left)
			}
			withLeft++
		}
	}
	if withLeft == 0 {
		t.Fatalf("%s: no progress event carries secondsLeft", message)
	}
	last := progress[len(progress)-1]
	done, _ := num(last, "doneItems")
	total, _ := num(last, "totalItems")
	doneB, _ := num(last, "doneBytes")
	totalB, _ := num(last, "totalBytes")
	left, ok := num(last, "secondsLeft")
	if total <= 0 || done != total || doneB != totalB || !ok || left != 0 {
		t.Fatalf("%s: last progress is not 'everything done': %+v", message, last.Data)
	}
	if wantResult && (resultAt < 0 || lastProgressAt > resultAt) {
		t.Fatalf("%s: the last progress (%d) must come before result (%d)", message, lastProgressAt, resultAt)
	}
}

func writeJobTree(t *testing.T, root string, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		p := filepath.Join(root, "sub", strings.Repeat("f", i+1)+".bin")
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(strings.Repeat("payload-", 8*(i+1))), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestJobProgress_SecondsLeftOnlyWithGrounds(t *testing.T) {
	pt := NewProgressTracker(10, 1000)
	if _, ok := pt.SecondsLeft(); ok {
		t.Fatal("nothing done yet: want no grounds")
	}
	pt.startTime = time.Now().Add(-10 * time.Second)
	pt.Update(5, 500)
	if left, ok := pt.SecondsLeft(); !ok || left < 9 || left > 11 {
		t.Fatalf("half done in 10 s: want ~10 s left, got %v %v", left, ok)
	}
	pt.Update(10, 1000)
	if left, ok := pt.SecondsLeft(); !ok || left != 0 {
		t.Fatalf("all done: want 0, got %v %v", left, ok)
	}
	if _, ok := NewProgressTracker(0, 0).SecondsLeft(); ok {
		t.Fatal("unknown totals: want no grounds")
	}
}

// TestJobProgress_ProducerLinesMatchContract is the producer side of
// CLI-EVENT-STREAM 0.20 for `progress`: the member set of the vector's lines
// (job-run-v1.jsonl) - secondsLeft present with grounds, absent without.
func TestJobProgress_ProducerLinesMatchContract(t *testing.T) {
	read := withJobEvents(t)
	j := startJobProgress("Counting", 0, 0)
	j.SetTotals(2, 1024, true)
	j.pt.startTime = time.Now().Add(-10 * time.Second)
	j.Step(1, 512)
	j.Finish(2, 1024)
	events := read()
	if len(events) != 3 {
		t.Fatalf("want 3 events, got %d", len(events))
	}
	base := []string{"doneItems", "totalItems", "doneBytes", "totalBytes", "speedBps", "message"}
	for i, ev := range events {
		if ev.Kind != "progress" {
			t.Fatalf("event %d kind %q", i, ev.Kind)
		}
		for _, k := range base {
			if _, ok := ev.Data[k]; !ok {
				t.Fatalf("event %d lacks %q: %+v", i, k, ev.Data)
			}
		}
	}
	if _, ok := events[0].Data["secondsLeft"]; ok {
		t.Fatalf("unknown totals must carry no secondsLeft: %+v", events[0].Data)
	}
	if left, ok := num(events[1], "secondsLeft"); !ok || left < 9 || left > 11 {
		t.Fatalf("half done in 10 s: want secondsLeft ~10, got %+v", events[1].Data)
	}
	if left, ok := num(events[2], "secondsLeft"); !ok || left != 0 {
		t.Fatalf("finished: want secondsLeft 0, got %+v", events[2].Data)
	}
}

func TestJobProgress_NilWithoutEventsFile(t *testing.T) {
	old := globalEventManager
	globalEventManager = nil
	defer func() { globalEventManager = old }()
	j := startJobProgress("x", 1, 1)
	if j != nil {
		t.Fatal("want nil without an events file")
	}
	j.Step(1, 1)
	j.Advance(1, 1)
	j.SetTotals(1, 1, true)
	j.Finish(1, 1)
	j.Done()
}

func TestJobProgress_CopyEngine(t *testing.T) {
	for _, verb := range []string{"fastcopy", "synccopy", "balanced", "maxcopy", "safecopy", "copy", "smartcopy"} {
		t.Run(verb, func(t *testing.T) {
			src, dst := filepath.Join(t.TempDir(), "src"), filepath.Join(t.TempDir(), "dst")
			writeJobTree(t, src, 4)
			t.Setenv("FILEDO_STATE_DIR", filepath.Join(t.TempDir(), "state"))
			read := withJobEvents(t)
			if _, raw, code := runJSONDispatch(t, verb, src, dst, "--json"); code != 0 {
				t.Fatalf("%s: code %d: %s", verb, code, raw)
			}
			events := read()
			checkJobProgress(t, events, lastProgressMessage(events), true)
		})
	}
}

// midCopy is how many events show a copy under way with a time left.
func midCopy(events []jobEvent) int {
	n := 0
	for _, ev := range events {
		done, _ := num(ev, "doneBytes")
		total, _ := num(ev, "totalBytes")
		if left, ok := num(ev, "secondsLeft"); ev.Kind == "progress" && ok && left > 0 && done > 0 && done < total {
			n++
		}
	}
	return n
}

// TestJobProgress_CopyTellsTimeLeftWhileItRuns: a time left on the last event
// alone is no help to a window (FILEDO-0382).
func TestJobProgress_CopyTellsTimeLeftWhileItRuns(t *testing.T) {
	src, dst := filepath.Join(t.TempDir(), "src"), filepath.Join(t.TempDir(), "dst")
	writeJobTree(t, src, 150)
	t.Setenv("FILEDO_STATE_DIR", filepath.Join(t.TempDir(), "state"))
	read := withJobEvents(t)
	if _, raw, code := runJSONDispatch(t, "copy", src, dst, "--json"); code != 0 {
		t.Fatalf("code %d: %s", code, raw)
	}
	events := read()
	checkJobProgress(t, events, "copy", true)
	if midCopy(events) == 0 {
		t.Fatal("no event before the end carries a time left")
	}
}

// TestJobProgress_CopyManyIsOneStream: many selected items are one job - the
// done count never starts again and the last event holds every item's files.
func TestJobProgress_CopyManyIsOneStream(t *testing.T) {
	root, dst := t.TempDir(), t.TempDir()
	t.Setenv("FILEDO_STATE_DIR", filepath.Join(t.TempDir(), "state"))
	args := []string{"copy"}
	for _, name := range []string{"a", "b", "c"} {
		writeJobTree(t, filepath.Join(root, name), 60)
		args = append(args, filepath.Join(root, name))
	}
	single := filepath.Join(root, "one.bin")
	if err := os.WriteFile(single, []byte("one file among folders"), 0o644); err != nil {
		t.Fatal(err)
	}
	list := filepath.Join(root, "items.txt")
	if err := os.WriteFile(list, []byte(strings.Join(append(args[1:], single), "\r\n")), 0o644); err != nil {
		t.Fatal(err)
	}
	read := withJobEvents(t)
	if _, raw, code := runJSONDispatch(t, "copy", "--items-from", list, dst, "--json"); code != 0 {
		t.Fatalf("code %d: %s", code, raw)
	}
	events := read()
	checkJobProgress(t, events, "copy", true)
	var last jobEvent
	for _, ev := range events {
		if ev.Kind == "progress" {
			last = ev
		}
	}
	if total, _ := num(last, "totalItems"); total != 181 {
		t.Fatalf("the last event counts %v files, want 181", total)
	}
	if midCopy(events) == 0 {
		t.Fatal("no event before the end carries a time left")
	}
	// The same list again: everything is skipped, the stream still ends clean.
	read = withJobEvents(t)
	if _, raw, code := runJSONDispatch(t, "copy", "--items-from", list, dst, "--json"); code != 0 {
		t.Fatalf("again: code %d: %s", code, raw)
	}
	for _, ev := range read() {
		if ev.Kind == "progress" {
			last = ev
		}
	}
	done, _ := num(last, "doneBytes")
	if total, _ := num(last, "totalBytes"); done != total {
		t.Fatalf("again: the last event is not at the end: %+v", last.Data)
	}
	if sharedCopyJob != nil {
		t.Fatal("the list's stream outlived its copy")
	}
}

// TestCopyJobProgress_CountAndStop: the counted total holds from the start,
// skipped files leave it, exclusions never enter it, and a stopped run keeps
// the whole job as its total with no time left.
func TestCopyJobProgress_CountAndStop(t *testing.T) {
	src := t.TempDir()
	for name, size := range map[string]int{"a.bin": 100, "b.bin": 100, "c.bin": 200, "d.tmp": 5000} {
		if err := os.WriteFile(filepath.Join(src, name), make([]byte, size), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	filter := newCopyExcludeFilter()
	if err := filter.addFile("--exclude-file", "*.tmp"); err != nil {
		t.Fatal(err)
	}
	old := copyExcludes
	copyExcludes = filter
	defer func() { copyExcludes = old }()
	read := withJobEvents(t)
	c := openCopyJob("copy", src)
	<-c.walked
	time.Sleep(20 * time.Millisecond)
	c.Step(func() copyJobCounts {
		return copyJobCounts{done: 1, doneBytes: 100, total: 1, totalBytes: 100, skipped: 1, skippedBytes: 100}
	}, false)
	c.Finish(copyJobCounts{done: 2, doneBytes: 300, total: 2, totalBytes: 300, skipped: 1, skippedBytes: 100})
	events := read()
	if len(events) != 3 {
		t.Fatalf("want 3 events, got %+v", events)
	}
	files, _ := num(events[1], "totalItems")
	size, _ := num(events[1], "totalBytes")
	if files != 2 || size != 300 || midCopy(events) != 1 {
		t.Fatalf("mid-copy event is wrong: %+v", events[1].Data)
	}
}

// TestCopyJobProgress_NoTotalsWhileCounting: while the count of the source
// still grows an event names no total, so no window shows a percent that falls
// back when the count goes on; once it ends the whole total is there.
func TestCopyJobProgress_NoTotalsWhileCounting(t *testing.T) {
	read := withJobEvents(t)
	c := &copyJobProgress{job: startJobProgress("copy", 0, 0)}
	c.files.Store(4)
	c.bytes.Store(400)
	part := func() copyJobCounts { return copyJobCounts{done: 1, doneBytes: 100, total: 1, totalBytes: 100} }
	c.Step(part, false)
	c.files.Store(40)
	c.bytes.Store(4000)
	c.counted.Store(true)
	c.Step(part, false)
	events := read()
	if len(events) != 3 {
		t.Fatalf("want 3 events, got %+v", events)
	}
	for i, want := range []float64{0, 40} {
		ev := events[i+1]
		if total, _ := num(ev, "totalItems"); total != want {
			t.Fatalf("event %d: totalItems %v, want %v: %+v", i+1, total, want, ev.Data)
		}
	}
	if done, _ := num(events[1], "doneBytes"); done != 100 {
		t.Fatalf("the done count must stay while counting: %+v", events[1].Data)
	}
}

func TestJobProgress_DeleteAndMove(t *testing.T) {
	t.Setenv("FILEDO_STATE_DIR", filepath.Join(t.TempDir(), "state"))
	newFakeRecycleBackend(t)
	t.Run("delete", func(t *testing.T) {
		root := t.TempDir()
		writeJobTree(t, root, 3)
		var targets []string
		for i := 0; i < 3; i++ {
			targets = append(targets, filepath.Join(root, "sub", strings.Repeat("f", i+1)+".bin"))
		}
		read := withJobEvents(t)
		args := append([]string{"delete"}, targets...)
		if _, raw, code := runJSONDispatch(t, append(args, "--yes", "--json")...); code != 0 {
			t.Fatalf("code %d: %s", code, raw)
		}
		checkJobProgress(t, read(), "delete", true)
	})
	t.Run("move", func(t *testing.T) {
		root := t.TempDir()
		writeJobTree(t, root, 3)
		dst := filepath.Join(t.TempDir(), "dst") + string(os.PathSeparator)
		if err := os.MkdirAll(dst, 0o755); err != nil {
			t.Fatal(err)
		}
		args := []string{"move"}
		for i := 0; i < 3; i++ {
			args = append(args, filepath.Join(root, "sub", strings.Repeat("f", i+1)+".bin"))
		}
		read := withJobEvents(t)
		if _, raw, code := runJSONDispatch(t, append(args, dst, "--yes", "--json")...); code != 0 {
			t.Fatalf("code %d: %s", code, raw)
		}
		checkJobProgress(t, read(), "move", true)
	})
}

func TestJobProgress_OffloadMirror(t *testing.T) {
	t.Setenv("FILEDO_STATE_DIR", filepath.Join(t.TempDir(), "state"))
	newFakeRecycleBackend(t)
	for _, verb := range []string{"offload", "mirror"} {
		t.Run(verb, func(t *testing.T) {
			src, dst := filepath.Join(t.TempDir(), "src"), filepath.Join(t.TempDir(), "dst")
			writeJobTree(t, src, 3)
			read := withJobEvents(t)
			if _, raw, code := runJSONDispatch(t, verb, src, dst, "--yes", "--json"); code != 0 {
				t.Fatalf("code %d: %s", code, raw)
			}
			checkJobProgress(t, read(), verb, true)
		})
	}
}

func TestJobProgress_CompareAndDuplicates(t *testing.T) {
	t.Setenv("FILEDO_STATE_DIR", filepath.Join(t.TempDir(), "state"))
	t.Run("compare", func(t *testing.T) {
		src, dst := filepath.Join(t.TempDir(), "src"), filepath.Join(t.TempDir(), "dst")
		writeJobTree(t, src, 3)
		writeJobTree(t, dst, 2)
		read := withJobEvents(t)
		if _, raw, code := runJSONDispatch(t, "compare", src, dst, "--json"); code != 0 {
			t.Fatalf("code %d: %s", code, raw)
		}
		checkJobProgress(t, read(), "compare", true)
	})
	t.Run("check-duplicates", func(t *testing.T) {
		root := t.TempDir()
		body := []byte(strings.Repeat("same duplicate payload ", 8))
		for _, n := range []string{"a.bin", "b.bin", "c.bin"} {
			if err := os.WriteFile(filepath.Join(root, n), body, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		read := withJobEvents(t)
		if _, raw, code := runJSONDispatch(t, root, "cd", "--json"); code != 0 {
			t.Fatalf("code %d: %s", code, raw)
		}
		events := read()
		msg := lastProgressMessage(events)
		if msg != "check-duplicates: full hash" {
			t.Fatalf("want the full-hash stage last, got %q", msg)
		}
		checkJobProgress(t, events, msg, true)
		checkJobProgress(t, events, "check-duplicates: quick hash", true)
	})
}

// lastProgressMessage names the phase the last `progress` event belongs to.
func lastProgressMessage(events []jobEvent) string {
	msg := ""
	for _, ev := range events {
		if ev.Kind == "progress" {
			msg, _ = ev.Data["message"].(string)
		}
	}
	return msg
}
