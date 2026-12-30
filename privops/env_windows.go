//go:build windows

package privops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"unicode"
	"unicode/utf8"
	"unsafe"

	"filedo/cmdmask"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	// DefaultMachineEnvHive is the production registry hive for machine environment variables.
	DefaultMachineEnvHive = registry.LOCAL_MACHINE
	// DefaultMachineEnvSubKey is the production subkey for machine environment variables.
	DefaultMachineEnvSubKey = `SYSTEM\CurrentControlSet\Control\Session Manager\Environment`

	// Env actions accepted by EnvController.Execute.
	EnvActionSet     = "set"
	EnvActionRemove  = "remove"
	EnvActionRestore = "restore"

	// MaxEnvValueChars bounds the rune length of a Windows environment variable value.
	MaxEnvValueChars = 32767

	envKeyAccess = registry.QUERY_VALUE | registry.SET_VALUE | registry.WOW64_64KEY
)

var procEnvSendMessageTimeout = windows.NewLazySystemDLL("user32.dll").NewProc("SendMessageTimeoutW")

// BroadcastEnvironmentChange notifies top-level windows that environment
// variables changed via WM_SETTINGCHANGE ("Environment").
func BroadcastEnvironmentChange() {
	const hwndBroadcast, wmSettingChange, abortIfHung = 0xFFFF, 0x001A, 0x0002
	name, err := windows.UTF16PtrFromString("Environment")
	if err != nil {
		return
	}
	var result uintptr
	_, _, _ = procEnvSendMessageTimeout.Call(
		hwndBroadcast,
		wmSettingChange,
		0,
		uintptr(unsafe.Pointer(name)),
		abortIfHung,
		2000,
		uintptr(unsafe.Pointer(&result)),
	)
}

var protectedEnvNames = map[string]bool{
	"systemroot":              true,
	"comspec":                 true,
	"windir":                  true,
	"os":                      true,
	"number_of_processors":    true,
	"processor_architecture":  true,
	"pathext":                 true,
	"systemdrive":             true,
	"programfiles":            true,
	"programdata":             true,
	"programfiles(x86)":       true,
	"programw6432":            true,
	"commonprogramfiles":      true,
	"commonprogramfiles(x86)": true,
	"commonprogramw6432":      true,
	"processor_identifier":    true,
	"processor_level":         true,
	"processor_revision":      true,
	"allusersprofile":         true,
}

var sensitiveEnvWords = map[string]bool{
	"password":    true,
	"passwd":      true,
	"pwd":         true,
	"pw":          true,
	"pass":        true,
	"passphrase":  true,
	"secret":      true,
	"secrets":     true,
	"token":       true,
	"tokens":      true,
	"key":         true,
	"keys":        true,
	"apikey":      true,
	"credential":  true,
	"credentials": true,
	"cred":        true,
	"creds":       true,
	"auth":        true,
}

// ValidateEnvName rejects empty, whitespace-padded, invalid UTF-8, oversized,
// '=', NUL, or control-character environment variable names.
func ValidateEnvName(name string) error {
	if strings.TrimSpace(name) == "" {
		return NewRefusal(RefusalBadRequest, CategoryEnv, "environment variable name is required")
	}
	if name != strings.TrimSpace(name) {
		return NewRefusal(RefusalBadRequest, CategoryEnv, "environment variable name must not have leading or trailing whitespace")
	}
	if !utf8.ValidString(name) {
		return NewRefusal(RefusalBadRequest, CategoryEnv, "environment variable name must be valid UTF-8")
	}
	if utf8.RuneCountInString(name) > MaxTargetChars {
		return NewRefusal(RefusalBadRequest, CategoryEnv, fmt.Sprintf("environment variable name exceeds %d characters", MaxTargetChars))
	}
	if strings.ContainsRune(name, '=') {
		return NewRefusal(RefusalBadRequest, CategoryEnv, "environment variable name must not contain '='")
	}
	if strings.ContainsRune(name, 0) {
		return NewRefusal(RefusalBadRequest, CategoryEnv, "environment variable name contains a NUL byte")
	}
	if strings.ContainsFunc(name, unicode.IsControl) {
		return NewRefusal(RefusalBadRequest, CategoryEnv, "environment variable name contains a control character")
	}
	return nil
}

