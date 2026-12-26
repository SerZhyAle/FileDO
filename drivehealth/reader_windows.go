//go:build windows

package drivehealth

import (
	"bytes"
	"context"
	"encoding/binary"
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

// Windows storage IOCTL / property constants for read-only physical drive telemetry.
const (
	ioctlStorageGetDeviceNumber = 0x002D1080
	ioctlStorageQueryProperty   = 0x002D1400
	ioctlVolumeGetDiskExtents   = 0x00560000

	storagePropertyDeviceProperty         = 0
	storagePropertyDeviceProtocolSpecific = 49
	storagePropertyDeviceTemperature      = 52
	storageProtocolTypeNvme               = 3
	nvmeDataTypeLogPage                   = 2
	nvmeLogPageHealthInfo                 = 2
	fileDeviceDisk                        = 7
	storageTempNotReported                = -32768

	// Bus types from STORAGE_BUS_TYPE (winioctl.h).
	BusUSB               = 7
	busTypeISCSI         = 9
	BusSD                = 12
	BusMMC               = 13
	BusVirtual           = 14
	BusFileBackedVirtual = 15

	wbemEAccessDenied = 0x80041003
	eAccessDenied     = 0x80070005
)

// Test seams for bounded timeout and backend injection.
var (
	queryTimeout    = 3 * time.Second
	backend         = queryLive
	errAccessDenied = errors.New("drive health access denied")
)

// Descriptor is what a disk says about itself without any rights.
type Descriptor struct {
	Model     string
	Serial    string
	BusType   uint32
	Removable bool
	DriveType uint32
}

// Query queries Windows reliability counters for the volume at
// rootPath within queryTimeout. It never triggers elevation and
// never returns a nil pointer.
func Query(ctx context.Context, rootPath string) *Counters {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return &Counters{
			Status:  StatusUnavailable,
			Message: MsgUnavailable,
			Note:    Note,
		}
	}

	ch := make(chan *Counters, 1)
	go func() {
		res := backend(ctx, rootPath)
		if res == nil {
			res = &Counters{
				Status:  StatusUnavailable,
				Message: MsgUnavailable,
				Note:    Note,
			}
		}
		if res.Note == "" {
			res.Note = Note
		}
		ch <- res
	}()

	timer := time.NewTimer(queryTimeout)
	defer timer.Stop()

	select {
	case res := <-ch:
		return res
	case <-ctx.Done():
		return &Counters{
			Status:  StatusUnavailable,
			Message: MsgUnavailable,
			Note:    Note,
		}
	case <-timer.C:
		return &Counters{
			Status:  StatusTimeout,
			Message: MsgUnavailable,
			Note:    Note,
		}
	}
}

