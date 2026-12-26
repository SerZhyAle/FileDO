//go:build windows

// Package shadowcopy makes, lists and removes volume shadow copies over WMI and
// reads how much room they have. A copy made here is persistent: it outlives the
// program, so whoever makes one has to remove it. All calls need an
// administrator.
package shadowcopy

import (
	"errors"
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/go-ole/go-ole"
	"github.com/go-ole/go-ole/oleutil"
	"golang.org/x/sys/windows"
)

// SystemProvider is the id of the Microsoft software shadow copy provider, the
// one a copy made over WMI comes from.
const SystemProvider = "{b5946137-7b9f-4925-af80-51abd60b20d5}"

// Copy is one shadow copy.
type Copy struct {
	ID       string    // {GUID}
	Volume   string    // \\?\Volume{GUID}\
	Device   string    // \\?\GLOBALROOT\Device\HarddiskVolumeShadowCopyN
	Made     time.Time // when Windows made it
	Provider string
}

// Space is the room a volume has for shadow copies.
type Space struct {
	Free uint64 // free bytes of the volume
	Used uint64 // bytes the copies of the volume take
	Max  uint64 // bytes they may take; 0 when Windows names no storage
}

// VolumeName gives the \\?\Volume{GUID}\ name of a root such as `I:\`.
func VolumeName(root string) (string, error) {
	p, err := windows.UTF16PtrFromString(root)
	if err != nil {
		return "", err
	}
	buf := make([]uint16, 64)
	if err := windows.GetVolumeNameForVolumeMountPoint(p, &buf[0], uint32(len(buf))); err != nil {
		return "", err
	}
	return windows.UTF16ToString(buf), nil
}

// Make creates a copy of the volume of root. It cannot be cancelled and may take
// tens of seconds.
func Make(root string) (made Copy, err error) {
	err = withWMI(func(svc *ole.IDispatch) error {
		class, err := dispatch(oleutil.CallMethod(svc, "Get", "Win32_ShadowCopy"))
		if err != nil {
			return err
		}
		defer class.Release()
		methods, err := dispatch(oleutil.GetProperty(class, "Methods_"))
		if err != nil {
			return err
		}
		defer methods.Release()
		method, err := dispatch(oleutil.CallMethod(methods, "Item", "Create"))
		if err != nil {
			return err
		}
		defer method.Release()
		shape, err := dispatch(oleutil.GetProperty(method, "InParameters"))
		if err != nil {
			return err
		}
		defer shape.Release()
		in, err := dispatch(oleutil.CallMethod(shape, "SpawnInstance_"))
		if err != nil {
			return err
		}
		defer in.Release()
		for name, value := range map[string]string{"Volume": root, "Context": "ClientAccessible"} {
			if _, err := oleutil.PutProperty(in, name, value); err != nil {
				return err
			}
		}
		out, err := dispatch(oleutil.CallMethod(class, "ExecMethod_", "Create", in))
		if err != nil {
			return err
		}
		defer out.Release()
		if code := text(out, "ReturnValue"); code != "0" {
			return fmt.Errorf("Win32_ShadowCopy.Create returned %s", code)
		}
		id := text(out, "ShadowID")
		all, err := query(svc, "SELECT * FROM Win32_ShadowCopy")
		for _, c := range all {
			if strings.EqualFold(c.ID, id) {
				made = c
				return nil
			}
		}
		// Made and not found again: do not leave it behind.
		return errors.Join(errors.New("the new shadow copy is not in the list"), err, remove(svc, id))
	})
	return made, err
}

// List gives the copies of one volume, named as VolumeName gives it.
func List(volume string) (copies []Copy, err error) {
	err = withWMI(func(svc *ole.IDispatch) error {
		all, err := query(svc, "SELECT * FROM Win32_ShadowCopy")
		for _, c := range all {
			if strings.EqualFold(c.Volume, volume) {
				copies = append(copies, c)
			}
		}
		return err
	})
	return copies, err
}

// Remove deletes a copy. A copy that is not there is no error.
func Remove(id string) error {
	return withWMI(func(svc *ole.IDispatch) error { return remove(svc, id) })
}

