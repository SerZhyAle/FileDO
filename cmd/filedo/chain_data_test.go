package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestChain_WithDataCarriesStepData(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	file := filepath.Join(work, "note.txt")
	if err := os.WriteFile(file, []byte("needle here\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	args := []string{"chain",
		"--step", fmt.Sprintf("find-text %q --pattern needle", file),
		"--step", fmt.Sprintf("read-text %q", file),
		"--json"}

	_, plain, code := runJSONDispatch(t, args...)
	if code != 0 || strings.Contains(plain, "needle here") {
		t.Fatalf("without --with-data: code=%d raw=%s", code, plain)
	}
	_, raw, code := runJSONDispatch(t, append(args, "--with-data")...)
	if code != 0 || !strings.Contains(raw, `"matches":[`) || !strings.Contains(raw, `"text":"needle here`) || strings.Contains(raw, chainDataCutKey) {
		t.Fatalf("with --with-data: code=%d raw=%s", code, raw)
	}
}

func TestCapChainData(t *testing.T) {
	var tail []string
	for i := 0; i < 2000; i++ {
		tail = append(tail, fmt.Sprintf("line %04d %s", i, strings.Repeat("x", 100)))
	}
	steps := []batchStepResult{
		{Data: map[string]interface{}{"status": "failed", "tail": tail}},
		{Data: map[string]interface{}{"text": strings.Repeat("ї<\n", 100000)}},
		{Data: map[string]interface{}{"count": 3}},
	}
	if !capChainData(steps) {
		t.Fatal("nothing was cut")
	}
	total := 0
	for _, s := range steps {
		total += chainJSONSize(s.Data)
	}
	if total > maxChainDataBytes+1024 {
		t.Fatalf("data is %d bytes, limit %d", total, maxChainDataBytes)
	}
	kept, _ := steps[0].Data["tail"].([]interface{})
	if len(kept) == 0 || kept[len(kept)-1] != tail[len(tail)-1] || steps[0].Data["status"] != "failed" {
		t.Fatalf("tail must keep its last lines: %d kept", len(kept))
	}
	if text, _ := steps[1].Data["text"].(string); !strings.HasSuffix(text, chainCutMark) || steps[1].Data[chainDataCutKey] != true {
		t.Fatalf("long text must be cut with a mark, got %d bytes", len(text))
	}
	if steps[2].Data[chainDataCutKey] != nil || steps[2].Data["count"] != 3 {
		t.Fatalf("small step changed: %v", steps[2].Data)
	}
}

func TestCapChainDataLimit(t *testing.T) {
	steps := []batchStepResult{
		{Data: map[string]interface{}{"text": strings.Repeat("a", 5000)}},
		{Data: map[string]interface{}{"count": 1}},
	}
	if !capChainDataLimit(steps, 1024) {
		t.Fatal("expected capChainDataLimit to trim oversized step data")
	}
	if steps[0].Data[chainDataCutKey] != true {
		t.Fatalf("expected dataCut=true on trimmed step: %v", steps[0].Data)
	}
	if steps[1].Data["count"] != 1 || steps[1].Data[chainDataCutKey] != nil {
		t.Fatalf("small step unexpectedly changed: %v", steps[1].Data)
	}
}

// `nohist` on a chain or a list covers its steps; without it each step is recorded (FILEDO-1196).
func TestStepsInheritNoHist(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	t.Cleanup(resetRunOutcome)
	line := fmt.Sprintf("list %q", work)
	lst := filepath.Join(work, "steps.lst")
	if err := os.WriteFile(lst, []byte(line+"\n"+line+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	recorded := func(args ...string) int {
		t.Helper()
		resetRunOutcome()
		hl := NewHistoryLogger(append([]string{"filedo"}, args...))
		activeHistoryLogger = hl
		defer func() { activeHistoryLogger = nil }()
		if err := dispatchLine(args, hl, false); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		return len(readTestHistory(t))
	}
	if n := recorded("chain", line, line, "nohist"); n != 0 {
		t.Fatalf("chain with nohist recorded %d steps", n)
	}
	if n := recorded("from", lst, "nohist"); n != 0 {
		t.Fatalf("from with nohist recorded %d steps", n)
	}
	if n := recorded("chain", line, line); n != 2 {
		t.Fatalf("chain without nohist recorded %d steps, want 2", n)
	}
}
