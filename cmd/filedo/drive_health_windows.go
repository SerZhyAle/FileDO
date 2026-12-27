//go:build windows

package main

import (
	"context"
	"encoding/json"
	"strings"

	"filedo/drivehealth"
	"filedo/servwire"
)

// DriveInfo JSON wire schema (FILEDO-0295, in-repo between filedo.exe and filedo_win.exe).
const (
	driveInfoSchema  = "filedo.drive-info"
	driveInfoVersion = 1
)

// The health counters are read by package drivehealth, shared with filedoserv.
type (
	DriveHealthCounters = drivehealth.Counters
	DriveHealthStatus   = drivehealth.Status
)

const (
	HealthStatusOK            = drivehealth.StatusOK
	HealthStatusNotReported   = drivehealth.StatusNotReported
	HealthStatusRequiresAdmin = drivehealth.StatusRequiresAdmin
	HealthStatusUnavailable   = drivehealth.StatusUnavailable
	HealthStatusTimeout       = drivehealth.StatusTimeout

	healthMsgNotReported   = drivehealth.MsgNotReported
	healthMsgRequiresAdmin = drivehealth.MsgRequiresAdmin
	healthMsgUnavailable   = drivehealth.MsgUnavailable
	driveHealthNote        = drivehealth.Note

	busTypeUSB               = drivehealth.BusUSB
	busTypeSD                = drivehealth.BusSD
	busTypeMMC               = drivehealth.BusMMC
	busTypeVirtual           = drivehealth.BusVirtual
	busTypeFileBackedVirtual = drivehealth.BusFileBackedVirtual

	storagePropertyDeviceProperty = 0
)

// DeviceInfoJSON is the machine-readable document for `filedo <drive> info json`.
type DeviceInfoJSON struct {
	Schema           string               `json:"schema"`
	Version          int                  `json:"version"`
	Path             string               `json:"path"`
	SubstTarget      string               `json:"substTarget,omitempty"`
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

// DriveHealth JSON wire schema, `filedo <drive> health json` (FILEDO-1083).
const (
	driveHealthSchema  = "filedo.drive-health"
	driveHealthVersion = 1
)

// DriveHealthJSON is the machine-readable document of the counters alone.
type DriveHealthJSON struct {
	Schema  string               `json:"schema"`
	Version int                  `json:"version"`
	Path    string               `json:"path"`
	Health  *DriveHealthCounters `json:"health"`
}

// MarshalJSONLine renders the document as one JSON line.
func (d DriveHealthJSON) MarshalJSONLine() (string, error) {
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(d); err != nil {
		return "", err
	}
	return b.String(), nil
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
		SubstTarget:      di.SubstTarget,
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

// The reader's own steps from a path to a disk; the drive-kind probe uses them too.
var (
	healthDriveLetter          = drivehealth.DriveLetter
	resolvePhysicalDriveNumber = drivehealth.DiskNumber
)

// queryDriveHealth reads the counters with the caller's rights, then asks the
// filedoserv service for what Windows refused. Without an answer the caller's own
// result stays.
func queryDriveHealth(ctx context.Context, rootPath string) *DriveHealthCounters {
	return askHealth(rootPath, drivehealth.Query(ctx, rootPath))
}

func askHealth(rootPath string, own *DriveHealthCounters) *DriveHealthCounters {
	refused := own.Status == HealthStatusRequiresAdmin ||
		own.Refused && (own.PowerOnHours == nil || own.WearPercent == nil || own.ReadErrorsTotal == nil)
	letter := healthDriveLetter(rootPath)
	if !refused || letter == 0 {
		return own
	}
	a := askIndex(servwire.Request{Op: servwire.OpHealth, Drive: string(rune(letter)) + ":"})
	if a == nil || a.Health == nil {
		return own
	}
	theirs := a.Health
	switch {
	case theirs.Status == HealthStatusOK && theirs.HasAnyCounter():
		if !own.HasAnyCounter() {
			return theirs
		}
		drivehealth.Merge(own, theirs)
		own.Source = theirs.Source
	case theirs.Status == HealthStatusNotReported && !own.HasAnyCounter():
		return theirs
	}
	return own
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
	desc, err := drivehealth.ReadDescriptor(diskNum)
	if err != nil {
		return "", "", ""
	}
	return desc.Model, desc.Serial, vdBusToken(desc.BusType)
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
	if (strings.EqualFold(words[0], "info") || strings.EqualFold(words[0], "i")) && isDriveRootToken(words[1]) {
		fmtWord := strings.ToLower(words[2])
		return fmtWord == "json" || fmtWord == "--json"
	}
	op := strings.ToLower(words[1])
	fmtWord := strings.ToLower(words[2])
	if op != "info" && op != "i" && op != "health" {
		return false
	}
	if fmtWord != "json" && fmtWord != "--json" {
		return false
	}
	return isDriveRootToken(words[0])
}