// SpaceOf reads the free space of the volume and the room of its copies.
func SpaceOf(volume string) (space Space, err error) {
	p, err := windows.UTF16PtrFromString(volume)
	if err != nil {
		return space, err
	}
	if err := windows.GetDiskFreeSpaceEx(p, nil, nil, &space.Free); err != nil {
		return space, err
	}
	// The reference to the volume holds its name with the backslashes escaped.
	i := strings.Index(volume, "Volume{")
	if i < 0 {
		return space, errors.New("not a volume name")
	}
	guid := strings.ToLower(strings.TrimSuffix(volume[i:], `\`))
	err = withWMI(func(svc *ole.IDispatch) error {
		return each(svc, "SELECT * FROM Win32_ShadowStorage", func(row *ole.IDispatch) error {
			if !strings.Contains(strings.ToLower(text(row, "Volume")), guid) {
				return nil
			}
			var errUsed, errMax error
			space.Used, errUsed = strconv.ParseUint(text(row, "UsedSpace"), 10, 64)
			space.Max, errMax = strconv.ParseUint(text(row, "MaxSpace"), 10, 64)
			return errors.Join(errUsed, errMax)
		})
	})
	return space, err
}

func remove(svc *ole.IDispatch, id string) error {
	if _, err := windows.GUIDFromString(id); err != nil {
		return fmt.Errorf("not a shadow copy id: %w", err)
	}
	return each(svc, "SELECT * FROM Win32_ShadowCopy WHERE ID = '"+id+"'", func(row *ole.IDispatch) error {
		_, err := oleutil.CallMethod(row, "Delete_")
		return err
	})
}

func query(svc *ole.IDispatch, wql string) (copies []Copy, err error) {
	err = each(svc, wql, func(row *ole.IDispatch) error {
		made, err := parseTime(text(row, "InstallDate"))
		if err != nil {
			return err
		}
		copies = append(copies, Copy{
			ID: text(row, "ID"), Volume: text(row, "VolumeName"), Device: text(row, "DeviceObject"),
			Made: made, Provider: text(row, "ProviderID"),
		})
		return nil
	})
	return copies, err
}

// parseTime reads a CIM datetime: yyyymmddHHMMSS.ffffff followed by the offset
// from UTC in minutes with its sign.
func parseTime(s string) (time.Time, error) {
	bad := fmt.Errorf("not a CIM datetime: %q", s)
	if len(s) != 25 {
		return time.Time{}, bad
	}
	minutes, err := strconv.Atoi(s[21:])
	if err != nil {
		return time.Time{}, bad
	}
	return time.ParseInLocation("20060102150405.000000", s[:21], time.FixedZone("", minutes*60))
}

// withWMI runs call on a thread of its own with COM started.
func withWMI(call func(svc *ole.IDispatch) error) error {
	done := make(chan error, 1)
	go func() {
		// Never unlocked: the thread ends with the goroutine.
		runtime.LockOSThread()
		done <- onThread(call)
	}()
	return <-done
}

func onThread(call func(svc *ole.IDispatch) error) error {
	if err := ole.CoInitializeEx(0, ole.COINIT_MULTITHREADED); err != nil {
		// S_FALSE: started already, still to be balanced.
		var oe *ole.OleError
		if !errors.As(err, &oe) || oe.Code() != 1 {
			return err
		}
	}
	defer ole.CoUninitialize()
	unknown, err := oleutil.CreateObject("WbemScripting.SWbemLocator")
	if err != nil {
		return err
	}
	defer unknown.Release()
	locator, err := unknown.QueryInterface(ole.IID_IDispatch)
	if err != nil {
		return err
	}
	defer locator.Release()
	svc, err := dispatch(oleutil.CallMethod(locator, "ConnectServer", "", `root\cimv2`))
	if err != nil {
		return err
	}
	defer svc.Release()
	return call(svc)
}

// each runs a query and hands every row to use.
func each(svc *ole.IDispatch, wql string, use func(row *ole.IDispatch) error) error {
	set, err := dispatch(oleutil.CallMethod(svc, "ExecQuery", wql))
	if err != nil {
		return err
	}
	defer set.Release()
	return oleutil.ForEach(set, func(v *ole.VARIANT) error {
		row := v.ToIDispatch()
		defer row.Release()
		return use(row)
	})
}

// dispatch takes the object out of a call's result.
func dispatch(v *ole.VARIANT, err error) (*ole.IDispatch, error) {
	if err != nil {
		return nil, err
	}
	d := v.ToIDispatch()
	if d == nil {
		_ = v.Clear()
		return nil, errors.New("WMI gave no object")
	}
	return d, nil
}

// text gives a property as a string; "" when there is none.
func text(obj *ole.IDispatch, name string) string {
	v, err := oleutil.GetProperty(obj, name)
	if err != nil {
		return ""
	}
	defer func() { _ = v.Clear() }()
	if v.VT == ole.VT_NULL || v.VT == ole.VT_EMPTY {
		return ""
	}
	return fmt.Sprint(v.Value())
}
