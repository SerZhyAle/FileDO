//go:build windows

package privops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

const (
	// Service actions accepted by ServiceController.Execute.
	ServiceActionStart      = "start"
	ServiceActionStop       = "stop"
	ServiceActionRestart    = "restart"
	ServiceActionSetStartup = "set-startup"
	ServiceActionRestore    = "restore"

	// Service startup modes accepted by set-startup.
	ServiceModeAutomatic = "automatic"
	ServiceModeManual    = "manual"
	ServiceModeDisabled  = "disabled"

	// MaxServiceNameChars bounds a Windows service name (per Win32 SCM limits).
	MaxServiceNameChars = 256

	// DefaultServicePollInterval is the default polling interval for service state transitions.
	DefaultServicePollInterval = 100 * time.Millisecond
	// DefaultServiceWaitTimeout is the default timeout when ctx has no deadline.
	DefaultServiceWaitTimeout = 30 * time.Second
)

// ServiceHandle abstracts a single opened Windows service so unit tests exercise
// all flows without touching the live Service Control Manager.
type ServiceHandle interface {
	Query() (svc.Status, error)
	Start(args ...string) error
	Control(c svc.Cmd) (svc.Status, error)
	Config() (mgr.Config, error)
	UpdateConfig(c mgr.Config) error
	Close() error
}

// ServiceManager abstracts an opened connection to the Windows SCM.
type ServiceManager interface {
	OpenService(name string) (ServiceHandle, error)
	Disconnect() error
}

// SCMConnector opens a connection to the Windows SCM.
type SCMConnector interface {
	Connect() (ServiceManager, error)
}

var _ ServiceHandle = (*mgr.Service)(nil)

type windowsSCMConnector struct{}

func (windowsSCMConnector) Connect() (ServiceManager, error) {
	m, err := mgr.Connect()
	if err != nil {
		return nil, err
	}
	return windowsServiceManager{m: m}, nil
}

type windowsServiceManager struct {
	m *mgr.Mgr
}

func (w windowsServiceManager) OpenService(name string) (ServiceHandle, error) {
	return w.m.OpenService(name)
}

func (w windowsServiceManager) Disconnect() error {
	return w.m.Disconnect()
}

var protectedServices = map[string]bool{
	"filedoserv":   true,
	"rpcss":        true,
	"rpceptmapper": true,
	"dcomlaunch":   true,
	"samss":        true,
	"lsm":          true,
	"eventlog":     true,
	"windefend":    true,
	"bfe":          true,
	"mpssvc":       true,
	"cryptsvc":     true,
	"plugplay":     true,
	"power":        true,
	"profsvc":      true,
	"vaultsvc":     true,
	"keyiso":       true,
}

// ValidateServiceName rejects empty, whitespace-padded, invalid UTF-8, oversized,
// control-char, wildcard, or path-separator Windows service names.
func ValidateServiceName(name string) error {
	if strings.TrimSpace(name) == "" {
		return NewRefusal(RefusalBadRequest, CategoryServices, "service name is required")
	}
	if name != strings.TrimSpace(name) {
		return NewRefusal(RefusalBadRequest, CategoryServices, "service name must not have leading or trailing whitespace")
	}
	if !utf8.ValidString(name) {
		return NewRefusal(RefusalBadRequest, CategoryServices, "service name must be valid UTF-8")
	}
	if utf8.RuneCountInString(name) > MaxServiceNameChars {
		return NewRefusal(RefusalBadRequest, CategoryServices, fmt.Sprintf("service name exceeds %d characters", MaxServiceNameChars))
	}
	if strings.ContainsRune(name, 0) {
		return NewRefusal(RefusalBadRequest, CategoryServices, "service name contains a NUL byte")
	}
	if strings.ContainsFunc(name, unicode.IsControl) {
		return NewRefusal(RefusalBadRequest, CategoryServices, "service name contains a control character")
	}
	if strings.ContainsAny(name, `*?\/`) {
		return NewRefusal(RefusalBadRequest, CategoryServices, "service name must not contain wildcards or path separators")
	}
	return nil
}

