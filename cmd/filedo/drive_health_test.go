//go:build windows

package main

import (
	"encoding/json"
	"strings"
	"testing"
)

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
		{"filedo.exe", "C:", "health", "json"},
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
