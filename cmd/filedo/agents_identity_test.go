package main

import (
	"errors"
	"strings"
	"testing"
)

func mapGetenv(values map[string]string) func(string) string {
	return func(k string) string { return values[k] }
}

func TestAgentIdentity_PrecedenceExplicitOverEnvOverWalkOverPID(t *testing.T) {
	cfg := agentsConfig{IDEnv: []string{"AGENT_PRIMARY", "AGENT_SECONDARY"}}
	ancestors := func() ([]agentAncestorProcess, error) {
		return []agentAncestorProcess{
			{PID: 200, Name: "pwsh.exe", StartTicks: 100},
			{PID: 100, Name: "editor-host.exe", StartTicks: 999},
		}, nil
	}

	got := resolveCallerIdentity(cfg, agentIdentityOptions{
		ExplicitAgentID: "  explicit-1  ",
		Getenv:          mapGetenv(map[string]string{"AGENT_PRIMARY": "env-1"}),
		SelfPID:         4242,
		Ancestors:       ancestors,
	})
	if got.ID != "explicit-1" || got.Source != "explicit" || got.HostWalk != "not-reached" {
		t.Fatalf("explicit precedence failed: %+v", got)
	}

	got = resolveCallerIdentity(cfg, agentIdentityOptions{
		Getenv:    mapGetenv(map[string]string{"AGENT_PRIMARY": "env-1"}),
		SelfPID:   4242,
		Ancestors: ancestors,
	})
	if got.ID != "env-1" || got.Source != "env:AGENT_PRIMARY" || got.HostWalk != "not-reached" {
		t.Fatalf("env precedence failed: %+v", got)
	}

	got = resolveCallerIdentity(cfg, agentIdentityOptions{
		Getenv:    mapGetenv(nil),
		SelfPID:   4242,
		Ancestors: ancestors,
	})
	if got.ID != "host-editor-host-100-999" || got.Source != "host-walk" || got.HostWalk != "resolved" || got.Program != "editor-host" {
		t.Fatalf("walk precedence failed: %+v", got)
	}

	got = resolveCallerIdentity(cfg, agentIdentityOptions{
		Getenv:  mapGetenv(nil),
		SelfPID: 4242,
		Ancestors: func() ([]agentAncestorProcess, error) {
			return nil, errors.New("boom")
		},
	})
	if got.ID != "pid-4242" || got.Source != "pid" || got.HostWalk != "walk-error" || got.Program != "unknown" {
		t.Fatalf("pid fallback failed: %+v", got)
	}
}

func TestAgentIdentity_OrderedIDEnvAndProjectTicketEnv(t *testing.T) {
	cfg := agentsConfig{
		IDEnv:      []string{"FIRST_ID", "SECOND_ID"},
		ProjectEnv: "PROJ_VAR",
		TicketEnv:  "TICK_VAR",
	}
	got := resolveCallerIdentity(cfg, agentIdentityOptions{
		Getenv: mapGetenv(map[string]string{
			"FIRST_ID":  "   ",
			"SECOND_ID": "second-session",
			"PROJ_VAR":  "alpha",
			"TICK_VAR":  "DEMO-12",
		}),
		SelfPID: 100,
	})
	if got.ID != "second-session" || got.Source != "env:SECOND_ID" {
		t.Fatalf("expected SECOND_ID, got %+v", got)
	}
	if got.Project != "alpha" || got.Ticket != "DEMO-12" {
		t.Fatalf("expected project/ticket from env, got %+v", got)
	}

	// Control characters in explicit id are ignored so env/walk/pid take over safely.
	gotCtrl := resolveCallerIdentity(cfg, agentIdentityOptions{
		ExplicitAgentID: "bad\nid",
		Getenv:          mapGetenv(map[string]string{"SECOND_ID": "clean-id"}),
		SelfPID:         100,
	})
	if gotCtrl.ID != "clean-id" || gotCtrl.Source != "env:SECOND_ID" {
		t.Fatalf("expected control-char explicit id to be ignored, got %+v", gotCtrl)
	}
}

