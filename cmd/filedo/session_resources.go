//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"filedo/sessionhost"
)

const (
	sessionHostStatusRunning = "running"
	sessionHostStatusStopped = "stopped"
	sessionHostStatusUnknown = "unknown"
)

// Injectable seams for unit tests.
var (
	sessionSampleMemory   = sessionhost.SampleMemory
	sessionSampleCPU      = sessionhost.SampleCPU
	sessionCollectDevices = CollectDevicesSnapshot
)

type sessionResourcesSnapshot struct {
	HostRunning   bool
	HostStatus    string
	HostPID       int
	HostError     string
	Memory        sessionhost.IPCMemoryResource
	CPU           sessionhost.CPUSample
	SlotsStatus   string
	SlotsError    string
	Slots         []sessionhost.SlotState
	DevicesStatus string
	DevicesError  string
	LeasesStatus  string
	ADBStatus     string
	ProbeCached   bool
	ProbeAgeMs    int64
	CheckedAt     string
	Devices       []DeviceStatus
}

func normalizeMemoryResource(s sessionhost.MemorySample, minFreeMB uint64) sessionhost.IPCMemoryResource {
	if s.Status == sessionhost.MetricStatusOK && s.AvailableMB != nil && s.TotalMB != nil {
		availMB := *s.AvailableMB
		totalMB := *s.TotalMB
		out := sessionhost.IPCMemoryResource{
			Status:          sessionhost.MetricStatusOK,
			AvailableMB:     &availMB,
			TotalMB:         &totalMB,
			MinFreeMemoryMB: minFreeMB,
		}
		if s.AvailableBytes != nil {
			b := *s.AvailableBytes
			out.AvailableBytes = &b
		}
		if s.TotalBytes != nil {
			b := *s.TotalBytes
			out.TotalBytes = &b
		}
		return out
	}
	msg := sessionhost.RedactText(strings.TrimSpace(s.Error))
	if msg == "" {
		msg = "physical memory could not be read"
	}
	return sessionhost.IPCMemoryResource{
		Status:          sessionhost.MetricStatusUnknown,
		MinFreeMemoryMB: minFreeMB,
		Error:           msg,
	}
}

func normalizeIPCMemoryResource(m sessionhost.IPCMemoryResource) sessionhost.IPCMemoryResource {
	if m.Status == sessionhost.MetricStatusOK && m.AvailableMB != nil && m.TotalMB != nil {
		availMB := *m.AvailableMB
		totalMB := *m.TotalMB
		out := sessionhost.IPCMemoryResource{
			Status:          sessionhost.MetricStatusOK,
			AvailableMB:     &availMB,
			TotalMB:         &totalMB,
			MinFreeMemoryMB: m.MinFreeMemoryMB,
		}
		if m.AvailableBytes != nil {
			b := *m.AvailableBytes
			out.AvailableBytes = &b
		}
		if m.TotalBytes != nil {
			b := *m.TotalBytes
			out.TotalBytes = &b
		}
		return out
	}
	msg := sessionhost.RedactText(strings.TrimSpace(m.Error))
	if msg == "" {
		msg = "physical memory could not be read"
	}
	return sessionhost.IPCMemoryResource{
		Status:          sessionhost.MetricStatusUnknown,
		MinFreeMemoryMB: m.MinFreeMemoryMB,
		Error:           msg,
	}
}

func normalizeCPUSample(s sessionhost.CPUSample) sessionhost.CPUSample {
	if s.Status == sessionhost.MetricStatusOK && s.Percent != nil {
		pct := *s.Percent
		out := sessionhost.CPUSample{
			Status:  sessionhost.MetricStatusOK,
			Percent: &pct,
		}
		if s.SampleMs != nil {
			ms := *s.SampleMs
			out.SampleMs = &ms
		}
		return out
	}
	msg := sessionhost.RedactText(strings.TrimSpace(s.Error))
	if msg == "" {
		msg = "CPU utilization could not be read"
	}
	return sessionhost.CPUSample{
		Status: sessionhost.MetricStatusUnknown,
		Error:  msg,
	}
}

