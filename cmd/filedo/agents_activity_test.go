package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeProgressFile(t *testing.T, rootDir, name string, payload any) string {
	t.Helper()
	progressDir := filepath.Join(rootDir, "progress")
	if err := os.MkdirAll(progressDir, 0o700); err != nil {
		t.Fatal(err)
	}
	full := filepath.Join(progressDir, name)
	data, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return full
}

func progressName(at time.Time, kind, safeAgent, hex4 string) string {
	ms := at.UTC().Nanosecond() / 1_000_000
	return at.UTC().Format("20060102T150405") +
		string([]byte{byte('0' + (ms/100)%10), byte('0' + (ms/10)%10), byte('0' + ms%10)}) +
		"Z_" + kind + "_" + safeAgent + "_" + hex4 + ".json"
}

func TestAgentActivity_NotConfigured(t *testing.T) {
	res := ListAgents(defaultAgentsConfig("cli-settings.json"))
	if res.Status != agentsStatusNotConfigured {
		t.Fatalf("Status = %q, want %q", res.Status, agentsStatusNotConfigured)
	}
	if res.Message == "" {
		t.Fatalf("expected non-empty message for not-configured")
	}
	if len(res.Agents) != 0 {
		t.Fatalf("expected 0 agents, got %d", len(res.Agents))
	}
}

