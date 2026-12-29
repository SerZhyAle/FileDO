//go:build windows

package fileident

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows/registry"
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
	if p.SDDL == "" || !strings.Contains(p.SDDL, "D:") {
		t.Fatalf("missing SDDL in permissions: %+v", p)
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

func TestReadRegistryEntries(t *testing.T) {
	p, err := ReadRegistryEntries(`HKCU\Environment`, registry.CURRENT_USER, `Environment`)
	if err != nil || p.Owner == nil || p.Owner.SID == "" || len(p.Entries) == 0 {
		t.Fatalf("registry permissions = %+v, err = %v", p, err)
	}
	if p.SDDL == "" || !strings.Contains(p.SDDL, "D:") {
		t.Fatalf("missing registry SDDL: %+v", p)
	}
	if p, err := ReadRegistryEntries(`HKCU\Software\FileDO_DoesNotExist_Test_1841`, registry.CURRENT_USER, `Software\FileDO_DoesNotExist_Test_1841`); err == nil || p.Unverified == "" {
		t.Fatalf("missing registry key: %+v, err = %v", p, err)
	}
}
