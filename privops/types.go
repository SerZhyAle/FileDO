// Package privops defines the shared types, strict validators, refusal model,
// read-only per-SID policy reader, fail-closed audit log, and atomic reversal
// snapshot store for audited privileged operations via FileDO Service.
//
// This package uses zero eager init() functions and zero package-level
// regexp.MustCompile calls.
package privops

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Category names one owner-controlled privileged operation category.
type Category string

const (
	CategoryServices    Category = "services"
	CategoryEnv         Category = "env"
	CategoryFirewall    Category = "firewall"
	CategoryHosts       Category = "hosts"
	CategoryInstaller   Category = "installer"
	CategoryElevatedRun Category = "elevated-run"
)

const (
	// PolicyKeyPathDisplay is the administrator-owned HKLM policy root.
	PolicyKeyPathDisplay = `HKLM\Software\FileDO\PrivilegedOps`
	// AdminScriptDisplay names the elevated owner helper script.
	AdminScriptDisplay = "scripts/priv-ops.ps1"

	// MaxSIDChars bounds a canonical Windows SID string (per MS-DTYP).
	MaxSIDChars = 184
	// MaxPathChars bounds an absolute local path input.
	MaxPathChars = 4096
	// MaxTargetChars bounds a target identifier string.
	MaxTargetChars = 512
	// MaxArgs bounds the number of separate literal arguments.
	MaxArgs = 256
	// MaxArgChars bounds the length in runes of a single argument.
	MaxArgChars = 16384
	// MaxTotalArgChars bounds the combined length in runes of all arguments.
	MaxTotalArgChars = 65536
	// MaxAllowNameChars bounds an ElevatedAllowList subkey name.
	MaxAllowNameChars = 64
	// MaxSnapshotIDChars bounds a rollback snapshot identifier.
	MaxSnapshotIDChars = 128
	// MaxElevatedTimeoutSeconds bounds elevated-run and installer timeouts.
	MaxElevatedTimeoutSeconds = 3600
	// SHA256HexLen is the exact length of a hex-encoded SHA-256 digest.
	SHA256HexLen = 64
)

// Closed refusal reason codes returned by policy and execution checks.
const (
	RefusalSwitchedOff      = "switched-off"
	RefusalUnlisted         = "unlisted"
	RefusalChecksumMismatch = "checksum-mismatch"
	RefusalNotOwned         = "not-owned"
	RefusalAuditFailed      = "audit-failed"
	RefusalBadRequest       = "bad-request"
	RefusalNotAllowed       = "not-allowed"
	RefusalOutsideFolder    = "outside-folder"
	RefusalFailed           = "failed"
)

var categoryList = []Category{
	CategoryServices,
	CategoryEnv,
	CategoryFirewall,
	CategoryHosts,
	CategoryInstaller,
	CategoryElevatedRun,
}

var categoryRegValues = map[Category]string{
	CategoryServices:    "CategoryServices",
	CategoryEnv:         "CategoryEnv",
	CategoryFirewall:    "CategoryFirewall",
	CategoryHosts:       "CategoryHosts",
	CategoryInstaller:   "CategoryInstaller",
	CategoryElevatedRun: "CategoryElevatedRun",
}

// AllCategories returns a fresh slice containing all six privileged categories.
func AllCategories() []Category {
	out := make([]Category, len(categoryList))
	copy(out, categoryList)
	return out
}

// ParseCategory parses a category name case-insensitively after trimming space.
func ParseCategory(raw string) (Category, bool) {
	c := Category(strings.ToLower(strings.TrimSpace(raw)))
	if _, ok := categoryRegValues[c]; ok {
		return c, true
	}
	return "", false
}

// IsCategory reports whether raw names one of the six privileged categories.
func IsCategory(raw string) bool {
	_, ok := ParseCategory(raw)
	return ok
}

// CategoryRegistryValue returns the HKLM DWORD value name controlling c.
func CategoryRegistryValue(c Category) (string, bool) {
	name, ok := categoryRegValues[c]
	return name, ok
}

