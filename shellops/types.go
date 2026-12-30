// Package shellops implements Windows shell launch, reveal, session detection,
// and read-only handler association queries behind injectable seams for
// deterministic unit testing.
//
// This package uses zero eager init() functions and zero package-level
// regexp.MustCompile calls.
package shellops

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// Shared structured error sentinels for all shellops modules.
var (
	ErrInvalidTarget        = errors.New("shellops: invalid target")
	ErrNotFound             = errors.New("shellops: target not found")
	ErrRefused              = errors.New("shellops: operation refused")
	ErrConfirmationRequired = errors.New("shellops: explicit confirmation required")
	ErrOversized            = errors.New("shellops: payload exceeds size limit")
	ErrSecretDetected       = errors.New("shellops: secret detected in payload")
)

const (
	// Reveal target selectors.
	RevealAppAuto      = "auto"
	RevealAppCommander = "commander"
	RevealAppExplorer  = "explorer"

	// Open result target kinds.
	TargetKindFile = "file"
	TargetKindDir  = "dir"
	TargetKindURL  = "url"

	// Handler query kinds.
	HandlerKindExtension = "extension"
	HandlerKindProtocol  = "protocol"

	// DefaultVerb is the default Windows shell verb when omitted.
	DefaultVerb = "open"

	// NoActiveConsoleSessionID is the sentinel returned by WTSGetActiveConsoleSessionId
	// when no session is currently attached to the physical console.
	NoActiveConsoleSessionID uint32 = 0xFFFFFFFF

	// MaxVerbLen bounds shell verb length.
	MaxVerbLen = 64
)

// SessionStatus describes the current process session relative to the active
// physical console session.
type SessionStatus struct {
	SessionID              uint32 `json:"sessionId"`
	ActiveConsoleSessionID uint32 `json:"activeConsoleSessionId"`
	InteractiveDesktop     bool   `json:"interactiveDesktop"`
	HeadlessWarning        string `json:"headlessWarning,omitempty"`
}

// OpenRequest configures a non-blocking Windows shell open/verb launch.
type OpenRequest struct {
	Target     string `json:"target"`
	Verb       string `json:"verb,omitempty"`
	Parameters string `json:"parameters,omitempty"`
	WorkingDir string `json:"workingDir,omitempty"`
	ShowCmd    int32  `json:"showCmd,omitempty"`
	DryRun     bool   `json:"dryRun,omitempty"`
}

// OpenResult reports the validated or executed shell open outcome.
type OpenResult struct {
	Target      string        `json:"target"`
	Resolved    string        `json:"resolved"`
	TargetKind  string        `json:"targetKind"`
	Verb        string        `json:"verb,omitempty"`
	Parameters  string        `json:"parameters,omitempty"`
	WorkingDir  string        `json:"workingDir,omitempty"`
	DryRun      bool          `json:"dryRun"`
	Launched    bool          `json:"launched"`
	Session     SessionStatus `json:"session"`
	CommandLine string        `json:"commandLine"`
}

// RevealRequest configures revealing a file or folder in Commander or Explorer.
type RevealRequest struct {
	Path   string `json:"path"`
	App    string `json:"app,omitempty"`
	DryRun bool   `json:"dryRun,omitempty"`
}

// RevealResult reports the validated or executed reveal outcome.
type RevealResult struct {
	Path         string        `json:"path"`
	Resolved     string        `json:"resolved"`
	IsDir        bool          `json:"isDir"`
	RequestedApp string        `json:"requestedApp"`
	UsedApp      string        `json:"usedApp"`
	Executable   string        `json:"executable"`
	Args         []string      `json:"args"`
	DryRun       bool          `json:"dryRun"`
	Launched     bool          `json:"launched"`
	Session      SessionStatus `json:"session"`
}

// HandlerRequest configures a strictly read-only file-extension or protocol query.
type HandlerRequest struct {
	Target string `json:"target"`
	Verb   string `json:"verb,omitempty"`
}

// HandlerResult holds read-only Windows shell association metadata.
type HandlerResult struct {
	Target          string `json:"target"`
	QueryKey        string `json:"queryKey"`
	QueryKind       string `json:"queryKind"`
	Verb            string `json:"verb"`
	FriendlyAppName string `json:"friendlyAppName,omitempty"`
	Executable      string `json:"executable,omitempty"`
	Command         string `json:"command,omitempty"`
	ProgID          string `json:"progId,omitempty"`
	ReadOnly        bool   `json:"readOnly"`
}

