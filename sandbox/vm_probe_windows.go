//go:build windows

package sandbox

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows/registry"
)

const (
	// EnvVMDisable forces the Windows Sandbox VM probe to fail closed when set
	// to a truthy value ("1", "true", "yes", "on").
	EnvVMDisable = "FILEDO_SANDBOX_VM_DISABLE"

	cbsPackagesRegPath          = `SOFTWARE\Microsoft\Windows\CurrentVersion\Component Based Servicing\Packages`
	cbsDisposableClientVMPrefix = "containers-disposableclientvm-"
	cbsStateInstalled           = uint64(112) // 0x70 CBS_PACKAGE_INSTALLED

	servicesRegPrefix    = `SYSTEM\CurrentControlSet\Services\`
	serviceStartDisabled = uint64(4) // SERVICE_DISABLED
)

var vmRequiredServices = []string{"cmservice", "vmcompute"}

// VMProbeResult describes whether the disposable Windows Sandbox VM tier is
// usable on the current host.
type VMProbeResult struct {
	Available bool   `json:"available"`
	WSBPath   string `json:"wsbPath,omitempty"`
	Reason    string `json:"reason,omitempty"`
}

// vmProbeOverride is an injectable package-level test hook for deterministic
// availability tests without modifying host OS features.
var vmProbeOverride func() (VMProbeResult, error)

type vmProbeDeps struct {
	getenv       func(string) string
	lookPath     func(string) (string, error)
	lstatFile    func(string) error
	checkCBS     func() (bool, error)
	checkService func(name string) (startType uint64, exists bool, err error)
}

func defaultVMProbeDeps() vmProbeDeps {
	return vmProbeDeps{
		getenv:   os.Getenv,
		lookPath: exec.LookPath,
		lstatFile: func(path string) error {
			// WindowsApps\wsb.exe is a 0-byte App Execution Alias reparse point,
			// so check Lstat and !IsDir rather than Stat or Mode().IsRegular().
			info, err := os.Lstat(path)
			if err != nil {
				return err
			}
			if info.IsDir() {
				return fmt.Errorf("%s is a directory", path)
			}
			return nil
		},
		checkCBS:     defaultCheckCBSDisposableClientVM,
		checkService: defaultCheckServiceStartType,
	}
}

// ProbeVMAvailability reports whether headless Windows Sandbox execution is
// ready on this host without launching a VM. When unavailable, the returned
// error wraps ErrTierUnavailable and describes the reason.
func ProbeVMAvailability() (VMProbeResult, error) {
	if vmProbeOverride != nil {
		return vmProbeOverride()
	}
	return probeVMAvailabilityWith(defaultVMProbeDeps())
}

// CheckVMAvailable fails closed with ErrTierUnavailable when headless Windows
// Sandbox execution cannot run on this host.
func CheckVMAvailable() error {
	_, err := ProbeVMAvailability()
	return err
}

// ResolveWSBPath locates wsb.exe on PATH or under
// %LOCALAPPDATA%\Microsoft\WindowsApps\wsb.exe without launching it.
func ResolveWSBPath() (string, error) {
	return resolveWSBPathWith(defaultVMProbeDeps())
}

func probeVMAvailabilityWith(deps vmProbeDeps) (VMProbeResult, error) {
	if isVMDisabledByEnv(deps.getenv(EnvVMDisable)) {
		reason := "disabled by " + EnvVMDisable
		return VMProbeResult{Available: false, Reason: reason}, fmt.Errorf("%w: %s", ErrTierUnavailable, reason)
	}

	wsbPath, err := resolveWSBPathWith(deps)
	if err != nil {
		return VMProbeResult{Available: false, Reason: err.Error()}, err
	}

	installed, err := deps.checkCBS()
	if err != nil {
		reason := fmt.Sprintf("failed to query Windows Sandbox feature state: %v", err)
		return VMProbeResult{Available: false, Reason: reason}, fmt.Errorf("%w: %s", ErrTierUnavailable, reason)
	}
	if !installed {
		reason := "Windows Sandbox feature (Containers-DisposableClientVM) is not installed"
		return VMProbeResult{Available: false, Reason: reason}, fmt.Errorf("%w: %s", ErrTierUnavailable, reason)
	}

	for _, svc := range vmRequiredServices {
		startType, exists, serr := deps.checkService(svc)
		if serr != nil {
			reason := fmt.Sprintf("failed to query Windows Sandbox service %s: %v", svc, serr)
			return VMProbeResult{Available: false, Reason: reason}, fmt.Errorf("%w: %s", ErrTierUnavailable, reason)
		}
		if !exists {
			reason := fmt.Sprintf("Windows Sandbox service %s is not installed", svc)
			return VMProbeResult{Available: false, Reason: reason}, fmt.Errorf("%w: %s", ErrTierUnavailable, reason)
		}
		if startType == serviceStartDisabled {
			reason := fmt.Sprintf("Windows Sandbox service %s is disabled", svc)
			return VMProbeResult{Available: false, Reason: reason}, fmt.Errorf("%w: %s", ErrTierUnavailable, reason)
		}
	}

	return VMProbeResult{Available: true, WSBPath: wsbPath}, nil
}

func resolveWSBPathWith(deps vmProbeDeps) (string, error) {
	if p, err := deps.lookPath("wsb.exe"); err == nil && strings.TrimSpace(p) != "" {
		return p, nil
	}
	if localAppData := strings.TrimSpace(deps.getenv("LOCALAPPDATA")); localAppData != "" {
		candidate := filepath.Join(localAppData, "Microsoft", "WindowsApps", "wsb.exe")
		if err := deps.lstatFile(candidate); err == nil {
			return candidate, nil
		}
	}
	return "", fmt.Errorf(`%w: wsb.exe not found on PATH or in %%LOCALAPPDATA%%\Microsoft\WindowsApps`, ErrTierUnavailable)
}

func isVMDisabledByEnv(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func defaultCheckCBSDisposableClientVM() (bool, error) {
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, cbsPackagesRegPath, registry.ENUMERATE_SUB_KEYS|registry.QUERY_VALUE)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	defer key.Close()

	names, err := key.ReadSubKeyNames(-1)
	if err != nil {
		return false, err
	}
	for _, name := range names {
		if !strings.HasPrefix(strings.ToLower(name), cbsDisposableClientVMPrefix) {
			continue
		}
		state, ok, serr := readCBSState(key, name)
		if serr != nil {
			return false, serr
		}
		if ok && state == cbsStateInstalled {
			return true, nil
		}
	}
	return false, nil
}

func readCBSState(parent registry.Key, subkey string) (uint64, bool, error) {
	k, err := registry.OpenKey(parent, subkey, registry.QUERY_VALUE)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return 0, false, nil
		}
		return 0, false, err
	}
	defer k.Close()

	state, _, err := k.GetIntegerValue("CurrentState")
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return 0, false, nil
		}
		return 0, false, err
	}
	return state, true, nil
}

func defaultCheckServiceStartType(name string) (uint64, bool, error) {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, servicesRegPrefix+name, registry.QUERY_VALUE)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return 0, false, nil
		}
		return 0, false, err
	}
	defer k.Close()

	startType, _, err := k.GetIntegerValue("Start")
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return 0, false, nil
		}
		return 0, false, err
	}
	return startType, true, nil
}
