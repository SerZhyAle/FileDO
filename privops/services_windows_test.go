//go:build windows

package privops

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

type fakeService struct {
	state             svc.State
	config            mgr.Config
	pendingStartPolls int
	pendingStopPolls  int
	startErr          error
	controlErr        error
	updateErr         error
	startCalls        int
	stopCalls         int
	updateCalls       int
	closed            bool
	stopOnStart       bool
}

type fakeServiceHandle struct {
	svc *fakeService
}

func (h *fakeServiceHandle) Query() (svc.Status, error) {
	if h.svc.state == svc.StartPending {
		if h.svc.pendingStartPolls > 0 {
			h.svc.pendingStartPolls--
		} else if h.svc.stopOnStart {
			h.svc.state = svc.Stopped
		} else {
			h.svc.state = svc.Running
		}
	} else if h.svc.state == svc.StopPending {
		if h.svc.pendingStopPolls > 0 {
			h.svc.pendingStopPolls--
		} else {
			h.svc.state = svc.Stopped
		}
	}
	return svc.Status{State: h.svc.state}, nil
}

func (h *fakeServiceHandle) Start(_ ...string) error {
	h.svc.startCalls++
	if h.svc.startErr != nil {
		return h.svc.startErr
	}
	if h.svc.state == svc.Running {
		return windows.ERROR_SERVICE_ALREADY_RUNNING
	}
	h.svc.state = svc.StartPending
	return nil
}

func (h *fakeServiceHandle) Control(cmd svc.Cmd) (svc.Status, error) {
	if cmd == svc.Stop {
		h.svc.stopCalls++
		if h.svc.controlErr != nil {
			return svc.Status{State: h.svc.state}, h.svc.controlErr
		}
		if h.svc.state == svc.Stopped {
			return svc.Status{State: svc.Stopped}, windows.ERROR_SERVICE_NOT_ACTIVE
		}
		h.svc.state = svc.StopPending
	}
	return svc.Status{State: h.svc.state}, nil
}

func (h *fakeServiceHandle) Config() (mgr.Config, error) {
	return h.svc.config, nil
}

func (h *fakeServiceHandle) UpdateConfig(c mgr.Config) error {
	h.svc.updateCalls++
	if h.svc.updateErr != nil {
		return h.svc.updateErr
	}
	h.svc.config = c
	return nil
}

func (h *fakeServiceHandle) Close() error {
	h.svc.closed = true
	return nil
}

type fakeSCM struct {
	services     map[string]*fakeService
	connectErr   error
	connectCalls int
	disconnected bool
}

func (f *fakeSCM) Connect() (ServiceManager, error) {
	f.connectCalls++
	if f.connectErr != nil {
		return nil, f.connectErr
	}
	return &fakeServiceManager{scm: f}, nil
}

type fakeServiceManager struct {
	scm *fakeSCM
}

func (m *fakeServiceManager) OpenService(name string) (ServiceHandle, error) {
	for k, s := range m.scm.services {
		if strings.EqualFold(k, name) {
			return &fakeServiceHandle{svc: s}, nil
		}
	}
	return nil, windows.ERROR_SERVICE_DOES_NOT_EXIST
}

func (m *fakeServiceManager) Disconnect() error {
	m.scm.disconnected = true
	return nil
}

func newTestServiceController(t *testing.T, scm *fakeSCM) (*ServiceController, *SnapshotStore) {
	t.Helper()
	store, err := OpenSnapshotStore(filepath.Join(t.TempDir(), SnapshotsFolder), func() time.Time {
		return time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	})
	if err != nil {
		t.Fatalf("OpenSnapshotStore: %v", err)
	}
	return &ServiceController{
		SCM:          scm,
		Snapshots:    store,
		PollInterval: time.Millisecond,
		WaitTimeout:  2 * time.Second,
	}, store
}

