//go:build windows

package callstat

import (
	"bufio"
	"compress/gzip"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// known is the catalog of these tests.
func known(w string) bool {
	return slices.Contains([]string{"copy", "list", "secure", "undo", "query", "query processes", "--exclude-dir", "--json", "--name", "--stop-file"}, w)
}

func TestShapeHoldsNoNames(t *testing.T) {
	for _, c := range []struct {
		args    []string
		verb    string
		options []string
	}{
		{nil, "", nil},
		{[]string{`C:\Private Folder`, "info", "nohist"}, "(target)", []string{"info", "nohist"}},
		{[]string{"copy", `P:\a`, `T:\b`, "replace", "--exclude-dir", "customer", "--password=hunter2", "--json"}, "copy",
			[]string{"replace", "--exclude-dir", "--?", "--json"}},
		{[]string{"secure", "a.txt", "--hunter", "--events=x"}, "secure", []string{"--?", "--events"}},
		{[]string{"holidays", "info"}, "(target)", []string{"info"}},
		{[]string{"undo", "holidays"}, "undo", nil},
		{[]string{"query", "processes", "--name", "secret.exe"}, "query processes", []string{"--name"}},
		{[]string{"list", ".", "--Weird/Path=x"}, "list", nil},
		{[]string{"--json", "list", ".", "nohist"}, "list", []string{"nohist", "--json"}},
		{[]string{"--stop-file", "query", "nohist", "query", "processes"}, "query processes", []string{"--stop-file", "nohist"}},
		{[]string{"--json", `C:\Private Folder`, "info"}, "(target)", []string{"info", "--json"}},
		{[]string{"--json"}, "--json", nil},
	} {
		verb, options := shape(c.args, known)
		if verb != c.verb || !reflect.DeepEqual(options, c.options) {
			t.Errorf("shape(%q) = %q %q, want %q %q", c.args, verb, options, c.verb, c.options)
		}
	}
}

func TestHostOptionsBeforeTheVerb(t *testing.T) {
	all := func(w string) bool { return w == "read-text" || w == "--json" || w == "--stop-file" }
	verb, options := shape([]string{"--json", "--stop-file", "x", "--events", "f", "--run-id", "r1", "--origin", "agent", "read-text", `C:\a`}, all)
	want := []string{"--json", "--stop-file", "--events", "--run-id", "--origin"}
	if verb != "read-text" || !reflect.DeepEqual(options, want) {
		t.Errorf("shape = %q %q", verb, options)
	}
}

func TestLaunchKindConsoleAndStages(t *testing.T) {
	asked := 0
	real := consoleKind
	consoleKind = func() string { asked++; return real() }
	t.Cleanup(func() { consoleKind, Called = real, time.Time{}; current.Store(nil) })

	run := func(on string) []byte {
		dir := t.TempDir()
		t.Setenv(EnvSwitch, on)
		t.Setenv(EnvDir, dir)
		current.Store(nil)
		Begin("filedo", "test", []string{"list"}, known)
		Exiting()
		Finish(11)
		files, _ := filepath.Glob(filepath.Join(dir, "*.jsonl"))
		if len(files) == 0 {
			return nil
		}
		data, err := os.ReadFile(files[0])
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	if data := run("0"); data != nil || asked != 0 || current.Load() != nil {
		t.Fatalf("switched off: %q, console asked %d times", data, asked)
	}
	var cold Line
	if err := json.Unmarshal(run("1"), &cold); err != nil {
		t.Fatal(err)
	}
	if cold.Spare || asked != 1 || !slices.Contains([]string{"none", "alone", "shared"}, cold.Console) {
		t.Errorf("real start: %+v, asked %d", cold, asked)
	}
	for _, name := range []string{"begin", "exit"} {
		if cold.Stages[name].N != 1 {
			t.Errorf("no stage %q: %+v", name, cold.Stages)
		}
	}
	Called = time.Now()
	var spare Line
	if err := json.Unmarshal(run("1"), &spare); err != nil {
		t.Fatal(err)
	}
	if !spare.Spare || spare.Console != "" || asked != 1 {
		t.Errorf("spare: %+v, asked %d", spare, asked)
	}
}

func slowPlace(d time.Duration) { time.Sleep(d) }

func TestLineOfASlowCall(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(EnvSwitch, "1")
	t.Setenv(EnvDir, dir)
	t.Cleanup(func() { current.Store(nil) })

	Begin("filedo", "test", []string{"copy", `C:\private\name.txt`, "--json"}, known)
	ended := Start("operation")
	slowPlace(150 * time.Millisecond)
	ended()
	Finish(11)
	Finish(0) // the second one writes nothing

	files, _ := filepath.Glob(filepath.Join(dir, "*.jsonl"))
	if len(files) != 1 {
		t.Fatalf("files: %v", files)
	}
	data, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(data), "\n") != 1 || strings.Contains(string(data), "private") {
		t.Fatalf("line: %s", data)
	}
	var l Line
	if err := json.Unmarshal(data, &l); err != nil {
		t.Fatal(err)
	}
	if l.Exit != 11 || l.Verb != "copy" || l.Stages["operation"].Ms < 140 || l.Samples == 0 {
		t.Errorf("line: %+v", l)
	}
	if l.Ms < l.Stages["operation"].Ms {
		t.Errorf("the call took %v ms, less than its stage", l.Ms)
	}
}

// FILEDO_STATE_DIR of a host does not move the lines (FILEDO-1645).
func TestStateDirDoesNotMoveTheFolder(t *testing.T) {
	local := t.TempDir()
	t.Setenv("LOCALAPPDATA", local)
	t.Setenv("FILEDO_STATE_DIR", t.TempDir())
	t.Setenv(EnvDir, "")
	dir, err := Folder()
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(local, "FileDO", "callstat"); dir != want {
		t.Fatalf("Folder() = %q, want %q", dir, want)
	}
}

func TestOffWritesNothing(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "never")
	t.Setenv(EnvSwitch, "0")
	t.Setenv(EnvDir, dir)
	Begin("filedo", "test", []string{"list"}, known)
	Start("operation")()
	Finish(0)
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("the folder exists: %v", err)
	}
}

