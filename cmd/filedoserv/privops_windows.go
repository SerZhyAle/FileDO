//go:build windows

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"filedo/privops"
	"filedo/servwire"

	"golang.org/x/sys/windows"
)

const (
	privAuditFolder    = "priv-audit"
	privSnapshotFolder = "priv-snapshots"

	privTypedTimeout = 2 * time.Minute
	// The run controllers enforce their own shorter limit; this is the ceiling.
	privRunTimeout  = (privops.MaxElevatedTimeoutSeconds + 60) * time.Second
	privGateWait    = 30 * time.Second
	anonymousSID    = "S-1-5-7"
	privRestoreVerb = "restore"
)

// privileged is what the privileged operations of the service work with.
type privileged struct {
	audit     *privops.AuditLog
	snapshots *privops.SnapshotStore // nil: nothing that needs a snapshot is done
	policy    privops.PolicySource
	services  *privops.ServiceController
	env       *privops.EnvController
	firewall  *privops.FirewallController
	hosts     *privops.HostsController
	installer *privops.InstallerController
	elevated  *privops.ElevatedRunController
	gate      chan struct{} // one change at a time
}

// openPrivileged opens the audit log and the snapshots of the data folder. The
// result is usable also with an error: what cannot be noted is refused.
func openPrivileged(data string, noAdmin bool) (*privileged, error) {
	audit, err := privops.OpenAuditLog(filepath.Join(data, privAuditFolder), time.Now)
	snapshots, snapErr := privops.OpenSnapshotStore(filepath.Join(data, privSnapshotFolder), time.Now)
	if err == nil {
		err = snapErr
	}
	elevated := privops.DefaultElevatedRunController(noAdmin)
	return &privileged{
		audit:     audit,
		snapshots: snapshots,
		policy:    privops.DefaultPolicySource(noAdmin),
		services:  privops.DefaultServiceController(snapshots),
		env:       privops.DefaultEnvController(snapshots),
		firewall:  privops.DefaultFirewallController(),
		hosts:     privops.DefaultHostsController(snapshots),
		installer: privops.DefaultInstallerController(),
		elevated:  elevated,
		gate:      make(chan struct{}, 1),
	}, err
}

// privCall is one privileged request being answered.
type privCall struct {
	v     *volumeSet
	p     *privileged
	entry privops.AuditEntry
}

// callerSID is the account of the pipe's impersonation token; a missing or
// anonymous one is refused.
func callerSID(caller windows.Token) (string, bool) {
	if caller == 0 {
		return "", false
	}
	user, err := caller.GetTokenUser()
	if err != nil {
		return "", false
	}
	sid := user.User.Sid.String()
	return sid, sid != anonymousSID && privops.ValidateSID(sid) == nil
}

