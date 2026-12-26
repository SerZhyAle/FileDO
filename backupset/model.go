// Package backupset manages named multi-location backup sets: their data
// model, local state store, exact-place and name/glob exclusions, built-in
// secret-file screening, and deterministic dry-run planning.
package backupset

import (
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"strings"
	"time"

	"filedo/backupzip"
)

const (
	// SchemaVersion is the current on-disk JSON schema version for a backup set.
	SchemaVersion = 1

	// Item kinds stored in Set.Items.
	ItemKindDir  = "dir"
	ItemKindFile = "file"

	// Exclude rule kinds stored in Set.Excludes.
	ExcludeKindPath = "path"
	ExcludeKindDir  = "dir"
	ExcludeKindFile = "file"
)

// Set is a named collection of folders and files to back up together.
type Set struct {
	SchemaVersion  int           `json:"schemaVersion"`
	Name           string        `json:"name"`
	CreatedAt      time.Time     `json:"createdAt"`
	UpdatedAt      time.Time     `json:"updatedAt"`
	Items          []Item        `json:"items"`
	Excludes       []ExcludeRule `json:"excludes,omitempty"`
	SecretIncludes []string      `json:"secretIncludes,omitempty"`
}

// Item is one folder or single file included in a backup set.
type Item struct {
	Kind  string `json:"kind"`            // "dir" or "file"
	Path  string `json:"path"`            // cleaned absolute path
	Label string `json:"label,omitempty"` // optional display/slot label
}

// ExcludeRule excludes entries by exact place ("path") or by case-insensitive
// basename/slash-relative shell glob ("dir" or "file").
type ExcludeRule struct {
	Kind    string `json:"kind"`           // "path", "dir", or "file"
	Pattern string `json:"pattern"`        // exact path, root-relative path, or glob
	Item    string `json:"item,omitempty"` // optional item scope (label or path)
}

// NewSet constructs a new empty backup set with SchemaVersion and timestamps.
func NewSet(name string, now time.Time) (*Set, error) {
	if err := ValidateName(name); err != nil {
		return nil, err
	}
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}
	return &Set{
		SchemaVersion: SchemaVersion,
		Name:          name,
		CreatedAt:     now,
		UpdatedAt:     now,
		Items:         []Item{},
	}, nil
}

// ValidateName rejects names that cannot be stored safely as a Windows file
// stem or recorded in a backup zip comment.
func ValidateName(name string) error {
	if strings.TrimSpace(name) == "" {
		return errors.New("backup set name cannot be empty")
	}
	if strings.HasPrefix(name, " ") {
		return fmt.Errorf("invalid backup set name %q: cannot start with a space", name)
	}
	if err := backupzip.CheckName(name); err != nil {
		return fmt.Errorf("invalid backup set name %q: %w", name, err)
	}
	return nil
}

