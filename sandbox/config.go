//go:build windows

package sandbox

import (
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

// Tier selects the Windows process isolation level for a supervised run.
type Tier string

const (
	TierNone   Tier = "none"
	TierLight  Tier = "light"
	TierStrict Tier = "strict"
	TierVM     Tier = "vm"
)

var (
	// ErrTierUnavailable indicates that the requested isolation tier cannot run
	// on this build or host. Callers must fail closed and never fall back to a
	// weaker tier or unsandboxed execution.
	ErrTierUnavailable = errors.New("sandbox tier unavailable")

	// ErrInvalidConfig indicates an invalid sandbox configuration, unsupported
	// option combination, or rejected path grant.
	ErrInvalidConfig = errors.New("invalid sandbox configuration")
)

// Config describes isolation settings for one supervised process launch.
// Grants are always explicit; no hidden profile, SDK, or cache folders are
// added automatically.
type Config struct {
	Tier           Tier     `json:"tier,omitempty"`
	MaxMemoryBytes int64    `json:"maxMemoryBytes,omitempty"`
	MaxProcesses   int      `json:"maxProcesses,omitempty"`
	CPURatePercent int      `json:"cpuRatePercent,omitempty"`
	ReadOnlyPaths  []string `json:"readOnlyPaths,omitempty"`
	ReadWritePaths []string `json:"readWritePaths,omitempty"`
	AllowNetwork   bool     `json:"allowNetwork,omitempty"`
}

// LaunchOptions specifies the command, working directory, environment, and
// explicit stdio handles for launching a process inside a sandbox tier.
type LaunchOptions struct {
	Program        string
	Args           []string
	Dir            string
	Env            []string
	Stdin          windows.Handle
	Stdout         windows.Handle
	Stderr         windows.Handle
	NoWindow       bool
	StartSuspended bool
}

// LaunchInfo carries the active handles and teardown hook returned by a
// sandbox backend after starting a suspended process.
type LaunchInfo struct {
	Tier          Tier           `json:"tier"`
	PID           int            `json:"pid"`
	ProcessHandle windows.Handle `json:"-"`
	ThreadHandle  windows.Handle `json:"-"`
	JobHandle     windows.Handle `json:"-"`
	ContainerName string         `json:"containerName,omitempty"`
	ContainerSID  string         `json:"containerSid,omitempty"`
	TempDir       string         `json:"tempDir,omitempty"`
	JournalID     string         `json:"journalId,omitempty"`
	Teardown      func() error   `json:"-"`
}

// Resume resumes the primary thread of a process launched with StartSuspended
// and closes the thread handle. It is a no-op if already resumed.
func (li *LaunchInfo) Resume() error {
	if li == nil || li.ThreadHandle == 0 {
		return nil
	}
	_, err := windows.ResumeThread(li.ThreadHandle)
	closeErr := windows.CloseHandle(li.ThreadHandle)
	li.ThreadHandle = 0
	if err != nil {
		return fmt.Errorf("resume sandboxed thread: %w", err)
	}
	if closeErr != nil && !errors.Is(closeErr, windows.ERROR_INVALID_HANDLE) {
		return fmt.Errorf("close sandboxed thread handle: %w", closeErr)
	}
	return nil
}

// CloseHandles closes any non-zero process, thread, and job handles held by li
// and clears them to zero. It ignores ERROR_INVALID_HANDLE.
func (li *LaunchInfo) CloseHandles() {
	if li == nil {
		return
	}
	closeIfOpen := func(h *windows.Handle) {
		if *h == 0 || *h == windows.InvalidHandle {
			*h = 0
			return
		}
		_ = windows.CloseHandle(*h)
		*h = 0
	}
	closeIfOpen(&li.ThreadHandle)
	closeIfOpen(&li.ProcessHandle)
	closeIfOpen(&li.JobHandle)
}

// DenialInfo captures readable context when a sandbox refused a launch or a
// running process hit an isolation boundary.
type DenialInfo struct {
	Tier    Tier   `json:"tier"`
	Denied  bool   `json:"denied"`
	Reason  string `json:"reason,omitempty"`
	Message string `json:"message,omitempty"`
}

// ParseTier parses a sandbox tier string case-insensitively. An empty string
// resolves to TierNone.
func ParseTier(raw string) (Tier, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", string(TierNone):
		return TierNone, nil
	case string(TierLight):
		return TierLight, nil
	case string(TierStrict):
		return TierStrict, nil
	case string(TierVM):
		return TierVM, nil
	default:
		return "", fmt.Errorf("%w: unknown sandbox tier %q", ErrInvalidConfig, raw)
	}
}

// Active reports whether the tier applies process isolation.
func (t Tier) Active() bool {
	return t != "" && t != TierNone
}

