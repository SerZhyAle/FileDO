package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows/registry"
)

// exitErrorWith returns the *exec.ExitError of a real process that exits with code.
func exitErrorWith(t *testing.T, code int) error {
	t.Helper()
	err := exec.Command("cmd", "/c", fmt.Sprintf("exit %d", code)).Run()
	var ee *exec.ExitError
	if !errors.As(err, &ee) {
		t.Fatalf("exit %d: got %v, want an ExitError", code, err)
	}
	return err
}

// vmSwitchSeam points the owner's switch at a scratch key and, when set is true,
// writes the value there; the real HKCU\Software\FileDO is never touched.
func vmSwitchSeam(t *testing.T, set bool, value uint32) {
	t.Helper()
	key := fmt.Sprintf(`Software\FileDO\test-vm\%d-%d`, os.Getpid(), time.Now().UnixNano())
	old := vmSettingsKey
	vmSettingsKey = key
	t.Cleanup(func() {
		vmSettingsKey = old
		_ = registry.DeleteKey(registry.CURRENT_USER, key)
		_ = registry.DeleteKey(registry.CURRENT_USER, `Software\FileDO\test-vm`) // only while empty
	})
	if !set {
		return
	}
	k, _, err := registry.CreateKey(registry.CURRENT_USER, key, registry.SET_VALUE)
	if err != nil {
		t.Fatalf("create scratch key: %v", err)
	}
	defer k.Close()
	if err := k.SetDWordValue(vmSwitchValue, value); err != nil {
		t.Fatalf("write scratch value: %v", err)
	}
}

// vmNoScript replaces vmRunScript with one that fails the test when it is called.
func vmNoScript(t *testing.T) {
	t.Helper()
	old := vmRunScript
	vmRunScript = func(context.Context, string, time.Duration) (string, error) {
		t.Errorf("a Hyper-V script ran, but the owner's switch was off")
		return "", errors.New("must not run")
	}
	t.Cleanup(func() { vmRunScript = old })
}

func TestVMScriptsKeepTheNameOutOfTheSource(t *testing.T) {
	name := `x'; Remove-Item C:\ -Recurse; '`
	for label, script := range map[string]string{
		"list":   vmListScript(name, true),
		"start":  vmChangeScript("start", name),
		"stop":   vmChangeScript("stop", name),
		"nofilt": vmListScript("", false),
	} {
		if strings.Contains(script, "Remove-Item") || strings.Contains(script, name) {
			t.Errorf("%s script carries the guest name as source text", label)
		}
		if label != "nofilt" && !strings.Contains(script, "FromBase64String(") {
			t.Errorf("%s script does not take the name as an encoded literal", label)
		}
		if strings.Contains(script, "Get-VM -Name") || strings.Contains(script, "-TurnOff") || strings.Contains(script, "-Force") {
			t.Errorf("%s script uses a wildcard name or cuts power: %s", label, script)
		}
	}
	if !strings.Contains(vmListScript(name, true), "-ieq $n") {
		t.Errorf("the name is not matched with -ieq")
	}
	if !strings.Contains(vmChangeScript("stop", name), "Stop-VM -VM $v -Confirm:$false") {
		t.Errorf("stop is not the guest's own shutdown")
	}
}

func TestVMMapError(t *testing.T) {
	cases := []struct {
		script int
		code   int
		reason string
	}{
		{vmExitNoHyperV, 11, reasonNoHyperV},
		{vmExitPermission, 12, reasonPermission},
		{vmExitNoGuest, 11, "target-missing"},
		{vmExitAmbiguous, 10, reasonAmbiguous},
	}
	for _, c := range cases {
		err := vmMapError(exitErrorWith(t, c.script), "")
		if got := failureExitCode(err); got != c.code {
			t.Errorf("script exit %d: exit class %d, want %d", c.script, got, c.code)
		}
		if got := jsonRefusalReason(err); got != c.reason {
			t.Errorf("script exit %d: reason %q, want %q", c.script, got, c.reason)
		}
	}
	other := vmMapError(exitErrorWith(t, 1), "The operation failed.\r\nat line 4\r\n")
	if got := failureExitCode(other); got != 2 {
		t.Errorf("an unclassified PowerShell failure has exit class %d, want 2", got)
	}
	if !strings.Contains(other.Error(), "The operation failed.") || strings.Contains(other.Error(), "line 4") {
		t.Errorf("the error keeps the first line of the PowerShell text only, got %q", other)
	}
	if !errors.Is(vmMapError(errRunStopped, ""), errRunStopped) {
		t.Errorf("a stopped run is not passed through")
	}
}

