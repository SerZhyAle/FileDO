//go:build windows

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"filedo/privops"
	"filedo/servwire"
	"filedo/statedir"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

// End-to-end tests for `filedo priv` and MCP `privileged` (FILEDO-2021).
// Covers all 4 acceptance criteria of FILEDO-1922 section 6 over a real
// servwire named pipe, scratch HKCU policy/env hives, scratch audit/snapshot
// stores, scratch hosts file, and stateful fake SCM/firewall/runner backends.

type e2eFakeSCM struct {
	mu      sync.Mutex
	state   svc.State
	start   uint32
	opened  int
	stops   int
	starts  int
	configs int
}

func newE2EFakeSCM() *e2eFakeSCM {
	return &e2eFakeSCM{state: svc.Running, start: mgr.StartManual}
}

func (f *e2eFakeSCM) Connect() (privops.ServiceManager, error) { return f, nil }
func (f *e2eFakeSCM) Disconnect() error                        { return nil }
func (f *e2eFakeSCM) OpenService(string) (privops.ServiceHandle, error) {
	f.mu.Lock()
	f.opened++
	f.mu.Unlock()
	return f, nil
}
func (f *e2eFakeSCM) Query() (svc.Status, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return svc.Status{State: f.state}, nil
}
func (f *e2eFakeSCM) Start(...string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.starts++
	f.state = svc.Running
	return nil
}
func (f *e2eFakeSCM) Control(c svc.Cmd) (svc.Status, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if c == svc.Stop {
		f.stops++
		f.state = svc.Stopped
	}
	return svc.Status{State: f.state}, nil
}
func (f *e2eFakeSCM) Config() (mgr.Config, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return mgr.Config{StartType: f.start}, nil
}
func (f *e2eFakeSCM) UpdateConfig(c mgr.Config) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.configs++
	f.start = c.StartType
	return nil
}
func (f *e2eFakeSCM) Close() error { return nil }

type e2eFakeFirewall struct {
	mu    sync.Mutex
	rules map[string]privops.FirewallStoredRule
}

func newE2EFakeFirewall() *e2eFakeFirewall {
	return &e2eFakeFirewall{rules: map[string]privops.FirewallStoredRule{}}
}

func (f *e2eFakeFirewall) List(context.Context) ([]privops.FirewallStoredRule, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]privops.FirewallStoredRule, 0, len(f.rules))
	for _, r := range f.rules {
		out = append(out, r)
	}
	return out, nil
}

func (f *e2eFakeFirewall) Add(_ context.Context, rule privops.FirewallStoredRule) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rules[rule.Name] = rule
	return nil
}

func (f *e2eFakeFirewall) Remove(_ context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.rules, name)
	return nil
}

type e2eCountingRunner struct {
	mu   sync.Mutex
	runs []privops.ProcessRunRequest
}

func (r *e2eCountingRunner) Run(_ context.Context, req privops.ProcessRunRequest) (privops.ProcessRunResult, error) {
	r.mu.Lock()
	r.runs = append(r.runs, req)
	r.mu.Unlock()
	return privops.ProcessRunResult{ExitCode: 0, Stdout: "ok"}, nil
}

func (r *e2eCountingRunner) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.runs)
}

type privOpsE2ERig struct {
	t         *testing.T
	sid       string
	policyKey string
	envKey    string
	dataDir   string
	auditDir  string
	hostsPath string
	policy    privops.PolicySource
	audit     *privops.AuditLog
	snapshots *privops.SnapshotStore
	scm       *e2eFakeSCM
	firewall  *e2eFakeFirewall
	envCtrl   *privops.EnvController
	hostsCtrl *privops.HostsController
	instCtrl  *privops.InstallerController
	elevCtrl  *privops.ElevatedRunController
	runner    *e2eCountingRunner
	client    *servwire.Client
	mcp       *e2eMCP
}

