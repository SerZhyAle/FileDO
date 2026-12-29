package engineclient

import (
	"encoding/json"
	"testing"
)

func withCFAMode(t *testing.T, blocks bool) {
	t.Helper()
	old := controlledFolderAccessBlocks
	controlledFolderAccessBlocks = func() bool { return blocks }
	t.Cleanup(func() { controlledFolderAccessBlocks = old })
}

func refusedRun(reason string, exitCode int, numbers map[string]any, undo bool) *RunResult {
	resp := &Response{
		SchemaVersion: 1,
		Status:        "refused",
		Verdict:       VerdictNotProven,
		ExitCode:      exitCode,
		Reason:        reason,
		Numbers:       numbers,
		UndoAvailable: undo,
	}
	res := &RunResult{Verb: "copy", Response: resp, Outcome: resp.OutcomeSummary(), ExitCode: exitCode, Verdict: resp.Verdict}
	res.Decision = ClassifyOutcome(res.Outcome, nil, false)
	return res
}

// E3 with Controlled Folder Access (WINDOWS-FILE-ENGINE 0.3 rule 16).
func TestApplyControlledFolderAccess_E3(t *testing.T) {
	none := map[string]any{"copiedFiles": json.Number("0"), "failedFiles": json.Number("3"), "alreadyThereFiles": json.Number("2")}
	some := map[string]any{"copiedFiles": json.Number("1")}
	cases := []struct {
		name     string
		blocks   bool
		res      *RunResult
		seen     bool
		fallback bool
	}{
		{"permission", true, refusedRun("permission", 12, nil, false), false, true},
		{"access-denied", true, refusedRun("access-denied", 12, none, false), false, true},
		{"target-missing source seen", true, refusedRun("target-missing", 11, nil, false), true, true},
		{"target-missing source not seen", true, refusedRun("target-missing", 11, nil, false), false, false},
		{"permission with a completed item", true, refusedRun("permission", 12, some, false), false, false},
		{"permission with undo", true, refusedRun("permission", 12, nil, true), false, false},
		{"permission without block mode", false, refusedRun("permission", 12, nil, false), true, false},
		{"target-missing without block mode", false, refusedRun("target-missing", 11, nil, false), true, false},
		{"protected-target", true, refusedRun("protected-target", 12, nil, false), true, false},
		{"file-in-use", true, refusedRun("file-in-use", 2, nil, false), true, false},
		{"volume-full", true, refusedRun("volume-full", 13, nil, false), true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withCFAMode(t, tc.blocks)
			res, err := applyControlledFolderAccess(tc.res, nil, tc.seen)
			if res.Decision.AllowFallback != tc.fallback {
				t.Fatalf("got %+v, want AllowFallback=%v", res.Decision, tc.fallback)
			}
			if !tc.fallback {
				if err != nil || !res.Decision.Operational {
					t.Fatalf("operational failure changed: %+v, err=%v", res.Decision, err)
				}
				return
			}
			kind, ok := FallbackKindOf(err)
			if !ok || kind != FallbackBlockedOrQuarantined || res.Decision.Kind != FallbackBlockedOrQuarantined {
				t.Fatalf("kind=%q ok=%v decision=%+v, want BlockedOrQuarantined", kind, ok, res.Decision)
			}
		})
	}
}

func TestApplyControlledFolderAccess_DefectAndStopStay(t *testing.T) {
	withCFAMode(t, true)
	failed := refusedRun("permission", 1, nil, false)
	failed.Verdict = VerdictFailed
	stopped := refusedRun("permission", 16, nil, false)
	stopped.Stopped = true
	for _, res := range []*RunResult{failed, stopped} {
		got, err := applyControlledFolderAccess(res, nil, true)
		if err != nil || got.Decision.AllowFallback {
			t.Fatalf("got %+v, err=%v, want no fallback", got.Decision, err)
		}
	}
}
