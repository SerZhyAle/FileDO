package engineclient

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const sampleManifestJSON = `{
  "schemaVersion": 1,
  "product": "FileDO",
  "exe": "filedo.exe",
  "cliVersion": "1.2",
  "families": [
    {
      "name": "target-first",
      "exe": "filedo.exe",
      "operations": [
        { "name": "copy", "options": ["--json", "nohist", "--resume"], "supportsJson": true, "exitCodes": [0, 1, 2] },
        { "name": "exists", "options": ["--json"], "supportsJson": true, "exitCodes": [0, 11] }
      ]
    },
    {
      "name": "vd",
      "exe": "filedo.exe",
      "operations": [
        { "name": "vd info", "options": ["--json"], "supportsJson": true, "exitCodes": [0, 20] }
      ]
    },
    {
      "name": "query",
      "exe": "filedo.exe",
      "operations": [
        { "name": "query system", "options": ["--json"], "supportsJson": true, "exitCodes": [0] }
      ]
    }
  ],
  "commands": [
    { "name": "show", "exe": "filedo_win.exe" },
    { "name": "status", "exe": "filedo_win.exe" }
  ]
}`

func TestParseManifest_FamiliesOnlyAndOptions(t *testing.T) {
	m, err := ParseManifest([]byte(sampleManifestJSON))
	if err != nil {
		t.Fatalf("ParseManifest failed: %v", err)
	}
	if m.CLIVersion != "1.2" {
		t.Fatalf("CLIVersion = %q, want 1.2", m.CLIVersion)
	}
	if !m.HasOperation("copy") || !m.HasOperation("COPY") {
		t.Fatalf("expected copy operation")
	}
	if !m.HasOperation("vd info") || !m.HasOperation("  VD   INFO ") {
		t.Fatalf("expected normalized multi-word operation vd info")
	}
	if !m.HasOperation("query system") {
		t.Fatalf("expected query system operation")
	}
	// Window verbs listed only in commands[] must NOT appear as engine operations (E1).
	if m.HasOperation("show") || m.HasOperation("status") {
		t.Fatalf("commands[] entries must not be indexed as engine operations")
	}
	if !m.SupportsNohist("copy") || m.SupportsNohist("exists") {
		t.Fatalf("unexpected SupportsNohist results")
	}
	if !m.SupportsAll("copy", "--json", "nohist") || m.SupportsAll("copy", "--unknown") {
		t.Fatalf("unexpected SupportsAll results")
	}
	filtered := m.FilterOptionalFlags("exists", []string{"--json", "nohist", "--resume"})
	if !slices.Equal(filtered, []string{"--json"}) {
		t.Fatalf("FilterOptionalFlags(exists) = %v, want [--json]", filtered)
	}
	filteredCopy := m.FilterOptionalFlags("copy", []string{"--json", "nohist", "--missing"})
	if !slices.Equal(filteredCopy, []string{"--json", "nohist"}) {
		t.Fatalf("FilterOptionalFlags(copy) = %v, want [--json nohist]", filteredCopy)
	}
}