func redactSlotStates(src []sessionhost.SlotState) []sessionhost.SlotState {
	out := make([]sessionhost.SlotState, len(src))
	for i, s := range src {
		holders := make([]sessionhost.SlotHolder, len(s.Holders))
		for j, h := range s.Holders {
			h.Profile = sessionhost.RedactText(h.Profile)
			h.Title = sessionhost.RedactText(h.Title)
			holders[j] = h
		}
		out[i] = sessionhost.SlotState{
			Name:    s.Name,
			Limit:   s.Limit,
			Used:    s.Used,
			Free:    s.Free,
			Holders: holders,
		}
	}
	return out
}

func collectSessionResources(ctx context.Context) (sessionResourcesSnapshot, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return sessionResourcesSnapshot{}, err
	}

	var (
		snap     sessionResourcesSnapshot
		mu       sync.Mutex
		canceled bool
		wg       sync.WaitGroup
	)

	wg.Add(2)

	// Host RAM, CPU, and slot occupancy (never auto-starts the resident host).
	go func() {
		defer wg.Done()
		var (
			hostRunning bool
			hostStatus  string
			hostPID     int
			hostErrMsg  string
			mem         sessionhost.IPCMemoryResource
			cpu         sessionhost.CPUSample
			slotsStatus string
			slotsErrMsg string
			slots       []sessionhost.SlotState
		)

		client, err := sessionNewClient()
		var res sessionhost.IPCResourcesResult
		if err == nil {
			res, err = client.Resources(ctx, sessionhost.IPCResourcesParams{})
		}

		switch {
		case err == nil:
			hostRunning = res.HostRunning
			hostStatus = sessionHostStatusRunning
			hostPID = res.HostPID
			mem = normalizeIPCMemoryResource(res.Memory)
			cpu = normalizeCPUSample(res.CPU)
			if res.SlotsStatus == sessionhost.MetricStatusOK {
				slotsStatus = sessionhost.MetricStatusOK
				slots = redactSlotStates(res.Slots)
			} else {
				slotsStatus = sessionhost.MetricStatusUnknown
				slotsErrMsg = sessionhost.RedactText(strings.TrimSpace(res.SlotsError))
				if slotsErrMsg == "" {
					slotsErrMsg = "slot state could not be read"
				}
				slots = []sessionhost.SlotState{}
			}

		case errors.Is(err, sessionhost.ErrHostNotRunning):
			hostRunning = false
			hostStatus = sessionHostStatusStopped
			cfg, cfgErr := sessionLoadConfig()
			memSample := sessionSampleMemory()
			cpuSample := sessionSampleCPU(ctx, 0)
			if cfgErr != nil {
				mem = normalizeMemoryResource(memSample, 0)
				cpu = normalizeCPUSample(cpuSample)
				slotsStatus = sessionhost.MetricStatusUnknown
				slotsErrMsg = sessionhost.RedactText(strings.TrimSpace(cfgErr.Error()))
				if slotsErrMsg == "" {
					slotsErrMsg = "slot settings could not be read"
				}
				slots = []sessionhost.SlotState{}
			} else {
				mem = normalizeMemoryResource(memSample, cfg.MinFreeMemoryMB)
				cpu = normalizeCPUSample(cpuSample)
				sm, smErr := sessionhost.NewSlotManager(cfg.Slots, 0)
				if smErr != nil {
					slotsStatus = sessionhost.MetricStatusUnknown
					slotsErrMsg = sessionhost.RedactText(strings.TrimSpace(smErr.Error()))
					if slotsErrMsg == "" {
						slotsErrMsg = "slot settings are invalid"
					}
					slots = []sessionhost.SlotState{}
				} else {
					slotsStatus = sessionhost.MetricStatusOK
					slots = redactSlotStates(sm.Snapshot())
				}
			}

		default:
			if errors.Is(err, context.Canceled) || ctx.Err() != nil {
				mu.Lock()
				canceled = true
				mu.Unlock()
				return
			}
			hostRunning = false
			hostStatus = sessionHostStatusUnknown
			hostErrMsg = sessionhost.RedactText(strings.TrimSpace(err.Error()))
			if hostErrMsg == "" {
				hostErrMsg = "session host state could not be read"
			}
			var minFreeMB uint64
			if cfg, cfgErr := sessionLoadConfig(); cfgErr == nil {
				minFreeMB = cfg.MinFreeMemoryMB
			}
			mem = normalizeMemoryResource(sessionSampleMemory(), minFreeMB)
			cpu = normalizeCPUSample(sessionSampleCPU(ctx, 0))
			// Never claim slots are free when the session host state is unknown.
			slotsStatus = sessionhost.MetricStatusUnknown
			slotsErrMsg = hostErrMsg
			slots = []sessionhost.SlotState{}
		}

		mu.Lock()
		snap.HostRunning = hostRunning
		snap.HostStatus = hostStatus
		snap.HostPID = hostPID
		snap.HostError = hostErrMsg
		snap.Memory = mem
		snap.CPU = cpu
		snap.SlotsStatus = slotsStatus
		snap.SlotsError = slotsErrMsg
		snap.Slots = slots
		mu.Unlock()
	}()

	// Live devices and always-fresh read-only lease state.
	go func() {
		defer wg.Done()
		devSnap, devErr := sessionCollectDevices(ctx, DevicesSnapshotOptions{})
		if devErr != nil {
			if errors.Is(devErr, context.Canceled) || ctx.Err() != nil {
				mu.Lock()
				canceled = true
				mu.Unlock()
				return
			}
			msg := sessionhost.RedactText(strings.TrimSpace(devErr.Error()))
			if msg == "" {
				msg = "device status could not be read"
			}
			mu.Lock()
			snap.DevicesStatus = sessionhost.MetricStatusUnknown
			snap.DevicesError = msg
			snap.LeasesStatus = devicesLeasesStatusUnknown
			snap.ADBStatus = devicesConnUnknown
			snap.Devices = []DeviceStatus{}
			mu.Unlock()
			return
		}

		leasesStatus := devSnap.LeasesStatus
		if leasesStatus == "" {
			leasesStatus = devicesLeasesStatusUnknown
		}
		adbStatus := devSnap.ADBStatus
		if adbStatus == "" {
			adbStatus = devicesConnUnknown
		}
		devs := make([]DeviceStatus, len(devSnap.Devices))
		for i, d := range devSnap.Devices {
			if d.ConnectionState == "" {
				d.ConnectionState = devicesConnUnknown
			}
			if d.Use == "" {
				d.Use = devicesUseUnknown
			}
			devs[i] = d
		}

		mu.Lock()
		snap.DevicesStatus = sessionhost.MetricStatusOK
		snap.LeasesStatus = leasesStatus
		snap.ADBStatus = adbStatus
		snap.ProbeCached = devSnap.ProbeCached
		snap.ProbeAgeMs = devSnap.ProbeAgeMs
		snap.CheckedAt = devSnap.CheckedAt
		snap.Devices = devs
		mu.Unlock()
	}()

	wg.Wait()

	if canceled || ctx.Err() != nil || runStopRequested() {
		return sessionResourcesSnapshot{}, context.Canceled
	}
	return snap, nil
}