// privileged answers one privileged operation. Nothing is done without its
// audit line, and every refusal is noted too.
func (v *volumeSet) privileged(ctx context.Context, req *servwire.Request, caller windows.Token) *servwire.Answer {
	p := v.priv
	if p == nil || p.audit == nil {
		return privRefused(privops.NewRefusal(privops.RefusalAuditFailed, "", "the privileged audit log is not open"))
	}
	c := &privCall{v: v, p: p}
	c.entry = privops.AuditEntry{CallerProgram: callerProgram(servwire.ClientPID(ctx))}
	c.describe(req)
	sid, ok := callerSID(caller)
	if !ok {
		return c.refuse(privops.NewRefusal(privops.RefusalNotAllowed, c.entry.Category, "the caller's account cannot be established"))
	}
	c.entry.CallerSID = sid
	policy := p.policy
	policy.NoAdminQueries = v.noAdmin

	switch req.Op {
	case servwire.OpPrivStatus:
		// Answered also under the master switch: the result says that it is on.
		status := policy.ReadUser(sid).Status()
		return c.act(ctx, false, 0, func(context.Context) (*servwire.Answer, string, error) {
			return &servwire.Answer{PrivStatus: &status}, "", nil
		})
	case servwire.OpPrivRollback:
		return c.rollback(ctx, policy, sid, *req.PrivRollback)
	}

	if _, err := policy.CheckCategory(sid, c.entry.Category); err != nil {
		return c.refuse(err)
	}
	switch req.Op {
	case servwire.OpPrivService:
		r := *req.PrivService
		if err := c.owned(sid, r.Action, r.SnapshotID); err != nil {
			return c.refuse(err)
		}
		return c.act(ctx, true, privTypedTimeout, func(ctx context.Context) (*servwire.Answer, string, error) {
			res, err := p.services.Execute(ctx, sid, r)
			return &servwire.Answer{PrivService: &res}, res.RollbackID, err
		})
	case servwire.OpPrivEnv:
		r := *req.PrivEnv
		if err := c.owned(sid, r.Action, r.SnapshotID); err != nil {
			return c.refuse(err)
		}
		return c.act(ctx, true, privTypedTimeout, func(ctx context.Context) (*servwire.Answer, string, error) {
			res, err := p.env.Execute(ctx, sid, r)
			return &servwire.Answer{PrivEnv: &res}, res.RollbackID, err
		})
	case servwire.OpPrivFirewall:
		r := *req.PrivFirewall
		changes := !strings.EqualFold(strings.TrimSpace(r.Action), "list")
		return c.act(ctx, changes, privTypedTimeout, func(ctx context.Context) (*servwire.Answer, string, error) {
			res, err := p.firewall.Execute(ctx, sid, r)
			return &servwire.Answer{PrivFirewall: &res}, "", err
		})
	case servwire.OpPrivHosts:
		r := *req.PrivHosts
		if err := c.owned(sid, r.Action, r.SnapshotID); err != nil {
			return c.refuse(err)
		}
		return c.act(ctx, true, privTypedTimeout, func(ctx context.Context) (*servwire.Answer, string, error) {
			res, err := p.hosts.Execute(ctx, sid, r)
			return &servwire.Answer{PrivHosts: &res}, res.RollbackID, err
		})
	case servwire.OpPrivInstaller:
		r := *req.PrivInstaller
		return c.act(ctx, true, privRunTimeout, func(ctx context.Context) (*servwire.Answer, string, error) {
			res, err := p.installer.Execute(ctx, sid, r)
			if err == nil && (res.ExitCode != 0 || res.TimedOut) {
				c.entry.Outcome = privops.OutcomeFailed
			}
			return &servwire.Answer{PrivInstaller: &res}, "", err
		})
	case servwire.OpPrivElevatedRun:
		// Everything is verified before the line, so it carries the checksum of
		// what is about to start. The turn is taken first: nothing may wait
		// between the checksum and the start.
		done, busy := c.turn(ctx)
		if busy != nil {
			return busy
		}
		defer done()
		prep, err := p.elevatedFor(policy).Prepare(ctx, sid, *req.PrivElevatedRun)
		if prep.Program != "" {
			c.entry.Target = prep.Program
		}
		if prep.SHA256 != "" {
			c.entry.Checksum = prep.SHA256
		}
		if err != nil {
			return c.refuse(err)
		}
		c.entry.Summary = prep.AuditSummary
		return c.act(ctx, false, privRunTimeout, func(ctx context.Context) (*servwire.Answer, string, error) {
			res, err := p.elevated.RunPrepared(ctx, prep)
			if err == nil && (res.ExitCode != 0 || res.TimedOut) {
				c.entry.Outcome = privops.OutcomeFailed
			}
			return &servwire.Answer{PrivElevatedRun: &res}, "", err
		})
	}
	return c.refuse(privops.NewRefusal(privops.RefusalBadRequest, "", "unknown privileged operation"))
}

// elevatedFor is the elevated-run controller under the policy of this request.
func (p *privileged) elevatedFor(policy privops.PolicySource) *privops.ElevatedRunController {
	c := *p.elevated
	c.Policy = policy
	return &c
}

// describe fills what the audit line says about the request.
func (c *privCall) describe(req *servwire.Request) {
	e := &c.entry
	switch {
	case req.PrivService != nil:
		r := *req.PrivService
		e.Category, e.Action, e.Target = privops.CategoryServices, r.Action, r.Name
		e.Summary = privops.FormatServiceAuditSummary(r)
	case req.PrivEnv != nil:
		r := *req.PrivEnv
		e.Category, e.Action, e.Target = privops.CategoryEnv, r.Action, r.Name
		e.Summary = privops.FormatEnvAuditSummary(r)
	case req.PrivFirewall != nil:
		r := *req.PrivFirewall
		e.Category, e.Action, e.Target = privops.CategoryFirewall, r.Action, r.Name
		e.Summary = privops.FormatFirewallAuditSummary(r)
	case req.PrivHosts != nil:
		r := *req.PrivHosts
		e.Category, e.Action, e.Target = privops.CategoryHosts, r.Action, r.BlockID
		e.Summary = privops.FormatHostsAuditSummary(r)
	case req.PrivInstaller != nil:
		r := *req.PrivInstaller
		e.Category, e.Action, e.Target, e.Checksum = privops.CategoryInstaller, "install", r.Path, r.SHA256
		e.Summary = privops.FormatInstallerAuditSummary(r, "")
	case req.PrivElevatedRun != nil:
		r := *req.PrivElevatedRun
		e.Category, e.Action, e.Target, e.Checksum = privops.CategoryElevatedRun, privops.ElevatedRunActionRun, r.Program, r.SHA256
		e.Summary = privops.FormatElevatedRunAuditSummary(r, "", "", "")
	case req.PrivRollback != nil:
		e.Action, e.Target = "rollback-"+req.PrivRollback.Action, req.PrivRollback.SnapshotID
	default:
		e.Action = "status"
	}
}

