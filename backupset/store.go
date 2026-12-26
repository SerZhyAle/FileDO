package backupset

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"filedo/statedir"
)

// StoreSubdir is the directory inside statedir.Dir() holding named backup sets.
const StoreSubdir = "backup-sets"

// ErrNotFound is returned when a requested backup set does not exist.
var ErrNotFound = errors.New("backup set not found")

// Store persists named backup sets as JSON files under
// <statedir.Dir()>/backup-sets/<name>.json (or a caller-supplied test root).
type Store struct {
	dir string // empty means resolve statedir.Dir()/StoreSubdir on each call
}

// NewStore returns a store backed by statedir.Dir()/backup-sets, honoring
// FILEDO_STATE_DIR dynamically on every operation.
func NewStore() *Store {
	return &Store{}
}

// NewStoreAt returns a store rooted at dir.
func NewStoreAt(dir string) *Store {
	return &Store{dir: dir}
}

// Dir resolves the store directory without creating StoreSubdir.
func (s *Store) Dir() (string, error) {
	if s != nil && s.dir != "" {
		return s.dir, nil
	}
	root, err := statedir.Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, StoreSubdir), nil
}

// Path returns the existing case-insensitive file path for name, or the
// canonical <dir>/<name>.json path if no file exists yet.
func (s *Store) Path(name string) (string, error) {
	if err := ValidateName(name); err != nil {
		return "", err
	}
	dir, err := s.Dir()
	if err != nil {
		return "", err
	}
	if existing, ok, err := findSetFile(dir, name); err != nil {
		return "", err
	} else if ok {
		return filepath.Join(dir, existing), nil
	}
	return filepath.Join(dir, name+".json"), nil
}

// Exists reports whether a backup set matching name exists (case-insensitive).
func (s *Store) Exists(name string) (bool, error) {
	if err := ValidateName(name); err != nil {
		return false, err
	}
	dir, err := s.Dir()
	if err != nil {
		return false, err
	}
	_, ok, err := findSetFile(dir, name)
	return ok, err
}

// Load reads, parses, and validates the named backup set (case-insensitive).
func (s *Store) Load(name string) (*Set, error) {
	if err := ValidateName(name); err != nil {
		return nil, err
	}
	dir, err := s.Dir()
	if err != nil {
		return nil, err
	}
	fileName, ok, err := findSetFile(dir, name)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, name)
	}
	return readSetFile(filepath.Join(dir, fileName), name)
}

// Save normalizes, validates, and atomically writes set to disk. If a file
// already exists under a different letter case, it is replaced in place so two
// case-variant files never coexist.
func (s *Store) Save(set *Set) error {
	norm, err := set.Normalize()
	if err != nil {
		return err
	}
	dir, err := s.Dir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	targetName := norm.Name + ".json"
	if existing, ok, err := findSetFile(dir, norm.Name); err != nil {
		return err
	} else if ok {
		targetName = existing
	}
	data, err := json.MarshalIndent(norm, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return statedir.WriteFileAtomic(filepath.Join(dir, targetName), data, 0o600)
}

// Delete removes the named backup set (case-insensitive).
func (s *Store) Delete(name string) error {
	if err := ValidateName(name); err != nil {
		return err
	}
	dir, err := s.Dir()
	if err != nil {
		return err
	}
	fileName, ok, err := findSetFile(dir, name)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("%w: %s", ErrNotFound, name)
	}
	if err := os.Remove(filepath.Join(dir, fileName)); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%w: %s", ErrNotFound, name)
		}
		return err
	}
	return nil
}

// List loads and validates all stored backup sets, sorted case-insensitively
// by name. A missing store directory yields an empty slice and nil error.
func (s *Store) List() ([]*Set, error) {
	dir, err := s.Dir()
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var out []*Set
	for _, de := range entries {
		if de.IsDir() {
			continue
		}
		entryName := de.Name()
		if !strings.EqualFold(filepath.Ext(entryName), ".json") {
			continue
		}
		set, err := readSetFile(filepath.Join(dir, entryName), "")
		if err != nil {
			return nil, err
		}
		out = append(out, set)
	}
	sort.Slice(out, func(i, j int) bool {
		li := strings.ToLower(out[i].Name)
		lj := strings.ToLower(out[j].Name)
		if li != lj {
			return li < lj
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

func findSetFile(dir, name string) (string, bool, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", false, nil
		}
		return "", false, err
	}
	want := name + ".json"
	for _, de := range entries {
		if de.IsDir() {
			continue
		}
		if strings.EqualFold(de.Name(), want) {
			return de.Name(), true, nil
		}
	}
	return "", false, nil
}

func readSetFile(fullPath, expectName string) (*Set, error) {
	data, err := os.ReadFile(fullPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) && expectName != "" {
			return nil, fmt.Errorf("%w: %s", ErrNotFound, expectName)
		}
		return nil, err
	}
	var set Set
	if err := json.Unmarshal(data, &set); err != nil {
		return nil, fmt.Errorf("backup set file %s is corrupt: %w", fullPath, err)
	}
	if err := set.Validate(); err != nil {
		return nil, fmt.Errorf("backup set file %s is invalid: %w", fullPath, err)
	}
	if expectName != "" && !strings.EqualFold(set.Name, expectName) {
		return nil, fmt.Errorf("backup set file %s holds name %q (want %q)", fullPath, set.Name, expectName)
	}
	return &set, nil
}
