//go:build windows

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRawDevicePathDetection(t *testing.T) {
	rawDevices := []string{
		`\\.\PhysicalDrive0`,
		`\\.\PhysicalDrive99`,
		`\\?\PhysicalDrive99`,
		`//./PhysicalDrive99`,
		`//?/PhysicalDrive99`,
		`\\?\Volume{00000000-0000-0000-0000-000000000000}`,
		`//?/Volume{00000000-0000-0000-0000-000000000000}`,
		`\\.\Volume{11111111-2222-3333-4444-555555555555}\`,
		`\\.\NUL`,
		`//./NUL`,
		`\\.\pipe\filedo-test`,
		`\\?\GLOBALROOT\Device\Harddisk0\Partition1`,
		`\\.\C:`,
		`\\?\C:`,
		`\\.\`,
		`\\?\`,
	}
	for _, p := range rawDevices {
		if !isRawDevicePath(p) {
			t.Errorf("isRawDevicePath(%q) = false, want true", p)
		}
		err := refuseRawDevicePath(p)
		if err == nil || failureExitCode(err) != 10 || !strings.Contains(err.Error(), "names a raw device or a device object") {
			t.Errorf("refuseRawDevicePath(%q) = %v, want exit 10 raw-device refusal", p, err)
		}
	}

	allowed := []string{
		`C:\`,
		`C:\folder\file.txt`,
		`D:`,
		`\\server\share`,
		`//server/share`,
		`\\?\UNC\server\share`,
		`//?/UNC/server/share`,
		`\\?\C:\`,
		`\\?\C:\folder\file.txt`,
		`\\.\C:\`,
		`\\.\C:\folder\file.txt`,
		`\\.\C:/folder/file.txt`,
		`\\?\Volume{11111111-2222-3333-4444-555555555555}\`,
		`\\?\Volume{11111111-2222-3333-4444-555555555555}\dir\file.txt`,
		`relative.txt`,
		`nul.txt`,
		``,
	}
	for _, p := range allowed {
		if isRawDevicePath(p) {
			t.Errorf("isRawDevicePath(%q) = true, want false", p)
		}
		if err := refuseRawDevicePath(p); err != nil {
			t.Errorf("refuseRawDevicePath(%q) = %v, want nil", p, err)
		}
	}
}

func TestClassifyTarget_RefusesRawVolumeWithoutSlash(t *testing.T) {
	for _, raw := range []string{
		`\\.\PhysicalDrive99`,
		`\\?\PhysicalDrive99`,
		`\\?\Volume{00000000-0000-0000-0000-000000000000}`,
		`\\.\NUL`,
		`//./PhysicalDrive99`,
		`//?/Volume{00000000-0000-0000-0000-000000000000}`,
		`\\.\Volume{11111111-2222-3333-4444-555555555555}\`,
	} {
		_, _, err := classifyTarget(raw)
		if err == nil || failureExitCode(err) != 10 || !strings.Contains(err.Error(), "names a raw device or a device object") {
			t.Errorf("classifyTarget(%q) = %v, want exit 10 raw-device refusal", raw, err)
		}
	}
	// Bare drive root spelling in device-namespace stays mapped to X:\ for target-first commands.
	if kind, target, err := classifyTarget(`\\.\C:`); err != nil || kind != "device" || target != `C:\` {
		t.Errorf("classifyTarget(\\\\.\\C:) = (%q, %q, %v), want (device, C:\\, nil)", kind, target, err)
	}
	if kind, target, err := classifyTarget(`//?/UNC/server/share`); err != nil || kind != "network" {
		t.Errorf("classifyTarget(//?/UNC/server/share) = (%q, %q, %v), want (network, _, nil)", kind, target, err)
	}
}

func TestFileVerbs_RefuseRawDevices(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src.txt")
	src2 := filepath.Join(dir, "src2.txt")
	if err := os.WriteFile(src, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(src2, []byte("world"), 0o644); err != nil {
		t.Fatal(err)
	}
	newLink := filepath.Join(dir, "lnk.txt")

	cases := [][]string{
		{"copy", src, `\\.\PhysicalDrive99`, "--dry-run", "--json"},
		{"copy", src, `\\?\PhysicalDrive99`, "--dry-run", "--json"},
		{"copy", src, `\\?\Volume{00000000-0000-0000-0000-000000000000}`, "--dry-run", "--json"},
		{"copy", src, `\\.\NUL`, "--dry-run", "--json"},
		{"copy", src, `//./PhysicalDrive99`, "--dry-run", "--json"},
		{"copy", `\\.\PhysicalDrive99`, dir, "--dry-run", "--json"},
		{"copy", src, src2, `\\.\PhysicalDrive99`, "--dry-run", "--json"},
		{"fastcopy", src, `\\.\PhysicalDrive99`, "--dry-run", "--json"},
		{"move", src, `\\.\PhysicalDrive99`, "--dry-run", "--json"},
		{"hash", `\\.\NUL`, "--json"},
		{"hash", `\\.\PhysicalDrive99`, "--json"},
		{"hash", `\\?\Volume{00000000-0000-0000-0000-000000000000}`, "--json"},
		{"hash", "NUL", "--json"},
		{"list", `\\.\PhysicalDrive99`, "--json"},
		{"sizes", `\\.\PhysicalDrive99`, "--json"},
		{"delete", `\\.\PhysicalDrive99`, "--dry-run", "--json"},
		{"compare", dir, `\\.\PhysicalDrive99`, "--json"},
		{"check", `\\.\PhysicalDrive99`, "--json"},
		{"check-duplicates", `\\.\PhysicalDrive99`, "--json"},
		{"device", `\\.\PhysicalDrive99`, "info", "--json"},
		{"file", `\\.\NUL`, "info", "--json"},
		{`\\?\Volume{00000000-0000-0000-0000-000000000000}`, "info", "--json"},
		{"mkdir", `\\?\PhysicalDrive99`, "--json"},
		{"mkdir", `\\?\Volume{00000000-0000-0000-0000-000000000000}`, "--json"},
		{"write-text", `\\?\PhysicalDrive99`, "--text", "hi", "--json"},
		{"write-text", `\\?\Volume{00000000-0000-0000-0000-000000000000}`, "--text", "hi", "--json"},
		{"link", newLink, `\\.\PhysicalDrive99`, "--json"},
		{"backup", `\\.\PhysicalDrive99`, "--json"},
		{"restore", `\\.\PhysicalDrive99`, "--json"},
		{"rehash", `\\.\PhysicalDrive99`, "--json"},
	}

	for _, args := range cases {
		ans, raw, code := runJSONDispatch(t, args...)
		if code != 10 || ans.Status == "done" || ans.Verdict == string(VerdictDone) {
			t.Errorf("%v: code=%d status=%s verdict=%s, want exit 10 refusal; raw=%s", args, code, ans.Status, ans.Verdict, raw)
			continue
		}
		if !strings.Contains(raw, "names a raw device or a device object") {
			t.Errorf("%v: missing raw-device refusal message; raw=%s", args, raw)
		}
		if ans.Reason != "" && ans.Reason != reasonBadArgument {
			t.Errorf("%v: reason=%q, want %q; raw=%s", args, ans.Reason, reasonBadArgument, raw)
		}
	}
}
