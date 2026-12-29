//go:build windows

package fileident

import (
	"fmt"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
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

// Permissions is the owner and the permission list of one file, folder, or registry key.
type Permissions struct {
	Path      string     `json:"path"`
	Owner     *Principal `json:"owner,omitempty"`
	Entries   []Entry    `json:"entries"`
	SDDL      string     `json:"sddl,omitempty"`
	Protected bool       `json:"protected,omitempty"`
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

	keyAllAccess = 0x000F003F
)

// ReadEntries reads the owner, SDDL, and every allow and deny entry of a file
// or folder. path is what the answer names, apiPath is what Windows is asked
// for. The error is also written into Unverified.
func ReadEntries(path, apiPath string) (Permissions, error) {
	p := Permissions{Path: path, Entries: []Entry{}}
	sd, err := windows.GetNamedSecurityInfo(apiPath, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		p.Unverified = reason(err)
		return p, err
	}
	if err := fillPermissions(&p, sd, rightNames); err != nil {
		p.Unverified = reason(err)
		return p, err
	}
	return p, nil
}

// ReadRegistryEntries reads the owner, SDDL, and every allow and deny entry of
// a registry key. path is the normalized key name shown in the answer. The
// error is also written into Unverified.
func ReadRegistryEntries(path string, root registry.Key, sub string) (Permissions, error) {
	p := Permissions{Path: path, Entries: []Entry{}}
	k, err := registry.OpenKey(root, sub, windows.READ_CONTROL)
	if err != nil {
		p.Unverified = reason(err)
		return p, err
	}
	defer k.Close()
	sd, err := windows.GetSecurityInfo(windows.Handle(k), windows.SE_REGISTRY_KEY,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		p.Unverified = reason(err)
		return p, err
	}
	if err := fillPermissions(&p, sd, registryRightNames); err != nil {
		p.Unverified = reason(err)
		return p, err
	}
	return p, nil
}

func fillPermissions(p *Permissions, sd *windows.SECURITY_DESCRIPTOR, rightsFn func(uint32) []string) error {
	p.SDDL = sd.String()
	if control, _, err := sd.Control(); err == nil {
		p.Protected = control&windows.SE_DACL_PROTECTED != 0
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return err
	}
	if owner != nil {
		p.Owner = &Principal{SID: owner.String(), Name: accountName(owner)}
	}
	dacl, _, err := sd.DACL()
	if err != nil && err != windows.ERROR_OBJECT_NOT_FOUND {
		return err
	}
	if dacl == nil {
		p.NoDACL = true
		return nil
	}
	for i := uint32(0); i < uint32(dacl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil {
			return err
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
			Rights:      rightsFn(mask),
			Mask:        mask,
			Inherited:   ace.Header.AceFlags&aceInherited != 0,
			InheritOnly: ace.Header.AceFlags&aceInheritOnly != 0,
		})
	}
	return nil
}

func registryRightNames(mask uint32) []string {
	if mask&windows.GENERIC_ALL != 0 || mask&keyAllAccess == keyAllAccess {
		return []string{"full"}
	}
	names := []string{}
	for _, r := range []struct {
		name string
		bits uint32
	}{
		{"read", windows.KEY_READ | windows.KEY_QUERY_VALUE | windows.GENERIC_READ},
		{"write", windows.KEY_SET_VALUE | windows.KEY_CREATE_SUB_KEY | windows.GENERIC_WRITE},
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
	if p.SDDL != "" {
		fmt.Fprintf(&b, "  SDDL: %s\n", p.SDDL)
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
