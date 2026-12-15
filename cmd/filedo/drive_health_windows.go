//go:build windows

package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/go-ole/go-ole"
	"github.com/go-ole/go-ole/oleutil"
	"golang.org/x/sys/windows"
)

// DriveInfo JSON wire schema (FILEDO-0295, in-repo between filedo.exe and filedo_win.exe).
const (
	driveInfoSchema  = "filedo.drive-info"
	driveInfoVersion = 1
)

// DriveHealthStatus classifies the outcome of reading Windows physical drive
// health telemetry. Health telemetry is strictly informational and never alters
// a speed, read-sweep, or fake-capacity verdict.
type DriveHealthStatus string

const (
	HealthStatusOK            DriveHealthStatus = "ok"
	HealthStatusNotReported   DriveHealthStatus = "not_reported"
	HealthStatusRequiresAdmin DriveHealthStatus = "requires_admin"
	HealthStatusUnavailable   DriveHealthStatus = "unavailable"
	HealthStatusTimeout       DriveHealthStatus = "timeout"
)

const (
	healthMsgNotReported   = "Not reported by this drive or adapter"
	healthMsgRequiresAdmin = "Unavailable without administrator rights"
	healthMsgUnavailable   = "Unavailable (requires administrator rights or drive not accessible)"
	driveHealthNote        = "Hardware telemetry reported by Windows; separate from FileDO read and capacity test verdicts."
)

// Windows storage IOCTL / property constants for read-only physical drive telemetry.
const (
	storagePropertyDeviceProperty         = 0
	storagePropertyDeviceProtocolSpecific = 49
	storagePropertyDeviceTemperature      = 52
	storageProtocolTypeNvme               = 3
	nvmeDataTypeLogPage                   = 2
	nvmeLogPageHealthInfo                 = 2
	fileDeviceDisk                        = 7
	storageTempNotReported                = -32768

	// Bus types from STORAGE_BUS_TYPE (winioctl.h).
	busTypeUSB               = 7
	busTypeISCSI             = 9
	busTypeSD                = 12
	busTypeMMC               = 13
	busTypeVirtual           = 14
	busTypeFileBackedVirtual = 15

	wbemEAccessDenied = 0x80041003
	eAccessDenied     = 0x80070005
)

// DriveHealthCounters holds read-only physical drive reliability counters as
// reported by Windows. Every numeric counter is a pointer so an unreported
// field stays nil and is never rendered as a misleading zero.
type DriveHealthCounters struct {
	Status                 DriveHealthStatus `json:"status"`
	Source                 string            `json:"source,omitempty"`
	PhysicalDriveNumber    *int              `json:"physicalDriveNumber,omitempty"`
	TemperatureC           *int              `json:"temperatureC,omitempty"`
	WearPercent            *int              `json:"wearPercent,omitempty"`
	ReadErrorsTotal        *uint64           `json:"readErrorsTotal,omitempty"`
	ReadErrorsUncorrected  *uint64           `json:"readErrorsUncorrected,omitempty"`
	WriteErrorsTotal       *uint64           `json:"writeErrorsTotal,omitempty"`
	WriteErrorsUncorrected *uint64           `json:"writeErrorsUncorrected,omitempty"`
	MediaErrors            *uint64           `json:"mediaErrors,omitempty"`
	PowerOnHours           *uint64           `json:"powerOnHours,omitempty"`
	Message                string            `json:"message,omitempty"`
	Note                   string            `json:"note"`
}

// HasAnyCounter reports whether at least one hardware counter was returned.
func (h *DriveHealthCounters) HasAnyCounter() bool {
	if h == nil {
		return false
	}
	return h.TemperatureC != nil ||
		h.WearPercent != nil ||
		h.ReadErrorsTotal != nil ||
		h.WriteErrorsTotal != nil ||
		h.MediaErrors != nil ||
		h.PowerOnHours != nil
}

// DisplayMessage returns the plain-language status text for non-ok outcomes.
func (h *DriveHealthCounters) DisplayMessage() string {
	if h == nil {
		return healthMsgUnavailable
	}
	if h.Message != "" {
		return h.Message
	}
	switch h.Status {
	case HealthStatusNotReported:
		return healthMsgNotReported
	case HealthStatusRequiresAdmin:
		return healthMsgRequiresAdmin
	case HealthStatusUnavailable, HealthStatusTimeout:
		return healthMsgUnavailable
	default:
		return ""
	}
}

