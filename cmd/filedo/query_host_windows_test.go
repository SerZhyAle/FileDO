package main

import (
	"context"
	"fmt"
	"math"
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows/registry"
)

func openScratchRegistryKey(t *testing.T) registry.Key {
	t.Helper()
	name := fmt.Sprintf(`Software\FileDO_QueryEditionTest_%d_%d`, os.Getpid(), time.Now().UnixNano())
	k, _, err := registry.CreateKey(registry.CURRENT_USER, name, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		t.Fatalf("CreateKey %s: %v", name, err)
	}
	t.Cleanup(func() {
		_ = k.Close()
		_ = registry.DeleteKey(registry.CURRENT_USER, name)
	})
	return k
}

func TestReadWindowsEditionFromKey(t *testing.T) {
	t.Run("full trimmed values", func(t *testing.T) {
		k := openScratchRegistryKey(t)
		if err := k.SetStringValue("EditionID", " Professional "); err != nil {
			t.Fatal(err)
		}
		if err := k.SetStringValue("InstallationType", " Client "); err != nil {
			t.Fatal(err)
		}
		if err := k.SetDWordValue("UBR", 10251); err != nil {
			t.Fatal(err)
		}
		ed := readWindowsEditionFromKey(k)
		if ed.editionId != "Professional" || ed.installationType != "Client" || !ed.hasUBR || ed.ubr != 10251 {
			t.Fatalf("got %+v", ed)
		}
	})

	t.Run("zero ubr is preserved", func(t *testing.T) {
		k := openScratchRegistryKey(t)
		if err := k.SetDWordValue("UBR", 0); err != nil {
			t.Fatal(err)
		}
		ed := readWindowsEditionFromKey(k)
		if !ed.hasUBR || ed.ubr != 0 || ed.editionId != "" || ed.installationType != "" {
			t.Fatalf("got %+v", ed)
		}
		data := map[string]any{"osVersion": "10.0.26200"}
		applyWindowsEdition(data, ed)
		if v, ok := data["ubr"]; !ok || v != uint32(0) {
			t.Fatalf("ubr = %#v (present=%v), want uint32(0)", v, ok)
		}
		if _, ok := data["editionId"]; ok {
			t.Fatalf("unexpected editionId in %+v", data)
		}
		if _, ok := data["installationType"]; ok {
			t.Fatalf("unexpected installationType in %+v", data)
		}
	})

	t.Run("missing and blank values are omitted", func(t *testing.T) {
		k := openScratchRegistryKey(t)
		if err := k.SetStringValue("EditionID", "   "); err != nil {
			t.Fatal(err)
		}
		if err := k.SetStringValue("InstallationType", ""); err != nil {
			t.Fatal(err)
		}
		ed := readWindowsEditionFromKey(k)
		if ed.editionId != "" || ed.installationType != "" || ed.hasUBR {
			t.Fatalf("got %+v, want empty", ed)
		}
		data := map[string]any{"osVersion": "10.0.26200"}
		applyWindowsEdition(data, ed)
		if len(data) != 1 {
			t.Fatalf("data = %+v, want only existing osVersion", data)
		}
		if line := formatWindowsEditionLine(ed); line != "" {
			t.Fatalf("formatWindowsEditionLine = %q, want empty", line)
		}
	})

	t.Run("wrong registry types are omitted", func(t *testing.T) {
		k := openScratchRegistryKey(t)
		if err := k.SetDWordValue("EditionID", 1); err != nil {
			t.Fatal(err)
		}
		if err := k.SetDWordValue("InstallationType", 2); err != nil {
			t.Fatal(err)
		}
		if err := k.SetStringValue("UBR", "123"); err != nil {
			t.Fatal(err)
		}
		ed := readWindowsEditionFromKey(k)
		if ed.editionId != "" || ed.installationType != "" || ed.hasUBR {
			t.Fatalf("got %+v, want empty", ed)
		}
	})
}