func TestParseManifest_RejectsInvalidAndHigherVersion(t *testing.T) {
	cases := []struct {
		name string
		raw  string
	}{
		{"invalid json", `{not json`},
		{"missing schemaVersion", `{"cliVersion":"1.2","families":[]}`},
		{"float schemaVersion", `{"schemaVersion":1.0,"cliVersion":"1.2","families":[]}`},
		{"higher schemaVersion", `{"schemaVersion":2,"cliVersion":"1.2","families":[]}`},
		{"string schemaVersion", `{"schemaVersion":"1","cliVersion":"1.2","families":[]}`},
		{"missing cliVersion", `{"schemaVersion":1,"families":[]}`},
		{"bad cliVersion", `{"schemaVersion":1,"cliVersion":"1.x","families":[]}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseManifest([]byte(tc.raw))
			if err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
			if kind, ok := FallbackKindOf(err); !ok || kind != FallbackInvalidOutput {
				t.Fatalf("got kind=(%q, %v), want InvalidOutput", kind, ok)
			}
		})
	}
}

func TestCLIVersionComparison(t *testing.T) {
	if cmp, err := CompareCLIVersion("1.10", "1.2"); err != nil || cmp <= 0 {
		t.Fatalf("1.10 vs 1.2 = (%d, %v), want >0", cmp, err)
	}
	if cmp, err := CompareCLIVersion("1.2", "1.2.0"); err != nil || cmp != 0 {
		t.Fatalf("1.2 vs 1.2.0 = (%d, %v), want 0", cmp, err)
	}
	if cmp, err := CompareCLIVersion("1.1", "1.2"); err != nil || cmp >= 0 {
		t.Fatalf("1.1 vs 1.2 = (%d, %v), want <0", cmp, err)
	}
	if ok, err := CLIVersionAtLeast("1.2", ""); err != nil || !ok {
		t.Fatalf("1.2 >= '' = (%v, %v), want true", ok, err)
	}
	if _, err := ParseCLIVersion("1..2"); err == nil {
		t.Fatalf("expected error on empty segment")
	}
	if _, err := ParseCLIVersion("-1.0"); err == nil {
		t.Fatalf("expected error on negative segment")
	}
}

func TestManifestCache_KeyAndConcurrency(t *testing.T) {
	cache := NewManifestCache()
	t1 := time.Date(2026, 12, 26, 5, 0, 0, 0, time.UTC)
	t2 := t1.Add(time.Minute)
	exe := `C:\Tools\FileDO\filedo.exe`

	var calls atomic.Int32
	prober := func(ctx context.Context, path string) ([]byte, error) {
		calls.Add(1)
		return []byte(sampleManifestJSON), nil
	}

	// First call misses and probes.
	m1, hit, err := cache.GetOrProbe(context.Background(), exe, t1, "1.2", prober)
	if err != nil || hit || m1 == nil {
		t.Fatalf("first GetOrProbe = (%v, %v, %v), want miss + manifest", m1 != nil, hit, err)
	}
	// Exact same key hits (case-insensitive exe path).
	m2, hit, err := cache.GetOrProbe(context.Background(), `c:\tools\filedo\filedo.exe`, t1, "1.2", prober)
	if err != nil || !hit || m2 == nil {
		t.Fatalf("second GetOrProbe = (%v, %v, %v), want hit", m2 != nil, hit, err)
	}
	// Different cliVersion misses.
	if _, ok := cache.Get(exe, t1, "1.3"); ok {
		t.Fatalf("expected miss for different cliVersion")
	}
	// Different exe misses.
	if _, ok := cache.Get(`C:\Other\filedo.exe`, t1, "1.2"); ok {
		t.Fatalf("expected miss for different exe")
	}
	// Different LastWriteTimeUtc misses and replaces older entry for same exe.
	if _, hit, err := cache.GetOrProbe(context.Background(), exe, t2, "1.2", prober); err != nil || hit {
		t.Fatalf("expected miss for changed modtime, got hit=%v err=%v", hit, err)
	}
	if _, ok := cache.Get(exe, t1, "1.2"); ok {
		t.Fatalf("expected older entry evicted after modtime update")
	}
	if got := cache.Len(); got != 1 {
		t.Fatalf("cache Len = %d, want 1", got)
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("probe calls = %d, want 2", got)
	}

	// Concurrent reads and writes stay race-free.
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_, _, _ = cache.GetOrProbe(context.Background(), exe, t2, "1.2", prober)
			if idx%4 == 0 {
				cache.Put(exe, t2, m1)
			}
		}(i)
	}
	wg.Wait()
}

func TestParseManifest_RepoCliCommandsJSON(t *testing.T) {
	p := filepath.Join("..", "docs", "cli-commands.json")
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read %s: %v", p, err)
	}
	m, err := ParseManifest(raw)
	if err != nil {
		t.Fatalf("ParseManifest(docs/cli-commands.json) failed: %v", err)
	}
	for _, op := range []string{"copy", "exists", "vd info", "query system"} {
		if !m.HasOperation(op) {
			t.Errorf("expected real manifest to include %q", op)
		}
	}
	if !m.SupportsNohist("copy") {
		t.Errorf("expected copy to advertise nohist")
	}
	if m.HasOperation("show") {
		t.Errorf("commands[]-only verb 'show' must not be indexed in families[].operations[]")
	}
}