func TestAgentActivity_TwoProjectsAliveAndSilentAndRetention(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	base := t.TempDir()

	// Project alpha via explicit activityRoots.
	alphaRoot := filepath.Join(base, "alpha-activity")
	// Older record for alpha-1 (should lose to newer record).
	alpha1Old := now.Add(-15 * time.Minute)
	writeProgressFile(t, alphaRoot, progressName(alpha1Old, "phase", "alpha-1", "0001"), map[string]any{
		"schema":  1,
		"stream":  "progress",
		"at":      alpha1Old.Format(time.RFC3339Nano),
		"agent":   map[string]any{"id": "alpha-1", "name": "amber-falcon", "runtime": "tool-a"},
		"kind":    "phase",
		"ticket":  "ALP-1",
		"phase":   "01",
		"domains": []string{"core"},
		"note":    "old step",
	})
	alpha1New := now.Add(-5 * time.Minute)
	writeProgressFile(t, alphaRoot, progressName(alpha1New, "check", "alpha-1", "0002"), map[string]any{
		"schema":  1,
		"stream":  "progress",
		"at":      alpha1New.Format(time.RFC3339Nano),
		"agent":   map[string]any{"id": "alpha-1", "name": "amber-falcon", "runtime": "tool-a"},
		"kind":    "check",
		"ticket":  "ALP-1",
		"phase":   "02",
		"domains": []string{"core"},
		"note":    "running checks",
	})
	// Expired record (older than 180m retention) must be excluded.
	alphaOld := now.Add(-200 * time.Minute)
	writeProgressFile(t, alphaRoot, progressName(alphaOld, "note", "alpha-expired", "0003"), map[string]any{
		"schema": 1,
		"stream": "progress",
		"at":     alphaOld.Format(time.RFC3339Nano),
		"agent":  map[string]any{"id": "alpha-expired", "name": "old-owl", "runtime": "tool-a"},
		"kind":   "note",
		"note":   "too old",
	})
	// Corrupt JSON, unknown schema, and .tmp file must be skipped cleanly.
	if err := os.WriteFile(filepath.Join(alphaRoot, "progress", progressName(now, "note", "bad-json", "aaaa")), []byte("{not-json"), 0o600); err != nil {
		t.Fatal(err)
	}
	writeProgressFile(t, alphaRoot, progressName(now, "note", "bad-schema", "bbbb"), map[string]any{
		"schema": 99,
		"stream": "progress",
		"at":     now.Format(time.RFC3339Nano),
		"agent":  map[string]any{"id": "bad-schema"},
		"kind":   "note",
	})
	if err := os.WriteFile(filepath.Join(alphaRoot, "progress", progressName(now, "note", "tmp-agent", "cccc")+".tmp-123"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Project beta via activityRegistry (silent > 45m, nickname resolved from names/).
	betaRepo := filepath.Join(base, "beta-repo")
	betaRoot := filepath.Join(betaRepo, "state", "activity")
	betaNames := filepath.Join(betaRoot, "names")
	if err := os.MkdirAll(betaNames, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(betaNames, "beta-2.json"), []byte(`{"id":"beta-2","name":"brisk-otter"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	beta2At := now.Add(-60 * time.Minute)
	writeProgressFile(t, betaRoot, progressName(beta2At, "wait", "beta-2", "0004"), map[string]any{
		"schema": 1,
		"stream": "progress",
		"at":     beta2At.Format(time.RFC3339Nano),
		"agent":  map[string]any{"id": "beta-2", "runtime": "tool-b"},
		"kind":   "wait",
		"ticket": "BET-9",
		"phase":  "03",
		"note":   "waiting on lock",
	})
	// Dormant repo in registry without subDir yet -> ok with 0 agents.
	dormantRepo := filepath.Join(base, "gamma-repo")
	if err := os.MkdirAll(dormantRepo, 0o700); err != nil {
		t.Fatal(err)
	}

	regPath := filepath.Join(base, "repos.json")
	regData, _ := json.Marshal(map[string]any{
		"repos": []map[string]string{
			{"key": "beta", "path": betaRepo},
			{"key": "gamma", "path": dormantRepo},
		},
	})
	if err := os.WriteFile(regPath, regData, 0o600); err != nil {
		t.Fatal(err)
	}

	cfg := agentsConfig{
		ActivityRoots: []agentActivityRoot{{Project: "alpha", Path: alphaRoot}},
		ActivityRegistry: &agentActivityRegistry{
			Path:   regPath,
			SubDir: "state/activity",
		},
		SilentMinutes:    45,
		RetentionMinutes: 180,
	}

	res := listAgentsAt(cfg, now)
	if res.Status != agentsStatusOK || res.UnknownRoots != 0 {
		t.Fatalf("unexpected status: %+v", res)
	}
	if len(res.Agents) != 2 {
		t.Fatalf("got %d agents, want 2: %+v", len(res.Agents), res.Agents)
	}

	first := res.Agents[0]
	if first.ID != "alpha-1" || first.Project != "alpha" || first.Name != "amber-falcon" || first.Program != "tool-a" ||
		first.Ticket != "ALP-1" || first.Activity.Kind != "check" || first.Activity.Phase != "02" || first.Activity.Note != "running checks" ||
		first.AgeSeconds != 300 || first.AgeMinutes != 5 || first.State != "alive" {
		t.Fatalf("unexpected first agent: %+v", first)
	}

	second := res.Agents[1]
	if second.ID != "beta-2" || second.Project != "beta" || second.Name != "brisk-otter" || second.Program != "tool-b" ||
		second.Ticket != "BET-9" || second.Activity.Kind != "wait" || second.Activity.Phase != "03" || second.Activity.Note != "waiting on lock" ||
		second.AgeSeconds != 3600 || second.AgeMinutes != 60 || second.State != "silent" {
		t.Fatalf("unexpected second agent: %+v", second)
	}
}

func TestAgentActivity_UnreadableRootAndProgressReportsUnknown(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	base := t.TempDir()

	missingRoot := filepath.Join(base, "does-not-exist")
	fileAsProgressRoot := filepath.Join(base, "bad-progress-root")
	if err := os.MkdirAll(fileAsProgressRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fileAsProgressRoot, "progress"), []byte("not-a-dir"), 0o600); err != nil {
		t.Fatal(err)
	}
	missingReg := filepath.Join(base, "missing-registry.json")

	cfg := agentsConfig{
		ActivityRoots: []agentActivityRoot{
			{Project: "missing", Path: missingRoot},
			{Project: "fileprog", Path: fileAsProgressRoot},
		},
		ActivityRegistry: &agentActivityRegistry{
			Path:   missingReg,
			SubDir: "state/activity",
		},
		SilentMinutes:    45,
		RetentionMinutes: 180,
	}

	res := listAgentsAt(cfg, now)
	if res.Status != agentsStatusUnknown {
		t.Fatalf("Status = %q, want %q", res.Status, agentsStatusUnknown)
	}
	if res.UnknownRoots != 3 {
		t.Fatalf("UnknownRoots = %d, want 3 (roots=%+v)", res.UnknownRoots, res.Roots)
	}
	for _, r := range res.Roots {
		if r.Status != agentsStatusUnknown || r.Error == "" {
			t.Fatalf("expected unknown status with error for root %+v", r)
		}
	}
}

func TestAgentActivity_StrictlyReadOnly(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	root := t.TempDir()
	namesDir := filepath.Join(root, "names")
	if err := os.MkdirAll(namesDir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeProgressFile(t, root, progressName(now.Add(-2*time.Minute), "phase", "a1", "1111"), map[string]any{
		"schema": 1,
		"stream": "progress",
		"at":     now.Add(-2 * time.Minute).Format(time.RFC3339Nano),
		"agent":  map[string]any{"id": "a1", "runtime": "tool-a"},
		"kind":   "phase",
		"note":   "active",
	})
	writeProgressFile(t, root, progressName(now.Add(-300*time.Minute), "note", "a2", "2222"), map[string]any{
		"schema": 1,
		"stream": "progress",
		"at":     now.Add(-300 * time.Minute).Format(time.RFC3339Nano),
		"agent":  map[string]any{"id": "a2", "runtime": "tool-a"},
		"kind":   "note",
		"note":   "expired must not be deleted",
	})
	if err := os.WriteFile(filepath.Join(root, "progress", "broken.json.tmp-99"), []byte("partial"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(namesDir, "a1.json"), []byte(`{"id":"a1","name":"quiet-wren"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	snapshotTree := func() map[string]struct {
		data []byte
		mod  time.Time
	} {
		snap := map[string]struct {
			data []byte
			mod  time.Time
		}{}
		err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			data, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(root, p)
			snap[rel] = struct {
				data []byte
				mod  time.Time
			}{data: data, mod: info.ModTime()}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return snap
	}

	before := snapshotTree()
	cfg := agentsConfig{
		ActivityRoots:    []agentActivityRoot{{Project: "alpha", Path: root}},
		SilentMinutes:    45,
		RetentionMinutes: 180,
	}
	res := listAgentsAt(cfg, now)
	if res.Status != agentsStatusOK || len(res.Agents) != 1 {
		t.Fatalf("unexpected result: %+v", res)
	}
	after := snapshotTree()

	if len(before) != len(after) {
		t.Fatalf("file count changed: before=%d after=%d", len(before), len(after))
	}
	for rel, b := range before {
		a, ok := after[rel]
		if !ok {
			t.Fatalf("file disappeared: %s", rel)
		}
		if !bytes.Equal(b.data, a.data) {
			t.Fatalf("file contents modified: %s", rel)
		}
		if !b.mod.Equal(a.mod) {
			t.Fatalf("file modtime modified: %s (before=%v after=%v)", rel, b.mod, a.mod)
		}
	}
}
