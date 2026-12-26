package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"golang.org/x/sys/windows"
)

type queryDevice struct {
	Name        string   `json:"name"`
	Class       string   `json:"class"`
	InstanceID  string   `json:"instanceId,omitempty"` // tells two devices of one name apart
	HardwareIDs []string `json:"hardwareIds,omitempty"`
	Location    string   `json:"location,omitempty"`
	Status      string   `json:"status"` // ok, problem, unknown
	ProblemCode uint32   `json:"problemCode,omitempty"`
	Problem     string   `json:"problem,omitempty"`
}

func (d queryDevice) matches(text string) bool {
	return queryContains(text, append([]string{d.Name, d.InstanceID}, d.HardwareIDs...)...)
}

// The problem codes Device Manager shows most; any other keeps its number.
var queryDeviceProblems = map[uint32]string{
	1: "not configured", 3: "driver damaged or not enough memory", 9: "invalid hardware identifiers",
	10: "cannot start", 12: "not enough free resources", 14: "restart needed", 18: "reinstall the driver",
	19: "damaged registry entry", 21: "being removed", 22: "disabled", 24: "not present or not working",
	28: "no driver installed", 29: "disabled by firmware", 31: "not working properly", 32: "driver service disabled",
	37: "driver failed to initialize", 38: "old driver still loaded", 39: "driver missing or damaged",
	40: "driver registry entry damaged", 41: "device not found by its driver", 43: "stopped after reporting problems",
	44: "stopped by a program", 45: "not connected", 47: "prepared for safe removal", 48: "driver blocked",
	52: "driver signature not verified",
}

func queryDevices(ctx context.Context, args []string) (map[string]any, []string, error) {
	set, err := parseQueryArgs("devices", args, []string{"--class", "--match"}, nil, 0)
	if err != nil {
		return nil, nil, err
	}
	all, incomplete := readQueryDevices(ctx)
	if ctx.Err() != nil {
		return nil, nil, ctx.Err()
	}
	if all == nil {
		return nil, nil, incomplete
	}
	items := make([]queryDevice, 0)
	problems := 0
	for _, d := range all {
		if class := set.values["--class"]; class != "" && !strings.EqualFold(d.Class, class) {
			continue
		}
		if text := set.values["--match"]; text != "" && !d.matches(text) {
			continue
		}
		if d.Status == "problem" {
			problems++
		}
		items = append(items, d)
	}
	runNumber("total", len(all))
	runNumber("matched", len(items))
	runNumber("problems", problems)
	lines := []string{fmt.Sprintf("%d present devices, %d with a problem", len(items), problems)}
	for _, item := range items {
		line := fmt.Sprintf("%s  %s  %s", item.Class, item.Name, item.InstanceID)
		if item.Status == "problem" {
			line += fmt.Sprintf("  [problem %d: %s]", item.ProblemCode, item.Problem)
		}
		lines = append(lines, line)
	}
	return map[string]any{"devices": items, "incomplete": incomplete != nil}, lines, incomplete
}

// readQueryDevices lists the devices present now. A list that broke off comes
// back together with its error; nil means there is no list at all.
func readQueryDevices(ctx context.Context) ([]queryDevice, error) {
	deviceSet, err := windows.SetupDiGetClassDevsEx(nil, "", 0, windows.DIGCF_PRESENT|windows.DIGCF_ALLCLASSES, 0, "")
	if err != nil {
		return nil, fmt.Errorf("list present Windows devices: %w", err)
	}
	defer deviceSet.Close()

	items := make([]queryDevice, 0)
	var incomplete error
	for i := 0; ctx.Err() == nil; i++ {
		entry, err := deviceSet.EnumDeviceInfo(i)
		if errors.Is(err, windows.ERROR_NO_MORE_ITEMS) {
			break
		}
		if err != nil {
			incomplete = fmt.Errorf("read all present Windows devices: %w", err)
			break
		}
		d := queryDevice{
			Name:     queryDeviceLabel(deviceSet, entry, windows.SPDRP_FRIENDLYNAME),
			Class:    queryDeviceLabel(deviceSet, entry, windows.SPDRP_CLASS),
			Location: queryDeviceLabel(deviceSet, entry, windows.SPDRP_LOCATION_INFORMATION),
			Status:   "unknown",
		}
		if d.Name == "" {
			d.Name = queryDeviceLabel(deviceSet, entry, windows.SPDRP_DEVICEDESC)
		}
		if d.Name == "" {
			d.Name = "Unnamed device"
		}
		if d.Class == "" {
			d.Class = "Unknown"
		}
		d.InstanceID, _ = deviceSet.DeviceInstanceID(entry)
		if ids, err := deviceSet.DeviceRegistryProperty(entry, windows.SPDRP_HARDWAREID); err == nil {
			d.HardwareIDs, _ = ids.([]string)
		}
		var status, problem uint32
		if windows.CM_Get_DevNode_Status(&status, &problem, entry.DevInst, 0) == nil {
			d.Status = "ok"
			if status&windows.DN_HAS_PROBLEM != 0 {
				d.Status, d.ProblemCode, d.Problem = "problem", problem, queryDeviceProblems[problem]
				if d.Problem == "" {
					d.Problem = "see Device Manager"
				}
			}
		}
		items = append(items, d)
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].Class == items[j].Class {
			return items[i].Name < items[j].Name
		}
		return items[i].Class < items[j].Class
	})
	return items, incomplete
}