// ValidateEnvValue rejects invalid UTF-8, NUL bytes, and values exceeding
// MaxEnvValueChars runes.
func ValidateEnvValue(value string) error {
	if !utf8.ValidString(value) {
		return NewRefusal(RefusalBadRequest, CategoryEnv, "environment variable value must be valid UTF-8")
	}
	if strings.ContainsRune(value, 0) {
		return NewRefusal(RefusalBadRequest, CategoryEnv, "environment variable value contains a NUL byte")
	}
	if utf8.RuneCountInString(value) > MaxEnvValueChars {
		return NewRefusal(RefusalBadRequest, CategoryEnv, fmt.Sprintf("environment variable value exceeds %d characters", MaxEnvValueChars))
	}
	return nil
}

// IsProtectedEnvName reports whether name identifies a critical OS environment
// variable that must never be modified or removed through privops.
func IsProtectedEnvName(name string) bool {
	return protectedEnvNames[strings.ToLower(strings.TrimSpace(name))]
}

// IsSensitiveEnvName reports whether name announces a secret environment
// variable whose value must always be redacted in audit summaries.
func IsSensitiveEnvName(name string) bool {
	if cmdmask.SensitiveName(name) {
		return true
	}
	lower := strings.ToLower(strings.TrimSpace(name))
	words := strings.FieldsFunc(lower, func(r rune) bool {
		return !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'))
	})
	for _, w := range words {
		if sensitiveEnvWords[w] {
			return true
		}
	}
	return false
}

// MaskEnvAuditValue redacts environment variable values for audit logging,
// applying both IsSensitiveEnvName and cmdmask.Mask.
func MaskEnvAuditValue(name, value string) string {
	if IsSensitiveEnvName(name) {
		return redactedMark
	}
	return MaskEnvValue(name, value)
}

// FormatEnvAuditSummary builds a masked audit summary for req so raw secrets
// never enter priv-audit/.
func FormatEnvAuditSummary(req EnvRequest) string {
	action := strings.ToLower(strings.TrimSpace(req.Action))
	name := strings.TrimSpace(req.Name)
	switch action {
	case EnvActionSet:
		valType := "REG_SZ"
		if req.Expand {
			valType = "REG_EXPAND_SZ"
		}
		masked := MaskEnvAuditValue(name, req.Value)
		summary := fmt.Sprintf("set %s=%s (%s)", name, masked, valType)
		if IsSensitiveEnvName(name) && req.Value != "" {
			return SanitizeSummary(summary, req.Value)
		}
		return SanitizeSummary(summary)
	case EnvActionRemove:
		return SanitizeSummary(fmt.Sprintf("remove %s", name))
	case EnvActionRestore:
		if name != "" {
			return SanitizeSummary(fmt.Sprintf("restore %s snapshot=%s", name, strings.TrimSpace(req.SnapshotID)))
		}
		return SanitizeSummary(fmt.Sprintf("restore snapshot=%s", strings.TrimSpace(req.SnapshotID)))
	default:
		return SanitizeSummary(fmt.Sprintf("%s %s", action, name))
	}
}

// EnvController executes typed, reversible machine environment variable operations.
type EnvController struct {
	Hive      registry.Key
	SubKey    string
	Snapshots *SnapshotStore
	Broadcast func()
}

// DefaultEnvController returns a controller targeting HKLM's machine Environment key.
func DefaultEnvController(snapshots *SnapshotStore) *EnvController {
	return &EnvController{
		Hive:      DefaultMachineEnvHive,
		SubKey:    DefaultMachineEnvSubKey,
		Snapshots: snapshots,
		Broadcast: BroadcastEnvironmentChange,
	}
}

// Execute validates and runs one typed machine environment variable operation.
func (c *EnvController) Execute(ctx context.Context, callerSID string, req EnvRequest) (EnvResult, error) {
	if err := ctx.Err(); err != nil {
		return EnvResult{}, err
	}
	action := strings.ToLower(strings.TrimSpace(req.Action))
	switch action {
	case EnvActionSet:
		return c.setVar(ctx, callerSID, req.Name, req.Value, req.Expand)
	case EnvActionRemove:
		return c.removeVar(ctx, callerSID, req.Name)
	case EnvActionRestore:
		return c.restoreVar(ctx, req.Name, req.SnapshotID)
	default:
		return EnvResult{}, NewRefusal(RefusalBadRequest, CategoryEnv,
			fmt.Sprintf("unsupported environment action %q (want set, remove, or restore)", req.Action))
	}
}

func (c *EnvController) hiveAndSubKey() (registry.Key, string) {
	hive := DefaultMachineEnvHive
	subKey := DefaultMachineEnvSubKey
	if c != nil {
		if c.Hive != 0 {
			hive = c.Hive
		}
		if strings.TrimSpace(c.SubKey) != "" {
			subKey = c.SubKey
		}
	}
	return hive, subKey
}

