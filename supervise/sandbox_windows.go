//go:build windows

package supervise

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/sys/windows"

	"filedo/fsx"
	"filedo/sandbox"
)

// SandboxHintStyle selects which parameter names appear in sandbox denial hints.
type SandboxHintStyle string

const (
	// SandboxHintAPI names the Go API fields (ReadOnlyPaths, ReadWritePaths, AllowNetwork).
	SandboxHintAPI SandboxHintStyle = ""
	// SandboxHintCLI names the `filedo run` flags (--sandbox-ro, --sandbox-rw, --sandbox-net).
	SandboxHintCLI SandboxHintStyle = "cli"
	// SandboxHintMCPScript names the HKLM McpScripts registry values (SandboxReadOnly, SandboxReadWrite, SandboxNet).
	SandboxHintMCPScript SandboxHintStyle = "mcp-script"
)

func sandboxHintNames(style SandboxHintStyle) (ro, rw, net string) {
	switch style {
	case SandboxHintCLI:
		return "--sandbox-ro", "--sandbox-rw", "--sandbox-net"
	case SandboxHintMCPScript:
		return "SandboxReadOnly", "SandboxReadWrite", "SandboxNet"
	default:
		return "ReadOnlyPaths", "ReadWritePaths", "AllowNetwork"
	}
}

// ErrSandboxUnavailable aliases sandbox.ErrTierUnavailable so callers can
// match unavailable isolation tiers (such as vm) via either package.
var ErrSandboxUnavailable = sandbox.ErrTierUnavailable

const (
	ntStatusNoMemory         uint32 = 0xC0000017
	ntStatusCommitmentLimit  uint32 = 0xC000012D
	ntStatusAccessDenied     uint32 = 0xC0000022
	memoryNearCapNumerator   uint64 = 85
	memoryNearCapDenominator uint64 = 100
)

func isZeroSandboxConfig(cfg sandbox.Config) bool {
	return cfg.Tier == "" &&
		cfg.MaxMemoryBytes == 0 &&
		cfg.MaxProcesses == 0 &&
		cfg.CPURatePercent == 0 &&
		len(cfg.ReadOnlyPaths) == 0 &&
		len(cfg.ReadWritePaths) == 0 &&
		!cfg.AllowNetwork
}

func prepareSandboxConfig(cfg Config) (norm sandbox.Config, active bool, err error) {
	if isZeroSandboxConfig(cfg.Sandbox) {
		return sandbox.Config{}, false, nil
	}
	if cfg.Sandbox.EffectiveTier() == sandbox.TierVM {
		norm, err = sandbox.ValidateVMConfig(cfg.Sandbox)
		if err != nil {
			return sandbox.Config{}, false, err
		}
		if cfg.KeepDescendants {
			return norm, true, fmt.Errorf("%w: KeepDescendants cannot be combined with sandbox tier %s", sandbox.ErrInvalidConfig, norm.Tier)
		}
		if len(cfg.StdinData) > 0 || cfg.StdinPath != "" {
			return norm, true, fmt.Errorf("%w: stdin is not supported for sandbox tier %s", sandbox.ErrInvalidConfig, norm.Tier)
		}
		if err := checkVMAvailable(); err != nil {
			return norm, true, err
		}
		return norm, true, nil
	}
	norm, err = cfg.Sandbox.Normalize()
	if err != nil {
		return sandbox.Config{}, false, err
	}
	if norm.Tier.Active() && cfg.KeepDescendants {
		return norm, true, fmt.Errorf("%w: KeepDescendants cannot be combined with sandbox tier %s", sandbox.ErrInvalidConfig, norm.Tier)
	}
	return norm, norm.Tier.Active(), nil
}

func sandboxLaunchProgram(program string, args []string, dir string) (string, []string, string) {
	if batchPath, ok := resolveBatchFile(program, dir); ok {
		system, err := windows.GetSystemDirectory()
		if err != nil {
			return program, args, batchPath
		}
		// Use "call" so cmd.exe enters the batch interpreter directly; under AppContainer,
		// direct "cmd.exe /c <bat>" fails with "Access is denied." even with read access.
		outArgs := make([]string, 0, len(args)+3)
		outArgs = append(outArgs, "/c", "call", batchPath)
		outArgs = append(outArgs, args...)
		return filepath.Join(system, "cmd.exe"), outArgs, batchPath
	}
	if scriptPath, argIdx, ok := resolvePowerShellScriptArg(program, args, dir); ok {
		outArgs := args
		if !filepath.IsAbs(args[argIdx]) && dir == "" {
			outArgs = slices.Clone(args)
			outArgs[argIdx] = scriptPath
		}
		return program, outArgs, scriptPath
	}
	return program, args, ""
}