// EffectiveTier returns the normalized tier name (defaulting empty to TierNone).
func (c Config) EffectiveTier() Tier {
	s := strings.ToLower(strings.TrimSpace(string(c.Tier)))
	if s == "" {
		return TierNone
	}
	return Tier(s)
}

// Validate checks all fail-closed configuration and path-grant rules.
func (c Config) Validate() error {
	_, err := c.Normalize()
	return err
}

// Normalize validates c and returns a copy with canonicalized, deduplicated
// explicit path grants and a canonical tier value.
func (c Config) Normalize() (Config, error) {
	tier, err := ParseTier(string(c.Tier))
	if err != nil {
		return Config{}, err
	}
	if tier == TierVM {
		return ValidateVMConfig(c)
	}
	if c.MaxMemoryBytes < 0 {
		return Config{}, fmt.Errorf("%w: maxMemoryBytes must not be negative (%d)", ErrInvalidConfig, c.MaxMemoryBytes)
	}
	if c.MaxProcesses < 0 {
		return Config{}, fmt.Errorf("%w: maxProcesses must not be negative (%d)", ErrInvalidConfig, c.MaxProcesses)
	}
	if uint64(c.MaxProcesses) > math.MaxUint32 {
		return Config{}, fmt.Errorf("%w: maxProcesses exceeds uint32 maximum (%d)", ErrInvalidConfig, c.MaxProcesses)
	}
	if c.CPURatePercent < 0 || c.CPURatePercent > 100 {
		return Config{}, fmt.Errorf("%w: cpuRatePercent must be within 0..100 (%d)", ErrInvalidConfig, c.CPURatePercent)
	}
	if tier == TierNone {
		if len(c.ReadOnlyPaths) > 0 || len(c.ReadWritePaths) > 0 {
			return Config{}, fmt.Errorf("%w: path grants require tier light, strict, or vm, not none", ErrInvalidConfig)
		}
		if c.AllowNetwork {
			return Config{}, fmt.Errorf("%w: allowNetwork requires tier strict or vm, not none", ErrInvalidConfig)
		}
		if c.MaxMemoryBytes > 0 || c.MaxProcesses > 0 || c.CPURatePercent > 0 {
			return Config{}, fmt.Errorf("%w: resource limits require tier light, strict, or vm, not none", ErrInvalidConfig)
		}
		return Config{Tier: TierNone}, nil
	}
	if c.AllowNetwork && tier != TierStrict {
		return Config{}, fmt.Errorf("%w: allowNetwork is only supported for tier strict or vm, not %s", ErrInvalidConfig, tier)
	}

	ro, err := canonicalizePathList(c.ReadOnlyPaths, "readOnlyPaths")
	if err != nil {
		return Config{}, err
	}
	rw, err := canonicalizePathList(c.ReadWritePaths, "readWritePaths")
	if err != nil {
		return Config{}, err
	}
	return Config{
		Tier:           tier,
		MaxMemoryBytes: c.MaxMemoryBytes,
		MaxProcesses:   c.MaxProcesses,
		CPURatePercent: c.CPURatePercent,
		ReadOnlyPaths:  ro,
		ReadWritePaths: rw,
		AllowNetwork:   c.AllowNetwork,
	}, nil
}

// Launch validates cfg and starts opts.Program in the requested in-process
// sandbox tier (light or strict). It fails closed on invalid configs,
// TierNone, or TierVM (which requires RunVM).
func Launch(cfg Config, opts LaunchOptions) (*LaunchInfo, error) {
	norm, err := cfg.Normalize()
	if err != nil {
		return nil, err
	}
	switch norm.Tier {
	case TierLight:
		return LaunchLight(norm, opts)
	case TierStrict:
		return LaunchStrict(norm, opts)
	case TierVM:
		return nil, fmt.Errorf("%w: tier vm requires RunVM, not Launch", ErrInvalidConfig)
	default:
		return nil, fmt.Errorf("%w: Launch requires an active sandbox tier (light or strict), got %s", ErrInvalidConfig, norm.Tier)
	}
}

func canonicalizePathList(paths []string, field string) ([]string, error) {
	if len(paths) == 0 {
		return nil, nil
	}
	out := make([]string, 0, len(paths))
	seen := make(map[string]struct{}, len(paths))
	for _, raw := range paths {
		canon, err := CanonicalizeGrantPath(raw)
		if err != nil {
			return nil, fmt.Errorf("%w: %s: %v", ErrInvalidConfig, field, err)
		}
		key := strings.ToLower(canon)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, canon)
	}
	return out, nil
}