// owned refuses to restore a snapshot another account's change left behind.
func (c *privCall) owned(sid, action, snapshotID string) error {
	if !strings.EqualFold(strings.TrimSpace(action), privRestoreVerb) {
		return nil
	}
	_, err := c.snapshot(sid, strings.TrimSpace(snapshotID))
	return err
}

func (c *privCall) snapshot(sid, id string) (privops.Snapshot, error) {
	if c.p.snapshots == nil {
		return privops.Snapshot{}, privops.NewRefusal(privops.RefusalFailed, c.entry.Category, "the snapshot store is not open")
	}
	snap, err := c.p.snapshots.Load(id)
	if err != nil {
		return snap, privops.NewRefusal(privops.RefusalFailed, c.entry.Category, fmt.Sprintf("snapshot %q cannot be read", id))
	}
	if snap.CallerSID != sid {
		return snap, privops.NewRefusal(privops.RefusalNotOwned, snap.Category,
			fmt.Sprintf("snapshot %q was not saved for this account", id))
	}
	return snap, nil
}

// rollback lists the caller's snapshots or restores one of them, under the
// switch of the category that saved it.
func (c *privCall) rollback(ctx context.Context, policy privops.PolicySource, sid string, r privops.RollbackRequest) *servwire.Answer {
	switch strings.ToLower(strings.TrimSpace(r.Action)) {
	case "list":
		if !policy.ReadUser(sid).AnyEnabled() {
			ref := privops.NewSwitchOffRefusal(privops.CategoryServices, sid, policy.NoAdminQueries)
			if !policy.NoAdminQueries {
				ref.Category, ref.SwitchName = "", "Category*"
				ref.Detail = fmt.Sprintf("rollback is refused: every privileged category is switched off for this account (%s); only the owner enables one via %s",
					ref.SwitchPath, privops.AdminScriptDisplay)
			}
			return c.refuse(ref)
		}
		return c.act(ctx, false, 0, func(context.Context) (*servwire.Answer, string, error) {
			res := &privops.RollbackResult{Action: "list"}
			if c.p.snapshots == nil {
				return nil, "", privops.NewRefusal(privops.RefusalFailed, "", "the snapshot store is not open")
			}
			all, err := c.p.snapshots.List()
			for _, s := range all {
				if s.CallerSID != sid {
					continue
				}
				info := privops.RollbackInfo{ID: s.ID, CreatedAt: s.CreatedAt.Format(time.RFC3339), Category: s.Category,
					Action: s.Action, Target: s.Target, Restored: s.Restored}
				if s.RestoredAt != nil {
					info.RestoredAt = s.RestoredAt.Format(time.RFC3339)
				}
				res.Snapshots = append(res.Snapshots, info)
			}
			return &servwire.Answer{PrivRollback: res}, "", err
		})
	case privRestoreVerb:
		snap, err := c.snapshot(sid, strings.TrimSpace(r.SnapshotID))
		c.entry.Category = snap.Category
		if err != nil {
			return c.refuse(err)
		}
		c.entry.Target = snap.Target
		if _, err := policy.CheckCategory(sid, snap.Category); err != nil {
			return c.refuse(err)
		}
		return c.act(ctx, true, privTypedTimeout, func(ctx context.Context) (*servwire.Answer, string, error) {
			var err error
			switch snap.Category {
			case privops.CategoryServices:
				_, err = c.p.services.Execute(ctx, sid, privops.ServiceRequest{Action: privRestoreVerb, SnapshotID: snap.ID})
			case privops.CategoryEnv:
				_, err = c.p.env.Execute(ctx, sid, privops.EnvRequest{Action: privRestoreVerb, SnapshotID: snap.ID})
			case privops.CategoryHosts:
				_, err = c.p.hosts.Execute(ctx, sid, privops.HostsRequest{Action: privRestoreVerb, SnapshotID: snap.ID})
			default:
				err = privops.NewRefusal(privops.RefusalBadRequest, snap.Category, "this category has no restore")
			}
			return &servwire.Answer{PrivRollback: &privops.RollbackResult{Action: privRestoreVerb, Restored: &privops.RollbackRecord{
				ID: snap.ID, Category: snap.Category, Action: snap.Action, Target: snap.Target, Restored: true,
			}}}, snap.ID, err
		})
	}
	return c.refuse(privops.NewRefusal(privops.RefusalBadRequest, "", "rollback action must be list or restore"))
}

