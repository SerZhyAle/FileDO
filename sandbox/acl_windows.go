//go:build windows

package sandbox

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// AccessMode selects the permission level granted to an ephemeral sandbox SID.
type AccessMode uint8

const (
	AccessReadOnly  AccessMode = 1
	AccessReadWrite AccessMode = 2
)

const (
	fileDeleteChild   = 0x00000040
	readOnlyMask      = windows.ACCESS_MASK(windows.FILE_GENERIC_READ | windows.FILE_GENERIC_EXECUTE)
	readWriteFileMask = windows.ACCESS_MASK(windows.FILE_GENERIC_READ | windows.FILE_GENERIC_WRITE | windows.FILE_GENERIC_EXECUTE | windows.DELETE)
	readWriteDirMask  = readWriteFileMask | fileDeleteChild
)

// String returns the canonical short mode name used in teardown journals.
func (m AccessMode) String() string {
	switch m {
	case AccessReadOnly:
		return "ro"
	case AccessReadWrite:
		return "rw"
	default:
		return ""
	}
}

// GrantPathAccess grants explicit read-only or read-write access for sid on
// path while preserving all pre-existing explicit and inherited ACEs and any
// SE_DACL_PROTECTED flag. Directories receive container and object inheritance.
func GrantPathAccess(path string, sid *windows.SID, mode AccessMode) error {
	if path == "" {
		return errors.New("grant path must not be empty")
	}
	if sid == nil {
		return errors.New("grant SID must not be nil")
	}
	fi, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("stat %s: %w", path, err)
	}
	var mask windows.ACCESS_MASK
	switch mode {
	case AccessReadOnly:
		mask = readOnlyMask
	case AccessReadWrite:
		if fi.IsDir() {
			mask = readWriteDirMask
		} else {
			mask = readWriteFileMask
		}
	default:
		return fmt.Errorf("unsupported access mode %d", mode)
	}
	inherit := uint32(windows.NO_INHERITANCE)
	if fi.IsDir() {
		inherit = windows.SUB_CONTAINERS_AND_OBJECTS_INHERIT
	}
	return GrantSIDMask(path, sid, mask, inherit)
}

// GrantSIDMask grants an explicit ACCESS_ALLOWED ACE with mask and inherit
// flags for sid on path without disturbing pre-existing ACEs or inheritance.
func GrantSIDMask(path string, sid *windows.SID, mask windows.ACCESS_MASK, inherit uint32) error {
	if path == "" {
		return errors.New("grant path must not be empty")
	}
	if sid == nil {
		return errors.New("grant SID must not be nil")
	}
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return fmt.Errorf("get DACL for %s: %w", path, err)
	}
	defer runtime.KeepAlive(sd)
	if sd == nil {
		return fmt.Errorf("cannot grant access on %s: security descriptor is nil", path)
	}
	control, _, err := sd.Control()
	if err != nil {
		return fmt.Errorf("get security control for %s: %w", path, err)
	}
	oldDACL, _, err := sd.DACL()
	if err != nil {
		return fmt.Errorf("read DACL for %s: %w", path, err)
	}
	if oldDACL == nil {
		return fmt.Errorf("cannot grant access on %s: refusing to replace NULL DACL", path)
	}

	var pinner runtime.Pinner
	defer pinner.Unpin()
	pinner.Pin(sid)

	entry := windows.EXPLICIT_ACCESS{
		AccessPermissions: mask,
		AccessMode:        windows.GRANT_ACCESS,
		Inheritance:       inherit,
		Trustee:           sidTrustee(sid),
	}

	var (
		newDACL *windows.ACL
		secInfo windows.SECURITY_INFORMATION = windows.DACL_SECURITY_INFORMATION
	)
	if control&windows.SE_DACL_PROTECTED != 0 {
		secInfo |= windows.PROTECTED_DACL_SECURITY_INFORMATION
		newDACL, err = windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{entry}, oldDACL)
		if err != nil {
			return fmt.Errorf("build DACL for %s: %w", path, err)
		}
	} else {
		// Reconstruct only explicit ACEs so SetEntriesInAclW never strips
		// INHERITED_ACE from inherited entries and duplicates them as explicit.
		existing, err := explicitEntriesFromACL(oldDACL, nil, &pinner)
		if err != nil {
			return fmt.Errorf("inspect explicit ACEs for %s: %w", path, err)
		}
		var base *windows.ACL
		if len(existing) > 0 {
			base, err = windows.ACLFromEntries(existing, nil)
			if err != nil {
				return fmt.Errorf("build base explicit DACL for %s: %w", path, err)
			}
		}
		newDACL, err = windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{entry}, base)
		if err != nil {
			return fmt.Errorf("build DACL for %s: %w", path, err)
		}
	}
	if newDACL == nil {
		return fmt.Errorf("build DACL for %s: resulting ACL is nil", path)
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, secInfo, nil, nil, newDACL, nil); err != nil {
		return fmt.Errorf("set DACL for %s: %w", path, err)
	}
	runtime.KeepAlive(newDACL)
	return nil
}

