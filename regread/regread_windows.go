// Package regread reads a few values of one registry key at the start of a program.
//
// golang.org/x/sys/windows/registry goes through advapi32.dll, and loading that
// library costs a short call about 1 ms. The same functions come from
// kernelbase.dll, which every process has loaded, under the name of their API set
// (FILEDO-1182). Everything else belongs to the registry package.
package regread

import (
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	apiSet     = windows.NewLazySystemDLL("api-ms-win-core-registry-l1-1-0.dll")
	openKey    = apiSet.NewProc("RegOpenKeyExW")
	queryValue = apiSet.NewProc("RegQueryValueExW")
	closeKey   = apiSet.NewProc("RegCloseKey")
)

// Key is an open key of the signed-in user.
type Key uintptr

// OpenUser opens a key under HKEY_CURRENT_USER for reading its values.
func OpenUser(path string) (Key, error) {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	for _, f := range []*windows.LazyProc{openKey, queryValue, closeKey} {
		if err := f.Find(); err != nil {
			return 0, err
		}
	}
	var h uintptr
	if r, _, _ := openKey.Call(uintptr(windows.HKEY_CURRENT_USER), uintptr(unsafe.Pointer(p)), 0, windows.KEY_QUERY_VALUE, uintptr(unsafe.Pointer(&h))); r != 0 {
		return 0, syscall.Errno(r)
	}
	return Key(h), nil
}

// Close closes the key.
func (k Key) Close() { _, _, _ = closeKey.Call(uintptr(k)) }

// String is a text value (REG_SZ). A value of another kind, REG_EXPAND_SZ
// included, is an error: nothing is expanded here.
func (k Key) String(name string) (string, error) {
	buf := make([]uint16, 300)
	for {
		size := uint32(len(buf) * 2)
		kind, err := k.query(name, unsafe.Pointer(&buf[0]), &size)
		if err == syscall.ERROR_MORE_DATA {
			buf = make([]uint16, size/2+1)
			continue
		}
		if err != nil {
			return "", err
		}
		if kind != windows.REG_SZ {
			return "", syscall.EINVAL
		}
		return syscall.UTF16ToString(buf[:size/2]), nil
	}
}

// Uint32 is a REG_DWORD value.
func (k Key) Uint32(name string) (uint32, error) {
	var v uint32
	size := uint32(4)
	kind, err := k.query(name, unsafe.Pointer(&v), &size)
	if err == nil && kind != windows.REG_DWORD {
		err = syscall.EINVAL
	}
	return v, err
}

func (k Key) query(name string, data unsafe.Pointer, size *uint32) (kind uint32, err error) {
	n, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return 0, err
	}
	if r, _, _ := queryValue.Call(uintptr(k), uintptr(unsafe.Pointer(n)), 0, uintptr(unsafe.Pointer(&kind)), uintptr(data), uintptr(unsafe.Pointer(size))); r != 0 {
		return kind, syscall.Errno(r)
	}
	return kind, nil
}
