package main

import (
	"strings"
	"testing"
)

func TestHelpCatalog_AllCommandsRender(t *testing.T) {
	cat, err := loadHelpCatalog()
	if err != nil {
		t.Fatalf("loadHelpCatalog failed: %v", err)
	}
	if len(cat.Commands) < 100 {
		t.Fatalf("expected at least 100 commands in catalog, got %d", len(cat.Commands))
	}
	for _, cmd := range cat.Commands {
		card, ok := renderHelpForQuery(strings.Fields(cmd.Name))
		if !ok {
			t.Fatalf("renderHelpForQuery(%q) returned false", cmd.Name)
		}
		for _, section := range []string{"SYNOPSIS:", "DESCRIPTION:", "APPLICABLE OBJECT KINDS:", "CAPABILITIES:", "SAFETY & REQUIREMENTS:"} {
			if !strings.Contains(card, section) {
				t.Errorf("%s help card missing section %s", cmd.Name, section)
			}
		}
	}
}

func TestHelpCatalog_SpecificCards(t *testing.T) {
	cases := []struct {
		query []string
		want  []string
	}{
		{
			query: []string{"backup"},
			want:  []string{"APPLICABLE OBJECT KINDS:", "Folder (folder)", "level", "0..9", "1..999", "Conflicts with: keep-days", "EXAMPLES:"},
		},
		{
			query: []string{"archive"},
			want:  []string{"File mask (mask)", "Conflicts with: del, permanent", "Confirmation word: WIPE", "EXIT CODES:"},
		},
		{
			query: []string{"select"},
			want:  []string{"--min-size", "--then", "archive|copy|move|delete|hash|replace-text"},
		},
		{
			query: []string{"vd", "mount"},
			want:  []string{"Virtual disk (.fdd)", "Requires Administrator", "EXAMPLES:"},
		},
		{
			query: []string{"offload"},
			want:  []string{"--strategy", "auto|balanced|fast|sync|max|safe|rescue", "--reclaim"},
		},
		{
			query: []string{"apply"},
			want:  []string{"List or plan file (list-file)", "--dry-run"},
		},
		{
			query: []string{"receipt", "verify"},
			want:  []string{"--check-files", "--background"},
		},
		{
			query: []string{"check-duplicates"},
			want:  []string{"old, new, abc, xyz", "from list", "archive-del"},
		},
		{
			query: []string{"status"},
			want:  []string{"No target (none)", "EXIT CODES:"},
		},
	}
	for _, tc := range cases {
		card, ok := renderHelpForQuery(tc.query)
		if !ok {
			t.Fatalf("renderHelpForQuery(%v) returned false", tc.query)
		}
		for _, needle := range tc.want {
			if !strings.Contains(card, needle) {
				t.Errorf("help(%v) missing %q\n%s", tc.query, needle, card)
			}
		}
	}
}

func TestHelpCatalog_AliasesFamiliesAndTargetFirst(t *testing.T) {
	for _, tc := range []struct {
		query []string
		want  string
	}{
		{[]string{"cp"}, "FileDO - copy"},
		{[]string{"cd"}, "FileDO - check-duplicates"},
		{[]string{"pack"}, "FileDO - archive"},
		{[]string{"receipt"}, "FileDO - receipt verify"},
		{[]string{"mount"}, "FileDO - vd mount"},
		{[]string{"D:", "speed"}, "FileDO - speed"},
		{[]string{"device", "D:", "test"}, "FileDO - test"},
		{[]string{"work.fdd", "mount"}, "FileDO - vd mount"},
		{[]string{"vd"}, "FileDO - vd commands"},
		{[]string{"query"}, "FileDO - query commands"},
	} {
		out, ok := renderHelpForQuery(tc.query)
		if !ok {
			t.Fatalf("renderHelpForQuery(%v) failed", tc.query)
		}
		if !strings.Contains(out, tc.want) {
			t.Errorf("renderHelpForQuery(%v) missing %q", tc.query, tc.want)
		}
	}
	if _, ok := renderHelpForQuery([]string{"definitely-not-a-command"}); ok {
		t.Fatal("expected unknown command lookup to fail")
	}
}