// IsProtectedService reports whether name identifies FileDOServ itself or a
// critical Windows boot, RPC, security, or authentication service that must
// never be stopped, restarted, or disabled through privops.
func IsProtectedService(name string) bool {
	return protectedServices[strings.ToLower(strings.TrimSpace(name))]
}

// ParseServiceMode parses automatic, manual, or disabled case-insensitively.
func ParseServiceMode(raw string) (mode string, startType uint32, err error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case ServiceModeAutomatic:
		return ServiceModeAutomatic, mgr.StartAutomatic, nil
	case ServiceModeManual:
		return ServiceModeManual, mgr.StartManual, nil
	case ServiceModeDisabled:
		return ServiceModeDisabled, mgr.StartDisabled, nil
	default:
		return "", 0, NewRefusal(RefusalBadRequest, CategoryServices,
			fmt.Sprintf("unsupported service startup mode %q (want automatic, manual, or disabled)", raw))
	}
}

// FormatServiceStartType maps an SCM start type constant to a readable mode name.
func FormatServiceStartType(startType uint32) string {
	switch startType {
	case windows.SERVICE_BOOT_START:
		return "boot"
	case windows.SERVICE_SYSTEM_START:
		return "system"
	case mgr.StartAutomatic:
		return ServiceModeAutomatic
	case mgr.StartManual:
		return ServiceModeManual
	case mgr.StartDisabled:
		return ServiceModeDisabled
	default:
		return fmt.Sprintf("start-type(%d)", startType)
	}
}

// FormatServiceAuditSummary produces a sanitized audit summary for req.
func FormatServiceAuditSummary(req ServiceRequest) string {
	action := strings.ToLower(strings.TrimSpace(req.Action))
	name := strings.TrimSpace(req.Name)
	var summary string
	switch action {
	case ServiceActionSetStartup:
		summary = fmt.Sprintf("set-startup %s mode=%s", name, strings.ToLower(strings.TrimSpace(req.Mode)))
	case ServiceActionRestore:
		if name != "" {
			summary = fmt.Sprintf("restore %s snapshot=%s", name, strings.TrimSpace(req.SnapshotID))
		} else {
			summary = fmt.Sprintf("restore snapshot=%s", strings.TrimSpace(req.SnapshotID))
		}
	default:
		summary = fmt.Sprintf("%s %s", action, name)
	}
	return SanitizeSummary(summary)
}

// ServiceController executes typed, reversible Windows service operations.
type ServiceController struct {
	SCM          SCMConnector
	Snapshots    *SnapshotStore
	PollInterval time.Duration
	WaitTimeout  time.Duration
}

// DefaultServiceController returns a controller backed by the live Windows SCM.
func DefaultServiceController(snapshots *SnapshotStore) *ServiceController {
	return &ServiceController{
		SCM:          windowsSCMConnector{},
		Snapshots:    snapshots,
		PollInterval: DefaultServicePollInterval,
		WaitTimeout:  DefaultServiceWaitTimeout,
	}
}

// Execute validates and runs one typed service operation.
func (c *ServiceController) Execute(ctx context.Context, callerSID string, req ServiceRequest) (ServiceResult, error) {
	if err := ctx.Err(); err != nil {
		return ServiceResult{}, err
	}
	action := strings.ToLower(strings.TrimSpace(req.Action))
	switch action {
	case ServiceActionStart:
		return c.startService(ctx, req.Name)
	case ServiceActionStop:
		return c.stopService(ctx, req.Name)
	case ServiceActionRestart:
		return c.restartService(ctx, req.Name)
	case ServiceActionSetStartup:
		return c.setStartup(ctx, callerSID, req.Name, req.Mode)
	case ServiceActionRestore:
		return c.restoreStartup(ctx, req.Name, req.SnapshotID)
	default:
		return ServiceResult{}, NewRefusal(RefusalBadRequest, CategoryServices,
			fmt.Sprintf("unsupported service action %q (want start, stop, restart, set-startup, or restore)", req.Action))
	}
}

