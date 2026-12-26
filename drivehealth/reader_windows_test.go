//go:build windows

package drivehealth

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
	if got.Status != StatusOK || got.Source != "nvme-health-log" {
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
		desc      Descriptor
		wmiDenied bool
		ioctlErr  error
		want      Status
		wantMsg   string
	}{
		{
			name:     "disconnected mid-query",
			desc:     Descriptor{BusType: BusUSB, Removable: true},
			ioctlErr: windows.ERROR_DEVICE_NOT_CONNECTED,
			want:     StatusUnavailable,
			wantMsg:  MsgUnavailable,
		},
		{
			name:      "removable USB flash drive without admin",
			desc:      Descriptor{BusType: BusUSB, Removable: true, DriveType: windows.DRIVE_REMOVABLE},
			wmiDenied: true,
			want:      StatusNotReported,
			wantMsg:   MsgNotReported,
		},
		{
			name:      "FileDO iSCSI virtual disk",
			desc:      Descriptor{BusType: busTypeISCSI, DriveType: windows.DRIVE_FIXED},
			wmiDenied: true,
			want:      StatusNotReported,
			wantMsg:   MsgNotReported,
		},
		{
			name:      "internal SATA drive blocked without admin",
			desc:      Descriptor{BusType: 11, Removable: false, DriveType: windows.DRIVE_FIXED},
			wmiDenied: true,
			want:      StatusRequiresAdmin,
			wantMsg:   MsgRequiresAdmin,
		},
		{
			name:      "internal SATA drive as admin with no counters",
			desc:      Descriptor{BusType: 11, Removable: false, DriveType: windows.DRIVE_FIXED},
			wmiDenied: false,
			want:      StatusNotReported,
			wantMsg:   MsgNotReported,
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
	origTimeout := queryTimeout
	origBackend := backend
	defer func() {
		queryTimeout = origTimeout
		backend = origBackend
	}()

	// 1. Stalled enclosure hits timeout cleanly.
	queryTimeout = 60 * time.Millisecond
	block := make(chan struct{})
	defer close(block)
	backend = func(ctx context.Context, rootPath string) *Counters {
		<-block
		return &Counters{Status: StatusOK}
	}

	start := time.Now()
	got := Query(context.Background(), `D:\`)
	elapsed := time.Since(start)
	if got.Status != StatusTimeout {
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
	backend = func(ctx context.Context, rootPath string) *Counters {
		called = true
		return &Counters{Status: StatusOK}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	gotCancel := Query(ctx, `D:\`)
	if gotCancel.Status != StatusUnavailable {
		t.Errorf("cancelled status=%q, want unavailable", gotCancel.Status)
	}
	if called {
		t.Errorf("backend was called despite already-cancelled context")
	}
}

func TestDriveHealth_RowWithoutValues(t *testing.T) {
	row := map[string]any{"PowerOnHours": "34302", "ReadErrorsTotal": uint64(0), "Temperature": int32(0)}
	got := countersFromRow(func(name string) any { return row[name] })
	if got.PowerOnHours == nil || *got.PowerOnHours != 34302 || got.ReadErrorsTotal == nil || *got.ReadErrorsTotal != 0 {
		t.Fatalf("given values lost: %+v", got)
	}
	data, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"temperatureC", "wearPercent", "writeErrorsTotal", "readErrorsUncorrected", "mediaErrors"} {
		if strings.Contains(string(data), field) {
			t.Errorf("%s has no value and must be absent: %s", field, data)
		}
	}
}