func TestHelpCatalog_ExtractCommandHelpQuery(t *testing.T) {
	if q, ok := extractCommandHelpQuery([]string{"backup", "--help"}); !ok || strings.Join(q, " ") != "backup" {
		t.Fatalf("got (%v, %v), want ([backup], true)", q, ok)
	}
	if q, ok := extractCommandHelpQuery([]string{"vd", "mount", "-?"}); !ok || strings.Join(q, " ") != "vd mount" {
		t.Fatalf("got (%v, %v), want ([vd mount], true)", q, ok)
	}
	if q, ok := extractCommandHelpQuery([]string{"replace-text", "a.txt", "--old", "--help", "--new", "x"}); ok {
		t.Fatalf("mid-command value --help should not trigger help, got %v", q)
	}
	if q, ok := extractCommandHelpQuery([]string{"list", "dir", "--", "--help"}); ok {
		t.Fatalf("--help after -- should not trigger help, got %v", q)
	}
	if q, ok := extractCommandHelpQuery([]string{"--help"}); ok {
		t.Fatalf("standalone --help should go through isHelpWord, got %v", q)
	}
}

func TestHelpCatalog_ShortAndFullUsageContracts(t *testing.T) {
	if strings.Contains(shortUsage, "%!") {
		t.Fatalf("shortUsage contains fmt formatting error: %s", shortUsage)
	}
	for _, needle := range []string{
		"MAIN OPERATIONS:", "COPY MODES:", "Virtual disks:",
		"archive", "offload", "mirror", "select", "chain", "apply", "receipt",
		"list", "sizes", "hash",
	} {
		if !strings.Contains(shortUsage, needle) {
			t.Errorf("shortUsage missing %q", needle)
		}
	}
	full := fullUsageText()
	for _, needle := range []string{
		"DEVICE OPERATIONS", "VIRTUAL DISKS", "use 'filedo hash'", "use 'filedo rehash'",
		"-y (or --yes)",
	} {
		if !strings.Contains(full, needle) {
			t.Errorf("fullUsageText() missing %q", needle)
		}
	}
}

func TestHelpCatalog_CapabilityTablesMatchCatalog(t *testing.T) {
	cat, err := loadHelpCatalog()
	if err != nil {
		t.Fatalf("loadHelpCatalog failed: %v", err)
	}
	for _, cmd := range cat.Commands {
		rm := runModeCapsFor(cmd.Name)
		if rm.Turbo != cmd.Capabilities.RunModes.Turbo ||
			rm.Background != cmd.Capabilities.RunModes.Background ||
			rm.Verified != cmd.Capabilities.RunModes.Verified {
			t.Errorf("runModeCapsFor(%q) = (%v,%v,%v), catalog = (%v,%v,%v)",
				cmd.Name, rm.Turbo, rm.Background, rm.Verified,
				cmd.Capabilities.RunModes.Turbo, cmd.Capabilities.RunModes.Background, cmd.Capabilities.RunModes.Verified)
		}
		gf, gb, gd := guardrailSupport(cmd.Name)
		if gf != cmd.Capabilities.Guardrails.MaxFiles ||
			gb != cmd.Capabilities.Guardrails.MaxBytes ||
			gd != cmd.Capabilities.Guardrails.MaxDuration {
			t.Errorf("guardrailSupport(%q) = (%v,%v,%v), catalog = (%v,%v,%v)",
				cmd.Name, gf, gb, gd,
				cmd.Capabilities.Guardrails.MaxFiles, cmd.Capabilities.Guardrails.MaxBytes, cmd.Capabilities.Guardrails.MaxDuration)
		}
	}
}

func TestHelpCatalog_DispatchHelpAndUnknown(t *testing.T) {
	resetRunStateForModeTest(t)
	prevNoHist := noHistoryFlag
	noHistoryFlag = true
	defer func() { noHistoryFlag = prevNoHist }()

	hl := NewHistoryLogger([]string{"filedo", "help", "backup"})
	if err := dispatchLine([]string{"help", "backup"}, hl, false); err != nil {
		t.Fatalf("dispatchLine(help backup) failed: %v", err)
	}
	if err := dispatchLine([]string{"backup", "--help"}, hl, false); err != nil {
		t.Fatalf("dispatchLine(backup --help) failed: %v", err)
	}
	if err := dispatchLine([]string{"help", "nonexistent-verb-xyz"}, hl, false); err == nil {
		t.Fatal("expected error for unknown command help")
	}
}
