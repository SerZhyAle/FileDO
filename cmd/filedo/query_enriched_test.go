//go:build windows

package main

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestQueryProcessesEnrichedAndCounts(t *testing.T) {
	resetRunOutcome()
	exePath, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	exeName := filepath.Base(exePath)

	data, _, err := queryProcesses(context.Background(), []string{"--name", exeName})
	if err != nil {
		t.Fatalf("queryProcesses: %v", err)
	}
	procs, ok := data["processes"].([]queryProcess)
	if !ok {
		t.Fatalf("data[processes] type = %T, want []queryProcess", data["processes"])
	}
	selfPID := uint32(os.Getpid())
	var self *queryProcess
	for i := range procs {
		if procs[i].PID == selfPID {
			self = &procs[i]
			break
		}
	}
	if self == nil {
		t.Fatalf("current process %d (%s) not found in %d matched processes", selfPID, exeName, len(procs))
	}
	if self.ParentPID == 0 {
		t.Errorf("self.ParentPID = 0, want non-zero")
	}
	if !strings.EqualFold(filepath.Clean(self.Path), filepath.Clean(exePath)) {
		t.Errorf("self.Path = %q, want %q", self.Path, exePath)
	}
	if self.WorkingSetBytes == nil || *self.WorkingSetBytes == 0 {
		t.Errorf("self.WorkingSetBytes = %v, want > 0", self.WorkingSetBytes)
	}
	if _, perr := time.Parse(time.RFC3339, self.StartedAt); perr != nil {
		t.Errorf("self.StartedAt = %q, want RFC3339: %v", self.StartedAt, perr)
	}
	// startTicks is .NET UTC ticks and agrees with startedAt to the second.
	const unixEpochTicks = 621355968000000000
	at := time.Unix(0, (self.StartTicks-unixEpochTicks)*100).UTC()
	if at.Format(time.RFC3339) != self.StartedAt {
		t.Errorf("self.StartTicks = %d (%s), want the second of %q", self.StartTicks, at.Format(time.RFC3339Nano), self.StartedAt)
	}
	total, okTotal := currentRun.numbers["total"].(int)
	matched, okMatched := currentRun.numbers["matched"].(int)
	if !okTotal || !okMatched || total < matched || matched < 1 {
		t.Errorf("numbers total=%v matched=%v, want total >= matched >= 1",
			currentRun.numbers["total"], currentRun.numbers["matched"])
	}
}

func TestQueryProcessesPidAndDetails(t *testing.T) {
	resetRunOutcome()
	selfPID := uint32(os.Getpid())
	pidArg := strconv.Itoa(os.Getpid())
	data, _, err := queryProcesses(context.Background(), []string{"--pid", pidArg, "--details"})
	if err != nil {
		t.Fatalf("queryProcesses: %v", err)
	}
	procs := data["processes"].([]queryProcess)
	if len(procs) != 1 || procs[0].PID != selfPID {
		t.Fatalf("--pid %d returned %+v, want exactly self", selfPID, procs)
	}
	if procs[0].SessionID == nil {
		t.Errorf("SessionID = nil with --details")
	}
	if procs[0].CommandLine == "" {
		t.Errorf("CommandLine empty with --details")
	}
	data, _, _ = queryProcesses(context.Background(), []string{"--pid", pidArg})
	plain := data["processes"].([]queryProcess)
	if len(plain) != 1 || plain[0].SessionID != nil || plain[0].CommandLine != "" {
		t.Errorf("default output carries details: %+v", plain)
	}
	for _, bad := range [][]string{{"--pid", "0"}, {"--pid", "x"}, {"--pid"}, {"--bogus"}, {"--details", "--details"}} {
		if _, _, err := queryProcesses(context.Background(), bad); err == nil {
			t.Errorf("args %v: want usage error", bad)
		}
	}
}

