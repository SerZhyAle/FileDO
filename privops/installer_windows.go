//go:build windows

package privops

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"filedo/supervise"

	"golang.org/x/sys/windows"
)

const (
	// InstallerActionInstall is the narrow silent installer action.
	InstallerActionInstall = "install"
	// DefaultInstallerTimeout bounds silent installs when TimeoutSeconds is 0.
	DefaultInstallerTimeout = 10 * time.Minute
	// DefaultInstallerMaxOutputBytes caps captured stdout and stderr per stream.
	DefaultInstallerMaxOutputBytes int64 = 64 * 1024
)

// ProcessRunRequest describes one verified, shell-free supervised execution.
type ProcessRunRequest struct {
	Program     string
	Args        []string
	Dir         string
	Timeout     time.Duration
	MaxOutput   int64
	VerifiedSHA string
}

// ProcessRunResult reports the outcome of a supervised execution.
type ProcessRunResult struct {
	ExitCode  int
	TimedOut  bool
	Stdout    string
	Stderr    string
	Truncated bool
}

// ProcessRunner abstracts process creation so unit tests verify pre-spawn
// refusals and exact argv assembly without launching real installers.
type ProcessRunner interface {
	Run(ctx context.Context, req ProcessRunRequest) (ProcessRunResult, error)
}

type superviseProcessRunner struct{}

