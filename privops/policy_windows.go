//go:build windows

package privops

import (
	"errors"
	"sort"
	"strings"

	"golang.org/x/sys/windows/registry"
)

const (
	// DefaultPolicyHive is the administrator-owned registry hive for privileged policies.
	DefaultPolicyHive = registry.LOCAL_MACHINE
	// DefaultPolicyKeyPath is the subkey holding per-SID privileged policy switches.
	DefaultPolicyKeyPath = `Software\FileDO\PrivilegedOps`

	usersSubKeyName           = "Users"
	elevatedAllowListKeyName  = "ElevatedAllowList"
	valAllowProgram           = "Program"
	valAllowSHA256            = "SHA256"
	valAllowArgs              = "AllowArgs"
	valAllowFolders           = "Folders"
	valAllowTimeoutSeconds    = "TimeoutSeconds"
	readKeyAccess             = registry.QUERY_VALUE | registry.ENUMERATE_SUB_KEYS | registry.WOW64_64KEY
	readSubKeyValueOnlyAccess = registry.QUERY_VALUE | registry.WOW64_64KEY
)

// PolicySource specifies where to read per-SID privileged policies. Production
// callers use DefaultPolicySource; unit tests point Hive/SubKey at a scratch
// HKCU key. This package opens registry keys strictly read-only.
type PolicySource struct {
	Hive           registry.Key
	SubKey         string
	NoAdminQueries bool
}

// DefaultPolicySource returns the production HKLM policy source.
func DefaultPolicySource(noAdminQueries bool) PolicySource {
	return PolicySource{
		Hive:           DefaultPolicyHive,
		SubKey:         DefaultPolicyKeyPath,
		NoAdminQueries: noAdminQueries,
	}
}

// UserPolicy is a read-only snapshot of one caller SID's privileged switches
// and optional elevated executable allow-list.
type UserPolicy struct {
	CallerSID         string
	MasterNoAdmin     bool
	Categories        map[Category]bool
	ElevatedAllowList []ElevatedAllowEntry
}

func defaultUserPolicy(callerSID string, masterNoAdmin bool) UserPolicy {
	cats := make(map[Category]bool, len(categoryList))
	for _, c := range categoryList {
		cats[c] = false
	}
	return UserPolicy{
		CallerSID:     callerSID,
		MasterNoAdmin: masterNoAdmin,
		Categories:    cats,
	}
}

// CategoryEnabled reports whether cat is explicitly turned on for this caller
// and the service-wide NoAdminQueries master flag is off.
func (p UserPolicy) CategoryEnabled(cat Category) bool {
	if p.MasterNoAdmin {
		return false
	}
	return p.Categories[cat]
}

// AnyEnabled reports whether at least one privileged category is enabled.
func (p UserPolicy) AnyEnabled() bool {
	if p.MasterNoAdmin {
		return false
	}
	for _, c := range categoryList {
		if p.Categories[c] {
			return true
		}
	}
	return false
}

// Status converts p into a serializable StatusResult copy.
func (p UserPolicy) Status() StatusResult {
	cats := make(map[Category]bool, len(categoryList))
	for _, c := range categoryList {
		cats[c] = p.CategoryEnabled(c)
	}
	var allow []ElevatedAllowEntry
	if len(p.ElevatedAllowList) > 0 {
		allow = make([]ElevatedAllowEntry, len(p.ElevatedAllowList))
		for i, e := range p.ElevatedAllowList {
			cp := e
			if len(e.Folders) > 0 {
				cp.Folders = append([]string(nil), e.Folders...)
			}
			allow[i] = cp
		}
	}
	return StatusResult{
		MasterNoAdmin:     p.MasterNoAdmin,
		CallerSID:         p.CallerSID,
		Categories:        cats,
		ElevatedAllowList: allow,
	}
}