// FormatHealthBlock formats the compact "Health Counters (as reported by Windows)"
// section for CLI text Drive Info output.
func (h *DriveHealthCounters) FormatHealthBlock() string {
	if h == nil {
		return ""
	}
	var b strings.Builder
	b.WriteString("  --- Health Counters (as reported by Windows) ---\n")
	if h.Status == HealthStatusOK && h.HasAnyCounter() {
		if h.TemperatureC != nil {
			b.WriteString(fmt.Sprintf("  Temperature:   %d C\n", *h.TemperatureC))
		} else {
			b.WriteString("  Temperature:   Unavailable\n")
		}
		if h.WearPercent != nil {
			b.WriteString(fmt.Sprintf("  Wear:          %d%%\n", *h.WearPercent))
		} else {
			b.WriteString("  Wear:          Unavailable\n")
		}
		b.WriteString(fmt.Sprintf("  Read Errors:   %s\n", formatErrorCounter(h.ReadErrorsTotal, h.ReadErrorsUncorrected)))
		b.WriteString(fmt.Sprintf("  Write Errors:  %s\n", formatErrorCounter(h.WriteErrorsTotal, h.WriteErrorsUncorrected)))
		if h.MediaErrors != nil {
			b.WriteString(fmt.Sprintf("  Media Errors:  %s\n", formatUint64Count(*h.MediaErrors)))
		}
		if h.PowerOnHours != nil {
			b.WriteString(fmt.Sprintf("  Power-On:      %s hours\n", formatUint64Count(*h.PowerOnHours)))
		} else {
			b.WriteString("  Power-On:      Unavailable\n")
		}
	} else {
		b.WriteString(fmt.Sprintf("  Status:        %s\n", h.DisplayMessage()))
	}
	note := h.Note
	if note == "" {
		note = driveHealthNote
	}
	b.WriteString(fmt.Sprintf("  Note:          %s\n", note))
	b.WriteString("  ------------------------------------------------\n")
	return b.String()
}

func formatErrorCounter(total, uncorrected *uint64) string {
	if total == nil {
		return "Unavailable"
	}
	if uncorrected != nil && *uncorrected > 0 {
		return fmt.Sprintf("%s (%s uncorrected)", formatUint64Count(*total), formatUint64Count(*uncorrected))
	}
	return formatUint64Count(*total)
}

func formatUint64Count(n uint64) string {
	s := strconv.FormatUint(n, 10)
	if len(s) <= 3 {
		return s
	}
	var b strings.Builder
	lead := len(s) % 3
	if lead > 0 {
		b.WriteString(s[:lead])
	}
	for i := lead; i < len(s); i += 3 {
		if b.Len() > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(s[i : i+3])
	}
	return b.String()
}

// DeviceInfoJSON is the machine-readable document for `filedo <drive> info json`.
type DeviceInfoJSON struct {
	Schema           string               `json:"schema"`
	Version          int                  `json:"version"`
	Path             string               `json:"path"`
	VolumeName       string               `json:"volumeName"`
	SerialNumber     uint32               `json:"serialNumber"`
	FileSystem       string               `json:"fileSystem"`
	TotalBytes       uint64               `json:"totalBytes"`
	FreeBytes        uint64               `json:"freeBytes"`
	AvailableBytes   uint64               `json:"availableBytes"`
	UsagePercent     float64              `json:"usagePercent"`
	CanRead          bool                 `json:"canRead"`
	CanWrite         bool                 `json:"canWrite"`
	ReadOnlyVolume   bool                 `json:"readOnlyVolume"`
	FileCount        int64                `json:"fileCount"`
	FolderCount      int64                `json:"folderCount"`
	DiskModel        string               `json:"diskModel,omitempty"`
	DiskSerialNumber string               `json:"diskSerialNumber,omitempty"`
	DiskInterface    string               `json:"diskInterface,omitempty"`
	Health           *DriveHealthCounters `json:"health"`
}

// ToJSONDoc builds the schema-versioned Drive Info JSON payload.
func (di DeviceInfo) ToJSONDoc() DeviceInfoJSON {
	h := di.Health
	if h == nil {
		h = &DriveHealthCounters{
			Status:  HealthStatusNotReported,
			Message: healthMsgNotReported,
			Note:    driveHealthNote,
		}
	}
	return DeviceInfoJSON{
		Schema:           driveInfoSchema,
		Version:          driveInfoVersion,
		Path:             di.Path,
		VolumeName:       di.VolumeName,
		SerialNumber:     di.SerialNumber,
		FileSystem:       di.FileSystem,
		TotalBytes:       di.TotalBytes,
		FreeBytes:        di.FreeBytes,
		AvailableBytes:   di.AvailableBytes,
		UsagePercent:     di.usage(),
		CanRead:          di.CanRead,
		CanWrite:         di.CanWrite,
		ReadOnlyVolume:   di.ReadOnlyVolume,
		FileCount:        di.FileCount,
		FolderCount:      di.FolderCount,
		DiskModel:        di.DiskModel,
		DiskSerialNumber: di.DiskSerialNumber,
		DiskInterface:    di.DiskInterface,
		Health:           h,
	}
}