func TestVMReadGuestsParsesTheAnswer(t *testing.T) {
	old := vmRunScript
	t.Cleanup(func() { vmRunScript = old })
	vmRunScript = func(_ context.Context, script string, _ time.Duration) (string, error) {
		if !strings.Contains(script, "Get-VM") {
			t.Errorf("the list script does not ask Get-VM")
		}
		return `[{"name":"STAGING","id":"1","state":"Running","uptimeSeconds":90,"memoryBytes":2147483648,` +
			`"processorCount":2,"generation":2,"addresses":["192.168.1.40"],"disks":null},` +
			`{"name":"OFFLINE","id":"2","state":"Off","uptimeSeconds":0,"memoryBytes":0,"processorCount":1,"generation":1,` +
			`"addresses":null,"disks":["P:\\VM\\a.vhdx"]}]`, nil
	}
	guests, err := vmReadGuests(context.Background(), "", false)
	if err != nil {
		t.Fatalf("vmReadGuests: %v", err)
	}
	if len(guests) != 2 || guests[0].Name != "STAGING" || guests[0].State != "Running" || guests[0].Addresses[0] != "192.168.1.40" {
		t.Fatalf("guests = %+v", guests)
	}
	if guests[0].Disks == nil || guests[1].Addresses == nil || guests[1].Disks[0] != `P:\VM\a.vhdx` {
		t.Errorf("empty lists must be [], disks of OFFLINE = %v", guests[1].Disks)
	}

	vmRunScript = func(context.Context, string, time.Duration) (string, error) { return "not json", nil }
	if _, err := vmReadGuests(context.Background(), "", false); err == nil {
		t.Errorf("an unreadable answer must be an error")
	}
	vmRunScript = func(context.Context, string, time.Duration) (string, error) {
		return "", exitErrorWith(t, vmExitNoGuest)
	}
	_, err = vmReadGuests(context.Background(), "NOPE", true)
	if failureExitCode(err) != 11 || jsonRefusalReason(err) != "target-missing" {
		t.Errorf("no such guest: exit %d reason %q, want 11 target-missing", failureExitCode(err), jsonRefusalReason(err))
	}
}

func TestQueryVMNameArgument(t *testing.T) {
	resetRunOutcome()
	oldDirect, old := vmReadDirect, vmRunScript
	t.Cleanup(func() { vmReadDirect, vmRunScript = oldDirect, old })
	vmReadDirect = func(context.Context) ([]vmGuest, error) { return nil, errors.New("direct unavailable") }
	var seen string
	vmRunScript = func(_ context.Context, script string, _ time.Duration) (string, error) {
		seen = script
		return `[{"name":"STAGING","id":"1","state":"Off","uptimeSeconds":0,"memoryBytes":0,"processorCount":1,"generation":2,"addresses":[],"disks":[]}]`, nil
	}
	data, lines, err := queryVM(context.Background(), []string{"--name", "staging"})
	if err != nil {
		t.Fatalf("queryVM: %v", err)
	}
	if !strings.Contains(seen, "FromBase64String(") {
		t.Errorf("--name did not reach the script as an encoded literal")
	}
	if g, ok := data["guests"].([]vmGuest); !ok || len(g) != 1 {
		t.Errorf("data[guests] = %#v", data["guests"])
	}
	if len(lines) != 2 || !strings.HasPrefix(lines[0], "1 guest") {
		t.Errorf("lines = %q", lines)
	}
	for _, bad := range [][]string{{"--name"}, {"--name", " "}, {"--all"}, {"STAGING"}} {
		if _, _, err := queryVM(context.Background(), bad); failureExitCode(err) != 10 {
			t.Errorf("queryVM(%q): exit %d, want 10", bad, failureExitCode(err))
		}
	}
}