func (c *EnvController) broadcast() {
	if c != nil && c.Broadcast != nil {
		c.Broadcast()
		return
	}
	BroadcastEnvironmentChange()
}

func (c *EnvController) openKey() (registry.Key, error) {
	hive, subKey := c.hiveAndSubKey()
	k, err := registry.OpenKey(hive, subKey, envKeyAccess)
	if err != nil {
		return 0, fmt.Errorf("open environment key %q: %w", subKey, err)
	}
	return k, nil
}

func readEnvPrior(k registry.Key, name string) (EnvPriorState, error) {
	val, valType, err := k.GetStringValue(name)
	if errors.Is(err, registry.ErrNotExist) {
		return EnvPriorState{
			Name:    name,
			Existed: false,
		}, nil
	}
	if err != nil {
		return EnvPriorState{}, fmt.Errorf("read existing environment variable %q: %w", name, err)
	}
	return EnvPriorState{
		Name:      name,
		Existed:   true,
		ValueType: valType,
		Value:     val,
	}, nil
}

func (c *EnvController) setVar(ctx context.Context, callerSID, name, value string, expand bool) (EnvResult, error) {
	if err := ctx.Err(); err != nil {
		return EnvResult{}, err
	}
	if err := ValidateEnvName(name); err != nil {
		return EnvResult{}, err
	}
	if err := ValidateEnvValue(value); err != nil {
		return EnvResult{}, err
	}
	if IsProtectedEnvName(name) {
		return EnvResult{}, NewRefusal(RefusalNotAllowed, CategoryEnv,
			fmt.Sprintf("environment variable %q is protected and cannot be modified", name))
	}
	if c == nil || c.Snapshots == nil {
		return EnvResult{}, NewRefusal(RefusalFailed, CategoryEnv, "snapshot store is required for env set")
	}

	k, err := c.openKey()
	if err != nil {
		return EnvResult{}, err
	}
	keyOpen := true
	defer func() {
		if keyOpen {
			_ = k.Close()
		}
	}()

	prior, err := readEnvPrior(k, name)
	if err != nil {
		return EnvResult{}, err
	}
	priorJSON, err := json.Marshal(prior)
	if err != nil {
		return EnvResult{}, err
	}
	snap, err := c.Snapshots.Save(Snapshot{
		Category:  CategoryEnv,
		Action:    EnvActionSet,
		CallerSID: callerSID,
		Target:    name,
		State:     priorJSON,
	})
	if err != nil {
		return EnvResult{}, fmt.Errorf("save rollback snapshot for environment variable %q: %w", name, err)
	}

	if expand {
		err = k.SetExpandStringValue(name, value)
	} else {
		err = k.SetStringValue(name, value)
	}
	if err != nil {
		return EnvResult{}, fmt.Errorf("write environment variable %q: %w", name, err)
	}
	keyOpen = false
	_ = k.Close()
	c.broadcast()

	return EnvResult{
		Action:     EnvActionSet,
		Name:       name,
		Existed:    prior.Existed,
		RollbackID: snap.ID,
	}, nil
}

func (c *EnvController) removeVar(ctx context.Context, callerSID, name string) (EnvResult, error) {
	if err := ctx.Err(); err != nil {
		return EnvResult{}, err
	}
	if err := ValidateEnvName(name); err != nil {
		return EnvResult{}, err
	}
	if IsProtectedEnvName(name) {
		return EnvResult{}, NewRefusal(RefusalNotAllowed, CategoryEnv,
			fmt.Sprintf("environment variable %q is protected and cannot be removed", name))
	}
	if c == nil || c.Snapshots == nil {
		return EnvResult{}, NewRefusal(RefusalFailed, CategoryEnv, "snapshot store is required for env remove")
	}

	k, err := c.openKey()
	if err != nil {
		return EnvResult{}, err
	}
	keyOpen := true
	defer func() {
		if keyOpen {
			_ = k.Close()
		}
	}()

	prior, err := readEnvPrior(k, name)
	if err != nil {
		return EnvResult{}, err
	}
	if !prior.Existed {
		keyOpen = false
		_ = k.Close()
		return EnvResult{
			Action:  EnvActionRemove,
			Name:    name,
			Existed: false,
		}, nil
	}

	priorJSON, err := json.Marshal(prior)
	if err != nil {
		return EnvResult{}, err
	}
	snap, err := c.Snapshots.Save(Snapshot{
		Category:  CategoryEnv,
		Action:    EnvActionRemove,
		CallerSID: callerSID,
		Target:    name,
		State:     priorJSON,
	})
	if err != nil {
		return EnvResult{}, fmt.Errorf("save rollback snapshot for environment variable %q: %w", name, err)
	}

	if err := k.DeleteValue(name); err != nil && !errors.Is(err, registry.ErrNotExist) {
		return EnvResult{}, fmt.Errorf("delete environment variable %q: %w", name, err)
	}
	keyOpen = false
	_ = k.Close()
	c.broadcast()

	return EnvResult{
		Action:     EnvActionRemove,
		Name:       name,
		Existed:    true,
		RollbackID: snap.ID,
	}, nil
}