// ReadUser reads the policy for callerSID strictly read-only. Every missing,
// unreadable, malformed, or non-1 DWORD value fails closed to OFF (false).
func (s PolicySource) ReadUser(callerSID string) UserPolicy {
	p := defaultUserPolicy(callerSID, s.NoAdminQueries)
	if s.NoAdminQueries {
		return p
	}
	if ValidateSID(callerSID) != nil {
		return p
	}
	hive := s.Hive
	subKey := s.SubKey
	if hive == 0 {
		hive = DefaultPolicyHive
	}
	if strings.TrimSpace(subKey) == "" {
		subKey = DefaultPolicyKeyPath
	}

	userPath := subKey + `\` + usersSubKeyName + `\` + callerSID
	k, err := registry.OpenKey(hive, userPath, readKeyAccess)
	if err != nil {
		return p
	}
	defer k.Close()

	for _, c := range categoryList {
		valName, ok := CategoryRegistryValue(c)
		if !ok {
			continue
		}
		if v, valType, err := k.GetIntegerValue(valName); err == nil && valType == registry.DWORD && v == 1 {
			p.Categories[c] = true
		}
	}

	allowKey, err := registry.OpenKey(k, elevatedAllowListKeyName, readKeyAccess)
	if err != nil {
		return p
	}
	defer allowKey.Close()

	names, err := allowKey.ReadSubKeyNames(-1)
	if err != nil {
		return p
	}
	for _, name := range names {
		if entry, ok := readElevatedAllowEntry(allowKey, name); ok {
			p.ElevatedAllowList = append(p.ElevatedAllowList, entry)
		}
	}
	sort.SliceStable(p.ElevatedAllowList, func(i, j int) bool {
		return strings.ToLower(p.ElevatedAllowList[i].Name) < strings.ToLower(p.ElevatedAllowList[j].Name)
	})
	return p
}

// CheckCategory reads callerSID's policy and returns a structured
// switched-off refusal naming the exact controlling switch if cat is not ON.
func (s PolicySource) CheckCategory(callerSID string, cat Category) (UserPolicy, error) {
	if !IsCategory(string(cat)) {
		return defaultUserPolicy(callerSID, s.NoAdminQueries), NewRefusal(RefusalBadRequest, cat, "unknown privileged operation category")
	}
	p := s.ReadUser(callerSID)
	if s.NoAdminQueries {
		return p, NewSwitchOffRefusal(cat, callerSID, true)
	}
	if !p.CategoryEnabled(cat) {
		return p, NewSwitchOffRefusal(cat, callerSID, false)
	}
	return p, nil
}

func readElevatedAllowEntry(allowKey registry.Key, name string) (ElevatedAllowEntry, bool) {
	var empty ElevatedAllowEntry
	if ValidateAllowName(name) != nil {
		return empty, false
	}
	k, err := registry.OpenKey(allowKey, name, readSubKeyValueOnlyAccess)
	if err != nil {
		return empty, false
	}
	defer k.Close()

	prog, progType, err := k.GetStringValue(valAllowProgram)
	if err != nil || (progType != registry.SZ && progType != registry.EXPAND_SZ) {
		return empty, false
	}
	prog = strings.TrimSpace(prog)
	if ValidateAbsoluteLocalPath(valAllowProgram, prog) != nil {
		return empty, false
	}

	entry := ElevatedAllowEntry{
		Name:      name,
		Program:   prog,
		AllowArgs: true,
	}

	rawSHA, shaType, err := k.GetStringValue(valAllowSHA256)
	switch {
	case errors.Is(err, registry.ErrNotExist):
	case err != nil:
		return empty, false
	case shaType != registry.SZ:
		return empty, false
	default:
		if strings.TrimSpace(rawSHA) != "" {
			canonical, err := ValidateSHA256Hex(rawSHA)
			if err != nil {
				return empty, false
			}
			entry.SHA256 = canonical
		}
	}

	allowArgsVal, allowArgsType, err := k.GetIntegerValue(valAllowArgs)
	switch {
	case errors.Is(err, registry.ErrNotExist):
		entry.AllowArgs = true
	case err != nil:
		return empty, false
	case allowArgsType != registry.DWORD:
		return empty, false
	default:
		entry.AllowArgs = allowArgsVal == 1
	}

	folders, foldersType, err := k.GetStringsValue(valAllowFolders)
	switch {
	case errors.Is(err, registry.ErrNotExist):
	case err != nil:
		return empty, false
	case foldersType != registry.MULTI_SZ:
		return empty, false
	default:
		for _, f := range folders {
			t := strings.TrimSpace(f)
			if t == "" {
				continue
			}
			if ValidateAbsoluteLocalPath(valAllowFolders, t) != nil {
				return empty, false
			}
			entry.Folders = append(entry.Folders, t)
		}
	}

	timeoutVal, timeoutType, err := k.GetIntegerValue(valAllowTimeoutSeconds)
	switch {
	case errors.Is(err, registry.ErrNotExist):
	case err != nil:
		return empty, false
	case timeoutType != registry.DWORD:
		return empty, false
	default:
		if timeoutVal > uint64(MaxElevatedTimeoutSeconds) {
			entry.TimeoutSeconds = MaxElevatedTimeoutSeconds
		} else if timeoutVal > 0 {
			entry.TimeoutSeconds = int(timeoutVal)
		}
	}

	return entry, true
}