// act writes the line before, does the work and writes how it ended. A change
// waits for its turn and runs within its own time limit.
func (c *privCall) act(ctx context.Context, changes bool, limit time.Duration,
	run func(context.Context) (*servwire.Answer, string, error)) *servwire.Answer {
	if changes {
		done, busy := c.turn(ctx)
		if busy != nil {
			return busy
		}
		defer done()
	}
	if limit > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, limit)
		defer cancel()
	}
	if err := c.p.audit.WritePre(c.entry); err != nil {
		return c.auditFailed(err)
	}
	a, rollbackID, err := run(ctx)
	post := c.entry
	post.RollbackID = rollbackID
	if err != nil {
		refusal := asRefusal(err, c.entry.Category)
		post.Outcome = refusal.Code
		write := c.p.audit.WritePost
		switch refusal.Code {
		case privops.RefusalUnlisted, privops.RefusalChecksumMismatch, privops.RefusalNotOwned,
			privops.RefusalNotAllowed, privops.RefusalBadRequest, privops.RefusalOutsideFolder:
			write = c.p.audit.WriteRefused
		}
		c.noteAfter(write(post))
		return privRefused(refusal)
	}
	if post.Outcome == "" {
		post.Outcome = privops.OutcomeSucceeded
	}
	c.noteAfter(c.p.audit.WritePost(post)) // the work is done: its answer is not withheld
	a.Protocol, a.OK = servwire.Protocol, true
	return a
}

// turn waits until no other change runs. It gives back either the function that
// ends the turn or the refusal to answer.
func (c *privCall) turn(ctx context.Context) (func(), *servwire.Answer) {
	wait := time.NewTimer(privGateWait)
	defer wait.Stop()
	select {
	case c.p.gate <- struct{}{}:
		return func() { <-c.p.gate }, nil
	case <-wait.C:
		return nil, c.refuse(privops.NewRefusal(servwire.RefusalBusy, c.entry.Category, "another privileged change is running"))
	case <-ctx.Done():
		return nil, c.refuse(privops.NewRefusal(privops.RefusalFailed, c.entry.Category, "the caller has gone"))
	}
}

// refuse notes a call that is refused before anything is done.
func (c *privCall) refuse(err error) *servwire.Answer {
	refusal := asRefusal(err, c.entry.Category)
	line := c.entry
	line.Outcome = refusal.Code
	if err := c.p.audit.WriteRefused(line); err != nil {
		return c.auditFailed(err)
	}
	return privRefused(refusal)
}

func (c *privCall) auditFailed(err error) *servwire.Answer {
	c.noteAfter(err)
	return privRefused(privops.NewRefusal(privops.RefusalAuditFailed, c.entry.Category,
		"the privileged audit log cannot be written; nothing was done"))
}

func (c *privCall) noteAfter(err error) {
	if err != nil && c.v.logf != nil {
		c.v.logf("priv-audit: %v", withoutPath(err))
	}
}

func asRefusal(err error, cat privops.Category) *privops.RefusalError {
	if r, ok := privops.AsRefusal(err); ok {
		return r
	}
	return privops.NewRefusal(privops.RefusalFailed, cat, privops.SanitizeSummary(err.Error()))
}

// privRefused is the answer of a refusal: a code of the closed list and the
// detail that names the controlling switch.
func privRefused(r *privops.RefusalError) *servwire.Answer {
	code := r.Code
	if code == privops.RefusalOutsideFolder {
		code = servwire.RefusalNotAllowed
	}
	a := servwire.Refuse(code)
	a.PrivRefusal = r
	return a
}

// auditTrail prints the kept privileged audit lines.
func auditTrail(asJSON bool, out io.Writer) error {
	dirs, err := fixedFolders()
	if err != nil {
		return err
	}
	there, err := present(dirs.data)
	if err != nil {
		return err
	}
	if !there {
		return failf(exitNotReady, "the service is not installed")
	}
	return printAudit(filepath.Join(dirs.data, privAuditFolder), asJSON, out)
}

func printAudit(dir string, asJSON bool, out io.Writer) error {
	entries, damaged, err := privops.ReadAudit(dir)
	if err != nil {
		return err
	}
	if asJSON {
		e := json.NewEncoder(out)
		e.SetIndent("", "  ")
		return e.Encode(entries)
	}
	if len(entries) == 0 {
		fmt.Fprintln(out, "No privileged operation was noted.")
	}
	for _, l := range entries {
		fmt.Fprintf(out, "%s  %-7s %-12s %-17s %s  %s  %s\n", l.T.Local().Format("2006-01-02 15:04:05"),
			l.Phase, l.Category, l.Outcome, l.CallerSID, l.CallerProgram, l.Summary)
		if l.Skipped > 0 {
			fmt.Fprintf(out, "%d line(s) of an earlier day had no room.\n", l.Skipped)
		}
	}
	if damaged > 0 {
		fmt.Fprintf(out, "%d damaged line(s) left out.\n", damaged)
	}
	return nil
}
