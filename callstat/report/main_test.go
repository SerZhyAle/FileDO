package main

import (
	"compress/gzip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestReportCountsTheWantedLines(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// A file of an earlier day is not opened: this one would add a call.
	write("calls-20260101.jsonl", `{"t":"2026-12-24T10:00:00Z","verb":"list","ms":999}`+"\n")
	write("calls-20261224.jsonl", strings.Join([]string{
		`{"t":"2026-12-24T08:00:00Z","version":"1","verb":"list","ms":500}`,
		`{"t":"2026-12-24T10:00:00Z","version":"1","verb":"list","startMs":4,"ms":10,"stages":{"operation":{"n":2,"ms":5,"max":3},"flush.file":{"n":1,"ms":1,"max":1}},"hot":[{"at":"main.x","n":3}]}`,
		`{"t":"2026-12-24T10:00:01Z","version":"2","verb":"list","startMs":4,"ms":30,"exit":11}`,
		`{"t":"2026-12-24T10:00:01Z","version":"2","verb":"copy","startMs":4,"ms":20}`,
		`{"t":"2026-12-24T10:00:02Z","ver`, // the program was writing this one
	}, "\n"))
	run := func(o options) string {
		o.path, o.top = dir, 5
		if o.verb == "" {
			o.verb = "*"
		}
		o.since = time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)
		var out strings.Builder
		if _, err := report(o, &out); err != nil {
			t.Fatal(err)
		}
		return strings.Join(strings.Fields(out.String()), " ")
	}
	all := run(options{})
	for _, want := range []string{"list 2 0.04 10.0 10.0 30.0 0 1", "copy 1 0.02", "process start, unknown 3 12.0", "operation 2 5.0 1.67 5.0 3.0 8.3", "outside every stage 43.0", "3 main.x"} {
		if !strings.Contains(all, want) {
			t.Errorf("no %q in %s", want, all)
		}
	}
	if got := run(options{verb: "LI*", versions: []string{"1", "2"}}); !strings.Contains(got, "list 1 1 0.01") || !strings.Contains(got, "list 2 1 0.03") || strings.Contains(got, "copy") {
		t.Errorf("two builds: %s", got)
	}
	if got := run(options{verb: "move"}); got != "no lines" {
		t.Errorf("an absent verb: %s", got)
	}
}

func TestLongLinesCrossTheBlocks(t *testing.T) {
	name := filepath.Join(t.TempDir(), "x.jsonl")
	one := `{"t":"2026-12-24T10:00:00Z","verb":"list","ms":1,"options":["` + strings.Repeat("o", 1<<20) + `"]}` + "\n"
	if err := os.WriteFile(name, []byte(strings.Repeat(one, 11)), 0o644); err != nil {
		t.Fatal(err)
	}
	n := 0
	if err := read(options{path: name, verb: "*"}, func(*line) { n++ }); err != nil || n != 11 {
		t.Errorf("%d lines of 11, %v", n, err)
	}
}

