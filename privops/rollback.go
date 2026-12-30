package privops

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	// SnapshotsFolder is the directory under dataDir holding reversal snapshots.
	SnapshotsFolder = "priv-snapshots"
	// SnapshotExt is the snapshot JSON file extension.
	SnapshotExt = ".json"

	snapshotIDTimeLayout = "20060102T150405Z"
)

// ErrSnapshotExists is returned when Save is called with an ID that already exists.
var ErrSnapshotExists = errors.New("rollback snapshot already exists")

// Snapshot stores the exact prior state captured before a supported mutation.
type Snapshot struct {
	ID         string          `json:"id"`
	CreatedAt  time.Time       `json:"createdAt"`
	Category   Category        `json:"category"`
	Action     string          `json:"action"`
	CallerSID  string          `json:"callerSid,omitempty"`
	Target     string          `json:"target"`
	State      json.RawMessage `json:"state"`
	Restored   bool            `json:"restored"`
	RestoredAt *time.Time      `json:"restoredAt,omitempty"`
}

// ServiceStartupState records a service's prior startup type before set-startup.
type ServiceStartupState struct {
	ServiceName       string `json:"serviceName"`
	PreviousStartType uint32 `json:"previousStartType"`
	PreviousMode      string `json:"previousMode"`
}

// EnvPriorState records a machine environment variable's exact prior state.
type EnvPriorState struct {
	Name      string `json:"name"`
	Existed   bool   `json:"existed"`
	ValueType uint32 `json:"valueType,omitempty"`
	Value     string `json:"value,omitempty"`
}

// HostsPriorState records a managed hosts block's exact prior state.
type HostsPriorState struct {
	BlockID         string `json:"blockId"`
	Existed         bool   `json:"existed"`
	PriorBlock      string `json:"priorBlock,omitempty"`
	PriorFileSHA256 string `json:"priorFileSha256,omitempty"`
	AddedLeadingEOL string `json:"addedLeadingEol,omitempty"`
	PriorByteOffset int    `json:"priorByteOffset,omitempty"`
	FileAbsent      bool   `json:"fileAbsent,omitempty"`
}

// SnapshotStore persists atomic JSON reversal snapshots under priv-snapshots/.
type SnapshotStore struct {
	dir string
	now func() time.Time
	mu  sync.Mutex
}

// OpenSnapshotStore ensures dir exists and returns a SnapshotStore backed by it.
func OpenSnapshotStore(dir string, now func() time.Time) (*SnapshotStore, error) {
	if now == nil {
		now = time.Now
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return &SnapshotStore{dir: dir, now: now}, nil
}

// Save atomically persists snap under <dir>/<id>.json. When snap.ID is empty a
// unique UTC timestamp + random hex ID is generated. Existing IDs are never overwritten.
func (s *SnapshotStore) Save(snap Snapshot) (Snapshot, error) {
	if !IsCategory(string(snap.Category)) {
		return Snapshot{}, NewRefusal(RefusalBadRequest, snap.Category, "snapshot category is invalid")
	}
	if err := ValidateTargetText("target", snap.Target, MaxTargetChars); err != nil {
		return Snapshot{}, err
	}
	if len(snap.State) == 0 || !json.Valid(snap.State) {
		return Snapshot{}, NewRefusal(RefusalBadRequest, snap.Category, "snapshot state must be valid JSON")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return Snapshot{}, err
	}
	if snap.CreatedAt.IsZero() {
		snap.CreatedAt = s.now().UTC()
	} else {
		snap.CreatedAt = snap.CreatedAt.UTC()
	}
	if snap.ID == "" {
		id, err := generateSnapshotID(snap.CreatedAt)
		if err != nil {
			return Snapshot{}, err
		}
		snap.ID = id
	} else if err := ValidateSnapshotID(snap.ID); err != nil {
		return Snapshot{}, err
	}

	targetPath := s.pathFor(snap.ID)
	if _, err := os.Stat(targetPath); err == nil {
		return Snapshot{}, fmt.Errorf("%w: %s", ErrSnapshotExists, snap.ID)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return Snapshot{}, err
	}

	if err := s.writeAtomicLocked(targetPath, snap); err != nil {
		return Snapshot{}, err
	}
	return snap, nil
}

// Load validates id and reads <dir>/<id>.json.
func (s *SnapshotStore) Load(id string) (Snapshot, error) {
	if err := ValidateSnapshotID(id); err != nil {
		return Snapshot{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loadLocked(id)
}

func (s *SnapshotStore) loadLocked(id string) (Snapshot, error) {
	var snap Snapshot
	data, err := os.ReadFile(s.pathFor(id))
	if err != nil {
		return snap, err
	}
	if err := json.Unmarshal(data, &snap); err != nil {
		return snap, fmt.Errorf("snapshot %s: %w", id, err)
	}
	return snap, nil
}

// List returns all saved snapshots sorted newest-first (CreatedAt desc, ID asc).
func (s *SnapshotStore) List() ([]Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	entries, err := os.ReadDir(s.dir)
	if errors.Is(err, fs.ErrNotExist) {
		return []Snapshot{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := make([]Snapshot, 0, len(entries))
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || strings.HasPrefix(name, ".tmp") || !strings.HasSuffix(name, SnapshotExt) {
			continue
		}
		id := strings.TrimSuffix(name, SnapshotExt)
		if ValidateSnapshotID(id) != nil {
			continue
		}
		snap, err := s.loadLocked(id)
		if err != nil {
			continue
		}
		out = append(out, snap)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.After(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// MarkRestored atomically marks snapshot id as restored with the current UTC time.
func (s *SnapshotStore) MarkRestored(id string) (Snapshot, error) {
	if err := ValidateSnapshotID(id); err != nil {
		return Snapshot{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	snap, err := s.loadLocked(id)
	if err != nil {
		return Snapshot{}, err
	}
	now := s.now().UTC()
	snap.Restored = true
	snap.RestoredAt = &now
	if err := s.writeAtomicLocked(s.pathFor(id), snap); err != nil {
		return Snapshot{}, err
	}
	return snap, nil
}

func (s *SnapshotStore) pathFor(id string) string {
	return filepath.Join(s.dir, id+SnapshotExt)
}

func (s *SnapshotStore) writeAtomicLocked(finalPath string, snap Snapshot) error {
	data, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')

	tmp, err := os.CreateTemp(s.dir, ".tmp-snapshot-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpPath, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, finalPath); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func generateSnapshotID(now time.Time) (string, error) {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return now.UTC().Format(snapshotIDTimeLayout) + "-" + hex.EncodeToString(raw[:]), nil
}
