//go:build windows

package privops

import (
	"context"
	"strings"
	"testing"
)

type fakeFirewallBackend struct {
	rules       []FirewallStoredRule
	addCalls    int
	removeCalls []string
	listCalls   int
}

func (f *fakeFirewallBackend) List(_ context.Context) ([]FirewallStoredRule, error) {
	f.listCalls++
	out := make([]FirewallStoredRule, len(f.rules))
	copy(out, f.rules)
	return out, nil
}

func (f *fakeFirewallBackend) Add(_ context.Context, rule FirewallStoredRule) error {
	f.addCalls++
	f.rules = append(f.rules, rule)
	return nil
}

func (f *fakeFirewallBackend) Remove(_ context.Context, name string) error {
	f.removeCalls = append(f.removeCalls, name)
	kept := f.rules[:0]
	removed := false
	for _, r := range f.rules {
		if !removed && strings.EqualFold(r.Name, name) {
			removed = true
			continue
		}
		kept = append(kept, r)
	}
	f.rules = kept
	return nil
}

func TestFirewallAddListRemoveOwned(t *testing.T) {
	backend := &fakeFirewallBackend{
		rules: []FirewallStoredRule{
			{
				FirewallRule: FirewallRule{Name: "Core Networking - DNS", Direction: "out", Action: "allow", Protocol: "udp", Group: "Core Networking"},
				Description:  "Windows DNS",
				Enabled:      true,
			},
			{
				FirewallRule: FirewallRule{Name: FirewallRulePrefix + "spoof-no-tag", Direction: "in", Action: "allow", Protocol: "tcp", Group: "OtherApp"},
				Description:  "Not really ours",
				Enabled:      true,
			},
		},
	}
	ctrl := &FirewallController{Backend: backend}
	ctx := context.Background()
	sid := "S-1-5-21-1-2-3-1001"

	added, err := ctrl.Execute(ctx, sid, FirewallRequest{
		Action:     FirewallActionAdd,
		Name:       "web-8080",
		Direction:  "IN",
		RuleAction: "ALLOW",
		Protocol:   "TCP",
		LocalPorts: "8080,8443-8450",
		Program:    `C:\Tools\app.exe`,
		Profile:    "Private",
	})
	if err != nil {
		t.Fatalf("add failed: %v", err)
	}
	if added.Action != FirewallActionAdd || added.Name != FirewallRulePrefix+"web-8080" {
		t.Fatalf("unexpected add result: %+v", added)
	}
	if backend.addCalls != 1 {
		t.Fatalf("expected 1 backend Add call, got %d", backend.addCalls)
	}
	stored := backend.rules[len(backend.rules)-1]
	if stored.Name != FirewallRulePrefix+"web-8080" || stored.Group != FirewallOwnershipTag || stored.Description != FirewallOwnershipTag || !stored.Enabled {
		t.Fatalf("stored rule missing ownership tags: %+v", stored)
	}
	if stored.Direction != "in" || stored.Action != "allow" || stored.Protocol != "tcp" || stored.LocalPorts != "8080,8443-8450" || stored.Profile != "private" {
		t.Fatalf("stored rule fields not normalized: %+v", stored)
	}

	// Duplicate owned rule must fail.
	if _, err := ctrl.Execute(ctx, sid, FirewallRequest{
		Action:     FirewallActionAdd,
		Name:       FirewallRulePrefix + "web-8080",
		Direction:  "in",
		RuleAction: "allow",
		Protocol:   "tcp",
	}); err == nil {
		t.Fatalf("expected duplicate add to fail")
	}

	// Add a second owned rule tagged via Description only (to verify description ownership detection).
	backend.rules = append(backend.rules, FirewallStoredRule{
		FirewallRule: FirewallRule{Name: FirewallRulePrefix + "alpha", Direction: "out", Action: "block", Protocol: "any", Group: ""},
		Description:  "Managed by " + FirewallOwnershipTag,
		Enabled:      true,
	})

	// List must return ONLY FileDO-owned rules (sorted) and exclude Windows + spoofed rules.
	listed, err := ctrl.Execute(ctx, sid, FirewallRequest{Action: FirewallActionList})
	if err != nil {
		t.Fatalf("list failed: %v", err)
	}
	if len(listed.Rules) != 2 {
		t.Fatalf("expected 2 owned rules, got %d: %+v", len(listed.Rules), listed.Rules)
	}
	if listed.Rules[0].Name != FirewallRulePrefix+"alpha" || listed.Rules[0].ShortName != "alpha" || !listed.Rules[0].Owned {
		t.Errorf("unexpected first listed rule: %+v", listed.Rules[0])
	}
	if listed.Rules[1].Name != FirewallRulePrefix+"web-8080" || listed.Rules[1].ShortName != "web-8080" || !listed.Rules[1].Owned {
		t.Errorf("unexpected second listed rule: %+v", listed.Rules[1])
	}

	// Remove by short name.
	removed, err := ctrl.Execute(ctx, sid, FirewallRequest{Action: FirewallActionRemove, Name: "web-8080"})
	if err != nil {
		t.Fatalf("remove by short name failed: %v", err)
	}
	if removed.Name != FirewallRulePrefix+"web-8080" || len(backend.removeCalls) != 1 {
		t.Fatalf("unexpected remove result=%+v removeCalls=%v", removed, backend.removeCalls)
	}

	// Remove by full name.
	removed2, err := ctrl.Execute(ctx, sid, FirewallRequest{Action: FirewallActionRemove, Name: FirewallRulePrefix + "alpha"})
	if err != nil {
		t.Fatalf("remove by full name failed: %v", err)
	}
	if removed2.Name != FirewallRulePrefix+"alpha" || len(backend.removeCalls) != 2 {
		t.Fatalf("unexpected remove2 result=%+v removeCalls=%v", removed2, backend.removeCalls)
	}
}

