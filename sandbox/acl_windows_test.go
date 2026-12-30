//go:build windows

package sandbox

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func testEphemeralSID(t *testing.T, s string) *windows.SID {
	t.Helper()
	sid, err := windows.StringToSid(s)
	if err != nil {
		t.Fatalf("StringToSid(%q): %v", s, err)
	}
	return sid
}

func parseDACLSDDL(t *testing.T, sddl string) (protected bool, aces string) {
	t.Helper()
	if !strings.HasPrefix(sddl, "D:") {
		t.Fatalf("DACL SDDL %q does not start with D:", sddl)
	}
	body := sddl[2:]
	flags := body
	if idx := strings.IndexByte(body, '('); idx >= 0 {
		flags = body[:idx]
		aces = body[idx:]
	}
	return strings.Contains(flags, "P"), aces
}

func TestACL_GrantRevokeDirectoryPreservesOriginalACEs(t *testing.T) {
	dir := t.TempDir()
	// Synthetic unused AppContainer-style SID.
	ephemeral := testEphemeralSID(t, "S-1-15-2-111111111-222222222-333333333-444444444")

	before, err := DACLSDDL(dir)
	if err != nil {
		t.Fatalf("DACLSDDL before: %v", err)
	}
	has, err := HasExplicitSID(dir, ephemeral)
	if err != nil || has {
		t.Fatalf("HasExplicitSID before = (%v, %v), want (false, nil)", has, err)
	}

	if err := GrantPathAccess(dir, ephemeral, AccessReadWrite); err != nil {
		t.Fatalf("GrantPathAccess: %v", err)
	}
	has, err = HasExplicitSID(dir, ephemeral)
	if err != nil || !has {
		t.Fatalf("HasExplicitSID after grant = (%v, %v), want (true, nil)", has, err)
	}

	if err := RevokePathAccess(dir, ephemeral); err != nil {
		t.Fatalf("RevokePathAccess: %v", err)
	}
	// Second revoke must be an idempotent no-op.
	if err := RevokePathAccess(dir, ephemeral); err != nil {
		t.Fatalf("RevokePathAccess second call: %v", err)
	}

	has, err = HasExplicitSID(dir, ephemeral)
	if err != nil || has {
		t.Fatalf("HasExplicitSID after revoke = (%v, %v), want (false, nil)", has, err)
	}
	after, err := DACLSDDL(dir)
	if err != nil {
		t.Fatalf("DACLSDDL after: %v", err)
	}
	beforeProt, beforeACEs := parseDACLSDDL(t, before)
	afterProt, afterACEs := parseDACLSDDL(t, after)
	if beforeProt != afterProt || beforeACEs != afterACEs {
		t.Fatalf("DACL changed after grant+revoke:\n  before: %s\n  after:  %s", before, after)
	}
}

func TestACL_PreservesPreExistingExplicitAndProtectedACEs(t *testing.T) {
	other := testEphemeralSID(t, "S-1-15-2-555555555-666666666-777777777-888888888")
	ephemeral := testEphemeralSID(t, "S-1-15-2-999999999-123456789-987654321-111111111")

	t.Run("unprotected with pre-existing explicit ACE", func(t *testing.T) {
		dir := t.TempDir()
		if err := GrantPathAccess(dir, other, AccessReadOnly); err != nil {
			t.Fatalf("grant other: %v", err)
		}
		before, err := DACLSDDL(dir)
		if err != nil {
			t.Fatalf("DACLSDDL before: %v", err)
		}
		if err := GrantPathAccess(dir, ephemeral, AccessReadWrite); err != nil {
			t.Fatalf("grant ephemeral: %v", err)
		}
		if err := RevokePathAccess(dir, ephemeral); err != nil {
			t.Fatalf("revoke ephemeral: %v", err)
		}
		hasOther, err := HasExplicitSID(dir, other)
		if err != nil || !hasOther {
			t.Fatalf("other SID missing after revoke: (%v, %v)", hasOther, err)
		}
		after, err := DACLSDDL(dir)
		if err != nil {
			t.Fatalf("DACLSDDL after: %v", err)
		}
		beforeProt, beforeACEs := parseDACLSDDL(t, before)
		afterProt, afterACEs := parseDACLSDDL(t, after)
		if beforeProt != afterProt || beforeACEs != afterACEs {
			t.Fatalf("DACL changed:\n  before: %s\n  after:  %s", before, after)
		}
	})

	t.Run("protected DACL", func(t *testing.T) {
		dir := t.TempDir()
		me, err := windows.GetCurrentProcessToken().GetTokenUser()
		if err != nil {
			t.Fatalf("GetTokenUser: %v", err)
		}
		sd, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;" + me.User.Sid.String() + ")(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)")
		if err != nil {
			t.Fatalf("SecurityDescriptorFromString: %v", err)
		}
		dacl, _, err := sd.DACL()
		if err != nil {
			t.Fatalf("sd.DACL: %v", err)
		}
		if err := windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT,
			windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
			t.Fatalf("SetNamedSecurityInfo protected: %v", err)
		}
		before, err := DACLSDDL(dir)
		if err != nil {
			t.Fatalf("DACLSDDL before: %v", err)
		}
		if err := GrantPathAccess(dir, ephemeral, AccessReadOnly); err != nil {
			t.Fatalf("grant ephemeral: %v", err)
		}
		if err := RevokePathAccess(dir, ephemeral); err != nil {
			t.Fatalf("revoke ephemeral: %v", err)
		}
		after, err := DACLSDDL(dir)
		if err != nil {
			t.Fatalf("DACLSDDL after: %v", err)
		}
		beforeProt, beforeACEs := parseDACLSDDL(t, before)
		afterProt, afterACEs := parseDACLSDDL(t, after)
		if !beforeProt || !afterProt || beforeACEs != afterACEs {
			t.Fatalf("protected DACL changed:\n  before: %s\n  after:  %s", before, after)
		}
	})
}

func TestACL_GrantRevokeFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "sample.txt")
	if err := os.WriteFile(file, []byte("hello"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	ephemeral := testEphemeralSID(t, "S-1-15-2-222222222-333333333-444444444-555555555")

	before, err := DACLSDDL(file)
	if err != nil {
		t.Fatalf("DACLSDDL before: %v", err)
	}
	if err := GrantPathAccess(file, ephemeral, AccessReadOnly); err != nil {
		t.Fatalf("GrantPathAccess file: %v", err)
	}
	has, err := HasExplicitSID(file, ephemeral)
	if err != nil || !has {
		t.Fatalf("HasExplicitSID after grant = (%v, %v), want (true, nil)", has, err)
	}
	if err := RevokePathAccessBySIDString(file, ephemeral.String()); err != nil {
		t.Fatalf("RevokePathAccessBySIDString file: %v", err)
	}
	after, err := DACLSDDL(file)
	if err != nil {
		t.Fatalf("DACLSDDL after: %v", err)
	}
	beforeProt, beforeACEs := parseDACLSDDL(t, before)
	afterProt, afterACEs := parseDACLSDDL(t, after)
	if beforeProt != afterProt || beforeACEs != afterACEs {
		t.Fatalf("file DACL changed:\n  before: %s\n  after:  %s", before, after)
	}
}