func runSessionResources() error {
	snap, err := collectSessionResources(sessionContext())
	if err != nil {
		if errors.Is(err, context.Canceled) || runStopRequested() {
			return exitClassf(16, "session resources: stopped by caller")
		}
		return &jsonRefusalError{
			code:   2,
			reason: "not-proven",
			err:    fmt.Errorf("session resources: %s", sessionhost.RedactText(err.Error())),
		}
	}

	slotsUsed := 0
	for _, s := range snap.Slots {
		slotsUsed += s.Used
	}
	connected := 0
	inUse := 0
	for _, d := range snap.Devices {
		if d.Connected {
			connected++
		}
		if d.Use == devicesUseInUse {
			inUse++
		}
	}

	runNumber("slotCount", len(snap.Slots))
	runNumber("slotsUsed", slotsUsed)
	runNumber("deviceCount", len(snap.Devices))
	runNumber("devicesConnected", connected)
	runNumber("devicesInUse", inUse)

	data := map[string]interface{}{
		"hostRunning":   snap.HostRunning,
		"hostStatus":    snap.HostStatus,
		"memory":        snap.Memory,
		"cpu":           snap.CPU,
		"slotsStatus":   snap.SlotsStatus,
		"slots":         snap.Slots,
		"devicesStatus": snap.DevicesStatus,
		"leasesStatus":  snap.LeasesStatus,
		"adbStatus":     snap.ADBStatus,
		"probeCached":   snap.ProbeCached,
		"probeAgeMs":    snap.ProbeAgeMs,
		"devices":       snap.Devices,
	}
	if snap.HostPID > 0 {
		data["hostPid"] = snap.HostPID
	}
	if snap.HostError != "" {
		data["hostError"] = snap.HostError
	}
	if snap.SlotsError != "" {
		data["slotsError"] = snap.SlotsError
	}
	if snap.DevicesError != "" {
		data["devicesError"] = snap.DevicesError
	}
	if snap.CheckedAt != "" {
		data["checkedAt"] = snap.CheckedAt
	}
	runSetData(data)

	summary := formatSessionResourcesSummary(snap, slotsUsed, connected, inUse)
	runSummary(summary)
	if !jsonOutputMode {
		fmt.Print(formatSessionResourcesText(snap, connected, inUse))
	}
	return nil
}