// RevokePathAccess removes only explicit ACEs matching sid from path's DACL
// while preserving all other explicit and inherited ACEs and SE_DACL_PROTECTED.
// If sid has no explicit ACE (or the object has a NULL DACL), it is a no-op.
func RevokePathAccess(path string, sid *windows.SID) error {
	if path == "" {
		return errors.New("revoke path must not be empty")
	}
	if sid == nil {
		return errors.New("revoke SID must not be nil")
	}
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return fmt.Errorf("get DACL for %s: %w", path, err)
	}
	defer runtime.KeepAlive(sd)
	if sd == nil {
		return nil
	}
	control, _, err := sd.Control()
	if err != nil {
		return fmt.Errorf("get security control for %s: %w", path, err)
	}
	oldDACL, _, err := sd.DACL()
	if err != nil {
		if errors.Is(err, windows.ERROR_OBJECT_NOT_FOUND) {
			return nil
		}
		return fmt.Errorf("read DACL for %s: %w", path, err)
	}
	if oldDACL == nil || !aclHasExplicitSID(oldDACL, sid) {
		return nil
	}

	var pinner runtime.Pinner
	defer pinner.Unpin()
	pinner.Pin(sid)

	var (
		newDACL *windows.ACL
		secInfo windows.SECURITY_INFORMATION = windows.DACL_SECURITY_INFORMATION
	)
	if control&windows.SE_DACL_PROTECTED != 0 {
		secInfo |= windows.PROTECTED_DACL_SECURITY_INFORMATION
		revoke := windows.EXPLICIT_ACCESS{
			AccessMode: windows.REVOKE_ACCESS,
			Trustee:    sidTrustee(sid),
		}
		newDACL, err = windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{revoke}, oldDACL)
		if err != nil {
			return fmt.Errorf("revoke ACE in DACL for %s: %w", path, err)
		}
	} else {
		remaining, err := explicitEntriesFromACL(oldDACL, sid, &pinner)
		if err != nil {
			return fmt.Errorf("inspect explicit ACEs for %s: %w", path, err)
		}
		if len(remaining) == 0 {
			newDACL, err = emptyACL()
		} else {
			newDACL, err = windows.ACLFromEntries(remaining, nil)
		}
		if err != nil {
			return fmt.Errorf("rebuild DACL for %s: %w", path, err)
		}
	}
	if newDACL == nil {
		return fmt.Errorf("rebuild DACL for %s: resulting ACL is nil", path)
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, secInfo, nil, nil, newDACL, nil); err != nil {
		return fmt.Errorf("set DACL for %s: %w", path, err)
	}
	runtime.KeepAlive(newDACL)
	return nil
}

// emptyACL creates a valid empty (0-ACE) Win32 ACL because
// golang.org/x/sys/windows.ACLFromEntries(nil, nil) dereferences a nil
// pointer returned by SetEntriesInAclW when both arguments are empty.
func emptyACL() (*windows.ACL, error) {
	size := unsafe.Sizeof(windows.ACL{})
	buf := make([]byte, size)
	acl := (*windows.ACL)(unsafe.Pointer(&buf[0]))
	const aclRevision = 2
	proc := windows.NewLazySystemDLL("advapi32.dll").NewProc("InitializeAcl")
	r1, _, err := proc.Call(uintptr(unsafe.Pointer(acl)), size, aclRevision)
	if r1 == 0 {
		return nil, fmt.Errorf("InitializeAcl: %w", err)
	}
	return acl, nil
}

// RevokePathAccessBySIDString parses sidString and calls RevokePathAccess.
func RevokePathAccessBySIDString(path, sidString string) error {
	sid, err := windows.StringToSid(sidString)
	if err != nil {
		return fmt.Errorf("parse SID %q: %w", sidString, err)
	}
	return RevokePathAccess(path, sid)
}

// HasExplicitSID reports whether path's DACL contains at least one explicit
// (non-inherited) ACE matching sid.
func HasExplicitSID(path string, sid *windows.SID) (bool, error) {
	if path == "" {
		return false, errors.New("path must not be empty")
	}
	if sid == nil {
		return false, errors.New("SID must not be nil")
	}
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return false, fmt.Errorf("get DACL for %s: %w", path, err)
	}
	defer runtime.KeepAlive(sd)
	if sd == nil {
		return false, nil
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		if errors.Is(err, windows.ERROR_OBJECT_NOT_FOUND) {
			return false, nil
		}
		return false, fmt.Errorf("read DACL for %s: %w", path, err)
	}
	if dacl == nil {
		return false, nil
	}
	return aclHasExplicitSID(dacl, sid), nil
}

