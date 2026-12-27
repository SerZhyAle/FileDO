package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"filedo/hvguests"
	"filedo/servwire"
)

// A state change Hyper-V refuses to the caller is asked of the service, with the
// same exit classes; without an answer the refusal stands, and a request that
// got none back is "could not verify" (FILEDO-1440).
func TestVMChangeAsksTheService(t *testing.T) {
	resetRunOutcome()
	oldRun, oldAsk := vmRunScript, askIndexService
	t.Cleanup(func() { vmRunScript, askIndexService = oldRun, oldAsk })
	vmRunScript = func(context.Context, string, time.Duration) (string, error) {
		return "", exitErrorWith(t, vmExitPermission)
	}
	vmSwitchSeam(t, true, 1)

	outcome := hvguests.Outcome{Change: hvguests.Change{Name: "STAGING", Was: "Running", State: "Saved", Changed: true}}
	var asked servwire.Request
	askIndexService = func(_ context.Context, req servwire.Request) (*servwire.Answer, error) {
		asked = req
		return &servwire.Answer{OK: true, VMChange: &outcome}, nil
	}
	run := func() error {
		resetRunOutcome()
		return handleVMCommand([]string{"restart", "STAGING", "--force", "--wait", "90s"}, &HistoryLogger{})
	}
	if err := run(); err != nil {
		t.Fatalf("answered change: %v", err)
	}
	if asked.Op != servwire.OpVMChange || asked.Guest != "STAGING" || asked.Change != hvguests.ChangeRestartForce || asked.WaitSeconds != 90 {
		t.Errorf("request = %+v", asked)
	}

	outcome = hvguests.Outcome{Exit: vmExitNoGuest}
	if err := run(); failureExitCode(err) != 11 || jsonRefusalReason(err) != "target-missing" {
		t.Errorf("no such guest: exit %d (%v)", failureExitCode(err), err)
	}
	outcome = hvguests.Outcome{Change: hvguests.Change{Name: "STAGING", State: "Running", TimedOut: true}}
	if err := run(); jsonRefusalReason(err) != reasonTimeout {
		t.Errorf("timeout: %v", err)
	}
	askIndexService = func(context.Context, servwire.Request) (*servwire.Answer, error) {
		return nil, errors.New("no service")
	}
	if err := run(); failureExitCode(err) != 12 || jsonRefusalReason(err) != reasonPermission {
		t.Errorf("no service: exit %d (%v), want 12 permission", failureExitCode(err), err)
	}
	askIndexService = func(context.Context, servwire.Request) (*servwire.Answer, error) {
		return nil, fmt.Errorf("%w: gone", servwire.ErrNoAnswer)
	}
	if err := run(); failureExitCode(err) != 2 || !strings.Contains(err.Error(), "may have changed") {
		t.Errorf("no answer: exit %d (%v), want 2", failureExitCode(err), err)
	}
}

// An unelevated "query vm" takes the list of the service; without one the
// refusal stands (FILEDO-1107).
func TestQueryVMAsksTheService(t *testing.T) {
	resetRunOutcome()
	oldDirect, oldRun, oldAsk := vmReadDirect, vmRunScript, askIndexService
	t.Cleanup(func() { vmReadDirect, vmRunScript, askIndexService = oldDirect, oldRun, oldAsk })
	vmReadDirect = func(context.Context) ([]vmGuest, error) { return nil, errors.New("direct unavailable") }
	vmRunScript = func(context.Context, string, time.Duration) (string, error) {
		return "", exitErrorWith(t, vmExitPermission)
	}
	askIndexService = func(_ context.Context, req servwire.Request) (*servwire.Answer, error) {
		if req.Op != servwire.OpVMs || req.Path != "" || req.Text != "" || req.Program != "" {
			t.Errorf("request = %+v", req)
		}
		return &servwire.Answer{OK: true, VMs: &servwire.VMs{Guests: []hvguests.Guest{
			{Name: "STAGING", State: "Off"}, {Name: "OTHER", State: "Running"},
		}}}, nil
	}
	for args, want := range map[string]int{"": 2, "staging": 1} {
		var a []string
		if args != "" {
			a = []string{"--name", args}
		}
		data, _, err := queryVM(context.Background(), a)
		if err != nil {
			t.Fatalf("queryVM(%q): %v", args, err)
		}
		if g := data["guests"].([]vmGuest); len(g) != want {
			t.Errorf("queryVM(%q): %d guests, want %d", args, len(g), want)
		}
	}
	if _, _, err := queryVM(context.Background(), []string{"--name", "NOPE"}); failureExitCode(err) != 11 {
		t.Errorf("no such guest: exit %d, want 11", failureExitCode(err))
	}
	askIndexService = func(context.Context, servwire.Request) (*servwire.Answer, error) {
		return nil, errors.New("no service")
	}
	if _, _, err := queryVM(context.Background(), nil); failureExitCode(err) != 12 || jsonRefusalReason(err) != reasonPermission {
		t.Errorf("no service: exit %d reason %q, want 12 permission", failureExitCode(err), jsonRefusalReason(err))
	}
}