// CanonicalizeGrantPath validates syntax and returns a cleaned absolute Windows
// path suitable for explicit sandbox grants. It rejects empty paths, control
// characters, wildcards, raw-device namespaces, drive-relative paths, NTFS
// alternate data streams, and reserved DOS device names.
func CanonicalizeGrantPath(raw string) (string, error) {
	for _, r := range raw {
		if r < 0x20 || r == 0x7f {
			return "", fmt.Errorf("%w: path contains control character", ErrInvalidConfig)
		}
	}
	p := strings.TrimSpace(raw)
	if p == "" {
		return "", fmt.Errorf("%w: grant path must not be empty", ErrInvalidConfig)
	}
	p = strings.ReplaceAll(p, "/", `\`)

	if strings.HasPrefix(p, `\??\`) || strings.HasPrefix(p, `\\.\`) {
		return "", fmt.Errorf("%w: raw device path %q is not allowed", ErrInvalidConfig, raw)
	}
	if strings.HasPrefix(p, `\\?\`) {
		rest := p[4:]
		if len(rest) >= 3 && isASCIILetter(rest[0]) && rest[1] == ':' && rest[2] == '\\' {
			p = rest
		} else {
			return "", fmt.Errorf("%w: raw device path %q is not allowed", ErrInvalidConfig, raw)
		}
	}

	if strings.ContainsAny(p, `*?<>|"`) {
		return "", fmt.Errorf("%w: path %q contains invalid or wildcard characters", ErrInvalidConfig, raw)
	}

	if len(p) >= 2 && isASCIILetter(p[0]) && p[1] == ':' {
		if len(p) == 2 || p[2] != '\\' {
			return "", fmt.Errorf("%w: drive-relative or bare drive path %q is not allowed", ErrInvalidConfig, raw)
		}
	}

	if strings.HasPrefix(p, `\\`) {
		server, share, _, ok := splitUNC(p)
		if !ok || server == "" || share == "" {
			return "", fmt.Errorf("%w: incomplete UNC path %q", ErrInvalidConfig, raw)
		}
		if strings.ContainsRune(p, ':') {
			return "", fmt.Errorf("%w: colon is not allowed in UNC path %q", ErrInvalidConfig, raw)
		}
	}

	abs, err := filepath.Abs(p)
	if err != nil {
		return "", fmt.Errorf("%w: resolve path %q: %v", ErrInvalidConfig, raw, err)
	}
	clean := filepath.Clean(abs)
	if strings.HasPrefix(clean, `\??\`) || strings.HasPrefix(clean, `\\.\`) || strings.HasPrefix(clean, `\\?\`) {
		return "", fmt.Errorf("%w: raw device path %q is not allowed", ErrInvalidConfig, raw)
	}

	var rest string
	if len(clean) >= 3 && isASCIILetter(clean[0]) && clean[1] == ':' && clean[2] == '\\' {
		if strings.ContainsRune(clean[2:], ':') {
			return "", fmt.Errorf("%w: alternate data stream path %q is not allowed", ErrInvalidConfig, raw)
		}
		rest = clean[3:]
	} else if strings.HasPrefix(clean, `\\`) {
		if strings.ContainsRune(clean, ':') {
			return "", fmt.Errorf("%w: colon is not allowed in UNC path %q", ErrInvalidConfig, raw)
		}
		_, _, rest, ok := splitUNC(clean)
		if !ok {
			return "", fmt.Errorf("%w: incomplete UNC path %q", ErrInvalidConfig, raw)
		}
		_ = rest
	} else {
		return "", fmt.Errorf("%w: path %q is not a valid absolute Windows path", ErrInvalidConfig, raw)
	}

	if strings.HasPrefix(clean, `\\`) {
		_, _, rest, _ = splitUNC(clean)
	}
	for _, seg := range strings.Split(rest, `\`) {
		if seg == "" {
			continue
		}
		if isReservedDOSDevice(seg) {
			return "", fmt.Errorf("%w: reserved DOS device name in path %q", ErrInvalidConfig, raw)
		}
	}
	return clean, nil
}

func isASCIILetter(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func splitUNC(p string) (server, share, rest string, ok bool) {
	if !strings.HasPrefix(p, `\\`) {
		return "", "", "", false
	}
	body := p[2:]
	parts := strings.SplitN(body, `\`, 3)
	if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
		return "", "", "", false
	}
	if len(parts) == 3 {
		return parts[0], parts[1], parts[2], true
	}
	return parts[0], parts[1], "", true
}

func isReservedDOSDevice(seg string) bool {
	trimmed := strings.TrimRight(seg, " .")
	if trimmed == "" {
		return false
	}
	base := trimmed
	if dot := strings.IndexByte(base, '.'); dot >= 0 {
		base = base[:dot]
	}
	switch strings.ToUpper(base) {
	case "CON", "PRN", "AUX", "NUL",
		"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return true
	default:
		return false
	}
}
