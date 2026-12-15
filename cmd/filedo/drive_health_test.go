//go:build windows

package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestDriveHealth_ParseNVMeHealthLog(t *testing.T) {
	// All-zero dummy buffer must be rejected so unsupported bridges never produce fake zeros.
	empty := make([]byte, 512)
	if got := parseNVMeHealthLog(empty); got != nil {
		t.Fatalf("all-zero NVMe buffer returned %+v, want nil", got)
	}
	if got := parseNVMeHealthLog(make([]byte, 64)); got != nil {
		t.Fatalf("short NVMe buffer returned %+v, want nil", got)
	}

	// Valid NVMe Health Info Log: 48 C (321 K), 0% wear, 12345 power-on hours, 0 media errors.
	buf := make([]byte, 512)
	binary.LittleEndian.PutUint16(buf[1:3], 321) // 321 K = 48 C
	buf[3] = 100                                 // AvailableSpare = 100%
	buf[5] = 0                                   // PercentageUsed = 0% (real zero)
	binary.LittleEndian.PutUint64(buf[128:136], 12345)
	binary.LittleEndian.PutUint64(buf[160:168], 0)

	got := parseNVMeHealthLog(buf)
	if got == nil {
		t.Fatal("valid NVMe log returned nil")
	}
	if got.Status != HealthStatusOK || got.Source != "nvme-health-log" {
		t.Errorf("status=%q source=%q, want ok / nvme-health-log", got.Status, got.Source)
	}
	if got.TemperatureC == nil || *got.TemperatureC != 48 {
		t.Errorf("TemperatureC=%v, want 48", got.TemperatureC)
	}
	if got.WearPercent == nil || *got.WearPercent != 0 {
		t.Errorf("WearPercent=%v, want 0", got.WearPercent)
	}
	if got.PowerOnHours == nil || *got.PowerOnHours != 12345 {
		t.Errorf("PowerOnHours=%v, want 12345", got.PowerOnHours)
	}
	if got.MediaErrors == nil || *got.MediaErrors != 0 {
		t.Errorf("MediaErrors=%v, want 0", got.MediaErrors)
	}
	if got.ReadErrorsTotal != nil || got.WriteErrorsTotal != nil {
		t.Errorf("NVMe log must leave ReadErrorsTotal/WriteErrorsTotal nil, got %v/%v", got.ReadErrorsTotal, got.WriteErrorsTotal)
	}
}

func TestDriveHealth_ParseStorageTemperatureProperty(t *testing.T) {
	if got := parseStorageTemperatureProperty(make([]byte, 20)); got != nil {
		t.Fatalf("short buffer returned %v, want nil", *got)
	}

	// Valid temperature = 41 C.
	buf := make([]byte, 40)
	binary.LittleEndian.PutUint16(buf[12:14], 1) // InfoCount = 1
	binary.LittleEndian.PutUint16(buf[26:28], uint16(int16(41)))
	got := parseStorageTemperatureProperty(buf)
	if got == nil || *got != 41 {
		t.Fatalf("TemperatureC=%v, want 41", got)
	}

	// STORAGE_TEMPERATURE_VALUE_NOT_REPORTED (-32768) must return nil.
	notRep := make([]byte, 40)
	binary.LittleEndian.PutUint16(notRep[12:14], 1)
	rawNotRep := int16(storageTempNotReported)
	binary.LittleEndian.PutUint16(notRep[26:28], uint16(rawNotRep))
	if got := parseStorageTemperatureProperty(notRep); got != nil {
		t.Fatalf("NOT_REPORTED returned %d, want nil", *got)
	}
}