func TestServiceStartStopRestart(t *testing.T) {
	svcObj := &fakeService{
		state:             svc.Stopped,
		pendingStartPolls: 2,
		pendingStopPolls:  2,
		config:            mgr.Config{StartType: mgr.StartManual},
	}
	scm := &fakeSCM{services: map[string]*fakeService{"Spooler": svcObj}}
	ctrl, _ := newTestServiceController(t, scm)
	ctx := context.Background()
	sid := "S-1-5-21-1-2-3-1001"

	// Start from Stopped -> Running (through StartPending).
	res, err := ctrl.Execute(ctx, sid, ServiceRequest{Action: ServiceActionStart, Name: "Spooler"})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if res.State != "running" || svcObj.state != svc.Running || svcObj.startCalls != 1 || !scm.disconnected || !svcObj.closed {
		t.Fatalf("unexpected start state: res=%+v svc=%+v scm.disconnected=%v", res, svcObj, scm.disconnected)
	}

	// Idempotent start when already running.
	res, err = ctrl.Execute(ctx, sid, ServiceRequest{Action: ServiceActionStart, Name: "Spooler"})
	if err != nil || res.State != "running" || svcObj.startCalls != 1 {
		t.Fatalf("idempotent start: res=%+v err=%v startCalls=%d", res, err, svcObj.startCalls)
	}

	// Restart Running -> Stopped -> Running.
	svcObj.pendingStartPolls = 1
	svcObj.pendingStopPolls = 1
	res, err = ctrl.Execute(ctx, sid, ServiceRequest{Action: ServiceActionRestart, Name: "Spooler"})
	if err != nil {
		t.Fatalf("restart: %v", err)
	}
	if res.State != "running" || svcObj.stopCalls != 1 || svcObj.startCalls != 2 {
		t.Fatalf("unexpected restart: res=%+v stop=%d start=%d", res, svcObj.stopCalls, svcObj.startCalls)
	}

	// Stop Running -> Stopped.
	svcObj.pendingStopPolls = 1
	res, err = ctrl.Execute(ctx, sid, ServiceRequest{Action: ServiceActionStop, Name: "Spooler"})
	if err != nil {
		t.Fatalf("stop: %v", err)
	}
	if res.State != "stopped" || svcObj.state != svc.Stopped || svcObj.stopCalls != 2 {
		t.Fatalf("unexpected stop: res=%+v svc=%+v", res, svcObj)
	}

	// Idempotent stop when already stopped.
	res, err = ctrl.Execute(ctx, sid, ServiceRequest{Action: ServiceActionStop, Name: "Spooler"})
	if err != nil || res.State != "stopped" || svcObj.stopCalls != 2 {
		t.Fatalf("idempotent stop: res=%+v err=%v stopCalls=%d", res, err, svcObj.stopCalls)
	}
}

func TestServiceSetStartupAndRollback(t *testing.T) {
	svcObj := &fakeService{
		state: svc.Running,
		config: mgr.Config{
			StartType:        mgr.StartAutomatic,
			DelayedAutoStart: true,
		},
	}
	scm := &fakeSCM{services: map[string]*fakeService{"MyTestSvc": svcObj}}
	ctrl, store := newTestServiceController(t, scm)
	ctx := context.Background()
	sid := "S-1-5-21-1-2-3-1001"

	// automatic (delayed) -> manual clears DelayedAutoStart and records prior snapshot.
	res, err := ctrl.Execute(ctx, sid, ServiceRequest{Action: ServiceActionSetStartup, Name: "MyTestSvc", Mode: "MANUAL"})
	if err != nil {
		t.Fatalf("set-startup manual: %v", err)
	}
	if res.PreviousMode != ServiceModeAutomatic || res.Mode != ServiceModeManual || res.RollbackID == "" {
		t.Fatalf("unexpected set-startup result: %+v", res)
	}
	if svcObj.config.StartType != mgr.StartManual || svcObj.config.DelayedAutoStart {
		t.Fatalf("config after manual = %+v, want StartManual and DelayedAutoStart=false", svcObj.config)
	}

	// manual -> disabled.
	res2, err := ctrl.Execute(ctx, sid, ServiceRequest{Action: ServiceActionSetStartup, Name: "MyTestSvc", Mode: "disabled"})
	if err != nil {
		t.Fatalf("set-startup disabled: %v", err)
	}
	if res2.PreviousMode != ServiceModeManual || res2.Mode != ServiceModeDisabled || svcObj.config.StartType != mgr.StartDisabled {
		t.Fatalf("unexpected second set-startup: res=%+v cfg=%+v", res2, svcObj.config)
	}

	// Restore using first snapshot -> back to automatic.
	restored, err := ctrl.Execute(ctx, sid, ServiceRequest{Action: ServiceActionRestore, SnapshotID: res.RollbackID})
	if err != nil {
		t.Fatalf("restore: %v", err)
	}
	if restored.Name != "MyTestSvc" || restored.PreviousMode != ServiceModeDisabled || restored.Mode != ServiceModeAutomatic {
		t.Fatalf("unexpected restore result: %+v", restored)
	}
	if svcObj.config.StartType != mgr.StartAutomatic {
		t.Fatalf("config after restore = %+v, want StartAutomatic", svcObj.config)
	}
	snap, err := store.Load(res.RollbackID)
	if err != nil || !snap.Restored || snap.RestoredAt == nil {
		t.Fatalf("expected snapshot marked restored, got (%+v, %v)", snap, err)
	}
}

