package main

import (
	"errors"
	"fmt"
	"net"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The Windows calls behind `filedo power` (FILEDO-1906). Each is a variable, so a
// test answers in its place: a test must never turn a computer off.

const (
	powerShutdownForceOthers = 0x1    // SHUTDOWN_FORCE_OTHERS
	powerShutdownForceSelf   = 0x2    // SHUTDOWN_FORCE_SELF
	powerShutdownRestart     = 0x4    // SHUTDOWN_RESTART
	powerShutdownPowerOff    = 0x8    // SHUTDOWN_POWEROFF
	powerShutdownRestartApps = 0x80   // SHUTDOWN_RESTARTAPPS
	powerShutdownARSO        = 0x2000 // SHUTDOWN_ARSO
	powerShutdownReason      = 0x80000000

	errnoNoShutdownInProgress = syscall.Errno(1116) // ERROR_NO_SHUTDOWN_IN_PROGRESS
	errnoShutdownInProgress   = syscall.Errno(1115) // ERROR_SHUTDOWN_IN_PROGRESS
	errnoShutdownScheduled    = syscall.Errno(1190) // ERROR_SHUTDOWN_IS_SCHEDULED
	errnoShutdownUsersLogged  = syscall.Errno(1191) // ERROR_SHUTDOWN_USERS_LOGGED_ON

	powerCancelEventName = `Global\FileDO.PowerCancel`
)

var (
	powerAdvapi32 = windows.NewLazySystemDLL("advapi32.dll")
	powerPowrprof = windows.NewLazySystemDLL("powrprof.dll")
	powerKernel32 = windows.NewLazySystemDLL("kernel32.dll")
	powerUser32   = windows.NewLazySystemDLL("user32.dll")
	powerWtsapi32 = windows.NewLazySystemDLL("wtsapi32.dll")

	procInitiateShutdownW           = powerAdvapi32.NewProc("InitiateShutdownW")
	procAbortSystemShutdownW        = powerAdvapi32.NewProc("AbortSystemShutdownW")
	procSetSuspendState             = powerPowrprof.NewProc("SetSuspendState")
	procGetPwrCapabilities          = powerPowrprof.NewProc("GetPwrCapabilities")
	procPowerGetActiveScheme        = powerPowrprof.NewProc("PowerGetActiveScheme")
	procPowerReadACValueIndex       = powerPowrprof.NewProc("PowerReadACValueIndex")
	procPowerReadDCValueIndex       = powerPowrprof.NewProc("PowerReadDCValueIndex")
	procPowerTickCount64            = powerKernel32.NewProc("GetTickCount64")
	procPowerUnbiasedTime           = powerKernel32.NewProc("QueryUnbiasedInterruptTime")
	procPowerSystemPowerStatus      = powerKernel32.NewProc("GetSystemPowerStatus")
	procPowerSetThreadExecution     = powerKernel32.NewProc("SetThreadExecutionState")
	procPowerCreateWaitableTimer    = powerKernel32.NewProc("CreateWaitableTimerW")
	procPowerSetWaitableTimer       = powerKernel32.NewProc("SetWaitableTimer")
	procPowerSendMessageTimeout     = powerUser32.NewProc("SendMessageTimeoutW")
	procPowerMouseEvent             = powerUser32.NewProc("mouse_event")
	procWTSSendMessage              = powerWtsapi32.NewProc("WTSSendMessageW")
	procWTSQuerySession             = powerWtsapi32.NewProc("WTSQuerySessionInformationW")
	powerGUIDSleepSubgroup          = windows.GUID{Data1: 0x238C9FA8, Data2: 0x0AAD, Data3: 0x41ED, Data4: [8]byte{0x83, 0xF4, 0x97, 0xBE, 0x24, 0x2C, 0x8F, 0x20}}
	powerGUIDAllowWakeTimersSetting = windows.GUID{Data1: 0xBD3B718A, Data2: 0x0680, Data3: 0x4D9D, Data4: [8]byte{0x8A, 0xB2, 0xE1, 0xD2, 0xB4, 0xAC, 0x80, 0x6D}}
)

// The values of powerCaps.WakeTimers.
const (
	powerTimersAllowed = "allowed"
	powerTimersBlocked = "blocked"
	powerTimersUnknown = "unknown"
)

// powerCaps is what this computer can do.
type powerCaps struct {
	Sleep         bool // S1, S2 or S3
	Hibernate     bool // S4 with its file
	ModernStandby bool // low-power idle in place of S3
	WakeTimers    string
}

// powerEnablePrivilege turns on the right Windows wants for a power change. A
// failure is left to the call that follows: it names the reason better.
func powerEnablePrivilege() {
	name, err := windows.UTF16PtrFromString("SeShutdownPrivilege")
	if err != nil {
		return
	}
	var tok windows.Token
	if windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ADJUST_PRIVILEGES|windows.TOKEN_QUERY, &tok) != nil {
		return
	}
	defer tok.Close()
	tp := windows.Tokenprivileges{PrivilegeCount: 1}
	if windows.LookupPrivilegeValue(nil, name, &tp.Privileges[0].Luid) != nil {
		return
	}
	tp.Privileges[0].Attributes = windows.SE_PRIVILEGE_ENABLED
	_ = windows.AdjustTokenPrivileges(tok, false, &tp, 0, nil, nil)
}