// CleanAbsPath turns p into a cleaned absolute path, normalizing bare drive
// spellings like "D:" or "d:/" to "D:\" before calling filepath.Abs so a drive
// letter never resolves to that drive's per-process working directory.
func CleanAbsPath(p string) (string, error) {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		return "", errors.New("path cannot be empty")
	}
	if isDriveRootSpelling(trimmed) {
		return strings.ToUpper(trimmed[:1]) + `:\`, nil
	}
	abs, err := filepath.Abs(trimmed)
	if err != nil {
		return "", err
	}
	abs = filepath.Clean(abs)
	if isDriveRootSpelling(abs) {
		return strings.ToUpper(abs[:1]) + `:\`, nil
	}
	return abs, nil
}

func isDriveRootSpelling(p string) bool {
	if len(p) < 2 || len(p) > 3 {
		return false
	}
	if !isASCIIAlpha(p[0]) || p[1] != ':' {
		return false
	}
	if len(p) == 3 && p[2] != '\\' && p[2] != '/' {
		return false
	}
	return true
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

// Validate verifies the schema version, set name, items, exclude rules, and
// secret opt-ins.
func (s *Set) Validate() error {
	if s == nil {
		return errors.New("backup set is nil")
	}
	if s.SchemaVersion != SchemaVersion {
		return fmt.Errorf("unsupported backup set schemaVersion %d (want %d)", s.SchemaVersion, SchemaVersion)
	}
	if err := ValidateName(s.Name); err != nil {
		return err
	}
	for i, it := range s.Items {
		if err := it.Validate(); err != nil {
			return fmt.Errorf("item %d: %w", i+1, err)
		}
	}
	for i, r := range s.Excludes {
		if err := r.Validate(); err != nil {
			return fmt.Errorf("exclude rule %d: %w", i+1, err)
		}
	}
	for i, inc := range s.SecretIncludes {
		if strings.TrimSpace(inc) == "" {
			return fmt.Errorf("secret include %d cannot be empty", i+1)
		}
	}
	return nil
}

// Normalize returns a deep copy of s with cleaned absolute item paths, trimmed
// labels/patterns, and validated fields.
func (s *Set) Normalize() (*Set, error) {
	if s == nil {
		return nil, errors.New("backup set is nil")
	}
	out := &Set{
		SchemaVersion:  s.SchemaVersion,
		Name:           s.Name,
		CreatedAt:      s.CreatedAt,
		UpdatedAt:      s.UpdatedAt,
		Items:          make([]Item, len(s.Items)),
		Excludes:       make([]ExcludeRule, len(s.Excludes)),
		SecretIncludes: make([]string, len(s.SecretIncludes)),
	}
	for i, it := range s.Items {
		abs, err := CleanAbsPath(it.Path)
		if err != nil {
			return nil, fmt.Errorf("item %d: %w", i+1, err)
		}
		out.Items[i] = Item{
			Kind:  strings.ToLower(strings.TrimSpace(it.Kind)),
			Path:  abs,
			Label: strings.TrimSpace(it.Label),
		}
	}
	for i, r := range s.Excludes {
		out.Excludes[i] = ExcludeRule{
			Kind:    strings.ToLower(strings.TrimSpace(r.Kind)),
			Pattern: strings.TrimSpace(r.Pattern),
			Item:    strings.TrimSpace(r.Item),
		}
	}
	for i, inc := range s.SecretIncludes {
		out.SecretIncludes[i] = strings.TrimSpace(inc)
	}
	if len(out.Excludes) == 0 {
		out.Excludes = nil
	}
	if len(out.SecretIncludes) == 0 {
		out.SecretIncludes = nil
	}
	if err := out.Validate(); err != nil {
		return nil, err
	}
	return out, nil
}

// Validate checks a single Item.
func (it Item) Validate() error {
	switch it.Kind {
	case ItemKindDir, ItemKindFile:
	default:
		return fmt.Errorf("invalid item kind %q (want %q or %q)", it.Kind, ItemKindDir, ItemKindFile)
	}
	if strings.TrimSpace(it.Path) == "" {
		return errors.New("item path cannot be empty")
	}
	if !filepath.IsAbs(it.Path) {
		return fmt.Errorf("item path %q must be absolute", it.Path)
	}
	cleaned, err := CleanAbsPath(it.Path)
	if err != nil {
		return err
	}
	if cleaned != it.Path {
		return fmt.Errorf("item path %q is not cleaned (want %q)", it.Path, cleaned)
	}
	return nil
}

// Validate checks a single ExcludeRule.
func (r ExcludeRule) Validate() error {
	switch r.Kind {
	case ExcludeKindPath:
		_, _, err := normalizePathExclude(r.Pattern)
		return err
	case ExcludeKindDir:
		_, _, err := normalizeGlobExclude(ExcludeKindDir, r.Pattern)
		return err
	case ExcludeKindFile:
		_, _, err := normalizeGlobExclude(ExcludeKindFile, r.Pattern)
		return err
	default:
		return fmt.Errorf("invalid exclude kind %q (want %q, %q, or %q)", r.Kind, ExcludeKindPath, ExcludeKindDir, ExcludeKindFile)
	}
}

func validateGlobPattern(kind, norm string, raw string) error {
	if _, err := path.Match(norm, "test"); err != nil {
		return fmt.Errorf("invalid %s exclude pattern %q: %w", kind, raw, err)
	}
	return nil
}