func resolvePowerShellScriptArg(program string, args []string, dir string) (scriptPath string, argIdx int, ok bool) {
	switch strings.ToLower(filepath.Base(program)) {
	case "pwsh", "pwsh.exe", "powershell", "powershell.exe":
	default:
		return "", -1, false
	}
	for i := 0; i < len(args); i++ {
		switch strings.ToLower(args[i]) {
		case "-command", "-c", "-encodedcommand", "-e", "-ec", "-encodedarguments", "-ea":
			return "", -1, false
		case "-workingdirectory", "-wd", "-executionpolicy", "-ep", "-inputformat", "-if",
			"-outputformat", "-of", "-windowstyle", "-w", "-configurationname", "-config",
			"-settingsfile", "-custompipename", "-version", "-v":
			i++
			continue
		case "-file", "-f":
			if i+1 >= len(args) {
				return "", -1, false
			}
			candidate := args[i+1]
			if !strings.EqualFold(filepath.Ext(candidate), ".ps1") {
				return "", -1, false
			}
			resolved := candidate
			if !filepath.IsAbs(resolved) && dir != "" {
				resolved = filepath.Join(dir, resolved)
			}
			abs, err := filepath.Abs(resolved)
			if err != nil {
				return "", -1, false
			}
			info, err := os.Stat(abs)
			if err != nil || !info.Mode().IsRegular() {
				return "", -1, false
			}
			return abs, i + 1, true
		}
	}
	return "", -1, false
}

// withStrictStartedFileGrant adds a read-only grant for a started script file
// under the strict tier when existing grants do not already cover it.
func withStrictStartedFileGrant(cfg sandbox.Config, file string) sandbox.Config {
	if cfg.Tier != sandbox.TierStrict || file == "" {
		return cfg
	}
	for _, dir := range slices.Concat(cfg.ReadOnlyPaths, cfg.ReadWritePaths) {
		if strings.EqualFold(filepath.Clean(file), filepath.Clean(dir)) {
			return cfg
		}
		if inside, err := fsx.Within(file, dir); err == nil && inside {
			return cfg
		}
	}
	cfg.ReadOnlyPaths = append(slices.Clone(cfg.ReadOnlyPaths), file)
	return cfg
}

func waitSandboxedProcess(handle windows.Handle) (int, error) {
	ev, err := windows.WaitForSingleObject(handle, windows.INFINITE)
	if err != nil {
		return -1, fmt.Errorf("wait sandboxed process: %w", err)
	}
	if ev != windows.WAIT_OBJECT_0 {
		return -1, fmt.Errorf("wait sandboxed process: unexpected wait result %d", ev)
	}
	var code uint32
	if err := windows.GetExitCodeProcess(handle, &code); err != nil {
		return -1, fmt.Errorf("read sandboxed exit code: %w", err)
	}
	return int(code), nil
}

func applySandboxRefusal(res *Result, raw sandbox.Config, norm sandbox.Config, err error) {
	tier := string(norm.Tier)
	if tier == "" {
		tier = strings.ToLower(strings.TrimSpace(string(raw.Tier)))
	}
	if tier != "" {
		res.SandboxTier = tier
	}
	res.SandboxDenied = true
	if tier != "" {
		res.SandboxNote = fmt.Sprintf("sandbox (%s): %v", tier, err)
	} else {
		res.SandboxNote = fmt.Sprintf("sandbox: %v", err)
	}
}

