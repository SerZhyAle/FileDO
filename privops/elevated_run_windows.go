//go:build windows

package privops

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"filedo/fsx"

	"golang.org/x/sys/windows"
)

const (
	// ElevatedRunActionRun names the execution action in audit summaries.
	ElevatedRunActionRun = "run"
	// DefaultElevatedRunTimeout bounds allow-listed runs when neither the entry
	// nor the request specifies TimeoutSeconds.
	DefaultElevatedRunTimeout = 2 * time.Minute
	// DefaultElevatedRunMaxOutputBytes caps captured stdout and stderr per stream.
	DefaultElevatedRunMaxOutputBytes int64 = 64 * 1024
)

// ElevatedRunController enforces the separate CategoryElevatedRun per-SID owner
// switch, strict canonical allow-list matching, optional SHA-256 pinning, literal
// argument validation, optional cwd folder containment, and supervised execution.
type ElevatedRunController struct {
	Policy         PolicySource
	Runner         ProcessRunner
	DefaultTimeout time.Duration
	MaxOutputBytes int64
}

// PreparedElevatedRun holds a fully verified, ready-to-execute elevated launch.
// Service callers (FILEDO-2020) call Prepare, write the mandatory pre-execution
// audit record containing SHA256 and AuditSummary, and then call RunPrepared.
type PreparedElevatedRun struct {
	MatchedName  string
	Program      string
	Args         []string
	Dir          string
	SHA256       string
	Timeout      time.Duration
	MaxOutput    int64
	AuditSummary string
}

// DefaultElevatedRunController returns a controller backed by the production
// read-only HKLM policy source and supervise.Run.
func DefaultElevatedRunController(noAdminQueries bool) *ElevatedRunController {
	return &ElevatedRunController{
		Policy:         DefaultPolicySource(noAdminQueries),
		Runner:         superviseProcessRunner{},
		DefaultTimeout: DefaultElevatedRunTimeout,
		MaxOutputBytes: DefaultElevatedRunMaxOutputBytes,
	}
}

func (c *ElevatedRunController) policySource() PolicySource {
	if c == nil {
		return DefaultPolicySource(false)
	}
	return c.Policy
}

func (c *ElevatedRunController) runner() ProcessRunner {
	if c != nil && c.Runner != nil {
		return c.Runner
	}
	return superviseProcessRunner{}
}

func (c *ElevatedRunController) defaultTimeout() time.Duration {
	if c != nil && c.DefaultTimeout > 0 {
		maxDur := time.Duration(MaxElevatedTimeoutSeconds) * time.Second
		if c.DefaultTimeout > maxDur {
			return maxDur
		}
		return c.DefaultTimeout
	}
	return DefaultElevatedRunTimeout
}

func (c *ElevatedRunController) maxOutputBytes() int64 {
	if c != nil && c.MaxOutputBytes > 0 {
		return c.MaxOutputBytes
	}
	return DefaultElevatedRunMaxOutputBytes
}

// FormatElevatedRunAuditSummary produces a masked audit summary carrying the
// allow-list entry name, canonical executable path, verified SHA-256 checksum,
// working directory, and redacted literal arguments.
func FormatElevatedRunAuditSummary(req ElevatedRunRequest, matchedName, canonicalProgram, verifiedSHA256 string) string {
	prog := strings.TrimSpace(canonicalProgram)
	if prog == "" {
		prog = strings.TrimSpace(req.Program)
	}
	parts := []string{ElevatedRunActionRun}
	if name := strings.TrimSpace(matchedName); name != "" {
		parts = append(parts, "entry="+name)
	}
	if prog != "" {
		parts = append(parts, prog)
	}
	if sha := strings.ToLower(strings.TrimSpace(verifiedSHA256)); sha != "" {
		parts = append(parts, "sha256="+sha)
	}
	if cwd := strings.TrimSpace(req.Cwd); cwd != "" {
		parts = append(parts, "cwd="+cwd)
	}
	if len(req.Args) > 0 {
		parts = append(parts, "args="+FormatMaskedArgs(req.Args))
	}
	return SanitizeSummary(strings.Join(parts, " "))
}

