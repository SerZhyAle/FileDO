//go:build windows

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadPhysicalDiskFactsFastInvalidInputs(t *testing.T) {
	for _, in := range []string{"", "invalid", `\\server\share`} {
		model, serial, iface := readPhysicalDiskFactsFast(in)
		if model != "" || serial != "" || iface != "" {
			t.Errorf("readPhysicalDiskFactsFast(%q) = (%q, %q, %q), want empty strings", in, model, serial, iface)
		}
	}
}

func TestGetDeviceInfoCorePhysicalDiskFactsPaths(t *testing.T) {
	free := freeDriveLetter()
	if free == "" {
		t.Skip("no free drive letter available for subst test")
	}

	target := t.TempDir()
	if err := os.WriteFile(filepath.Join(target, "sample.txt"), []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("subst", free, target).CombinedOutput(); err != nil {
		t.Skipf("subst unavailable (%v: %s)", err, out)
	}
	defer exec.Command("subst", free, "/d").Run()

	orig := readPhysicalDiskFacts
	defer func() { readPhysicalDiskFacts = orig }()

	var calls int
	readPhysicalDiskFacts = func(rootPath string) (string, string, string) {
		calls++
		return "Stub NVMe Model", "SN-12345", "nvme"
	}

	var fullInfo DeviceInfo
	var fullErr error
	stdout := captureStdoutForInfoTest(t, func() {
		fullInfo, fullErr = getDeviceInfoCore(free+`\`, true, false, false)
	})
	if fullErr != nil {
		t.Fatalf("getDeviceInfoCore full scan failed: %v", fullErr)
	}
	if calls != 1 {
		t.Errorf("full scan calls = %d, want 1", calls)
	}
	if fullInfo.DiskModel != "Stub NVMe Model" || fullInfo.DiskSerialNumber != "SN-12345" || fullInfo.DiskInterface != "nvme" {
		t.Errorf("full scan disk facts = (%q, %q, %q), want (Stub NVMe Model, SN-12345, nvme)",
			fullInfo.DiskModel, fullInfo.DiskSerialNumber, fullInfo.DiskInterface)
	}
	for _, want := range []string{
		"Model:         Stub NVMe Model",
		"Serial Number: SN-12345",
		"Interface:     nvme",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("full scan quick facts missing %q:\n%s", want, stdout)
		}
	}

	calls = 0
	roInfo, err := getDeviceInfoReadOnly(free + `\`)
	if err != nil {
		t.Fatalf("getDeviceInfoReadOnly failed: %v", err)
	}
	if calls != 1 {
		t.Errorf("read-only scan calls = %d, want 1", calls)
	}
	if roInfo.DiskModel != fullInfo.DiskModel || roInfo.DiskSerialNumber != fullInfo.DiskSerialNumber || roInfo.DiskInterface != fullInfo.DiskInterface {
		t.Errorf("read-only disk facts = (%q, %q, %q), want (%q, %q, %q)",
			roInfo.DiskModel, roInfo.DiskSerialNumber, roInfo.DiskInterface,
			fullInfo.DiskModel, fullInfo.DiskSerialNumber, fullInfo.DiskInterface)
	}

	calls = 0
	shortInfo, err := getDeviceInfoShort(free + `\`)
	if err != nil {
		t.Fatalf("getDeviceInfoShort failed: %v", err)
	}
	if calls != 0 {
		t.Errorf("short scan calls = %d, want 0", calls)
	}
	if shortInfo.DiskModel != "" || shortInfo.DiskSerialNumber != "" || shortInfo.DiskInterface != "" {
		t.Errorf("short scan disk facts = (%q, %q, %q), want empty strings",
			shortInfo.DiskModel, shortInfo.DiskSerialNumber, shortInfo.DiskInterface)
	}
}

func TestReadPhysicalDiskFactsFastLiveSystemDrive(t *testing.T) {
	sysDrive := os.Getenv("SystemDrive")
	if sysDrive == "" {
		t.Skip("SystemDrive is not set")
	}
	_, _, iface := readPhysicalDiskFactsFast(sysDrive + `\`)
	if iface != "" && iface != strings.ToLower(iface) {
		t.Errorf("readPhysicalDiskFactsFast(%s\\) interface = %q, want lowercase", sysDrive, iface)
	}
}
