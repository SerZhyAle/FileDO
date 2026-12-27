//go:build windows

package procstop

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"filedo/procinfo"

	"golang.org/x/sys/windows"
)

const (
	// DefaultWait is the polite WM_CLOSE wait window when Request.Wait <= 0.
	DefaultWait = 3 * time.Second
	// MinWait is the lower bound applied to polite close waits.
	MinWait = 100 * time.Millisecond
	// MaxWait is the upper bound applied to polite close waits.
	MaxWait = 60 * time.Second

	terminateWait = 2 * time.Second
	pollInterval  = 25 * time.Millisecond
	lateRounds    = 20 // how often a tree is read again for children started meanwhile
)

// Request configures one handle-pinned Stop call.
type Request struct {
	PID                 uint32
	ExpectedName        string
	ExpectedNames       []string
	ExpectedStartedAt   time.Time
	StartedHasSubsecond bool
	Tree                bool
	Force               bool
	Wait                time.Duration
	DryRun              bool
	// PathUnder and CmdlineContains narrow the target; a process outside them
	// is left running with ErrOutsidePath or ErrCmdlineMismatch.
	PathUnder       []string
	CmdlineContains string
}

func (r Request) expectedNames() []string {
	var out []string
	if trimmed := strings.TrimSpace(r.ExpectedName); trimmed != "" {
		out = append(out, trimmed)
	}
	for _, n := range r.ExpectedNames {
		if trimmed := strings.TrimSpace(n); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

// Entry reports one process planned, stopped, vanished, still running, or refused.
type Entry struct {
	PID       uint32 `json:"pid"`
	ParentPID uint32 `json:"parentPid,omitempty"`
	Name      string `json:"name,omitempty"`
	StartedAt string `json:"startedAt,omitempty"`
	HasWindow bool   `json:"hasWindow,omitempty"`
	Method    string `json:"method,omitempty"`
	Reason    string `json:"reason,omitempty"`
}

// Result collects every process touched or classified by Stop.
type Result struct {
	DryRun       bool     `json:"dryRun"`
	Target       Identity `json:"target"`
	Planned      []Entry  `json:"planned,omitempty"`
	Stopped      []Entry  `json:"stopped,omitempty"`
	AlreadyGone  []Entry  `json:"alreadyGone,omitempty"`
	StillRunning []Entry  `json:"stillRunning,omitempty"`
	Refused      []Entry  `json:"refused,omitempty"`
}

type pinnedTarget struct {
	handle    windows.Handle
	id        Identity
	closeSent bool
	done      bool
}

func normalizeWait(wait time.Duration) time.Duration {
	if wait <= 0 {
		return DefaultWait
	}
	if wait < MinWait {
		return MinWait
	}
	if wait > MaxWait {
		return MaxWait
	}
	return wait
}

func entryFromIdentity(id Identity, method, reason string) Entry {
	return Entry{
		PID:       id.PID,
		ParentPID: id.ParentPID,
		Name:      id.Name,
		StartedAt: id.StartedAt,
		HasWindow: id.HasWindow,
		Method:    method,
		Reason:    reason,
	}
}

func plannedMethod(hasWindow, force bool) string {
	switch {
	case hasWindow && force:
		return "would-close-then-terminate"
	case hasWindow && !force:
		return "would-close"
	case !hasWindow && force:
		return "would-terminate"
	default:
		return "would-leave-running"
	}
}

func openPinned(pid uint32, wantTerminate bool) (windows.Handle, error) {
	access := uint32(windows.PROCESS_QUERY_LIMITED_INFORMATION | windows.SYNCHRONIZE)
	if wantTerminate {
		access |= windows.PROCESS_TERMINATE
	}
	return windows.OpenProcess(access, false, pid)
}

func classifyAccessDenied(pid uint32, currentPID uint32, currentUserSID *windows.SID) (Identity, error) {
	id := Identity{PID: pid}
	qh, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err == nil {
		defer windows.CloseHandle(qh)
		id, _ = InspectHandle(pid, qh)
		if safetyErr := CheckSafety(pid, qh, id, currentPID, currentUserSID); safetyErr != nil {
			return id, safetyErr
		}
		return id, fmt.Errorf("%w: access denied opening PID %d for stop", ErrRefusedOtherUser, pid)
	}
	var sid uint32
	if windows.ProcessIdToSessionId(pid, &sid) == nil {
		id.SessionID = &sid
		if sid == 0 {
			return id, fmt.Errorf("%w: PID %d runs in Session 0", ErrRefusedSystem, pid)
		}
	}
	return id, fmt.Errorf("%w: access denied opening PID %d", ErrRefusedOtherUser, pid)
}

func isExited(h windows.Handle) bool {
	event, err := windows.WaitForSingleObject(h, 0)
	return err == nil && event == windows.WAIT_OBJECT_0
}

func waitForHandles(ctx context.Context, targets []*pinnedTarget, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for _, t := range targets {
		if !t.done && !waitForOne(ctx, t.handle, time.Until(deadline)) {
			return false
		}
	}
	return true
}

// waitForOne waits on the handle itself, so the exit is seen at once; the wait
// is cut into slices of pollInterval only to notice a cancelled context.
func waitForOne(ctx context.Context, h windows.Handle, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		if isExited(h) {
			return true
		}
		left := time.Until(deadline)
		if left <= 0 || ctx.Err() != nil {
			return false
		}
		slice := uint32(min(left, pollInterval).Milliseconds()) + 1
		if _, err := windows.WaitForSingleObject(h, slice); err != nil {
			return false
		}
	}
}

// pinAll opens the processes of list that may be stopped; the others are named
// in res with the reason.
func pinAll(ctx context.Context, list []procinfo.ProcessEntry, rootID Identity, currentPID uint32, currentUserSID *windows.SID, wantTerminate bool, res *Result) (pinned []*pinnedTarget, err error) {
	for _, d := range list {
		if ctx.Err() != nil {
			return pinned, ctx.Err()
		}
		dh, err := openPinned(d.PID, wantTerminate)
		if err != nil {
			if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
				res.AlreadyGone = append(res.AlreadyGone, Entry{
					PID:       d.PID,
					ParentPID: d.ParentPID,
					Name:      d.Name,
					StartedAt: d.StartedAt,
					Reason:    "exited before pin",
				})
				continue
			}
			if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
				id, classErr := classifyAccessDenied(d.PID, currentPID, currentUserSID)
				if id.Name == "" {
					id.Name = d.Name
				}
				if id.StartedAt == "" {
					id.StartedAt = d.StartedAt
				}
				if id.ParentPID == 0 {
					id.ParentPID = d.ParentPID
				}
				res.Refused = append(res.Refused, entryFromIdentity(id, "", classErr.Error()))
				continue
			}
			res.Refused = append(res.Refused, Entry{
				PID:       d.PID,
				ParentPID: d.ParentPID,
				Name:      d.Name,
				StartedAt: d.StartedAt,
				Reason:    err.Error(),
			})
			continue
		}

		if isExited(dh) {
			windows.CloseHandle(dh)
			res.AlreadyGone = append(res.AlreadyGone, Entry{
				PID:       d.PID,
				ParentPID: d.ParentPID,
				Name:      d.Name,
				StartedAt: d.StartedAt,
				Reason:    "exited before pin",
			})
			continue
		}

		did, _ := InspectHandle(d.PID, dh)
		if d.CreatedUnixNano > 0 && did.CreatedUnixNano > 0 && d.CreatedUnixNano != did.CreatedUnixNano {
			windows.CloseHandle(dh)
			res.AlreadyGone = append(res.AlreadyGone, Entry{
				PID:       d.PID,
				ParentPID: d.ParentPID,
				Name:      d.Name,
				StartedAt: d.StartedAt,
				Reason:    "PID was reused before pin",
			})
			continue
		}
		if rootID.CreatedUnixNano > 0 && did.CreatedUnixNano > 0 && did.CreatedUnixNano < rootID.CreatedUnixNano {
			windows.CloseHandle(dh)
			res.AlreadyGone = append(res.AlreadyGone, Entry{
				PID:       d.PID,
				ParentPID: d.ParentPID,
				Name:      d.Name,
				StartedAt: d.StartedAt,
				Reason:    "PID was reused before pin",
			})
			continue
		}
		if safetyErr := CheckSafety(d.PID, dh, did, currentPID, currentUserSID); safetyErr != nil {
			windows.CloseHandle(dh)
			res.Refused = append(res.Refused, entryFromIdentity(did, "", safetyErr.Error()))
			continue
		}
		pinned = append(pinned, &pinnedTarget{handle: dh, id: did})
	}
	return pinned, nil
}

