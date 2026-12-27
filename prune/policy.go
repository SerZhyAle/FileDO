// Package prune implements pure retention policy validation, non-link-following
// scanning, dated top-level folder unit parsing, and deterministic dry-run
// cleanup planning.
package prune

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"
)

const (
	SortMTime = "mtime"
	SortName  = "name"
)

// Policy defines the retention rules evaluated over a folder or its immediate
// top-level dated subdirectories.
type Policy struct {
	OlderThan       time.Duration // >0: remove items strictly older than Now - OlderThan (unless protected)
	HasOlderThan    bool
	KeepNewest      int // >=0: protect the newest N non-excluded items
	HasKeepNewest   bool
	MaxFiles        int // >=0: keep total kept items <= MaxFiles by removing oldest unprotected items
	HasMaxFiles     bool
	MaxSizeBytes    int64 // >0: keep total kept bytes <= MaxSizeBytes by removing oldest unprotected items
	HasMaxSize      bool
	Sort            string   // "" or "mtime": newest EffectiveTime first (default); "name": highest RelativePath first
	Units           bool     // operate on immediate top-level subfolders as atomic units
	DatedOnly       bool     // with Units: only evaluate subfolders whose name carries a recognized date stamp
	ExcludePatterns []string // case-insensitive globs (matched against name and slash-normalized relative path)
	PinNames        []string // exact case-insensitive item names (or relative/unit names) always protected
	MaxDepth        int      // files mode only: 0 = unlimited, 1 = direct children only, N = up to depth N
}

// EffectiveSort returns the active ordering mode ("mtime" by default, or "name").
func (p Policy) EffectiveSort() string {
	if p.Sort == SortName {
		return SortName
	}
	return SortMTime
}

// Validate checks that the policy has at least one active rule, sane numeric
// bounds, compatible mode flags, and syntactically valid exclusion globs.
func (p Policy) Validate() error {
	if !p.HasOlderThan && !p.HasKeepNewest && !p.HasMaxFiles && !p.HasMaxSize {
		return errors.New("invalid prune policy: specify at least one of OlderThan, KeepNewest, MaxFiles, or MaxSizeBytes")
	}
	if p.HasOlderThan && p.OlderThan <= 0 {
		return fmt.Errorf("invalid prune policy: OlderThan must be > 0 (got %s)", p.OlderThan)
	}
	if p.HasKeepNewest && p.KeepNewest < 0 {
		return fmt.Errorf("invalid prune policy: KeepNewest must be >= 0 (got %d)", p.KeepNewest)
	}
	if p.HasMaxFiles && p.MaxFiles < 0 {
		return fmt.Errorf("invalid prune policy: MaxFiles must be >= 0 (got %d)", p.MaxFiles)
	}
	if p.HasMaxSize && p.MaxSizeBytes <= 0 {
		return fmt.Errorf("invalid prune policy: MaxSizeBytes must be > 0 (got %d)", p.MaxSizeBytes)
	}
	if p.Sort != "" && p.Sort != SortMTime && p.Sort != SortName {
		return fmt.Errorf("invalid prune policy: Sort must be %q or %q (got %q)", SortMTime, SortName, p.Sort)
	}
	if p.DatedOnly && !p.Units {
		return errors.New("invalid prune policy: DatedOnly requires Units mode")
	}
	if p.MaxDepth < 0 {
		return fmt.Errorf("invalid prune policy: MaxDepth must be >= 0 (got %d)", p.MaxDepth)
	}
	if p.Units && p.MaxDepth > 0 {
		return errors.New("invalid prune policy: MaxDepth cannot be > 0 in Units mode")
	}
	if _, err := normalizeExcludePatterns(p.ExcludePatterns); err != nil {
		return err
	}
	return nil
}

func normalizePattern(raw string) string {
	return strings.ToLower(strings.ReplaceAll(strings.TrimSpace(raw), `\`, "/"))
}

func normalizeExcludePatterns(patterns []string) ([]string, error) {
	if len(patterns) == 0 {
		return nil, nil
	}
	out := make([]string, 0, len(patterns))
	for _, raw := range patterns {
		norm := normalizePattern(raw)
		if norm == "" {
			return nil, errors.New("invalid prune policy: exclude pattern must not be empty")
		}
		if _, err := filepath.Match(norm, ""); err != nil {
			return nil, fmt.Errorf("invalid prune policy: invalid exclude pattern %q: %w", raw, err)
		}
		out = append(out, norm)
	}
	return out, nil
}

func normalizePinSet(names []string) map[string]struct{} {
	if len(names) == 0 {
		return nil
	}
	out := make(map[string]struct{}, len(names))
	for _, raw := range names {
		norm := normalizePattern(raw)
		if norm == "" {
			continue
		}
		out[norm] = struct{}{}
	}
	return out
}