// queryVM tries the direct WMI reader first, asks the service immediately on
// ErrPermission, and runs PowerShell only as the last fallback (FILEDO-1627).
func TestQueryVMDirectFirst(t *testing.T) {
	oldDirect, oldRun, oldAsk := vmReadDirect, vmRunScript, askIndexService
	t.Cleanup(func() { vmReadDirect, vmRunScript, askIndexService = oldDirect, oldRun, oldAsk })

	sampleGuests := []hvguests.Guest{
		{Name: "STAGING", State: "Off", Addresses: []string{}, Disks: []string{}},
		{Name: "OTHER", State: "Running", Addresses: []string{}, Disks: []string{}},
	}
	serviceCalls, scriptCalls := 0, 0
	resetCalls := func() {
		resetRunOutcome()
		serviceCalls, scriptCalls = 0, 0
		vmRunScript = func(context.Context, string, time.Duration) (string, error) {
			scriptCalls++
			return "", errors.New("unexpected script call")
		}
		askIndexService = func(context.Context, servwire.Request) (*servwire.Answer, error) {
			serviceCalls++
			return nil, errors.New("unexpected service call")
		}
	}

	// 1. Direct succeeds: neither service nor script runs.
	resetCalls()
	vmReadDirect = func(context.Context) ([]vmGuest, error) { return sampleGuests, nil }
	data, _, err := queryVM(context.Background(), []string{"--name", "staging"})
	if err != nil || len(data["guests"].([]vmGuest)) != 1 || serviceCalls != 0 || scriptCalls != 0 {
		t.Errorf("direct hit: err=%v guests=%v service=%d script=%d", err, data, serviceCalls, scriptCalls)
	}
	if _, _, err := queryVM(context.Background(), []string{"--name", "NOPE"}); failureExitCode(err) != 11 || jsonRefusalReason(err) != "target-missing" || serviceCalls != 0 || scriptCalls != 0 {
		t.Errorf("direct missing: exit=%d reason=%q service=%d script=%d", failureExitCode(err), jsonRefusalReason(err), serviceCalls, scriptCalls)
	}

	// 2. Direct returns ErrPermission and service answers: script never runs.
	resetCalls()
	vmReadDirect = func(context.Context) ([]vmGuest, error) { return nil, fmt.Errorf("WMI: %w", hvguests.ErrPermission) }
	askIndexService = func(_ context.Context, req servwire.Request) (*servwire.Answer, error) {
		serviceCalls++
		if req.Op != servwire.OpVMs {
			t.Errorf("unexpected op: %v", req.Op)
		}
		return &servwire.Answer{OK: true, VMs: &servwire.VMs{Guests: sampleGuests}}, nil
	}
	data, _, err = queryVM(context.Background(), nil)
	if err != nil || len(data["guests"].([]vmGuest)) != 2 || serviceCalls != 1 || scriptCalls != 0 {
		t.Errorf("direct perm -> service: err=%v service=%d script=%d", err, serviceCalls, scriptCalls)
	}
	if _, _, err := queryVM(context.Background(), []string{"--name", "NOPE"}); failureExitCode(err) != 11 || jsonRefusalReason(err) != "target-missing" || scriptCalls != 0 {
		t.Errorf("direct perm -> service missing: exit=%d reason=%q script=%d", failureExitCode(err), jsonRefusalReason(err), scriptCalls)
	}

	// 3. Direct returns ErrPermission and service does not answer: falls back to script.
	resetCalls()
	vmReadDirect = func(context.Context) ([]vmGuest, error) { return nil, hvguests.ErrPermission }
	askIndexService = func(context.Context, servwire.Request) (*servwire.Answer, error) {
		serviceCalls++
		return nil, errors.New("no service")
	}
	vmRunScript = func(context.Context, string, time.Duration) (string, error) {
		scriptCalls++
		return "", exitErrorWith(t, vmExitPermission)
	}
	if _, _, err := queryVM(context.Background(), nil); failureExitCode(err) != 12 || jsonRefusalReason(err) != reasonPermission || serviceCalls != 1 || scriptCalls != 1 {
		t.Errorf("direct perm -> no service -> script 82: exit=%d reason=%q service=%d script=%d", failureExitCode(err), jsonRefusalReason(err), serviceCalls, scriptCalls)
	}

	// 4. Direct returns non-permission error: falls back to script first.
	resetCalls()
	vmReadDirect = func(context.Context) ([]vmGuest, error) { return nil, errors.New("invalid namespace") }
	vmRunScript = func(context.Context, string, time.Duration) (string, error) {
		scriptCalls++
		return "", exitErrorWith(t, vmExitNoHyperV)
	}
	if _, _, err := queryVM(context.Background(), nil); failureExitCode(err) != 11 || jsonRefusalReason(err) != reasonNoHyperV || serviceCalls != 0 || scriptCalls != 1 {
		t.Errorf("direct err -> script 81: exit=%d reason=%q service=%d script=%d", failureExitCode(err), jsonRefusalReason(err), serviceCalls, scriptCalls)
	}

	// 5. Caller cancelled context: neither service nor script runs.
	resetCalls()
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	vmReadDirect = func(context.Context) ([]vmGuest, error) { return nil, context.Canceled }
	if _, _, err := queryVM(cctx, nil); !errors.Is(err, context.Canceled) || serviceCalls != 0 || scriptCalls != 0 {
		t.Errorf("canceled: err=%v service=%d script=%d", err, serviceCalls, scriptCalls)
	}
}
