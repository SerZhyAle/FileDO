//go:build windows

package main

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"filedo/callstat"
	"filedo/servwire"

	"golang.org/x/sys/windows"
)

// FILEDO-1727: with the statistics on, a short question returns and gives its
// place back. More questions than the pipe has slots go through one handler.
func TestMeasuredReleasesShortQuestion(t *testing.T) {
	t.Setenv(callstat.EnvSample, "60000") // every question ends before the sampler starts
	// The line is written after the answer, so the folder is removed without a verdict.
	data, err := os.MkdirTemp("", "callstat")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(data) })
	stats := &callStats{data: data}
	stats.on.Store(true)
	handle := stats.measured(func(context.Context, *servwire.Request, windows.Token) *servwire.Answer {
		return &servwire.Answer{OK: true}
	})

	done := make(chan struct{})
	go func() {
		for range 16 {
			handle(context.Background(), &servwire.Request{Op: "status"}, 0)
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatalf("a short question never returned; %d still counted as running", stats.running.Load())
	}
	if n := stats.running.Load(); n != 0 {
		t.Fatalf("%d questions still counted as running", n)
	}
}

// FILEDO-1684: the service line carries waitMs, queryMs and records as additive
// members; a line without them stays as it was, and an old reader ignores them.
func TestAnswerLineTimingMembers(t *testing.T) {
	ctx, timing := withTiming(context.Background())
	if got := timingOf(ctx); got != timing {
		t.Fatal("timingOf does not return the timing carried by the context")
	}
	if timingOf(context.Background()) != nil {
		t.Fatal("a context without a timing returned one")
	}

	plain, err := json.Marshal(answerLine{V: 1, Op: "status"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(plain), "waitMs") || strings.Contains(string(plain), "queryMs") || strings.Contains(string(plain), "records") {
		t.Fatalf("an unmeasured line carries timing members: %s", plain)
	}

	w, q, r := 1.5, 2.5, int64(7)
	timed, err := json.Marshal(answerLine{V: 1, Op: "list", WaitMs: &w, QueryMs: &q, Records: &r})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"waitMs":1.5`, `"queryMs":2.5`, `"records":7`} {
		if !strings.Contains(string(timed), want) {
			t.Fatalf("timed line lacks %s: %s", want, timed)
		}
	}

	var old struct {
		V  int     `json:"v"`
		Op string  `json:"op"`
		Ms float64 `json:"ms"`
	}
	if err := json.Unmarshal(timed, &old); err != nil {
		t.Fatalf("an old reader fails on the new line: %v", err)
	}
	if old.V != 1 || old.Op != "list" {
		t.Fatalf("an old reader reads the line wrongly: %+v", old)
	}
}