func (c *ServiceController) scm() SCMConnector {
	if c != nil && c.SCM != nil {
		return c.SCM
	}
	return windowsSCMConnector{}
}

func (c *ServiceController) pollInterval() time.Duration {
	if c != nil && c.PollInterval > 0 {
		return c.PollInterval
	}
	return DefaultServicePollInterval
}

func (c *ServiceController) waitContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if _, hasDeadline := ctx.Deadline(); hasDeadline {
		return ctx, func() {}
	}
	timeout := DefaultServiceWaitTimeout
	if c != nil && c.WaitTimeout > 0 {
		timeout = c.WaitTimeout
	}
	return context.WithTimeout(ctx, timeout)
}

func (c *ServiceController) openService(name string) (ServiceManager, ServiceHandle, error) {
	m, err := c.scm().Connect()
	if err != nil {
		return nil, nil, fmt.Errorf("connect to service manager: %w", err)
	}
	s, err := m.OpenService(name)
	if err != nil {
		_ = m.Disconnect()
		if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
			return nil, nil, NewRefusal(RefusalFailed, CategoryServices, fmt.Sprintf("service %q does not exist", name))
		}
		return nil, nil, fmt.Errorf("open service %q: %w", name, err)
	}
	return m, s, nil
}

func (c *ServiceController) startService(ctx context.Context, name string) (ServiceResult, error) {
	if err := ValidateServiceName(name); err != nil {
		return ServiceResult{}, err
	}
	wctx, cancel := c.waitContext(ctx)
	defer cancel()

	m, s, err := c.openService(name)
	if err != nil {
		return ServiceResult{}, err
	}
	defer m.Disconnect()
	defer s.Close()

	if err := c.ensureRunning(wctx, name, s); err != nil {
		return ServiceResult{}, err
	}
	return ServiceResult{
		Action: ServiceActionStart,
		Name:   name,
		State:  formatServiceState(svc.Running),
	}, nil
}

func (c *ServiceController) stopService(ctx context.Context, name string) (ServiceResult, error) {
	if err := ValidateServiceName(name); err != nil {
		return ServiceResult{}, err
	}
	if IsProtectedService(name) {
		return ServiceResult{}, NewRefusal(RefusalNotAllowed, CategoryServices,
			fmt.Sprintf("service %q is protected and cannot be stopped", name))
	}
	wctx, cancel := c.waitContext(ctx)
	defer cancel()

	m, s, err := c.openService(name)
	if err != nil {
		return ServiceResult{}, err
	}
	defer m.Disconnect()
	defer s.Close()

	if err := c.ensureStopped(wctx, name, s); err != nil {
		return ServiceResult{}, err
	}
	return ServiceResult{
		Action: ServiceActionStop,
		Name:   name,
		State:  formatServiceState(svc.Stopped),
	}, nil
}

func (c *ServiceController) restartService(ctx context.Context, name string) (ServiceResult, error) {
	if err := ValidateServiceName(name); err != nil {
		return ServiceResult{}, err
	}
	if IsProtectedService(name) {
		return ServiceResult{}, NewRefusal(RefusalNotAllowed, CategoryServices,
			fmt.Sprintf("service %q is protected and cannot be restarted", name))
	}
	wctx, cancel := c.waitContext(ctx)
	defer cancel()

	m, s, err := c.openService(name)
	if err != nil {
		return ServiceResult{}, err
	}
	defer m.Disconnect()
	defer s.Close()

	if err := c.ensureStopped(wctx, name, s); err != nil {
		return ServiceResult{}, err
	}
	if err := c.ensureRunning(wctx, name, s); err != nil {
		return ServiceResult{}, err
	}
	return ServiceResult{
		Action: ServiceActionRestart,
		Name:   name,
		State:  formatServiceState(svc.Running),
	}, nil
}

