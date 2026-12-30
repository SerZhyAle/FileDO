//go:build windows

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filedo/privops"
	"filedo/servwire"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

// fakeSCM is a service manager with one service that is already running.
type fakeSCM struct{ opened int }

func (f *fakeSCM) Connect() (privops.ServiceManager, error) { return f, nil }
func (f *fakeSCM) Disconnect() error                        { return nil }
func (f *fakeSCM) OpenService(string) (privops.ServiceHandle, error) {
	f.opened++
	return f, nil
}
func (f *fakeSCM) Query() (svc.Status, error)          { return svc.Status{State: svc.Running}, nil }
func (f *fakeSCM) Start(...string) error               { return nil }
func (f *fakeSCM) Control(svc.Cmd) (svc.Status, error) { return f.Query() }
func (f *fakeSCM) Config() (mgr.Config, error)         { return mgr.Config{}, nil }
func (f *fakeSCM) UpdateConfig(mgr.Config) error       { return nil }
func (f *fakeSCM) Close() error                        { return nil }

type countingRunner struct{ runs int }

func (r *countingRunner) Run(context.Context, privops.ProcessRunRequest) (privops.ProcessRunResult, error) {
	r.runs++
	return privops.ProcessRunResult{}, nil
}

type privRig struct {
	v      *volumeSet
	client *servwire.Client
	scm    *fakeSCM
	runner *countingRunner
	key    string // the caller's policy key under HKCU
	audit  string
}

