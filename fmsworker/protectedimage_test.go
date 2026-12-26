//go:build windows

package fmsworker

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

// DISK-SHARE-66 over access lists written as SDDL: who owns, and who is granted what.
func TestHeldByTrusted(t *testing.T) {
	const locked = "D:(A;;FA;;;SY)(A;;FA;;;BA)"
	for name, c := range map[string]struct {
		sddl   string
		rights uint32
		ok     bool
	}{
		"administrators own, users read":       {"O:BA" + locked + "(A;;0x1200a9;;;BU)", writeRights, true},
		"system owns":                          {"O:SY" + locked, writeRights, true},
		"owner rights":                         {"O:BA" + locked + "(A;;FA;;;OW)", writeRights, true},
		"inherit-only modify for a user":       {"O:BA" + locked + "(A;OICIIO;0x1301bf;;;BU)", writeRights, true},
		"user adds files in an upper folder":   {"O:BA" + locked + "(A;;0x1201bf;;;BU)", replaceRights, true},
		"user adds files beside the image":     {"O:BA" + locked + "(A;;0x2;;;BU)", writeRights, false},
		"user adds folders beside the image":   {"O:BA" + locked + "(A;;0x4;;;BU)", writeRights, false},
		"user writes the image":                {"O:BA" + locked + "(A;;FW;;;BU)", writeRights, false},
		"user deletes":                         {"O:BA" + locked + "(A;;SD;;;BU)", replaceRights, false},
		"user deletes children":                {"O:BA" + locked + "(A;;0x40;;;BU)", replaceRights, false},
		"user rewrites the list":               {"O:BA" + locked + "(A;;WD;;;AU)", replaceRights, false},
		"user takes ownership":                 {"O:BA" + locked + "(A;;WO;;;AU)", replaceRights, false},
		"a service account has full control":   {"O:BA" + locked + "(A;;FA;;;LS)", replaceRights, false},
		"a conditional grant to a user":        {"O:BA" + locked + `(XA;;FA;;;BU;(@User.x == "y"))`, replaceRights, false},
		"a denial does not cancel the grant":   {"O:BA" + locked + "(D;;SD;;;BU)(A;;SD;;;BU)", replaceRights, false},
		"a user owns":                          {"O:BU" + locked, replaceRights, false},
		"no owner":                             {locked, replaceRights, false},
		"no access list":                       {"O:BA", replaceRights, false},
		"an access list that admits everybody": {"O:BAD:NO_ACCESS_CONTROL", replaceRights, false},
	} {
		sd, err := windows.SecurityDescriptorFromString(c.sddl)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := heldByTrusted(sd, c.rights); (got == nil) != c.ok {
			t.Errorf("%s: %v, want accepted=%v", name, got, c.ok)
		}
	}
}

// The real chain of this computer: a program of Windows itself passes (every folder up to the root is held
// by the system), a file in the user's temporary folder and a path that does not exist do not.
func TestProtectedChainOnThisComputer(t *testing.T) {
	system, err := windows.GetSystemDirectory()
	if err != nil {
		t.Fatal(err)
	}
	final, err := finalPath(filepath.Join(system, "cmd.exe"))
	if err != nil {
		t.Fatal(err)
	}
	if err := protectedChain(final); err != nil {
		t.Errorf("%s: %v", final, err)
	}
	mine := filepath.Join(t.TempDir(), workerImageName)
	if err := os.WriteFile(mine, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := protectedImage(mine); err == nil {
		t.Errorf("%s passed", mine)
	}
	if err := protectedImage(mine + ".absent"); err == nil {
		t.Error("an absent program passed")
	}
}