// powerInitiateShutdown hands a shutdown or restart to Windows, which keeps the
// waiting time itself and shows message on the screen. After such a waiting time
// Windows closes programs by force whatever the flags say, so only --force gives one.
var powerInitiateShutdown = func(message string, graceSeconds, flags uint32) error {
	powerEnablePrivilege()
	msg, err := windows.UTF16PtrFromString(message)
	if err != nil {
		return err
	}
	r, _, _ := procInitiateShutdownW.Call(0, uintptr(unsafe.Pointer(msg)), uintptr(graceSeconds), uintptr(flags), powerShutdownReason)
	if r != 0 {
		return syscall.Errno(r)
	}
	return nil
}

// powerAbortShutdown stops a waiting shutdown; false when none was waiting.
var powerAbortShutdown = func() (bool, error) {
	powerEnablePrivilege()
	r, _, err := procAbortSystemShutdownW.Call(0)
	if r != 0 {
		return true, nil
	}
	if errors.Is(err, errnoNoShutdownInProgress) {
		return false, nil
	}
	return false, err
}

// powerSuspend puts the computer to sleep or hibernates it and returns after it
// woke. Wake events stay on.
var powerSuspend = func(hibernate bool) error {
	powerEnablePrivilege()
	var h uintptr
	if hibernate {
		h = 1
	}
	r, _, err := procSetSuspendState.Call(h, 0, 0)
	if r&0xFF == 0 {
		return err
	}
	return nil
}

// powerClocks reads the time since start with and without the time asleep; the
// difference between two readings is how long the computer slept.
var powerClocks = func() (withSleep, awake time.Duration) {
	t, _, _ := procPowerTickCount64.Call()
	var u uint64
	procPowerUnbiasedTime.Call(uintptr(unsafe.Pointer(&u)))
	return time.Duration(t) * time.Millisecond, time.Duration(u) * 100
}

var powerReadCaps = func() (powerCaps, error) {
	// SYSTEM_POWER_CAPABILITIES: one byte per flag; the structure takes 76 bytes.
	var b [96]byte
	r, _, err := procGetPwrCapabilities.Call(uintptr(unsafe.Pointer(&b[0])))
	if r&0xFF == 0 {
		return powerCaps{}, fmt.Errorf("Windows did not say what power states this computer has: %w", err)
	}
	c := powerCaps{
		Sleep:         b[3] != 0 || b[4] != 0 || b[5] != 0,
		Hibernate:     b[6] != 0 && b[8] != 0,
		ModernStandby: b[20] != 0,
	}
	c.WakeTimers = powerWakeTimersState(b[19] != 0)
	return c, nil
}

// powerWakeTimersState reads the "Allow wake timers" setting of the active power
// plan. "Important wake timers only" does not let a program's timer through.
func powerWakeTimersState(clockCanWake bool) string {
	if !clockCanWake {
		return powerTimersBlocked
	}
	var scheme *windows.GUID
	if r, _, _ := procPowerGetActiveScheme.Call(0, uintptr(unsafe.Pointer(&scheme))); r != 0 || scheme == nil {
		return powerTimersUnknown
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(scheme)))
	read := procPowerReadACValueIndex
	var st [12]byte // SYSTEM_POWER_STATUS; byte 0 is ACLineStatus
	if r, _, _ := procPowerSystemPowerStatus.Call(uintptr(unsafe.Pointer(&st[0]))); r != 0 && st[0] == 0 {
		read = procPowerReadDCValueIndex
	}
	var v uint32
	if r, _, _ := read.Call(0, uintptr(unsafe.Pointer(scheme)), uintptr(unsafe.Pointer(&powerGUIDSleepSubgroup)),
		uintptr(unsafe.Pointer(&powerGUIDAllowWakeTimersSetting)), uintptr(unsafe.Pointer(&v))); r != 0 {
		return powerTimersUnknown
	}
	if v == 1 {
		return powerTimersAllowed
	}
	return powerTimersBlocked
}

