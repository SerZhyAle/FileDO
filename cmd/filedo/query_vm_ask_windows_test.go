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
	oldRun, oldAsk := vmRunScript, askIndexService
	t.Cleanup(func() { vmRunScript, askIndexService = oldRun, oldAsk })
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