func (superviseProcessRunner) Run(ctx context.Context, req ProcessRunRequest) (ProcessRunResult, error) {
	maxOut := req.MaxOutput
	if maxOut <= 0 {
		maxOut = DefaultInstallerMaxOutputBytes
	}
	tmpDir, err := os.MkdirTemp("", "filedo-priv-inst-*")
	if err != nil {
		return ProcessRunResult{}, fmt.Errorf("create installer log directory: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	stdoutPath := filepath.Join(tmpDir, "stdout.log")
	stderrPath := filepath.Join(tmpDir, "stderr.log")
	res, err := supervise.Run(ctx, supervise.Config{
		Program:     req.Program,
		Args:        req.Args,
		Dir:         req.Dir,
		LogPath:     stdoutPath,
		ErrLogPath:  stderrPath,
		Timeout:     req.Timeout,
		MaxLogBytes: maxOut,
		NoWindow:    true,
	})
	if err != nil && res.Status == supervise.StatusDidNotStart {
		return ProcessRunResult{}, err
	}
	stdout, stdoutTrunc := readBoundedText(stdoutPath, maxOut)
	stderr, stderrTrunc := readBoundedText(stderrPath, maxOut)
	return ProcessRunResult{
		ExitCode:  res.ExitCode,
		TimedOut:  res.Status == supervise.StatusTimedOut,
		Stdout:    stdout,
		Stderr:    stderr,
		Truncated: res.LogTruncated || stdoutTrunc || stderrTrunc,
	}, nil
}

func readBoundedText(path string, maxBytes int64) (string, bool) {
	f, err := os.Open(path)
	if err != nil {
		return "", false
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return "", false
	}
	if int64(len(data)) > maxBytes {
		return string(data[:maxBytes]), true
	}
	return string(data), false
}

// hashRegularFileNoReparse opens path without following leaf reparse points,
// confirms it is a regular file, and returns its lowercase SHA-256 hex digest.
func hashRegularFileNoReparse(path string, cat Category) (string, error) {
	p16, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return "", NewRefusal(RefusalBadRequest, cat, fmt.Sprintf("invalid path %q: %v", path, err))
	}
	h, err := windows.CreateFile(
		p16,
		windows.GENERIC_READ,
		windows.FILE_SHARE_READ,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT,
		0,
	)
	if err != nil {
		return "", NewRefusal(RefusalFailed, cat, fmt.Sprintf("open %q for checksum verification: %v", path, err))
	}
	f := os.NewFile(uintptr(h), path)
	defer f.Close()

	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return "", NewRefusal(RefusalFailed, cat, fmt.Sprintf("inspect %q: %v", path, err))
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return "", NewRefusal(RefusalNotAllowed, cat, fmt.Sprintf("target %q is a reparse point/symlink", path))
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0 {
		return "", NewRefusal(RefusalBadRequest, cat, fmt.Sprintf("target %q must be a file, not a directory", path))
	}

	hasher := sha256.New()
	if _, err := io.Copy(hasher, f); err != nil {
		return "", NewRefusal(RefusalFailed, cat, fmt.Sprintf("hash %q: %v", path, err))
	}
	return hex.EncodeToString(hasher.Sum(nil)), nil
}

// InstallerController verifies mandatory SHA-256 checksums before executing
// local .msi or .exe installers silently under supervise.Run.
type InstallerController struct {
	Runner         ProcessRunner
	DefaultTimeout time.Duration
	MaxOutputBytes int64
	SystemRoot     string
}

// DefaultInstallerController returns a controller backed by supervise.Run.
func DefaultInstallerController() *InstallerController {
	return &InstallerController{
		Runner:         superviseProcessRunner{},
		DefaultTimeout: DefaultInstallerTimeout,
		MaxOutputBytes: DefaultInstallerMaxOutputBytes,
		SystemRoot:     windowsSystemRoot(),
	}
}

func (c *InstallerController) runner() ProcessRunner {
	if c != nil && c.Runner != nil {
		return c.Runner
	}
	return superviseProcessRunner{}
}

func (c *InstallerController) defaultTimeout() time.Duration {
	if c != nil && c.DefaultTimeout > 0 {
		maxDur := time.Duration(MaxElevatedTimeoutSeconds) * time.Second
		if c.DefaultTimeout > maxDur {
			return maxDur
		}
		return c.DefaultTimeout
	}
	return DefaultInstallerTimeout
}

func (c *InstallerController) maxOutputBytes() int64 {
	if c != nil && c.MaxOutputBytes > 0 {
		return c.MaxOutputBytes
	}
	return DefaultInstallerMaxOutputBytes
}

func (c *InstallerController) systemRoot() string {
	if c != nil && strings.TrimSpace(c.SystemRoot) != "" {
		return c.SystemRoot
	}
	return windowsSystemRoot()
}

// FormatInstallerAuditSummary produces a masked audit summary carrying the
// verified SHA-256 checksum and redacted literal args.
func FormatInstallerAuditSummary(req InstallerRequest, verifiedSHA256 string) string {
	parts := []string{"install", strings.TrimSpace(req.Path)}
	if verifiedSHA256 != "" {
		parts = append(parts, "sha256="+strings.ToLower(strings.TrimSpace(verifiedSHA256)))
	}
	if len(req.Args) > 0 {
		parts = append(parts, "args="+FormatMaskedArgs(req.Args))
	}
	return SanitizeSummary(strings.Join(parts, " "))
}

// Execute validates req, verifies the installer's SHA-256 checksum before any
// process is started, and runs it silently with separate literal arguments.
func (c *InstallerController) Execute(ctx context.Context, callerSID string, req InstallerRequest) (InstallerResult, error) {
	if err := ctx.Err(); err != nil {
		return InstallerResult{}, err
	}
	_ = callerSID

	if err := ValidateAbsoluteLocalPath("path", req.Path); err != nil {
		return InstallerResult{}, rewrapRefusalCategory(err, CategoryInstaller)
	}
	cleanPath := filepath.Clean(req.Path)
	ext := strings.ToLower(filepath.Ext(cleanPath))
	if ext != ".msi" && ext != ".exe" {
		return InstallerResult{}, NewRefusal(RefusalBadRequest, CategoryInstaller,
			fmt.Sprintf("unsupported installer extension %q (want .msi or .exe)", ext))
	}
	if strings.TrimSpace(req.SHA256) == "" {
		return InstallerResult{}, NewRefusal(RefusalBadRequest, CategoryInstaller,
			"expected sha256 checksum is required for silent installer execution")
	}
	expectedSHA, err := ValidateSHA256Hex(req.SHA256)
	if err != nil {
		return InstallerResult{}, rewrapRefusalCategory(err, CategoryInstaller)
	}
	if err := ValidateArgs(req.Args); err != nil {
		return InstallerResult{}, rewrapRefusalCategory(err, CategoryInstaller)
	}
	if err := ValidateTimeoutSeconds(req.TimeoutSeconds, MaxElevatedTimeoutSeconds); err != nil {
		return InstallerResult{}, rewrapRefusalCategory(err, CategoryInstaller)
	}

	if err := checkNoReparsePoints(cleanPath, CategoryInstaller, "installer path", false); err != nil {
		return InstallerResult{}, err
	}
	actualSHA, err := hashRegularFileNoReparse(cleanPath, CategoryInstaller)
	if err != nil {
		return InstallerResult{}, err
	}
	if subtle.ConstantTimeCompare([]byte(actualSHA), []byte(expectedSHA)) != 1 {
		return InstallerResult{}, NewRefusal(RefusalChecksumMismatch, CategoryInstaller,
			fmt.Sprintf("installer checksum mismatch for %q: expected %s, got %s", cleanPath, expectedSHA, actualSHA))
	}

	timeout := c.defaultTimeout()
	if req.TimeoutSeconds > 0 {
		timeout = time.Duration(req.TimeoutSeconds) * time.Second
	}

	var runReq ProcessRunRequest
	if ext == ".msi" {
		args := make([]string, 0, 4+len(req.Args))
		args = append(args, "/i", cleanPath, "/qn", "/norestart")
		args = append(args, req.Args...)
		runReq = ProcessRunRequest{
			Program:     filepath.Join(c.systemRoot(), "System32", "msiexec.exe"),
			Args:        args,
			Timeout:     timeout,
			MaxOutput:   c.maxOutputBytes(),
			VerifiedSHA: actualSHA,
		}
	} else {
		args := make([]string, len(req.Args))
		copy(args, req.Args)
		runReq = ProcessRunRequest{
			Program:     cleanPath,
			Args:        args,
			Timeout:     timeout,
			MaxOutput:   c.maxOutputBytes(),
			VerifiedSHA: actualSHA,
		}
	}

	runRes, err := c.runner().Run(ctx, runReq)
	if err != nil {
		return InstallerResult{
			Path:   cleanPath,
			SHA256: actualSHA,
		}, fmt.Errorf("run installer %q: %w", cleanPath, err)
	}
	return InstallerResult{
		Path:      cleanPath,
		SHA256:    actualSHA,
		ExitCode:  runRes.ExitCode,
		TimedOut:  runRes.TimedOut,
		Stdout:    runRes.Stdout,
		Stderr:    runRes.Stderr,
		Truncated: runRes.Truncated,
	}, nil
}
