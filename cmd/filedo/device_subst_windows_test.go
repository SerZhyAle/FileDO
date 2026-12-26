package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseDosDeviceSubstTarget(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{in: `\??\C:\Users\demo\Drive`, want: `C:\Users\demo\Drive`},
		{in: `\??\C:\`, want: `C:\`},
		{in: `\??\UNC\server\share\dir`, want: `\\server\share\dir`},
		{in: `\??\Volume{11111111-2222-3333-4444-555555555555}\`, want: `\\?\Volume{11111111-2222-3333-4444-555555555555}\`},
		{in: `\Device\HarddiskVolume3`, want: ""},
		{in: `\Device\LanmanRedirector\;Z:0000000000012345\srv\share`, want: ""},
		{in: `\??\`, want: ""},
		{in: "", want: ""},
	}
	for _, tc := range cases {
		if got := parseDosDeviceSubstTarget(tc.in); got != tc.want {
			t.Errorf("parseDosDeviceSubstTarget(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestDeviceInfoSubstDriveFormattingAndJSON(t *testing.T) {
	plain := DeviceInfo{
		Path:       `C:\`,
		VolumeName: "System",
		FileSystem: "NTFS",
		TotalBytes: 100 << 30,
		FreeBytes:  50 << 30,
		CanRead:    true,
		CanWrite:   true,
	}
	if strings.Contains(plain.StringQuickFacts(), "Subst Target:") {
		t.Errorf("plain device must not show Subst Target:\n%s", plain.StringQuickFacts())
	}
	plainLine, err := plain.MarshalJSONLine()
	if err != nil {
		t.Fatalf("plain MarshalJSONLine failed: %v", err)
	}
	var plainRaw map[string]interface{}
	if err := json.Unmarshal([]byte(plainLine), &plainRaw); err != nil {
		t.Fatalf("plain JSON unmarshal failed: %v", err)
	}
	if _, has := plainRaw["substTarget"]; has {
		t.Errorf("plain device JSON must omit substTarget, got %v", plainRaw["substTarget"])
	}

	subst := plain
	subst.Path = `T:\`
	subst.SubstTarget = `C:\Temp\MappedDrive`
	if !strings.Contains(subst.StringQuickFacts(), "Subst Target:  C:\\Temp\\MappedDrive") {
		t.Errorf("subst device quick facts missing Subst Target:\n%s", subst.StringQuickFacts())
	}
	substLine, err := subst.MarshalJSONLine()
	if err != nil {
		t.Fatalf("subst MarshalJSONLine failed: %v", err)
	}
	var substRaw map[string]interface{}
	if err := json.Unmarshal([]byte(substLine), &substRaw); err != nil {
		t.Fatalf("subst JSON unmarshal failed: %v", err)
	}
	if got := substRaw["substTarget"]; got != subst.SubstTarget {
		t.Errorf("substTarget = %v, want %q", got, subst.SubstTarget)
	}
	if int(substRaw["version"].(float64)) != driveInfoVersion {
		t.Errorf("version = %v, want %d", substRaw["version"], driveInfoVersion)
	}

	resetRunOutcome()
	defer resetRunOutcome()
	recordDeviceInfoOutcome(plain)
	if _, has := currentRun.data["substTarget"]; has {
		t.Errorf("plain outcome data must omit substTarget, got %v", currentRun.data["substTarget"])
	}

	resetRunOutcome()
	recordDeviceInfoOutcome(subst)
	if got := currentRun.data["substTarget"]; got != subst.SubstTarget {
		t.Errorf("subst outcome data substTarget = %v, want %q", got, subst.SubstTarget)
	}
}

func TestGetDeviceInfoSubstDrive(t *testing.T) {
	free := freeDriveLetter()
	if free == "" {
		t.Skip("no free drive letter available for subst test")
	}

	// Verify a truly nonexistent drive letter keeps exit class 11.
	if _, err := getDeviceInfo(free+`\`, false); err == nil {
		t.Fatalf("expected error for nonexistent drive %s\\", free)
	} else if code := failureExitCode(err); code != 11 {
		t.Fatalf("nonexistent drive %s\\ exit class = %d, want 11 (%v)", free, code, err)
	}

	target := t.TempDir()
	for _, name := range []string{"a.txt", "b.txt"} {
		if err := os.WriteFile(filepath.Join(target, name), []byte("ok"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(target, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}

	if out, err := exec.Command("subst", free, target).CombinedOutput(); err != nil {
		t.Skipf("subst unavailable (%v: %s)", err, out)
	}
	defer exec.Command("subst", free, "/d").Run()

	targetID, err := pathIdentityOf(target)
	if err != nil {
		t.Fatalf("pathIdentityOf(%q) failed: %v", target, err)
	}

	rootPath, substTarget, err := resolveDeviceVolumeRoot(free + `\`)
	if err != nil {
		t.Fatalf("resolveDeviceVolumeRoot(%s\\) failed: %v", free, err)
	}
	if !strings.EqualFold(substTarget, target) {
		t.Errorf("substTarget = %q, want %q", substTarget, target)
	}
	if !strings.EqualFold(rootPath, targetID.Volume) {
		t.Errorf("rootPath = %q, want %q", rootPath, targetID.Volume)
	}

	info, err := getDeviceInfo(free+`\`, false)
	if err != nil {
		t.Fatalf("getDeviceInfo(%s\\) failed: %v", free, err)
	}
	if !strings.EqualFold(info.SubstTarget, target) {
		t.Errorf("info.SubstTarget = %q, want %q", info.SubstTarget, target)
	}
	if info.FileSystem == "" || info.TotalBytes == 0 {
		t.Errorf("expected volume details, got fs=%q total=%d", info.FileSystem, info.TotalBytes)
	}
	if !info.CanRead || !info.CanWrite {
		t.Errorf("expected readable and writable subst drive, got canRead=%v canWrite=%v", info.CanRead, info.CanWrite)
	}
	if info.FileCount != 2 || info.FolderCount != 1 {
		t.Errorf("counts = %d files / %d folders, want 2 files / 1 folder", info.FileCount, info.FolderCount)
	}

	shortInfo, err := getDeviceInfoShort(free + `\`)
	if err != nil {
		t.Fatalf("getDeviceInfoShort(%s\\) failed: %v", free, err)
	}
	if !strings.EqualFold(shortInfo.SubstTarget, target) || shortInfo.TotalBytes == 0 {
		t.Errorf("unexpected shortInfo: subst=%q total=%d", shortInfo.SubstTarget, shortInfo.TotalBytes)
	}

	roInfo, err := getDeviceInfoReadOnly(free + `\`)
	if err != nil {
		t.Fatalf("getDeviceInfoReadOnly(%s\\) failed: %v", free, err)
	}
	if !strings.EqualFold(roInfo.SubstTarget, target) || !roInfo.CanRead || !roInfo.CanWrite {
		t.Errorf("unexpected roInfo: subst=%q canRead=%v canWrite=%v", roInfo.SubstTarget, roInfo.CanRead, roInfo.CanWrite)
	}
	if roInfo.FileCount != 2 || roInfo.FolderCount != 1 {
		t.Errorf("roInfo counts = %d files / %d folders, want 2 files / 1 folder", roInfo.FileCount, roInfo.FolderCount)
	}
	line, err := roInfo.MarshalJSONLine()
	if err != nil {
		t.Fatalf("roInfo.MarshalJSONLine failed: %v", err)
	}
	var raw map[string]interface{}
	if err := json.Unmarshal([]byte(line), &raw); err != nil {
		t.Fatalf("roInfo JSON unmarshal failed: %v", err)
	}
	if got, _ := raw["substTarget"].(string); !strings.EqualFold(got, target) {
		t.Errorf("roInfo JSON substTarget = %q, want %q", got, target)
	}
	if int(raw["version"].(float64)) != driveInfoVersion {
		t.Errorf("roInfo JSON version = %v, want %d", raw["version"], driveInfoVersion)
	}
}