// IsRawDevicePath reports whether raw refers to a Windows device namespace or
// a non-drive extended-length path (such as \\?\Volume{...} or \\?\GLOBALROOT\...).
// Extended drive paths (\\?\C:\... or \\?\C:) are allowed and return false.
func IsRawDevicePath(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" {
		return false
	}
	if strings.HasPrefix(s, `\\.\`) || strings.HasPrefix(s, `//./`) ||
		strings.HasPrefix(s, `\??\`) || strings.HasPrefix(s, `/??/`) {
		return true
	}
	if strings.HasPrefix(s, `\\?\`) || strings.HasPrefix(s, `//?/`) {
		rest := s[4:]
		if len(rest) >= 2 && isASCIILetter(rest[0]) && rest[1] == ':' {
			if len(rest) == 2 || rest[2] == '\\' || rest[2] == '/' {
				return false
			}
		}
		return true
	}
	return false
}

// ValidateVerb trims surrounding spaces and validates an optional shell verb.
// Control characters anywhere in the raw input are rejected before trimming.
// An empty verb returns "", nil (caller defaults as needed).
func ValidateVerb(raw string) (string, error) {
	if hasAnyControlChar(raw) {
		return "", fmt.Errorf("%w: verb contains control character", ErrInvalidTarget)
	}
	v := strings.TrimSpace(raw)
	if v == "" {
		return "", nil
	}
	if len(v) > MaxVerbLen {
		return "", fmt.Errorf("%w: verb exceeds %d characters", ErrInvalidTarget, MaxVerbLen)
	}
	for i := 0; i < len(v); i++ {
		c := v[i]
		if c == ' ' || c == '\t' {
			return "", fmt.Errorf("%w: verb contains whitespace character", ErrInvalidTarget)
		}
	}
	return v, nil
}

// ValidateURI checks whether raw is a URI and validates its scheme and shape.
// Windows drive paths (e.g. C:\foo) return "", false, nil.
// Dangerous script/data schemes (javascript, vbscript, data) return ErrRefused.
func ValidateURI(raw string) (scheme string, isURI bool, err error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", false, nil
	}
	colon := -1
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == ':' {
			colon = i
			break
		}
		if c == '\\' || c == '/' || c == '?' || c == '#' {
			return "", false, nil
		}
	}
	if colon < 2 {
		return "", false, nil
	}
	cand := s[:colon]
	if !isASCIILetter(cand[0]) {
		return "", false, nil
	}
	for i := 1; i < len(cand); i++ {
		c := cand[i]
		if !isASCIILetter(c) && !isASCIIDigit(c) && c != '+' && c != '.' && c != '-' {
			return "", false, nil
		}
	}

	// From here on, raw has valid URI scheme syntax.
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == 0 || c < 0x20 || c == 0x7F || c == ' ' || c == '\t' {
			return "", true, fmt.Errorf("%w: URI contains control or whitespace character", ErrInvalidTarget)
		}
	}
	u, parseErr := url.Parse(s)
	if parseErr != nil {
		return "", true, fmt.Errorf("%w: invalid URI: %v", ErrInvalidTarget, parseErr)
	}
	scheme = strings.ToLower(u.Scheme)
	switch scheme {
	case "javascript", "vbscript", "data":
		return scheme, true, fmt.Errorf("%w: URI scheme %q is blocked", ErrRefused, scheme)
	case "http", "https", "ftp", "ftps":
		if strings.TrimSpace(u.Host) == "" {
			return scheme, true, fmt.Errorf("%w: URI scheme %q requires a host", ErrInvalidTarget, scheme)
		}
	case "file":
		if u.Path == "" && u.Host == "" {
			return scheme, true, fmt.Errorf("%w: file URI requires a path or host", ErrInvalidTarget)
		}
		trimmed := strings.TrimPrefix(u.Path, "/")
		if IsRawDevicePath(u.Path) || IsRawDevicePath(trimmed) {
			return scheme, true, fmt.Errorf("%w: raw device path in file URI is blocked", ErrRefused)
		}
	default:
		if u.Opaque == "" && u.Host == "" && u.Path == "" {
			return scheme, true, fmt.Errorf("%w: URI scheme %q requires a target", ErrInvalidTarget, scheme)
		}
	}
	return scheme, true, nil
}

func hasControlOrNul(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] == 0 {
			return true
		}
	}
	return false
}

func hasAnyControlChar(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7F {
			return true
		}
	}
	return false
}

func isASCIILetter(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func isASCIIDigit(c byte) bool {
	return c >= '0' && c <= '9'
}