func TestParseVMArgs(t *testing.T) {
	op, name, wait, err := parseVMArgs([]string{"STOP", "STAGING", "--wait", "2m"})
	if err != nil || op != "stop" || name != "STAGING" || wait != 2*time.Minute {
		t.Errorf("stop: %q %q %v %v", op, name, wait, err)
	}
	op, name, wait, err = parseVMArgs([]string{"--wait=30", "start", "--", "-odd name"})
	if err != nil || op != "start" || name != "-odd name" || wait != 30*time.Second {
		t.Errorf("start: %q %q %v %v", op, name, wait, err)
	}
	_, _, wait, err = parseVMArgs([]string{"start", "A"})
	if err != nil || wait != vmDefaultWait {
		t.Errorf("default wait: %v %v", wait, err)
	}
	for _, c := range []struct{ args, want string }{
		{"save", "save"}, {"resume", "resume"}, {"restart", "restart"}, {"restart --force", vmOpForced},
	} {
		words := strings.Fields(c.args)
		op, _, _, err := parseVMArgs(append(words, "A"))
		if err != nil || op != c.want {
			t.Errorf("parseVMArgs(%q): %q %v, want %q", c.args, op, err, c.want)
		}
	}
	for _, c := range []struct {
		args []string
		op   string
		name string
		wait time.Duration
		nh   bool
	}{
		{[]string{"save", "STAGING", "nohist"}, "save", "STAGING", vmDefaultWait, true},
		{[]string{"nohist", "start", "A"}, "start", "A", vmDefaultWait, true},
		{[]string{"restart", "A", "--force", "NO_HISTORY"}, vmOpForced, "A", vmDefaultWait, true},
		{[]string{"resume", "A", "--wait", "30s", "nohist"}, "resume", "A", 30 * time.Second, true},
		{[]string{"stop", "A", "nohist", "no_history"}, "stop", "A", vmDefaultWait, true},
		{[]string{"save", "--", "nohist"}, "save", "nohist", vmDefaultWait, false},
	} {
		op, name, wait, nh, err := parseVMArgsFull(c.args)
		if err != nil || op != c.op || name != c.name || wait != c.wait || nh != c.nh {
			t.Errorf("parseVMArgsFull(%q): %q %q %v nh=%v err=%v, want %q %q %v nh=%v", c.args, op, name, wait, nh, err, c.op, c.name, c.wait, c.nh)
		}
	}
	for _, bad := range [][]string{
		{}, {"start"}, {"pause", "A"}, {"save", "A", "--force"}, {"restart", "A", "--force", "--force"}, {"start", "A", "B"}, {"start", "A", "--wait"}, {"start", "A", "--wait", "0"},
		{"start", "A", "--wait", "5s", "--wait", "6s"}, {"start", "A", "--force"}, {"start", " "},
		{"save", "nohist"}, {"save", "A", "--wait", "nohist"},
	} {
		if _, _, _, err := parseVMArgs(bad); failureExitCode(err) != 10 {
			t.Errorf("parseVMArgs(%q): exit %d, want 10", bad, failureExitCode(err))
		}
	}
}

func TestVMSwitchGate(t *testing.T) {
	cases := []struct {
		name string
		set  bool
		val  uint32
		on   bool
	}{
		{"absent", false, 0, false},
		{"zero", true, 0, false},
		{"two", true, 2, false},
		{"one", true, 1, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			vmSwitchSeam(t, c.set, c.val)
			if got := vmSwitchOn(); got != c.on {
				t.Errorf("vmSwitchOn() = %v, want %v", got, c.on)
			}
		})
	}
}

// With the switch off, vm start and vm stop refuse (exit 12, switch-off, the
// setting named) before any Hyper-V script runs - for a guest that does not exist too.
func TestVMRefusesWhileTheSwitchIsOff(t *testing.T) {
	vmSwitchSeam(t, false, 0)
	vmNoScript(t)
	for _, op := range []string{"start", "stop", "save", "restart", "resume"} {
		resetRunOutcome()
		err := handleVMCommand([]string{op, "NoSuchGuest"}, &HistoryLogger{})
		if failureExitCode(err) != 12 || jsonRefusalReason(err) != reasonSwitchOff {
			t.Errorf("vm %s: exit %d reason %q, want 12 switch-off (err %v)", op, failureExitCode(err), jsonRefusalReason(err), err)
		}
		if err != nil && !strings.Contains(err.Error(), vmSwitchLabel) {
			t.Errorf("vm %s: the refusal does not name the setting: %v", op, err)
		}
	}
}