// PolicyUserKeyDisplay returns the display path of a user's HKLM policy key.
func PolicyUserKeyDisplay(sid string) string {
	s := strings.TrimSpace(sid)
	if s == "" {
		s = "<unknown-sid>"
	}
	return PolicyKeyPathDisplay + `\Users\` + s
}

// RefusalError is a structured, human-readable refusal naming the controlling
// owner switch whenever a privileged category is disabled.
type RefusalError struct {
	Code       string   `json:"code"`
	Category   Category `json:"category,omitempty"`
	SwitchName string   `json:"switchName,omitempty"`
	SwitchPath string   `json:"switchPath,omitempty"`
	Detail     string   `json:"detail"`
}

func (e *RefusalError) Error() string {
	if e == nil {
		return ""
	}
	return e.Detail
}

// NewSwitchOffRefusal builds a clear refusal naming the exact controlling owner
// switch (either the service-wide NoAdminQueries flag or the per-SID HKLM DWORD).
func NewSwitchOffRefusal(cat Category, sid string, masterOff bool) *RefusalError {
	if masterOff {
		return &RefusalError{
			Code:       RefusalSwitchedOff,
			Category:   cat,
			SwitchName: "NoAdminQueries",
			SwitchPath: "filedoserv config.json",
			Detail: fmt.Sprintf(
				"privileged operation category %q is refused: the FileDO service master switch NoAdminQueries is enabled (all administrator queries and privileged operations are switched off)",
				cat,
			),
		}
	}
	switchName, ok := CategoryRegistryValue(cat)
	if !ok {
		switchName = "Category"
	}
	keyPath := PolicyUserKeyDisplay(sid)
	account := strings.TrimSpace(sid)
	if account == "" {
		account = "<SID>"
	}
	return &RefusalError{
		Code:       RefusalSwitchedOff,
		Category:   cat,
		SwitchName: switchName,
		SwitchPath: keyPath,
		Detail: fmt.Sprintf(
			"privileged operation category %q is switched off for this account (%s, DWORD %s=0 or absent); only the owner enables it with Administrator rights via %s EnableCategory -Category %s -Account %s",
			cat, keyPath, switchName, AdminScriptDisplay, cat, account,
		),
	}
}

// NewRefusal constructs a typed RefusalError for a closed refusal code.
func NewRefusal(code string, cat Category, detail string) *RefusalError {
	return &RefusalError{
		Code:     code,
		Category: cat,
		Detail:   detail,
	}
}

// AsRefusal extracts a *RefusalError from err when present.
func AsRefusal(err error) (*RefusalError, bool) {
	var re *RefusalError
	if errors.As(err, &re) {
		return re, true
	}
	return nil, false
}

// ElevatedAllowEntry describes one owner-approved executable allowed when the
// caller's elevated-run category switch is turned on.
type ElevatedAllowEntry struct {
	Name           string   `json:"name"`
	Program        string   `json:"program"`
	SHA256         string   `json:"sha256,omitempty"`
	AllowArgs      bool     `json:"allowArgs"`
	Folders        []string `json:"folders,omitempty"`
	TimeoutSeconds int      `json:"timeoutSeconds,omitempty"`
}

// StatusResult reports the effective privileged policy state for one caller SID.
type StatusResult struct {
	MasterNoAdmin     bool                 `json:"masterNoAdmin"`
	CallerSID         string               `json:"callerSid"`
	Categories        map[Category]bool    `json:"categories"`
	ElevatedAllowList []ElevatedAllowEntry `json:"elevatedAllowList,omitempty"`
}

// ServiceRequest describes a typed Windows service operation (FILEDO-2017).
type ServiceRequest struct {
	Action     string `json:"action"` // start, stop, restart, set-startup, restore
	Name       string `json:"name,omitempty"`
	Mode       string `json:"mode,omitempty"` // automatic, manual, disabled
	SnapshotID string `json:"snapshotId,omitempty"`
}

// ServiceResult reports the outcome of a typed Windows service operation.
type ServiceResult struct {
	Action       string `json:"action"`
	Name         string `json:"name"`
	PreviousMode string `json:"previousMode,omitempty"`
	Mode         string `json:"mode,omitempty"`
	State        string `json:"state,omitempty"`
	RollbackID   string `json:"rollbackId,omitempty"`
}

// EnvRequest describes a typed machine environment operation (FILEDO-2017).
type EnvRequest struct {
	Action     string `json:"action"` // set, remove, restore
	Name       string `json:"name,omitempty"`
	Value      string `json:"value,omitempty"`
	Expand     bool   `json:"expand,omitempty"`
	SnapshotID string `json:"snapshotId,omitempty"`
}

// EnvResult reports the outcome of a typed machine environment operation.
type EnvResult struct {
	Action     string `json:"action"`
	Name       string `json:"name"`
	Existed    bool   `json:"existed,omitempty"`
	RollbackID string `json:"rollbackId,omitempty"`
}

// FirewallRule describes one FileDO-owned Windows Firewall rule (FILEDO-2018).
type FirewallRule struct {
	Name        string `json:"name"`
	ShortName   string `json:"shortName,omitempty"`
	Direction   string `json:"direction"` // in, out
	Action      string `json:"action"`    // allow, block
	Protocol    string `json:"protocol"`  // tcp, udp, any
	LocalPorts  string `json:"localPorts,omitempty"`
	RemotePorts string `json:"remotePorts,omitempty"`
	Program     string `json:"program,omitempty"`
	Profile     string `json:"profile,omitempty"` // domain, private, public, any
	Group       string `json:"group,omitempty"`
	Owned       bool   `json:"owned"`
}

// FirewallRequest describes a typed Windows Firewall operation (FILEDO-2018).
type FirewallRequest struct {
	Action      string `json:"action"` // add, remove, list
	Name        string `json:"name,omitempty"`
	Direction   string `json:"direction,omitempty"`
	RuleAction  string `json:"ruleAction,omitempty"`
	Protocol    string `json:"protocol,omitempty"`
	LocalPorts  string `json:"localPorts,omitempty"`
	RemotePorts string `json:"remotePorts,omitempty"`
	Program     string `json:"program,omitempty"`
	Profile     string `json:"profile,omitempty"`
}

// FirewallResult reports the outcome of a typed Windows Firewall operation.
type FirewallResult struct {
	Action string         `json:"action"`
	Name   string         `json:"name,omitempty"`
	Rules  []FirewallRule `json:"rules,omitempty"`
}

// HostsEntry maps one validated IP address to one or more ASCII hostnames.
type HostsEntry struct {
	IP        string   `json:"ip"`
	Hostnames []string `json:"hostnames"`
}

// HostsRequest describes a managed hosts-block operation (FILEDO-2018).
type HostsRequest struct {
	Action     string       `json:"action"` // set, remove, restore
	BlockID    string       `json:"blockId,omitempty"`
	Entries    []HostsEntry `json:"entries,omitempty"`
	SnapshotID string       `json:"snapshotId,omitempty"`
}

// HostsResult reports the outcome of a managed hosts-block operation.
type HostsResult struct {
	Action     string `json:"action"`
	BlockID    string `json:"blockId,omitempty"`
	Entries    int    `json:"entries,omitempty"`
	RollbackID string `json:"rollbackId,omitempty"`
}

// InstallerRequest describes a checksum-verified silent installer run (FILEDO-2018).
type InstallerRequest struct {
	Path           string   `json:"path"`
	SHA256         string   `json:"sha256"`
	Args           []string `json:"args,omitempty"`
	TimeoutSeconds int      `json:"timeoutSeconds,omitempty"`
}

// InstallerResult reports the outcome of a silent installer run.
type InstallerResult struct {
	Path      string `json:"path"`
	SHA256    string `json:"sha256"`
	ExitCode  int    `json:"exitCode"`
	TimedOut  bool   `json:"timedOut,omitempty"`
	Stdout    string `json:"stdout,omitempty"`
	Stderr    string `json:"stderr,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
}