func annotateSandboxOutcome(res *Result, cfg sandbox.Config, hintStyle SandboxHintStyle) {
	if !cfg.Tier.Active() {
		return
	}
	res.SandboxTier = string(cfg.Tier)
	if res.Status != StatusFailed {
		return
	}

	roName, rwName, netName := sandboxHintNames(hintStyle)

	var b strings.Builder
	for _, line := range res.Tail {
		b.WriteString(line)
		b.WriteByte('\n')
	}
	for _, e := range res.Errors {
		b.WriteString(e.Text)
		b.WriteByte('\n')
	}
	lower := strings.ToLower(colourCodes.ReplaceAllString(b.String(), ""))

	// 1. Explicit memory-cap hit.
	if cfg.MaxMemoryBytes > 0 && (isMemoryExitCode(res.ExitCode) || hasMemoryCapText(lower)) {
		res.SandboxDenied = true
		res.SandboxNote = formatMemoryCapNote(cfg.Tier, cfg.MaxMemoryBytes, res.PeakMemoryBytes)
		return
	}

	// 2. Explicit active-process limit hit.
	if cfg.MaxProcesses > 0 && hasProcessLimitText(lower) {
		res.SandboxDenied = true
		res.SandboxNote = fmt.Sprintf("sandbox (%s): process creation was blocked by the sandbox active-process limit (%d)", cfg.Tier, cfg.MaxProcesses)
		return
	}

	// 3. Network failure on strict or vm tier. Check loopback FIRST so we never blame
	// the network switch for host-isolation loopback behavior.
	if cfg.Tier == sandbox.TierStrict {
		if hasLoopbackTarget(lower) && hasNetworkFailureText(lower) {
			res.SandboxDenied = true
			res.SandboxNote = "sandbox (strict): connection to a local loopback address failed; Windows AppContainer blocks connections to listeners on the same computer regardless of the network setting"
			return
		}
		if hasNetworkDeniedText(lower) {
			res.SandboxDenied = true
			if !cfg.AllowNetwork {
				res.SandboxNote = fmt.Sprintf("sandbox (strict): outbound network access was blocked because network is disabled for this strict sandbox run (enable %s for outbound connections; connections to listeners on this same computer remain blocked by Windows AppContainer)", netName)
			} else {
				res.SandboxNote = "sandbox (strict): socket connection was refused under the strict AppContainer sandbox (Windows AppContainer blocks connections to listeners on the same computer even when network is enabled)"
			}
			return
		}
	} else if cfg.Tier == sandbox.TierVM {
		if hasLoopbackTarget(lower) && hasVMNetworkFailureText(lower) {
			res.SandboxDenied = true
			res.SandboxNote = "sandbox (vm): connection to a loopback address failed inside the disposable VM; localhost inside Windows Sandbox is isolated from listeners on the host computer"
			return
		}
		if !cfg.AllowNetwork && hasVMNetworkFailureText(lower) {
			res.SandboxDenied = true
			res.SandboxNote = fmt.Sprintf("sandbox (vm): network access failed because networking is disabled for this disposable Windows Sandbox VM (enable %s to allow network access)", netName)
			return
		}
		if cfg.AllowNetwork && hasNetworkDeniedText(lower) {
			res.SandboxDenied = true
			res.SandboxNote = "sandbox (vm): network access was refused inside the disposable Windows Sandbox VM"
			return
		}
	}

	// 4. Access-denied under the active isolation tier.
	if uint32(res.ExitCode) == ntStatusAccessDenied || hasAccessDeniedText(lower) ||
		(cfg.Tier == sandbox.TierVM && containsAny(lower, "write protected", "read-only file system")) {
		res.SandboxDenied = true
		switch cfg.Tier {
		case sandbox.TierLight:
			res.SandboxNote = fmt.Sprintf("sandbox (light): access was denied under the light Low-IL restricted sandbox; grant explicit %s for folders this command must modify", rwName)
		case sandbox.TierVM:
			res.SandboxNote = fmt.Sprintf("sandbox (vm): access was denied inside the disposable Windows Sandbox VM; mount required host folders explicitly with %s or %s", roName, rwName)
		default:
			res.SandboxNote = fmt.Sprintf("sandbox (strict): access was denied under the strict AppContainer sandbox; grant explicit %s or %s for folders this command must access", roName, rwName)
		}
		return
	}

	// 5. Fallback: peak committed memory near the configured cap.
	if cfg.MaxMemoryBytes > 0 && res.PeakMemoryBytes >= uint64(cfg.MaxMemoryBytes)*memoryNearCapNumerator/memoryNearCapDenominator {
		res.SandboxDenied = true
		res.SandboxNote = formatMemoryCapNote(cfg.Tier, cfg.MaxMemoryBytes, res.PeakMemoryBytes)
		return
	}
}

func isMemoryExitCode(code int) bool {
	u := uint32(code)
	return u == ntStatusNoMemory || u == ntStatusCommitmentLimit
}

