//go:build windows

package fileident

import (
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	msiDLL            = windows.NewLazySystemDLL("msi.dll")
	msiCloseHandle    = msiDLL.NewProc("MsiCloseHandle")
	msiOpenDatabase   = msiDLL.NewProc("MsiOpenDatabaseW")
	msiOpenView       = msiDLL.NewProc("MsiDatabaseOpenViewW")
	msiViewExecute    = msiDLL.NewProc("MsiViewExecute")
	msiViewFetch      = msiDLL.NewProc("MsiViewFetch")
	msiRecordString   = msiDLL.NewProc("MsiRecordGetStringW")
	msiGetSummary     = msiDLL.NewProc("MsiGetSummaryInformationW")
	msiSummaryGetProp = msiDLL.NewProc("MsiSummaryInfoGetPropertyW")
)

func msiCall(p *windows.LazyProc, args ...uintptr) error {
	if err := p.Find(); err != nil {
		return err
	}
	if r, _, _ := p.Call(args...); r != 0 {
		return syscall.Errno(r)
	}
	return nil
}

// readMSI reads an installer database. Other compound files (old Office
// documents) do not open as one and get no binary block.
func readMSI(full string) *Binary {
	path, err := windows.UTF16PtrFromString(full)
	if err != nil {
		return nil
	}
	var db uint32
	// The second argument 0 is MSIDBOPEN_READONLY.
	if err := msiCall(msiOpenDatabase, uintptr(unsafe.Pointer(path)), 0, uintptr(unsafe.Pointer(&db))); err != nil {
		if !strings.EqualFold(filepath.Ext(full), ".msi") {
			return nil
		}
		b := &Binary{Kind: KindInstaller}
		b.fail("contents", "not readable as an installer database: "+reason(err))
		return b
	}
	b := &Binary{Kind: KindInstaller}
	version, err := msiProductVersion(db)
	_, _, _ = msiCloseHandle.Call(uintptr(db))
	if err != nil {
		b.fail("version", reason(err))
	}
	b.ProductVersion = version
	arch, err := msiArchitecture(path)
	if err != nil {
		b.fail("architecture", reason(err))
	}
	b.Architecture = arch
	return b
}

func msiProductVersion(db uint32) (string, error) {
	query, err := windows.UTF16PtrFromString("SELECT `Value` FROM `Property` WHERE `Property`='ProductVersion'")
	if err != nil {
		return "", err
	}
	var view, record uint32
	if err := msiCall(msiOpenView, uintptr(db), uintptr(unsafe.Pointer(query)), uintptr(unsafe.Pointer(&view))); err != nil {
		return "", err
	}
	defer msiCloseHandle.Call(uintptr(view))
	if err := msiCall(msiViewExecute, uintptr(view), 0); err != nil {
		return "", err
	}
	if err := msiCall(msiViewFetch, uintptr(view), uintptr(unsafe.Pointer(&record))); err != nil {
		return "", err
	}
	defer msiCloseHandle.Call(uintptr(record))
	buf := make([]uint16, 256)
	n := uint32(len(buf))
	if err := msiCall(msiRecordString, uintptr(record), 1, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&n))); err != nil {
		return "", err
	}
	return windows.UTF16ToString(buf), nil
}

// msiArchitecture reads the platform of the summary "Template" property.
func msiArchitecture(path *uint16) (string, error) {
	const template = 7
	var summary, dataType uint32
	var number int32
	if err := msiCall(msiGetSummary, 0, uintptr(unsafe.Pointer(path)), 0, uintptr(unsafe.Pointer(&summary))); err != nil {
		return "", err
	}
	defer msiCloseHandle.Call(uintptr(summary))
	buf := make([]uint16, 512)
	n := uint32(len(buf))
	if err := msiCall(msiSummaryGetProp, uintptr(summary), template, uintptr(unsafe.Pointer(&dataType)),
		uintptr(unsafe.Pointer(&number)), 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&n))); err != nil {
		return "", err
	}
	platform, _, _ := strings.Cut(windows.UTF16ToString(buf), ";")
	switch strings.ToLower(strings.TrimSpace(platform)) {
	case "", "intel":
		return "x86", nil
	case "x64", "amd64":
		return "x64", nil
	case "arm64":
		return "ARM64", nil
	case "arm":
		return "ARM", nil
	case "intel64":
		return "Itanium", nil
	}
	return platform, nil
}