// queryLive performs read-only standard Windows storage queries:
//  1. Resolve logical volume -> PhysicalDriveN using desiredAccess = 0.
//  2. Read that disk's counters (DiskCounters).
func queryLive(ctx context.Context, rootPath string) *Counters {
	driveLetter := DriveLetter(rootPath)
	if driveLetter == 0 {
		return &Counters{
			Status:  StatusNotReported,
			Message: MsgNotReported,
			Note:    Note,
		}
	}

	root := fmt.Sprintf(`%c:\`, driveLetter)
	driveType := windows.GetDriveType(windows.StringToUTF16Ptr(root))
	switch driveType {
	case windows.DRIVE_REMOTE, windows.DRIVE_CDROM, windows.DRIVE_RAMDISK:
		return &Counters{
			Status:  StatusNotReported,
			Message: MsgNotReported,
			Note:    Note,
		}
	case windows.DRIVE_NO_ROOT_DIR:
		return &Counters{
			Status:  StatusUnavailable,
			Message: MsgUnavailable,
			Note:    Note,
		}
	}

	diskNum, resolveErr := DiskNumber(driveLetter)
	if resolveErr != nil {
		if isDisconnectedWinErr(resolveErr) {
			return &Counters{
				Status:  StatusUnavailable,
				Message: MsgUnavailable,
				Note:    Note,
			}
		}
		if errors.Is(resolveErr, windows.ERROR_ACCESS_DENIED) {
			return &Counters{
				Status:  StatusRequiresAdmin,
				Message: MsgRequiresAdmin,
				Note:    Note,
			}
		}
		return &Counters{
			Status:  StatusNotReported,
			Message: MsgNotReported,
			Note:    Note,
		}
	}

	if ctx.Err() != nil {
		return &Counters{
			Status:  StatusUnavailable,
			Message: MsgUnavailable,
			Note:    Note,
		}
	}

	return diskCounters(ctx, diskNum, driveType)
}

// DiskCounters reads the counters of PhysicalDrive diskNum, which may have no
// drive letter: Query without the step from the letter to the disk.
func DiskCounters(ctx context.Context, diskNum int) *Counters {
	return diskCounters(ctx, diskNum, windows.DRIVE_FIXED)
}

func diskCounters(ctx context.Context, diskNum int, driveType uint32) *Counters {
	numCopy := diskNum
	out := &Counters{
		PhysicalDriveNumber: &numCopy,
		Note:                Note,
	}

	desc, openErr := ReadDescriptor(diskNum)
	desc.DriveType = driveType
	if openErr != nil && isDisconnectedWinErr(openErr) {
		out.Status = StatusUnavailable
		out.Message = MsgUnavailable
		return out
	}

	// Step 1: Zero-access standard Windows IOCTL_STORAGE_QUERY_PROPERTY (works without admin).
	var ioctlErr error
	h, err := open0(fmt.Sprintf(`\\.\PhysicalDrive%d`, diskNum))
	if err != nil {
		ioctlErr = err
	} else {
		defer windows.CloseHandle(h)

		if nvmeRes, err := queryNVMeHealthLog(h); err == nil && nvmeRes != nil {
			Merge(out, nvmeRes)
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

	if ctx.Err() != nil {
		out.Status = StatusUnavailable
		out.Message = MsgUnavailable
		return out
	}

	// Step 2: the Windows Storage reliability counters of this disk, for what has
	// no NVMe log (SATA, SAS, supported USB-UASP bridges). Windows gives them to
	// administrators only.
	wmiAccessDenied := false
	if out.Source != "nvme-health-log" && (!isVirtualOrRemovableBus(desc) || desc.BusType == BusUSB) {
		if wmiRes, wmiErr := queryWMIStorageReliability(diskNum); wmiErr == nil && wmiRes != nil {
			Merge(out, wmiRes)
			if wmiRes.HasAnyCounter() {
				out.Source = "windows-storage"
			}
		} else if errors.Is(wmiErr, errAccessDenied) {
			wmiAccessDenied = true
			out.Refused = true
		}
	}

	if out.HasAnyCounter() {
		out.Status = StatusOK
		return out
	}

	if ioctlErr == nil {
		ioctlErr = openErr
	}
	out.Status, out.Message = classifyNoCounters(desc, wmiAccessDenied, ioctlErr)
	return out
}

// DriveLetter is the letter of a drive root, upper case, or 0.
func DriveLetter(rootPath string) byte {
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

// DiskNumber maps a logical drive letter (e.g. 'C') to its
// Windows physical drive index using zero-access volume IOCTLs (no elevation).
func DiskNumber(driveLetter byte) (int, error) {
	volPath := fmt.Sprintf(`\\.\`+"%c:", driveLetter)
	h, err := open0(volPath)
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

// ReadDescriptor reads basic model/serial/bus properties via
// IOCTL_STORAGE_QUERY_PROPERTY (desiredAccess = 0, no elevation).
func ReadDescriptor(diskNum int) (Descriptor, error) {
	h, err := open0(fmt.Sprintf(`\\.\PhysicalDrive%d`, diskNum))
	if err != nil {
		return Descriptor{}, err
	}
	defer windows.CloseHandle(h)

	b, err := storageProperty(h, storagePropertyDeviceProperty, 4096)
	if err != nil || len(b) < 32 {
		return Descriptor{}, err
	}
	vendor := cstrAt(b, le32(b, 12))
	product := cstrAt(b, le32(b, 16))
	serial := cstrAt(b, le32(b, 24))
	bus := le32(b, 28)
	model := strings.TrimSpace(strings.TrimSpace(vendor) + " " + strings.TrimSpace(product))
	return Descriptor{
		Model:     model,
		Serial:    serial,
		BusType:   bus,
		Removable: b[10] != 0,
	}, nil
}

// queryNVMeHealthLog queries the standard Windows NVMe SMART / Health Info Log
// (Log Page 2) through IOCTL_STORAGE_QUERY_PROPERTY with desiredAccess = 0.
func queryNVMeHealthLog(h windows.Handle) (*Counters, error) {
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
func parseNVMeHealthLog(data []byte) *Counters {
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

	res := &Counters{
		Status: StatusOK,
		Source: "nvme-health-log",
		Note:   Note,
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
	b, err := storageProperty(h, storagePropertyDeviceTemperature, 512)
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

// queryWMIStorageReliability reads root\Microsoft\Windows\Storage: the
// MSFT_PhysicalDisk with this number and the reliability counter associated with
// it. A SELECT over MSFT_StorageReliabilityCounter returns no rows even to an
// administrator. VT_NULL is inspected directly so an unsupported field is never
// coerced to zero.
func queryWMIStorageReliability(diskNum int) (*Counters, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	const rpcEChangedMode = 0x80010106
	coErr := ole.CoInitializeEx(0, ole.COINIT_MULTITHREADED)
	var oe *ole.OleError
	switch {
	case coErr == nil:
		defer ole.CoUninitialize()
	case isSFalse(coErr): // initialized already; still to be balanced
		defer ole.CoUninitialize()
	case errors.As(coErr, &oe) && uint32(oe.Code()) == rpcEChangedMode:
	default:
		return nil, coErr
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
			return nil, errAccessDenied
		}
		return nil, err
	}
	defer svcRaw.Clear()
	svc := svcRaw.ToIDispatch()

	disks, err := wmiItems(svc, "ExecQuery", fmt.Sprintf("SELECT * FROM MSFT_PhysicalDisk WHERE DeviceId = '%d'", diskNum))
	if err != nil {
		return nil, err
	}
	defer clearAll(disks)
	for _, d := range disks {
		disk := d.ToIDispatch()
		if disk == nil {
			continue
		}
		rows, err := wmiItems(disk, "Associators_", "MSFT_PhysicalDiskToStorageReliabilityCounter", "MSFT_StorageReliabilityCounter")
		if err != nil {
			return nil, err
		}
		defer clearAll(rows)
		// Without elevation Windows refuses these rows by giving none.
		if len(rows) == 0 && !windows.GetCurrentProcessToken().IsElevated() {
			return nil, errAccessDenied
		}
		for _, r := range rows {
			item := r.ToIDispatch()
			if item == nil {
				continue
			}
			return countersFromRow(func(name string) any {
				v, err := oleutil.GetProperty(item, name)
				if err != nil {
					return nil
				}
				defer v.Clear()
				if v.VT == ole.VT_NULL || v.VT == ole.VT_EMPTY {
					return nil
				}
				return v.Value()
			}), nil
		}
	}
	return nil, nil
}

// wmiItems calls a method that returns a set of objects and collects them; the
// caller clears them.
func wmiItems(obj *ole.IDispatch, method string, args ...any) (items []*ole.VARIANT, err error) {
	defer func() {
		if err != nil {
			clearAll(items)
			items = nil
			if isOLEAccessDenied(err) {
				err = errAccessDenied
			}
		}
	}()
	set, err := oleutil.CallMethod(obj, method, args...)
	if err != nil {
		return nil, err
	}
	defer set.Clear()
	enumProp, err := set.ToIDispatch().GetProperty("_NewEnum")
	if err != nil {
		return nil, err
	}
	defer enumProp.Clear()
	unk := enumProp.ToIUnknown()
	if unk == nil {
		return nil, nil
	}
	enum, err := unk.IEnumVARIANT(ole.IID_IEnumVariant)
	if err != nil {
		return nil, err
	}
	defer enum.Release()
	for {
		item, fetched, err := enum.Next(1)
		// The end of a set comes as S_FALSE, which go-ole gives as an error.
		if fetched == 0 && (err == nil || isSFalse(err)) {
			return items, nil
		}
		if err != nil {
			return items, err
		}
		items = append(items, &item)
	}
}

func clearAll(items []*ole.VARIANT) {
	for _, i := range items {
		_ = i.Clear()
	}
}

// isSFalse reports the HRESULT S_FALSE, a success that go-ole gives as an error.
func isSFalse(err error) bool {
	var oe *ole.OleError
	return errors.As(err, &oe) && oe.Code() == 1
}

// countersFromRow makes the counters of one reliability row; get returns nil
// for a field without a value, and such a field stays absent. A temperature of 0
// is what Windows says when it knows none.
func countersFromRow(get func(name string) any) *Counters {
	out := &Counters{
		Status: StatusOK,
		Source: "windows-storage",
		Note:   Note,
	}
	if v, ok := optionalInt(get("Temperature")); ok && v != 0 && v >= -40 && v <= 150 {
		out.TemperatureC = &v
	}
	if v, ok := optionalInt(get("Wear")); ok && v >= 0 && v <= 255 {
		out.WearPercent = &v
	}
	for name, dst := range map[string]**uint64{
		"ReadErrorsTotal":        &out.ReadErrorsTotal,
		"ReadErrorsUncorrected":  &out.ReadErrorsUncorrected,
		"WriteErrorsTotal":       &out.WriteErrorsTotal,
		"WriteErrorsUncorrected": &out.WriteErrorsUncorrected,
		"PowerOnHours":           &out.PowerOnHours,
	} {
		if v, ok := optionalUint64(get(name)); ok {
			*dst = &v
		}
	}
	return out
}

func optionalInt(value any) (int, bool) {
	switch x := value.(type) {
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

func optionalUint64(value any) (uint64, bool) {
	switch x := value.(type) {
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

// open0 opens a device for queries only.
func open0(path string) (windows.Handle, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	return windows.CreateFile(p, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, 0, 0)
}

func ioctl(h windows.Handle, code uint32, in []byte, out []byte) (uint32, error) {
	var n uint32
	var inp, outp *byte
	if len(in) > 0 {
		inp = &in[0]
	}
	if len(out) > 0 {
		outp = &out[0]
	}
	err := windows.DeviceIoControl(h, code, inp, uint32(len(in)), outp, uint32(len(out)), &n, nil)
	return n, err
}

// storageProperty runs IOCTL_STORAGE_QUERY_PROPERTY for one property id.
func storageProperty(h windows.Handle, id uint32, size int) ([]byte, error) {
	q := make([]byte, 12)
	binary.LittleEndian.PutUint32(q, id)
	out := make([]byte, size)
	n, err := ioctl(h, ioctlStorageQueryProperty, q, out)
	if err != nil {
		return nil, err
	}
	return out[:n], nil
}

func le32(b []byte, o int) uint32 {
	if len(b) < o+4 {
		return 0
	}
	return binary.LittleEndian.Uint32(b[o:])
}

func cstrAt(b []byte, o uint32) string {
	if o == 0 || int(o) >= len(b) {
		return ""
	}
	v := b[o:]
	if e := bytes.IndexByte(v, 0); e >= 0 {
		v = v[:e]
	}
	return strings.TrimSpace(string(v))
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

func isVirtualOrRemovableBus(desc Descriptor) bool {
	switch desc.DriveType {
	case windows.DRIVE_REMOTE, windows.DRIVE_CDROM, windows.DRIVE_RAMDISK:
		return true
	}
	switch desc.BusType {
	case busTypeISCSI, BusSD, BusMMC, BusVirtual, BusFileBackedVirtual:
		return true
	case BusUSB:
		return desc.Removable || desc.DriveType == windows.DRIVE_REMOVABLE
	}
	return desc.Removable
}

func classifyNoCounters(desc Descriptor, wmiAccessDenied bool, ioctlErr error) (Status, string) {
	if isDisconnectedWinErr(ioctlErr) {
		return StatusUnavailable, MsgUnavailable
	}
	if isVirtualOrRemovableBus(desc) {
		return StatusNotReported, MsgNotReported
	}
	if wmiAccessDenied || errors.Is(ioctlErr, windows.ERROR_ACCESS_DENIED) {
		return StatusRequiresAdmin, MsgRequiresAdmin
	}
	return StatusNotReported, MsgNotReported
}
