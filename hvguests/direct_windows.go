package hvguests

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"github.com/go-ole/go-ole"
	"golang.org/x/sys/windows"
)

const (
	hyperVNamespace = `root\virtualization\v2`

	// HRESULTs meaning the caller is denied access to Hyper-V WMI.
	eAccessDenied    uint32 = 0x80070005
	wbemAccessDenied uint32 = 0x80041003

	// directLimit ends the wait for WMI; the script is asked then.
	directLimit = 5 * time.Second

	// The rows come while they are read, and they are walked once.
	returnImmediatelyForwardOnly = 0x10 | 0x20

	// Rows of one call. The scripting objects of WMI fetch one row a call and
	// took three times as long.
	batch = 64
)

var (
	errStuck = errors.New("an earlier question to WMI has no answer yet")

	directBusy = make(chan struct{}, 1) // one question at a time
	directLate atomic.Bool              // the running one is past its limit

	clsidWbemLocator = ole.NewGUID("{4590F811-1D3A-11D0-891F-00AA004B2E24}")
	iidWbemLocator   = ole.NewGUID("{DC12A687-737F-11CF-884D-00AA004B2E24}")

	procCoSetProxyBlanket = windows.NewLazySystemDLL("ole32.dll").NewProc("CoSetProxyBlanket")
	procCompareStringEx   = windows.NewLazySystemDLL("kernel32.dll").NewProc("CompareStringEx")
)

// isAccessDenied reports whether err is a COM or WMI access-denied error.
func isAccessDenied(err error) bool {
	var oe *ole.OleError
	if !errors.As(err, &oe) {
		return false
	}
	code := uint32(oe.Code())
	return code == eAccessDenied || code == wbemAccessDenied
}

// readDirect lists the guests through WMI.
func readDirect(ctx context.Context) ([]Guest, error) {
	return bounded(ctx, directLimit, func() ([]Guest, error) {
		var guests []Guest
		err := onCOM(func() error {
			service, err := connect()
			if err != nil {
				if isAccessDenied(err) {
					return fmt.Errorf("%w: %w", ErrPermission, err)
				}
				return err
			}
			defer service.Release()
			t, err := fetch(func(class, where string, properties ...string) (rows []row, err error) {
				err = onCOM(func() error {
					rows, err = query(service, class, where, properties)
					return err
				})
				if err != nil {
					if isAccessDenied(err) {
						err = fmt.Errorf("%s: %w: %w", class, ErrPermission, err)
					} else {
						err = fmt.Errorf("%s: %w", class, err)
					}
				}
				return rows, err
			})
			if err == nil {
				guests, err = t.guests(compareNames)
			}
			return err
		})
		return guests, err
	})
}