func (c *ServiceController) setStartup(ctx context.Context, callerSID, name, rawMode string) (ServiceResult, error) {
	if err := ctx.Err(); err != nil {
		return ServiceResult{}, err
	}
	if err := ValidateServiceName(name); err != nil {
		return ServiceResult{}, err
	}
	mode, targetStartType, err := ParseServiceMode(rawMode)
	if err != nil {
		return ServiceResult{}, err
	}
	if mode == ServiceModeDisabled && IsProtectedService(name) {
		return ServiceResult{}, NewRefusal(RefusalNotAllowed, CategoryServices,
			fmt.Sprintf("service %q is protected and cannot be disabled", name))
	}
	if c == nil || c.Snapshots == nil {
		return ServiceResult{}, NewRefusal(RefusalFailed, CategoryServices, "snapshot store is required for set-startup")
	}

	m, s, err := c.openService(name)
	if err != nil {
		return ServiceResult{}, err
	}
	defer m.Disconnect()
	defer s.Close()

	cfg, err := s.Config()
	if err != nil {
		return ServiceResult{}, fmt.Errorf("read config for service %q: %w", name, err)
	}
	prevMode := FormatServiceStartType(cfg.StartType)
	priorState, err := json.Marshal(ServiceStartupState{
		ServiceName:       name,
		PreviousStartType: cfg.StartType,
		PreviousMode:      prevMode,
	})
	if err != nil {
		return ServiceResult{}, err
	}
	snap, err := c.Snapshots.Save(Snapshot{
		Category:  CategoryServices,
		Action:    ServiceActionSetStartup,
		CallerSID: callerSID,
		Target:    name,
		State:     priorState,
	})
	if err != nil {
		return ServiceResult{}, fmt.Errorf("save rollback snapshot for service %q: %w", name, err)
	}

	cfg.StartType = targetStartType
	if targetStartType != mgr.StartAutomatic {
		cfg.DelayedAutoStart = false
	}
	if err := s.UpdateConfig(cfg); err != nil {
		return ServiceResult{}, fmt.Errorf("update startup mode for service %q: %w", name, err)
	}

	return ServiceResult{
		Action:       ServiceActionSetStartup,
		Name:         name,
		PreviousMode: prevMode,
		Mode:         mode,
		RollbackID:   snap.ID,
	}, nil
}

func (c *ServiceController) restoreStartup(ctx context.Context, reqName, snapshotID string) (ServiceResult, error) {
	if err := ctx.Err(); err != nil {
		return ServiceResult{}, err
	}
	if err := ValidateSnapshotID(snapshotID); err != nil {
		return ServiceResult{}, NewRefusal(RefusalBadRequest, CategoryServices, err.Error())
	}
	if c == nil || c.Snapshots == nil {
		return ServiceResult{}, NewRefusal(RefusalFailed, CategoryServices, "snapshot store is required for restore")
	}

	snap, err := c.Snapshots.Load(snapshotID)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return ServiceResult{}, NewRefusal(RefusalBadRequest, CategoryServices,
				fmt.Sprintf("snapshot %q does not exist", snapshotID))
		}
		return ServiceResult{}, fmt.Errorf("load snapshot %q: %w", snapshotID, err)
	}
	if snap.Category != CategoryServices {
		return ServiceResult{}, NewRefusal(RefusalBadRequest, CategoryServices,
			fmt.Sprintf("snapshot %q belongs to category %q, not %q", snapshotID, snap.Category, CategoryServices))
	}

	var state ServiceStartupState
	if err := json.Unmarshal(snap.State, &state); err != nil {
		return ServiceResult{}, NewRefusal(RefusalBadRequest, CategoryServices,
			fmt.Sprintf("snapshot %q contains invalid service startup state", snapshotID))
	}
	if err := ValidateServiceName(state.ServiceName); err != nil {
		return ServiceResult{}, err
	}
	if strings.TrimSpace(reqName) != "" && !strings.EqualFold(strings.TrimSpace(reqName), state.ServiceName) {
		return ServiceResult{}, NewRefusal(RefusalBadRequest, CategoryServices,
			fmt.Sprintf("snapshot %q targets service %q, not %q", snapshotID, state.ServiceName, strings.TrimSpace(reqName)))
	}
	if state.PreviousStartType == mgr.StartDisabled && IsProtectedService(state.ServiceName) {
		return ServiceResult{}, NewRefusal(RefusalNotAllowed, CategoryServices,
			fmt.Sprintf("service %q is protected and cannot be restored to disabled", state.ServiceName))
	}

	m, s, err := c.openService(state.ServiceName)
	if err != nil {
		return ServiceResult{}, err
	}
	defer m.Disconnect()
	defer s.Close()

	cfg, err := s.Config()
	if err != nil {
		return ServiceResult{}, fmt.Errorf("read config for service %q: %w", state.ServiceName, err)
	}
	currentMode := FormatServiceStartType(cfg.StartType)
	cfg.StartType = state.PreviousStartType
	if state.PreviousStartType != mgr.StartAutomatic {
		cfg.DelayedAutoStart = false
	}
	if err := s.UpdateConfig(cfg); err != nil {
		return ServiceResult{}, fmt.Errorf("restore startup mode for service %q: %w", state.ServiceName, err)
	}
	if _, err := c.Snapshots.MarkRestored(snap.ID); err != nil {
		return ServiceResult{}, fmt.Errorf("mark snapshot %q restored: %w", snap.ID, err)
	}

	return ServiceResult{
		Action:       ServiceActionRestore,
		Name:         state.ServiceName,
		PreviousMode: currentMode,
		Mode:         FormatServiceStartType(state.PreviousStartType),
		RollbackID:   snap.ID,
	}, nil
}

