package main

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

type queryProcess struct {
	PID             uint32  `json:"pid"`
	ParentPID       uint32  `json:"parentPid"`
	Name            string  `json:"name"`
	Path            string  `json:"path,omitempty"`
	WorkingSetBytes *uint64 `json:"workingSetBytes,omitempty"`
	StartedAt       string  `json:"startedAt,omitempty"`
	SessionID       *uint32 `json:"sessionId,omitempty"`
	CommandLine     string  `json:"commandLine,omitempty"`
}

type queryProcessMemoryCounters struct {
	CB                         uint32
	PageFaultCount             uint32
	PeakWorkingSetSize         uintptr
	WorkingSetSize             uintptr
	QuotaPeakPagedPoolUsage    uintptr
	QuotaPagedPoolUsage        uintptr
	QuotaPeakNonPagedPoolUsage uintptr
	QuotaNonPagedPoolUsage     uintptr
	PagefileUsage              uintptr
	PeakPagefileUsage          uintptr
}

var queryK32GetProcessMemoryInfo = queryKernel32.NewProc("K32GetProcessMemoryInfo")

func populateQueryProcessDetails(proc *queryProcess) {
	if proc.PID == 0 {
		return
	}
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, proc.PID)
	if err != nil {
		return
	}
	defer windows.CloseHandle(handle)

	var pathBuf [windows.MAX_PATH]uint16
	size := uint32(len(pathBuf))
	if err := windows.QueryFullProcessImageName(handle, 0, &pathBuf[0], &size); err == nil && size > 0 {
		proc.Path = windows.UTF16ToString(pathBuf[:size])
	} else if errors.Is(err, windows.ERROR_INSUFFICIENT_BUFFER) {
		longBuf := make([]uint16, 32768)
		size = uint32(len(longBuf))
		if err := windows.QueryFullProcessImageName(handle, 0, &longBuf[0], &size); err == nil && size > 0 {
			proc.Path = windows.UTF16ToString(longBuf[:size])
		}
	}

	if queryK32GetProcessMemoryInfo.Find() == nil {
		var pmc queryProcessMemoryCounters
		pmc.CB = uint32(unsafe.Sizeof(pmc))
		if ok, _, _ := queryK32GetProcessMemoryInfo.Call(uintptr(handle), uintptr(unsafe.Pointer(&pmc)), uintptr(pmc.CB)); ok != 0 {
			ws := uint64(pmc.WorkingSetSize)
			proc.WorkingSetBytes = &ws
		}
	}

	var creation, exitTime, kernelTime, userTime windows.Filetime
	if err := windows.GetProcessTimes(handle, &creation, &exitTime, &kernelTime, &userTime); err == nil &&
		(creation.LowDateTime != 0 || creation.HighDateTime != 0) {
		proc.StartedAt = time.Unix(0, creation.Nanoseconds()).UTC().Format(time.RFC3339)
	}
}

var queryNtQueryInformationProcess = windows.NewLazySystemDLL("ntdll.dll").NewProc("NtQueryInformationProcess")

// queryProcessCommandLine reads the command line through ProcessCommandLineInformation (class 60, Windows 8.1+).
func queryProcessCommandLine(pid uint32) string {
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(handle)
	if queryNtQueryInformationProcess.Find() != nil {
		return ""
	}
	buf := make([]byte, 8192)
	for attempt := 0; attempt < 3; attempt++ {
		var need uint32
		status, _, _ := queryNtQueryInformationProcess.Call(uintptr(handle), 60,
			uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), uintptr(unsafe.Pointer(&need)))
		switch uint32(status) {
		case 0:
			us := (*windows.NTUnicodeString)(unsafe.Pointer(&buf[0]))
			if us.Buffer == nil || us.Length == 0 {
				return ""
			}
			return windows.UTF16ToString(unsafe.Slice(us.Buffer, int(us.Length)/2))
		case 0xC0000004, 0xC0000023, 0x80000005: // length mismatch / buffer too small / overflow
			if int(need) <= len(buf) {
				return ""
			}
			buf = make([]byte, need)
		default:
			return ""
		}
	}
	return ""
}

