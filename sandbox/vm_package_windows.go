//go:build windows

package sandbox

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/sys/windows"
)

const (
	// MinVMMemoryMB is the minimum explicit memory setting supported for a
	// disposable Windows Sandbox VM (2 GiB).
	MinVMMemoryMB = 2048

	vmMemoryMiB int64 = 1024 * 1024

	// Guest directory layout inside a disposable Windows Sandbox VM.
	VMGuestRoot    = `C:\FileDO`
	VMGuestCtrlDir = `C:\FileDO\ctrl`
	VMGuestBinDir  = `C:\FileDO\bin`
	VMGuestRORoot  = `C:\FileDO\ro`
	VMGuestRWRoot  = `C:\FileDO\rw`

	// Control files placed in VMGuestCtrlDir.
	VMCtrlStdout    = "stdout.log"
	VMCtrlStderr    = "stderr.log"
	VMCtrlExitCode  = "exitcode.txt"
	VMCtrlRunScript = "run.cmd"
	VMCtrlRunPS1    = "run.ps1"
	VMCtrlRunSpec   = "run-spec.json"
)

// VMShare describes one host directory shared into a Windows Sandbox VM.
type VMShare struct {
	HostPath  string `json:"hostPath"`
	GuestPath string `json:"guestPath"`
	ReadWrite bool   `json:"readWrite"`
}

// VMStageOptions supplies the command, environment, and optional run ID for
// staging a disposable Windows Sandbox run.
type VMStageOptions struct {
	ID      string
	Program string
	Args    []string
	Dir     string
	Env     []string
}

// VMStagedRW pairs a staged read-write folder with its declared host target.
type VMStagedRW struct {
	Index     int    `json:"index"`
	HostPath  string `json:"hostPath"`
	StagePath string `json:"stagePath"`
	GuestPath string `json:"guestPath"`
}

// VMStagedRun holds the host staging artifacts and translated guest command
// parameters produced by StageVMRun.
type VMStagedRun struct {
	ID            string       `json:"id"`
	TempDir       string       `json:"tempDir"`
	WSBConfigXML  string       `json:"wsbConfigXml"`
	WSBConfigPath string       `json:"wsbConfigPath"`
	CtrlDir       string       `json:"ctrlDir"`
	BinDir        string       `json:"binDir,omitempty"`
	StdoutPath    string       `json:"stdoutPath"`
	StderrPath    string       `json:"stderrPath"`
	ExitCodePath  string       `json:"exitCodePath"`
	RunScriptPath string       `json:"runScriptPath"`
	GuestCommand  string       `json:"guestCommand"`
	GuestProgram  string       `json:"guestProgram"`
	GuestArgs     []string     `json:"guestArgs,omitempty"`
	GuestDir      string       `json:"guestDir"`
	GuestEnv      []string     `json:"guestEnv,omitempty"`
	Shares        []VMShare    `json:"shares"`
	RWMounts      []VMStagedRW `json:"rwMounts,omitempty"`
}

// VMCollectResult summarizes files and directories copied back from staged
// read-write folders into their declared host destinations.
type VMCollectResult struct {
	FilesCopied int   `json:"filesCopied"`
	DirsCreated int   `json:"dirsCreated"`
	BytesCopied int64 `json:"bytesCopied"`
}

type vmPathMapping struct {
	host  string
	guest string
}

type vmRunSpec struct {
	Program       string            `json:"program"`
	ArgumentsLine string            `json:"argumentsLine"`
	Dir           string            `json:"dir"`
	Env           map[string]string `json:"env,omitempty"`
	Stdout        string            `json:"stdout"`
	Stderr        string            `json:"stderr"`
	ExitCode      string            `json:"exitCode"`
}