func TestQueryDrivesEnrichedAndCounts(t *testing.T) {
	resetRunOutcome()
	data, _, err := queryDrives(context.Background(), nil)
	if err != nil {
		// Another drive of this PC may be away for a moment; the system drive is checked below.
		if data["incomplete"] != true {
			t.Fatalf("queryDrives: %v", err)
		}
		t.Logf("queryDrives: %v: %+v", err, data["drives"])
	}
	drives, ok := data["drives"].([]queryDrive)
	if !ok || len(drives) == 0 {
		t.Fatalf("data[drives] = %T (len %d), want non-empty []queryDrive", data["drives"], len(drives))
	}
	sysRoot := strings.ToUpper(os.Getenv("SystemDrive")) + `\`
	var sysDrive *queryDrive
	for i := range drives {
		if strings.EqualFold(drives[i].Root, sysRoot) {
			sysDrive = &drives[i]
			break
		}
	}
	if sysDrive == nil || sysDrive.Status != "ready" {
		t.Fatalf("system drive %s missing or not ready: %+v", sysRoot, sysDrive)
	}
	if sysDrive.FileSystem == "" {
		t.Errorf("sysDrive.FileSystem is empty")
	}
	if sysDrive.FreeBytes == nil || sysDrive.TotalBytes == nil || sysDrive.AvailableBytes == nil {
		t.Errorf("sysDrive size pointers missing: total=%v free=%v avail=%v",
			sysDrive.TotalBytes, sysDrive.FreeBytes, sysDrive.AvailableBytes)
	}
	if sysDrive.UsagePercent == nil || *sysDrive.UsagePercent < 0 || *sysDrive.UsagePercent > 100 {
		t.Errorf("sysDrive.UsagePercent = %v, want in [0, 100]", sysDrive.UsagePercent)
	}
	total, okTotal := currentRun.numbers["total"].(int)
	matched, okMatched := currentRun.numbers["matched"].(int)
	ready, okReady := currentRun.numbers["ready"].(int)
	if !okTotal || !okMatched || !okReady || total != len(drives) || matched != len(drives) || ready < 1 {
		t.Errorf("numbers total=%v matched=%v ready=%v, want total==matched==%d, ready>=1",
			currentRun.numbers["total"], currentRun.numbers["matched"], currentRun.numbers["ready"], len(drives))
	}
}

func TestQueryDevicesCounts(t *testing.T) {
	resetRunOutcome()
	data, _, err := queryDevices(context.Background(), []string{"--class", "NoSuchFileDODeviceClass"})
	if err != nil {
		t.Fatalf("queryDevices: %v", err)
	}
	items, ok := data["devices"].([]queryDevice)
	if !ok || len(items) != 0 {
		t.Fatalf("expected 0 matched devices, got %T len=%d", data["devices"], len(items))
	}
	total, okTotal := currentRun.numbers["total"].(int)
	matched, okMatched := currentRun.numbers["matched"].(int)
	if !okTotal || !okMatched || total < 1 || matched != 0 {
		t.Errorf("numbers total=%v matched=%v, want total>=1 and matched==0",
			currentRun.numbers["total"], currentRun.numbers["matched"])
	}
}

func TestQueryGitEnrichedAndCounts(t *testing.T) {
	gitExe, err := exec.LookPath("git.exe")
	if err != nil {
		t.Skip("git.exe not available on PATH")
	}
	dir := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command(gitExe, append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=FileDO Test",
			"GIT_AUTHOR_EMAIL=test@example.invalid",
			"GIT_COMMITTER_NAME=FileDO Test",
			"GIT_COMMITTER_EMAIL=test@example.invalid",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, out)
		}
	}
	runGit("init", "-q")
	sample := filepath.Join(dir, "sample.txt")
	if err := os.WriteFile(sample, []byte("hello\n"), 0644); err != nil {
		t.Fatalf("write sample: %v", err)
	}
	runGit("add", "--", "sample.txt")
	runGit("commit", "-qm", "initial commit")

	resetRunOutcome()
	data, _, err := queryGit(context.Background(), []string{"--", sample})
	if err != nil {
		t.Fatalf("queryGit clean: %v", err)
	}
	if dirty, ok := data["dirty"].(bool); !ok || dirty || len(data) != 6 || data["gitStatus"] != "history" || data["path"] != sample || len(data["commits"].([]queryGitCommit)) != 1 {
		t.Errorf("unexpected clean answer: %#v", data)
	}
	if root, _ := data["repoRoot"].(string); !strings.EqualFold(filepath.Clean(root), filepath.Clean(dir)) {
		t.Errorf("repoRoot = %q, want %q", root, dir)
	}
	if branch, _ := data["branch"].(string); branch == "" {
		t.Errorf("branch is empty, want non-empty")
	}
	if currentRun.numbers["total"] != 1 || currentRun.numbers["matched"] != 1 {
		t.Errorf("numbers total=%v matched=%v, want 1 and 1", currentRun.numbers["total"], currentRun.numbers["matched"])
	}

	if err := os.WriteFile(sample, []byte("hello\nmodified\n"), 0644); err != nil {
		t.Fatalf("modify sample: %v", err)
	}
	resetRunOutcome()
	data, _, err = queryGit(context.Background(), []string{"--", sample})
	if err != nil {
		t.Fatalf("queryGit dirty: %v", err)
	}
	if dirty, _ := data["dirty"].(bool); !dirty {
		t.Errorf("dirty = false on modified file, want true")
	}

	checkUnknown := func(reason string) {
		t.Helper()
		resetRunOutcome()
		got, lines, err := queryGit(context.Background(), []string{"--", sample})
		if _, known := got["dirty"]; err != nil || known || got["dirtyReason"] != reason ||
			got["gitStatus"] != "history" || len(lines) == 0 || strings.Contains(lines[0], "clean") {
			t.Fatalf("want unknown (%s), got %v %v %v", reason, got, lines, err)
		}
	}
	runGit("config", "status.showUntrackedFiles", "invalid")
	checkUnknown("status-failed")
	runGit("config", "--unset", "status.showUntrackedFiles")
	if err := os.WriteFile(filepath.Join(dir, ".gitattributes"), []byte("sample.txt filter=probe\n"), 0644); err != nil {
		t.Fatal(err)
	}
	runGit("config", "core.fsmonitor", "echo monitor >monitor.marker")
	runGit("config", "filter.probe.clean", "echo filter >filter.marker; cat")
	checkUnknown("repository-filter")
	runGit("config", "--unset", "filter.probe.clean")
	runGit("config", "--file", ".git/extra", "filter.probe.process", "echo filter >filter.marker")
	runGit("config", "include.path", "extra")
	checkUnknown("repository-filter")
	for _, name := range []string{"monitor.marker", "filter.marker"} {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Fatalf("unexpected marker %s: %v", name, err)
		}
	}
}

func TestFileInfoLinkAndInlineProbes(t *testing.T) {
	dir := t.TempDir()
	sample := filepath.Join(dir, "note.txt")
	content := []byte("line one\nline two\n")
	if err := os.WriteFile(sample, content, 0644); err != nil {
		t.Fatalf("write note.txt: %v", err)
	}

	info, err := getFileInfo(sample, false)
	if err != nil {
		t.Fatalf("getFileInfo: %v", err)
	}
	if info.IsLink {
		t.Errorf("regular file reported IsLink=true")
	}
	if info.Checksum != nil || info.Text != nil {
		t.Errorf("plain getFileInfo should not populate Checksum or Text")
	}

	if err := enrichFileInfo(&info, "sha256", true); err != nil {
		t.Fatalf("enrichFileInfo: %v", err)
	}
	sum := sha256.Sum256(content)
	wantHex := hex.EncodeToString(sum[:])
	if info.Checksum == nil || info.Checksum.Algorithm != "sha256" || info.Checksum.Value != wantHex {
		t.Fatalf("Checksum = %+v, want sha256 %s", info.Checksum, wantHex)
	}
	if info.Text == nil || info.Text.Binary || info.Text.LineEndings != "lf" || info.Text.LineCount != 2 {
		t.Fatalf("Text = %+v, want non-binary lf 2 lines", info.Text)
	}

	resetRunOutcome()
	recordFileInfoOutcome(info)
	if currentRun.data["checksum"] == nil || currentRun.data["text"] == nil {
		t.Errorf("recordFileInfoOutcome omitted checksum or text: %+v", currentRun.data)
	}

	targetDir := filepath.Join(dir, "real-folder")
	if err := os.Mkdir(targetDir, 0755); err != nil {
		t.Fatalf("mkdir targetDir: %v", err)
	}
	junctionDir := filepath.Join(dir, "junction-folder")
	cmd := exec.Command("cmd.exe", "/c", "mklink", "/J", junctionDir, targetDir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("mklink /J unavailable: %v (%s)", err, out)
	}
	fi, err := getFolderInfo(junctionDir, false)
	if err != nil {
		t.Fatalf("getFolderInfo(junction): %v", err)
	}
	if !fi.IsLink || fi.LinkKind != "junction" || !strings.EqualFold(filepath.Clean(fi.LinkTarget), filepath.Clean(targetDir)) {
		t.Errorf("junction FolderInfo = isLink:%v kind:%q target:%q, want true junction %q",
			fi.IsLink, fi.LinkKind, fi.LinkTarget, targetDir)
	}
	resetRunOutcome()
	recordFolderInfoOutcome(fi)
	if currentRun.data["isLink"] != true || currentRun.data["linkKind"] != "junction" {
		t.Errorf("recordFolderInfoOutcome missing link fields: %+v", currentRun.data)
	}
}

func TestQueryProcessorIdentityHelpers(t *testing.T) {
	empty := map[string]any{}
	applyProcessorIdentity(empty, queryProcessorIdentity{})
	if len(empty) != 0 {
		t.Errorf("applyProcessorIdentity(zero) added fields: %+v", empty)
	}
	if line := formatProcessorLine(queryProcessorIdentity{}); line != "" {
		t.Errorf("formatProcessorLine(zero) = %q, want empty", line)
	}

	full := map[string]any{}
	id := queryProcessorIdentity{name: "Test CPU", physicalCores: 8, baseClockMHz: 3200}
	applyProcessorIdentity(full, id)
	if full["processorName"] != "Test CPU" || full["physicalCores"] != uint32(8) || full["baseClockMHz"] != uint32(3200) {
		t.Errorf("applyProcessorIdentity(full) = %+v", full)
	}
	if got, want := formatProcessorLine(id), "Processor: Test CPU (8 physical cores, 3200 MHz)"; got != want {
		t.Errorf("formatProcessorLine(full) = %q, want %q", got, want)
	}

	// Synthetic SYSTEM_LOGICAL_PROCESSOR_INFORMATION_EX buffer:
	// two RelationProcessorCore entries (sizes 16 and 12) + one non-core entry (rel=2, size=8).
	buf := make([]byte, 36)
	binary.LittleEndian.PutUint32(buf[0:4], relationProcessorCore)
	binary.LittleEndian.PutUint32(buf[4:8], 16)
	binary.LittleEndian.PutUint32(buf[16:20], 2)
	binary.LittleEndian.PutUint32(buf[20:24], 8)
	binary.LittleEndian.PutUint32(buf[24:28], relationProcessorCore)
	binary.LittleEndian.PutUint32(buf[28:32], 12)
	if got := countPhysicalCoresFromBuffer(buf); got != 2 {
		t.Errorf("countPhysicalCoresFromBuffer(valid) = %d, want 2", got)
	}
	// Guard against zero-size entry (must not loop) and truncated entry.
	bad := make([]byte, 16)
	binary.LittleEndian.PutUint32(bad[0:4], relationProcessorCore)
	binary.LittleEndian.PutUint32(bad[4:8], 0)
	if got := countPhysicalCoresFromBuffer(bad); got != 0 {
		t.Errorf("countPhysicalCoresFromBuffer(zero-size) = %d, want 0", got)
	}
}

func TestQuerySystemAndCPUProcessorIdentity(t *testing.T) {
	resetRunOutcome()
	sysData, sysLines, err := querySystem(context.Background(), nil)
	if err != nil {
		t.Fatalf("querySystem: %v", err)
	}
	sysName, _ := sysData["processorName"].(string)
	if strings.TrimSpace(sysName) == "" {
		t.Errorf("querySystem processorName is empty: %+v", sysData)
	}
	sysCores, _ := sysData["physicalCores"].(uint32)
	logical, _ := sysData["logicalProcessors"].(uint32)
	if sysCores == 0 || (logical > 0 && sysCores > logical) {
		t.Errorf("querySystem physicalCores=%d logicalProcessors=%d, want 1..logical", sysCores, logical)
	}
	if mhz, ok := sysData["baseClockMHz"].(uint32); ok && mhz == 0 {
		t.Errorf("querySystem baseClockMHz=0, want absent or >0")
	}
	foundProcLine := false
	for _, line := range sysLines {
		if strings.HasPrefix(line, "Processor: ") {
			foundProcLine = true
			break
		}
	}
	if !foundProcLine {
		t.Errorf("querySystem lines missing Processor summary: %v", sysLines)
	}

	resetRunOutcome()
	cpuData, _, err := queryCPU(context.Background(), nil)
	if err != nil {
		t.Fatalf("queryCPU: %v", err)
	}
	if cpuData["processorName"] != sysData["processorName"] ||
		cpuData["physicalCores"] != sysData["physicalCores"] ||
		cpuData["baseClockMHz"] != sysData["baseClockMHz"] {
		t.Errorf("queryCPU processor identity (%v, %v, %v) != querySystem (%v, %v, %v)",
			cpuData["processorName"], cpuData["physicalCores"], cpuData["baseClockMHz"],
			sysData["processorName"], sysData["physicalCores"], sysData["baseClockMHz"])
	}
}

func TestQueryCPUBusyPercent(t *testing.T) {
	first := queryCPUTimes{idle: 100, kernel: 200, user: 50}
	// Kernel time holds the idle time: 300 idle of 400 in all is 25% busy.
	got, err := queryCPUBusyPercent(first, queryCPUTimes{idle: 400, kernel: 550, user: 100})
	if err != nil || got != 25 {
		t.Errorf("busy = %v, %v; want 25", got, err)
	}
	if got, err = queryCPUBusyPercent(first, queryCPUTimes{idle: 300, kernel: 300, user: 50}); err != nil || got != 0 {
		t.Errorf("idle above total = %v, %v; want 0", got, err)
	}
	if _, err = queryCPUBusyPercent(first, first); err == nil {
		t.Error("no time passed: want an error")
	}
	if _, err = queryCPUBusyPercent(first, queryCPUTimes{}); err == nil {
		t.Error("times went backwards: want an error")
	}
}

func TestQueryCPUBothSamplers(t *testing.T) {
	for name, sample := range map[string]func(context.Context) (float64, time.Duration, error){
		"system times": queryCPUFromSystemTimes, "counter": queryCPUFromCounter,
	} {
		percent, sampled, err := sample(context.Background())
		if err != nil || percent < 0 || percent > 100 || sampled < queryCPUSample {
			t.Errorf("%s: percent %v over %v, %v", name, percent, sampled, err)
		}
	}
}
