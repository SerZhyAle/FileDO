//go:build windows

package privops

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

type fakeProcessRunner struct {
	calls  int
	last   ProcessRunRequest
	result ProcessRunResult
	err    error
}

func (f *fakeProcessRunner) Run(_ context.Context, req ProcessRunRequest) (ProcessRunResult, error) {
	f.calls++
	f.last = req
	return f.result, f.err
}

func writeTestFileAndSHA(t *testing.T, path string, data []byte) string {
	t.Helper()
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func TestInstallerRefusesMissingOrWrongSHA256BeforeSpawn(t *testing.T) {
	dir := t.TempDir()
	msiPath := filepath.Join(dir, "sample.msi")
	goodSHA := writeTestFileAndSHA(t, msiPath, []byte("fake-msi-payload-v1"))
	wrongSHA := strings.Repeat("0", 64)

	runner := &fakeProcessRunner{}
	ctrl := &InstallerController{Runner: runner, SystemRoot: `C:\Windows`}
	ctx := context.Background()
	sid := "S-1-5-21-1-2-3-1001"

	// Missing checksum.
	if _, err := ctrl.Execute(ctx, sid, InstallerRequest{Path: msiPath}); err == nil {
		t.Fatalf("expected error on missing sha256")
	} else if re, ok := AsRefusal(err); !ok || re.Code != RefusalBadRequest || re.Category != CategoryInstaller {
		t.Fatalf("unexpected missing-sha256 refusal: %v", err)
	}

	// Malformed checksum.
	if _, err := ctrl.Execute(ctx, sid, InstallerRequest{Path: msiPath, SHA256: "not-a-sha"}); err == nil {
		t.Fatalf("expected error on malformed sha256")
	} else if re, ok := AsRefusal(err); !ok || re.Code != RefusalBadRequest {
		t.Fatalf("unexpected malformed-sha256 refusal: %v", err)
	}

	// Wrong checksum.
	if _, err := ctrl.Execute(ctx, sid, InstallerRequest{Path: msiPath, SHA256: wrongSHA}); err == nil {
		t.Fatalf("expected error on wrong sha256")
	} else if re, ok := AsRefusal(err); !ok || re.Code != RefusalChecksumMismatch || re.Category != CategoryInstaller {
		t.Fatalf("unexpected checksum-mismatch refusal: %v", err)
	}

	// Tampered file after checksum was recorded.
	if err := os.WriteFile(msiPath, []byte("fake-msi-payload-TAMPERED"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ctrl.Execute(ctx, sid, InstallerRequest{Path: msiPath, SHA256: goodSHA}); err == nil {
		t.Fatalf("expected error on tampered file")
	} else if re, ok := AsRefusal(err); !ok || re.Code != RefusalChecksumMismatch {
		t.Fatalf("unexpected tampered refusal: %v", err)
	}

	if runner.calls != 0 {
		t.Fatalf("runner must never be called on missing/wrong checksum, got %d calls", runner.calls)
	}
}

func TestInstallerRejectsBadPathsAndReparsePoints(t *testing.T) {
	base := t.TempDir()
	realDir := filepath.Join(base, "real")
	if err := os.MkdirAll(realDir, 0o700); err != nil {
		t.Fatal(err)
	}
	realMSI := filepath.Join(realDir, "setup.msi")
	msiSHA := writeTestFileAndSHA(t, realMSI, []byte("msi-bytes"))

	batPath := filepath.Join(realDir, "setup.bat")
	batSHA := writeTestFileAndSHA(t, batPath, []byte("@echo off"))

	junctionDir := filepath.Join(base, "junc")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", junctionDir, realDir).CombinedOutput(); err != nil {
		t.Fatalf("mklink /J failed: %v (%s)", err, string(out))
	}
	t.Cleanup(func() { _ = os.Remove(junctionDir) })

	runner := &fakeProcessRunner{}
	ctrl := &InstallerController{Runner: runner, SystemRoot: `C:\Windows`}
	ctx := context.Background()
	sid := "S-1-5-21-1-2-3-1001"

	cases := []struct {
		name     string
		req      InstallerRequest
		wantCode string
	}{
		{"relative", InstallerRequest{Path: `setup.msi`, SHA256: msiSHA}, RefusalBadRequest},
		{"unc", InstallerRequest{Path: `\\server\share\setup.msi`, SHA256: msiSHA}, RefusalBadRequest},
		{"traversal", InstallerRequest{Path: `C:\tmp\..\setup.msi`, SHA256: msiSHA}, RefusalBadRequest},
		{"bat extension", InstallerRequest{Path: batPath, SHA256: batSHA}, RefusalBadRequest},
		{"missing file", InstallerRequest{Path: filepath.Join(realDir, "missing.msi"), SHA256: msiSHA}, RefusalFailed},
		{"junction parent", InstallerRequest{Path: filepath.Join(junctionDir, "setup.msi"), SHA256: msiSHA}, RefusalNotAllowed},
		{"negative timeout", InstallerRequest{Path: realMSI, SHA256: msiSHA, TimeoutSeconds: -1}, RefusalBadRequest},
		{"arg newline", InstallerRequest{Path: realMSI, SHA256: msiSHA, Args: []string{"A=1\nB=2"}}, RefusalBadRequest},
	}
	for _, tc := range cases {
		_, err := ctrl.Execute(ctx, sid, tc.req)
		re, ok := AsRefusal(err)
		if !ok || re.Code != tc.wantCode || re.Category != CategoryInstaller {
			t.Errorf("%s: got err=%v, want code=%q category=installer", tc.name, err, tc.wantCode)
		}
	}

	t.Run("FileSymlink", func(t *testing.T) {
		linkPath := filepath.Join(base, "link.msi")
		if err := os.Symlink(realMSI, linkPath); err != nil {
			t.Skipf("os.Symlink unavailable without privilege: %v", err)
		}
		_, err := ctrl.Execute(ctx, sid, InstallerRequest{Path: linkPath, SHA256: msiSHA})
		if re, ok := AsRefusal(err); !ok || re.Code != RefusalNotAllowed {
			t.Fatalf("symlink installer: got err=%v, want RefusalNotAllowed", err)
		}
	})

	if runner.calls != 0 {
		t.Fatalf("runner must never be called on rejected paths, got %d calls", runner.calls)
	}
}

func TestInstallerVerifiedMSIAndEXEExecution(t *testing.T) {
	dir := t.TempDir()
	msiPath := filepath.Join(dir, "app.msi")
	msiSHA := writeTestFileAndSHA(t, msiPath, []byte("verified-msi-content"))

	exePath := filepath.Join(dir, "app.exe")
	exeSHA := writeTestFileAndSHA(t, exePath, []byte("verified-exe-content"))

	runner := &fakeProcessRunner{
		result: ProcessRunResult{ExitCode: 0, Stdout: "installed ok", Stderr: ""},
	}
	ctrl := &InstallerController{Runner: runner, SystemRoot: `C:\Windows`}
	ctx := context.Background()
	sid := "S-1-5-21-1-2-3-1001"

	// MSI invocation with uppercase expected SHA-256 and literal args containing spaces / &.
	msiArgs := []string{`INSTALLDIR=C:\Program Files\My App`, `PROP=a & b`}
	resMSI, err := ctrl.Execute(ctx, sid, InstallerRequest{
		Path:           msiPath,
		SHA256:         strings.ToUpper(msiSHA),
		Args:           msiArgs,
		TimeoutSeconds: 120,
	})
	if err != nil {
		t.Fatalf("verified msi failed: %v", err)
	}
	if resMSI.SHA256 != msiSHA || resMSI.ExitCode != 0 || resMSI.Stdout != "installed ok" {
		t.Fatalf("unexpected msi result: %+v", resMSI)
	}
	wantMSIArgs := append([]string{"/i", filepath.Clean(msiPath), "/qn", "/norestart"}, msiArgs...)
	if runner.calls != 1 || !strings.EqualFold(runner.last.Program, `C:\Windows\System32\msiexec.exe`) ||
		!reflect.DeepEqual(runner.last.Args, wantMSIArgs) || runner.last.Timeout != 120*time.Second || runner.last.VerifiedSHA != msiSHA {
		t.Fatalf("unexpected msi runner request: calls=%d req=%+v", runner.calls, runner.last)
	}

	// EXE invocation passes literal args directly to the verified executable.
	exeArgs := []string{"/S", `--dir=C:\My Apps`, `note="a & b"`}
	resEXE, err := ctrl.Execute(ctx, sid, InstallerRequest{
		Path:   exePath,
		SHA256: exeSHA,
		Args:   exeArgs,
	})
	if err != nil {
		t.Fatalf("verified exe failed: %v", err)
	}
	if resEXE.SHA256 != exeSHA {
		t.Fatalf("unexpected exe sha256: %q", resEXE.SHA256)
	}
	if runner.calls != 2 || runner.last.Program != filepath.Clean(exePath) ||
		!reflect.DeepEqual(runner.last.Args, exeArgs) || runner.last.Timeout != DefaultInstallerTimeout {
		t.Fatalf("unexpected exe runner request: calls=%d req=%+v", runner.calls, runner.last)
	}

	// Audit summary must keep verified SHA-256 and mask secret argument values.
	summary := FormatInstallerAuditSummary(InstallerRequest{
		Path: msiPath,
		Args: []string{"API_TOKEN=supersecretvalue", "PASSWORD=hunter2", "/norestart"},
	}, msiSHA)
	if !strings.Contains(summary, "sha256="+msiSHA) {
		t.Errorf("summary %q missing verified sha256", summary)
	}
	if strings.Contains(summary, "supersecretvalue") || strings.Contains(summary, "hunter2") {
		t.Errorf("summary %q leaked raw secret value", summary)
	}
}

func TestInstallerSuperviseRunnerRealProcess(t *testing.T) {
	cmdPath := filepath.Join(windowsSystemRoot(), "System32", "cmd.exe")
	runner := superviseProcessRunner{}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	res, err := runner.Run(ctx, ProcessRunRequest{
		Program:   cmdPath,
		Args:      []string{"/c", "echo", "privops-ok"},
		Timeout:   5 * time.Second,
		MaxOutput: 4096,
	})
	if err != nil {
		t.Fatalf("superviseProcessRunner.Run failed: %v", err)
	}
	if res.ExitCode != 0 || res.TimedOut || !strings.Contains(res.Stdout, "privops-ok") {
		t.Fatalf("unexpected runner result: %+v", res)
	}
}