// lateChildren are the processes that the pinned ones started after the tree
// was read, as a build does while it is being stopped. The open handles keep
// the numbers of the pinned processes from being given to others.
func lateChildren(ctx context.Context, pinned []*pinnedTarget, res *Result) ([]procinfo.ProcessEntry, error) {
	all, _, err := procinfo.Snapshot(ctx, procinfo.SnapshotOptions{})
	if err != nil {
		return nil, err
	}
	known := map[uint32]bool{}
	for _, e := range res.Refused {
		known[e.PID] = true
	}
	listed := map[uint32]bool{}
	for _, e := range all {
		listed[e.PID] = true
	}
	for _, t := range pinned {
		known[t.id.PID] = true
		if !listed[t.id.PID] { // it has ended, its children still name it as their parent
			all = append(all, procinfo.ProcessEntry{PID: t.id.PID, ParentPID: t.id.ParentPID, Name: t.id.Name, CreatedUnixNano: t.id.CreatedUnixNano})
		}
	}
	var late []procinfo.ProcessEntry
	for _, t := range pinned {
		for _, d := range procinfo.DescendantsOf(all, t.id.PID) {
			if !known[d.PID] {
				known[d.PID] = true
				late = append(late, d)
			}
		}
	}
	return late, nil
}

// Stop pins the target process handle first, verifies safety and identity on
// that handle, optionally pins PID-reuse-safe descendants when req.Tree is true,
// and stops targets politely via WM_CLOSE before optional forced termination.
func Stop(ctx context.Context, req Request) (*Result, error) {
	res := &Result{DryRun: req.DryRun}
	if req.PID == 0 {
		return res, fmt.Errorf("%w: PID must be greater than 0", ErrInvalidRequest)
	}
	wantNames := req.expectedNames()
	if len(wantNames) == 0 && req.ExpectedStartedAt.IsZero() {
		return res, fmt.Errorf("%w: ExpectedName or ExpectedStartedAt is required", ErrInvalidRequest)
	}

	var scopeDirs []string
	for _, dir := range req.PathUnder {
		norm, err := NormalizeScopeDir(dir)
		if err != nil {
			return res, err
		}
		scopeDirs = append(scopeDirs, norm)
	}

	currentPID := windows.GetCurrentProcessId()
	currentUserSID, _ := CurrentUserSID()

	if req.PID == 4 {
		err := fmt.Errorf("%w: PID 4", ErrRefusedSystem)
		res.Target = Identity{PID: 4, Name: "System"}
		res.Refused = append(res.Refused, entryFromIdentity(res.Target, "", err.Error()))
		return res, err
	}

	rootHandle, openErr := openPinned(req.PID, !req.DryRun)
	if openErr != nil {
		if errors.Is(openErr, windows.ERROR_INVALID_PARAMETER) {
			res.Target = Identity{PID: req.PID}
			res.AlreadyGone = append(res.AlreadyGone, Entry{PID: req.PID, Reason: "process does not exist"})
			return res, fmt.Errorf("%w: PID %d", ErrNotFound, req.PID)
		}
		if errors.Is(openErr, windows.ERROR_ACCESS_DENIED) {
			id, classErr := classifyAccessDenied(req.PID, currentPID, currentUserSID)
			res.Target = id
			if scopeErr := checkPathScope(id, scopeDirs); scopeErr != nil {
				return res, scopeErr
			}
			if scopeErr := checkCmdlineScope(req.PID, req.CmdlineContains); scopeErr != nil {
				return res, scopeErr
			}
			res.Refused = append(res.Refused, entryFromIdentity(id, "", classErr.Error()))
			return res, classErr
		}
		return res, fmt.Errorf("procstop: open PID %d: %w", req.PID, openErr)
	}

	// A process that has ended but is kept open by another handle still opens,
	// with no readable image name: it is as gone as a PID that does not exist.
	if isExited(rootHandle) {
		windows.CloseHandle(rootHandle)
		res.Target = Identity{PID: req.PID}
		res.AlreadyGone = append(res.AlreadyGone, Entry{PID: req.PID, Reason: "process has already exited"})
		return res, fmt.Errorf("%w: PID %d has already exited", ErrNotFound, req.PID)
	}

	pinned := []*pinnedTarget{}
	defer func() {
		for _, t := range pinned {
			if t.handle != 0 {
				windows.CloseHandle(t.handle)
				t.handle = 0
			}
		}
	}()

	rootID, _ := InspectHandle(req.PID, rootHandle)
	res.Target = rootID
	rootTarget := &pinnedTarget{handle: rootHandle, id: rootID}
	pinned = append(pinned, rootTarget)

	// The scope is read first: a process outside it is spared whatever it is.
	// It only ever narrows, the safety and identity guards still follow.
	if scopeErr := checkPathScope(rootID, scopeDirs); scopeErr != nil {
		return res, scopeErr
	}
	if scopeErr := checkCmdlineScope(req.PID, req.CmdlineContains); scopeErr != nil {
		return res, scopeErr
	}

	if safetyErr := CheckSafety(req.PID, rootHandle, rootID, currentPID, currentUserSID); safetyErr != nil {
		res.Refused = append(res.Refused, entryFromIdentity(rootID, "", safetyErr.Error()))
		return res, safetyErr
	}
	if idErr := CheckIdentityAny(rootID, wantNames, req.ExpectedStartedAt, req.StartedHasSubsecond); idErr != nil {
		return res, idErr
	}

	if req.Tree {
		all, _, snapErr := procinfo.Snapshot(ctx, procinfo.SnapshotOptions{})
		if snapErr != nil {
			return res, snapErr
		}
		found, pinErr := pinAll(ctx, procinfo.DescendantsOf(all, req.PID), rootID, currentPID, currentUserSID, !req.DryRun, res)
		pinned = append(pinned, found...)
		if pinErr != nil {
			return res, pinErr
		}
	}

	if req.DryRun {
		for _, t := range pinned {
			res.Planned = append(res.Planned, entryFromIdentity(t.id, plannedMethod(t.id.HasWindow, req.Force), ""))
		}
		return res, nil
	}

	// Execute leaves-first so children stop before their parent.
	order := make([]*pinnedTarget, len(pinned))
	for i := range pinned {
		order[i] = pinned[len(pinned)-1-i]
	}

	var messaged []*pinnedTarget
	for _, t := range order {
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		if isExited(t.handle) {
			t.done = true
			res.Stopped = append(res.Stopped, entryFromIdentity(t.id, "exited", ""))
			continue
		}
		if t.id.HasWindow && RequestClose(t.id.PID) > 0 {
			t.closeSent = true
			messaged = append(messaged, t)
		}
	}

	if len(messaged) > 0 {
		waitForHandles(ctx, messaged, normalizeWait(req.Wait))
		for _, t := range messaged {
			if !t.done && isExited(t.handle) {
				t.done = true
				res.Stopped = append(res.Stopped, entryFromIdentity(t.id, "close", ""))
			}
		}
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
	}

	for _, t := range order {
		if t.done {
			continue
		}
		if isExited(t.handle) {
			t.done = true
			method := "exited"
			if t.closeSent {
				method = "close"
			}
			res.Stopped = append(res.Stopped, entryFromIdentity(t.id, method, ""))
		}
	}

	for round := 0; ; round++ {
		for _, t := range order {
			if t.done {
				continue
			}
			if ctx.Err() != nil {
				return res, ctx.Err()
			}
			if !req.Force {
				res.StillRunning = append(res.StillRunning, entryFromIdentity(t.id, "", "still running; pass --force for a hard stop"))
				continue
			}
			if isExited(t.handle) {
				t.done = true
				res.Stopped = append(res.Stopped, entryFromIdentity(t.id, "exited", ""))
				continue
			}
			if termErr := windows.TerminateProcess(t.handle, 1); termErr != nil {
				// Windows answers "access is denied" for a process that is already on its way out.
				if errors.Is(termErr, windows.ERROR_ACCESS_DENIED) && waitForOne(ctx, t.handle, terminateWait) || isExited(t.handle) {
					t.done = true
					res.AlreadyGone = append(res.AlreadyGone, entryFromIdentity(t.id, "", "exited during terminate"))
				} else {
					res.StillRunning = append(res.StillRunning, entryFromIdentity(t.id, "", fmt.Sprintf("terminate failed: %v", termErr)))
				}
				continue
			}
			if waitForOne(ctx, t.handle, terminateWait) {
				t.done = true
				res.Stopped = append(res.Stopped, entryFromIdentity(t.id, "terminate", ""))
			} else {
				res.StillRunning = append(res.StillRunning, entryFromIdentity(t.id, "", "terminate requested but process did not exit within 2s"))
			}
		}
		if !req.Tree || !req.Force {
			break
		}
		late, err := lateChildren(ctx, pinned, res)
		if err != nil {
			return res, fmt.Errorf("procstop: read the tree of PID %d again: %w", req.PID, err)
		}
		if len(late) == 0 {
			break
		}
		if round == lateRounds { // out of rounds: never report a tree as stopped while some of it runs
			for _, d := range late {
				res.StillRunning = append(res.StillRunning, Entry{PID: d.PID, ParentPID: d.ParentPID, Name: d.Name, StartedAt: d.StartedAt, Reason: "started while the tree was being stopped; run the stop again"})
			}
			break
		}
		found, err := pinAll(ctx, late, rootID, currentPID, currentUserSID, true, res)
		pinned = append(pinned, found...)
		if err != nil {
			return res, err
		}
		order = found
	}

	return res, nil
}