// ElevatedRunRequest describes an allow-listed elevated executable run (FILEDO-2019).
type ElevatedRunRequest struct {
	Program        string   `json:"program"`
	Args           []string `json:"args,omitempty"`
	Cwd            string   `json:"cwd,omitempty"`
	SHA256         string   `json:"sha256,omitempty"`
	TimeoutSeconds int      `json:"timeoutSeconds,omitempty"`
}

// ElevatedRunResult reports the outcome of an allow-listed elevated executable run.
type ElevatedRunResult struct {
	MatchedName string `json:"matchedName,omitempty"`
	Program     string `json:"program"`
	SHA256      string `json:"sha256"`
	ExitCode    int    `json:"exitCode"`
	TimedOut    bool   `json:"timedOut,omitempty"`
	Stdout      string `json:"stdout,omitempty"`
	Stderr      string `json:"stderr,omitempty"`
	Truncated   bool   `json:"truncated,omitempty"`
}

// RollbackRequest requests listing or restoring a saved reversal snapshot.
type RollbackRequest struct {
	Action     string `json:"action"` // list, restore
	SnapshotID string `json:"snapshotId,omitempty"`
}

// RollbackResult reports the outcome of a rollback list or restore call.
type RollbackResult struct {
	Action    string          `json:"action"`
	Restored  *RollbackRecord `json:"restored,omitempty"`
	Snapshots []RollbackInfo  `json:"snapshots,omitempty"`
}

