//go:build windows

package main

import (
	"flag"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func captureStdoutForInfoTest(t *testing.T, fn func()) string {
	t.Helper()
	orig := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	os.Stdout = w
	outCh := make(chan string, 1)
	go func() {
		b, _ := io.ReadAll(r)
		outCh <- string(b)
	}()
	defer func() {
		os.Stdout = orig
	}()
	fn()
	_ = w.Close()
	out := <-outCh
	_ = r.Close()
	return out
}

func TestRecordDeviceAndFolderInfoOutcomes(t *testing.T) {
	savedNoHist := noHistoryFlag
	noHistoryFlag = true
	defer func() {
		noHistoryFlag = savedNoHist
		resetRunOutcome()
	}()

	resetRunOutcome()
	recordDeviceInfoOutcome(DeviceInfo{
		Path:           `T:\`,
		SubstTarget:    `C:\Temp\Mapped`,
		VolumeName:     "007",
		FileSystem:     "NTFS",
		DiskModel:      "Test NVMe",
		TotalBytes:     100 << 30,
		FreeBytes:      25 << 30,
		AvailableBytes: 25 << 30,
		FileCount:      2,
		FolderCount:    1,
	})
	if currentRun.numbers["volumeName"] != "007" ||
		currentRun.numbers["fileSystem"] != "NTFS" ||
		currentRun.numbers["diskModel"] != "Test NVMe" ||
		currentRun.numbers["substTarget"] != `C:\Temp\Mapped` {
		t.Fatalf("device numbers missing string metadata: %+v", currentRun.numbers)
	}
	if currentRun.numbers["totalBytes"] != uint64(100<<30) ||
		currentRun.numbers["freeBytes"] != uint64(25<<30) ||
		currentRun.numbers["availableBytes"] != uint64(25<<30) ||
		currentRun.numbers["usagePercent"] != float64(75) {
		t.Fatalf("device numbers missing capacity metrics: %+v", currentRun.numbers)
	}

	resetRunOutcome()
	recordDeviceInfoOutcome(DeviceInfo{
		Path:       `D:\`,
		TotalBytes: 10 << 30,
		FreeBytes:  5 << 30,
	})
	for _, omitted := range []string{"volumeName", "fileSystem", "diskModel", "substTarget"} {
		if _, exists := currentRun.numbers[omitted]; exists {
			t.Errorf("empty device field %q should be omitted from numbers: %+v", omitted, currentRun.numbers)
		}
	}

	resetRunOutcome()
	recordFolderInfoOutcome(FolderInfo{
		Path:           `T:\sub`,
		SubstTarget:    `C:\Temp\Mapped`,
		VolumeName:     "Data",
		FileSystem:     "NTFS",
		TotalBytes:     100 << 30,
		FreeBytes:      40 << 30,
		AvailableBytes: 40 << 30,
		Size:           2048,
		FileCount:      2,
		FolderCount:    1,
	})
	if currentRun.numbers["volumeName"] != "Data" ||
		currentRun.numbers["fileSystem"] != "NTFS" ||
		currentRun.numbers["substTarget"] != `C:\Temp\Mapped` ||
		currentRun.numbers["totalBytes"] != uint64(100<<30) ||
		currentRun.numbers["freeBytes"] != uint64(40<<30) ||
		currentRun.numbers["availableBytes"] != uint64(40<<30) ||
		currentRun.numbers["usagePercent"] != float64(60) ||
		currentRun.numbers["sizeBytes"] != uint64(2048) ||
		currentRun.numbers["fileCount"] != int64(2) ||
		currentRun.numbers["folderCount"] != int64(1) {
		t.Fatalf("folder numbers unexpected: %+v", currentRun.numbers)
	}
	if currentRun.data["volumeName"] != "Data" ||
		currentRun.data["fileSystem"] != "NTFS" ||
		currentRun.data["substTarget"] != `C:\Temp\Mapped` ||
		currentRun.data["totalBytes"] != uint64(100<<30) ||
		currentRun.data["freeBytes"] != uint64(40<<30) ||
		currentRun.data["availableBytes"] != uint64(40<<30) ||
		currentRun.data["usagePercent"] != float64(60) {
		t.Fatalf("folder data unexpected: %+v", currentRun.data)
	}

	resetRunOutcome()
	recordFolderInfoOutcome(FolderInfo{Path: `C:\Empty`, Size: 0})
	for _, omitted := range []string{"volumeName", "fileSystem", "substTarget", "totalBytes", "freeBytes", "availableBytes", "usagePercent"} {
		if _, exists := currentRun.numbers[omitted]; exists {
			t.Errorf("empty folder volume field %q should be omitted from numbers: %+v", omitted, currentRun.numbers)
		}
		if _, exists := currentRun.data[omitted]; exists {
			t.Errorf("empty folder volume field %q should be omitted from data: %+v", omitted, currentRun.data)
		}
	}
}

func TestInfoOutcomeTimesKeepFraction(t *testing.T) {
	savedNoHist := noHistoryFlag
	noHistoryFlag = true
	defer func() {
		noHistoryFlag = savedNoHist
		resetRunOutcome()
	}()

	frac := time.Date(2026, 12, 25, 0, 37, 15, 157535500, time.UTC)
	whole := time.Date(2026, 12, 25, 0, 37, 15, 0, time.UTC)
	for _, c := range []struct {
		name   string
		record func()
	}{
		{"file", func() { recordFileInfoOutcome(FileInfo{Path: `C:\a.txt`, ModTime: frac, CreationTime: whole}) }},
		{"folder", func() { recordFolderInfoOutcome(FolderInfo{Path: `C:\a`, ModTime: frac, CreationTime: whole}) }},
	} {
		resetRunOutcome()
		c.record()
		if got := currentRun.data["modTime"]; got != "2026-12-25T00:37:15.1575355Z" {
			t.Errorf("%s modTime = %v, want the 100 ns fraction", c.name, got)
		}
		if got := currentRun.data["creationTime"]; got != "2026-12-25T00:37:15Z" {
			t.Errorf("%s creationTime = %v, want the whole-second text", c.name, got)
		}
	}
}

func TestPlainInfoRecordsOutcomeNumbers(t *testing.T) {
	savedNoHist := noHistoryFlag
	noHistoryFlag = true
	defer func() {
		noHistoryFlag = savedNoHist
		resetRunOutcome()
	}()

	dir := t.TempDir()
	fileA := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(fileA, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "b.txt"), []byte("world!"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}

	t.Run("folder", func(t *testing.T) {
		resetRunOutcome()
		out := captureStdoutForInfoTest(t, func() {
			runGenericCommand(flag.NewFlagSet("folder", flag.ContinueOnError), CommandFolder, []string{dir, "info"}, NewHistoryLogger(nil))
		})
		if currentRun.failures != 0 {
			t.Fatalf("folder info failed (%d): %s\n%s", currentRun.failures, currentRun.failureMessage, out)
		}
		for _, unwanted := range []string{"Volume Name:", "File System:", "Free Space:", "Usage:"} {
			if strings.Contains(out, unwanted) {
				t.Errorf("folder plain stdout changed, unexpectedly contains %q:\n%s", unwanted, out)
			}
		}
		if got, _ := currentRun.numbers["fileSystem"].(string); got == "" {
			t.Errorf("folder numbers missing fileSystem: %+v", currentRun.numbers)
		}
		if total, _ := currentRun.numbers["totalBytes"].(uint64); total == 0 {
			t.Errorf("folder numbers missing totalBytes: %+v", currentRun.numbers)
		}
		if _, ok := currentRun.numbers["freeBytes"].(uint64); !ok {
			t.Errorf("folder numbers missing freeBytes: %+v", currentRun.numbers)
		}
		if _, ok := currentRun.numbers["usagePercent"].(float64); !ok {
			t.Errorf("folder numbers missing usagePercent: %+v", currentRun.numbers)
		}
		if currentRun.numbers["sizeBytes"] != uint64(11) || currentRun.numbers["fileCount"] != int64(2) || currentRun.numbers["folderCount"] != int64(1) {
			t.Errorf("folder numbers size/counts unexpected: %+v", currentRun.numbers)
		}
	})

	t.Run("file", func(t *testing.T) {
		resetRunOutcome()
		out := captureStdoutForInfoTest(t, func() {
			runGenericCommand(flag.NewFlagSet("file", flag.ContinueOnError), CommandFile, []string{fileA, "info"}, NewHistoryLogger(nil))
		})
		if currentRun.failures != 0 {
			t.Fatalf("file info failed (%d): %s\n%s", currentRun.failures, currentRun.failureMessage, out)
		}
		if currentRun.numbers["sizeBytes"] != uint64(5) {
			t.Errorf("file numbers sizeBytes = %v, want 5", currentRun.numbers["sizeBytes"])
		}
	})

	t.Run("network", func(t *testing.T) {
		resetRunOutcome()
		out := captureStdoutForInfoTest(t, func() {
			runGenericCommand(flag.NewFlagSet("network", flag.ContinueOnError), CommandNetwork, []string{`\\?\` + dir, "info"}, NewHistoryLogger(nil))
		})
		if currentRun.failures != 0 {
			t.Fatalf("network info failed (%d): %s\n%s", currentRun.failures, currentRun.failureMessage, out)
		}
		if currentRun.numbers["sizeBytes"] != uint64(11) || currentRun.numbers["fileCount"] != int64(2) || currentRun.numbers["folderCount"] != int64(1) {
			t.Errorf("network numbers unexpected: %+v", currentRun.numbers)
		}
	})

	t.Run("subst-device", func(t *testing.T) {
		free := freeDriveLetter()
		if free == "" {
			t.Skip("no free drive letter available for subst test")
		}
		if out, err := exec.Command("subst", free, dir).CombinedOutput(); err != nil {
			t.Skipf("subst unavailable (%v: %s)", err, out)
		}
		defer exec.Command("subst", free, "/d").Run()

		resetRunOutcome()
		out := captureStdoutForInfoTest(t, func() {
			runGenericCommand(flag.NewFlagSet("device", flag.ContinueOnError), CommandDevice, []string{free + `\`, "info"}, NewHistoryLogger(nil))
		})
		if currentRun.failures != 0 {
			t.Fatalf("device info failed (%d): %s\n%s", currentRun.failures, currentRun.failureMessage, out)
		}
		if got, _ := currentRun.numbers["substTarget"].(string); !strings.EqualFold(got, dir) {
			t.Errorf("device numbers substTarget = %q, want %q", got, dir)
		}
		if got, _ := currentRun.numbers["fileSystem"].(string); got == "" {
			t.Errorf("device numbers missing fileSystem: %+v", currentRun.numbers)
		}
		if total, _ := currentRun.numbers["totalBytes"].(uint64); total == 0 {
			t.Errorf("device numbers missing totalBytes: %+v", currentRun.numbers)
		}
		if currentRun.numbers["fileCount"] != int64(2) || currentRun.numbers["folderCount"] != int64(1) {
			t.Errorf("device numbers counts unexpected: %+v", currentRun.numbers)
		}
	})
}
