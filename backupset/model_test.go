package backupset

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestValidateName(t *testing.T) {
	valid := []string{"work", "My-Projects_2026", "docs.local", "01_app"}
	for _, name := range valid {
		if err := ValidateName(name); err != nil {
			t.Errorf("ValidateName(%q) unexpected error: %v", name, err)
		}
	}

	invalid := []string{"", "   ", " leading", "trailing ", "trailing.", ".", "..", "CON", "nul.json", "a/b", `a\b`, "a:b", "a*b"}
	for _, name := range invalid {
		if err := ValidateName(name); err == nil {
			t.Errorf("ValidateName(%q) expected error, got nil", name)
		}
	}
}

func TestCleanAbsPath(t *testing.T) {
	got, err := CleanAbsPath("d:")
	if err != nil {
		t.Fatalf("CleanAbsPath(d:) error: %v", err)
	}
	if got != `D:\` {
		t.Fatalf("CleanAbsPath(d:) = %q, want D:\\", got)
	}
	got, err = CleanAbsPath("d:/")
	if err != nil || got != `D:\` {
		t.Fatalf("CleanAbsPath(d:/) = %q, %v; want D:\\", got, err)
	}

	dir := t.TempDir()
	messy := filepath.Join(dir, "a", "..", "b") + string(filepath.Separator)
	got, err = CleanAbsPath(messy)
	if err != nil {
		t.Fatalf("CleanAbsPath(%q) error: %v", messy, err)
	}
	want := filepath.Join(dir, "b")
	if got != want {
		t.Fatalf("CleanAbsPath(%q) = %q, want %q", messy, got, want)
	}
}

func TestSetNormalizeAndValidate(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	s, err := NewSet("daily-work", now)
	if err != nil {
		t.Fatalf("NewSet error: %v", err)
	}
	if s.SchemaVersion != SchemaVersion {
		t.Fatalf("SchemaVersion = %d, want %d", s.SchemaVersion, SchemaVersion)
	}
	dir := t.TempDir()
	s.Items = []Item{{Kind: "DIR", Path: dir + `\sub\..`, Label: "  main  "}}
	s.Excludes = []ExcludeRule{
		{Kind: "PATH", Pattern: " state/ "},
		{Kind: "FILE", Pattern: " *.tmp "},
	}
	s.SecretIncludes = []string{" .env "}

	norm, err := s.Normalize()
	if err != nil {
		t.Fatalf("Normalize error: %v", err)
	}
	if norm.Items[0].Kind != ItemKindDir || norm.Items[0].Path != dir || norm.Items[0].Label != "main" {
		t.Fatalf("unexpected normalized item: %+v", norm.Items[0])
	}
	if norm.Excludes[0].Kind != ExcludeKindPath || norm.Excludes[0].Pattern != "state/" {
		t.Fatalf("unexpected normalized exclude: %+v", norm.Excludes[0])
	}
	if norm.SecretIncludes[0] != ".env" {
		t.Fatalf("unexpected normalized secret include: %+v", norm.SecretIncludes)
	}

	// Wrong schema version fails.
	bad := *norm
	bad.SchemaVersion = 99
	if err := bad.Validate(); err == nil || !strings.Contains(err.Error(), "schemaVersion") {
		t.Fatalf("expected schemaVersion error, got %v", err)
	}

	// Bad item kind fails.
	bad = *norm
	bad.Items = []Item{{Kind: "symlink", Path: dir}}
	if err := bad.Validate(); err == nil {
		t.Fatalf("expected invalid item kind error")
	}

	// Bad exclude glob fails.
	bad = *norm
	bad.Excludes = []ExcludeRule{{Kind: ExcludeKindFile, Pattern: "[bad"}}
	if err := bad.Validate(); err == nil {
		t.Fatalf("expected invalid glob error")
	}

	// Escaping path exclude fails.
	bad = *norm
	bad.Excludes = []ExcludeRule{{Kind: ExcludeKindPath, Pattern: "../outside"}}
	if err := bad.Validate(); err == nil {
		t.Fatalf("expected escaping path exclude error")
	}
}
