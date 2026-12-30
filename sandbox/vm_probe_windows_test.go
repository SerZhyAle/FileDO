//go:build windows

package sandbox

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func healthyVMProbeDeps(wsbPath string) vmProbeDeps {
	return vmProbeDeps{
		getenv:   func(string) string { return "" },
		lookPath: func(name string) (string, error) { return wsbPath, nil },
		lstatFile: func(path string) error {
			return nil
		},
		checkCBS: func() (bool, error) {
			return true, nil
		},
		checkService: func(name string) (uint64, bool, error) {
			return 3, true, nil
		},
	}
}

func TestVMProbe_AvailableViaLookPath(t *testing.T) {
	want := `C:\Windows\System32\wsb.exe`
	res, err := probeVMAvailabilityWith(healthyVMProbeDeps(want))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.Available || res.WSBPath != want || res.Reason != "" {
		t.Fatalf("unexpected probe result: %+v", res)
	}
}

func TestVMProbe_AvailableViaLocalAppDataFallback(t *testing.T) {
	localAppData := `C:\Users\tester\AppData\Local`
	want := filepath.Join(localAppData, "Microsoft", "WindowsApps", "wsb.exe")
	deps := healthyVMProbeDeps("")
	deps.getenv = func(key string) string {
		if key == "LOCALAPPDATA" {
			return localAppData
		}
		return ""
	}
	deps.lookPath = func(string) (string, error) {
		return "", errors.New("not on PATH")
	}
	deps.lstatFile = func(path string) error {
		if !strings.EqualFold(path, want) {
			return errors.New("unexpected path: " + path)
		}
		return nil
	}

	res, err := probeVMAvailabilityWith(deps)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.Available || !strings.EqualFold(res.WSBPath, want) {
		t.Fatalf("unexpected probe result: %+v (want %s)", res, want)
	}
}

func TestVMProbe_DisabledByEnv(t *testing.T) {
	for _, val := range []string{"1", "true", "TRUE", "yes", "on"} {
		deps := healthyVMProbeDeps(`C:\wsb.exe`)
		deps.getenv = func(key string) string {
			if key == EnvVMDisable {
				return val
			}
			return ""
		}
		res, err := probeVMAvailabilityWith(deps)
		if !errors.Is(err, ErrTierUnavailable) {
			t.Fatalf("%s=%q: err = %v, want ErrTierUnavailable", EnvVMDisable, val, err)
		}
		if res.Available || !strings.Contains(res.Reason, EnvVMDisable) {
			t.Fatalf("%s=%q: unexpected result %+v", EnvVMDisable, val, res)
		}
	}

	// Verify exported CheckVMAvailable honors the real environment variable.
	t.Setenv(EnvVMDisable, "1")
	saved := vmProbeOverride
	vmProbeOverride = nil
	t.Cleanup(func() { vmProbeOverride = saved })
	if err := CheckVMAvailable(); !errors.Is(err, ErrTierUnavailable) {
		t.Fatalf("CheckVMAvailable with %s=1 err = %v, want ErrTierUnavailable", EnvVMDisable, err)
	}
}

func TestVMProbe_UnavailableConditions(t *testing.T) {
	cases := []struct {
		name       string
		mutate     func(*vmProbeDeps)
		wantSubstr string
	}{
		{
			name: "missing wsb.exe",
			mutate: func(d *vmProbeDeps) {
				d.lookPath = func(string) (string, error) { return "", errors.New("not found") }
				d.lstatFile = func(string) error { return errors.New("not found") }
			},
			wantSubstr: "wsb.exe",
		},
		{
			name: "CBS feature not installed",
			mutate: func(d *vmProbeDeps) {
				d.checkCBS = func() (bool, error) { return false, nil }
			},
			wantSubstr: "Containers-DisposableClientVM",
		},
		{
			name: "CBS query error",
			mutate: func(d *vmProbeDeps) {
				d.checkCBS = func() (bool, error) { return false, errors.New("access denied") }
			},
			wantSubstr: "access denied",
		},
		{
			name: "cmservice missing",
			mutate: func(d *vmProbeDeps) {
				d.checkService = func(name string) (uint64, bool, error) {
					if name == "cmservice" {
						return 0, false, nil
					}
					return 3, true, nil
				}
			},
			wantSubstr: "cmservice",
		},
		{
			name: "cmservice disabled",
			mutate: func(d *vmProbeDeps) {
				d.checkService = func(name string) (uint64, bool, error) {
					if name == "cmservice" {
						return serviceStartDisabled, true, nil
					}
					return 3, true, nil
				}
			},
			wantSubstr: "cmservice",
		},
		{
			name: "vmcompute missing",
			mutate: func(d *vmProbeDeps) {
				d.checkService = func(name string) (uint64, bool, error) {
					if name == "vmcompute" {
						return 0, false, nil
					}
					return 3, true, nil
				}
			},
			wantSubstr: "vmcompute",
		},
		{
			name: "vmcompute disabled",
			mutate: func(d *vmProbeDeps) {
				d.checkService = func(name string) (uint64, bool, error) {
					if name == "vmcompute" {
						return serviceStartDisabled, true, nil
					}
					return 3, true, nil
				}
			},
			wantSubstr: "vmcompute",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			deps := healthyVMProbeDeps(`C:\wsb.exe`)
			tc.mutate(&deps)
			res, err := probeVMAvailabilityWith(deps)
			if !errors.Is(err, ErrTierUnavailable) {
				t.Fatalf("err = %v, want ErrTierUnavailable", err)
			}
			if res.Available {
				t.Fatalf("expected Available=false, got %+v", res)
			}
			if !strings.Contains(err.Error(), tc.wantSubstr) {
				t.Fatalf("err %q does not mention %q", err.Error(), tc.wantSubstr)
			}
		})
	}
}

func TestVMProbe_OverrideHook(t *testing.T) {
	saved := vmProbeOverride
	t.Cleanup(func() { vmProbeOverride = saved })

	vmProbeOverride = func() (VMProbeResult, error) {
		return VMProbeResult{Available: false, Reason: "forced off"}, errors.Join(ErrTierUnavailable, errors.New("forced off"))
	}
	res, err := ProbeVMAvailability()
	if !errors.Is(err, ErrTierUnavailable) || res.Available {
		t.Fatalf("override unavailable failed: res=%+v err=%v", res, err)
	}
	if err := CheckVMAvailable(); !errors.Is(err, ErrTierUnavailable) {
		t.Fatalf("CheckVMAvailable override unavailable err = %v", err)
	}

	vmProbeOverride = func() (VMProbeResult, error) {
		return VMProbeResult{Available: true, WSBPath: `C:\fake\wsb.exe`}, nil
	}
	res, err = ProbeVMAvailability()
	if err != nil || !res.Available || res.WSBPath != `C:\fake\wsb.exe` {
		t.Fatalf("override available failed: res=%+v err=%v", res, err)
	}
	if err := CheckVMAvailable(); err != nil {
		t.Fatalf("CheckVMAvailable override available err = %v", err)
	}
}