func formatSessionResourcesSummary(snap sessionResourcesSnapshot, slotsUsed, connected, inUse int) string {
	memText := "unknown"
	if snap.Memory.Status == sessionhost.MetricStatusOK && snap.Memory.AvailableMB != nil && snap.Memory.TotalMB != nil {
		memText = fmt.Sprintf("%d/%d MB free", *snap.Memory.AvailableMB, *snap.Memory.TotalMB)
	}
	cpuText := "unknown"
	if snap.CPU.Status == sessionhost.MetricStatusOK && snap.CPU.Percent != nil {
		cpuText = fmt.Sprintf("%.1f%%", *snap.CPU.Percent)
	}
	slotText := "unknown"
	if snap.SlotsStatus == sessionhost.MetricStatusOK {
		slotText = fmt.Sprintf("%d/%d used", slotsUsed, len(snap.Slots))
	}
	devText := "unknown"
	if snap.DevicesStatus == sessionhost.MetricStatusOK {
		devText = fmt.Sprintf("%d (%d connected, %d in-use)", len(snap.Devices), connected, inUse)
	}
	return fmt.Sprintf("Host %s | Memory: %s | CPU: %s | Slots: %s | Devices: %s", snap.HostStatus, memText, cpuText, slotText, devText)
}

func formatSessionResourcesText(snap sessionResourcesSnapshot, connected, inUse int) string {
	var b strings.Builder
	switch snap.HostStatus {
	case sessionHostStatusRunning:
		if snap.HostPID > 0 {
			fmt.Fprintf(&b, "Host: running (pid=%d)\n", snap.HostPID)
		} else {
			b.WriteString("Host: running\n")
		}
	case sessionHostStatusStopped:
		b.WriteString("Host: stopped\n")
	default:
		if snap.HostError != "" {
			fmt.Fprintf(&b, "Host: unknown (%s)\n", snap.HostError)
		} else {
			b.WriteString("Host: unknown\n")
		}
	}

	if snap.Memory.Status == sessionhost.MetricStatusOK && snap.Memory.AvailableMB != nil && snap.Memory.TotalMB != nil {
		fmt.Fprintf(&b, "Memory: %d MB / %d MB free (floor %d MB)\n", *snap.Memory.AvailableMB, *snap.Memory.TotalMB, snap.Memory.MinFreeMemoryMB)
	} else {
		reason := snap.Memory.Error
		if reason == "" {
			reason = "unreadable"
		}
		fmt.Fprintf(&b, "Memory: unknown (floor %d MB; %s)\n", snap.Memory.MinFreeMemoryMB, reason)
	}

	if snap.CPU.Status == sessionhost.MetricStatusOK && snap.CPU.Percent != nil {
		if snap.CPU.SampleMs != nil {
			fmt.Fprintf(&b, "CPU: %.1f%% (sample %dms)\n", *snap.CPU.Percent, *snap.CPU.SampleMs)
		} else {
			fmt.Fprintf(&b, "CPU: %.1f%%\n", *snap.CPU.Percent)
		}
	} else {
		reason := snap.CPU.Error
		if reason == "" {
			reason = "unreadable"
		}
		fmt.Fprintf(&b, "CPU: unknown (%s)\n", reason)
	}

	if snap.SlotsStatus != sessionhost.MetricStatusOK {
		reason := snap.SlotsError
		if reason == "" {
			reason = "unreadable"
		}
		fmt.Fprintf(&b, "Slots: unknown (%s)\n", reason)
	} else if len(snap.Slots) == 0 {
		b.WriteString("Slots: none configured\n")
	} else {
		b.WriteString("Slots:\n")
		for _, s := range snap.Slots {
			fmt.Fprintf(&b, "  %s: %d/%d used, %d free", s.Name, s.Used, s.Limit, s.Free)
			if len(s.Holders) > 0 {
				holders := make([]string, 0, len(s.Holders))
				for _, h := range s.Holders {
					label := h.SessionID
					var meta []string
					if h.Profile != "" {
						meta = append(meta, h.Profile)
					}
					if h.Title != "" {
						meta = append(meta, h.Title)
					}
					if len(meta) > 0 {
						label += " [" + strings.Join(meta, ": ") + "]"
					}
					holders = append(holders, label)
				}
				fmt.Fprintf(&b, " held by %s", strings.Join(holders, ", "))
			}
			b.WriteByte('\n')
		}
	}

	if snap.DevicesStatus != sessionhost.MetricStatusOK {
		reason := snap.DevicesError
		if reason == "" {
			reason = "unreadable"
		}
		fmt.Fprintf(&b, "Devices: unknown (%s) | leases: %s | adb: %s\n", reason, snap.LeasesStatus, snap.ADBStatus)
		return b.String()
	}

	probeLabel := "fresh"
	if snap.ProbeCached {
		probeLabel = fmt.Sprintf("cached (%dms)", snap.ProbeAgeMs)
	}
	fmt.Fprintf(&b, "Devices: %d (%d connected, %d in-use) | leases: %s | adb: %s | probe: %s\n",
		len(snap.Devices), connected, inUse, snap.LeasesStatus, snap.ADBStatus, probeLabel)
	for _, d := range snap.Devices {
		conn := d.ConnectionState
		if conn == "" {
			conn = devicesConnUnknown
		}
		use := d.Use
		if use == "" {
			use = devicesUseUnknown
		}
		fmt.Fprintf(&b, "  %s [%s] conn=%s use=%s", sanitizeDevicesTableCell(d.Name, 0), d.Kind, conn, use)
		if holder := formatDeviceHolderCell(d.Lease); holder != "-" {
			fmt.Fprintf(&b, " holder=%s", holder)
		}
		if reason := formatDeviceReasonCell(d.Lease); reason != "-" {
			fmt.Fprintf(&b, " reason=%s", reason)
		}
		b.WriteByte('\n')
	}
	return b.String()
}