// parseQueryProcessArgs accepts --name <exe>, --pid <N> and --details in any order, each at most once.
func parseQueryProcessArgs(args []string) (name string, pid uint32, hasPID, details bool, err error) {
	bad := func() error {
		return exitClassf(10, "Expected [--name <exe>] [--pid <N>] [--details]. Run filedo query help")
	}
	seen := map[string]bool{}
	for i := 0; i < len(args); i++ {
		opt := strings.ToLower(args[i])
		if seen[opt] {
			return "", 0, false, false, bad()
		}
		seen[opt] = true
		switch opt {
		case "--details":
			details = true
		case "--name":
			if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" {
				return "", 0, false, false, bad()
			}
			i++
			name = args[i]
		case "--pid":
			if i+1 >= len(args) {
				return "", 0, false, false, bad()
			}
			i++
			n, perr := strconv.ParseUint(strings.TrimSpace(args[i]), 10, 32)
			if perr != nil || n == 0 {
				return "", 0, false, false, bad()
			}
			pid, hasPID = uint32(n), true
		default:
			return "", 0, false, false, bad()
		}
	}
	return name, pid, hasPID, details, nil
}

func queryProcesses(ctx context.Context, args []string) (map[string]any, []string, error) {
	filter, wantPID, hasPID, details, err := parseQueryProcessArgs(args)
	if err != nil {
		return nil, nil, err
	}
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, nil, fmt.Errorf("read the process list: %w", err)
	}
	defer windows.CloseHandle(snapshot)

	total := 0
	items := make([]queryProcess, 0)
	entry := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err = windows.Process32First(snapshot, &entry); err == nil; err = windows.Process32Next(snapshot, &entry) {
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		total++
		name := windows.UTF16ToString(entry.ExeFile[:])
		if (filter == "" || strings.EqualFold(name, filter)) && (!hasPID || entry.ProcessID == wantPID) {
			proc := queryProcess{
				PID:       entry.ProcessID,
				ParentPID: entry.ParentProcessID,
				Name:      name,
			}
			populateQueryProcessDetails(&proc)
			if details {
				var sid uint32
				if windows.ProcessIdToSessionId(proc.PID, &sid) == nil {
					proc.SessionID = &sid
				}
				proc.CommandLine = queryProcessCommandLine(proc.PID)
			}
			items = append(items, proc)
		}
	}
	if !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return nil, nil, fmt.Errorf("read the process list: %w", err)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].PID < items[j].PID })
	runNumber("total", total)
	runNumber("matched", len(items))
	lines := []string{fmt.Sprintf("%d processes", len(items))}
	for _, item := range items {
		lines = append(lines, fmt.Sprintf("%6d  %s", item.PID, item.Name))
	}
	return map[string]any{"processes": items}, lines, nil
}

type queryDrive struct {
	Root           string   `json:"root"`
	Type           string   `json:"type"`
	Status         string   `json:"status"`
	VolumeName     string   `json:"volumeName,omitempty"`
	FileSystem     string   `json:"fileSystem,omitempty"`
	TotalBytes     *uint64  `json:"totalBytes,omitempty"`
	FreeBytes      *uint64  `json:"freeBytes,omitempty"`
	AvailableBytes *uint64  `json:"availableBytes,omitempty"`
	UsagePercent   *float64 `json:"usagePercent,omitempty"`
	Message        string   `json:"message,omitempty"`
}

var querySetThreadErrorMode = queryKernel32.NewProc("SetThreadErrorMode")