// powerArmWakeTimer sets a timer that wakes the computer at the given time. It
// lives as long as this process holds it.
var powerArmWakeTimer = func(at time.Time) (release func(), err error) {
	h, _, cerr := procPowerCreateWaitableTimer.Call(0, 1, 0)
	if h == 0 {
		return nil, cerr
	}
	release = func() { _ = windows.CloseHandle(windows.Handle(h)) }
	// An absolute time: a relative one does not count the time asleep.
	ft := windows.NsecToFiletime(at.UnixNano())
	due := int64(ft.HighDateTime)<<32 | int64(ft.LowDateTime)
	r, _, serr := procPowerSetWaitableTimer.Call(h, uintptr(unsafe.Pointer(&due)), 0, 0, 0, 1)
	if r == 0 || errors.Is(serr, windows.ERROR_NOT_SUPPORTED) {
		release()
		return nil, serr
	}
	return release, nil
}

// powerInUserSession is false in session 0 - a service or an SSH session - which
// has no screen of its own.
var powerInUserSession = func() bool {
	var session uint32
	return windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &session) != nil || session != 0
}

var powerSetScreen = func(on bool) error {
	const (
		hwndBroadcast   = 0xFFFF
		wmSysCommand    = 0x0112
		scMonitorPower  = 0xF170
		smtoAbortIfHung = 0x0002
	)
	state := uintptr(2)
	if on {
		const esDisplaySystem = 0x2 | 0x1 // ES_DISPLAY_REQUIRED | ES_SYSTEM_REQUIRED: resets the idle clocks once
		procPowerSetThreadExecution.Call(esDisplaySystem)
		// Recent Windows lights the screen for input only: one dot down and back.
		const mouseMove = 0x1
		procPowerMouseEvent.Call(mouseMove, 0, 1, 0, 0)
		procPowerMouseEvent.Call(mouseMove, 0, ^uintptr(0), 0, 0)
		state = ^uintptr(0)
	}
	var res uintptr
	r, _, err := procPowerSendMessageTimeout.Call(hwndBroadcast, wmSysCommand, scMonitorPower, state,
		smtoAbortIfHung, 2000, uintptr(unsafe.Pointer(&res)))
	if r == 0 && !on && !errors.Is(err, windows.ERROR_TIMEOUT) && !errors.Is(err, syscall.Errno(0)) {
		return err // a window that did not answer in time does not keep the screen lit
	}
	return nil
}

// powerNotify shows a message to everybody signed in and does not wait for an
// answer. The change goes on without it, so a failure is not reported.
var powerNotify = func(message string, seconds uint32) {
	title, terr := windows.UTF16FromString("FileDO")
	text, merr := windows.UTF16FromString(message)
	if terr != nil || merr != nil {
		return
	}
	var list *windows.WTS_SESSION_INFO
	var n uint32
	if windows.WTSEnumerateSessions(0, 0, 1, &list, &n) != nil {
		return
	}
	defer windows.WTSFreeMemory(uintptr(unsafe.Pointer(list)))
	const iconWarning = 0x30 // MB_OK | MB_ICONWARNING
	for _, s := range unsafe.Slice(list, n) {
		if s.State != windows.WTSActive {
			continue
		}
		var answer uint32
		procWTSSendMessage.Call(0, uintptr(s.SessionID), uintptr(unsafe.Pointer(&title[0])), uintptr(2*(len(title)-1)),
			uintptr(unsafe.Pointer(&text[0])), uintptr(2*(len(text)-1)), iconWarning, uintptr(seconds), uintptr(unsafe.Pointer(&answer)), 0)
	}
}

// powerOthersSignedIn reports whether somebody is signed in in a session other than
// this one, which is when Windows refuses an unforced shutdown. For a command that
// comes over SSH that is everybody at the screen, the same account included.
var powerOthersSignedIn = func() bool {
	var own uint32
	if windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &own) != nil {
		return false
	}
	var list *windows.WTS_SESSION_INFO
	var n uint32
	if windows.WTSEnumerateSessions(0, 0, 1, &list, &n) != nil {
		return false
	}
	defer windows.WTSFreeMemory(uintptr(unsafe.Pointer(list)))
	const wtsUserName = 5
	for _, s := range unsafe.Slice(list, n) {
		if s.SessionID == own {
			continue
		}
		var name *uint16
		var size uint32
		r, _, _ := procWTSQuerySession.Call(0, uintptr(s.SessionID), wtsUserName, uintptr(unsafe.Pointer(&name)), uintptr(unsafe.Pointer(&size)))
		if r == 0 || name == nil {
			continue
		}
		signedIn := *name != 0
		windows.WTSFreeMemory(uintptr(unsafe.Pointer(name)))
		if signedIn {
			return true
		}
	}
	return false
}

