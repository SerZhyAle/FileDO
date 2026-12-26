package main

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"time"

	"golang.org/x/sys/windows/registry"
)

// query firmware (FILEDO-1085): the motherboard, BIOS and processor microcode as
// Windows publishes them in the registry, readable without administrator rights.
// Serial numbers and the machine UUID are never read.
const queryBIOSKey = `HARDWARE\DESCRIPTION\System\BIOS`

// queryFirmwareFields are the answer's fields in the order they are printed.
var queryFirmwareFields = []struct{ key, label, registryValue string }{
	{"boardVendor", "Motherboard vendor", "BaseBoardManufacturer"},
	{"boardModel", "Motherboard model", "BaseBoardProduct"},
	{"boardVersion", "Motherboard version", "BaseBoardVersion"},
	{"biosVendor", "BIOS vendor", "BIOSVendor"},
	{"biosVersion", "BIOS version", "BIOSVersion"},
	{"biosReleaseDate", "BIOS release date", "BIOSReleaseDate"},
	{"microcodeRevision", "CPU microcode revision", ""},
}

// queryBIOSDate turns the registry's mm/dd/yyyy into yyyy-mm-dd; a text in any
// other shape is passed through as it is.
func queryBIOSDate(raw string) string {
	if t, err := time.Parse("01/02/2006", raw); err == nil {
		return t.Format("2006-01-02")
	}
	return raw
}

// queryMicrocodeRevision decodes the "Update Revision" value. In the 8-byte form
// the revision is the high half (Intel); a zero high half leaves it in the low
// one (AMD). An empty or all-zero value is not a revision.
func queryMicrocodeRevision(raw []byte) string {
	var revision uint32
	if len(raw) >= 8 {
		revision = binary.LittleEndian.Uint32(raw[4:8])
	}
	if revision == 0 && len(raw) >= 4 {
		revision = binary.LittleEndian.Uint32(raw[:4])
	}
	if revision == 0 {
		return ""
	}
	return fmt.Sprintf("0x%X", revision)
}

// queryFirmwareAnswer builds the data and text lines; a value Windows does not
// publish is left out of the data and named as not reported in the text.
func queryFirmwareAnswer(values map[string]string) (map[string]any, []string) {
	data := map[string]any{}
	lines := make([]string, 0, len(queryFirmwareFields))
	for _, f := range queryFirmwareFields {
		value := values[f.key]
		if value == "" {
			lines = append(lines, f.label+": not reported")
			continue
		}
		data[f.key] = value
		lines = append(lines, f.label+": "+value)
	}
	return data, lines
}

func queryFirmware(_ context.Context, _ []string) (map[string]any, []string, error) {
	values := map[string]string{}
	var boardErr, cpuErr error

	if k, err := registry.OpenKey(registry.LOCAL_MACHINE, queryBIOSKey, registry.QUERY_VALUE); err != nil {
		boardErr = fmt.Errorf("read the motherboard and BIOS facts: %w", err)
	} else {
		defer k.Close()
		for _, f := range queryFirmwareFields {
			if f.registryValue == "" {
				continue
			}
			if raw, _, err := k.GetStringValue(f.registryValue); err == nil {
				values[f.key] = strings.TrimSpace(raw)
			}
		}
		values["biosReleaseDate"] = queryBIOSDate(values["biosReleaseDate"])
	}

	if k, err := registry.OpenKey(registry.LOCAL_MACHINE, queryCentralProcessorKey, registry.QUERY_VALUE); err != nil {
		cpuErr = fmt.Errorf("read the processor microcode revision: %w", err)
	} else {
		defer k.Close()
		if raw, _, err := k.GetBinaryValue("Update Revision"); err == nil {
			values["microcodeRevision"] = queryMicrocodeRevision(raw)
		}
	}

	data, lines := queryFirmwareAnswer(values)
	err := errors.Join(boardErr, cpuErr)
	if err != nil {
		data["incomplete"] = true
	}
	return data, lines, err
}