func TestVMNoHistAcceptedAndDisablesHistory(t *testing.T) {
	vmSwitchSeam(t, false, 0)
	vmNoScript(t)
	ops := [][]string{
		{"start"},
		{"stop"},
		{"save"},
		{"restart"},
		{"restart", "--force"},
		{"resume"},
	}
	for _, base := range ops {
		for _, tok := range []string{"nohist", "NOHIST", "no_history"} {
			resetRunOutcome()
			hl := NewHistoryLogger(append([]string{"filedo", "vm"}, append(base, "NoSuchGuest")...))
			hl.enabled = true
			args := append(append([]string{}, base...), "NoSuchGuest", tok)
			err := handleVMCommand(args, hl)
			if failureExitCode(err) != 12 || jsonRefusalReason(err) != reasonSwitchOff {
				t.Errorf("vm %q: exit %d reason %q, want 12 switch-off (err %v)", args, failureExitCode(err), jsonRefusalReason(err), err)
			}
			if hl.enabled {
				t.Errorf("vm %q: history remained enabled", args)
			}
		}
	}
	resetRunOutcome()
	hl := NewHistoryLogger([]string{"filedo", "vm", "save", "--", "nohist"})
	hl.enabled = true
	err := handleVMCommand([]string{"save", "--", "nohist"}, hl)
	if failureExitCode(err) != 12 || jsonRefusalReason(err) != reasonSwitchOff {
		t.Errorf("vm save -- nohist: exit %d reason %q, want 12 switch-off (err %v)", failureExitCode(err), jsonRefusalReason(err), err)
	}
	if !hl.enabled {
		t.Errorf("vm save -- nohist: literal guest name after -- must not disable history")
	}
}

func TestVMChangeStateReportsWhatHappened(t *testing.T) {
	old := vmRunScript
	t.Cleanup(func() { vmRunScript = old })

	vmRunScript = func(_ context.Context, script string, _ time.Duration) (string, error) {
		if !strings.Contains(script, "Stop-VM") {
			t.Errorf("a stop did not run Stop-VM")
		}
		return `{"name":"STAGING","id":"1","was":"Running","state":"Off","changed":true}`, nil
	}
	res, err := vmChangeState(context.Background(), "stop", "STAGING", time.Minute)
	if err != nil || !res.Changed || res.Was != "Running" || res.State != "Off" || res.TimedOut {
		t.Errorf("stop: %+v %v", res, err)
	}

	// The bound passes while the guest is still shutting down: the state is read again.
	calls := 0
	vmRunScript = func(ctx context.Context, script string, _ time.Duration) (string, error) {
		calls++
		if calls == 1 {
			<-ctx.Done()
			return "", errors.New("did not finish")
		}
		return `[{"name":"STAGING","id":"1","state":"Running","uptimeSeconds":5,"memoryBytes":1,"processorCount":1,"generation":2,"addresses":[],"disks":[]}]`, nil
	}
	res, err = vmChangeState(context.Background(), "stop", "STAGING", 50*time.Millisecond)
	if err != nil || !res.TimedOut || res.State != "Running" || calls != 2 {
		t.Errorf("timeout: %+v %v calls=%d", res, err, calls)
	}
}

// vmFakeHyperV stands in for the Hyper-V module: the functions win over cmdlets of
// the same name, so the real scripts of vm_hyperv_windows.go run unchanged in a
// real Windows PowerShell over a few invented guests.
const vmFakeHyperV = `
$script:fake = @(
  [pscustomobject]@{ Name = 'STAGING'; Id = [guid]'11111111-1111-1111-1111-111111111111'; State = 'Running'; Uptime = [timespan]::FromSeconds(90); MemoryAssigned = [int64]2147483648; ProcessorCount = 2; Generation = 2 },
  [pscustomobject]@{ Name = 'OFFLINE'; Id = [guid]'22222222-2222-2222-2222-222222222222'; State = 'Off'; Uptime = [timespan]::Zero; MemoryAssigned = [int64]0; ProcessorCount = 1; Generation = 1 },
  [pscustomobject]@{ Name = 'Gäst ''x"'; Id = [guid]'33333333-3333-3333-3333-333333333333'; State = 'Paused'; Uptime = [timespan]::FromSeconds(5); MemoryAssigned = [int64]1048576; ProcessorCount = 1; Generation = 2 },
  [pscustomobject]@{ Name = 'DUP'; Id = [guid]'44444444-4444-4444-4444-444444444444'; State = 'Off'; Uptime = [timespan]::Zero; MemoryAssigned = [int64]0; ProcessorCount = 1; Generation = 2 },
  [pscustomobject]@{ Name = 'dup'; Id = [guid]'55555555-5555-5555-5555-555555555555'; State = 'Off'; Uptime = [timespan]::Zero; MemoryAssigned = [int64]0; ProcessorCount = 1; Generation = 2 }
)
function Get-Service { [CmdletBinding()] param($Name) [pscustomobject]@{ Name = $Name; Status = 'Running' } }
function Get-VM { [CmdletBinding()] param($Id) if ($Id) { $script:fake | Where-Object { $_.Id -eq $Id } } else { $script:fake } }
function Get-VMNetworkAdapter { [CmdletBinding()] param($VM) if ($VM.Name -eq 'STAGING') { [pscustomobject]@{ IPAddresses = @('192.168.1.40', 'fe80::1') } } }
function Get-VMHardDiskDrive { [CmdletBinding()] param($VM) if ($VM.Name -eq 'STAGING') { [pscustomobject]@{ Path = 'P:\VM\staging.vhdx' } } }
function Start-VM { [CmdletBinding(SupportsShouldProcess)] param($VM) $VM.State = 'Running' }
function Stop-VM { [CmdletBinding(SupportsShouldProcess)] param($VM) $VM.State = 'Off' }
function Save-VM { [CmdletBinding(SupportsShouldProcess)] param($VM) $VM.State = 'Saved' }
function Resume-VM { [CmdletBinding(SupportsShouldProcess)] param($VM) $VM.State = 'Running' }
function Restart-VM { [CmdletBinding(SupportsShouldProcess)] param($VM, [switch]$Force) $VM.State = 'Running' }
`

