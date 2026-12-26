//go:build windows

package procinfo

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Module is one image loaded in a process.
type Module struct {
	Name string
	Path string
}

// moduleTries bounds the reading of a module list that changes while it is read.
const moduleTries = 5

// Modules lists the images loaded in the process, the program itself first, a
// 32-bit process's both kinds included. A refusal or a gone process is the
// Windows error itself; an empty list is never an answer (FILEDO-1456).
func Modules(pid uint32) ([]Module, error) {
	process, err := windows.OpenProcess(windows.PROCESS_QUERY_INFORMATION|windows.PROCESS_VM_READ, false, pid)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(process)

	handles, err := moduleHandles(process)
	if err != nil {
		return nil, err
	}
	var wow64 bool
	if err := windows.IsWow64Process(process, &wow64); err != nil {
		return nil, err
	}
	var windowsDir string
	if wow64 {
		if windowsDir, err = windows.GetSystemWindowsDirectory(); err != nil {
			return nil, err
		}
	}
	name := make([]uint16, 32768) // the longest path Windows knows
	modules := make([]Module, 0, len(handles))
	for _, handle := range handles {
		if err := windows.GetModuleFileNameEx(process, handle, &name[0], uint32(len(name))); err != nil {
			if errors.Is(err, windows.ERROR_INVALID_HANDLE) {
				continue // unloaded since the list was taken
			}
			return nil, err
		}
		path := modulePath(windows.UTF16ToString(name))
		// A 32-bit module sits below 4 GiB; wow64.dll and its ntdll do not.
		if wow64 && uint64(handle) < 1<<32 {
			path = wowPath(path, windowsDir)
		}
		modules = append(modules, Module{Name: path[strings.LastIndexByte(path, '\\')+1:], Path: path})
	}
	if len(modules) == 0 {
		return nil, fmt.Errorf("Windows named no module of process %d", pid)
	}
	return modules, nil
}

func moduleHandles(process windows.Handle) ([]windows.Handle, error) {
	handles := make([]windows.Handle, 256)
	var last error
	for try := 0; try < moduleTries; try++ {
		size := uint32(unsafe.Sizeof(handles[0]))
		var needed uint32
		err := windows.EnumProcessModulesEx(process, &handles[0], uint32(len(handles))*size, &needed, windows.LIST_MODULES_ALL)
		if err != nil {
			last = err
			// A process that is loading or unloading answers "partial copy".
			if errors.Is(err, windows.ERROR_PARTIAL_COPY) {
				continue
			}
			return nil, err
		}
		if n := int(needed / size); n <= len(handles) {
			return handles[:n], nil
		} else {
			handles = make([]windows.Handle, n+32)
		}
	}
	if last == nil {
		last = errors.New("the module list kept growing while it was read")
	}
	return nil, last
}

// wowPath gives the file behind a System32 path of a 32-bit process. Its loader
// keeps the name the process itself sees, which Windows redirects to SysWOW64; a
// folder under System32 that is not redirected has no file there and stays.
func wowPath(path, windowsDir string) string {
	system32 := strings.TrimRight(windowsDir, `\`) + `\System32\`
	if len(path) <= len(system32) || !strings.EqualFold(path[:len(system32)], system32) {
		return path
	}
	real := strings.TrimRight(windowsDir, `\`) + `\SysWOW64\` + path[len(system32):]
	if _, err := os.Stat(real); err != nil {
		return path
	}
	return real
}

// modulePath turns the two kernel spellings Windows gives for a few early system
// modules into ordinary paths.
func modulePath(path string) string {
	if rest, ok := strings.CutPrefix(path, `\??\`); ok {
		return rest
	}
	const root = `\SystemRoot\`
	if len(path) > len(root) && strings.EqualFold(path[:len(root)], root) {
		if windowsDir, err := windows.GetSystemWindowsDirectory(); err == nil {
			return strings.TrimRight(windowsDir, `\`) + `\` + path[len(root):]
		}
	}
	return path
}