// ValidateVMConfig validates a Config for TierVM fail-closed and returns a
// normalized copy with canonicalized, deduplicated explicit path grants and
// memory rounded up to whole MiB.
func ValidateVMConfig(cfg Config) (Config, error) {
	tier, err := ParseTier(string(cfg.Tier))
	if err != nil {
		return Config{}, err
	}
	if tier != TierVM {
		return Config{}, fmt.Errorf("%w: ValidateVMConfig requires tier vm, got %s", ErrInvalidConfig, tier)
	}
	if cfg.MaxProcesses != 0 {
		return Config{}, fmt.Errorf("%w: maxProcesses is not supported for tier vm", ErrInvalidConfig)
	}
	if cfg.CPURatePercent != 0 {
		return Config{}, fmt.Errorf("%w: cpuRatePercent is not supported for tier vm", ErrInvalidConfig)
	}
	if cfg.MaxMemoryBytes < 0 {
		return Config{}, fmt.Errorf("%w: maxMemoryBytes must not be negative (%d)", ErrInvalidConfig, cfg.MaxMemoryBytes)
	}

	var normMem int64
	if cfg.MaxMemoryBytes > 0 {
		mb := ceilBytesToMiB(cfg.MaxMemoryBytes)
		if mb < MinVMMemoryMB {
			return Config{}, fmt.Errorf("%w: maxMemoryBytes for tier vm must be at least %d MiB (got %d MiB)", ErrInvalidConfig, MinVMMemoryMB, mb)
		}
		if mb > math.MaxInt32 {
			return Config{}, fmt.Errorf("%w: maxMemoryBytes exceeds supported limit (%d MiB)", ErrInvalidConfig, mb)
		}
		normMem = mb * vmMemoryMiB
	}

	ro, err := canonicalizePathList(cfg.ReadOnlyPaths, "readOnlyPaths")
	if err != nil {
		return Config{}, err
	}
	rw, err := canonicalizePathList(cfg.ReadWritePaths, "readWritePaths")
	if err != nil {
		return Config{}, err
	}

	return Config{
		Tier:           TierVM,
		MaxMemoryBytes: normMem,
		ReadOnlyPaths:  ro,
		ReadWritePaths: rw,
		AllowNetwork:   cfg.AllowNetwork,
	}, nil
}

func ceilBytesToMiB(bytes int64) int64 {
	return (bytes-1)/vmMemoryMiB + 1
}

// BuildWSBConfig builds a hardened Windows Sandbox (.wsb) XML descriptor.
// Networking defaults to Disable unless cfg.AllowNetwork is true, and
// MemoryInMB is included only when cfg.MaxMemoryBytes > 0.
func BuildWSBConfig(cfg Config) string {
	networking := "Disable"
	if cfg.AllowNetwork {
		networking = "Enable"
	}
	var b strings.Builder
	b.WriteString("<Configuration>\r\n")
	b.WriteString("  <vGPU>Disable</vGPU>\r\n")
	b.WriteString("  <Networking>")
	b.WriteString(networking)
	b.WriteString("</Networking>\r\n")
	b.WriteString("  <AudioInput>Disable</AudioInput>\r\n")
	b.WriteString("  <VideoInput>Disable</VideoInput>\r\n")
	b.WriteString("  <ProtectedClient>Enable</ProtectedClient>\r\n")
	b.WriteString("  <PrinterRedirection>Disable</PrinterRedirection>\r\n")
	b.WriteString("  <ClipboardRedirection>Disable</ClipboardRedirection>\r\n")
	if cfg.MaxMemoryBytes > 0 {
		b.WriteString("  <MemoryInMB>")
		b.WriteString(strconv.FormatInt(ceilBytesToMiB(cfg.MaxMemoryBytes), 10))
		b.WriteString("</MemoryInMB>\r\n")
	}
	b.WriteString("</Configuration>\r\n")
	return b.String()
}