// RollbackInfo summarizes one saved reversal snapshot without raw secret state.
type RollbackInfo struct {
	ID         string   `json:"id"`
	CreatedAt  string   `json:"createdAt"`
	Category   Category `json:"category"`
	Action     string   `json:"action"`
	Target     string   `json:"target"`
	Restored   bool     `json:"restored"`
	RestoredAt string   `json:"restoredAt,omitempty"`
}

// RollbackRecord reports the restored snapshot metadata.
type RollbackRecord struct {
	ID       string   `json:"id"`
	Category Category `json:"category"`
	Action   string   `json:"action"`
	Target   string   `json:"target"`
	Restored bool     `json:"restored"`
}

// RawSnapshotState is an alias kept explicit for callers constructing snapshots.
type RawSnapshotState = json.RawMessage

// ValidateSID verifies that sid has strict canonical Windows SID syntax
// (S-1-<digits>(-<digits>)+) with no traversal or extra characters.
func ValidateSID(sid string) error {
	if sid == "" {
		return NewRefusal(RefusalBadRequest, "", "caller SID is required")
	}
	if len(sid) > MaxSIDChars {
		return NewRefusal(RefusalBadRequest, "", fmt.Sprintf("SID exceeds %d characters", MaxSIDChars))
	}
	if !strings.HasPrefix(sid, "S-1-") {
		return NewRefusal(RefusalBadRequest, "", "SID must start with 'S-1-'")
	}
	parts := strings.Split(sid[4:], "-")
	if len(parts) < 2 {
		return NewRefusal(RefusalBadRequest, "", "SID must contain authority and at least one sub-authority")
	}
	for _, p := range parts {
		if p == "" {
			return NewRefusal(RefusalBadRequest, "", "SID contains an empty numeric segment")
		}
		for i := 0; i < len(p); i++ {
			if p[i] < '0' || p[i] > '9' {
				return NewRefusal(RefusalBadRequest, "", "SID must contain only ASCII digits and hyphens after 'S-1-'")
			}
		}
	}
	return nil
}

// ValidateSHA256Hex validates that raw is exactly 64 hexadecimal characters and
// returns its lowercase canonical form.
func ValidateSHA256Hex(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if len(s) != SHA256HexLen {
		return "", NewRefusal(RefusalBadRequest, "", fmt.Sprintf("SHA-256 must be exactly %d hex characters", SHA256HexLen))
	}
	var out [SHA256HexLen]byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= '0' && c <= '9':
			out[i] = c
		case c >= 'a' && c <= 'f':
			out[i] = c
		case c >= 'A' && c <= 'F':
			out[i] = c + ('a' - 'A')
		default:
			return "", NewRefusal(RefusalBadRequest, "", "SHA-256 contains a non-hex character")
		}
	}
	return string(out[:]), nil
}

// ValidateAllowName enforces ^[a-z0-9][a-z0-9._-]{0,63}$ for allow-list names.
func ValidateAllowName(name string) error {
	if name == "" || len(name) > MaxAllowNameChars {
		return NewRefusal(RefusalBadRequest, CategoryElevatedRun, fmt.Sprintf("allow-list name must be 1..%d characters", MaxAllowNameChars))
	}
	first := name[0]
	if !((first >= 'a' && first <= 'z') || (first >= '0' && first <= '9')) {
		return NewRefusal(RefusalBadRequest, CategoryElevatedRun, "allow-list name must start with a lowercase ASCII letter or digit")
	}
	for i := 1; i < len(name); i++ {
		c := name[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '.' || c == '_' || c == '-') {
			return NewRefusal(RefusalBadRequest, CategoryElevatedRun, "allow-list name may contain only lowercase ASCII letters, digits, dot, underscore, and hyphen")
		}
	}
	return nil
}

// ValidateTargetText checks that val is non-empty valid UTF-8 within maxChars
// and contains no NUL or control characters.
func ValidateTargetText(field, val string, maxChars int) error {
	if strings.TrimSpace(val) == "" {
		return NewRefusal(RefusalBadRequest, "", fmt.Sprintf("%s is required", field))
	}
	if !utf8.ValidString(val) {
		return NewRefusal(RefusalBadRequest, "", fmt.Sprintf("%s must be valid UTF-8", field))
	}
	if maxChars > 0 && utf8.RuneCountInString(val) > maxChars {
		return NewRefusal(RefusalBadRequest, "", fmt.Sprintf("%s exceeds %d characters", field, maxChars))
	}
	if strings.ContainsRune(val, 0) {
		return NewRefusal(RefusalBadRequest, "", fmt.Sprintf("%s contains a NUL byte", field))
	}
	if strings.ContainsFunc(val, unicode.IsControl) {
		return NewRefusal(RefusalBadRequest, "", fmt.Sprintf("%s contains a control character", field))
	}
	return nil
}