func (c *EnvController) restoreVar(ctx context.Context, reqName, snapshotID string) (EnvResult, error) {
	if err := ctx.Err(); err != nil {
		return EnvResult{}, err
	}
	if err := ValidateSnapshotID(snapshotID); err != nil {
		return EnvResult{}, NewRefusal(RefusalBadRequest, CategoryEnv, err.Error())
	}
	if c == nil || c.Snapshots == nil {
		return EnvResult{}, NewRefusal(RefusalFailed, CategoryEnv, "snapshot store is required for env restore")
	}

	snap, err := c.Snapshots.Load(snapshotID)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return EnvResult{}, NewRefusal(RefusalBadRequest, CategoryEnv,
				fmt.Sprintf("snapshot %q does not exist", snapshotID))
		}
		return EnvResult{}, fmt.Errorf("load snapshot %q: %w", snapshotID, err)
	}
	if snap.Category != CategoryEnv {
		return EnvResult{}, NewRefusal(RefusalBadRequest, CategoryEnv,
			fmt.Sprintf("snapshot %q belongs to category %q, not %q", snapshotID, snap.Category, CategoryEnv))
	}

	var prior EnvPriorState
	if err := json.Unmarshal(snap.State, &prior); err != nil {
		return EnvResult{}, NewRefusal(RefusalBadRequest, CategoryEnv,
			fmt.Sprintf("snapshot %q contains invalid environment state", snapshotID))
	}
	if err := ValidateEnvName(prior.Name); err != nil {
		return EnvResult{}, err
	}
	if IsProtectedEnvName(prior.Name) {
		return EnvResult{}, NewRefusal(RefusalNotAllowed, CategoryEnv,
			fmt.Sprintf("environment variable %q is protected and cannot be restored", prior.Name))
	}
	if strings.TrimSpace(reqName) != "" && !strings.EqualFold(strings.TrimSpace(reqName), prior.Name) {
		return EnvResult{}, NewRefusal(RefusalBadRequest, CategoryEnv,
			fmt.Sprintf("snapshot %q targets environment variable %q, not %q", snapshotID, prior.Name, strings.TrimSpace(reqName)))
	}

	k, err := c.openKey()
	if err != nil {
		return EnvResult{}, err
	}
	keyOpen := true
	defer func() {
		if keyOpen {
			_ = k.Close()
		}
	}()

	if !prior.Existed {
		if err := k.DeleteValue(prior.Name); err != nil && !errors.Is(err, registry.ErrNotExist) {
			return EnvResult{}, fmt.Errorf("delete restored environment variable %q: %w", prior.Name, err)
		}
	} else {
		switch prior.ValueType {
		case registry.EXPAND_SZ:
			err = k.SetExpandStringValue(prior.Name, prior.Value)
		case registry.SZ, 0:
			err = k.SetStringValue(prior.Name, prior.Value)
		default:
			return EnvResult{}, NewRefusal(RefusalBadRequest, CategoryEnv,
				fmt.Sprintf("snapshot %q has unsupported registry value type %d", snapshotID, prior.ValueType))
		}
		if err != nil {
			return EnvResult{}, fmt.Errorf("restore environment variable %q: %w", prior.Name, err)
		}
	}
	keyOpen = false
	_ = k.Close()
	c.broadcast()

	if _, err := c.Snapshots.MarkRestored(snap.ID); err != nil {
		return EnvResult{}, fmt.Errorf("mark snapshot %q restored: %w", snap.ID, err)
	}

	return EnvResult{
		Action:     EnvActionRestore,
		Name:       prior.Name,
		Existed:    prior.Existed,
		RollbackID: snap.ID,
	}, nil
}
