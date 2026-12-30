//go:build windows

package sandbox

import (
	"encoding/json"
	"encoding/xml"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func createTestJunction(t *testing.T, linkPath, targetPath string) {
	t.Helper()
	cmd := exec.Command("cmd.exe", "/d", "/c", "mklink", "/J", linkPath, targetPath)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("mklink /J %q %q failed: %v (%s)", linkPath, targetPath, err, strings.TrimSpace(string(out)))
	}
}

func TestValidateVMConfig(t *testing.T) {
	dir := t.TempDir()

	// Valid default config.
	norm, err := ValidateVMConfig(Config{Tier: TierVM})
	if err != nil {
		t.Fatalf("ValidateVMConfig default: %v", err)
	}
	if norm.Tier != TierVM || norm.AllowNetwork || norm.MaxMemoryBytes != 0 {
		t.Fatalf("unexpected default normalized config: %+v", norm)
	}

	// Valid explicit memory rounding up, AllowNetwork=true, canonicalized/deduped paths.
	norm, err = ValidateVMConfig(Config{
		Tier:           "VM",
		AllowNetwork:   true,
		MaxMemoryBytes: MinVMMemoryMB*vmMemoryMiB + 1,
		ReadOnlyPaths:  []string{dir, `\\?\` + dir},
		ReadWritePaths: []string{dir + `/sub/../`},
	})
	if err != nil {
		t.Fatalf("ValidateVMConfig full: %v", err)
	}
	wantMem := int64(MinVMMemoryMB+1) * vmMemoryMiB
	if norm.MaxMemoryBytes != wantMem {
		t.Fatalf("MaxMemoryBytes = %d, want %d", norm.MaxMemoryBytes, wantMem)
	}
	if !norm.AllowNetwork {
		t.Fatalf("expected AllowNetwork=true")
	}
	if len(norm.ReadOnlyPaths) != 1 || norm.ReadOnlyPaths[0] != filepath.Clean(dir) {
		t.Fatalf("ReadOnlyPaths = %v, want [%s]", norm.ReadOnlyPaths, filepath.Clean(dir))
	}
	if len(norm.ReadWritePaths) != 1 || norm.ReadWritePaths[0] != filepath.Clean(dir) {
		t.Fatalf("ReadWritePaths = %v, want [%s]", norm.ReadWritePaths, filepath.Clean(dir))
	}

	invalid := []Config{
		{Tier: TierNone},
		{Tier: TierLight},
		{Tier: TierStrict},
		{Tier: "bogus"},
		{Tier: TierVM, MaxProcesses: 1},
		{Tier: TierVM, CPURatePercent: 50},
		{Tier: TierVM, MaxMemoryBytes: -1},
		{Tier: TierVM, MaxMemoryBytes: 512 * vmMemoryMiB},
		{Tier: TierVM, ReadOnlyPaths: []string{`C:\work\*`}},
		{Tier: TierVM, ReadWritePaths: []string{`C:\work\file.txt:ads`}},
		{Tier: TierVM, ReadOnlyPaths: []string{`\\.\PhysicalDrive0`}},
		{Tier: TierVM, ReadWritePaths: []string{`C:\work\CON`}},
	}
	for i, cfg := range invalid {
		if _, err := ValidateVMConfig(cfg); !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("case %d (%+v): err = %v, want ErrInvalidConfig", i, cfg, err)
		}
	}
}

func TestBuildWSBConfig(t *testing.T) {
	type wsbXML struct {
		XMLName              xml.Name `xml:"Configuration"`
		VGPU                 string   `xml:"vGPU"`
		Networking           string   `xml:"Networking"`
		AudioInput           string   `xml:"AudioInput"`
		VideoInput           string   `xml:"VideoInput"`
		ProtectedClient      string   `xml:"ProtectedClient"`
		PrinterRedirection   string   `xml:"PrinterRedirection"`
		ClipboardRedirection string   `xml:"ClipboardRedirection"`
		MemoryInMB           string   `xml:"MemoryInMB"`
	}

	defaultXML := BuildWSBConfig(Config{Tier: TierVM})
	var parsed wsbXML
	if err := xml.Unmarshal([]byte(defaultXML), &parsed); err != nil {
		t.Fatalf("default XML invalid: %v\n%s", err, defaultXML)
	}
	if parsed.Networking != "Disable" || parsed.VGPU != "Disable" ||
		parsed.AudioInput != "Disable" || parsed.VideoInput != "Disable" ||
		parsed.ProtectedClient != "Enable" || parsed.PrinterRedirection != "Disable" ||
		parsed.ClipboardRedirection != "Disable" || parsed.MemoryInMB != "" {
		t.Fatalf("unexpected default WSB XML: %+v\n%s", parsed, defaultXML)
	}

	netMemXML := BuildWSBConfig(Config{
		Tier:           TierVM,
		AllowNetwork:   true,
		MaxMemoryBytes: 4096 * vmMemoryMiB,
	})
	var parsed2 wsbXML
	if err := xml.Unmarshal([]byte(netMemXML), &parsed2); err != nil {
		t.Fatalf("net/mem XML invalid: %v\n%s", err, netMemXML)
	}
	if parsed2.Networking != "Enable" || parsed2.MemoryInMB != "4096" {
		t.Fatalf("unexpected net/mem WSB XML: %+v\n%s", parsed2, netMemXML)
	}
}

func TestStageVMRun_StagingBinAndPathTranslation(t *testing.T) {
	t.Setenv("FILEDO_STATE_DIR", t.TempDir())

	roDir := t.TempDir()
	rwDir := t.TempDir()
	outsideDir := t.TempDir()
	secretDir := t.TempDir()

	if err := os.WriteFile(filepath.Join(roDir, "in.txt"), []byte("ro"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rwDir, "seed.txt"), []byte("seed"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(secretDir, "secret.txt"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Junction inside rwDir must be skipped during initial staging copy.
	createTestJunction(t, filepath.Join(rwDir, "junc"), secretDir)

	toolPath := filepath.Join(outsideDir, "tool.cmd")
	if err := os.WriteFile(toolPath, []byte("@echo off\r\necho ok\r\n"), 0o700); err != nil {
		t.Fatal(err)
	}

	cfg := Config{
		Tier:           TierVM,
		ReadOnlyPaths:  []string{roDir},
		ReadWritePaths: []string{rwDir},
		MaxMemoryBytes: 2048 * vmMemoryMiB,
	}

	staged, err := StageVMRun(cfg, VMStageOptions{
		ID:      "stage-test-1",
		Program: toolPath,
		Dir:     rwDir,
		Args: []string{
			filepath.Join(roDir, "in.txt"),
			"--out=" + filepath.Join(rwDir, "out.txt"),
			"--plain",
		},
		Env: []string{"MY_FLAG=1"},
	})
	if err != nil {
		t.Fatalf("StageVMRun: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(staged.TempDir) })

	// Check control files and sandbox.wsb exist.
	for _, p := range []string{
		staged.WSBConfigPath,
		filepath.Join(staged.CtrlDir, VMCtrlRunSpec),
		filepath.Join(staged.CtrlDir, VMCtrlRunPS1),
		filepath.Join(staged.CtrlDir, VMCtrlRunScript),
	} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("missing staged file %q: %v", p, err)
		}
	}

	// Standalone non-system program outside granted dirs must be staged in bin/.
	if staged.BinDir == "" || staged.GuestProgram != filepath.Join(VMGuestBinDir, "tool.cmd") {
		t.Fatalf("unexpected bin staging: binDir=%q guestProgram=%q", staged.BinDir, staged.GuestProgram)
	}
	if _, err := os.Stat(filepath.Join(staged.BinDir, "tool.cmd")); err != nil {
		t.Fatalf("staged tool.cmd missing in bin/: %v", err)
	}

	// Path translations.
	if staged.GuestDir != filepath.Join(VMGuestRWRoot, "0") {
		t.Fatalf("GuestDir = %q, want %q", staged.GuestDir, filepath.Join(VMGuestRWRoot, "0"))
	}
	wantArgs := []string{
		filepath.Join(VMGuestRORoot, "0", "in.txt"),
		"--out=" + filepath.Join(VMGuestRWRoot, "0", "out.txt"),
		"--plain",
	}
	if !slices.Equal(staged.GuestArgs, wantArgs) {
		t.Fatalf("GuestArgs = %v, want %v", staged.GuestArgs, wantArgs)
	}

	// Initial file copied, junction skipped.
	if len(staged.RWMounts) != 1 {
		t.Fatalf("RWMounts len = %d, want 1", len(staged.RWMounts))
	}
	stageRW := staged.RWMounts[0].StagePath
	if data, err := os.ReadFile(filepath.Join(stageRW, "seed.txt")); err != nil || string(data) != "seed" {
		t.Fatalf("seed.txt not staged: data=%q err=%v", string(data), err)
	}
	if _, err := os.Lstat(filepath.Join(stageRW, "junc")); !os.IsNotExist(err) {
		t.Fatalf("expected junction to be skipped during staging, err=%v", err)
	}

	// Verify FILEDO_SANDBOX_* env vars and run-spec.json.
	for _, want := range []string{
		"FILEDO_SANDBOX=1",
		"FILEDO_SANDBOX_TIER=vm",
		"FILEDO_SANDBOX_CTRL=" + VMGuestCtrlDir,
		"FILEDO_SANDBOX_DIR=" + filepath.Join(VMGuestRWRoot, "0"),
		"FILEDO_SANDBOX_RO_COUNT=1",
		"FILEDO_SANDBOX_RW_COUNT=1",
		"FILEDO_SANDBOX_BIN=" + VMGuestBinDir,
		"MY_FLAG=1",
	} {
		if !slices.Contains(staged.GuestEnv, want) {
			t.Fatalf("GuestEnv missing %q: %v", want, staged.GuestEnv)
		}
	}

	rawSpec, err := os.ReadFile(filepath.Join(staged.CtrlDir, VMCtrlRunSpec))
	if err != nil {
		t.Fatalf("read run-spec.json: %v", err)
	}
	var spec vmRunSpec
	if err := json.Unmarshal(rawSpec, &spec); err != nil {
		t.Fatalf("unmarshal run-spec.json: %v", err)
	}
	if spec.Program != "cmd.exe" || !strings.Contains(spec.ArgumentsLine, `C:\FileDO\bin\tool.cmd`) {
		t.Fatalf("unexpected run-spec: %+v", spec)
	}

	// System binary (cmd.exe) must NOT stage bin/.
	stagedSys, err := StageVMRun(cfg, VMStageOptions{
		ID:      "stage-test-sys",
		Program: "cmd.exe",
		Args:    []string{"/c", "echo", "hi"},
	})
	if err != nil {
		t.Fatalf("StageVMRun cmd.exe: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(stagedSys.TempDir) })
	if stagedSys.BinDir != "" || stagedSys.GuestProgram != "cmd.exe" {
		t.Fatalf("system binary should not stage bin/: binDir=%q guestProgram=%q", stagedSys.BinDir, stagedSys.GuestProgram)
	}

	// Program inside granted roDir must NOT stage bin/.
	roProg := filepath.Join(roDir, "helper.cmd")
	if err := os.WriteFile(roProg, []byte("@echo off\r\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	stagedGranted, err := StageVMRun(cfg, VMStageOptions{
		ID:      "stage-test-granted",
		Program: roProg,
	})
	if err != nil {
		t.Fatalf("StageVMRun granted program: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(stagedGranted.TempDir) })
	if stagedGranted.BinDir != "" || stagedGranted.GuestProgram != filepath.Join(VMGuestRORoot, "0", "helper.cmd") {
		t.Fatalf("granted program should not stage bin/: binDir=%q guestProgram=%q", stagedGranted.BinDir, stagedGranted.GuestProgram)
	}
}

func TestCollectVMResults_HappyPathAndSecurityRejections(t *testing.T) {
	t.Setenv("FILEDO_STATE_DIR", t.TempDir())

	// Target host dir does not exist initially; CollectVMResults should create it.
	hostParent := t.TempDir()
	hostRW := filepath.Join(hostParent, "out")
	cfg := Config{
		Tier:           TierVM,
		ReadWritePaths: []string{hostRW},
	}
	staged, err := StageVMRun(cfg, VMStageOptions{
		ID:      "collect-happy",
		Program: "cmd.exe",
		Args:    []string{"/c", "echo", "ok"},
	})
	if err != nil {
		t.Fatalf("StageVMRun: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(staged.TempDir) })

	stageRW := staged.RWMounts[0].StagePath
	if err := os.MkdirAll(filepath.Join(stageRW, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stageRW, "result.txt"), []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stageRW, "sub", "nested.txt"), []byte("world!"), 0o600); err != nil {
		t.Fatal(err)
	}

	res, err := CollectVMResults(staged)
	if err != nil {
		t.Fatalf("CollectVMResults: %v", err)
	}
	if res.FilesCopied != 2 || res.DirsCreated != 1 || res.BytesCopied != 11 {
		t.Fatalf("unexpected collect result: %+v", res)
	}
	if got, err := os.ReadFile(filepath.Join(hostRW, "result.txt")); err != nil || string(got) != "hello" {
		t.Fatalf("result.txt = %q (err=%v)", string(got), err)
	}
	if got, err := os.ReadFile(filepath.Join(hostRW, "sub", "nested.txt")); err != nil || string(got) != "world!" {
		t.Fatalf("nested.txt = %q (err=%v)", string(got), err)
	}

	// Reject junction inside staged rw-0/.
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "leak.txt"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	createTestJunction(t, filepath.Join(stageRW, "evil-junc"), outside)
	if _, err := CollectVMResults(staged); err == nil || !strings.Contains(err.Error(), "reparse") {
		t.Fatalf("expected reparse rejection, got: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(hostRW, "evil-junc")); !os.IsNotExist(err) {
		t.Fatalf("evil-junc must not be copied to host, err=%v", err)
	}
	_ = os.Remove(filepath.Join(stageRW, "evil-junc"))

	// Reject host destination reparse point.
	hostLink := filepath.Join(hostParent, "host-junc")
	createTestJunction(t, hostLink, outside)
	badHost := *staged
	badHost.RWMounts = []VMStagedRW{{Index: 0, HostPath: hostLink, StagePath: stageRW}}
	if _, err := CollectVMResults(&badHost); err == nil || !strings.Contains(err.Error(), "reparse") {
		t.Fatalf("expected host reparse rejection, got: %v", err)
	}

	// Reject stage path traversal escaping tempDir.
	escaped := *staged
	escaped.RWMounts = []VMStagedRW{{Index: 0, HostPath: hostRW, StagePath: outside}}
	if _, err := CollectVMResults(&escaped); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig on stage traversal, got: %v", err)
	}

	// Reject invalid host path.
	badPath := *staged
	badPath.RWMounts = []VMStagedRW{{Index: 0, HostPath: `C:\work\*`, StagePath: stageRW}}
	if _, err := CollectVMResults(&badPath); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig on bad host path, got: %v", err)
	}
}