func TestAppendRemovesOldDays(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	old := filepath.Join(dir, "calls-"+now.AddDate(0, 0, -keepDays-1).Format("20060102")+".jsonl")
	kept := filepath.Join(dir, "calls-"+now.AddDate(0, 0, -keepDays).Format("20060102")+".jsonl")
	for _, f := range []string{old, kept} {
		if err := os.WriteFile(f, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := Append(dir, now, map[string]int{"v": 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Error("the old day is still there")
	}
	if _, err := os.Stat(kept); err != nil {
		t.Error("a kept day is gone")
	}
}

// A full day takes no more lines, and a new day makes room among the old ones.
func TestTheLimitsOfADayAndOfTheFolder(t *testing.T) {
	day, folder := dayLimit, folderLimit
	defer func() { dayLimit, folderLimit = day, folder }()
	dayLimit, folderLimit = 100, 250
	dir := t.TempDir()
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.Local)
	path := func(back int) string {
		return filepath.Join(dir, "calls-"+now.AddDate(0, 0, -back).Format("20060102")+".jsonl")
	}
	for back := 1; back <= 4; back++ {
		if err := os.WriteFile(path(back), make([]byte, 110), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 20; i++ {
		if err := Append(dir, now, "ten bytes."); err != nil {
			t.Fatal(err)
		}
	}
	st, err := os.Stat(path(0))
	if err != nil {
		t.Fatal(err)
	}
	if st.Size() <= 100 || st.Size() > 113 {
		t.Errorf("the full day holds %d bytes", st.Size())
	}
	for back, kept := range map[int]bool{1: true, 2: true, 3: false, 4: false} {
		if _, err := os.Stat(path(back)); (err == nil) != kept {
			t.Errorf("the file of %d days ago: %v, kept is %v", back, err, kept)
		}
	}
}

func TestParentIsTheParentProcess(t *testing.T) {
	if got, want := parent(), os.Getppid(); got != want {
		t.Errorf("parent() = %d, want %d", got, want)
	}
}

func TestFastRoutineCallPrunesZeroStages(t *testing.T) {
	dir := t.TempDir()
	realConsoleKind := consoleKind
	consoleKind = func() string { return "none" }
	t.Setenv(EnvSwitch, "1")
	t.Setenv(EnvDir, dir)
	t.Setenv(EnvSample, "")
	t.Cleanup(func() {
		consoleKind = realConsoleKind
		current.Store(nil)
	})

	sampler := StartSampler()
	now := time.Now()
	r := &recorder{
		begun:   now,
		created: now,
		args:    []string{"list", `C:\private\secret.txt`, "--json"},
		known:   known,
		sampler: sampler,
		stages: map[string]Stage{
			"early":     {N: 1, Ms: 0},
			"flags":     {N: 1, Ms: 0, Max: 0},
			"operation": {N: 1, Ms: 1.5, Max: 1.5},
		},
		line: Line{
			V: 1, T: now, Program: "filedo", Version: "test", PID: os.Getpid(),
		},
	}
	current.Store(r)
	Finish(0)

	files, _ := filepath.Glob(filepath.Join(dir, "*.jsonl"))
	if len(files) != 1 {
		t.Fatalf("files: %v", files)
	}
	data, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "private") || strings.Contains(string(data), "secret") {
		t.Fatalf("privacy leak in line: %s", data)
	}
	var l Line
	if err := json.Unmarshal(data, &l); err != nil {
		t.Fatal(err)
	}
	if _, ok := l.Stages["early"]; ok {
		t.Errorf("expected zero-ms stage 'early' pruned (ms=%v samples=%d hot=%d): %+v", l.Ms, l.Samples, len(l.Hot), l.Stages)
	}
	if _, ok := l.Stages["flags"]; ok {
		t.Errorf("expected zero-ms stage 'flags' pruned (ms=%v samples=%d hot=%d): %+v", l.Ms, l.Samples, len(l.Hot), l.Stages)
	}
	if _, ok := l.Stages["operation"]; !ok {
		t.Errorf("expected non-zero stage 'operation' preserved (ms=%v samples=%d hot=%d): %+v", l.Ms, l.Samples, len(l.Hot), l.Stages)
	}
}

func TestSlowNonZeroAndSampledCallsStayVerbatim(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(EnvSwitch, "1")
	t.Setenv(EnvDir, dir)
	t.Cleanup(func() { current.Store(nil) })

	readLast := func() Line {
		t.Helper()
		files, _ := filepath.Glob(filepath.Join(dir, "*.jsonl"))
		if len(files) != 1 {
			t.Fatalf("files: %v", files)
		}
		data, err := os.ReadFile(files[0])
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(strings.TrimSpace(string(data)), "\n")
		var l Line
		if err := json.Unmarshal([]byte(lines[len(lines)-1]), &l); err != nil {
			t.Fatal(err)
		}
		return l
	}

	makeRec := func(age time.Duration) *recorder {
		now := time.Now()
		return &recorder{
			begun:   now.Add(-age),
			created: now.Add(-age),
			args:    []string{"list", "--json"},
			known:   known,
			stages: map[string]Stage{
				"early":     {N: 1, Ms: 0},
				"operation": {N: 1, Ms: 0.5, Max: 0.5},
			},
			line: Line{V: 1, T: now, Program: "filedo", Version: "test", PID: os.Getpid()},
		}
	}

	// Non-zero exit keeps zero-ms stages.
	r1 := makeRec(0)
	r1.sampler = StartSampler()
	current.Store(r1)
	Finish(11)
	if l := readLast(); l.Exit != 11 || l.Stages["early"].N != 1 {
		t.Errorf("non-zero call pruned zero-ms stage: %+v", l)
	}

	// Slow call (>= 10 ms) keeps zero-ms stages.
	r2 := makeRec(25 * time.Millisecond)
	r2.sampler = StartSampler()
	current.Store(r2)
	Finish(0)
	if l := readLast(); l.Ms < 10 || l.Stages["early"].N != 1 {
		t.Errorf("slow call pruned zero-ms stage: %+v", l)
	}

	// Sampled fast call keeps zero-ms stages and samples.
	r3 := makeRec(0)
	r3.line.Hot = []Hot{{At: "main.x", N: 1}}
	r3.sampler = StartSampler()
	r3.sampler.seen["main.x"] = 1
	r3.sampler.samples = 1
	current.Store(r3)
	Finish(0)
	if l := readLast(); l.Samples == 0 || len(l.Hot) == 0 || l.Stages["early"].N != 1 {
		t.Errorf("sampled call pruned zero-ms stage or samples: %+v", l)
	}
}

func TestSegmentRotationAndCompressionBudget(t *testing.T) {
	seg, day, folder := segmentLimit, dayLimit, folderLimit
	defer func() { segmentLimit, dayLimit, folderLimit = seg, day, folder }()
	segmentLimit, dayLimit, folderLimit = 64<<10, 2<<30, 6<<30

	dir := t.TempDir()
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.Local)
	const n = 700
	for i := range n {
		l := Line{
			V: 1, T: now.Add(time.Duration(i) * time.Millisecond),
			Program: "filedo", Version: "2612250211", PID: 1000 + (i % 50), Parent: 500,
			Verb: "read-text", Options: []string{"--head", "--only", "nohist", "--json", "--stop-file"},
			Exit: 0, StartMs: 0.5, Ms: 3.6 + float64(i%5), OwnMs: 0.8,
			Stages: map[string]Stage{
				"operation":       {N: 1, Ms: 1.1, Max: 1.1},
				"reconcile-cards": {N: 1, Ms: 0.5, Max: 0.5},
				"reconcile-undo":  {N: 1, Ms: 0.5, Max: 0.5},
			},
			Process: Usage{Reads: 6, ReadBytes: 40081, Writes: 1, WriteBytes: 2858, OtherOps: 117, PeakMB: 18.6, Faults: 4900},
		}
		if err := Append(dir, now, l); err != nil {
			t.Fatal(err)
		}
	}

	gzFiles, err := filepath.Glob(filepath.Join(dir, "calls-20261226.*.jsonl.gz"))
	if err != nil {
		t.Fatal(err)
	}
	if len(gzFiles) < 2 {
		t.Fatalf("expected >= 2 rotated .gz segments, got %v", gzFiles)
	}
	var totalBytes int64
	gotLines := 0
	for _, gzf := range gzFiles {
		st, err := os.Stat(gzf)
		if err != nil {
			t.Fatal(err)
		}
		totalBytes += st.Size()
		f, err := os.Open(gzf)
		if err != nil {
			t.Fatal(err)
		}
		gr, err := gzip.NewReader(f)
		if err != nil {
			_ = f.Close()
			t.Fatal(err)
		}
		sc := bufio.NewScanner(gr)
		for sc.Scan() {
			var l Line
			if err := json.Unmarshal(sc.Bytes(), &l); err != nil {
				_ = gr.Close()
				_ = f.Close()
				t.Fatalf("bad JSON in %s: %v", gzf, err)
			}
			gotLines++
		}
		_ = gr.Close()
		_ = f.Close()
	}
	activePath := filepath.Join(dir, "calls-20261226.jsonl")
	activeData, err := os.ReadFile(activePath)
	if err != nil {
		t.Fatal(err)
	}
	totalBytes += int64(len(activeData))
	for _, row := range strings.Split(strings.TrimSpace(string(activeData)), "\n") {
		if row == "" {
			continue
		}
		var l Line
		if err := json.Unmarshal([]byte(row), &l); err != nil {
			t.Fatalf("bad JSON in active file: %v", err)
		}
		gotLines++
	}
	if gotLines != n {
		t.Fatalf("round-trip line count = %d, want %d", gotLines, n)
	}
	// Verify compressed segment bytes/call project 5M calls/day comfortably under 2 GiB (< 1 GiB).
	var gzBytes int64
	for _, gzf := range gzFiles {
		st, _ := os.Stat(gzf)
		gzBytes += st.Size()
	}
	gzLines := gotLines - strings.Count(string(activeData), "\n")
	projected := float64(gzBytes) / float64(gzLines) * 5_000_000
	if projected >= float64(1<<30) {
		t.Errorf("projected 5M calls/day = %.0f bytes (>= 1 GiB), gzBytes=%d gzLines=%d", projected, gzBytes, gzLines)
	}
	t.Logf("segments=%d gzBytes=%d gzLines=%d totalBytes=%d projected5M=%.1f MiB", len(gzFiles), gzBytes, gzLines, totalBytes, projected/(1<<20))
}

func TestDayLimitAndFolderLimitWithRotatedSegments(t *testing.T) {
	seg, day, folder := segmentLimit, dayLimit, folderLimit
	defer func() { segmentLimit, dayLimit, folderLimit = seg, day, folder }()
	segmentLimit, dayLimit, folderLimit = 4<<10, 8<<10, 10<<10

	dir := t.TempDir()
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.Local)
	// Seed prior days' gzipped segments exceeding folderLimit (3 x 4 KiB = 12 KiB > 10 KiB).
	for back, size := range map[int]int{1: 4 << 10, 2: 4 << 10, 3: 4 << 10} {
		p := filepath.Join(dir, "calls-"+now.AddDate(0, 0, -back).Format("20060102")+".0001.jsonl.gz")
		if err := os.WriteFile(p, make([]byte, size), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// Seed one segment older than keepDays.
	veryOld := filepath.Join(dir, "calls-"+now.AddDate(0, 0, -keepDays-1).Format("20060102")+".0001.jsonl.gz")
	if err := os.WriteFile(veryOld, make([]byte, 100), 0o600); err != nil {
		t.Fatal(err)
	}

	payload := strings.Repeat("x", 200)
	for range 120 {
		if err := Append(dir, now, payload); err != nil {
			t.Fatal(err)
		}
	}

	// Verify tidy dropped veryOld and day-3 (to stay within folderLimit), keeping day-1 and day-2.
	if _, err := os.Stat(veryOld); !os.IsNotExist(err) {
		t.Errorf("very old gz segment was not removed")
	}
	for back, kept := range map[int]bool{1: true, 2: true, 3: false} {
		p := filepath.Join(dir, "calls-"+now.AddDate(0, 0, -back).Format("20060102")+".0001.jsonl.gz")
		if _, err := os.Stat(p); (err == nil) != kept {
			t.Errorf("day -%d exists=%v, want %v", back, err == nil, kept)
		}
	}

	// Verify dayLimit caps archived + active bytes.
	total := dayArchivedBytes(dir, now.Format("20060102"))
	if st, err := os.Stat(filepath.Join(dir, "calls-"+now.Format("20060102")+".jsonl")); err == nil {
		total += st.Size()
	}
	if total == 0 || total > dayLimit+int64(len(payload)+64) {
		t.Errorf("today total=%d outside expected cap around dayLimit=%d", total, dayLimit)
	}
}

func TestOrphanRotRecovery(t *testing.T) {
	seg, day := segmentLimit, dayLimit
	defer func() { segmentLimit, dayLimit = seg, day }()
	segmentLimit, dayLimit = 1024, 1<<20

	dir := t.TempDir()
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.Local)
	dayStr := now.Format("20060102")
	rotPath := filepath.Join(dir, "calls-"+dayStr+".0001.jsonl.rot")
	tmpPath := filepath.Join(dir, "calls-"+dayStr+".0001.jsonl.gz.tmp")
	gzPath := filepath.Join(dir, "calls-"+dayStr+".0001.jsonl.gz")
	if err := os.WriteFile(rotPath, []byte(`{"v":1,"verb":"list","ms":1}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tmpPath, []byte("partial"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Make active file >= segmentLimit to trigger maybeRotate and orphan recovery.
	activePath := filepath.Join(dir, "calls-"+dayStr+".jsonl")
	if err := os.WriteFile(activePath, []byte(strings.Repeat(`{"v":1,"verb":"list","ms":2}`+"\n", 50)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Append(dir, now, map[string]any{"v": 1, "verb": "list", "ms": 3}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(rotPath); !os.IsNotExist(err) {
		t.Errorf("orphan .rot still exists: %v", err)
	}
	if _, err := os.Stat(tmpPath); !os.IsNotExist(err) {
		t.Errorf("stale .gz.tmp still exists: %v", err)
	}
	f, err := os.Open(gzPath)
	if err != nil {
		t.Fatalf("recovered .gz missing: %v", err)
	}
	defer f.Close()
	gr, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	defer gr.Close()
	sc := bufio.NewScanner(gr)
	if !sc.Scan() || !strings.Contains(sc.Text(), `"verb":"list"`) {
		t.Errorf("unexpected recovered content: %q (err=%v)", sc.Text(), sc.Err())
	}
}

func TestReasonWordRecordedAndSanitized(t *testing.T) {
	t.Cleanup(func() { current.Store(nil) })
	catalog := func(w string) bool {
		return slices.Contains([]string{"read-text", "target-missing", "container-insufficient-space", "already_exists"}, w)
	}
	run := func(reason string, exit int) (Line, string) {
		dir := t.TempDir()
		t.Setenv(EnvSwitch, "1")
		t.Setenv(EnvDir, dir)
		current.Store(nil)
		Begin("filedo", "test", []string{"read-text", `C:\private\secret.txt`}, catalog)
		SetReason(reason)
		Finish(exit)
		files, _ := filepath.Glob(filepath.Join(dir, "*.jsonl"))
		if len(files) != 1 {
			t.Fatalf("expected 1 jsonl file, got %v", files)
		}
		raw, err := os.ReadFile(files[0])
		if err != nil {
			t.Fatal(err)
		}
		var l Line
		if err := json.Unmarshal(raw, &l); err != nil {
			t.Fatal(err)
		}
		return l, string(raw)
	}

	// Known catalog reason is written on non-zero exit.
	for _, want := range []string{"target-missing", "container-insufficient-space", "already_exists"} {
		l, raw := run(want, 11)
		if l.Reason != want || !strings.Contains(raw, `"reason":"`+want+`"`) {
			t.Errorf("reason=%q exit=11: got %+v raw=%s", want, l, raw)
		}
	}

	// Omitted on exit 0 even when SetReason was called.
	l, raw := run("target-missing", 0)
	if l.Reason != "" || strings.Contains(raw, `"reason"`) {
		t.Errorf("exit 0 must omit reason: got %+v raw=%s", l, raw)
	}

	// Unknown words, paths, and free text are rejected.
	for _, bad := range []string{`C:\private\secret.txt`, "not-in-catalog", "has space", "UPPER", "a", ""} {
		l, raw := run(bad, 11)
		if l.Reason != "" || strings.Contains(raw, `"reason"`) || strings.Contains(raw, "secret") {
			t.Errorf("bad reason %q must be ignored: got %+v raw=%s", bad, l, raw)
		}
	}
}
