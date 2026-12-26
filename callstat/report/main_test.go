package main

import (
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
	for _, want := range []string{"list 2 0.04 10.0 10.0 30.0 0 1", "copy 1 0.02", "process start 3 12.0", "operation 2 5.0 1.67 5.0 3.0 8.3", "outside every stage 43.0", "3 main.x"} {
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