func TestAgentIdentity_AncestorWalkSkipsShellsAndStopsBelowSystem(t *testing.T) {
	cases := []struct {
		name      string
		ancestors []agentAncestorProcess
		wantIdx   int
		wantOut   string
		wantID    string
	}{
		{
			name: "direct host after shells",
			ancestors: []agentAncestorProcess{
				{PID: 10, Name: "cmd.exe", StartTicks: 1},
				{PID: 20, Name: "node.exe", StartTicks: 2},
				{PID: 30, Name: "Code - Insiders.exe", StartTicks: 333},
			},
			wantIdx: 2,
			wantOut: "resolved",
			wantID:  "host-code-insiders-30-333",
		},
		{
			name: "adopted below explorer",
			ancestors: []agentAncestorProcess{
				{PID: 11, Name: "pwsh.exe", StartTicks: 111},
				{PID: 12, Name: "explorer.exe", StartTicks: 222},
			},
			wantIdx: 0,
			wantOut: "adopted-below-explorer",
			wantID:  "host-pwsh-11-111",
		},
		{
			name: "no host directly below explorer",
			ancestors: []agentAncestorProcess{
				{PID: 12, Name: "explorer.exe", StartTicks: 222},
			},
			wantIdx: -1,
			wantOut: "no-host-below-explorer",
		},
		{
			name: "trail lost after pass-through shells",
			ancestors: []agentAncestorProcess{
				{PID: 10, Name: "bash.exe", StartTicks: 1},
				{PID: 11, Name: "python3.exe", StartTicks: 2},
			},
			wantIdx: -1,
			wantOut: "no-host-trail-lost",
		},
		{
			name: "depth bound reached",
			ancestors: func() []agentAncestorProcess {
				out := make([]agentAncestorProcess, agentHostWalkMaxDepth)
				for i := range out {
					out[i] = agentAncestorProcess{PID: uint32(i + 1), Name: "pwsh.exe", StartTicks: int64(i + 10)}
				}
				return out
			}(),
			wantIdx: -1,
			wantOut: "no-host-depth",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			idx, out := resolveAgentHostWalk(tc.ancestors)
			if idx != tc.wantIdx || out != tc.wantOut {
				t.Fatalf("resolveAgentHostWalk() = (%d, %q), want (%d, %q)", idx, out, tc.wantIdx, tc.wantOut)
			}
			if tc.wantID != "" {
				if gotID := formatAgentHostIdentityID(tc.ancestors[idx]); gotID != tc.wantID {
					t.Fatalf("formatAgentHostIdentityID() = %q, want %q", gotID, tc.wantID)
				}
			}
		})
	}
}

func TestAgentIdentity_MCPClientInfoEnrichment(t *testing.T) {
	cfg := defaultAgentsConfig("")
	got := resolveCallerIdentity(cfg, agentIdentityOptions{
		Getenv:  mapGetenv(nil),
		SelfPID: 777,
		Ancestors: func() ([]agentAncestorProcess, error) {
			return []agentAncestorProcess{{PID: 55, Name: "runner-app.exe", StartTicks: 888}}, nil
		},
		ClientInfo: &agentMCPClientInfo{Name: "mcp-client-x", Version: "1.2.3"},
	})
	if got.ID != "host-runner-app-55-888" || got.Program != "mcp-client-x" || got.ClientName != "mcp-client-x" || got.ClientVersion != "1.2.3" {
		t.Fatalf("unexpected MCP clientInfo enrichment: %+v", got)
	}

	// Explicit program still wins over clientInfo.
	got2 := resolveCallerIdentity(cfg, agentIdentityOptions{
		ExplicitAgentID: "a-1",
		ExplicitProgram: "override-prog",
		ClientInfo:      &agentMCPClientInfo{Name: "mcp-client-x", Version: "1.2.3"},
	})
	if got2.Program != "override-prog" || got2.ClientName != "mcp-client-x" {
		t.Fatalf("unexpected explicit program precedence: %+v", got2)
	}
}

func TestAgentIdentity_LiveWindowsAncestorWalk(t *testing.T) {
	cfg := defaultAgentsConfig("")
	got := resolveCallerIdentity(cfg, agentIdentityOptions{
		Getenv: mapGetenv(nil),
	})
	if got.ID == "" {
		t.Fatalf("expected non-empty ID from live walk: %+v", got)
	}
	if got.Source != "host-walk" && got.Source != "pid" {
		t.Fatalf("unexpected source %q from live walk: %+v", got.Source, got)
	}
	if got.Source == "host-walk" && !strings.HasPrefix(got.ID, "host-") {
		t.Fatalf("host-walk ID must start with host-, got %q", got.ID)
	}
	if got.Source == "pid" && !strings.HasPrefix(got.ID, "pid-") {
		t.Fatalf("pid fallback ID must start with pid-, got %q", got.ID)
	}
}