// StageVMRun prepares <stateDir>/sandbox/tmp-<id>/ with the hardened .wsb
// descriptor, guest runner scripts under ctrl/, optional standalone program
// under bin/, staged rw-<n>/ folders (copying initial files safely while
// skipping reparse points), translated guest command/args/dir, and
// FILEDO_SANDBOX_* environment variables.
func StageVMRun(cfg Config, opts VMStageOptions) (_ *VMStagedRun, retErr error) {
	norm, err := ValidateVMConfig(cfg)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(opts.Program) == "" {
		return nil, fmt.Errorf("%w: program path must not be empty", ErrInvalidConfig)
	}

	id := opts.ID
	if id == "" {
		id, err = NewJournalID()
		if err != nil {
			return nil, err
		}
	}
	if !isSafeJournalID(id) {
		return nil, fmt.Errorf("%w: invalid vm stage id %q", ErrInvalidConfig, id)
	}

	journalDir, err := JournalDir()
	if err != nil {
		return nil, err
	}
	tempDir := filepath.Join(journalDir, tempDirPrefix+id)
	ctrlDir := filepath.Join(tempDir, "ctrl")
	if err := os.MkdirAll(ctrlDir, 0o700); err != nil {
		return nil, fmt.Errorf("create vm staging ctrl dir: %w", err)
	}
	defer func() {
		if retErr != nil {
			_ = os.RemoveAll(tempDir)
		}
	}()

	wsbXML := BuildWSBConfig(norm)
	wsbPath := filepath.Join(tempDir, "sandbox.wsb")
	if err := os.WriteFile(wsbPath, []byte(wsbXML), 0o600); err != nil {
		return nil, fmt.Errorf("write sandbox.wsb: %w", err)
	}

	shares := make([]VMShare, 0, 2+len(norm.ReadOnlyPaths)+len(norm.ReadWritePaths))
	shares = append(shares, VMShare{
		HostPath:  ctrlDir,
		GuestPath: VMGuestCtrlDir,
		ReadWrite: true,
	})

	mappings := make([]vmPathMapping, 0, len(norm.ReadOnlyPaths)+len(norm.ReadWritePaths))
	roGuest := make([]string, 0, len(norm.ReadOnlyPaths))
	for i, hostRO := range norm.ReadOnlyPaths {
		if err := verifyDirNotReparse(hostRO); err != nil {
			return nil, fmt.Errorf("%w: readOnlyPaths[%d] %q: %v", ErrInvalidConfig, i, hostRO, err)
		}
		guestRO := fmt.Sprintf(`%s\%d`, VMGuestRORoot, i)
		shares = append(shares, VMShare{
			HostPath:  hostRO,
			GuestPath: guestRO,
			ReadWrite: false,
		})
		mappings = append(mappings, vmPathMapping{host: hostRO, guest: guestRO})
		roGuest = append(roGuest, guestRO)
	}

	rwMounts := make([]VMStagedRW, 0, len(norm.ReadWritePaths))
	rwGuest := make([]string, 0, len(norm.ReadWritePaths))
	for i, hostRW := range norm.ReadWritePaths {
		stageRW := filepath.Join(tempDir, fmt.Sprintf("rw-%d", i))
		if err := os.MkdirAll(stageRW, 0o700); err != nil {
			return nil, fmt.Errorf("create vm rw stage dir: %w", err)
		}
		if err := stageInitialRWDir(hostRW, stageRW); err != nil {
			return nil, fmt.Errorf("%w: readWritePaths[%d] %q: %v", ErrInvalidConfig, i, hostRW, err)
		}
		guestRW := fmt.Sprintf(`%s\%d`, VMGuestRWRoot, i)
		shares = append(shares, VMShare{
			HostPath:  stageRW,
			GuestPath: guestRW,
			ReadWrite: true,
		})
		rwMounts = append(rwMounts, VMStagedRW{
			Index:     i,
			HostPath:  hostRW,
			StagePath: stageRW,
			GuestPath: guestRW,
		})
		mappings = append(mappings, vmPathMapping{host: hostRW, guest: guestRW})
		rwGuest = append(rwGuest, guestRW)
	}

	sort.Slice(mappings, func(i, j int) bool {
		return len(mappings[i].host) > len(mappings[j].host)
	})

	guestProgram, binDir, err := stageVMProgram(opts.Program, opts.Dir, tempDir, mappings)
	if err != nil {
		return nil, err
	}
	if binDir != "" {
		shares = append(shares, VMShare{
			HostPath:  binDir,
			GuestPath: VMGuestBinDir,
			ReadWrite: false,
		})
	}

	guestDir := translateVMDir(opts.Dir, mappings, rwGuest, roGuest)
	guestArgs := make([]string, len(opts.Args))
	for i, arg := range opts.Args {
		guestArgs[i] = translateVMArg(arg, mappings)
	}

	guestEnv, envMap := buildVMGuestEnv(opts.Env, guestDir, roGuest, rwGuest, binDir != "")

	specProg, specArgs := wrapGuestProgram(guestProgram, guestArgs)
	spec := vmRunSpec{
		Program:       specProg,
		ArgumentsLine: windows.ComposeCommandLine(specArgs),
		Dir:           guestDir,
		Env:           envMap,
		Stdout:        filepath.Join(VMGuestCtrlDir, VMCtrlStdout),
		Stderr:        filepath.Join(VMGuestCtrlDir, VMCtrlStderr),
		ExitCode:      filepath.Join(VMGuestCtrlDir, VMCtrlExitCode),
	}
	specData, err := json.MarshalIndent(spec, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("marshal vm run-spec: %w", err)
	}
	if err := os.WriteFile(filepath.Join(ctrlDir, VMCtrlRunSpec), specData, 0o600); err != nil {
		return nil, fmt.Errorf("write vm run-spec: %w", err)
	}
	if err := os.WriteFile(filepath.Join(ctrlDir, VMCtrlRunPS1), []byte(vmGuestRunnerPS1), 0o600); err != nil {
		return nil, fmt.Errorf("write vm runner script: %w", err)
	}
	runScriptPath := filepath.Join(ctrlDir, VMCtrlRunScript)
	if err := os.WriteFile(runScriptPath, []byte(vmGuestRunnerCMD), 0o600); err != nil {
		return nil, fmt.Errorf("write vm runner cmd: %w", err)
	}

	return &VMStagedRun{
		ID:            id,
		TempDir:       tempDir,
		WSBConfigXML:  wsbXML,
		WSBConfigPath: wsbPath,
		CtrlDir:       ctrlDir,
		BinDir:        binDir,
		StdoutPath:    filepath.Join(ctrlDir, VMCtrlStdout),
		StderrPath:    filepath.Join(ctrlDir, VMCtrlStderr),
		ExitCodePath:  filepath.Join(ctrlDir, VMCtrlExitCode),
		RunScriptPath: runScriptPath,
		GuestCommand:  `cmd.exe /d /c ` + filepath.Join(VMGuestCtrlDir, VMCtrlRunScript),
		GuestProgram:  guestProgram,
		GuestArgs:     guestArgs,
		GuestDir:      guestDir,
		GuestEnv:      guestEnv,
		Shares:        shares,
		RWMounts:      rwMounts,
	}, nil
}