func newPrivRig(t *testing.T, data string) *privRig {
	t.Helper()
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	sid := user.User.Sid.String()
	root := fmt.Sprintf(`Software\FileDOTest\priv-%d-%d`, os.Getpid(), time.Now().UnixNano())
	rig := &privRig{scm: &fakeSCM{}, runner: &countingRunner{}, key: root + `\Users\` + sid,
		audit: filepath.Join(data, privAuditFolder)}
	t.Cleanup(func() {
		for _, k := range []string{rig.key + `\ElevatedAllowList\tool`, rig.key + `\ElevatedAllowList`, rig.key,
			root + `\Users`, root} {
			_ = registry.DeleteKey(registry.CURRENT_USER, k)
		}
	})
	p, _ := openPrivileged(data, false) // an unwritable log is a case below
	p.policy = privops.PolicySource{Hive: registry.CURRENT_USER, SubKey: root}
	p.services.SCM = rig.scm
	p.elevated.Runner = rig.runner
	rig.v = &volumeSet{priv: p}

	name := fmt.Sprintf(`\\.\pipe\filedoserv-priv-%d-%d`, os.Getpid(), time.Now().UnixNano())
	listener, err := servwire.ListenForTest(name, sid)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	server := &servwire.Server{Handle: rig.v.handle, Refused: rig.v.refused}
	go func() {
		defer close(done)
		_ = server.Serve(ctx, listener)
	}()
	t.Cleanup(func() { cancel(); <-done })
	rig.client = servwire.NewClientAt(name, func() (uint32, error) { return uint32(os.Getpid()), nil })
	return rig
}

func (r *privRig) set(t *testing.T, sub, name string, value any) {
	t.Helper()
	k, _, err := registry.CreateKey(registry.CURRENT_USER, r.key+sub, registry.SET_VALUE|registry.WOW64_64KEY)
	if err != nil {
		t.Fatal(err)
	}
	defer k.Close()
	switch v := value.(type) {
	case uint32:
		err = k.SetDWordValue(name, v)
	case string:
		err = k.SetStringValue(name, v)
	}
	if err != nil {
		t.Fatal(err)
	}
}

func (r *privRig) call(t *testing.T, req servwire.Request) *servwire.Answer {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	a, err := r.client.Call(ctx, req)
	if a == nil {
		t.Fatalf("%s: %v", req.Op, err)
	}
	return a
}

func (r *privRig) lines(t *testing.T) []string {
	t.Helper()
	entries, damaged, err := privops.ReadAudit(r.audit)
	if err != nil || damaged != 0 {
		t.Fatal(damaged, err)
	}
	var out []string
	for _, e := range entries {
		out = append(out, fmt.Sprintf("%s %s %s", e.Phase, e.Category, e.Outcome))
	}
	return out
}

func startService() servwire.Request {
	return servwire.Request{Op: servwire.OpPrivService,
		PrivService: &privops.ServiceRequest{Action: "start", Name: "scratchsvc"}}
}

func TestPrivilegedSwitchesThroughAPipe(t *testing.T) {
	rig := newPrivRig(t, t.TempDir())

	status := rig.call(t, servwire.Request{Op: servwire.OpPrivStatus})
	if !status.OK || status.PrivStatus == nil {
		t.Fatalf("%+v", status)
	}
	for cat, on := range status.PrivStatus.Categories {
		if on {
			t.Errorf("%s is on by default", cat)
		}
	}
	a := rig.call(t, startService())
	if a.Refusal != servwire.RefusalSwitchedOff || a.PrivRefusal == nil || a.PrivRefusal.SwitchName != "CategoryServices" {
		t.Fatalf("%+v %+v", a, a.PrivRefusal)
	}
	if rig.scm.opened != 0 {
		t.Fatal("a switched-off call reached the service manager")
	}

	rig.set(t, "", "CategoryServices", uint32(1))
	before := len(rig.lines(t))
	if a = rig.call(t, startService()); !a.OK || a.PrivService == nil {
		t.Fatalf("%+v %+v", a, a.PrivRefusal)
	}
	got := rig.lines(t)[before:]
	if strings.Join(got, ",") != "pre services asked,post services succeeded" {
		t.Errorf("%q", got)
	}
	for _, req := range []servwire.Request{
		{Op: servwire.OpPrivFirewall, PrivFirewall: &privops.FirewallRequest{Action: "list"}},
		{Op: servwire.OpPrivEnv, PrivEnv: &privops.EnvRequest{Action: "set", Name: "A", Value: "b"}},
	} {
		if a = rig.call(t, req); a.Refusal != servwire.RefusalSwitchedOff {
			t.Errorf("%s: %+v", req.Op, a)
		}
	}

	rig.v.noAdmin = true
	if a = rig.call(t, startService()); a.PrivRefusal == nil || a.PrivRefusal.SwitchName != "NoAdminQueries" {
		t.Errorf("%+v", a.PrivRefusal)
	}
}

func TestPrivilegedNeedsItsAuditLine(t *testing.T) {
	data := t.TempDir()
	// A file in the place of the folder cannot be written into.
	if err := os.WriteFile(filepath.Join(data, privAuditFolder), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	rig := newPrivRig(t, data)
	rig.set(t, "", "CategoryServices", uint32(1))
	if a := rig.call(t, startService()); a.Refusal != servwire.RefusalAuditFailed {
		t.Fatalf("%+v", a)
	}
	if rig.scm.opened != 0 {
		t.Fatal("executed without an audit line")
	}
}

func TestPrivilegedElevatedRunRefusesBeforeSpawn(t *testing.T) {
	data := t.TempDir()
	rig := newPrivRig(t, data)
	listed, other := filepath.Join(data, "listed.exe"), filepath.Join(data, "other.exe")
	for _, p := range []string{listed, other} {
		if err := os.WriteFile(p, []byte(p), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	rig.set(t, "", "CategoryElevatedRun", uint32(1))
	rig.set(t, `\ElevatedAllowList\tool`, "Program", listed)
	rig.set(t, `\ElevatedAllowList\tool`, "SHA256", strings.Repeat("0", privops.SHA256HexLen))
	for program, want := range map[string]string{other: servwire.RefusalUnlisted, listed: servwire.RefusalChecksumMismatch} {
		a := rig.call(t, servwire.Request{Op: servwire.OpPrivElevatedRun,
			PrivElevatedRun: &privops.ElevatedRunRequest{Program: program}})
		if a.Refusal != want {
			t.Errorf("%s: %+v %+v", program, a, a.PrivRefusal)
		}
		if got := rig.lines(t); got[len(got)-1] != "refused elevated-run "+want {
			t.Errorf("%q", got)
		}
	}
	if rig.runner.runs != 0 {
		t.Fatal("a refused program was started")
	}

	var out, errOut bytes.Buffer
	if code := run([]string{"audit", "--json"}, &out, &errOut, false); code != exitPermission {
		t.Errorf("without rights: %d", code)
	}
	var printed []privops.AuditEntry
	if err := printAudit(rig.audit, true, &out); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(out.Bytes(), &printed); err != nil || len(printed) != 2 {
		t.Errorf("%d %v", len(printed), err)
	}
}