func queryDeviceLabel(deviceSet windows.DevInfo, entry *windows.DevInfoData, property windows.SPDRP) string {
	value, _ := deviceSet.DeviceRegistryProperty(entry, property)
	text, _ := value.(string)
	return text
}

const defaultWaitDevicePoll = 500 * time.Millisecond

// waitReadDevicesFn is the seam of the wait tests.
var waitReadDevicesFn = readQueryDevices

// waitForDevice is `wait --device <text>` (FILEDO-0959): until a matching device
// is present, or with --absent until none is. A device list that could not be
// read in full never proves an absence.
func waitForDevice(ctx context.Context, opts *waitOpts) error {
	poll := defaultWaitDevicePoll
	if opts.hasPoll {
		poll = opts.poll
	}
	ce := newWaitCancelEvent(ctx)
	if ce != nil {
		defer ce.Close()
	}
	start := waitNowFn()
	for checks := 1; ; checks++ {
		devices, err := waitReadDevicesFn(ctx)
		if inspectStopped() || ctx.Err() != nil {
			return context.Canceled
		}
		found := make([]queryDevice, 0)
		for _, d := range devices {
			if d.matches(opts.device) {
				found = append(found, d)
			}
		}
		present := len(found) > 0
		if err != nil && !present {
			return err
		}
		satisfied := present == (opts.fileCond != waitCondAbsent)
		elapsed := waitNowFn().Sub(start)
		summary := "no matching device is present"
		if present {
			summary = fmt.Sprintf("%d matching present: %s", len(found), found[0].Name)
		}
		if satisfied || elapsed >= opts.timeout {
			runNumber("elapsedMs", elapsed.Milliseconds())
			runNumber("timeoutMs", opts.timeout.Milliseconds())
			runNumber("checks", checks)
			runSetData(map[string]any{
				"condition": opts.conditionLabel(), "device": opts.device, "devices": found,
				"elapsedMs": elapsed.Milliseconds(), "timeoutMs": opts.timeout.Milliseconds(),
				"satisfied": satisfied, "watchMode": "poll", "lastState": waitLastState{Exists: present, Summary: summary},
			})
		}
		if satisfied {
			if !jsonOutputMode {
				fmt.Printf("Ready: %s (elapsed %s)\n", summary, formatWaitDuration(elapsed))
			}
			return nil
		}
		if elapsed >= opts.timeout {
			runNext(outcomeNext{Retryable: true, AllowOption: "--timeout", Hint: "Increase --timeout or retry once the device is connected or removed."})
			msg := fmt.Sprintf("timed out after %s waiting for %s: %s", formatWaitDuration(elapsed), opts.conditionLabel(), summary)
			if !jsonOutputMode {
				fmt.Fprintln(os.Stderr, strings.ToUpper(msg[:1])+msg[1:])
			}
			return &jsonRefusalError{code: 2, reason: reasonTimeout, err: errors.New(msg)}
		}
		if _, canceled := waitSleepOrSignal(ctx, ce, nil, min(poll, opts.timeout-elapsed)); canceled || inspectStopped() {
			return context.Canceled
		}
	}
}
