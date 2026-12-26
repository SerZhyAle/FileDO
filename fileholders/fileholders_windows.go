//go:build windows

// Package fileholders asks the Windows Restart Manager which programs hold
// files. "filedo holders", "filedo wait", the lock retry and "vd run" share it,
// and the filedoserv service answers "holders" with it (FILEDO-1045, -1038).
//
// Restart Manager registers files only: it answers a folder with "access
// denied", and one refused file spoils the answer for its whole batch. It does
// not see a program whose current folder is a target, or a folder handle.
package fileholders

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"

	"filedo/procinfo"
)

const (
	cchMaxAppName = 255
	cchMaxSvcName = 63
	cchSessionKey = 32

	// batchSize files go into one Restart Manager session (1000 took 1.07 s).
	batchSize = 1000

	// firstHolders is the room for programs the first question brings.
	firstHolders = 16
)

type uniqueProcess struct {
	ProcessID        uint32
	ProcessStartTime windows.Filetime
}

type processInfo struct {
	Process          uniqueProcess
	AppName          [cchMaxAppName + 1]uint16
	ServiceShortName [cchMaxSvcName + 1]uint16
	ApplicationType  uint32
	AppStatus        uint32
	TSSessionID      uint32
	Restartable      int32
}

var (
	modRstrtMgr             = windows.NewLazySystemDLL("rstrtmgr.dll")
	procRmStartSession      = modRstrtMgr.NewProc("RmStartSession")
	procRmRegisterResources = modRstrtMgr.NewProc("RmRegisterResources")
	procRmGetList           = modRstrtMgr.NewProc("RmGetList")
	procRmEndSession        = modRstrtMgr.NewProc("RmEndSession")
	getRmList               = procRmGetList.Call // replaced by the tests
)

// Find asks one Restart Manager session who holds any of the files. An error
// means the lookup was not answered: it never means that nobody holds them.
// The calling process is left out.
func Find(files ...string) ([]Holder, error) {
	raw, err := list(files)
	if err != nil {
		return nil, err
	}
	return describe(raw, windows.GetCurrentProcessId(), map[uint32]bool{}), nil
}

// FindAll asks about any number of files. A batch Windows refuses is halved
// until the refused files are alone; they come back in refused. An error means
// the lookup as a whole could not be made.
func FindAll(files []string) (holders []Holder, refused []string, err error) {
	return findAll(files, windows.GetCurrentProcessId(), list)
}

func findAll(files []string, self uint32, ask func([]string) ([]processInfo, error)) (holders []Holder, refused []string, err error) {
	seen := map[uint32]bool{}
	var walk func([]string) error
	walk = func(batch []string) error {
		raw, aerr := ask(batch)
		if aerr == nil {
			holders = append(holders, describe(raw, self, seen)...)
			return nil
		}
		if !errors.Is(aerr, windows.ERROR_ACCESS_DENIED) {
			return aerr
		}
		if len(batch) == 1 {
			refused = append(refused, batch[0])
			return nil
		}
		half := len(batch) / 2
		if werr := walk(batch[:half]); werr != nil {
			return werr
		}
		return walk(batch[half:])
	}
	for start := 0; start < len(files); start += batchSize {
		if werr := walk(files[start:min(start+batchSize, len(files))]); werr != nil {
			return holders, refused, werr
		}
	}
	return holders, refused, nil
}

func rmError(call string, code uintptr) error {
	return fmt.Errorf("Restart Manager %s: %w", call, windows.Errno(code))
}

func list(files []string) ([]processInfo, error) {
	if len(files) == 0 {
		return nil, nil
	}
	if err := modRstrtMgr.Load(); err != nil {
		return nil, fmt.Errorf("Restart Manager is not available: %w", err)
	}
	names := make([]*uint16, len(files))
	for i, f := range files {
		p, err := windows.UTF16PtrFromString(f)
		if err != nil {
			return nil, err
		}
		names[i] = p
	}

	var session uint32
	var key [cchSessionKey + 1]uint16
	if r, _, _ := procRmStartSession.Call(uintptr(unsafe.Pointer(&session)), 0, uintptr(unsafe.Pointer(&key[0]))); r != 0 {
		return nil, rmError("start", r)
	}
	defer procRmEndSession.Call(uintptr(session))

	if r, _, _ := procRmRegisterResources.Call(uintptr(session), uintptr(len(names)),
		uintptr(unsafe.Pointer(&names[0])), 0, 0, 0, 0); r != 0 {
		return nil, rmError("register", r)
	}

	// Each question makes Windows look through every open handle of the PC (0.7 s
	// with 4.7 million of them), so the first one brings room for the usual answer.
	infos := make([]processInfo, firstHolders)
	for attempt := 0; attempt < 3; attempt++ {
		var needed, reboot uint32
		count := uint32(len(infos))
		r, _, _ := getRmList(uintptr(session), uintptr(unsafe.Pointer(&needed)),
			uintptr(unsafe.Pointer(&count)), uintptr(unsafe.Pointer(&infos[0])), uintptr(unsafe.Pointer(&reboot)))
		switch {
		case r == 0:
			return infos[:min(int(count), len(infos))], nil
		case r == uintptr(windows.ERROR_MORE_DATA) && needed > 0:
			infos = make([]processInfo, needed+4)
		default:
			return nil, rmError("list", r)
		}
	}
	return nil, errors.New("Restart Manager: the list of holders kept growing")
}

// describe turns the raw rows into holders, leaving out self and every process
// already in seen.
func describe(raw []processInfo, self uint32, seen map[uint32]bool) []Holder {
	var out []Holder
	for i := range raw {
		info := &raw[i]
		pid := info.Process.ProcessID
		if pid == 0 || pid == self || seen[pid] {
			continue
		}
		seen[pid] = true
		h := Holder{
			PID:     pid,
			Name:    strings.TrimSpace(windows.UTF16ToString(info.AppName[:])),
			Service: strings.TrimSpace(windows.UTF16ToString(info.ServiceShortName[:])),
			Session: procinfo.SessionID(pid),
		}
		if p, err := procinfo.Open(pid); err == nil {
			h.Path = p.Path()
			p.Close()
		}
		if h.Name == "" && h.Path != "" {
			h.Name = filepath.Base(h.Path)
		}
		if h.Name == "" {
			h.Name = "unknown"
		}
		out = append(out, h)
	}
	return out
}
