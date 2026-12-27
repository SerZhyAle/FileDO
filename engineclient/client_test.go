package engineclient

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestClient_DefaultsResolveCacheAndDiagnostics(t *testing.T) {
	tmp := t.TempDir()
	shared := writeFakeExe(t, filepath.Join(tmp, "shared", "filedo.exe"))
	manifests := map[string][]byte{}
	setManifest(manifests, shared, makeManifestJSON("1.2", "--json", "nohist"))

	probes := 0
	c := New(Config{AppEnvPrefix: "TESTAPP"})
	if c.Config().ProbeTimeout != DefaultProbeTimeout {
		t.Fatalf("ProbeTimeout = %v, want %v", c.Config().ProbeTimeout, DefaultProbeTimeout)
	}
	if c.Config().ResidentVerb != DefaultResidentVerb {
		t.Fatalf("ResidentVerb = %q, want %q", c.Config().ResidentVerb, DefaultResidentVerb)
	}
	if c.Cache() == nil {
		t.Fatalf("expected non-nil default Cache")
	}

	c.deps = testDeps(map[string]string{"PATH": filepath.Dir(shared)}, nil, manifests, &probes)
	rc1 := c.Resolve(context.Background())
	if !rc1.Available() || rc1.Source != SourceSharedPath {
		t.Fatalf("first Resolve got %+v, want shared-path", rc1)
	}
	rc2 := c.ResolveFor(context.Background(), "copy", "--json")
	if !rc2.Available() {
		t.Fatalf("second ResolveFor got %+v, want available", rc2)
	}
	if probes != 1 {
		t.Fatalf("expected manifest cached on first call (1 probe), got %d probes", probes)
	}

	flags := c.FilterOptionalFlags(rc1, "copy", "--json", "nohist", "--absent")
	if !slices.Equal(flags, []string{"--json", "nohist"}) {
		t.Fatalf("FilterOptionalFlags = %v, want [--json nohist]", flags)
	}

	rec := c.Diagnostic("copy", rc1, &OutcomeSummary{ExitCode: 2, Reason: "file-in-use"})
	safe := rec.SafeString()
	for _, want := range []string{"verb=copy", "source=shared-path", "exitCode=2", "reason=file-in-use"} {
		if !strings.Contains(safe, want) {
			t.Errorf("SafeString %q missing %q", safe, want)
		}
	}
}
