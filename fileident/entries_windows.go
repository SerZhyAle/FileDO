//go:build windows

package fileident

import (
	"fmt"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Principal is an account: its SID and the name this computer knows it by.
type Principal struct {
	SID  string `json:"sid"`
	Name string `json:"name"`
}

// Entry is one allow or deny entry of a permission list, as it is written.
type Entry struct {
	SID         string   `json:"sid"`
	Name        string   `json:"name"`
	Type        string   `json:"type"`
	Rights      []string `json:"rights"`
	Mask        uint32   `json:"mask"`
	Inherited   bool     `json:"inherited"`
	InheritOnly bool     `json:"inheritOnly,omitempty"`
}

// Permissions is the owner and the permission list of one file or folder.
type Permissions struct {
	Path    string     `json:"path"`
	Owner   *Principal `json:"owner,omitempty"`
	Entries []Entry    `json:"entries"`
	// NoDACL: there is no permission list at all, so everyone may do everything.
	NoDACL     bool   `json:"noDacl,omitempty"`
	Unverified string `json:"couldNotVerify,omitempty"`
}

const (
	aceAllowedCallback = 9
	aceDeniedCallback  = 10
	aceInherited       = 0x10

	fileAllAccess = 0x001F01FF
	fileExecute   = 0x0020
)

// ReadEntries reads the owner and every allow and deny entry. path is what the
// answer names, apiPath is what Windows is asked for. The error is also written
// into Unverified.
func ReadEntries(path, apiPath string) (Permissions, error) {
	p := Permissions{Path: path, Entries: []Entry{}}
	fail := func(err error) (Permissions, error) {
		p.Unverified = reason(err)
		return p, err
	}
	sd, err := windows.GetNamedSecurityInfo(apiPath, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return fail(err)
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return fail(err)
	}
	if owner != nil {
		p.Owner = &Principal{SID: owner.String(), Name: accountName(owner)}
	}
	dacl, _, err := sd.DACL()
	if err != nil && err != windows.ERROR_OBJECT_NOT_FOUND {
		return fail(err)
	}
	if dacl == nil {
		p.NoDACL = true
		return p, nil
	}
	for i := uint32(0); i < uint32(dacl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil {
			return fail(err)
		}
		var kind string
		switch ace.Header.AceType {
		case aceAllowed, aceAllowedCallback:
			kind = "allow"
		case aceDenied, aceDeniedCallback:
			kind = "deny"
		default:
			continue
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		mask := uint32(ace.Mask)
		p.Entries = append(p.Entries, Entry{
			SID:         sid.String(),
			Name:        accountName(sid),
			Type:        kind,
			Rights:      rightNames(mask),
			Mask:        mask,
			Inherited:   ace.Header.AceFlags&aceInherited != 0,
			InheritOnly: ace.Header.AceFlags&aceInheritOnly != 0,
		})
	}
	return p, nil
}

func rightNames(mask uint32) []string {
	if mask&windows.GENERIC_ALL != 0 || mask&fileAllAccess == fileAllAccess {
		return []string{"full"}
	}
	names := []string{}
	for _, r := range []struct {
		name string
		bits uint32
	}{
		{"read", fileReadData | windows.GENERIC_READ},
		{"write", fileWriteData | fileAppendData | windows.GENERIC_WRITE},
		{"execute", fileExecute | windows.GENERIC_EXECUTE},
		{"delete", windows.DELETE},
		{"changePermissions", windows.WRITE_DAC},
		{"takeOwnership", windows.WRITE_OWNER},
	} {
		if mask&r.bits != 0 {
			names = append(names, r.name)
		}
	}
	return names
}

// String is the card block of one path.
func (p Permissions) String() string {
	var b strings.Builder
	fmt.Fprintf(&b, "Permissions of %s\n", p.Path)
	if p.Unverified != "" {
		fmt.Fprintf(&b, "  %s (%s)\n", CouldNotVerify, p.Unverified)
		return b.String()
	}
	if p.Owner != nil {
		fmt.Fprintf(&b, "  Owner: %s (%s)\n", p.Owner.Name, p.Owner.SID)
	}
	if p.NoDACL {
		b.WriteString("  No permission list: everyone may read and change\n")
	}
	for _, e := range p.Entries {
		from := "set here"
		if e.Inherited {
			from = "inherited"
		}
		if e.InheritOnly {
			from += ", for children only"
		}
		fmt.Fprintf(&b, "  %-5s %s: %s (%s)\n", e.Type, e.Name, strings.Join(e.Rights, ", "), from)
	}
	return b.String()
}