// CollectVMResults copies guest outputs from each staged rw-<n>/ folder back
// into its declared host ReadWritePaths[n]. It fails closed on any symlink,
// reparse point, invalid entry name, type mismatch, or path traversal.
func CollectVMResults(staged *VMStagedRun) (VMCollectResult, error) {
	var total VMCollectResult
	if staged == nil {
		return total, fmt.Errorf("%w: staged vm run is nil", ErrInvalidConfig)
	}
	if strings.TrimSpace(staged.TempDir) == "" || !filepath.IsAbs(staged.TempDir) {
		return total, fmt.Errorf("%w: staged tempDir %q must be an absolute path", ErrInvalidConfig, staged.TempDir)
	}
	if err := verifyDirNotReparse(staged.TempDir); err != nil {
		return total, fmt.Errorf("invalid staged tempDir %q: %w", staged.TempDir, err)
	}
	tempClean := filepath.Clean(staged.TempDir)

	for _, m := range staged.RWMounts {
		hostCanon, err := CanonicalizeGrantPath(m.HostPath)
		if err != nil {
			return total, fmt.Errorf("collect rw[%d] host path: %w", m.Index, err)
		}
		if strings.TrimSpace(m.StagePath) == "" || !filepath.IsAbs(m.StagePath) {
			return total, fmt.Errorf("%w: collect rw[%d] stage path %q must be absolute", ErrInvalidConfig, m.Index, m.StagePath)
		}
		stageClean := filepath.Clean(m.StagePath)
		if !isStrictSubpathOf(stageClean, tempClean) {
			return total, fmt.Errorf("%w: collect rw[%d] stage path %q escapes tempDir %q", ErrInvalidConfig, m.Index, stageClean, tempClean)
		}
		if err := verifyDirNotReparse(stageClean); err != nil {
			return total, fmt.Errorf("collect rw[%d] stage path %q: %w", m.Index, stageClean, err)
		}
		if err := ensureHostResultDir(hostCanon); err != nil {
			return total, fmt.Errorf("collect rw[%d] host path %q: %w", m.Index, hostCanon, err)
		}
		if err := collectDirRecursive(stageClean, hostCanon, hostCanon, &total); err != nil {
			return total, fmt.Errorf("collect rw[%d]: %w", m.Index, err)
		}
	}
	return total, nil
}

