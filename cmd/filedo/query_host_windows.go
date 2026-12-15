package main

import (
	"context"
	"debug/pe"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var (
	queryKernel32                         = windows.NewLazySystemDLL("kernel32.dll")
	queryGlobalMemoryStatusEx             = queryKernel32.NewProc("GlobalMemoryStatusEx")
	queryGetLogicalProcessorInformationEx = queryKernel32.NewProc("GetLogicalProcessorInformationEx")

	queryPDH                 = windows.NewLazySystemDLL("pdh.dll")
	queryPDHOpen             = queryPDH.NewProc("PdhOpenQueryW")
	queryPDHClose            = queryPDH.NewProc("PdhCloseQuery")
	queryPDHAddEnglish       = queryPDH.NewProc("PdhAddEnglishCounterW")
	queryPDHCollect          = queryPDH.NewProc("PdhCollectQueryData")
	queryPDHFormattedCounter = queryPDH.NewProc("PdhGetFormattedCounterValue")
)

const (
	queryCentralProcessorKey = `HARDWARE\DESCRIPTION\System\CentralProcessor\0`
	relationProcessorCore    = 0
)

type queryProcessorIdentity struct {
	name          string
	physicalCores uint32
	baseClockMHz  uint32
}

func readProcessorRegistry() (name string, baseClockMHz uint32) {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, queryCentralProcessorKey, registry.QUERY_VALUE)
	if err != nil {
		return "", 0
	}
	defer k.Close()
	if raw, _, err := k.GetStringValue("ProcessorNameString"); err == nil {
		name = strings.TrimSpace(raw)
	}
	if mhz, _, err := k.GetIntegerValue("~MHz"); err == nil && mhz > 0 && mhz <= math.MaxUint32 {
		baseClockMHz = uint32(mhz)
	}
	return name, baseClockMHz
}

func readPhysicalCoreCount() uint32 {
	if err := queryGetLogicalProcessorInformationEx.Find(); err != nil {
		return 0
	}
	var length uint32
	ok, _, err := queryGetLogicalProcessorInformationEx.Call(
		uintptr(relationProcessorCore),
		0,
		uintptr(unsafe.Pointer(&length)),
	)
	if ok != 0 || !errors.Is(err, windows.ERROR_INSUFFICIENT_BUFFER) || length == 0 {
		return 0
	}
	buf := make([]byte, length)
	ok, _, _ = queryGetLogicalProcessorInformationEx.Call(
		uintptr(relationProcessorCore),
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(unsafe.Pointer(&length)),
	)
	if ok == 0 || int(length) > len(buf) {
		return 0
	}
	return countPhysicalCoresFromBuffer(buf[:length])
}

func countPhysicalCoresFromBuffer(buf []byte) uint32 {
	var cores uint32
	offset := 0
	for offset+8 <= len(buf) {
		rel := binary.LittleEndian.Uint32(buf[offset : offset+4])
		size := binary.LittleEndian.Uint32(buf[offset+4 : offset+8])
		if size < 8 || uint64(size) > uint64(len(buf)-offset) {
			break
		}
		if rel == relationProcessorCore {
			cores++
		}
		offset += int(size)
	}
	return cores
}

func readProcessorIdentity() queryProcessorIdentity {
	name, baseClockMHz := readProcessorRegistry()
	return queryProcessorIdentity{
		name:          name,
		physicalCores: readPhysicalCoreCount(),
		baseClockMHz:  baseClockMHz,
	}
}

func applyProcessorIdentity(data map[string]any, id queryProcessorIdentity) {
	if id.name != "" {
		data["processorName"] = id.name
	}
	if id.physicalCores > 0 {
		data["physicalCores"] = id.physicalCores
	}
	if id.baseClockMHz > 0 {
		data["baseClockMHz"] = id.baseClockMHz
	}
}

func formatProcessorLine(id queryProcessorIdentity) string {
	var details []string
	if id.physicalCores > 0 {
		details = append(details, fmt.Sprintf("%d physical cores", id.physicalCores))
	}
	if id.baseClockMHz > 0 {
		details = append(details, fmt.Sprintf("%d MHz", id.baseClockMHz))
	}
	if id.name != "" && len(details) > 0 {
		return fmt.Sprintf("Processor: %s (%s)", id.name, strings.Join(details, ", "))
	}
	if id.name != "" {
		return "Processor: " + id.name
	}
	if len(details) > 0 {
		return "Processor: " + strings.Join(details, ", ")
	}
	return ""
}

type queryMemoryStatus struct {
	length, load                     uint32
	totalPhysical, availablePhysical uint64
	totalPageFile, availablePageFile uint64
	totalVirtual, availableVirtual   uint64
	availableExtendedVirtual         uint64
}

