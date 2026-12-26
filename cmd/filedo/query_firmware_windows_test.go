package main

import (
	"context"
	"strings"
	"testing"
)

func TestQueryFirmwareDecoding(t *testing.T) {
	for raw, want := range map[string]string{
		"08/05/2025": "2025-08-05",
		"2025":       "2025",
		"":           "",
	} {
		if got := queryBIOSDate(raw); got != want {
			t.Errorf("queryBIOSDate(%q) = %q, want %q", raw, got, want)
		}
	}
	for _, tc := range []struct {
		raw  []byte
		want string
	}{
		{[]byte{0x2f, 0x01, 0, 0}, "0x12F"},
		{[]byte{0, 0, 0, 0, 0x2f, 0x01, 0, 0}, "0x12F"},
		{[]byte{0x16, 0x12, 0x60, 0x0a, 0, 0, 0, 0}, "0xA601216"},
		{[]byte{0, 0, 0, 0}, ""},
		{nil, ""},
	} {
		if got := queryMicrocodeRevision(tc.raw); got != tc.want {
			t.Errorf("queryMicrocodeRevision(% x) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestQueryFirmwareAnswer(t *testing.T) {
	data, lines := queryFirmwareAnswer(map[string]string{"boardModel": "X1"})
	if len(data) != 1 || data["boardModel"] != "X1" {
		t.Errorf("data = %v, want only boardModel", data)
	}
	if len(lines) != len(queryFirmwareFields) || !strings.Contains(strings.Join(lines, "\n"), "BIOS version: not reported") {
		t.Errorf("lines = %v", lines)
	}
}

// The live read of this PC: the BIOS version is published by every firmware.
func TestQueryFirmwareHost(t *testing.T) {
	data, _, err := queryFirmware(context.Background(), nil)
	if err != nil {
		t.Fatalf("queryFirmware: %v", err)
	}
	if data["biosVersion"] == nil {
		t.Errorf("no BIOS version in %v", data)
	}
	if err := queryRequest("firmware", []string{"firmware", "x"}); err == nil {
		t.Error("query firmware accepted an argument")
	}
}