func stageVMProgram(program, dir, tempDir string, mappings []vmPathMapping) (guestProgram, binDir string, err error) {
	hasSep := strings.ContainsAny(program, `\/`)
	var resolved string
	if hasSep {
		resolved, err = resolveProgramPath(program, dir)
		if err != nil {
			return "", "", fmt.Errorf("%w: resolve program %q: %v", ErrInvalidConfig, program, err)
		}
	} else {
		found, lerr := exec.LookPath(program)
		if lerr != nil {
			// Bare name not found on host; pass through for guest PATH resolution.
			return program, "", nil
		}
		resolved, err = filepath.Abs(found)
		if err != nil {
			return program, "", nil
		}
	}
	resolved = filepath.Clean(resolved)

	if translated, ok := translateHostPath(resolved, mappings); ok {
		return translated, "", nil
	}
	if isUnderSystemRoot(resolved) {
		if hasSep {
			return resolved, "", nil
		}
		return program, "", nil
	}

	reparse, rerr := isPathReparsePoint(resolved)
	if rerr != nil {
		return "", "", fmt.Errorf("%w: inspect program %q: %v", ErrInvalidConfig, resolved, rerr)
	}
	if reparse {
		return "", "", fmt.Errorf("%w: program %q is a reparse point", ErrInvalidConfig, resolved)
	}
	info, serr := os.Lstat(resolved)
	if serr != nil {
		return "", "", fmt.Errorf("%w: stat program %q: %v", ErrInvalidConfig, resolved, serr)
	}
	if info.IsDir() {
		return "", "", fmt.Errorf("%w: program %q is a directory", ErrInvalidConfig, resolved)
	}

	binDir = filepath.Join(tempDir, "bin")
	if err := os.MkdirAll(binDir, 0o700); err != nil {
		return "", "", fmt.Errorf("create vm bin dir: %w", err)
	}
	base := filepath.Base(resolved)
	dst := filepath.Join(binDir, base)
	if _, err := copyFileAtomic(resolved, dst, info.Mode().Perm()); err != nil {
		return "", "", fmt.Errorf("stage program %q: %w", resolved, err)
	}
	return filepath.Join(VMGuestBinDir, base), binDir, nil
}

func isUnderSystemRoot(path string) bool {
	sysRoot := strings.TrimSpace(os.Getenv("SystemRoot"))
	if sysRoot == "" {
		sysRoot = `C:\Windows`
	}
	sysRoot = filepath.Clean(sysRoot)
	p := filepath.Clean(path)
	return isEqualOrSubpathOf(p, sysRoot)
}

func translateVMDir(dir string, mappings []vmPathMapping, rwGuest, roGuest []string) string {
	if strings.TrimSpace(dir) != "" {
		candidate := dir
		if abs, err := filepath.Abs(candidate); err == nil {
			candidate = abs
		}
		if translated, ok := translateHostPath(filepath.Clean(candidate), mappings); ok {
			return translated
		}
	}
	if len(rwGuest) > 0 {
		return rwGuest[0]
	}
	if len(roGuest) > 0 {
		return roGuest[0]
	}
	return VMGuestRoot
}

func translateVMArg(arg string, mappings []vmPathMapping) string {
	if translated, ok := translateHostPath(arg, mappings); ok {
		return translated
	}
	if eq := strings.IndexByte(arg, '='); eq > 0 && eq+1 < len(arg) {
		rhs := arg[eq+1:]
		if looksLikeWindowsAbsPath(rhs) {
			if translated, ok := translateHostPath(rhs, mappings); ok {
				return arg[:eq+1] + translated
			}
		}
	}
	return arg
}

func looksLikeWindowsAbsPath(s string) bool {
	if len(s) >= 3 && isASCIILetter(s[0]) && s[1] == ':' && (s[2] == '\\' || s[2] == '/') {
		return true
	}
	return strings.HasPrefix(s, `\\`)
}