func querySystem(_ context.Context, _ []string) (map[string]any, []string, error) {
	version := windows.RtlGetVersion()
	build := fmt.Sprintf("%d.%d.%d", version.MajorVersion, version.MinorVersion, version.BuildNumber)
	cpus := windows.GetActiveProcessorCount(windows.ALL_PROCESSOR_GROUPS)
	uptime := windows.DurationSinceBoot().Truncate(time.Second)
	data := map[string]any{
		"osVersion": build, "logicalProcessors": cpus,
		"uptimeSeconds": int64(uptime / time.Second),
	}
	lines := []string{
		"Windows " + build,
		fmt.Sprintf("Uptime %s, logical processors %d", uptime, cpus),
	}
	procID := readProcessorIdentity()
	applyProcessorIdentity(data, procID)
	if procLine := formatProcessorLine(procID); procLine != "" {
		lines = append(lines, procLine)
	}
	var processMachine, nativeMachine uint16
	archErr := windows.IsWow64Process2(windows.CurrentProcess(), &processMachine, &nativeMachine)
	if archErr == nil {
		architecture := map[uint16]string{
			pe.IMAGE_FILE_MACHINE_I386: "x86", pe.IMAGE_FILE_MACHINE_AMD64: "x64",
			pe.IMAGE_FILE_MACHINE_ARMNT: "arm", pe.IMAGE_FILE_MACHINE_ARM64: "arm64",
		}[nativeMachine]
		if architecture == "" {
			architecture = fmt.Sprintf("unknown (0x%04x)", nativeMachine)
		}
		data["architecture"] = architecture
		lines[0] += " (" + architecture + ")"
	} else {
		archErr = fmt.Errorf("read the native Windows architecture: %w", archErr)
	}

	var mem queryMemoryStatus
	mem.length = uint32(unsafe.Sizeof(mem))
	ok, _, err := queryGlobalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&mem)))
	if ok == 0 {
		data["incomplete"] = true
		return data, lines, errors.Join(archErr, fmt.Errorf("read available physical memory: %w", err))
	}
	data["totalPhysicalBytes"] = mem.totalPhysical
	data["availablePhysicalBytes"] = mem.availablePhysical
	lines = append(lines, fmt.Sprintf("Physical memory: %d bytes available of %d", mem.availablePhysical, mem.totalPhysical))
	if archErr != nil {
		data["incomplete"] = true
	}
	return data, lines, archErr
}

const (
	queryCPUSample  = time.Second
	pdhFormatDouble = 0x00000200
	pdhNewData      = 1
)

type queryPDHValue struct {
	status uint32
	value  float64
}

func queryCPU(ctx context.Context, _ []string) (map[string]any, []string, error) {
	if err := queryPDHOpen.Find(); err != nil {
		return nil, nil, fmt.Errorf("load Windows CPU performance counters: %w", err)
	}
	var query, counter uintptr
	status, _, _ := queryPDHOpen.Call(0, 0, uintptr(unsafe.Pointer(&query)))
	if uint32(status) != 0 {
		return nil, nil, fmt.Errorf("open CPU performance query: PDH status 0x%08x", uint32(status))
	}
	defer queryPDHClose.Call(query)
	path, err := windows.UTF16PtrFromString(`\Processor Information(_Total)\% Processor Time`)
	if err != nil {
		return nil, nil, err
	}
	status, _, _ = queryPDHAddEnglish.Call(query, uintptr(unsafe.Pointer(path)), 0, uintptr(unsafe.Pointer(&counter)))
	if uint32(status) != 0 {
		return nil, nil, fmt.Errorf("find the total CPU time counter: PDH status 0x%08x", uint32(status))
	}
	status, _, _ = queryPDHCollect.Call(query)
	if uint32(status) != 0 {
		return nil, nil, fmt.Errorf("start the CPU sample: PDH status 0x%08x", uint32(status))
	}
	start := time.Now()
	timer := time.NewTimer(queryCPUSample)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	case <-timer.C:
	}
	status, _, _ = queryPDHCollect.Call(query)
	sampled := time.Since(start)
	if uint32(status) != 0 {
		return nil, nil, fmt.Errorf("finish the CPU sample: PDH status 0x%08x", uint32(status))
	}
	var value queryPDHValue
	status, _, _ = queryPDHFormattedCounter.Call(counter, pdhFormatDouble, 0, uintptr(unsafe.Pointer(&value)))
	if uint32(status) != 0 || (value.status != 0 && value.status != pdhNewData) || math.IsNaN(value.value) || value.value < 0 || value.value > 100 {
		return nil, nil, fmt.Errorf("CPU utilization is unavailable: PDH status 0x%08x, data status 0x%08x", uint32(status), value.status)
	}
	data := map[string]any{"percent": value.value, "sampleMs": sampled.Milliseconds()}
	lines := []string{fmt.Sprintf("CPU utilization: %.1f%% over %d ms", value.value, sampled.Milliseconds())}
	procID := readProcessorIdentity()
	applyProcessorIdentity(data, procID)
	if procLine := formatProcessorLine(procID); procLine != "" {
		lines = append(lines, procLine)
	}
	return data, lines, nil
}