// bounded waits for read up to limit. A call into WMI cannot be ended, so one
// that hangs keeps its thread, and no other read is started until it is back.
func bounded(ctx context.Context, limit time.Duration, read func() ([]Guest, error)) ([]Guest, error) {
	if directLate.Load() {
		return nil, errStuck
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	select {
	case directBusy <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	type answer struct {
		guests []Guest
		err    error
	}
	done := make(chan answer, 1)
	var state atomic.Int32 // the first of the two to come sets it: 1 answered, 2 given up
	go func() {
		guests, err := read()
		done <- answer{guests, err}
		if !state.CompareAndSwap(0, 1) {
			directLate.Store(false)
		}
		<-directBusy
	}()
	select {
	case a := <-done:
		return a.guests, a.err
	case <-ctx.Done():
		directLate.Store(true)
		if !state.CompareAndSwap(0, 2) {
			directLate.Store(false)
		}
		return nil, ctx.Err()
	}
}

// onCOM runs call with COM started on this thread. The threads of one read are
// all in the multithreaded apartment, so they share its connection.
func onCOM(call func() error) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	// S_FALSE, given as an error: started already, still to be balanced.
	var oe *ole.OleError
	if err := ole.CoInitializeEx(0, ole.COINIT_MULTITHREADED); err != nil && !(errors.As(err, &oe) && oe.Code() == 1) {
		return err
	}
	defer ole.CoUninitialize()
	return call()
}

// method calls a method of a COM interface by its place in the table. The
// directive keeps what the arguments point to in place during the call.
//
//go:uintptrescapes
func method(object *ole.IUnknown, index uintptr, args ...uintptr) (uintptr, error) {
	table := (*[32]uintptr)(unsafe.Pointer(object.RawVTable))
	hr, _, _ := syscall.SyscallN(table[index], append([]uintptr{uintptr(unsafe.Pointer(object))}, args...)...)
	if int32(hr) < 0 {
		return hr, ole.NewError(hr)
	}
	return hr, nil
}

// asCaller lets WMI act with the rights of this process.
func asCaller(object *ole.IUnknown) error {
	const authnWinNT, levelCall, impersonate = 10, 3, 3
	if hr, _, _ := procCoSetProxyBlanket.Call(uintptr(unsafe.Pointer(object)), authnWinNT, 0, 0, levelCall, impersonate, 0, 0); hr != 0 {
		return ole.NewError(hr)
	}
	return nil
}

// connect opens the namespace of Hyper-V (IWbemServices).
func connect() (*ole.IUnknown, error) {
	const connectServer = 3
	locator, err := ole.CreateInstance(clsidWbemLocator, iidWbemLocator)
	if err != nil {
		return nil, err
	}
	defer locator.Release()
	name := ole.SysAllocStringLen(hyperVNamespace)
	defer func() { _ = ole.SysFreeString(name) }()
	var service *ole.IUnknown
	if _, err := method(locator, connectServer, uintptr(unsafe.Pointer(name)), 0, 0, 0, 0, 0, 0, uintptr(unsafe.Pointer(&service))); err != nil {
		return nil, err
	}
	if err := asCaller(service); err != nil {
		service.Release()
		return nil, err
	}
	return service, nil
}

func query(service *ole.IUnknown, class, where string, properties []string) ([]row, error) {
	const execQuery, next, infinite, done = 20, 4, 0xFFFFFFFF, 1
	wql := "SELECT " + strings.Join(properties, ",") + " FROM " + class
	if where != "" {
		wql += " WHERE " + where
	}
	language, text := ole.SysAllocStringLen("WQL"), ole.SysAllocStringLen(wql)
	defer func() { _, _ = ole.SysFreeString(language), ole.SysFreeString(text) }()
	names := make([]*uint16, len(properties))
	for i, p := range properties {
		var err error
		if names[i], err = windows.UTF16PtrFromString(p); err != nil {
			return nil, err
		}
	}
	var list *ole.IUnknown
	if _, err := method(service, execQuery, uintptr(unsafe.Pointer(language)), uintptr(unsafe.Pointer(text)),
		returnImmediatelyForwardOnly, 0, uintptr(unsafe.Pointer(&list))); err != nil {
		return nil, err
	}
	defer list.Release()
	if err := asCaller(list); err != nil {
		return nil, err
	}
	var rows []row
	for {
		var objects [batch]*ole.IUnknown
		var count uint32
		hr, err := method(list, next, infinite, batch, uintptr(unsafe.Pointer(&objects)), uintptr(unsafe.Pointer(&count)))
		for _, o := range objects[:count] {
			var r row
			if err == nil {
				r, err = read(o, properties, names)
				rows = append(rows, r)
			}
			o.Release()
		}
		if err != nil {
			return nil, err
		}
		if hr == done {
			return rows, nil
		}
	}
}

// read takes the properties of one object (IWbemClassObject).
func read(object *ole.IUnknown, properties []string, names []*uint16) (row, error) {
	const get = 4
	r := row{}
	for i, p := range properties {
		var value ole.VARIANT
		if _, err := method(object, get, uintptr(unsafe.Pointer(names[i])), 0, uintptr(unsafe.Pointer(&value)), 0, 0); err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
		switch {
		case value.VT == ole.VT_NULL || value.VT == ole.VT_EMPTY:
		case value.VT == ole.VT_ARRAY|ole.VT_BSTR:
			r[p] = value.ToArray().ToStringArray()
		default:
			r[p] = []string{fmt.Sprint(value.Value())}
		}
		_ = value.Clear()
	}
	return r, nil
}

// compareNames orders names as Get-VM does: by the rules of the account's
// language, without regard to case.
func compareNames(a, b string) int {
	const ignoreCase, equal = 1, 2
	ua, errA := windows.UTF16FromString(a)
	ub, errB := windows.UTF16FromString(b)
	if errA == nil && errB == nil {
		r, _, _ := procCompareStringEx.Call(0, ignoreCase, uintptr(unsafe.Pointer(&ua[0])), uintptr(len(ua)-1),
			uintptr(unsafe.Pointer(&ub[0])), uintptr(len(ub)-1), 0, 0, 0)
		if r != 0 {
			return int(r) - equal
		}
	}
	return strings.Compare(strings.ToLower(a), strings.ToLower(b))
}