func TestDriveHealth_ClassifyNoCounters(t *testing.T) {
	cases := []struct {
		name      string
		desc      diskStorageDescriptor
		wmiDenied bool
		ioctlErr  error
		want      DriveHealthStatus
		wantMsg   string
	}{
		{
			name:     "disconnected mid-query",
			desc:     diskStorageDescriptor{BusType: busTypeUSB, Removable: true},
			ioctlErr: windows.ERROR_DEVICE_NOT_CONNECTED,
			want:     HealthStatusUnavailable,
			wantMsg:  healthMsgUnavailable,
		},
		{
			name:      "removable USB flash drive without admin",
			desc:      diskStorageDescriptor{BusType: busTypeUSB, Removable: true, DriveType: windows.DRIVE_REMOVABLE},
			wmiDenied: true,
			want:      HealthStatusNotReported,
			wantMsg:   healthMsgNotReported,
		},
		{
			name:      "FileDO iSCSI virtual disk",
			desc:      diskStorageDescriptor{BusType: busTypeISCSI, DriveType: windows.DRIVE_FIXED},
			wmiDenied: true,
			want:      HealthStatusNotReported,
			wantMsg:   healthMsgNotReported,
		},
		{
			name:      "internal SATA drive blocked without admin",
			desc:      diskStorageDescriptor{BusType: 11, Removable: false, DriveType: windows.DRIVE_FIXED},
			wmiDenied: true,
			want:      HealthStatusRequiresAdmin,
			wantMsg:   healthMsgRequiresAdmin,
		},
		{
			name:      "internal SATA drive as admin with no counters",
			desc:      diskStorageDescriptor{BusType: 11, Removable: false, DriveType: windows.DRIVE_FIXED},
			wmiDenied: false,
			want:      HealthStatusNotReported,
			wantMsg:   healthMsgNotReported,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			status, msg := classifyNoCounters(tc.desc, tc.wmiDenied, tc.ioctlErr)
			if status != tc.want || msg != tc.wantMsg {
				t.Errorf("got (%q, %q), want (%q, %q)", status, msg, tc.want, tc.wantMsg)
			}
		})
	}
}