// powerOpenCancelEvent creates the event that `power cancel` sets for a wait of
// FileDO itself (Windows keeps the wait of a forced shutdown). One change waits at
// a time: an event that is there already is ERROR_ALREADY_EXISTS.
var powerOpenCancelEvent = func() (cancelled func(time.Duration) bool, closeFn func(), err error) {
	name, err := windows.UTF16PtrFromString(powerCancelEventName)
	if err != nil {
		return nil, nil, err
	}
	sid, err := currentUserSIDString()
	if err != nil {
		return nil, nil, err
	}
	// The same user without elevation must be able to cancel an elevated wait.
	sd, err := windows.SecurityDescriptorFromString("D:P(A;;GA;;;SY)(A;;GA;;;BA)(A;;GA;;;" + sid + ")")
	if err != nil {
		return nil, nil, err
	}
	sa := windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(sa))
	h, err := windows.CreateEvent(&sa, 1, 0, name)
	if err != nil {
		if h != 0 {
			_ = windows.CloseHandle(h)
		}
		return nil, nil, err
	}
	return func(d time.Duration) bool {
		ev, _ := windows.WaitForSingleObject(h, uint32(d.Milliseconds()))
		return ev == windows.WAIT_OBJECT_0
	}, func() { _ = windows.CloseHandle(h) }, nil
}

// powerSignalCancel stops a wait of FileDO; false when none is running.
var powerSignalCancel = func() (bool, error) {
	h, err := openPowerCancelEvent()
	if h == 0 || err != nil {
		return false, err
	}
	defer windows.CloseHandle(h)
	return true, windows.SetEvent(h)
}

// powerChangeWaits reports whether a wait of FileDO is running.
var powerChangeWaits = func() bool {
	h, err := openPowerCancelEvent()
	if h != 0 {
		_ = windows.CloseHandle(h)
	}
	return h != 0 || errors.Is(err, windows.ERROR_ACCESS_DENIED)
}

// openPowerCancelEvent answers 0 without an error when no wait is running.
func openPowerCancelEvent() (windows.Handle, error) {
	name, err := windows.UTF16PtrFromString(powerCancelEventName)
	if err != nil {
		return 0, err
	}
	h, err := windows.OpenEvent(windows.EVENT_MODIFY_STATE, false, name)
	if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
		return 0, nil
	}
	return h, err
}

// powerMagicPacket is the Wake-on-LAN packet: six bytes FF, then the address 16 times.
func powerMagicPacket(mac net.HardwareAddr) []byte {
	p := make([]byte, 0, 6+16*len(mac))
	for i := 0; i < 6; i++ {
		p = append(p, 0xFF)
	}
	for i := 0; i < 16; i++ {
		p = append(p, mac...)
	}
	return p
}

// powerSendWake sends the packet into every network this computer is in and
// returns their number. Nobody answers it: the caller checks with `wait` or `ping`.
var powerSendWake = func(mac net.HardwareAddr) (int, error) {
	packet := powerMagicPacket(mac)
	ifaces, err := net.Interfaces()
	if err != nil {
		return 0, err
	}
	sent := 0
	var lastErr error
	for _, it := range ifaces {
		if it.Flags&net.FlagUp == 0 || it.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := it.Addrs()
		for _, a := range addrs {
			n, ok := a.(*net.IPNet)
			if !ok || n.IP.To4() == nil {
				continue
			}
			conn, derr := net.DialUDP("udp4", &net.UDPAddr{IP: n.IP.To4()}, &net.UDPAddr{IP: powerBroadcastOf(n), Port: 9})
			if derr != nil {
				lastErr = derr
				continue
			}
			_, werr := conn.Write(packet)
			_ = conn.Close()
			if werr != nil {
				lastErr = werr
				continue
			}
			sent++
		}
	}
	if sent == 0 && lastErr != nil {
		return 0, lastErr
	}
	return sent, nil
}

// powerBroadcastOf is the broadcast address of an IPv4 network.
func powerBroadcastOf(n *net.IPNet) net.IP {
	ip, mask := n.IP.To4(), n.Mask
	if len(mask) == net.IPv6len {
		mask = mask[12:]
	}
	out := make(net.IP, net.IPv4len)
	for i := range out {
		out[i] = ip[i] | ^mask[i]
	}
	return out
}