func TestReportSplitsByLaunchAndConsole(t *testing.T) {
	name := filepath.Join(t.TempDir(), "x.jsonl")
	if err := os.WriteFile(name, []byte(strings.Join([]string{
		`{"t":"2026-12-26T10:00:00Z","verb":"list","startMs":8,"ms":20}`,
		`{"t":"2026-12-26T10:00:00Z","verb":"list","startMs":0.2,"ms":4,"spare":true}`,
		`{"t":"2026-12-26T10:00:00Z","verb":"list","startMs":16,"ms":30,"console":"alone"}`,
		`{"t":"2026-12-26T10:00:00Z","verb":"list","startMs":6,"ms":10,"console":"shared"}`,
	}, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if ok, err := report(options{path: name, verb: "*", top: 9}, &out); err != nil || !ok {
		t.Fatalf("report: %v %v", ok, err)
	}
	got := strings.Join(strings.Fields(out.String()), " ")
	for _, want := range []string{
		"list 4 0.06 10.0 20.0 30.0 0 0 10.0 4.0", // the verb row ends with the real and spare medians
		"process start 2 22.0 11.00",              // real starts only, per real start
		"process start, unknown 1 8.0 8.00",
		"real 2 6.0 10.0", "spare 1 0.2 4.0", "unknown 1 8.0 20.0",
		"alone 1 16.0 30.0", "shared 1 6.0 10.0",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in %s", want, got)
		}
	}
}

func writeGzipFile(t *testing.T, path, content string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	gw := gzip.NewWriter(f)
	if _, err := gw.Write([]byte(content)); err != nil {
		_ = gw.Close()
		_ = f.Close()
		t.Fatal(err)
	}
	if err := gw.Close(); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestReportReadsLegacyAndGzippedSegmentsTogether(t *testing.T) {
	dir := t.TempDir()
	// Earlier day gzipped segment must be ignored.
	writeGzipFile(t, filepath.Join(dir, "calls-20260101.0001.jsonl.gz"),
		`{"t":"2026-12-24T10:00:00Z","verb":"list","ms":999}`+"\n")
	writeGzipFile(t, filepath.Join(dir, "calls-20261224.0001.jsonl.gz"), strings.Join([]string{
		`{"t":"2026-12-24T10:00:00Z","version":"1","verb":"list","startMs":4,"ms":10,"stages":{"operation":{"n":2,"ms":5,"max":3}},"hot":[{"at":"main.x","n":3}]}`,
		`{"t":"2026-12-24T10:00:01Z","version":"1","verb":"copy","startMs":2,"ms":20}`,
	}, "\n")+"\n")
	writeGzipFile(t, filepath.Join(dir, "calls-20261224.0002.jsonl.gz"),
		`{"t":"2026-12-24T10:00:02Z","version":"2","verb":"list","startMs":4,"ms":30,"exit":11}`+"\n")
	if err := os.WriteFile(filepath.Join(dir, "calls-20261224.jsonl"),
		[]byte(`{"t":"2026-12-24T10:00:03Z","version":"2","verb":"list","startMs":4,"ms":5}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var out strings.Builder
	ok, err := report(options{
		path:  dir,
		verb:  "*",
		top:   5,
		since: time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC),
	}, &out)
	if err != nil || !ok {
		t.Fatalf("report failed: ok=%v err=%v", ok, err)
	}
	got := strings.Join(strings.Fields(out.String()), " ")
	for _, want := range []string{"list 3 0.04 10.0 10.0 30.0 0 1", "copy 1 0.02", "3 main.x"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %s", want, got)
		}
	}
}

func TestReportSingleGzipFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "calls-20261224.0001.jsonl.gz")
	writeGzipFile(t, path, strings.Join([]string{
		`{"t":"2026-12-24T10:00:00Z","version":"1","verb":"hash","startMs":1,"ms":15}`,
		`{"t":"2026-12-24T10:00:01Z","version":"1","verb":"hash","startMs":1,"ms":25}`,
	}, "\n")+"\n")
	var out strings.Builder
	ok, err := report(options{
		path:  path,
		verb:  "*",
		top:   5,
		since: time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC),
	}, &out)
	if err != nil || !ok {
		t.Fatalf("report failed: ok=%v err=%v", ok, err)
	}
	got := strings.Join(strings.Fields(out.String()), " ")
	if !strings.Contains(got, "hash 2 0.04") {
		t.Errorf("unexpected single-gz report output: %s", got)
	}
}

// FILEDO-1682: an answer a resident server gave itself has its own rows and does not
// count as a process start.
func TestReportKeepsInprocRowsApart(t *testing.T) {
	dir := t.TempDir()
	text := strings.Join([]string{
		`{"t":"2026-12-24T10:00:00Z","version":"1","verb":"list","startMs":4,"ms":10}`,
		`{"t":"2026-12-24T10:00:01Z","version":"1","verb":"exists","ms":0.2,"route":"inproc"}`,
		`{"t":"2026-12-24T10:00:02Z","version":"1","verb":"exists","ms":0.4,"route":"inproc"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(dir, "calls-20261224.jsonl"), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if _, err := report(options{path: dir, verb: "*", top: 5, since: time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)}, &out); err != nil {
		t.Fatal(err)
	}
	got := strings.Join(strings.Fields(out.String()), " ")
	for _, want := range []string{"exists (inproc) 2", "process start, unknown 1 4.0"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in %s", want, got)
		}
	}
}

func TestReportMCPTablesAndRouteSeparation(t *testing.T) {
	dir := t.TempDir()
	text := strings.Join([]string{
		`{"t":"2026-12-29T10:00:00Z","version":"1","verb":"exists","ms":0.2,"route":"inproc"}`,
		`{"t":"2026-12-29T10:00:01Z","version":"1","verb":"exists","ms":0.3,"route":"engine"}`,
		`{"t":"2026-12-29T10:00:02Z","version":"1","verb":"exists","ms":0.4,"route":"mcp","tool":"exists","client":"claude-code","clientVersion":"2.1.0","exit":0}`,
		`{"t":"2026-12-29T10:00:03Z","version":"1","verb":"exists","ms":0.5,"route":"mcp","tool":"exists","client":"claude-code","clientVersion":"2.1.0","exit":0}`,
		`{"t":"2026-12-29T10:00:04Z","version":"1","ms":12.0,"route":"mcp","tool":"os_query","action":"ports","client":"codex-cli","clientVersion":"0.9.1","exit":1}`,
		`{"t":"2026-12-29T10:00:05Z","version":"1","ms":3.0,"route":"mcp","tool":"background_run","exit":0}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(dir, "calls-20261229.jsonl"), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	ok, err := report(options{path: dir, verb: "*", top: 1, since: time.Date(2026, 12, 29, 9, 0, 0, 0, time.UTC)}, &out)
	if err != nil || !ok {
		t.Fatalf("report: ok=%v err=%v", ok, err)
	}
	got := strings.Join(strings.Fields(out.String()), " ")
	if strings.Contains(got, "NaN") {
		t.Fatalf("NaN in report output: %s", got)
	}
	for _, want := range []string{
		"mcp function n sum s median p95 max ms fail",
		"exists 2 0.00 0.4 0.4 0.5 0",
		"os_query ports 1 0.01 12.0 12.0 12.0 1",
		"background_run 1 0.00 3.0 3.0 3.0 0",
		"mcp client n sum s median p95 max ms fail",
		"claude-code 2.1.0 2 0.00 0.4 0.4 0.5 0",
		"codex-cli 0.9.1 1 0.01 12.0 12.0 12.0 1",
		"(unknown) 1 0.00 3.0 3.0 3.0 0",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %s", want, got)
		}
	}
	// Verify all three routes are distinct when top is wide enough.
	out.Reset()
	if ok, err := report(options{path: dir, verb: "*", top: 10, since: time.Date(2026, 12, 29, 9, 0, 0, 0, time.UTC)}, &out); err != nil || !ok {
		t.Fatalf("report wide: ok=%v err=%v", ok, err)
	}
	wide := strings.Join(strings.Fields(out.String()), " ")
	for _, want := range []string{"exists (mcp) 2", "exists (engine) 1", "exists (inproc) 1"} {
		if !strings.Contains(wide, want) {
			t.Errorf("missing route row %q in %s", want, wide)
		}
	}
	// Verify -client filter isolates one client.
	out.Reset()
	if ok, err := report(options{path: dir, verb: "*", client: "codex*", top: 10, since: time.Date(2026, 12, 29, 9, 0, 0, 0, time.UTC)}, &out); err != nil || !ok {
		t.Fatalf("report client: ok=%v err=%v", ok, err)
	}
	filtered := strings.Join(strings.Fields(out.String()), " ")
	if !strings.Contains(filtered, "os_query ports 1") || strings.Contains(filtered, "claude-code") || strings.Contains(filtered, "exists (") {
		t.Errorf("client filter mismatch: %s", filtered)
	}
}

func TestReportMCPOnlyHasNoNaN(t *testing.T) {
	dir := t.TempDir()
	text := `{"t":"2026-12-29T10:00:00Z","version":"1","ms":5.0,"route":"mcp","tool":"os_query","action":"help","client":"claude-code","exit":0}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "calls-20261229.jsonl"), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	ok, err := report(options{path: dir, verb: "*", top: 5, since: time.Date(2026, 12, 29, 9, 0, 0, 0, time.UTC)}, &out)
	if err != nil || !ok {
		t.Fatalf("report: ok=%v err=%v", ok, err)
	}
	got := out.String()
	if strings.Contains(got, "NaN") || strings.Contains(got, "Inf") {
		t.Fatalf("bad float in MCP-only output: %s", got)
	}
	if !strings.Contains(got, "mcp function") || !strings.Contains(got, "os_query help") || !strings.Contains(got, "mcp client") {
		t.Fatalf("missing MCP tables in output: %s", got)
	}
}