func (c *ServiceController) ensureRunning(ctx context.Context, name string, s ServiceHandle) error {
	st, err := s.Query()
	if err != nil {
		return fmt.Errorf("query service %q: %w", name, err)
	}
	if st.State == svc.Running {
		return nil
	}
	if st.State != svc.StartPending {
		if err := s.Start(); err != nil && !errors.Is(err, windows.ERROR_SERVICE_ALREADY_RUNNING) {
			return fmt.Errorf("start service %q: %w", name, err)
		}
	}
	return c.waitForState(ctx, name, s, svc.Running, true)
}

func (c *ServiceController) ensureStopped(ctx context.Context, name string, s ServiceHandle) error {
	st, err := s.Query()
	if err != nil {
		return fmt.Errorf("query service %q: %w", name, err)
	}
	if st.State == svc.Stopped {
		return nil
	}
	if st.State != svc.StopPending {
		if _, err := s.Control(svc.Stop); err != nil && !errors.Is(err, windows.ERROR_SERVICE_NOT_ACTIVE) {
			return fmt.Errorf("stop service %q: %w", name, err)
		}
	}
	return c.waitForState(ctx, name, s, svc.Stopped, false)
}

func (c *ServiceController) waitForState(ctx context.Context, name string, s ServiceHandle, want svc.State, failOnStopped bool) error {
	interval := c.pollInterval()
	timer := time.NewTimer(interval)
	defer timer.Stop()

	for {
		st, err := s.Query()
		if err != nil {
			return fmt.Errorf("query service %q: %w", name, err)
		}
		if st.State == want {
			return nil
		}
		if failOnStopped && st.State == svc.Stopped {
			return NewRefusal(RefusalFailed, CategoryServices, fmt.Sprintf("service %q stopped while starting", name))
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("wait for service %q to reach %s: %w", name, formatServiceState(want), ctx.Err())
		case <-timer.C:
			timer.Reset(interval)
		}
	}
}

func formatServiceState(st svc.State) string {
	switch st {
	case svc.Stopped:
		return "stopped"
	case svc.StartPending:
		return "start-pending"
	case svc.StopPending:
		return "stop-pending"
	case svc.Running:
		return "running"
	case svc.ContinuePending:
		return "continue-pending"
	case svc.PausePending:
		return "pause-pending"
	case svc.Paused:
		return "paused"
	default:
		return fmt.Sprintf("state(%d)", st)
	}
}