func hasMemoryCapText(lower string) bool {
	return containsAny(lower,
		"paging file is too small",
		"error_commitment_limit",
		"commitment limit",
		"status_commitment_limit",
		"status_no_memory",
		"out of memory",
		"not enough memory",
		"cannot allocate memory",
		"outofmemoryexception",
		"std::bad_alloc",
		"memoryerror",
		"mem_cap_hit",
	)
}

func hasProcessLimitText(lower string) bool {
	return containsAny(lower,
		"not enough quota",
		"error_not_enough_quota",
		"status_quota_exceeded",
		"active process limit",
	)
}

func hasLoopbackTarget(lower string) bool {
	return containsAny(lower,
		"127.0.0.1",
		"localhost",
		"[::1]",
		"::1:",
	)
}

func hasNetworkFailureText(lower string) bool {
	return containsAny(lower,
		"wsaeacces",
		"10013",
		"access a socket in a way forbidden",
		"net_forbidden",
		"connectex",
		"dial tcp",
		"dial udp",
		"dial ip",
		"i/o timeout",
		"timed out",
		"connection refused",
		"network is unreachable",
		"socket",
	)
}

func hasNetworkDeniedText(lower string) bool {
	if containsAny(lower, "wsaeacces", "access a socket in a way forbidden", "net_forbidden") {
		return true
	}
	if strings.Contains(lower, "10013") && containsAny(lower, "socket", "connect", "dial", "wsa") {
		return true
	}
	if containsAny(lower, "dial ", "connectex", "socket") && containsAny(lower, "access is denied", "permission denied", "forbidden") {
		return true
	}
	return false
}

func hasVMNetworkFailureText(lower string) bool {
	return hasNetworkFailureText(lower) || hasNetworkDeniedText(lower) || containsAny(lower,
		"no such host",
		"host is unreachable",
		"network is down",
		"could not resolve",
		"unable to resolve",
		"name resolution",
		"getaddrinfo",
		"winsock",
	)
}

// colourCodes matches the terminal colour sequences that PowerShell writes between the words of an error.
var colourCodes = regexp.MustCompile(`\x1b\[[0-9;]*m`)

func hasAccessDeniedText(lower string) bool {
	if containsAny(lower,
		"access is denied",
		"access_denied",
		"access denied",
		"permission denied",
		"unauthorizedaccessexception",
		"error_access_denied",
		"status_access_denied",
		"0x80070005",
		"eacces",
		"eperm",
	) {
		return true
	}
	// .NET, and so PowerShell, puts the path between the words: "Access to the path '..' is denied."
	// PowerShell also breaks a long message anywhere and starts the next line with a bar.
	unwrapped := strings.Join(strings.Fields(strings.ReplaceAll(lower, "|", " ")), " ")
	if strings.Contains(unwrapped, "access to the path") && strings.Contains(unwrapped, "is denied") {
		return true
	}
	return strings.Contains(lower, "privilege") && containsAny(lower, "not held", "required")
}

func containsAny(s string, needles ...string) bool {
	for _, n := range needles {
		if strings.Contains(s, n) {
			return true
		}
	}
	return false
}

func formatMemoryCapNote(tier sandbox.Tier, limitBytes int64, peakBytes uint64) string {
	if peakBytes > 0 {
		return fmt.Sprintf("sandbox (%s): stopped after reaching the sandbox memory limit (%s; peak %s)",
			tier, formatSandboxBytes(limitBytes), formatSandboxBytes(int64(peakBytes)))
	}
	return fmt.Sprintf("sandbox (%s): stopped after reaching the sandbox memory limit (%s)",
		tier, formatSandboxBytes(limitBytes))
}

func formatSandboxBytes(n int64) string {
	const (
		kib = 1024
		mib = 1024 * kib
		gib = 1024 * mib
	)
	switch {
	case n >= gib && n%gib == 0:
		return fmt.Sprintf("%d GiB", n/gib)
	case n >= gib:
		return fmt.Sprintf("%.1f GiB", float64(n)/float64(gib))
	case n >= mib && n%mib == 0:
		return fmt.Sprintf("%d MiB", n/mib)
	case n >= mib:
		return fmt.Sprintf("%.1f MiB", float64(n)/float64(mib))
	case n >= kib && n%kib == 0:
		return fmt.Sprintf("%d KiB", n/kib)
	case n >= kib:
		return fmt.Sprintf("%.1f KiB", float64(n)/float64(kib))
	default:
		return fmt.Sprintf("%d B", n)
	}
}