func (di DeviceInfo) MarshalJSONLine() (string, error) {
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(di.ToJSONDoc()); err != nil {
		return "", err
	}
	return b.String(), nil
}

// Test seams for bounded timeout and backend injection.
var (
	driveHealthQueryTimeout = 3 * time.Second
	driveHealthBackend      = queryDriveHealthLive
	errHealthAccessDenied   = errors.New("drive health access denied")
)

type diskStorageDescriptor struct {
	Model     string
	Serial    string
	BusType   uint32
	BusName   string
	Removable bool
	DriveType uint32
}

// queryDriveHealth queries Windows reliability counters for the volume at
// rootPath within driveHealthQueryTimeout. It never triggers elevation and
// never returns a nil pointer.
func queryDriveHealth(ctx context.Context, rootPath string) *DriveHealthCounters {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return &DriveHealthCounters{
			Status:  HealthStatusUnavailable,
			Message: healthMsgUnavailable,
			Note:    driveHealthNote,
		}
	}

	ch := make(chan *DriveHealthCounters, 1)
	go func() {
		res := driveHealthBackend(ctx, rootPath)
		if res == nil {
			res = &DriveHealthCounters{
				Status:  HealthStatusUnavailable,
				Message: healthMsgUnavailable,
				Note:    driveHealthNote,
			}
		}
		if res.Note == "" {
			res.Note = driveHealthNote
		}
		ch <- res
	}()

	timer := time.NewTimer(driveHealthQueryTimeout)
	defer timer.Stop()

	select {
	case res := <-ch:
		return res
	case <-ctx.Done():
		return &DriveHealthCounters{
			Status:  HealthStatusUnavailable,
			Message: healthMsgUnavailable,
			Note:    driveHealthNote,
		}
	case <-timer.C:
		return &DriveHealthCounters{
			Status:  HealthStatusTimeout,
			Message: healthMsgUnavailable,
			Note:    driveHealthNote,
		}
	}
}