func translateHostPath(raw string, mappings []vmPathMapping) (string, bool) {
	if !looksLikeWindowsAbsPath(raw) {
		return "", false
	}
	clean := filepath.Clean(strings.ReplaceAll(raw, "/", `\`))
	cleanLower := strings.ToLower(clean)
	for _, m := range mappings {
		hostLower := strings.ToLower(filepath.Clean(m.host))
		if cleanLower == hostLower {
			return m.guest, true
		}
		prefix := withTrailingSep(hostLower)
		if strings.HasPrefix(cleanLower, prefix) {
			rel := clean[len(prefix):]
			if rel == "" {
				return m.guest, true
			}
			return filepath.Join(m.guest, rel), true
		}
	}
	return "", false
}

func buildVMGuestEnv(callerEnv []string, guestDir string, roGuest, rwGuest []string, hasBin bool) ([]string, map[string]string) {
	envMap := make(map[string]string, len(callerEnv)+8+len(roGuest)+len(rwGuest))
	for _, entry := range callerEnv {
		if strings.ContainsAny(entry, "\x00\r\n") {
			continue
		}
		eq := strings.IndexByte(entry, '=')
		if eq <= 0 {
			continue
		}
		envMap[entry[:eq]] = entry[eq+1:]
	}

	envMap["FILEDO_SANDBOX"] = "1"
	envMap["FILEDO_SANDBOX_TIER"] = string(TierVM)
	envMap["FILEDO_SANDBOX_CTRL"] = VMGuestCtrlDir
	envMap["FILEDO_SANDBOX_DIR"] = guestDir
	envMap["FILEDO_SANDBOX_RO_COUNT"] = strconv.Itoa(len(roGuest))
	envMap["FILEDO_SANDBOX_RW_COUNT"] = strconv.Itoa(len(rwGuest))
	if len(roGuest) > 0 {
		envMap["FILEDO_SANDBOX_RO"] = roGuest[0]
		for i, g := range roGuest {
			envMap[fmt.Sprintf("FILEDO_SANDBOX_RO_%d", i)] = g
		}
	}
	if len(rwGuest) > 0 {
		envMap["FILEDO_SANDBOX_RW"] = rwGuest[0]
		for i, g := range rwGuest {
			envMap[fmt.Sprintf("FILEDO_SANDBOX_RW_%d", i)] = g
		}
	}
	if hasBin {
		envMap["FILEDO_SANDBOX_BIN"] = VMGuestBinDir
	}

	keys := make([]string, 0, len(envMap))
	for k := range envMap {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	list := make([]string, 0, len(keys))
	for _, k := range keys {
		list = append(list, k+"="+envMap[k])
	}
	return list, envMap
}

func wrapGuestProgram(guestProgram string, guestArgs []string) (string, []string) {
	ext := strings.ToLower(filepath.Ext(guestProgram))
	switch ext {
	case ".cmd", ".bat":
		args := make([]string, 0, 3+len(guestArgs))
		args = append(args, "/d", "/c", guestProgram)
		args = append(args, guestArgs...)
		return "cmd.exe", args
	case ".ps1":
		args := make([]string, 0, 6+len(guestArgs))
		args = append(args, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", guestProgram)
		args = append(args, guestArgs...)
		return "powershell.exe", args
	default:
		return guestProgram, guestArgs
	}
}

func stageInitialRWDir(hostRW, stageRW string) error {
	info, err := os.Lstat(hostRW)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	reparse, rerr := isPathReparsePoint(hostRW)
	if rerr != nil {
		return rerr
	}
	if reparse {
		return errors.New("path is a reparse point")
	}
	if !info.IsDir() {
		return errors.New("path is not a directory")
	}
	return copyDirSkippingReparse(hostRW, stageRW)
}

func copyDirSkippingReparse(srcDir, dstDir string) error {
	entries, err := os.ReadDir(srcDir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		if err := validateSafeEntryName(name); err != nil {
			continue
		}
		srcPath := filepath.Join(srcDir, name)
		reparse, rerr := isPathReparsePoint(srcPath)
		if rerr != nil {
			return rerr
		}
		if reparse {
			continue
		}
		info, serr := os.Lstat(srcPath)
		if serr != nil {
			return serr
		}
		if info.Mode()&os.ModeSymlink != 0 {
			continue
		}
		dstPath := filepath.Join(dstDir, name)
		if info.IsDir() {
			if err := os.MkdirAll(dstPath, 0o700); err != nil {
				return err
			}
			if err := copyDirSkippingReparse(srcPath, dstPath); err != nil {
				return err
			}
			continue
		}
		if !info.Mode().IsRegular() {
			continue
		}
		if _, err := copyFileAtomic(srcPath, dstPath, info.Mode().Perm()); err != nil {
			return err
		}
	}
	return nil
}

func collectDirRecursive(srcDir, dstDir, hostRoot string, total *VMCollectResult) error {
	entries, err := os.ReadDir(srcDir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		if err := validateSafeEntryName(name); err != nil {
			return fmt.Errorf("unsafe entry name %q: %w", name, err)
		}
		srcPath := filepath.Join(srcDir, name)
		reparse, rerr := isPathReparsePoint(srcPath)
		if rerr != nil {
			return fmt.Errorf("inspect %q: %w", srcPath, rerr)
		}
		if reparse {
			return fmt.Errorf("refusing reparse point %q", srcPath)
		}
		srcInfo, serr := os.Lstat(srcPath)
		if serr != nil {
			return serr
		}
		if srcInfo.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("refusing symlink %q", srcPath)
		}

		dstPath := filepath.Clean(filepath.Join(dstDir, name))
		if !isStrictSubpathOf(dstPath, hostRoot) {
			return fmt.Errorf("refusing path traversal destination %q", dstPath)
		}

		if dstInfo, derr := os.Lstat(dstPath); derr == nil {
			dstReparse, drerr := isPathReparsePoint(dstPath)
			if drerr != nil {
				return fmt.Errorf("inspect destination %q: %w", dstPath, drerr)
			}
			if dstReparse || dstInfo.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("refusing destination reparse point %q", dstPath)
			}
			if dstInfo.IsDir() != srcInfo.IsDir() {
				return fmt.Errorf("type mismatch at destination %q", dstPath)
			}
		} else if !errors.Is(derr, fs.ErrNotExist) {
			return derr
		}

		if srcInfo.IsDir() {
			if _, derr := os.Lstat(dstPath); errors.Is(derr, fs.ErrNotExist) {
				if err := os.MkdirAll(dstPath, 0o755); err != nil {
					return err
				}
				total.DirsCreated++
			}
			if err := verifyDirNotReparse(dstPath); err != nil {
				return fmt.Errorf("destination dir %q: %w", dstPath, err)
			}
			if err := collectDirRecursive(srcPath, dstPath, hostRoot, total); err != nil {
				return err
			}
			continue
		}

		if !srcInfo.Mode().IsRegular() {
			return fmt.Errorf("refusing non-regular file %q", srcPath)
		}
		copied, err := copyFileAtomic(srcPath, dstPath, srcInfo.Mode().Perm())
		if err != nil {
			return err
		}
		total.FilesCopied++
		total.BytesCopied += copied
	}
	return nil
}

func ensureHostResultDir(hostPath string) error {
	info, err := os.Lstat(hostPath)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if err := os.MkdirAll(hostPath, 0o755); err != nil {
			return err
		}
		return verifyDirNotReparse(hostPath)
	}
	reparse, rerr := isPathReparsePoint(hostPath)
	if rerr != nil {
		return rerr
	}
	if reparse {
		return errors.New("destination is a reparse point")
	}
	if !info.IsDir() {
		return errors.New("destination is not a directory")
	}
	return nil
}

func verifyDirNotReparse(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	reparse, rerr := isPathReparsePoint(path)
	if rerr != nil {
		return rerr
	}
	if reparse {
		return errors.New("path is a reparse point")
	}
	if !info.IsDir() {
		return errors.New("path is not a directory")
	}
	return nil
}

func isPathReparsePoint(path string) (bool, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false, err
	}
	attrs, err := windows.GetFileAttributes(p)
	if err != nil {
		return false, err
	}
	return attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0, nil
}

func validateSafeEntryName(name string) error {
	if name == "" || name == "." || name == ".." {
		return errors.New("empty or relative segment")
	}
	if strings.ContainsAny(name, `\/:`) {
		return errors.New("contains path separator or colon")
	}
	if isReservedDOSDevice(name) {
		return errors.New("reserved DOS device name")
	}
	return nil
}

func copyFileAtomic(src, dst string, perm fs.FileMode) (int64, error) {
	in, err := os.Open(src)
	if err != nil {
		return 0, err
	}
	defer in.Close()

	dstDir := filepath.Dir(dst)
	tmp, err := os.CreateTemp(dstDir, ".filedo-vm-copy-*")
	if err != nil {
		return 0, err
	}
	tmpPath := tmp.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = tmp.Close()
			_ = os.Remove(tmpPath)
		}
	}()

	n, err := io.Copy(tmp, in)
	if err != nil {
		return 0, err
	}
	if err := tmp.Close(); err != nil {
		return 0, err
	}
	if perm != 0 {
		_ = os.Chmod(tmpPath, perm)
	}
	if err := os.Rename(tmpPath, dst); err != nil {
		return 0, err
	}
	cleanupTmp = false
	return n, nil
}

func isStrictSubpathOf(candidate, root string) bool {
	c := strings.ToLower(filepath.Clean(candidate))
	r := withTrailingSep(strings.ToLower(filepath.Clean(root)))
	return len(c) > len(r) && strings.HasPrefix(c, r)
}

func isEqualOrSubpathOf(candidate, root string) bool {
	c := strings.ToLower(filepath.Clean(candidate))
	r := strings.ToLower(filepath.Clean(root))
	if c == r {
		return true
	}
	return strings.HasPrefix(c, withTrailingSep(r))
}

func withTrailingSep(p string) string {
	if strings.HasSuffix(p, `\`) {
		return p
	}
	return p + `\`
}

const vmGuestRunnerCMD = "@echo off\r\npowershell.exe -NoProfile -NonInteractive -ExecutionPolicy Bypass -File \"C:\\FileDO\\ctrl\\run.ps1\"\r\nexit /b %ERRORLEVEL%\r\n"

const vmGuestRunnerPS1 = `$ErrorActionPreference = 'Stop'
$ctrlDir = 'C:\FileDO\ctrl'
$specPath = Join-Path $ctrlDir 'run-spec.json'
$stdoutPath = Join-Path $ctrlDir 'stdout.log'
$stderrPath = Join-Path $ctrlDir 'stderr.log'
$exitPath = Join-Path $ctrlDir 'exitcode.txt'

function Write-ExitCode([int]$Code) {
    $tmp = $exitPath + '.tmp'
    [System.IO.File]::WriteAllText($tmp, [string]$Code, [System.Text.Encoding]::ASCII)
    if ([System.IO.File]::Exists($exitPath)) {
        [System.IO.File]::Delete($exitPath)
    }
    [System.IO.File]::Move($tmp, $exitPath)
}

try {
    $spec = Get-Content -LiteralPath $specPath -Raw -Encoding UTF8 | ConvertFrom-Json
    if ($spec.stdout) { $stdoutPath = [string]$spec.stdout }
    if ($spec.stderr) { $stderrPath = [string]$spec.stderr }
    if ($spec.exitCode) { $exitPath = [string]$spec.exitCode }

    $psi = New-Object System.Diagnostics.ProcessStartInfo
    $psi.FileName = [string]$spec.program
    $psi.Arguments = [string]$spec.argumentsLine
    if ($spec.dir) { $psi.WorkingDirectory = [string]$spec.dir }
    $psi.UseShellExecute = $false
    $psi.RedirectStandardOutput = $true
    $psi.RedirectStandardError = $true
    $psi.CreateNoWindow = $true

    if ($spec.env) {
        foreach ($prop in $spec.env.PSObject.Properties) {
            $psi.EnvironmentVariables[[string]$prop.Name] = [string]$prop.Value
        }
    }

    $outFs = New-Object System.IO.FileStream($stdoutPath, [System.IO.FileMode]::Create, [System.IO.FileAccess]::Write, [System.IO.FileShare]::ReadWrite)
    $errFs = New-Object System.IO.FileStream($stderrPath, [System.IO.FileMode]::Create, [System.IO.FileAccess]::Write, [System.IO.FileShare]::ReadWrite)
    try {
        $proc = New-Object System.Diagnostics.Process
        $proc.StartInfo = $psi
        [void]$proc.Start()

        $outBuf = New-Object byte[] 8192
        $errBuf = New-Object byte[] 8192
        $outTask = $proc.StandardOutput.BaseStream.ReadAsync($outBuf, 0, $outBuf.Length)
        $errTask = $proc.StandardError.BaseStream.ReadAsync($errBuf, 0, $errBuf.Length)

        while ($null -ne $outTask -or $null -ne $errTask) {
            $waits = New-Object 'System.Collections.Generic.List[System.Threading.Tasks.Task]'
            if ($null -ne $outTask) { [void]$waits.Add($outTask) }
            if ($null -ne $errTask) { [void]$waits.Add($errTask) }
            [void][System.Threading.Tasks.Task]::WaitAny($waits.ToArray(), 100)

            if ($null -ne $outTask -and $outTask.IsCompleted) {
                $n = $outTask.GetAwaiter().GetResult()
                if ($n -gt 0) {
                    $outFs.Write($outBuf, 0, $n)
                    $outFs.Flush()
                    $outTask = $proc.StandardOutput.BaseStream.ReadAsync($outBuf, 0, $outBuf.Length)
                } else {
                    $outTask = $null
                }
            }
            if ($null -ne $errTask -and $errTask.IsCompleted) {
                $n = $errTask.GetAwaiter().GetResult()
                if ($n -gt 0) {
                    $errFs.Write($errBuf, 0, $n)
                    $errFs.Flush()
                    $errTask = $proc.StandardError.BaseStream.ReadAsync($errBuf, 0, $errBuf.Length)
                } else {
                    $errTask = $null
                }
            }
        }

        $proc.WaitForExit()
        $code = [int]$proc.ExitCode
        Write-ExitCode $code
        exit $code
    } finally {
        $outFs.Dispose()
        $errFs.Dispose()
    }
} catch {
    $msg = ($_.Exception.Message + [Environment]::NewLine)
    try {
        [System.IO.File]::AppendAllText($stderrPath, $msg, [System.Text.Encoding]::UTF8)
    } catch {}
    Write-ExitCode 127
    exit 127
}
`
