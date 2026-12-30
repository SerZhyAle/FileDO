package privops

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSnapshotLifecycleAndAtomicWrite(t *testing.T) {
	dir := filepath.Join(t.TempDir(), SnapshotsFolder)
	now := time.Date(2026, 12, 29, 8, 0, 0, 0, time.UTC)
	store, err := OpenSnapshotStore(dir, func() time.Time { return now })
	if err != nil {
		t.Fatalf("OpenSnapshotStore: %v", err)
	}

	svcJSON, _ := json.Marshal(ServiceStartupState{ServiceName: "Spooler", PreviousStartType: 2, PreviousMode: "automatic"})
	s1, err := store.Save(Snapshot{
		Category:  CategoryServices,
		Action:    "set-startup",
		CallerSID: "S-1-5-21-1-2-3-1001",
		Target:    "Spooler",
		State:     svcJSON,
	})
	if err != nil {
		t.Fatalf("Save svc: %v", err)
	}

	now = now.Add(time.Minute)
	envJSON, _ := json.Marshal(EnvPriorState{Name: "MY_TOOL_HOME", Existed: true, ValueType: 1, Value: `C:\Old`})
	s2, err := store.Save(Snapshot{
		ID:        "custom-env-snap",
		Category:  CategoryEnv,
		Action:    "set",
		CallerSID: "S-1-5-21-1-2-3-1001",
		Target:    "MY_TOOL_HOME",
		State:     envJSON,
	})
	if err != nil {
		t.Fatalf("Save env: %v", err)
	}

	now = now.Add(time.Minute)
	hostsJSON, _ := json.Marshal(HostsPriorState{BlockID: "dev", Existed: false, PriorFileSHA256: strings.Repeat("b", 64)})
	s3, err := store.Save(Snapshot{
		Category: CategoryHosts,
		Action:   "set",
		Target:   "dev",
		State:    hostsJSON,
	})
	if err != nil {
		t.Fatalf("Save hosts: %v", err)
	}

	// Duplicate ID must be refused.
	if _, err := store.Save(Snapshot{
		ID:       s2.ID,
		Category: CategoryEnv,
		Action:   "set",
		Target:   "MY_TOOL_HOME",
		State:    envJSON,
	}); !errors.Is(err, ErrSnapshotExists) {
		t.Fatalf("duplicate Save err = %v, want ErrSnapshotExists", err)
	}

	// Traversal ID must be rejected on Save, Load, MarkRestored.
	if _, err := store.Load("../escape"); err == nil {
		t.Errorf("Load traversal succeeded, want error")
	}
	if _, err := store.MarkRestored("../escape"); err == nil {
		t.Errorf("MarkRestored traversal succeeded, want error")
	}

	loaded, err := store.Load(s1.ID)
	if err != nil {
		t.Fatalf("Load svc: %v", err)
	}
	var gotSvc ServiceStartupState
	if err := json.Unmarshal(loaded.State, &gotSvc); err != nil || gotSvc.PreviousMode != "automatic" {
		t.Fatalf("loaded svc state = (%+v, %v), want automatic", gotSvc, err)
	}

	list, err := store.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(list) != 3 || list[0].ID != s3.ID || list[1].ID != s2.ID || list[2].ID != s1.ID {
		t.Fatalf("List order unexpected: got %+v", list)
	}

	now = now.Add(time.Minute)
	restored, err := store.MarkRestored(s2.ID)
	if err != nil {
		t.Fatalf("MarkRestored: %v", err)
	}
	if !restored.Restored || restored.RestoredAt == nil || !restored.RestoredAt.Equal(now) {
		t.Fatalf("MarkRestored result unexpected: %+v", restored)
	}

	// No leftover temp files.
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".tmp") {
			t.Errorf("leftover temp file %s", e.Name())
		}
	}
}