// DACLSDDL returns the SDDL DACL section ("D:...") for path (including
// control flags such as P and AI), stripping any owner, group, or SACL parts.
func DACLSDDL(path string) (string, error) {
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return "", fmt.Errorf("get DACL for %s: %w", path, err)
	}
	defer runtime.KeepAlive(sd)
	if sd == nil {
		return "", nil
	}
	return extractDACLSDDL(sd.String()), nil
}

func extractDACLSDDL(sddl string) string {
	idx := strings.Index(sddl, "D:")
	if idx < 0 {
		return ""
	}
	dacl := sddl[idx:]
	if sIdx := strings.Index(dacl, "S:"); sIdx >= 0 {
		dacl = dacl[:sIdx]
	}
	return dacl
}

func extractSACLSDDL(sddl string) string {
	idx := strings.Index(sddl, "S:")
	if idx < 0 {
		return ""
	}
	return sddl[idx:]
}

func stripInheritedACEs(saclSDDL string) string {
	if !strings.HasPrefix(saclSDDL, "S:") {
		return ""
	}
	body := saclSDDL[2:]
	flags := body
	aces := ""
	if idx := strings.IndexByte(body, '('); idx >= 0 {
		flags = body[:idx]
		aces = body[idx:]
	}
	var kept strings.Builder
	for len(aces) > 0 {
		start := strings.IndexByte(aces, '(')
		if start < 0 {
			break
		}
		end := strings.IndexByte(aces[start:], ')')
		if end < 0 {
			break
		}
		ace := aces[start : start+end+1]
		aces = aces[start+end+1:]
		// ACE string syntax: (type;flags;rights;object_guid;inherit_object_guid;account_sid)
		parts := strings.Split(ace[1:len(ace)-1], ";")
		if len(parts) >= 2 && strings.Contains(parts[1], "ID") {
			continue
		}
		kept.WriteString(ace)
	}
	if kept.Len() == 0 && !strings.Contains(flags, "P") {
		return ""
	}
	return "S:" + flags + kept.String()
}

// LabelSDDL returns the SDDL SACL/Mandatory Label section ("S:...") for path,
// or an empty string if no label information is present.
func LabelSDDL(path string) (string, error) {
	if path == "" {
		return "", errors.New("path must not be empty")
	}
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.LABEL_SECURITY_INFORMATION)
	if err != nil {
		return "", fmt.Errorf("get mandatory label for %s: %w", path, err)
	}
	defer runtime.KeepAlive(sd)
	if sd == nil {
		return "", nil
	}
	return extractSACLSDDL(sd.String()), nil
}

// ReadExplicitLabelSDDL returns the SDDL representation of any explicit
// (non-inherited) mandatory integrity label on path, or "" if path carries
// only inherited/default label settings.
func ReadExplicitLabelSDDL(path string) (string, error) {
	if path == "" {
		return "", errors.New("path must not be empty")
	}
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.LABEL_SECURITY_INFORMATION)
	if err != nil {
		return "", fmt.Errorf("get mandatory label for %s: %w", path, err)
	}
	defer runtime.KeepAlive(sd)
	if sd == nil {
		return "", nil
	}
	control, _, err := sd.Control()
	if err != nil {
		return "", fmt.Errorf("get security control for %s: %w", path, err)
	}
	sacl, _, err := sd.SACL()
	if err != nil && !errors.Is(err, windows.ERROR_OBJECT_NOT_FOUND) {
		return "", fmt.Errorf("read mandatory label SACL for %s: %w", path, err)
	}
	hasExplicit := false
	if sacl != nil {
		for i := uint32(0); i < uint32(sacl.AceCount); i++ {
			var ace *windows.ACCESS_ALLOWED_ACE
			if err := windows.GetAce(sacl, i, &ace); err != nil || ace == nil {
				continue
			}
			if ace.Header.AceFlags&windows.INHERITED_ACE == 0 {
				hasExplicit = true
				break
			}
		}
	}
	protected := control&windows.SE_SACL_PROTECTED != 0
	if !protected && !hasExplicit {
		return "", nil
	}
	sddl := extractSACLSDDL(sd.String())
	if !protected {
		return stripInheritedACEs(sddl), nil
	}
	return sddl, nil
}

// SetLowIntegrityLabel applies an explicit Low Mandatory Integrity Level label
// (S-1-16-4096, NO_WRITE_UP) to path. Directories receive OICI inheritance so
// new files created inside are also writable by Low-IL processes.
func SetLowIntegrityLabel(path string) error {
	if path == "" {
		return errors.New("label path must not be empty")
	}
	fi, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("stat %s: %w", path, err)
	}
	sddl := "S:(ML;;NW;;;LW)"
	if fi.IsDir() {
		sddl = "S:(ML;OICI;NW;;;LW)"
	}
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return fmt.Errorf("parse Low-IL label SDDL: %w", err)
	}
	defer runtime.KeepAlive(sd)
	sacl, _, err := sd.SACL()
	if err != nil {
		return fmt.Errorf("extract Low-IL label SACL: %w", err)
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.LABEL_SECURITY_INFORMATION, nil, nil, nil, sacl); err != nil {
		return fmt.Errorf("set Low-IL label on %s: %w", path, err)
	}
	return nil
}