func TestFirewallRemoveRefusesNonOwnedRules(t *testing.T) {
	backend := &fakeFirewallBackend{
		rules: []FirewallStoredRule{
			{
				FirewallRule: FirewallRule{Name: "OtherApp-80", Direction: "in", Action: "allow", Protocol: "tcp", Group: "OtherApp"},
				Description:  "Third-party rule",
				Enabled:      true,
			},
			{
				FirewallRule: FirewallRule{Name: "Core Networking - DNS", Direction: "out", Action: "allow", Protocol: "udp", Group: "Core Networking"},
				Description:  "Windows rule",
				Enabled:      true,
			},
			{
				FirewallRule: FirewallRule{Name: FirewallRulePrefix + "spoof", Direction: "in", Action: "allow", Protocol: "tcp", Group: "Other"},
				Description:  "Not" + FirewallOwnershipTag + "Evil",
				Enabled:      true,
			},
			{
				FirewallRule: FirewallRule{Name: FirewallRulePrefix + "dup", Direction: "in", Action: "allow", Protocol: "tcp", Group: FirewallOwnershipTag},
				Description:  FirewallOwnershipTag,
				Enabled:      true,
			},
			{
				FirewallRule: FirewallRule{Name: FirewallRulePrefix + "dup", Direction: "in", Action: "allow", Protocol: "tcp", Group: "Other"},
				Description:  "Untagged duplicate",
				Enabled:      true,
			},
		},
	}
	ctrl := &FirewallController{Backend: backend}
	ctx := context.Background()
	sid := "S-1-5-21-1-2-3-1001"

	for _, target := range []string{"OtherApp-80", "Core Networking - DNS", FirewallRulePrefix + "spoof", "spoof", "dup", FirewallRulePrefix + "dup"} {
		_, err := ctrl.Execute(ctx, sid, FirewallRequest{Action: FirewallActionRemove, Name: target})
		re, ok := AsRefusal(err)
		if !ok || re.Code != RefusalNotOwned || re.Category != CategoryFirewall {
			t.Errorf("remove(%q) = %v, want RefusalNotOwned firewall refusal", target, err)
		}
	}
	if len(backend.removeCalls) != 0 {
		t.Fatalf("expected zero backend Remove calls for non-owned rules, got %v", backend.removeCalls)
	}

	// Adding over an existing spoofed rule with the same full name must also refuse with not-owned.
	_, err := ctrl.Execute(ctx, sid, FirewallRequest{
		Action:     FirewallActionAdd,
		Name:       "spoof",
		Direction:  "in",
		RuleAction: "allow",
		Protocol:   "tcp",
	})
	if re, ok := AsRefusal(err); !ok || re.Code != RefusalNotOwned {
		t.Fatalf("add over spoofed rule = %v, want RefusalNotOwned", err)
	}
}