// Prepare runs all fail-closed policy, canonical path, checksum, argument,
// folder, and timeout checks without spawning any process. On checksum mismatch
// or post-match refusal, MatchedName, Program, and (when computed) SHA256 are
// populated on the returned PreparedElevatedRun for audit logging.
func (c *ElevatedRunController) Prepare(ctx context.Context, callerSID string, req ElevatedRunRequest) (PreparedElevatedRun, error) {
	if err := ctx.Err(); err != nil {
		return PreparedElevatedRun{}, err
	}
	if err := ValidateSID(callerSID); err != nil {
		return PreparedElevatedRun{}, rewrapRefusalCategory(err, CategoryElevatedRun)
	}

	policy, err := c.policySource().CheckCategory(callerSID, CategoryElevatedRun)
	if err != nil {
		return PreparedElevatedRun{}, err
	}

	if err := ValidateAbsoluteLocalPath("program", req.Program); err != nil {
		return PreparedElevatedRun{}, rewrapRefusalCategory(err, CategoryElevatedRun)
	}
	if strings.ContainsAny(req.Program, "*?") {
		return PreparedElevatedRun{}, NewRefusal(RefusalBadRequest, CategoryElevatedRun,
			"program path must not contain wildcards")
	}

	var reqExpectedSHA string
	if strings.TrimSpace(req.SHA256) != "" {
		reqExpectedSHA, err = ValidateSHA256Hex(req.SHA256)
		if err != nil {
			return PreparedElevatedRun{}, rewrapRefusalCategory(err, CategoryElevatedRun)
		}
	}
	if err := ValidateArgs(req.Args); err != nil {
		return PreparedElevatedRun{}, rewrapRefusalCategory(err, CategoryElevatedRun)
	}
	if req.Cwd != "" {
		if err := ValidateAbsoluteLocalPath("cwd", req.Cwd); err != nil {
			return PreparedElevatedRun{}, rewrapRefusalCategory(err, CategoryElevatedRun)
		}
	}
	if err := ValidateTimeoutSeconds(req.TimeoutSeconds, MaxElevatedTimeoutSeconds); err != nil {
		return PreparedElevatedRun{}, rewrapRefusalCategory(err, CategoryElevatedRun)
	}

	targetID, realProgram, err := resolveCanonicalExecutable(req.Program)
	if err != nil {
		return PreparedElevatedRun{}, err
	}

	entry, matched := matchAllowListEntry(policy.ElevatedAllowList, targetID, realProgram)
	if !matched {
		return PreparedElevatedRun{Program: realProgram}, NewRefusal(
			RefusalUnlisted,
			CategoryElevatedRun,
			fmt.Sprintf("executable %q is not in caller %s ElevatedAllowList", realProgram, callerSID),
		)
	}

	actualSHA, err := hashRegularFileNoReparse(realProgram, CategoryElevatedRun)
	if err != nil {
		return PreparedElevatedRun{
			MatchedName: entry.Name,
			Program:     realProgram,
		}, err
	}

	partial := PreparedElevatedRun{
		MatchedName: entry.Name,
		Program:     realProgram,
		SHA256:      actualSHA,
	}

	if strings.TrimSpace(entry.SHA256) != "" {
		entrySHA, err := ValidateSHA256Hex(entry.SHA256)
		if err != nil {
			return partial, NewRefusal(RefusalNotAllowed, CategoryElevatedRun,
				fmt.Sprintf("allow-list entry %q has an invalid pinned SHA-256", entry.Name))
		}
		if subtle.ConstantTimeCompare([]byte(actualSHA), []byte(entrySHA)) != 1 {
			return partial, NewRefusal(RefusalChecksumMismatch, CategoryElevatedRun,
				fmt.Sprintf("executable checksum mismatch for %q (entry %q): expected pinned %s, got %s",
					realProgram, entry.Name, entrySHA, actualSHA))
		}
	}

	if reqExpectedSHA != "" {
		if subtle.ConstantTimeCompare([]byte(actualSHA), []byte(reqExpectedSHA)) != 1 {
			return partial, NewRefusal(RefusalChecksumMismatch, CategoryElevatedRun,
				fmt.Sprintf("executable checksum mismatch for %q: request expected %s, got %s",
					realProgram, reqExpectedSHA, actualSHA))
		}
	}

	if !entry.AllowArgs && len(req.Args) > 0 {
		return partial, NewRefusal(RefusalNotAllowed, CategoryElevatedRun,
			fmt.Sprintf("allow-list entry %q does not allow caller arguments", entry.Name))
	}

	var runDir string
	if req.Cwd == "" {
		if len(entry.Folders) > 0 {
			return partial, NewRefusal(RefusalOutsideFolder, CategoryElevatedRun,
				fmt.Sprintf("allow-list entry %q restricts working folders; an explicit cwd within an allowed folder is required", entry.Name))
		}
	} else {
		cwdClean := filepath.Clean(strings.ReplaceAll(req.Cwd, "/", `\`))
		cwdID, err := fsx.IdentityOf(cwdClean)
		if err != nil {
			if os.IsNotExist(err) || errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
				return partial, NewRefusal(RefusalBadRequest, CategoryElevatedRun,
					fmt.Sprintf("working directory %q does not exist", req.Cwd))
			}
			return partial, NewRefusal(RefusalBadRequest, CategoryElevatedRun,
				fmt.Sprintf("resolve working directory %q: %v", req.Cwd, err))
		}
		if !cwdID.IsDir {
			return partial, NewRefusal(RefusalBadRequest, CategoryElevatedRun,
				fmt.Sprintf("working directory %q must be a directory", req.Cwd))
		}
		realCwd := filepath.Clean(cwdID.Final)
		if err := ValidateAbsoluteLocalPath("resolved cwd", realCwd); err != nil {
			return partial, NewRefusal(RefusalNotAllowed, CategoryElevatedRun,
				fmt.Sprintf("working directory %q resolves outside local drive paths (%q)", req.Cwd, realCwd))
		}
		if len(entry.Folders) > 0 && !withinAnyAllowedFolder(realCwd, entry.Folders) {
			return partial, NewRefusal(RefusalOutsideFolder, CategoryElevatedRun,
				fmt.Sprintf("working directory %q is outside folders allowed by entry %q", req.Cwd, entry.Name))
		}
		runDir = realCwd
	}

	maxHard := time.Duration(MaxElevatedTimeoutSeconds) * time.Second
	var entryMax time.Duration
	if entry.TimeoutSeconds > 0 {
		entryMax = time.Duration(entry.TimeoutSeconds) * time.Second
		if entryMax > maxHard {
			entryMax = maxHard
		}
	}

	var timeout time.Duration
	if req.TimeoutSeconds > 0 {
		timeout = time.Duration(req.TimeoutSeconds) * time.Second
		if entryMax > 0 && timeout > entryMax {
			return partial, NewRefusal(RefusalBadRequest, CategoryElevatedRun,
				fmt.Sprintf("timeoutSeconds %d exceeds allow-list entry %q limit of %d seconds",
					req.TimeoutSeconds, entry.Name, int(entryMax/time.Second)))
		}
	} else if entryMax > 0 {
		timeout = entryMax
	} else {
		timeout = c.defaultTimeout()
	}

	return PreparedElevatedRun{
		MatchedName:  entry.Name,
		Program:      realProgram,
		Args:         append([]string(nil), req.Args...),
		Dir:          runDir,
		SHA256:       actualSHA,
		Timeout:      timeout,
		MaxOutput:    c.maxOutputBytes(),
		AuditSummary: FormatElevatedRunAuditSummary(req, entry.Name, realProgram, actualSHA),
	}, nil
}

// RunPrepared executes a previously verified PreparedElevatedRun via the
// configured ProcessRunner (supervise.Run in production).
func (c *ElevatedRunController) RunPrepared(ctx context.Context, prep PreparedElevatedRun) (ElevatedRunResult, error) {
	if err := ctx.Err(); err != nil {
		return ElevatedRunResult{}, err
	}
	if strings.TrimSpace(prep.Program) == "" || strings.TrimSpace(prep.SHA256) == "" {
		return ElevatedRunResult{}, NewRefusal(RefusalBadRequest, CategoryElevatedRun,
			"prepared elevated run requires canonical program path and verified sha256")
	}
	runRes, err := c.runner().Run(ctx, ProcessRunRequest{
		Program:     prep.Program,
		Args:        append([]string(nil), prep.Args...),
		Dir:         prep.Dir,
		Timeout:     prep.Timeout,
		MaxOutput:   prep.MaxOutput,
		VerifiedSHA: prep.SHA256,
	})
	if err != nil {
		return ElevatedRunResult{
			MatchedName: prep.MatchedName,
			Program:     prep.Program,
			SHA256:      prep.SHA256,
		}, fmt.Errorf("run elevated %q: %w", prep.Program, err)
	}
	return ElevatedRunResult{
		MatchedName: prep.MatchedName,
		Program:     prep.Program,
		SHA256:      prep.SHA256,
		ExitCode:    runRes.ExitCode,
		TimedOut:    runRes.TimedOut,
		Stdout:      runRes.Stdout,
		Stderr:      runRes.Stderr,
		Truncated:   runRes.Truncated,
	}, nil
}

// Execute validates and runs req under the caller's elevated-run policy.
func (c *ElevatedRunController) Execute(ctx context.Context, callerSID string, req ElevatedRunRequest) (ElevatedRunResult, error) {
	prep, err := c.Prepare(ctx, callerSID, req)
	if err != nil {
		return ElevatedRunResult{
			MatchedName: prep.MatchedName,
			Program:     prep.Program,
			SHA256:      prep.SHA256,
		}, err
	}
	return c.RunPrepared(ctx, prep)
}

func resolveCanonicalExecutable(raw string) (fsx.Identity, string, error) {
	cleaned := filepath.Clean(strings.ReplaceAll(raw, "/", `\`))
	targetID, err := fsx.IdentityOf(cleaned)
	if err != nil {
		if os.IsNotExist(err) || errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
			return fsx.Identity{}, "", NewRefusal(RefusalBadRequest, CategoryElevatedRun,
				fmt.Sprintf("target executable %q does not exist", raw))
		}
		return fsx.Identity{}, "", NewRefusal(RefusalFailed, CategoryElevatedRun,
			fmt.Sprintf("resolve target executable %q: %v", raw, err))
	}
	if targetID.IsDir {
		return fsx.Identity{}, "", NewRefusal(RefusalBadRequest, CategoryElevatedRun,
			fmt.Sprintf("target executable %q must be a file, not a directory", raw))
	}
	realProgram := filepath.Clean(targetID.Final)
	if err := ValidateAbsoluteLocalPath("resolved program", realProgram); err != nil {
		return fsx.Identity{}, "", NewRefusal(RefusalNotAllowed, CategoryElevatedRun,
			fmt.Sprintf("target executable %q resolves outside local drive paths (%q)", raw, realProgram))
	}
	return targetID, realProgram, nil
}

func matchAllowListEntry(entries []ElevatedAllowEntry, targetID fsx.Identity, realProgram string) (ElevatedAllowEntry, bool) {
	for _, entry := range entries {
		if strings.ContainsAny(entry.Program, "*?") {
			continue
		}
		if ValidateAbsoluteLocalPath("allow-list program", entry.Program) != nil {
			continue
		}
		entryClean := filepath.Clean(strings.ReplaceAll(entry.Program, "/", `\`))
		p16, err := windows.UTF16PtrFromString(entryClean)
		if err != nil {
			continue
		}
		attrs, err := windows.GetFileAttributes(p16)
		if err != nil || attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
			continue
		}
		entryID, err := fsx.IdentityOf(entryClean)
		if err != nil || entryID.IsDir {
			continue
		}
		entryReal := filepath.Clean(entryID.Final)
		if ValidateAbsoluteLocalPath("allow-list program", entryReal) != nil {
			continue
		}
		if strings.EqualFold(realProgram, entryReal) && targetID.SameObject(entryID) {
			return entry, true
		}
	}
	return ElevatedAllowEntry{}, false
}

func withinAnyAllowedFolder(realCwd string, folders []string) bool {
	for _, folder := range folders {
		if ValidateAbsoluteLocalPath("allow-list folder", folder) != nil {
			continue
		}
		if inside, err := fsx.Within(realCwd, folder); err == nil && inside {
			return true
		}
	}
	return false
}