// ValidateArgs checks separate literal argument arrays for count, length, UTF-8,
// and NUL/control characters.
func ValidateArgs(args []string) error {
	if len(args) > MaxArgs {
		return NewRefusal(RefusalBadRequest, "", fmt.Sprintf("%d arguments supplied; at most %d are allowed", len(args), MaxArgs))
	}
	total := 0
	for i, arg := range args {
		if !utf8.ValidString(arg) {
			return NewRefusal(RefusalBadRequest, "", fmt.Sprintf("argument %d is not valid UTF-8", i+1))
		}
		if strings.ContainsRune(arg, 0) {
			return NewRefusal(RefusalBadRequest, "", fmt.Sprintf("argument %d contains a NUL byte", i+1))
		}
		if strings.ContainsFunc(arg, unicode.IsControl) {
			return NewRefusal(RefusalBadRequest, "", fmt.Sprintf("argument %d contains a control character", i+1))
		}
		n := utf8.RuneCountInString(arg)
		if n > MaxArgChars {
			return NewRefusal(RefusalBadRequest, "", fmt.Sprintf("argument %d exceeds %d characters", i+1, MaxArgChars))
		}
		total += n
		if total > MaxTotalArgChars {
			return NewRefusal(RefusalBadRequest, "", fmt.Sprintf("total argument length exceeds %d characters", MaxTotalArgChars))
		}
	}
	return nil
}

// ValidateAbsoluteLocalPath requires a drive-letter-rooted Windows local path
// with no UNC prefixes, device prefixes, control characters, or '..' segments.
func ValidateAbsoluteLocalPath(field, p string) error {
	if err := ValidateTargetText(field, p, MaxPathChars); err != nil {
		return err
	}
	if strings.HasPrefix(p, `\\`) || strings.HasPrefix(p, "//") {
		return NewRefusal(RefusalBadRequest, "", fmt.Sprintf("%s must be a local drive path, not a UNC or device path", field))
	}
	if len(p) < 3 {
		return NewRefusal(RefusalBadRequest, "", fmt.Sprintf("%s must be an absolute local drive path (e.g. C:\\...)", field))
	}
	drive := p[0]
	isDrive := (drive >= 'A' && drive <= 'Z') || (drive >= 'a' && drive <= 'z')
	if !isDrive || p[1] != ':' || (p[2] != '\\' && p[2] != '/') {
		return NewRefusal(RefusalBadRequest, "", fmt.Sprintf("%s must be an absolute local drive path (e.g. C:\\...)", field))
	}
	rest := p[3:]
	for _, seg := range strings.FieldsFunc(rest, func(r rune) bool { return r == '\\' || r == '/' }) {
		if seg == ".." {
			return NewRefusal(RefusalBadRequest, "", fmt.Sprintf("%s must not contain '..' path segments", field))
		}
	}
	return nil
}

// ValidateSnapshotID enforces 1..128 ASCII chars starting with [A-Za-z0-9] and
// continuing with [A-Za-z0-9_-] to prevent path traversal.
func ValidateSnapshotID(id string) error {
	if id == "" || len(id) > MaxSnapshotIDChars {
		return NewRefusal(RefusalBadRequest, "", fmt.Sprintf("snapshot id must be 1..%d characters", MaxSnapshotIDChars))
	}
	first := id[0]
	if !isASCIIAlphaNum(first) {
		return NewRefusal(RefusalBadRequest, "", "snapshot id must start with an ASCII letter or digit")
	}
	for i := 1; i < len(id); i++ {
		c := id[i]
		if !isASCIIAlphaNum(c) && c != '_' && c != '-' {
			return NewRefusal(RefusalBadRequest, "", "snapshot id may contain only ASCII letters, digits, underscore, and hyphen")
		}
	}
	return nil
}

// ValidateTimeoutSeconds ensures 0 <= sec <= maxSec.
func ValidateTimeoutSeconds(sec, maxSec int) error {
	if maxSec <= 0 {
		maxSec = MaxElevatedTimeoutSeconds
	}
	if sec < 0 || sec > maxSec {
		return NewRefusal(RefusalBadRequest, "", fmt.Sprintf("timeoutSeconds must be between 0 and %d", maxSec))
	}
	return nil
}

func isASCIIAlphaNum(c byte) bool {
	return (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
}