func TestDriveHealth_BoundedTimeoutAndCancel(t *testing.T) {
	origTimeout := driveHealthQueryTimeout
	origBackend := driveHealthBackend
	defer func() {
		driveHealthQueryTimeout = origTimeout
		driveHealthBackend = origBackend
	}()

	// 1. Stalled enclosure hits timeout cleanly.
	driveHealthQueryTimeout = 60 * time.Millisecond
	block := make(chan struct{})
	defer close(block)
	driveHealthBackend = func(ctx context.Context, rootPath string) *DriveHealthCounters {
		<-block
		return &DriveHealthCounters{Status: HealthStatusOK}
	}

	start := time.Now()
	got := queryDriveHealth(context.Background(), `D:\`)
	elapsed := time.Since(start)
	if got.Status != HealthStatusTimeout {
		t.Fatalf("status=%q, want timeout", got.Status)
	}
	if elapsed > 500*time.Millisecond {
		t.Fatalf("bounded wait took %v, want <= 500ms", elapsed)
	}
	if !strings.Contains(got.DisplayMessage(), "Unavailable") {
		t.Errorf("timeout message=%q, want Unavailable wording", got.DisplayMessage())
	}

	// 2. Pre-cancelled context returns immediately without calling backend.
	called := false
	driveHealthBackend = func(ctx context.Context, rootPath string) *DriveHealthCounters {
		called = true
		return &DriveHealthCounters{Status: HealthStatusOK}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	gotCancel := queryDriveHealth(ctx, `D:\`)
	if gotCancel.Status != HealthStatusUnavailable {
		t.Errorf("cancelled status=%q, want unavailable", gotCancel.Status)
	}
	if called {
		t.Errorf("backend was called despite already-cancelled context")
	}
}

func TestDriveHealth_FormatAndJSON(t *testing.T) {
	temp := 42
	wearZero := 0
	readZero := uint64(0)
	writeTotal := uint64(3)
	writeUnc := uint64(1)
	hours := uint64(1200)

	okHealth := &DriveHealthCounters{
		Status:                 HealthStatusOK,
		Source:                 "windows-storage",
		TemperatureC:           &temp,
		WearPercent:            &wearZero,
		ReadErrorsTotal:        &readZero,
		WriteErrorsTotal:       &writeTotal,
		WriteErrorsUncorrected: &writeUnc,
		PowerOnHours:           &hours,
		Note:                   driveHealthNote,
	}

	di := DeviceInfo{
		Path:       "D:",
		VolumeName: "Work",
		FileSystem: "NTFS",
		TotalBytes: 100 << 30,
		FreeBytes:  40 << 30,
		CanRead:    true,
		CanWrite:   true,
		Health:     okHealth,
	}

	txt := di.StringQuickFacts()
	for _, want := range []string{
		"Health Counters (as reported by Windows)",
		"Temperature:   42 C",
		"Wear:          0%",
		"Read Errors:   0",
		"Write Errors:  3 (1 uncorrected)",
		"Power-On:      1 200 hours",
		"separate from FileDO read and capacity test verdicts",
	} {
		if !strings.Contains(txt, want) {
			t.Errorf("text output missing %q:\n%s", want, txt)
		}
	}

	// Partial counters: unreported fields say Unavailable, never 0, and are omitted in JSON.
	partial := &DriveHealthCounters{
		Status:       HealthStatusOK,
		Source:       "storage-temperature",
		TemperatureC: &temp,
		Note:         driveHealthNote,
	}
	ptxt := partial.FormatHealthBlock()
	if !strings.Contains(ptxt, "Temperature:   42 C") || !strings.Contains(ptxt, "Wear:          Unavailable") ||
		!strings.Contains(ptxt, "Read Errors:   Unavailable") || !strings.Contains(ptxt, "Power-On:      Unavailable") {
		t.Errorf("partial text output unexpected:\n%s", ptxt)
	}

	di.Health = partial
	line, err := di.MarshalJSONLine()
	if err != nil {
		t.Fatalf("MarshalJSONLine failed: %v", err)
	}
	var raw map[string]interface{}
	if err := json.Unmarshal([]byte(line), &raw); err != nil {
		t.Fatalf("JSON unmarshal failed: %v\n%s", err, line)
	}
	if raw["schema"] != driveInfoSchema || int(raw["version"].(float64)) != driveInfoVersion {
		t.Errorf("schema/version mismatch: %v / %v", raw["schema"], raw["version"])
	}
	hMap := raw["health"].(map[string]interface{})
	if hMap["status"] != "ok" || int(hMap["temperatureC"].(float64)) != 42 {
		t.Errorf("health JSON mismatch: %v", hMap)
	}
	if _, hasWear := hMap["wearPercent"]; hasWear {
		t.Errorf("unreported wearPercent must be omitted from JSON, got %v", hMap["wearPercent"])
	}

	// Not reported & requires_admin plain messages.
	notRep := &DriveHealthCounters{Status: HealthStatusNotReported, Message: healthMsgNotReported, Note: driveHealthNote}
	if s := notRep.FormatHealthBlock(); !strings.Contains(s, healthMsgNotReported) || strings.Contains(s, "Temperature:") {
		t.Errorf("not_reported block unexpected:\n%s", s)
	}
	reqAdmin := &DriveHealthCounters{Status: HealthStatusRequiresAdmin, Message: healthMsgRequiresAdmin, Note: driveHealthNote}
	if s := reqAdmin.FormatHealthBlock(); !strings.Contains(s, healthMsgRequiresAdmin) {
		t.Errorf("requires_admin block unexpected:\n%s", s)
	}
}

func TestDriveHealth_MachineOutputDetection(t *testing.T) {
	yes := [][]string{
		{"filedo.exe", "C:", "info", "json"},
		{"filedo.exe", "C:", "info", "--json"},
		{"filedo.exe", "--no-history", "D:", "i", "json"},
		{"filedo.exe", "device", "C:", "info", "json"},
		{"filedo.exe", "d", "C:\\", "info", "--json"},
	}
	for _, argv := range yes {
		if !driveInfoMachineOutput(argv) {
			t.Errorf("driveInfoMachineOutput(%v) = false, want true", argv)
		}
	}

	no := [][]string{
		{"filedo.exe", "C:", "info"},
		{"filedo.exe", "C:", "short"},
		{"filedo.exe", "C:"},
		{"filedo.exe", `D:\Photos`, "info", "json"},
		{"filedo.exe", "vd", "status", "json"},
	}
	for _, argv := range no {
		if driveInfoMachineOutput(argv) {
			t.Errorf("driveInfoMachineOutput(%v) = true, want false", argv)
		}
	}
}