func queryDrives(ctx context.Context, _ []string) (map[string]any, []string, error) {
	if err := querySetThreadErrorMode.Find(); err != nil {
		return nil, nil, fmt.Errorf("disable system media prompts: %w", err)
	}
	// Windows can otherwise show a system modal for an empty removable drive.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	var previousMode uint32
	ok, _, err := querySetThreadErrorMode.Call(windows.SEM_FAILCRITICALERRORS, uintptr(unsafe.Pointer(&previousMode)))
	if ok == 0 {
		return nil, nil, fmt.Errorf("disable system media prompts: %w", err)
	}
	defer querySetThreadErrorMode.Call(uintptr(previousMode), 0)

	mask, err := windows.GetLogicalDrives()
	if err != nil {
		return nil, nil, fmt.Errorf("list local drive letters: %w", err)
	}
	items := make([]queryDrive, 0)
	lines := []string{"Local drives"}
	readyCount := 0
	var causes causeKeeper
	for i := uint(0); i < 26; i++ {
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		if mask&(1<<i) == 0 {
			continue
		}
		root := []uint16{uint16('A' + i), ':', '\\', 0}
		kind := windows.GetDriveType(&root[0])
		if kind == windows.DRIVE_REMOTE {
			continue
		}
		typeName := "unknown"
		switch kind {
		case windows.DRIVE_FIXED:
			typeName = "fixed"
		case windows.DRIVE_REMOVABLE:
			typeName = "removable"
		case windows.DRIVE_CDROM:
			typeName = "optical"
		case windows.DRIVE_RAMDISK:
			typeName = "ramdisk"
		}
		drive := queryDrive{Root: windows.UTF16ToString(root), Type: typeName, Status: "ready"}
		var available, total, totalFree uint64
		err := windows.GetDiskFreeSpaceEx(&root[0], &available, &total, &totalFree)
		if err == nil {
			readyCount++
			drive.AvailableBytes = &available
			drive.TotalBytes = &total
			drive.FreeBytes = &totalFree
			freeForUsage := totalFree
			if freeForUsage > total && available <= total {
				freeForUsage = available
			}
			usage := usagePercent(total, freeForUsage)
			drive.UsagePercent = &usage

			var volName, fsName [windows.MAX_PATH]uint16
			var serialNumber, maxComponentLen, fsFlags uint32
			if volErr := windows.GetVolumeInformation(&root[0], &volName[0], uint32(len(volName)),
				&serialNumber, &maxComponentLen, &fsFlags, &fsName[0], uint32(len(fsName))); volErr == nil {
				drive.VolumeName = windows.UTF16ToString(volName[:])
				drive.FileSystem = windows.UTF16ToString(fsName[:])
			}

			meta := make([]string, 0, 2)
			if drive.VolumeName != "" {
				meta = append(meta, drive.VolumeName)
			}
			if drive.FileSystem != "" {
				meta = append(meta, drive.FileSystem)
			}
			metaPart := ""
			if len(meta) > 0 {
				metaPart = " (" + strings.Join(meta, ", ") + ")"
			}
			lines = append(lines, fmt.Sprintf("%s %s%s: %d bytes available of %d (%.1f%% used)",
				drive.Root, drive.Type, metaPart, available, total, usage))
		} else {
			drive.Status, drive.Message = "unavailable", err.Error()
			if (kind == windows.DRIVE_REMOVABLE || kind == windows.DRIVE_CDROM) &&
				(errors.Is(err, windows.ERROR_NOT_READY) || errors.Is(err, windows.ERROR_NO_MEDIA_IN_DRIVE)) {
				drive.Status = "no-media"
			} else {
				causes.keep(err)
			}
			lines = append(lines, fmt.Sprintf("%s %s: %s", drive.Root, drive.Type, drive.Message))
		}
		items = append(items, drive)
	}
	runNumber("total", len(items))
	runNumber("matched", len(items))
	runNumber("ready", readyCount)
	data := map[string]any{"drives": items, "incomplete": causes.get() != nil}
	if causes.get() != nil {
		return data, lines, causes.classify(errors.New("one or more local drives could not be queried"))
	}
	return data, lines, nil
}

type queryDevice struct {
	Name  string `json:"name"`
	Class string `json:"class"`
}

func queryDevices(ctx context.Context, args []string) (map[string]any, []string, error) {
	filter, err := queryFilter(args, "--class")
	if err != nil {
		return nil, nil, err
	}
	deviceSet, err := windows.SetupDiGetClassDevsEx(nil, "", 0, windows.DIGCF_PRESENT|windows.DIGCF_ALLCLASSES, 0, "")
	if err != nil {
		return nil, nil, fmt.Errorf("list present Windows devices: %w", err)
	}
	defer deviceSet.Close()

	total := 0
	items := make([]queryDevice, 0)
	var incomplete error
	for i := 0; ; i++ {
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		entry, err := deviceSet.EnumDeviceInfo(i)
		if errors.Is(err, windows.ERROR_NO_MORE_ITEMS) {
			break
		}
		if err != nil {
			incomplete = fmt.Errorf("read all present Windows devices: %w", err)
			break
		}
		total++
		class := queryDeviceLabel(deviceSet, entry, windows.SPDRP_CLASS)
		if class == "" {
			class = "Unknown"
		}
		if filter != "" && !strings.EqualFold(class, filter) {
			continue
		}
		name := queryDeviceLabel(deviceSet, entry, windows.SPDRP_FRIENDLYNAME)
		if name == "" {
			name = queryDeviceLabel(deviceSet, entry, windows.SPDRP_DEVICEDESC)
		}
		if name == "" {
			name = "Unnamed device"
		}
		items = append(items, queryDevice{Name: name, Class: class})
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].Class == items[j].Class {
			return items[i].Name < items[j].Name
		}
		return items[i].Class < items[j].Class
	})
	runNumber("total", total)
	runNumber("matched", len(items))
	lines := []string{fmt.Sprintf("%d present devices", len(items))}
	for _, item := range items {
		lines = append(lines, fmt.Sprintf("%s  %s", item.Class, item.Name))
	}
	return map[string]any{"devices": items, "incomplete": incomplete != nil}, lines, incomplete
}

func queryDeviceLabel(deviceSet windows.DevInfo, entry *windows.DevInfoData, property windows.SPDRP) string {
	value, _ := deviceSet.DeviceRegistryProperty(entry, property)
	text, _ := value.(string)
	return text
}
