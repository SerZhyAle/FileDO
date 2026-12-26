//go:build windows

package fileident

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReadEntries(t *testing.T) {
	file := filepath.Join(t.TempDir(), "a.txt")
	if err := os.WriteFile(file, []byte("a"), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := ReadEntries(file, file)
	if err != nil || p.Owner == nil || p.Owner.SID == "" || len(p.Entries) == 0 {
		t.Fatalf("permissions = %+v, err = %v", p, err)
	}
	for _, e := range p.Entries {
		if e.SID == "" || e.Name == "" || (e.Type != "allow" && e.Type != "deny") {
			t.Fatalf("entry = %+v", e)
		}
	}
	missing := file + ".none"
	if p, err := ReadEntries(missing, missing); err == nil || p.Unverified == "" {
		t.Fatalf("missing path: %+v, err = %v", p, err)
	}
}