func newPrivOpsE2ERig(t *testing.T) *privOpsE2ERig {
	t.Helper()
	stateDir := t.TempDir()
	t.Setenv(statedir.EnvOverride, stateDir)

	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	sid := user.User.Sid.String()
	stamp := fmt.Sprintf("%d-%d", os.Getpid(), time.Now().UnixNano())
	policyRoot := `Software\FileDOTest\privops-e2e-` + stamp
	envKey := `Software\FileDOTest\privops-env-` + stamp
	userKey := policyRoot + `\Users\` + sid

	dataDir := t.TempDir()
	auditDir := filepath.Join(dataDir, privops.AuditFolder)
	snapDir := filepath.Join(dataDir, privops.SnapshotsFolder)
	hostsPath := filepath.Join(dataDir, "hosts")
	initialHosts := "# original hosts\r\n127.0.0.1 localhost\r\n"
	if err := os.WriteFile(hostsPath, []byte(initialHosts), 0o600); err != nil {
		t.Fatal(err)
	}

	audit, err := privops.OpenAuditLog(auditDir, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	snapshots, err := privops.OpenSnapshotStore(snapDir, time.Now)
	if err != nil {
		t.Fatal(err)
	}

	policy := privops.PolicySource{Hive: registry.CURRENT_USER, SubKey: policyRoot}
	scm := newE2EFakeSCM()
	fw := newE2EFakeFirewall()
	runner := &e2eCountingRunner{}

	envCtrl := &privops.EnvController{
		Hive:      registry.CURRENT_USER,
		SubKey:    envKey,
		Snapshots: snapshots,
		Broadcast: func() {},
	}
	hostsCtrl := &privops.HostsController{
		HostsPath: hostsPath,
		Snapshots: snapshots,
	}
	instCtrl := &privops.InstallerController{
		Runner:         runner,
		DefaultTimeout: 30 * time.Second,
		MaxOutputBytes: 64 * 1024,
	}
	elevCtrl := &privops.ElevatedRunController{
		Policy:         policy,
		Runner:         runner,
		DefaultTimeout: 30 * time.Second,
		MaxOutputBytes: 64 * 1024,
	}

	rig := &privOpsE2ERig{
		t:         t,
		sid:       sid,
		policyKey: userKey,
		envKey:    envKey,
		dataDir:   dataDir,
		auditDir:  auditDir,
		hostsPath: hostsPath,
		policy:    policy,
		audit:     audit,
		snapshots: snapshots,
		scm:       scm,
		firewall:  fw,
		envCtrl:   envCtrl,
		hostsCtrl: hostsCtrl,
		instCtrl:  instCtrl,
		elevCtrl:  elevCtrl,
		runner:    runner,
	}

	// Ensure env scratch key exists.
	ek, _, err := registry.CreateKey(registry.CURRENT_USER, envKey, registry.SET_VALUE|registry.WOW64_64KEY)
	if err != nil {
		t.Fatal(err)
	}
	_ = ek.Close()

	t.Cleanup(func() {
		// Remove allow-list subkeys before deleting parent keys.
		if ak, err := registry.OpenKey(registry.CURRENT_USER, userKey+`\ElevatedAllowList`, registry.ENUMERATE_SUB_KEYS|registry.WOW64_64KEY); err == nil {
			names, _ := ak.ReadSubKeyNames(-1)
			_ = ak.Close()
			for _, n := range names {
				_ = registry.DeleteKey(registry.CURRENT_USER, userKey+`\ElevatedAllowList\`+n)
			}
		}
		for _, k := range []string{
			userKey + `\ElevatedAllowList`,
			userKey,
			policyRoot + `\Users`,
			policyRoot,
			envKey,
		} {
			_ = registry.DeleteKey(registry.CURRENT_USER, k)
		}
	})

	pipeName := `\\.\pipe\filedoserv-privops-e2e-` + stamp
	listener, err := servwire.ListenForTest(pipeName, sid)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	srv := &servwire.Server{
		Handle:  rig.handlePipe,
		Refused: func(context.Context, string, string, windows.Token) {},
	}
	go func() {
		defer close(done)
		_ = srv.Serve(ctx, listener)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})

	client := servwire.NewClientAt(pipeName, func() (uint32, error) { return uint32(os.Getpid()), nil })
	rig.client = client

	oldAsk := askIndexService
	oldPol := privPolicySource
	oldSID := privCallerSIDFn
	oldJSON := jsonOutputMode
	askIndexService = client.Call
	privPolicySource = policy
	privCallerSIDFn = func() (string, error) { return sid, nil }
	jsonOutputMode = true
	t.Cleanup(func() {
		askIndexService = oldAsk
		privPolicySource = oldPol
		privCallerSIDFn = oldSID
		jsonOutputMode = oldJSON
		resetRunOutcome()
	})

	rig.mcp = newE2EMCP(t, nil)
	return rig
}

func (r *privOpsE2ERig) handlePipe(ctx context.Context, req *servwire.Request, _ windows.Token) *servwire.Answer {
	entry := privops.AuditEntry{CallerSID: r.sid, CallerProgram: "filedo-e2e"}
	refuse := func(err error) *servwire.Answer {
		re, ok := privops.AsRefusal(err)
		if !ok {
			re = privops.NewRefusal(privops.RefusalFailed, entry.Category, err.Error())
		}
		line := entry
		line.Outcome = re.Code
		if werr := r.audit.WriteRefused(line); werr != nil {
			a := servwire.Refuse(servwire.RefusalAuditFailed)
			a.PrivRefusal = privops.NewRefusal(privops.RefusalAuditFailed, entry.Category, werr.Error())
			return a
		}
		a := servwire.Refuse(re.Code)
		a.PrivRefusal = re
		return a
	}

	switch req.Op {
	case servwire.OpPrivStatus:
		entry.Action = "status"
		if err := r.audit.WritePre(entry); err != nil {
			return refuse(privops.NewRefusal(privops.RefusalAuditFailed, "", err.Error()))
		}
		st := r.policy.ReadUser(r.sid).Status()
		entry.Outcome = privops.OutcomeSucceeded
		_ = r.audit.WritePost(entry)
		return &servwire.Answer{Protocol: servwire.Protocol, OK: true, PrivStatus: &st}

	case servwire.OpPrivService:
		sr := *req.PrivService
		entry.Category, entry.Action, entry.Target = privops.CategoryServices, sr.Action, sr.Name
		entry.Summary = privops.FormatServiceAuditSummary(sr)
		if _, err := r.policy.CheckCategory(r.sid, privops.CategoryServices); err != nil {
			return refuse(err)
		}
		if err := r.audit.WritePre(entry); err != nil {
			return refuse(privops.NewRefusal(privops.RefusalAuditFailed, entry.Category, err.Error()))
		}
		res, err := (&privops.ServiceController{SCM: r.scm, Snapshots: r.snapshots, PollInterval: time.Millisecond}).Execute(ctx, r.sid, sr)
		if err != nil {
			return refuse(err)
		}
		entry.Outcome, entry.RollbackID = privops.OutcomeSucceeded, res.RollbackID
		_ = r.audit.WritePost(entry)
		return &servwire.Answer{Protocol: servwire.Protocol, OK: true, PrivService: &res}

	case servwire.OpPrivEnv:
		er := *req.PrivEnv
		entry.Category, entry.Action, entry.Target = privops.CategoryEnv, er.Action, er.Name
		entry.Summary = privops.FormatEnvAuditSummary(er)
		if _, err := r.policy.CheckCategory(r.sid, privops.CategoryEnv); err != nil {
			return refuse(err)
		}
		if err := r.audit.WritePre(entry); err != nil {
			return refuse(privops.NewRefusal(privops.RefusalAuditFailed, entry.Category, err.Error()))
		}
		res, err := r.envCtrl.Execute(ctx, r.sid, er)
		if err != nil {
			return refuse(err)
		}
		entry.Outcome, entry.RollbackID = privops.OutcomeSucceeded, res.RollbackID
		_ = r.audit.WritePost(entry)
		return &servwire.Answer{Protocol: servwire.Protocol, OK: true, PrivEnv: &res}

	case servwire.OpPrivFirewall:
		fr := *req.PrivFirewall
		entry.Category, entry.Action, entry.Target = privops.CategoryFirewall, fr.Action, fr.Name
		entry.Summary = privops.FormatFirewallAuditSummary(fr)
		if _, err := r.policy.CheckCategory(r.sid, privops.CategoryFirewall); err != nil {
			return refuse(err)
		}
		if err := r.audit.WritePre(entry); err != nil {
			return refuse(privops.NewRefusal(privops.RefusalAuditFailed, entry.Category, err.Error()))
		}
		res, err := (&privops.FirewallController{Backend: r.firewall}).Execute(ctx, r.sid, fr)
		if err != nil {
			return refuse(err)
		}
		entry.Outcome = privops.OutcomeSucceeded
		_ = r.audit.WritePost(entry)
		return &servwire.Answer{Protocol: servwire.Protocol, OK: true, PrivFirewall: &res}

	case servwire.OpPrivHosts:
		hr := *req.PrivHosts
		entry.Category, entry.Action, entry.Target = privops.CategoryHosts, hr.Action, hr.BlockID
		entry.Summary = privops.FormatHostsAuditSummary(hr)
		if _, err := r.policy.CheckCategory(r.sid, privops.CategoryHosts); err != nil {
			return refuse(err)
		}
		if err := r.audit.WritePre(entry); err != nil {
			return refuse(privops.NewRefusal(privops.RefusalAuditFailed, entry.Category, err.Error()))
		}
		res, err := r.hostsCtrl.Execute(ctx, r.sid, hr)
		if err != nil {
			return refuse(err)
		}
		entry.Outcome, entry.RollbackID = privops.OutcomeSucceeded, res.RollbackID
		_ = r.audit.WritePost(entry)
		return &servwire.Answer{Protocol: servwire.Protocol, OK: true, PrivHosts: &res}

	case servwire.OpPrivInstaller:
		ir := *req.PrivInstaller
		entry.Category, entry.Action, entry.Target, entry.Checksum = privops.CategoryInstaller, "install", ir.Path, ir.SHA256
		entry.Summary = privops.FormatInstallerAuditSummary(ir, "")
		if _, err := r.policy.CheckCategory(r.sid, privops.CategoryInstaller); err != nil {
			return refuse(err)
		}
		if err := r.audit.WritePre(entry); err != nil {
			return refuse(privops.NewRefusal(privops.RefusalAuditFailed, entry.Category, err.Error()))
		}
		res, err := r.instCtrl.Execute(ctx, r.sid, ir)
		if err != nil {
			return refuse(err)
		}
		entry.Outcome = privops.OutcomeSucceeded
		_ = r.audit.WritePost(entry)
		return &servwire.Answer{Protocol: servwire.Protocol, OK: true, PrivInstaller: &res}

	case servwire.OpPrivElevatedRun:
		er := *req.PrivElevatedRun
		entry.Category, entry.Action, entry.Target, entry.Checksum = privops.CategoryElevatedRun, privops.ElevatedRunActionRun, er.Program, er.SHA256
		entry.Summary = privops.FormatElevatedRunAuditSummary(er, "", "", "")
		prep, err := r.elevCtrl.Prepare(ctx, r.sid, er)
		if prep.Program != "" {
			entry.Target = prep.Program
		}
		if prep.SHA256 != "" {
			entry.Checksum = prep.SHA256
		}
		if err != nil {
			return refuse(err)
		}
		entry.Summary = prep.AuditSummary
		if err := r.audit.WritePre(entry); err != nil {
			return refuse(privops.NewRefusal(privops.RefusalAuditFailed, entry.Category, err.Error()))
		}
		res, err := r.elevCtrl.RunPrepared(ctx, prep)
		if err != nil {
			return refuse(err)
		}
		entry.Outcome = privops.OutcomeSucceeded
		_ = r.audit.WritePost(entry)
		return &servwire.Answer{Protocol: servwire.Protocol, OK: true, PrivElevatedRun: &res}

	case servwire.OpPrivRollback:
		rr := *req.PrivRollback
		entry.Action, entry.Target = "rollback-"+rr.Action, rr.SnapshotID
		switch strings.ToLower(strings.TrimSpace(rr.Action)) {
		case "list":
			if !r.policy.ReadUser(r.sid).AnyEnabled() {
				return refuse(privops.NewSwitchOffRefusal(privops.CategoryServices, r.sid, false))
			}
			if err := r.audit.WritePre(entry); err != nil {
				return refuse(privops.NewRefusal(privops.RefusalAuditFailed, "", err.Error()))
			}
			all, err := r.snapshots.List()
			if err != nil {
				return refuse(err)
			}
			res := &privops.RollbackResult{Action: "list"}
			for _, s := range all {
				if s.CallerSID != r.sid {
					continue
				}
				info := privops.RollbackInfo{ID: s.ID, CreatedAt: s.CreatedAt.Format(time.RFC3339), Category: s.Category, Action: s.Action, Target: s.Target, Restored: s.Restored}
				res.Snapshots = append(res.Snapshots, info)
			}
			entry.Outcome = privops.OutcomeSucceeded
			_ = r.audit.WritePost(entry)
			return &servwire.Answer{Protocol: servwire.Protocol, OK: true, PrivRollback: res}
		case "restore":
			snap, err := r.snapshots.Load(rr.SnapshotID)
			if err != nil {
				return refuse(err)
			}
			entry.Category = snap.Category
			entry.Target = snap.Target
			if _, err := r.policy.CheckCategory(r.sid, snap.Category); err != nil {
				return refuse(err)
			}
			if err := r.audit.WritePre(entry); err != nil {
				return refuse(privops.NewRefusal(privops.RefusalAuditFailed, snap.Category, err.Error()))
			}
			switch snap.Category {
			case privops.CategoryServices:
				_, err = (&privops.ServiceController{SCM: r.scm, Snapshots: r.snapshots, PollInterval: time.Millisecond}).Execute(ctx, r.sid, privops.ServiceRequest{Action: "restore", SnapshotID: snap.ID})
			case privops.CategoryEnv:
				_, err = r.envCtrl.Execute(ctx, r.sid, privops.EnvRequest{Action: "restore", SnapshotID: snap.ID})
			case privops.CategoryHosts:
				_, err = r.hostsCtrl.Execute(ctx, r.sid, privops.HostsRequest{Action: "restore", SnapshotID: snap.ID})
			}
			if err != nil {
				return refuse(err)
			}
			entry.Outcome, entry.RollbackID = privops.OutcomeSucceeded, snap.ID
			_ = r.audit.WritePost(entry)
			return &servwire.Answer{Protocol: servwire.Protocol, OK: true, PrivRollback: &privops.RollbackResult{
				Action:   "restore",
				Restored: &privops.RollbackRecord{ID: snap.ID, Category: snap.Category, Action: snap.Action, Target: snap.Target, Restored: true},
			}}
		}
	}
	return refuse(privops.NewRefusal(privops.RefusalBadRequest, "", "unknown op"))
}

func (r *privOpsE2ERig) setCategory(cat privops.Category, enabled bool) {
	r.t.Helper()
	valName, ok := privops.CategoryRegistryValue(cat)
	if !ok {
		r.t.Fatalf("unknown category %q", cat)
	}
	k, _, err := registry.CreateKey(registry.CURRENT_USER, r.policyKey, registry.SET_VALUE|registry.WOW64_64KEY)
	if err != nil {
		r.t.Fatal(err)
	}
	defer k.Close()
	var v uint32
	if enabled {
		v = 1
	}
	if err := k.SetDWordValue(valName, v); err != nil {
		r.t.Fatal(err)
	}
}

func (r *privOpsE2ERig) setAllowEntry(name, program, sha256Hex string, allowArgs bool) {
	r.t.Helper()
	k, _, err := registry.CreateKey(registry.CURRENT_USER, r.policyKey+`\ElevatedAllowList\`+name, registry.SET_VALUE|registry.WOW64_64KEY)
	if err != nil {
		r.t.Fatal(err)
	}
	defer k.Close()
	if err := k.SetStringValue("Program", program); err != nil {
		r.t.Fatal(err)
	}
	if sha256Hex != "" {
		if err := k.SetStringValue("SHA256", sha256Hex); err != nil {
			r.t.Fatal(err)
		}
	}
	var aa uint32
	if allowArgs {
		aa = 1
	}
	if err := k.SetDWordValue("AllowArgs", aa); err != nil {
		r.t.Fatal(err)
	}
}

func (r *privOpsE2ERig) runCLI(args ...string) (map[string]interface{}, error) {
	r.t.Helper()
	resetRunOutcome()
	hl := NewHistoryLogger(append([]string{"filedo", "priv"}, args...))
	hl.enabled = false
	err := handlePrivCommand(args, hl)
	data := currentRun.data
	return data, err
}

func (r *privOpsE2ERig) auditEntries() []privops.AuditEntry {
	r.t.Helper()
	entries, damaged, err := privops.ReadAudit(r.auditDir)
	if err != nil || damaged != 0 {
		r.t.Fatalf("ReadAudit: damaged=%d err=%v", damaged, err)
	}
	return entries
}

func (r *privOpsE2ERig) readScratchEnv(name string) (val string, exists bool) {
	r.t.Helper()
	k, err := registry.OpenKey(registry.CURRENT_USER, r.envKey, registry.QUERY_VALUE|registry.WOW64_64KEY)
	if err != nil {
		r.t.Fatal(err)
	}
	defer k.Close()
	v, _, err := k.GetStringValue(name)
	if err != nil {
		return "", false
	}
	return v, true
}

func sha256File(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// Criterion 1: With all switches off, MCP hides `privileged` from tools/list,
// and both CLI and MCP return a clear "switched off" refusal naming the exact
// controlling switch and admin script, with zero machine changes.
func TestPrivOpsE2EAllSwitchesOff(t *testing.T) {
	rig := newPrivOpsE2ERig(t)

	if slices.Contains(rig.mcp.toolNames(), mcpPrivOpsToolName) {
		t.Fatalf("privileged must be hidden from tools/list while all switches are off")
	}

	// CLI refusal
	data, err := rig.runCLI("service", "restart", "scratchsvc")
	if failureExitCode(err) != 12 || jsonRefusalReason(err) != reasonSwitchOff {
		t.Fatalf("CLI service restart: code=%d reason=%q err=%v", failureExitCode(err), jsonRefusalReason(err), err)
	}
	for _, needle := range []string{"CategoryServices", `HKLM\Software\FileDO\PrivilegedOps\Users\` + rig.sid, "scripts/priv-ops.ps1"} {
		if !strings.Contains(err.Error(), needle) {
			t.Errorf("CLI refusal %q missing %q", err.Error(), needle)
		}
	}
	if data["privRefusal"] == nil {
		t.Errorf("CLI refusal missing structured privRefusal data")
	}

	// MCP refusal while hidden
	ans, isErr := rig.mcp.call(mcpPrivOpsToolName, map[string]interface{}{
		"operation": "elevated_run",
		"program":   `C:\Tools\demo.exe`,
	})
	if !isErr || ans["exitCode"] != float64(12) || ans["reason"] != reasonSwitchOff {
		t.Fatalf("MCP elevated_run while off: isErr=%v ans=%v", isErr, ans)
	}
	if msg, _ := ans["message"].(string); !strings.Contains(msg, "CategoryElevatedRun") || !strings.Contains(msg, "scripts/priv-ops.ps1") {
		t.Errorf("MCP refusal %q missing controlling switch info", msg)
	}

	if rig.scm.opened != 0 || rig.runner.count() != 0 {
		t.Fatalf("switched-off calls reached backend: scm.opened=%d runner=%d", rig.scm.opened, rig.runner.count())
	}
}

// Criterion 2: With only `services` enabled, service restart succeeds with
// pre+post audit entries, while `firewall` and `env` remain refused.
func TestPrivOpsE2EOnlyServicesEnabled(t *testing.T) {
	rig := newPrivOpsE2ERig(t)
	rig.setCategory(privops.CategoryServices, true)

	if !slices.Contains(rig.mcp.toolNames(), mcpPrivOpsToolName) {
		t.Fatalf("privileged should appear in tools/list when services switch is on")
	}

	before := len(rig.auditEntries())
	_, err := rig.runCLI("service", "restart", "scratchsvc")
	if err != nil {
		t.Fatalf("CLI service restart failed: %v", err)
	}
	if rig.scm.stops != 1 || rig.scm.starts != 1 {
		t.Fatalf("expected 1 stop and 1 start, got stops=%d starts=%d", rig.scm.stops, rig.scm.starts)
	}
	entries := rig.auditEntries()[before:]
	if len(entries) < 2 || entries[0].Phase != privops.PhasePre || entries[1].Phase != privops.PhasePost || entries[1].Outcome != privops.OutcomeSucceeded {
		t.Fatalf("expected pre+post succeeded audit entries, got %+v", entries)
	}

	// firewall and env remain refused
	if _, err := rig.runCLI("firewall", "list"); failureExitCode(err) != 12 || jsonRefusalReason(err) != reasonSwitchOff || !strings.Contains(err.Error(), "CategoryFirewall") {
		t.Errorf("firewall list should be switched off: code=%d reason=%q err=%v", failureExitCode(err), jsonRefusalReason(err), err)
	}
	ans, isErr := rig.mcp.call(mcpPrivOpsToolName, map[string]interface{}{
		"operation": "env", "action": "set", "name": "FOO", "value": "bar",
	})
	if !isErr || ans["exitCode"] != float64(12) || ans["reason"] != reasonSwitchOff || !strings.Contains(ans["message"].(string), "CategoryEnv") {
		t.Errorf("MCP env set should be switched off: isErr=%v ans=%v", isErr, ans)
	}
}

// Criterion 3: Updating a machine environment variable and a managed hosts
// block saves prior state and rollback restores exact prior values.
func TestPrivOpsE2EEnvAndHostsRollback(t *testing.T) {
	rig := newPrivOpsE2ERig(t)
	rig.setCategory(privops.CategoryEnv, true)
	rig.setCategory(privops.CategoryHosts, true)

	// Seed existing env var in scratch hive.
	ek, err := registry.OpenKey(registry.CURRENT_USER, rig.envKey, registry.SET_VALUE|registry.WOW64_64KEY)
	if err != nil {
		t.Fatal(err)
	}
	if err := ek.SetStringValue("FILEDO_E2E_VAR", "prior-value"); err != nil {
		_ = ek.Close()
		t.Fatal(err)
	}
	_ = ek.Close()

	// Update env var via CLI
	envData, err := rig.runCLI("env", "set", "FILEDO_E2E_VAR", "new-value")
	if err != nil {
		t.Fatalf("CLI env set: %v", err)
	}
	envSnapID, _ := envData["rollbackId"].(string)
	if envSnapID == "" {
		t.Fatalf("env set returned no rollbackId: %v", envData)
	}
	if got, ok := rig.readScratchEnv("FILEDO_E2E_VAR"); !ok || got != "new-value" {
		t.Fatalf("env after set = (%q, %v), want new-value", got, ok)
	}

	// Update managed hosts block via CLI
	origHostsBytes, err := os.ReadFile(rig.hostsPath)
	if err != nil {
		t.Fatal(err)
	}
	hostsData, err := rig.runCLI("hosts", "set", "e2e-block", "--entry", "127.0.0.1=app.local,api.local")
	if err != nil {
		t.Fatalf("CLI hosts set: %v", err)
	}
	hostsSnapID, _ := hostsData["rollbackId"].(string)
	if hostsSnapID == "" {
		t.Fatalf("hosts set returned no rollbackId: %v", hostsData)
	}
	updatedHosts, err := os.ReadFile(rig.hostsPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(updatedHosts), "app.local") || !strings.Contains(string(updatedHosts), "api.local") {
		t.Fatalf("hosts missing new entries: %q", string(updatedHosts))
	}

	// Rollback list shows both snapshots
	listAns, isErr := rig.mcp.call(mcpPrivOpsToolName, map[string]interface{}{"operation": "rollback", "action": "list"})
	if isErr {
		t.Fatalf("MCP rollback list failed: %v", listAns)
	}
	rawList, _ := json.Marshal(listAns["data"])
	if !strings.Contains(string(rawList), envSnapID) || !strings.Contains(string(rawList), hostsSnapID) {
		t.Fatalf("rollback list missing snapshots: %s", string(rawList))
	}

	// Rollback env via CLI
	if _, err := rig.runCLI("rollback", envSnapID); err != nil {
		t.Fatalf("CLI rollback env: %v", err)
	}
	if got, ok := rig.readScratchEnv("FILEDO_E2E_VAR"); !ok || got != "prior-value" {
		t.Fatalf("env after rollback = (%q, %v), want prior-value", got, ok)
	}

	// Rollback hosts via MCP
	restoreAns, isErr := rig.mcp.call(mcpPrivOpsToolName, map[string]interface{}{
		"operation":  "rollback",
		"action":     "restore",
		"snapshotId": hostsSnapID,
	})
	if isErr || restoreAns["exitCode"] != float64(0) {
		t.Fatalf("MCP rollback hosts failed: isErr=%v ans=%v", isErr, restoreAns)
	}
	restoredHosts, err := os.ReadFile(rig.hostsPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(restoredHosts) != string(origHostsBytes) {
		t.Fatalf("hosts mismatch after rollback:\ngot:  %q\nwant: %q", string(restoredHosts), string(origHostsBytes))
	}
}

// Criterion 4: Unlisted or tampered (wrong-checksum) executables via
// elevated-run are refused before any process starts, and refusals appear in
// the audit log.
func TestPrivOpsE2EElevatedRunUnlistedAndTampered(t *testing.T) {
	rig := newPrivOpsE2ERig(t)
	rig.setCategory(privops.CategoryElevatedRun, true)

	listed := filepath.Join(rig.dataDir, "approved.exe")
	other := filepath.Join(rig.dataDir, "unlisted.exe")
	if err := os.WriteFile(listed, []byte("good-binary"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(other, []byte("other-binary"), 0o600); err != nil {
		t.Fatal(err)
	}
	goodSHA := sha256File(t, listed)
	rig.setAllowEntry("goodtool", listed, goodSHA, true)

	// Unlisted executable refused before spawn
	before := len(rig.auditEntries())
	if _, err := rig.runCLI("run", other); failureExitCode(err) != 12 || jsonRefusalReason(err) != reasonUnlisted {
		t.Fatalf("unlisted run: code=%d reason=%q err=%v", failureExitCode(err), jsonRefusalReason(err), err)
	}
	if rig.runner.count() != 0 {
		t.Fatalf("unlisted executable started")
	}
	entries := rig.auditEntries()[before:]
	if len(entries) == 0 || entries[len(entries)-1].Phase != privops.PhaseRefused || entries[len(entries)-1].Outcome != privops.RefusalUnlisted {
		t.Fatalf("expected refused unlisted audit entry, got %+v", entries)
	}

	// Tamper binary so pinned SHA-256 no longer matches
	if err := os.WriteFile(listed, []byte("tampered-binary"), 0o600); err != nil {
		t.Fatal(err)
	}
	before = len(rig.auditEntries())
	ans, isErr := rig.mcp.call(mcpPrivOpsToolName, map[string]interface{}{
		"operation": "elevated_run",
		"program":   listed,
		"args":      []string{"--check"},
	})
	if !isErr || ans["exitCode"] != float64(12) || ans["reason"] != reasonChecksumMismatch {
		t.Fatalf("tampered run: isErr=%v ans=%v", isErr, ans)
	}
	if rig.runner.count() != 0 {
		t.Fatalf("tampered executable started")
	}
	entries = rig.auditEntries()[before:]
	if len(entries) == 0 || entries[len(entries)-1].Phase != privops.PhaseRefused || entries[len(entries)-1].Outcome != privops.RefusalChecksumMismatch {
		t.Fatalf("expected refused checksum-mismatch audit entry, got %+v", entries)
	}

	// Restore matching bytes -> succeeds
	if err := os.WriteFile(listed, []byte("good-binary"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := rig.runCLI("run", listed, "--", "--version"); err != nil {
		t.Fatalf("matching elevated run failed: %v", err)
	}
	if rig.runner.count() != 1 {
		t.Fatalf("expected 1 successful run, got %d", rig.runner.count())
	}
}

// Covers firewall add/list/remove, installer run (good + bad SHA-256),
// service startup + restore, status, and CLI guardrails.
func TestPrivOpsE2EFirewallInstallerAndCLIGuards(t *testing.T) {
	rig := newPrivOpsE2ERig(t)
	rig.setCategory(privops.CategoryFirewall, true)
	rig.setCategory(privops.CategoryInstaller, true)
	rig.setCategory(privops.CategoryServices, true)

	// status reports effective switches
	stData, err := rig.runCLI("status")
	if err != nil || stData["callerSid"] != rig.sid {
		t.Fatalf("status failed: data=%v err=%v", stData, err)
	}

	// firewall add/list/remove
	if _, err := rig.runCLI("firewall", "add", "TestRule", "--direction", "in", "--action", "allow", "--protocol", "tcp", "--local-ports", "8080"); err != nil {
		t.Fatalf("firewall add: %v", err)
	}
	fwData, err := rig.runCLI("firewall", "list")
	if err != nil {
		t.Fatalf("firewall list: %v", err)
	}
	rawFW, _ := json.Marshal(fwData["rules"])
	if !strings.Contains(string(rawFW), "TestRule") {
		t.Fatalf("firewall list missing TestRule: %s", string(rawFW))
	}
	if _, err := rig.runCLI("firewall", "remove", "TestRule"); err != nil {
		t.Fatalf("firewall remove: %v", err)
	}

	// installer run: bad SHA refused, good SHA succeeds
	inst := filepath.Join(rig.dataDir, "setup.msi")
	if err := os.WriteFile(inst, []byte("installer-bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	goodSHA := sha256File(t, inst)
	badSHA := strings.Repeat("0", 64)
	if _, err := rig.runCLI("installer", "run", inst, "--sha256", badSHA); failureExitCode(err) != 12 || jsonRefusalReason(err) != reasonChecksumMismatch {
		t.Fatalf("installer bad SHA: code=%d reason=%q err=%v", failureExitCode(err), jsonRefusalReason(err), err)
	}
	if rig.runner.count() != 0 {
		t.Fatalf("tampered installer started")
	}
	if _, err := rig.runCLI("installer", "run", inst, "--sha256", goodSHA, "--", "/qn"); err != nil {
		t.Fatalf("installer valid SHA: %v", err)
	}
	if rig.runner.count() != 1 {
		t.Fatalf("expected 1 installer run, got %d", rig.runner.count())
	}

	// service startup + restore
	svcData, err := rig.runCLI("service", "startup", "scratchsvc", "automatic")
	if err != nil {
		t.Fatalf("service startup: %v", err)
	}
	svcSnap, _ := svcData["rollbackId"].(string)
	if svcSnap == "" || rig.scm.start != mgr.StartAutomatic {
		t.Fatalf("expected automatic + rollbackId, got start=%d data=%v", rig.scm.start, svcData)
	}
	if _, err := rig.runCLI("service", "restore", svcSnap); err != nil {
		t.Fatalf("service restore: %v", err)
	}
	if rig.scm.start != mgr.StartManual {
		t.Fatalf("expected restored manual startup, got %d", rig.scm.start)
	}

	// --dry-run refused
	savedDry := activeDryRun()
	setActiveDryRun(DryRunOptions{DryRun: true})
	_, err = rig.runCLI("status")
	setActiveDryRun(savedDry)
	if failureExitCode(err) != 10 {
		t.Fatalf("expected exit 10 on --dry-run, got %d (%v)", failureExitCode(err), err)
	}
}