// queryDriveHealthLive performs read-only standard Windows storage queries:
//  1. Resolve logical volume -> PhysicalDriveN using desiredAccess = 0.
//  2. Query Windows Storage WMI (MSFT_StorageReliabilityCounter) with explicit VT_NULL checks.
//  3. Query standard IOCTL_STORAGE_QUERY_PROPERTY (NVMe Health Log + StorageDeviceTemperatureProperty)
//     with desiredAccess = 0 so internal NVMe and SATA drives work without administrator rights.
func queryDriveHealthLive(ctx context.Context, rootPath string) *DriveHealthCounters {
	driveLetter := healthDriveLetter(rootPath)
	if driveLetter == 0 {
		return &DriveHealthCounters{
			Status:  HealthStatusNotReported,
			Message: healthMsgNotReported,
			Note:    driveHealthNote,
		}
	}

	root := fmt.Sprintf(`%c:\`, driveLetter)
	driveType := windows.GetDriveType(windows.StringToUTF16Ptr(root))
	switch driveType {
	case windows.DRIVE_REMOTE, windows.DRIVE_CDROM, windows.DRIVE_RAMDISK:
		return &DriveHealthCounters{
			Status:  HealthStatusNotReported,
			Message: healthMsgNotReported,
			Note:    driveHealthNote,
		}
	case windows.DRIVE_NO_ROOT_DIR:
		return &DriveHealthCounters{
			Status:  HealthStatusUnavailable,
			Message: healthMsgUnavailable,
			Note:    driveHealthNote,
		}
	}

	diskNum, resolveErr := resolvePhysicalDriveNumber(driveLetter)
	if resolveErr != nil {
		if isDisconnectedWinErr(resolveErr) {
			return &DriveHealthCounters{
				Status:  HealthStatusUnavailable,
				Message: healthMsgUnavailable,
				Note:    driveHealthNote,
			}
		}
		if errors.Is(resolveErr, windows.ERROR_ACCESS_DENIED) {
			return &DriveHealthCounters{
				Status:  HealthStatusRequiresAdmin,
				Message: healthMsgRequiresAdmin,
				Note:    driveHealthNote,
			}
		}
		return &DriveHealthCounters{
			Status:  HealthStatusNotReported,
			Message: healthMsgNotReported,
			Note:    driveHealthNote,
		}
	}

	if ctx.Err() != nil {
		return &DriveHealthCounters{
			Status:  HealthStatusUnavailable,
			Message: healthMsgUnavailable,
			Note:    driveHealthNote,
		}
	}

	numCopy := diskNum
	out := &DriveHealthCounters{
		PhysicalDriveNumber: &numCopy,
		Note:                driveHealthNote,
	}

	desc, openErr := readStorageDeviceDescriptor(diskNum)
	desc.DriveType = driveType
	if openErr != nil && isDisconnectedWinErr(openErr) {
		out.Status = HealthStatusUnavailable
		out.Message = healthMsgUnavailable
		return out
	}

	// Step 1: Standard Windows Storage reliability counters (MSFT_StorageReliabilityCounter).
	// Works for SATA, NVMe, SAS, and supported USB-UASP bridges when the session has access.
	wmiAccessDenied := false
	if !isVirtualOrRemovableBus(desc) || desc.BusType == busTypeUSB {
		if wmiRes, wmiErr := queryWMIStorageReliability(diskNum); wmiErr == nil && wmiRes != nil {
			mergeHealthCounters(out, wmiRes)
			if out.HasAnyCounter() {
				out.Source = "windows-storage"
			}
		} else if errors.Is(wmiErr, errHealthAccessDenied) {
			wmiAccessDenied = true
		}
	}

	if ctx.Err() != nil {
		out.Status = HealthStatusUnavailable
		out.Message = healthMsgUnavailable
		return out
	}

	// Step 2: Zero-access standard Windows IOCTL_STORAGE_QUERY_PROPERTY (works without admin).
	var ioctlErr error
	if !out.HasAnyCounter() || out.TemperatureC == nil {
		h, err := vdOpen0(fmt.Sprintf(`\\.\PhysicalDrive%d`, diskNum))
		if err != nil {
			ioctlErr = err
		} else {
			defer windows.CloseHandle(h)

			if nvmeRes, err := queryNVMeHealthLog(h); err == nil && nvmeRes != nil {
				mergeHealthCounters(out, nvmeRes)
				if out.Source == "" && out.HasAnyCounter() {
					out.Source = "nvme-health-log"
				}
			} else if err != nil && isDisconnectedWinErr(err) {
				ioctlErr = err
			}

			if out.TemperatureC == nil && ioctlErr == nil {
				if tempC, err := queryStorageTemperature(h); err == nil && tempC != nil {
					out.TemperatureC = tempC
					if out.Source == "" {
						out.Source = "storage-temperature"
					}
				} else if err != nil && isDisconnectedWinErr(err) {
					ioctlErr = err
				}
			}
		}
	}

	if out.HasAnyCounter() {
		out.Status = HealthStatusOK
		return out
	}

	if ioctlErr == nil {
		ioctlErr = openErr
	}
	out.Status, out.Message = classifyNoCounters(desc, wmiAccessDenied, ioctlErr)
	return out
}

func mergeHealthCounters(dst, src *DriveHealthCounters) {
	if dst == nil || src == nil {
		return
	}
	if dst.TemperatureC == nil && src.TemperatureC != nil {
		v := *src.TemperatureC
		dst.TemperatureC = &v
	}
	if dst.WearPercent == nil && src.WearPercent != nil {
		v := *src.WearPercent
		dst.WearPercent = &v
	}
	if dst.ReadErrorsTotal == nil && src.ReadErrorsTotal != nil {
		v := *src.ReadErrorsTotal
		dst.ReadErrorsTotal = &v
	}
	if dst.ReadErrorsUncorrected == nil && src.ReadErrorsUncorrected != nil {
		v := *src.ReadErrorsUncorrected
		dst.ReadErrorsUncorrected = &v
	}
	if dst.WriteErrorsTotal == nil && src.WriteErrorsTotal != nil {
		v := *src.WriteErrorsTotal
		dst.WriteErrorsTotal = &v
	}
	if dst.WriteErrorsUncorrected == nil && src.WriteErrorsUncorrected != nil {
		v := *src.WriteErrorsUncorrected
		dst.WriteErrorsUncorrected = &v
	}
	if dst.MediaErrors == nil && src.MediaErrors != nil {
		v := *src.MediaErrors
		dst.MediaErrors = &v
	}
	if dst.PowerOnHours == nil && src.PowerOnHours != nil {
		v := *src.PowerOnHours
		dst.PowerOnHours = &v
	}
}

func healthDriveLetter(rootPath string) byte {
	s := strings.TrimSpace(rootPath)
	s = strings.TrimPrefix(s, `\\?\`)
	s = strings.TrimPrefix(s, `\\.\`)
	if len(s) >= 1 {
		c := s[0]
		if c >= 'a' && c <= 'z' {
			c = c - 'a' + 'A'
		}
		if c >= 'A' && c <= 'Z' && (len(s) == 1 || s[1] == ':') {
			return c
		}
	}
	return 0
}

// resolvePhysicalDriveNumber maps a logical drive letter (e.g. 'C') to its
// Windows physical drive index using zero-access volume IOCTLs (no elevation).
func resolvePhysicalDriveNumber(driveLetter byte) (int, error) {
	volPath := fmt.Sprintf(`\\.\`+"%c:", driveLetter)
	h, err := vdOpen0(volPath)
	if err != nil {
		return -1, err
	}
	defer windows.CloseHandle(h)

	// Fast path: IOCTL_STORAGE_GET_DEVICE_NUMBER.
	devNum := make([]byte, 12)
	if n, err := ioctl(h, ioctlStorageGetDeviceNumber, nil, devNum); err == nil && n >= 12 {
		if le32(devNum, 0) == fileDeviceDisk {
			return int(le32(devNum, 4)), nil
		}
	} else if err != nil && isDisconnectedWinErr(err) {
		return -1, err
	}

	// Fallback: IOCTL_VOLUME_GET_VOLUME_DISK_EXTENTS.
	ext := make([]byte, 512)
	if n, err := ioctl(h, ioctlVolumeGetDiskExtents, nil, ext); err == nil && n >= 32 {
		if le32(ext, 0) >= 1 {
			return int(le32(ext, 8)), nil
		}
	} else if err != nil {
		return -1, err
	}

	return -1, errors.New("no physical disk backing volume")
}

// readStorageDeviceDescriptor reads basic model/serial/bus properties via
// IOCTL_STORAGE_QUERY_PROPERTY (desiredAccess = 0, no elevation).
func readStorageDeviceDescriptor(diskNum int) (diskStorageDescriptor, error) {
	h, err := vdOpen0(fmt.Sprintf(`\\.\PhysicalDrive%d`, diskNum))
	if err != nil {
		return diskStorageDescriptor{}, err
	}
	defer windows.CloseHandle(h)

	b, err := vdStorageProperty(h, storagePropertyDeviceProperty, 4096)
	if err != nil || len(b) < 32 {
		return diskStorageDescriptor{}, err
	}
	vendor := cstrAt(b, le32(b, 12))
	product := cstrAt(b, le32(b, 16))
	serial := cstrAt(b, le32(b, 24))
	bus := le32(b, 28)
	model := strings.TrimSpace(strings.TrimSpace(vendor) + " " + strings.TrimSpace(product))
	return diskStorageDescriptor{
		Model:     model,
		Serial:    serial,
		BusType:   bus,
		BusName:   vdBusToken(bus),
		Removable: b[10] != 0,
	}, nil
}

// readPhysicalDiskFactsFast reads model/serial/interface for a drive root using
// zero-access IOCTLs (< 1 ms, no WMI required).
func readPhysicalDiskFactsFast(rootPath string) (model, serial, iface string) {
	letter := healthDriveLetter(rootPath)
	if letter == 0 {
		return "", "", ""
	}
	diskNum, err := resolvePhysicalDriveNumber(letter)
	if err != nil {
		return "", "", ""
	}
	desc, err := readStorageDeviceDescriptor(diskNum)
	if err != nil {
		return "", "", ""
	}
	return desc.Model, desc.Serial, desc.BusName
}

// queryNVMeHealthLog queries the standard Windows NVMe SMART / Health Info Log
// (Log Page 2) through IOCTL_STORAGE_QUERY_PROPERTY with desiredAccess = 0.
func queryNVMeHealthLog(h windows.Handle) (*DriveHealthCounters, error) {
	const headerSize = 48 // STORAGE_PROPERTY_QUERY (8) + STORAGE_PROTOCOL_SPECIFIC_DATA (40)
	const payloadSize = 512
	buf := make([]byte, headerSize+payloadSize)
	binary.LittleEndian.PutUint32(buf[0:4], storagePropertyDeviceProtocolSpecific)
	binary.LittleEndian.PutUint32(buf[4:8], 0) // PropertyStandardQuery
	binary.LittleEndian.PutUint32(buf[8:12], storageProtocolTypeNvme)
	binary.LittleEndian.PutUint32(buf[12:16], nvmeDataTypeLogPage)
	binary.LittleEndian.PutUint32(buf[16:20], nvmeLogPageHealthInfo)
	binary.LittleEndian.PutUint32(buf[20:24], 0)
	binary.LittleEndian.PutUint32(buf[24:28], 40) // ProtocolDataOffset = sizeof(STORAGE_PROTOCOL_SPECIFIC_DATA)
	binary.LittleEndian.PutUint32(buf[28:32], payloadSize)

	n, err := ioctl(h, ioctlStorageQueryProperty, buf, buf)
	if err != nil {
		return nil, err
	}
	if int(n) < headerSize+192 {
		return nil, nil
	}
	// STORAGE_PROTOCOL_DATA_DESCRIPTOR: Version(0,4), Size(4,4), ProtocolSpecificData(8..47).
	dataOffset := int(le32(buf, 24))
	dataLen := int(le32(buf, 28))
	start := 8 + dataOffset
	if dataOffset < 40 || start+192 > int(n) {
		start = headerSize
	}
	end := int(n)
	if dataLen >= 192 && start+dataLen <= int(n) {
		end = start + dataLen
	}
	if start >= end {
		return nil, nil
	}
	return parseNVMeHealthLog(buf[start:end]), nil
}

// parseNVMeHealthLog decodes the 512-byte NVMe SMART / Health Information Log.
func parseNVMeHealthLog(data []byte) *DriveHealthCounters {
	if len(data) < 192 {
		return nil
	}
	kelvin := binary.LittleEndian.Uint16(data[1:3])
	availSpare := data[3]
	pctUsed := int(data[5])
	poh := binary.LittleEndian.Uint64(data[128:136])
	mediaErr := binary.LittleEndian.Uint64(data[160:168])

	// Guard against all-zero dummy payloads returned by non-supporting bridges.
	if kelvin == 0 && availSpare == 0 && pctUsed == 0 && poh == 0 && mediaErr == 0 {
		return nil
	}

	res := &DriveHealthCounters{
		Status: HealthStatusOK,
		Source: "nvme-health-log",
		Note:   driveHealthNote,
	}
	if kelvin >= 200 && kelvin <= 473 {
		tc := int(kelvin) - 273
		res.TemperatureC = &tc
	}
	res.WearPercent = &pctUsed
	res.PowerOnHours = &poh
	res.MediaErrors = &mediaErr
	return res
}

// queryStorageTemperature queries StorageDeviceTemperatureProperty (52) via
// IOCTL_STORAGE_QUERY_PROPERTY with desiredAccess = 0.
func queryStorageTemperature(h windows.Handle) (*int, error) {
	b, err := vdStorageProperty(h, storagePropertyDeviceTemperature, 512)
	if err != nil {
		return nil, err
	}
	return parseStorageTemperatureProperty(b), nil
}

// parseStorageTemperatureProperty decodes STORAGE_TEMPERATURE_DATA_DESCRIPTOR.
func parseStorageTemperatureProperty(data []byte) *int {
	if len(data) < 28 {
		return nil
	}
	infoCount := int(binary.LittleEndian.Uint16(data[12:14]))
	if infoCount <= 0 {
		return nil
	}
	for i := 0; i < infoCount; i++ {
		base := 24 + i*16
		if base+4 > len(data) {
			break
		}
		raw := int16(binary.LittleEndian.Uint16(data[base+2 : base+4]))
		if raw != storageTempNotReported && raw != 0x7FFF && raw >= -40 && raw <= 150 {
			tc := int(raw)
			return &tc
		}
	}
	return nil
}

// queryWMIStorageReliability queries root\Microsoft\Windows\Storage ->
// MSFT_StorageReliabilityCounter via COM/SWbemLocator, inspecting VT_NULL
// directly so an unsupported field is never coerced to zero.
func queryWMIStorageReliability(diskNum int) (*DriveHealthCounters, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	const rpcEChangedMode = 0x80010106
	coErr := ole.CoInitializeEx(0, ole.COINIT_MULTITHREADED)
	if coErr == nil {
		defer ole.CoUninitialize()
	} else {
		var oe *ole.OleError
		if !errors.As(coErr, &oe) || uint32(oe.Code()) != rpcEChangedMode {
			return nil, coErr
		}
	}

	unknown, err := oleutil.CreateObject("WbemScripting.SWbemLocator")
	if err != nil {
		return nil, err
	}
	defer unknown.Release()

	locator, err := unknown.QueryInterface(ole.IID_IDispatch)
	if err != nil {
		return nil, err
	}
	defer locator.Release()

	svcRaw, err := oleutil.CallMethod(locator, "ConnectServer", "", `root\Microsoft\Windows\Storage`)
	if err != nil {
		if isOLEAccessDenied(err) {
			return nil, errHealthAccessDenied
		}
		return nil, err
	}
	defer svcRaw.Clear()
	svc := svcRaw.ToIDispatch()

	const query = "SELECT DeviceId, Temperature, Wear, ReadErrorsTotal, ReadErrorsUncorrected, WriteErrorsTotal, WriteErrorsUncorrected, PowerOnHours FROM MSFT_StorageReliabilityCounter"
	resRaw, err := oleutil.CallMethod(svc, "ExecQuery", query)
	if err != nil {
		if isOLEAccessDenied(err) {
			return nil, errHealthAccessDenied
		}
		return nil, err
	}
	defer resRaw.Clear()
	resSet := resRaw.ToIDispatch()

	enumProp, err := resSet.GetProperty("_NewEnum")
	if err != nil {
		if isOLEAccessDenied(err) {
			return nil, errHealthAccessDenied
		}
		return nil, err
	}
	defer enumProp.Clear()

	enumUnk := enumProp.ToIUnknown()
	if enumUnk == nil {
		return nil, nil
	}
	enum, err := enumUnk.IEnumVARIANT(ole.IID_IEnumVariant)
	if err != nil {
		if isOLEAccessDenied(err) {
			return nil, errHealthAccessDenied
		}
		return nil, err
	}
	defer enum.Release()

	wantID := strconv.Itoa(diskNum)
	for {
		itemRaw, fetched, nextErr := enum.Next(1)
		if nextErr != nil {
			if isOLEAccessDenied(nextErr) {
				return nil, errHealthAccessDenied
			}
			return nil, nextErr
		}
		if fetched == 0 {
			break
		}
		matched, counters := readWMIReliabilityRow(itemRaw, wantID)
		itemRaw.Clear()
		if matched {
			return counters, nil
		}
	}
	return nil, nil
}

func readWMIReliabilityRow(itemRaw ole.VARIANT, wantID string) (bool, *DriveHealthCounters) {
	item := itemRaw.ToIDispatch()
	if item == nil {
		return false, nil
	}
	idProp, err := oleutil.GetProperty(item, "DeviceId")
	if err != nil {
		return false, nil
	}
	idVal := ""
	if idProp.VT != ole.VT_NULL && idProp.VT != ole.VT_EMPTY {
		idVal = strings.TrimSpace(fmt.Sprint(idProp.Value()))
	}
	idProp.Clear()
	if idVal != wantID {
		return false, nil
	}

	out := &DriveHealthCounters{
		Status: HealthStatusOK,
		Source: "windows-storage",
		Note:   driveHealthNote,
	}
	if v, ok := oleReadOptionalInt(item, "Temperature"); ok && v >= -40 && v <= 150 {
		out.TemperatureC = &v
	}
	if v, ok := oleReadOptionalInt(item, "Wear"); ok && v >= 0 && v <= 255 {
		out.WearPercent = &v
	}
	if v, ok := oleReadOptionalUint64(item, "ReadErrorsTotal"); ok {
		out.ReadErrorsTotal = &v
	}
	if v, ok := oleReadOptionalUint64(item, "ReadErrorsUncorrected"); ok {
		out.ReadErrorsUncorrected = &v
	}
	if v, ok := oleReadOptionalUint64(item, "WriteErrorsTotal"); ok {
		out.WriteErrorsTotal = &v
	}
	if v, ok := oleReadOptionalUint64(item, "WriteErrorsUncorrected"); ok {
		out.WriteErrorsUncorrected = &v
	}
	if v, ok := oleReadOptionalUint64(item, "PowerOnHours"); ok {
		out.PowerOnHours = &v
	}
	return true, out
}

func oleReadOptionalInt(item *ole.IDispatch, prop string) (int, bool) {
	v, err := oleutil.GetProperty(item, prop)
	if err != nil {
		return 0, false
	}
	defer v.Clear()
	if v.VT == ole.VT_NULL || v.VT == ole.VT_EMPTY {
		return 0, false
	}
	switch x := v.Value().(type) {
	case int8:
		return int(x), true
	case int16:
		return int(x), true
	case int32:
		return int(x), true
	case int64:
		return int(x), true
	case int:
		return x, true
	case uint8:
		return int(x), true
	case uint16:
		return int(x), true
	case uint32:
		return int(x), true
	case uint64:
		return int(x), true
	case string:
		n, perr := strconv.Atoi(strings.TrimSpace(x))
		return n, perr == nil
	default:
		return 0, false
	}
}

func oleReadOptionalUint64(item *ole.IDispatch, prop string) (uint64, bool) {
	v, err := oleutil.GetProperty(item, prop)
	if err != nil {
		return 0, false
	}
	defer v.Clear()
	if v.VT == ole.VT_NULL || v.VT == ole.VT_EMPTY {
		return 0, false
	}
	switch x := v.Value().(type) {
	case uint8:
		return uint64(x), true
	case uint16:
		return uint64(x), true
	case uint32:
		return uint64(x), true
	case uint64:
		return x, true
	case int8:
		if x >= 0 {
			return uint64(x), true
		}
	case int16:
		if x >= 0 {
			return uint64(x), true
		}
	case int32:
		if x >= 0 {
			return uint64(x), true
		}
	case int64:
		if x >= 0 {
			return uint64(x), true
		}
	case int:
		if x >= 0 {
			return uint64(x), true
		}
	case string:
		n, perr := strconv.ParseUint(strings.TrimSpace(x), 10, 64)
		return n, perr == nil
	}
	return 0, false
}

func isOLEAccessDenied(err error) bool {
	if err == nil {
		return false
	}
	var oe *ole.OleError
	if errors.As(err, &oe) {
		code := uint32(oe.Code())
		if code == wbemEAccessDenied || code == eAccessDenied {
			return true
		}
	}
	low := strings.ToLower(err.Error())
	return strings.Contains(low, "access denied") ||
		strings.Contains(low, "access is denied") ||
		strings.Contains(low, "0x80041003") ||
		strings.Contains(low, "not available to the client")
}

func isDisconnectedWinErr(err error) bool {
	if err == nil {
		return false
	}
	var errno syscall.Errno
	if !errors.As(err, &errno) {
		return false
	}
	switch errno {
	case windows.ERROR_FILE_NOT_FOUND,
		windows.ERROR_PATH_NOT_FOUND,
		windows.ERROR_BAD_UNIT,
		windows.ERROR_NOT_READY,
		windows.ERROR_DEV_NOT_EXIST,
		windows.ERROR_DEVICE_NOT_CONNECTED,
		windows.ERROR_NO_SUCH_DEVICE,
		windows.ERROR_GEN_FAILURE,
		windows.ERROR_DEVICE_REMOVED:
		return true
	}
	return false
}

func isVirtualOrRemovableBus(desc diskStorageDescriptor) bool {
	switch desc.DriveType {
	case windows.DRIVE_REMOTE, windows.DRIVE_CDROM, windows.DRIVE_RAMDISK:
		return true
	}
	switch desc.BusType {
	case busTypeISCSI, busTypeSD, busTypeMMC, busTypeVirtual, busTypeFileBackedVirtual:
		return true
	case busTypeUSB:
		return desc.Removable || desc.DriveType == windows.DRIVE_REMOVABLE
	}
	return desc.Removable
}

func classifyNoCounters(desc diskStorageDescriptor, wmiAccessDenied bool, ioctlErr error) (DriveHealthStatus, string) {
	if isDisconnectedWinErr(ioctlErr) {
		return HealthStatusUnavailable, healthMsgUnavailable
	}
	if isVirtualOrRemovableBus(desc) {
		return HealthStatusNotReported, healthMsgNotReported
	}
	if wmiAccessDenied || errors.Is(ioctlErr, windows.ERROR_ACCESS_DENIED) {
		return HealthStatusRequiresAdmin, healthMsgRequiresAdmin
	}
	return HealthStatusNotReported, healthMsgNotReported
}

func isDriveRootToken(s string) bool {
	t := strings.TrimSpace(s)
	t = strings.TrimPrefix(t, `\\?\`)
	t = strings.TrimPrefix(t, `\\.\`)
	if len(t) == 0 {
		return false
	}
	c := t[0]
	if !((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')) {
		return false
	}
	switch len(t) {
	case 1:
		return true
	case 2:
		return t[1] == ':'
	case 3:
		return t[1] == ':' && (t[2] == '\\' || t[2] == '/')
	default:
		return false
	}
}

// driveInfoMachineOutput reports whether argv asks for `filedo <drive> info json`
// (or `device <drive> info json` / `--json`), so main() suppresses the startup
// and finish banners and stdout carries pure JSON.
func driveInfoMachineOutput(argv []string) bool {
	var words []string
	for i := 1; i < len(argv); i++ {
		a := argv[i]
		switch {
		case (a == "--events" || a == "--stop-file") && i+1 < len(argv):
			i++
		case strings.HasPrefix(a, "--events="), strings.HasPrefix(a, "--stop-file="),
			a == "--no-ui", a == "--pause", a == "-pause", a == "/pause", a == "--no-history", a == "--logon-task",
			isNoHistToken(a):
		default:
			words = append(words, a)
		}
	}
	// Accept:
	//   <drive> info json|--json  (3 words)
	//   device <drive> info json|--json  (4 words)
	if len(words) == 4 && contains(list_of_flags_for_device, strings.ToLower(words[0])) {
		words = words[1:]
	}
	if len(words) != 3 {
		return false
	}
	op := strings.ToLower(words[1])
	fmtWord := strings.ToLower(words[2])
	if op != "info" && op != "i" {
		return false
	}
	if fmtWord != "json" && fmtWord != "--json" {
		return false
	}
	return isDriveRootToken(words[0])
}