func TestServiceProtectedRefusal(t *testing.T) {
	scm := &fakeSCM{services: map[string]*fakeService{}}
	ctrl, store := newTestServiceController(t, scm)
	ctx := context.Background()
	sid := "S-1-5-21-1-2-3-1001"

	protected := []string{"FileDOServ", "filedoserv", "RpcSs", "SamSs", "LSM", "EventLog", "WinDefend"}
	for _, name := range protected {
		scm.services[name] = &fakeService{state: svc.Running, config: mgr.Config{StartType: mgr.StartAutomatic}}
		for _, req := range []ServiceRequest{
			{Action: ServiceActionStop, Name: name},
			{Action: ServiceActionRestart, Name: name},
			{Action: ServiceActionSetStartup, Name: name, Mode: ServiceModeDisabled},
		} {
			_, err := ctrl.Execute(ctx, sid, req)
			re, ok := AsRefusal(err)
			if !ok || re.Code != RefusalNotAllowed || re.Category != CategoryServices {
				t.Errorf("req %+v expected RefusalNotAllowed, got %v", req, err)
			}
		}
	}
	if scm.connectCalls != 0 {
		t.Fatalf("expected zero SCM connects on protected-service refusals, got %d", scm.connectCalls)
	}

	// Restore to disabled on a protected service must also be refused before connecting SCM.
	rawState, _ := json.Marshal(ServiceStartupState{
		ServiceName:       "FileDOServ",
		PreviousStartType: mgr.StartDisabled,
		PreviousMode:      ServiceModeDisabled,
	})
	snap, err := store.Save(Snapshot{
		Category: CategoryServices,
		Action:   ServiceActionSetStartup,
		Target:   "FileDOServ",
		State:    rawState,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = ctrl.Execute(ctx, sid, ServiceRequest{Action: ServiceActionRestore, SnapshotID: snap.ID})
	if re, ok := AsRefusal(err); !ok || re.Code != RefusalNotAllowed {
		t.Fatalf("restore disabled FileDOServ expected RefusalNotAllowed, got %v", err)
	}
	if scm.connectCalls != 0 {
		t.Fatalf("expected zero SCM connects on protected restore refusal, got %d", scm.connectCalls)
	}
}

func TestServiceValidationAndErrors(t *testing.T) {
	scm := &fakeSCM{services: map[string]*fakeService{
		"TestSvc": {state: svc.Stopped, config: mgr.Config{StartType: mgr.StartManual}},
	}}
	ctrl, store := newTestServiceController(t, scm)
	ctx := context.Background()
	sid := "S-1-5-21-1-2-3-1001"

	for _, bad := range []string{"", "   ", " Spooler", "Spooler ", "bad*name", "bad?name", `bad\name`, "bad/name", "bad\x00name", "bad\nname", strings.Repeat("a", MaxServiceNameChars+1)} {
		if err := ValidateServiceName(bad); err == nil {
			t.Errorf("ValidateServiceName(%q) succeeded, want error", bad)
		}
	}

	for _, req := range []ServiceRequest{
		{Action: "delete", Name: "TestSvc"},
		{Action: ServiceActionSetStartup, Name: "TestSvc", Mode: "boot"},
		{Action: ServiceActionRestore, SnapshotID: "../escape"},
		{Action: ServiceActionRestore, SnapshotID: "does-not-exist"},
	} {
		_, err := ctrl.Execute(ctx, sid, req)
		if re, ok := AsRefusal(err); !ok || re.Code != RefusalBadRequest {
			t.Errorf("req %+v expected RefusalBadRequest, got %v", req, err)
		}
	}

	// Wrong-category snapshot refused.
	envState, _ := json.Marshal(EnvPriorState{Name: "MY_VAR", Existed: false})
	envSnap, err := store.Save(Snapshot{Category: CategoryEnv, Action: EnvActionSet, Target: "MY_VAR", State: envState})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ctrl.Execute(ctx, sid, ServiceRequest{Action: ServiceActionRestore, SnapshotID: envSnap.ID}); err == nil {
		t.Errorf("restore with env snapshot succeeded, want error")
	}

	// Mismatched name on restore refused.
	svcState, _ := json.Marshal(ServiceStartupState{ServiceName: "TestSvc", PreviousStartType: mgr.StartManual, PreviousMode: ServiceModeManual})
	svcSnap, err := store.Save(Snapshot{Category: CategoryServices, Action: ServiceActionSetStartup, Target: "TestSvc", State: svcState})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ctrl.Execute(ctx, sid, ServiceRequest{Action: ServiceActionRestore, Name: "OtherSvc", SnapshotID: svcSnap.ID}); err == nil {
		t.Errorf("restore with mismatched name succeeded, want error")
	}

	// Missing service maps ERROR_SERVICE_DOES_NOT_EXIST cleanly.
	_, err = ctrl.Execute(ctx, sid, ServiceRequest{Action: ServiceActionStart, Name: "NoSuchSvc"})
	if re, ok := AsRefusal(err); !ok || re.Code != RefusalFailed || !strings.Contains(re.Error(), "does not exist") {
		t.Errorf("missing service got %v, want RefusalFailed does not exist", err)
	}

	// Nil SnapshotStore refused on set-startup and restore.
	noSnap := &ServiceController{SCM: scm, PollInterval: time.Millisecond}
	if _, err := noSnap.Execute(ctx, sid, ServiceRequest{Action: ServiceActionSetStartup, Name: "TestSvc", Mode: ServiceModeAutomatic}); err == nil {
		t.Errorf("set-startup with nil Snapshots succeeded, want error")
	}
	if _, err := noSnap.Execute(ctx, sid, ServiceRequest{Action: ServiceActionRestore, SnapshotID: svcSnap.ID}); err == nil {
		t.Errorf("restore with nil Snapshots succeeded, want error")
	}

	// Context cancellation during pending poll.
	slow := &fakeService{state: svc.Stopped, pendingStartPolls: 10000}
	scm.services["SlowSvc"] = slow
	cctx, cancel := context.WithTimeout(context.Background(), 15*time.Millisecond)
	defer cancel()
	if _, err := ctrl.Execute(cctx, sid, ServiceRequest{Action: ServiceActionStart, Name: "SlowSvc"}); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("slow start err = %v, want DeadlineExceeded", err)
	}

	// Service stopping immediately while starting fails cleanly.
	flaky := &fakeService{state: svc.Stopped, stopOnStart: true}
	scm.services["FlakySvc"] = flaky
	_, err = ctrl.Execute(ctx, sid, ServiceRequest{Action: ServiceActionStart, Name: "FlakySvc"})
	if re, ok := AsRefusal(err); !ok || re.Code != RefusalFailed || !strings.Contains(re.Error(), "stopped while starting") {
		t.Errorf("flaky start got %v, want RefusalFailed stopped while starting", err)
	}

	// Audit summary format sanity.
	if got := FormatServiceAuditSummary(ServiceRequest{Action: ServiceActionSetStartup, Name: "TestSvc", Mode: "Manual"}); got != "set-startup TestSvc mode=manual" {
		t.Errorf("FormatServiceAuditSummary = %q", got)
	}
}