// RestoreMandatoryLabel restores path's mandatory integrity label to
// originalSDDL (as returned by ReadExplicitLabelSDDL). An empty originalSDDL
// clears explicit label ACEs while preserving SACL inheritance.
func RestoreMandatoryLabel(path, originalSDDL string) error {
	if path == "" {
		return errors.New("label path must not be empty")
	}
	if strings.TrimSpace(originalSDDL) == "" {
		empty, err := emptyACL()
		if err != nil {
			return fmt.Errorf("build empty label ACL for %s: %w", path, err)
		}
		if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.LABEL_SECURITY_INFORMATION, nil, nil, nil, empty); err != nil {
			return fmt.Errorf("clear mandatory label on %s: %w", path, err)
		}
		runtime.KeepAlive(empty)
		return nil
	}
	sd, err := windows.SecurityDescriptorFromString(originalSDDL)
	if err != nil {
		return fmt.Errorf("parse original label SDDL for %s: %w", path, err)
	}
	defer runtime.KeepAlive(sd)
	control, _, err := sd.Control()
	if err != nil {
		return fmt.Errorf("get original label control for %s: %w", path, err)
	}
	sacl, _, err := sd.SACL()
	if err != nil && !errors.Is(err, windows.ERROR_OBJECT_NOT_FOUND) {
		return fmt.Errorf("extract original label SACL for %s: %w", path, err)
	}
	secInfo := windows.SECURITY_INFORMATION(windows.LABEL_SECURITY_INFORMATION)
	if control&windows.SE_SACL_PROTECTED != 0 {
		secInfo |= windows.PROTECTED_SACL_SECURITY_INFORMATION
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, secInfo, nil, nil, nil, sacl); err != nil {
		return fmt.Errorf("restore mandatory label on %s: %w", path, err)
	}
	return nil
}

func sidTrustee(sid *windows.SID) windows.TRUSTEE {
	return windows.TRUSTEE{
		TrusteeForm:  windows.TRUSTEE_IS_SID,
		TrusteeType:  windows.TRUSTEE_IS_UNKNOWN,
		TrusteeValue: windows.TrusteeValueFromSID(sid),
	}
}

func aclHasExplicitSID(acl *windows.ACL, target *windows.SID) bool {
	if acl == nil || target == nil {
		return false
	}
	for i := uint32(0); i < uint32(acl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(acl, i, &ace); err != nil || ace == nil {
			continue
		}
		if ace.Header.AceFlags&windows.INHERITED_ACE != 0 {
			continue
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE && ace.Header.AceType != windows.ACCESS_DENIED_ACE_TYPE {
			continue
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		if sid.Equals(target) {
			return true
		}
	}
	return false
}

func explicitEntriesFromACL(acl *windows.ACL, skipSID *windows.SID, pinner *runtime.Pinner) ([]windows.EXPLICIT_ACCESS, error) {
	if acl == nil {
		return nil, nil
	}
	entries := make([]windows.EXPLICIT_ACCESS, 0, acl.AceCount)
	for i := uint32(0); i < uint32(acl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(acl, i, &ace); err != nil {
			return nil, fmt.Errorf("get ACE %d: %w", i, err)
		}
		if ace.Header.AceFlags&windows.INHERITED_ACE != 0 {
			continue
		}
		var mode windows.ACCESS_MODE
		switch ace.Header.AceType {
		case windows.ACCESS_ALLOWED_ACE_TYPE:
			mode = windows.GRANT_ACCESS
		case windows.ACCESS_DENIED_ACE_TYPE:
			mode = windows.DENY_ACCESS
		default:
			return nil, fmt.Errorf("unsupported explicit ACE type %d", ace.Header.AceType)
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		if skipSID != nil && sid.Equals(skipSID) {
			continue
		}
		sidCopy, err := sid.Copy()
		if err != nil {
			return nil, fmt.Errorf("copy ACE SID: %w", err)
		}
		pinner.Pin(sidCopy)
		inherit := uint32(ace.Header.AceFlags) & (windows.VALID_INHERIT_FLAGS &^ windows.INHERITED_ACE)
		entries = append(entries, windows.EXPLICIT_ACCESS{
			AccessPermissions: ace.Mask,
			AccessMode:        mode,
			Inheritance:       inherit,
			Trustee:           sidTrustee(sidCopy),
		})
	}
	return entries, nil
}