func TestFirewallValidationRejectsBadInputs(t *testing.T) {
	backend := &fakeFirewallBackend{}
	ctrl := &FirewallController{Backend: backend}
	ctx := context.Background()
	sid := "S-1-5-21-1-2-3-1001"

	badReqs := []FirewallRequest{
		{Action: "unknown"},
		{Action: "add", Name: "", Direction: "in", RuleAction: "allow", Protocol: "tcp"},
		{Action: "add", Name: "bad&name", Direction: "in", RuleAction: "allow", Protocol: "tcp"},
		{Action: "add", Name: "bad|name", Direction: "in", RuleAction: "allow", Protocol: "tcp"},
		{Action: "add", Name: "bad;name", Direction: "in", RuleAction: "allow", Protocol: "tcp"},
		{Action: "add", Name: "bad`name", Direction: "in", RuleAction: "allow", Protocol: "tcp"},
		{Action: "add", Name: "bad$name", Direction: "in", RuleAction: "allow", Protocol: "tcp"},
		{Action: "add", Name: "bad\"name", Direction: "in", RuleAction: "allow", Protocol: "tcp"},
		{Action: "add", Name: "bad\nname", Direction: "in", RuleAction: "allow", Protocol: "tcp"},
		{Action: "add", Name: "bad name", Direction: "in", RuleAction: "allow", Protocol: "tcp"},
		{Action: "add", Name: "-lead", Direction: "in", RuleAction: "allow", Protocol: "tcp"},
		{Action: "add", Name: "ok", Direction: "both", RuleAction: "allow", Protocol: "tcp"},
		{Action: "add", Name: "ok", Direction: "in", RuleAction: "drop", Protocol: "tcp"},
		{Action: "add", Name: "ok", Direction: "in", RuleAction: "allow", Protocol: "icmp"},
		{Action: "add", Name: "ok", Direction: "in", RuleAction: "allow", Protocol: "any", LocalPorts: "80"},
		{Action: "add", Name: "ok", Direction: "in", RuleAction: "allow", Protocol: "tcp", LocalPorts: "0"},
		{Action: "add", Name: "ok", Direction: "in", RuleAction: "allow", Protocol: "tcp", LocalPorts: "65536"},
		{Action: "add", Name: "ok", Direction: "in", RuleAction: "allow", Protocol: "tcp", LocalPorts: "9000-8000"},
		{Action: "add", Name: "ok", Direction: "in", RuleAction: "allow", Protocol: "tcp", LocalPorts: "abc"},
		{Action: "add", Name: "ok", Direction: "in", RuleAction: "allow", Protocol: "tcp", LocalPorts: "80;calc"},
		{Action: "add", Name: "ok", Direction: "in", RuleAction: "allow", Protocol: "tcp", RemotePorts: "80, "},
		{Action: "add", Name: "ok", Direction: "in", RuleAction: "allow", Protocol: "tcp", Program: `relative\app.exe`},
		{Action: "add", Name: "ok", Direction: "in", RuleAction: "allow", Protocol: "tcp", Program: `\\server\share\app.exe`},
		{Action: "add", Name: "ok", Direction: "in", RuleAction: "allow", Protocol: "tcp", Profile: "enterprise"},
		{Action: "remove", Name: "bad;rm"},
		{Action: "remove", Name: "bad\nline"},
	}
	for i, req := range badReqs {
		_, err := ctrl.Execute(ctx, sid, req)
		re, ok := AsRefusal(err)
		if !ok || re.Code != RefusalBadRequest || re.Category != CategoryFirewall {
			t.Errorf("case %d (%+v): got err=%v, want RefusalBadRequest firewall refusal", i, req, err)
		}
	}
	if backend.addCalls != 0 || len(backend.removeCalls) != 0 {
		t.Fatalf("bad requests must never mutate backend: add=%d remove=%v", backend.addCalls, backend.removeCalls)
	}

	summary := FormatFirewallAuditSummary(FirewallRequest{
		Action:     "add",
		Name:       "web-8080",
		Direction:  "in",
		RuleAction: "allow",
		Protocol:   "tcp",
		LocalPorts: "8080",
		Profile:    "private",
	})
	for _, want := range []string{"add web-8080", "dir=in", "action=allow", "proto=tcp", "localPorts=8080", "profile=private"} {
		if !strings.Contains(summary, want) {
			t.Errorf("summary %q missing %q", summary, want)
		}
	}
}
