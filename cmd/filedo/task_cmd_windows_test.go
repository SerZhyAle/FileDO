package main

import (
	"slices"
	"strings"
	"testing"
)

func int64Ptr(v int64) *int64 { return &v }

func resetTaskTestRun(t *testing.T) {
	t.Helper()
	prevJSON := jsonOutputMode
	jsonOutputMode = true
	t.Cleanup(func() {
		jsonOutputMode = prevJSON
		currentRun.mu.Lock()
		currentRun.begun = false
		currentRun.data = nil
		currentRun.numbers = nil
		currentRun.artifacts = nil
		currentRun.mu.Unlock()
	})
	currentRun.mu.Lock()
	currentRun.begun = false
	currentRun.data = nil
	currentRun.numbers = nil
	currentRun.artifacts = nil
	currentRun.mu.Unlock()
}

func TestTaskDetailsLines(t *testing.T) {
	cases := []struct {
		name     string
		task     taskDetails
		wantLine string
		noRun    bool
	}{
		{
			name: "never run reports never and hex result code",
			task: taskDetails{
				queryTask: queryTask{
					Path:       `\filedo-1726-show-probe`,
					Name:       "filedo-1726-show-probe",
					State:      "ready",
					Enabled:    true,
					LastResult: int64Ptr(267011),
					ResultCode: "0x00041303",
				},
			},
			wantLine: "last run  never result 0x00041303",
		},
		{
			name: "already run keeps timestamp and hex result code",
			task: taskDetails{
				queryTask: queryTask{
					Path:       `\filedo-1726-show-probe`,
					Name:       "filedo-1726-show-probe",
					State:      "ready",
					Enabled:    true,
					LastRunAt:  "2026-12-27T03:30:00Z",
					LastResult: int64Ptr(0),
					ResultCode: "0x00000000",
				},
			},
			wantLine: "last run  2026-12-27T03:30:00Z result 0x00000000",
		},
		{
			name: "missing last run and missing result omits line",
			task: taskDetails{
				queryTask: queryTask{
					Path:    `\filedo-1726-show-probe`,
					Name:    "filedo-1726-show-probe",
					State:   "ready",
					Enabled: true,
				},
			},
			noRun: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			lines := tc.task.lines()
			if tc.noRun {
				for _, line := range lines {
					if strings.HasPrefix(line, "last run") {
						t.Fatalf("unexpected last run line %q in %v", line, lines)
					}
				}
				return
			}
			if !slices.Contains(lines, tc.wantLine) {
				t.Fatalf("lines %v do not contain %q", lines, tc.wantLine)
			}
		})
	}
}

func TestTaskDetailsAnswer(t *testing.T) {
	t.Run("never run omits lastRunAt and keeps result code", func(t *testing.T) {
		resetTaskTestRun(t)
		beginRun(runActs, "task show", `\filedo-1726-show-probe`, []string{"task", "show", `\filedo-1726-show-probe`})
		td := taskDetails{
			queryTask: queryTask{
				Path:       `\filedo-1726-show-probe`,
				Name:       "filedo-1726-show-probe",
				State:      "ready",
				Enabled:    true,
				LastResult: int64Ptr(267011),
				ResultCode: "0x00041303",
			},
			Actions:  []taskAction{},
			Triggers: []taskTrigger{},
		}
		td.answer(map[string]any{"undoable": false, "storage": "none", "replaces": false})

		if _, ok := currentRun.data["lastRunAt"]; ok {
			t.Fatalf("expected lastRunAt to be absent, got %v", currentRun.data["lastRunAt"])
		}
		if got := currentRun.data["lastResult"]; got != int64(267011) {
			t.Fatalf("lastResult = %#v, want int64(267011)", got)
		}
		if got := currentRun.data["lastResultCode"]; got != "0x00041303" {
			t.Fatalf("lastResultCode = %#v, want \"0x00041303\"", got)
		}
		if got := currentRun.data["undoable"]; got != false {
			t.Fatalf("undoable = %#v, want false", got)
		}
	})

	t.Run("already run emits lastRunAt and result code", func(t *testing.T) {
		resetTaskTestRun(t)
		beginRun(runActs, "task show", `\filedo-1726-show-probe`, []string{"task", "show", `\filedo-1726-show-probe`})
		td := taskDetails{
			queryTask: queryTask{
				Path:       `\filedo-1726-show-probe`,
				Name:       "filedo-1726-show-probe",
				State:      "ready",
				Enabled:    true,
				LastRunAt:  "2026-12-27T03:30:00Z",
				LastResult: int64Ptr(0),
				ResultCode: "0x00000000",
			},
			Actions:  []taskAction{},
			Triggers: []taskTrigger{},
		}
		td.answer()

		if got := currentRun.data["lastRunAt"]; got != "2026-12-27T03:30:00Z" {
			t.Fatalf("lastRunAt = %#v, want \"2026-12-27T03:30:00Z\"", got)
		}
		if got := currentRun.data["lastResult"]; got != int64(0) {
			t.Fatalf("lastResult = %#v, want int64(0)", got)
		}
		if got := currentRun.data["lastResultCode"]; got != "0x00000000" {
			t.Fatalf("lastResultCode = %#v, want \"0x00000000\"", got)
		}
	})

	t.Run("missing result omits result keys", func(t *testing.T) {
		resetTaskTestRun(t)
		beginRun(runActs, "task show", `\filedo-1726-show-probe`, []string{"task", "show", `\filedo-1726-show-probe`})
		td := taskDetails{
			queryTask: queryTask{
				Path:    `\filedo-1726-show-probe`,
				Name:    "filedo-1726-show-probe",
				State:   "ready",
				Enabled: true,
			},
			Actions:  []taskAction{},
			Triggers: []taskTrigger{},
		}
		td.answer()

		for _, key := range []string{"lastRunAt", "lastResult", "lastResultCode"} {
			if _, ok := currentRun.data[key]; ok {
				t.Fatalf("expected %s to be absent, got %v", key, currentRun.data[key])
			}
		}
	})
}