// withFakeHyperV runs vmRunScript through a real PowerShell with the fake module.
func withFakeHyperV(t *testing.T) {
	t.Helper()
	old := vmRunScript
	t.Cleanup(func() { vmRunScript = old })
	vmRunScript = func(ctx context.Context, script string, timeout time.Duration) (string, error) {
		return vdPowerShellCtx(ctx, vmFakeHyperV+script, timeout)
	}
}

// The scripts themselves, run for real: the JSON shape, the exact case-insensitive
// name match (an odd name too), the exit codes for no guest and two guests, and a
// stop and a start that change state.
func TestVMScriptsAgainstFakeHyperV(t *testing.T) {
	withFakeHyperV(t)
	ctx := context.Background()

	all, err := vmReadGuests(ctx, "", false)
	if err != nil || len(all) != 5 {
		t.Fatalf("list all: %d guests, %v", len(all), err)
	}
	s := all[0]
	if s.Name != "STAGING" || s.State != "Running" || s.UptimeSeconds != 90 || s.MemoryBytes != 2147483648 ||
		s.ProcessorCount != 2 || s.Generation != 2 || len(s.Addresses) != 2 || s.Addresses[0] != "192.168.1.40" ||
		len(s.Disks) != 1 || s.Disks[0] != `P:\VM\staging.vhdx` {
		t.Errorf("STAGING = %+v", s)
	}
	if all[1].Addresses == nil || len(all[1].Addresses) != 0 || all[1].Disks == nil {
		t.Errorf("OFFLINE must carry empty lists, got %+v", all[1])
	}

	one, err := vmReadGuests(ctx, `gäst 'x"`, true)
	if err != nil || len(one) != 1 || one[0].Name != `Gäst 'x"` || one[0].State != "Paused" {
		t.Errorf("odd name, any case: %+v %v", one, err)
	}

	_, err = vmReadGuests(ctx, "NOPE", true)
	if failureExitCode(err) != 11 || jsonRefusalReason(err) != "target-missing" {
		t.Errorf("no such guest: exit %d reason %q", failureExitCode(err), jsonRefusalReason(err))
	}
	_, err = vmChangeState(ctx, "stop", "Dup", time.Minute)
	if failureExitCode(err) != 10 || jsonRefusalReason(err) != reasonAmbiguous {
		t.Errorf("two guests named Dup: exit %d reason %q", failureExitCode(err), jsonRefusalReason(err))
	}

	res, err := vmChangeState(ctx, "stop", "staging", time.Minute)
	if err != nil || !res.Changed || res.Was != "Running" || res.State != "Off" {
		t.Errorf("stop a running guest: %+v %v", res, err)
	}
	res, err = vmChangeState(ctx, "start", "OFFLINE", time.Minute)
	if err != nil || !res.Changed || res.Was != "Off" || res.State != "Running" {
		t.Errorf("start a stopped guest: %+v %v", res, err)
	}
	// Each script run starts from the invented states again.
	for _, c := range []struct{ op, name, was, state string }{
		{"save", "STAGING", "Running", "Saved"},
		{"resume", `Gäst 'x"`, "Paused", "Running"},
		{"restart", "STAGING", "Running", "Running"},
		{vmOpForced, "STAGING", "Running", "Running"},
	} {
		res, err = vmChangeState(ctx, c.op, c.name, time.Minute)
		if err != nil || !res.Changed || res.Was != c.was || res.State != c.state {
			t.Errorf("%s %s: %+v %v", c.op, c.name, res, err)
		}
	}
	if _, err = vmChangeState(ctx, "resume", "OFFLINE", time.Minute); err == nil {
		t.Errorf("resume of a guest that is off must fail")
	}
}