func TestApplyAndFormatWindowsEdition(t *testing.T) {
	cases := []struct {
		name     string
		ed       queryWindowsEdition
		wantKeys []string
		wantLine string
	}{
		{
			name:     "all three",
			ed:       queryWindowsEdition{editionId: "ServerStandard", installationType: "Server Core", ubr: 42, hasUBR: true},
			wantKeys: []string{"editionId", "installationType", "ubr"},
			wantLine: "Edition: ServerStandard (Server Core, UBR 42)",
		},
		{
			name:     "edition only",
			ed:       queryWindowsEdition{editionId: "Core"},
			wantKeys: []string{"editionId"},
			wantLine: "Edition: Core",
		},
		{
			name:     "type and ubr only",
			ed:       queryWindowsEdition{installationType: "Client", ubr: 0, hasUBR: true},
			wantKeys: []string{"installationType", "ubr"},
			wantLine: "Edition: Client, UBR 0",
		},
		{
			name:     "none",
			ed:       queryWindowsEdition{},
			wantKeys: nil,
			wantLine: "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			data := map[string]any{"osVersion": "keep"}
			applyWindowsEdition(data, tc.ed)
			if data["osVersion"] != "keep" {
				t.Fatalf("existing osVersion changed: %+v", data)
			}
			if len(data) != 1+len(tc.wantKeys) {
				t.Fatalf("data = %+v, want %d added keys %v", data, len(tc.wantKeys), tc.wantKeys)
			}
			for _, key := range tc.wantKeys {
				if _, ok := data[key]; !ok {
					t.Errorf("missing %q in %+v", key, data)
				}
			}
			if got := formatWindowsEditionLine(tc.ed); got != tc.wantLine {
				t.Errorf("formatWindowsEditionLine = %q, want %q", got, tc.wantLine)
			}
		})
	}
}

func TestQuerySystemWindowsEdition(t *testing.T) {
	resetRunOutcome()
	data, lines, err := querySystem(context.Background(), nil)
	if err != nil {
		t.Fatalf("querySystem: %v", err)
	}
	for _, key := range []string{"osVersion", "logicalProcessors", "uptimeSeconds", "architecture", "totalPhysicalBytes", "availablePhysicalBytes"} {
		if _, ok := data[key]; !ok {
			t.Errorf("missing existing field %q in %+v", key, data)
		}
	}
	if _, ok := data["incomplete"]; ok {
		t.Errorf("unexpected incomplete flag in %+v", data)
	}

	k, regErr := registry.OpenKey(registry.LOCAL_MACHINE, queryWindowsCurrentVersionKey, registry.QUERY_VALUE|registry.WOW64_64KEY)
	if regErr != nil {
		for _, key := range []string{"editionId", "installationType", "ubr"} {
			if _, ok := data[key]; ok {
				t.Errorf("expected %q absent when registry key unreadable", key)
			}
		}
		return
	}
	defer k.Close()

	checkString := func(regName, jsonName string) {
		raw, _, rerr := k.GetStringValue(regName)
		want := strings.TrimSpace(raw)
		got, present := data[jsonName]
		if rerr != nil || want == "" {
			if present {
				t.Errorf("%s = %#v, want absent", jsonName, got)
			}
			return
		}
		if !present || got != want {
			t.Errorf("%s = %#v (present=%v), want %q", jsonName, got, present, want)
		}
	}
	checkString("EditionID", "editionId")
	checkString("InstallationType", "installationType")

	ubr, _, uerr := k.GetIntegerValue("UBR")
	gotUBR, hasUBR := data["ubr"]
	if uerr != nil || ubr > math.MaxUint32 {
		if hasUBR {
			t.Errorf("ubr = %#v, want absent", gotUBR)
		}
	} else if !hasUBR || gotUBR != uint32(ubr) {
		t.Errorf("ubr = %#v (present=%v), want %d", gotUBR, hasUBR, uint32(ubr))
	}

	_, hasAny := data["editionId"]
	if !hasAny {
		_, hasAny = data["installationType"]
	}
	if !hasAny {
		hasAny = hasUBR
	}
	foundLine := false
	for _, line := range lines {
		if strings.HasPrefix(line, "Edition: ") {
			foundLine = true
			break
		}
	}
	if hasAny && !foundLine {
		t.Errorf("lines missing Edition summary: %v", lines)
	}
}
