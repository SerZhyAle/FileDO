//go:build windows

package privops

import (
	"context"
	"fmt"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	ole "github.com/go-ole/go-ole"
	"github.com/go-ole/go-ole/oleutil"
)

const (
	// Firewall actions accepted by FirewallController.Execute.
	FirewallActionAdd    = "add"
	FirewallActionRemove = "remove"
	FirewallActionList   = "list"

	// FirewallRulePrefix is the mandatory name prefix on every FileDO-managed rule.
	FirewallRulePrefix = "FileDO-Priv-"
	// FirewallOwnershipTag is the mandatory group/description ownership tag.
	FirewallOwnershipTag = "FileDO.PrivilegedOps"

	// MaxFirewallNameChars bounds the short name length after FirewallRulePrefix.
	MaxFirewallNameChars = 128
	// MaxFirewallPortTokens bounds comma-separated port or port-range tokens.
	MaxFirewallPortTokens = 64

	FirewallDirIn  = "in"
	FirewallDirOut = "out"

	FirewallRuleAllow = "allow"
	FirewallRuleBlock = "block"

	FirewallProtoTCP = "tcp"
	FirewallProtoUDP = "udp"
	FirewallProtoAny = "any"

	FirewallProfileDomain  = "domain"
	FirewallProfilePrivate = "private"
	FirewallProfilePublic  = "public"
	FirewallProfileAny     = "any"

	firewallShellMeta = "&|;<>$`\"'*?"

	// Windows Firewall COM constants (icftypes.h).
	netFwRuleDirIn      int32 = 1
	netFwRuleDirOut     int32 = 2
	netFwActionBlock    int32 = 0
	netFwActionAllow    int32 = 1
	netFwIPProtocolTCP  int32 = 6
	netFwIPProtocolUDP  int32 = 17
	netFwIPProtocolAny  int32 = 256
	netFwProfileDomain  int32 = 1
	netFwProfilePrivate int32 = 2
	netFwProfilePublic  int32 = 4
	netFwProfileAll     int32 = 0x7fffffff
)

// FirewallStoredRule represents a rule as stored by the firewall backend,
// including description and enabled state for ownership verification.
type FirewallStoredRule struct {
	FirewallRule
	Description string `json:"description,omitempty"`
	Enabled     bool   `json:"enabled"`
}

// FirewallBackend abstracts Windows Firewall rule storage so unit tests
// verify add/list/remove and ownership enforcement without mutating host rules.
type FirewallBackend interface {
	List(ctx context.Context) ([]FirewallStoredRule, error)
	Add(ctx context.Context, rule FirewallStoredRule) error
	Remove(ctx context.Context, name string) error
}

// FirewallController executes ownership-guarded Windows Firewall operations.
type FirewallController struct {
	Backend FirewallBackend
}

// DefaultFirewallController returns a controller backed by Windows Firewall COM.
func DefaultFirewallController() *FirewallController {
	return &FirewallController{
		Backend: windowsFirewallBackend{},
	}
}

func (c *FirewallController) backend() FirewallBackend {
	if c != nil && c.Backend != nil {
		return c.Backend
	}
	return windowsFirewallBackend{}
}

// ValidateFirewallShortName validates a rule short name (stripping an optional
// leading FileDO-Priv- prefix) and returns both shortName and full prefixed name.
func ValidateFirewallShortName(raw string) (shortName, fullName string, err error) {
	if strings.TrimSpace(raw) == "" {
		return "", "", NewRefusal(RefusalBadRequest, CategoryFirewall, "firewall rule name is required")
	}
	if raw != strings.TrimSpace(raw) {
		return "", "", NewRefusal(RefusalBadRequest, CategoryFirewall, "firewall rule name must not have leading or trailing whitespace")
	}
	if !utf8.ValidString(raw) {
		return "", "", NewRefusal(RefusalBadRequest, CategoryFirewall, "firewall rule name must be valid UTF-8")
	}
	if strings.ContainsRune(raw, 0) || strings.ContainsFunc(raw, unicode.IsControl) {
		return "", "", NewRefusal(RefusalBadRequest, CategoryFirewall, "firewall rule name contains control characters")
	}
	if strings.ContainsAny(raw, firewallShellMeta) {
		return "", "", NewRefusal(RefusalBadRequest, CategoryFirewall, "firewall rule name contains disallowed shell metacharacters")
	}
	shortName = raw
	if len(raw) >= len(FirewallRulePrefix) && strings.EqualFold(raw[:len(FirewallRulePrefix)], FirewallRulePrefix) {
		shortName = raw[len(FirewallRulePrefix):]
	}
	if shortName == "" || len(shortName) > MaxFirewallNameChars {
		return "", "", NewRefusal(RefusalBadRequest, CategoryFirewall,
			fmt.Sprintf("firewall rule short name must be 1..%d characters", MaxFirewallNameChars))
	}
	if !isASCIIAlphaNum(shortName[0]) {
		return "", "", NewRefusal(RefusalBadRequest, CategoryFirewall,
			"firewall rule short name must start with an ASCII letter or digit")
	}
	for i := 1; i < len(shortName); i++ {
		c := shortName[i]
		if !isASCIIAlphaNum(c) && c != '.' && c != '_' && c != '-' {
			return "", "", NewRefusal(RefusalBadRequest, CategoryFirewall,
				"firewall rule short name may contain only ASCII letters, digits, dot, underscore, and hyphen")
		}
	}
	return shortName, FirewallRulePrefix + shortName, nil
}

// ValidateFirewallLookupName validates a rule name used for remove or list
// filtering. Spaces are permitted so attempts to remove non-FileDO Windows rules
// (such as "Core Networking - DNS") reach ownership inspection and return not-owned.
func ValidateFirewallLookupName(raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", NewRefusal(RefusalBadRequest, CategoryFirewall, "firewall rule name is required")
	}
	if raw != strings.TrimSpace(raw) {
		return "", NewRefusal(RefusalBadRequest, CategoryFirewall, "firewall rule name must not have leading or trailing whitespace")
	}
	if !utf8.ValidString(raw) {
		return "", NewRefusal(RefusalBadRequest, CategoryFirewall, "firewall rule name must be valid UTF-8")
	}
	if utf8.RuneCountInString(raw) > MaxTargetChars {
		return "", NewRefusal(RefusalBadRequest, CategoryFirewall, fmt.Sprintf("firewall rule name exceeds %d characters", MaxTargetChars))
	}
	if strings.ContainsRune(raw, 0) || strings.ContainsFunc(raw, unicode.IsControl) {
		return "", NewRefusal(RefusalBadRequest, CategoryFirewall, "firewall rule name contains control characters")
	}
	if strings.ContainsAny(raw, firewallShellMeta) {
		return "", NewRefusal(RefusalBadRequest, CategoryFirewall, "firewall rule name contains disallowed shell metacharacters")
	}
	return raw, nil
}

// ParseFirewallDirection parses "in" or "out" case-insensitively.
func ParseFirewallDirection(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case FirewallDirIn:
		return FirewallDirIn, nil
	case FirewallDirOut:
		return FirewallDirOut, nil
	default:
		return "", NewRefusal(RefusalBadRequest, CategoryFirewall,
			fmt.Sprintf("unsupported firewall direction %q (want in or out)", raw))
	}
}

// ParseFirewallRuleAction parses "allow" or "block" case-insensitively.
func ParseFirewallRuleAction(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case FirewallRuleAllow:
		return FirewallRuleAllow, nil
	case FirewallRuleBlock:
		return FirewallRuleBlock, nil
	default:
		return "", NewRefusal(RefusalBadRequest, CategoryFirewall,
			fmt.Sprintf("unsupported firewall ruleAction %q (want allow or block)", raw))
	}
}

// ParseFirewallProtocol parses "tcp", "udp", or "any" (empty defaults to "any").
func ParseFirewallProtocol(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", FirewallProtoAny:
		return FirewallProtoAny, nil
	case FirewallProtoTCP:
		return FirewallProtoTCP, nil
	case FirewallProtoUDP:
		return FirewallProtoUDP, nil
	default:
		return "", NewRefusal(RefusalBadRequest, CategoryFirewall,
			fmt.Sprintf("unsupported firewall protocol %q (want tcp, udp, or any)", raw))
	}
}

// ParseFirewallProfile parses "domain", "private", "public", or "any" (empty defaults to "any").
func ParseFirewallProfile(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", FirewallProfileAny:
		return FirewallProfileAny, nil
	case FirewallProfileDomain:
		return FirewallProfileDomain, nil
	case FirewallProfilePrivate:
		return FirewallProfilePrivate, nil
	case FirewallProfilePublic:
		return FirewallProfilePublic, nil
	default:
		return "", NewRefusal(RefusalBadRequest, CategoryFirewall,
			fmt.Sprintf("unsupported firewall profile %q (want domain, private, public, or any)", raw))
	}
}

// ValidateFirewallPorts validates a comma-separated list of TCP/UDP ports or
// inclusive port ranges (1..65535) and returns its canonical string form.
func ValidateFirewallPorts(field, raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	if strings.ContainsRune(raw, 0) || strings.ContainsFunc(raw, unicode.IsControl) {
		return "", NewRefusal(RefusalBadRequest, CategoryFirewall, fmt.Sprintf("%s contains control characters", field))
	}
	if strings.ContainsAny(raw, " \t") {
		return "", NewRefusal(RefusalBadRequest, CategoryFirewall, fmt.Sprintf("%s must not contain whitespace", field))
	}
	if strings.ContainsAny(raw, firewallShellMeta) {
		return "", NewRefusal(RefusalBadRequest, CategoryFirewall, fmt.Sprintf("%s contains disallowed shell metacharacters", field))
	}
	tokens := strings.Split(raw, ",")
	if len(tokens) > MaxFirewallPortTokens {
		return "", NewRefusal(RefusalBadRequest, CategoryFirewall,
			fmt.Sprintf("%s exceeds %d port tokens", field, MaxFirewallPortTokens))
	}
	normalized := make([]string, 0, len(tokens))
	for _, tok := range tokens {
		if tok == "" {
			return "", NewRefusal(RefusalBadRequest, CategoryFirewall, fmt.Sprintf("%s contains an empty port entry", field))
		}
		if startStr, endStr, isRange := strings.Cut(tok, "-"); isRange {
			if strings.Contains(endStr, "-") {
				return "", NewRefusal(RefusalBadRequest, CategoryFirewall, fmt.Sprintf("%s contains invalid port range %q", field, tok))
			}
			start, err := parseStrictPort(startStr)
			if err != nil {
				return "", NewRefusal(RefusalBadRequest, CategoryFirewall, fmt.Sprintf("%s contains invalid port %q", field, startStr))
			}
			end, err := parseStrictPort(endStr)
			if err != nil {
				return "", NewRefusal(RefusalBadRequest, CategoryFirewall, fmt.Sprintf("%s contains invalid port %q", field, endStr))
			}
			if start > end {
				return "", NewRefusal(RefusalBadRequest, CategoryFirewall, fmt.Sprintf("%s port range %q is reversed", field, tok))
			}
			normalized = append(normalized, fmt.Sprintf("%d-%d", start, end))
			continue
		}
		p, err := parseStrictPort(tok)
		if err != nil {
			return "", NewRefusal(RefusalBadRequest, CategoryFirewall, fmt.Sprintf("%s contains invalid port %q", field, tok))
		}
		normalized = append(normalized, strconv.Itoa(p))
	}
	return strings.Join(normalized, ","), nil
}

func parseStrictPort(s string) (int, error) {
	if s == "" {
		return 0, fmt.Errorf("empty port")
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, fmt.Errorf("non-digit")
		}
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 || n > 65535 {
		return 0, fmt.Errorf("out of range")
	}
	return n, nil
}

// ValidateFirewallProgram validates an optional absolute local program path.
func ValidateFirewallProgram(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	if err := ValidateAbsoluteLocalPath("program", raw); err != nil {
		return "", rewrapRefusalCategory(err, CategoryFirewall)
	}
	if strings.ContainsAny(raw, firewallShellMeta) {
		return "", NewRefusal(RefusalBadRequest, CategoryFirewall, "program contains disallowed shell metacharacters")
	}
	return raw, nil
}

// IsOwnedFirewallRule reports whether r carries BOTH FileDO's mandatory name
// prefix AND FileDO's ownership marker in its group or description.
func IsOwnedFirewallRule(r FirewallStoredRule) bool {
	if !strings.HasPrefix(r.Name, FirewallRulePrefix) {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(r.Group), FirewallOwnershipTag) {
		return true
	}
	return hasFirewallOwnershipTag(r.Description)
}

func hasFirewallOwnershipTag(desc string) bool {
	trimmed := strings.TrimSpace(desc)
	if trimmed == "" {
		return false
	}
	if strings.EqualFold(trimmed, FirewallOwnershipTag) {
		return true
	}
	tokens := strings.FieldsFunc(trimmed, func(r rune) bool {
		return unicode.IsSpace(r) || r == ',' || r == ';' || r == '|' || r == '(' || r == ')' || r == '[' || r == ']' || r == ':' || r == '='
	})
	for _, tok := range tokens {
		if strings.EqualFold(tok, FirewallOwnershipTag) {
			return true
		}
	}
	return false
}

// FormatFirewallAuditSummary produces a sanitized audit summary for req.
func FormatFirewallAuditSummary(req FirewallRequest) string {
	action := strings.ToLower(strings.TrimSpace(req.Action))
	name := strings.TrimSpace(req.Name)
	var parts []string
	switch action {
	case FirewallActionAdd:
		parts = append(parts, fmt.Sprintf("add %s dir=%s action=%s proto=%s",
			name,
			strings.ToLower(strings.TrimSpace(req.Direction)),
			strings.ToLower(strings.TrimSpace(req.RuleAction)),
			defaultIfEmpty(strings.ToLower(strings.TrimSpace(req.Protocol)), FirewallProtoAny),
		))
		if p := strings.TrimSpace(req.LocalPorts); p != "" {
			parts = append(parts, "localPorts="+p)
		}
		if p := strings.TrimSpace(req.RemotePorts); p != "" {
			parts = append(parts, "remotePorts="+p)
		}
		if p := strings.TrimSpace(req.Program); p != "" {
			parts = append(parts, "program="+p)
		}
		if pr := strings.TrimSpace(req.Profile); pr != "" {
			parts = append(parts, "profile="+strings.ToLower(pr))
		}
	case FirewallActionRemove:
		parts = append(parts, "remove "+name)
	case FirewallActionList:
		if name != "" {
			parts = append(parts, "list "+name)
		} else {
			parts = append(parts, "list")
		}
	default:
		parts = append(parts, action+" "+name)
	}
	return SanitizeSummary(strings.Join(parts, " "))
}

func defaultIfEmpty(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

func rewrapRefusalCategory(err error, cat Category) error {
	if re, ok := AsRefusal(err); ok {
		return NewRefusal(re.Code, cat, re.Detail)
	}
	return err
}

// Execute validates and runs one ownership-guarded firewall operation.
func (c *FirewallController) Execute(ctx context.Context, callerSID string, req FirewallRequest) (FirewallResult, error) {
	if err := ctx.Err(); err != nil {
		return FirewallResult{}, err
	}
	_ = callerSID
	action := strings.ToLower(strings.TrimSpace(req.Action))
	switch action {
	case FirewallActionAdd:
		return c.addRule(ctx, req)
	case FirewallActionRemove:
		return c.removeRule(ctx, req.Name)
	case FirewallActionList:
		return c.listRules(ctx, req.Name)
	default:
		return FirewallResult{}, NewRefusal(RefusalBadRequest, CategoryFirewall,
			fmt.Sprintf("unsupported firewall action %q (want add, remove, or list)", req.Action))
	}
}

func (c *FirewallController) addRule(ctx context.Context, req FirewallRequest) (FirewallResult, error) {
	shortName, fullName, err := ValidateFirewallShortName(req.Name)
	if err != nil {
		return FirewallResult{}, err
	}
	dir, err := ParseFirewallDirection(req.Direction)
	if err != nil {
		return FirewallResult{}, err
	}
	ruleAction, err := ParseFirewallRuleAction(req.RuleAction)
	if err != nil {
		return FirewallResult{}, err
	}
	proto, err := ParseFirewallProtocol(req.Protocol)
	if err != nil {
		return FirewallResult{}, err
	}
	localPorts, err := ValidateFirewallPorts("localPorts", req.LocalPorts)
	if err != nil {
		return FirewallResult{}, err
	}
	remotePorts, err := ValidateFirewallPorts("remotePorts", req.RemotePorts)
	if err != nil {
		return FirewallResult{}, err
	}
	if (localPorts != "" || remotePorts != "") && proto == FirewallProtoAny {
		return FirewallResult{}, NewRefusal(RefusalBadRequest, CategoryFirewall,
			"localPorts and remotePorts require protocol tcp or udp")
	}
	program, err := ValidateFirewallProgram(req.Program)
	if err != nil {
		return FirewallResult{}, err
	}
	profile, err := ParseFirewallProfile(req.Profile)
	if err != nil {
		return FirewallResult{}, err
	}

	b := c.backend()
	existing, err := b.List(ctx)
	if err != nil {
		return FirewallResult{}, fmt.Errorf("list firewall rules: %w", err)
	}
	for _, r := range existing {
		if !strings.EqualFold(r.Name, fullName) {
			continue
		}
		if !IsOwnedFirewallRule(r) {
			return FirewallResult{}, NewRefusal(RefusalNotOwned, CategoryFirewall,
				fmt.Sprintf("firewall rule %q already exists and is not owned by FileDO (missing prefix %q and tag %q)",
					r.Name, FirewallRulePrefix, FirewallOwnershipTag))
		}
		return FirewallResult{}, NewRefusal(RefusalFailed, CategoryFirewall,
			fmt.Sprintf("firewall rule %q already exists", fullName))
	}

	stored := FirewallStoredRule{
		FirewallRule: FirewallRule{
			Name:        fullName,
			ShortName:   shortName,
			Direction:   dir,
			Action:      ruleAction,
			Protocol:    proto,
			LocalPorts:  localPorts,
			RemotePorts: remotePorts,
			Program:     program,
			Profile:     profile,
			Group:       FirewallOwnershipTag,
			Owned:       true,
		},
		Description: FirewallOwnershipTag,
		Enabled:     true,
	}
	if err := b.Add(ctx, stored); err != nil {
		return FirewallResult{}, fmt.Errorf("add firewall rule %q: %w", fullName, err)
	}
	return FirewallResult{
		Action: FirewallActionAdd,
		Name:   fullName,
		Rules:  []FirewallRule{stored.FirewallRule},
	}, nil
}

func (c *FirewallController) removeRule(ctx context.Context, rawName string) (FirewallResult, error) {
	name, err := ValidateFirewallLookupName(rawName)
	if err != nil {
		return FirewallResult{}, err
	}
	b := c.backend()
	existing, err := b.List(ctx)
	if err != nil {
		return FirewallResult{}, fmt.Errorf("list firewall rules: %w", err)
	}

	var matched []FirewallStoredRule
	hasPrefix := len(name) >= len(FirewallRulePrefix) && strings.EqualFold(name[:len(FirewallRulePrefix)], FirewallRulePrefix)
	if hasPrefix {
		for _, r := range existing {
			if strings.EqualFold(r.Name, name) {
				matched = append(matched, r)
			}
		}
	} else {
		prefixed := FirewallRulePrefix + name
		for _, r := range existing {
			if strings.EqualFold(r.Name, prefixed) {
				matched = append(matched, r)
			}
		}
		if len(matched) == 0 {
			for _, r := range existing {
				if strings.EqualFold(r.Name, name) {
					matched = append(matched, r)
				}
			}
		}
	}

	if len(matched) == 0 {
		return FirewallResult{}, NewRefusal(RefusalFailed, CategoryFirewall,
			fmt.Sprintf("firewall rule %q does not exist", name))
	}
	for _, r := range matched {
		if !IsOwnedFirewallRule(r) {
			return FirewallResult{}, NewRefusal(RefusalNotOwned, CategoryFirewall,
				fmt.Sprintf("refusing to remove firewall rule %q: it does not carry FileDO ownership prefix %q and tag %q",
					r.Name, FirewallRulePrefix, FirewallOwnershipTag))
		}
	}
	targetName := matched[0].Name
	if err := b.Remove(ctx, targetName); err != nil {
		return FirewallResult{}, fmt.Errorf("remove firewall rule %q: %w", targetName, err)
	}
	return FirewallResult{
		Action: FirewallActionRemove,
		Name:   targetName,
	}, nil
}

func (c *FirewallController) listRules(ctx context.Context, rawFilter string) (FirewallResult, error) {
	var filter string
	if rawFilter != "" {
		var err error
		filter, err = ValidateFirewallLookupName(rawFilter)
		if err != nil {
			return FirewallResult{}, err
		}
	}
	existing, err := c.backend().List(ctx)
	if err != nil {
		return FirewallResult{}, fmt.Errorf("list firewall rules: %w", err)
	}
	owned := make([]FirewallRule, 0)
	for _, r := range existing {
		if !IsOwnedFirewallRule(r) {
			continue
		}
		if filter != "" && !strings.EqualFold(r.Name, filter) && !strings.EqualFold(r.Name, FirewallRulePrefix+filter) {
			continue
		}
		out := r.FirewallRule
		out.ShortName = strings.TrimPrefix(r.Name, FirewallRulePrefix)
		out.Owned = true
		owned = append(owned, out)
	}
	sort.Slice(owned, func(i, j int) bool {
		li, lj := strings.ToLower(owned[i].Name), strings.ToLower(owned[j].Name)
		if li != lj {
			return li < lj
		}
		return owned[i].Name < owned[j].Name
	})
	return FirewallResult{
		Action: FirewallActionList,
		Rules:  owned,
	}, nil
}

// --- Live Windows Firewall COM backend (HNetCfg.FwPolicy2) ---

type windowsFirewallBackend struct{}

func withFirewallRules(ctx context.Context, fn func(rules *ole.IDispatch) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	const rpcEChangedMode = 0x80010106
	hr := ole.CoInitializeEx(0, ole.COINIT_MULTITHREADED)
	if hr != nil {
		var oe *ole.OleError
		code := uint32(0)
		if oleErr, ok := hr.(*ole.OleError); ok {
			oe = oleErr
			code = uint32(oe.Code())
		}
		if code != 0 && code != 1 && code != rpcEChangedMode {
			return fmt.Errorf("initialize COM for firewall: %w", hr)
		}
		if code == 0 || code == 1 {
			defer ole.CoUninitialize()
		}
	} else {
		defer ole.CoUninitialize()
	}

	unknown, err := oleutil.CreateObject("HNetCfg.FwPolicy2")
	if err != nil {
		return fmt.Errorf("create HNetCfg.FwPolicy2: %w", err)
	}
	defer unknown.Release()

	policy, err := unknown.QueryInterface(ole.IID_IDispatch)
	if err != nil {
		return fmt.Errorf("query HNetCfg.FwPolicy2 IDispatch: %w", err)
	}
	defer policy.Release()

	rulesVar, err := oleutil.GetProperty(policy, "Rules")
	if err != nil {
		return fmt.Errorf("get firewall Rules collection: %w", err)
	}
	defer func() { _ = rulesVar.Clear() }()
	rules := rulesVar.ToIDispatch()
	if rules == nil {
		return fmt.Errorf("firewall Rules collection is nil")
	}
	return fn(rules)
}

func (windowsFirewallBackend) List(ctx context.Context) ([]FirewallStoredRule, error) {
	var out []FirewallStoredRule
	err := withFirewallRules(ctx, func(rules *ole.IDispatch) error {
		return oleutil.ForEach(rules, func(v *ole.VARIANT) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			defer func() { _ = v.Clear() }()
			ruleDisp := v.ToIDispatch()
			if ruleDisp == nil {
				return nil
			}
			r := FirewallStoredRule{
				FirewallRule: FirewallRule{
					Name:        oleStringProp(ruleDisp, "Name"),
					Direction:   firewallDirFromCOM(oleIntProp(ruleDisp, "Direction")),
					Action:      firewallActionFromCOM(oleIntProp(ruleDisp, "Action")),
					Protocol:    firewallProtoFromCOM(oleIntProp(ruleDisp, "Protocol")),
					LocalPorts:  oleStringProp(ruleDisp, "LocalPorts"),
					RemotePorts: oleStringProp(ruleDisp, "RemotePorts"),
					Program:     oleStringProp(ruleDisp, "ApplicationName"),
					Profile:     firewallProfileFromCOM(oleIntProp(ruleDisp, "Profiles")),
					Group:       oleStringProp(ruleDisp, "Grouping"),
				},
				Description: oleStringProp(ruleDisp, "Description"),
				Enabled:     oleBoolProp(ruleDisp, "Enabled"),
			}
			r.Owned = IsOwnedFirewallRule(r)
			out = append(out, r)
			return nil
		})
	})
	return out, err
}

func (windowsFirewallBackend) Add(ctx context.Context, rule FirewallStoredRule) error {
	return withFirewallRules(ctx, func(rules *ole.IDispatch) error {
		unknown, err := oleutil.CreateObject("HNetCfg.FWRule")
		if err != nil {
			return fmt.Errorf("create HNetCfg.FWRule: %w", err)
		}
		defer unknown.Release()

		ruleDisp, err := unknown.QueryInterface(ole.IID_IDispatch)
		if err != nil {
			return fmt.Errorf("query HNetCfg.FWRule IDispatch: %w", err)
		}
		defer ruleDisp.Release()

		dir := netFwRuleDirIn
		if rule.Direction == FirewallDirOut {
			dir = netFwRuleDirOut
		}
		action := netFwActionAllow
		if rule.Action == FirewallRuleBlock {
			action = netFwActionBlock
		}
		proto := netFwIPProtocolAny
		switch rule.Protocol {
		case FirewallProtoTCP:
			proto = netFwIPProtocolTCP
		case FirewallProtoUDP:
			proto = netFwIPProtocolUDP
		}
		profiles := netFwProfileAll
		switch rule.Profile {
		case FirewallProfileDomain:
			profiles = netFwProfileDomain
		case FirewallProfilePrivate:
			profiles = netFwProfilePrivate
		case FirewallProfilePublic:
			profiles = netFwProfilePublic
		}

		// Protocol MUST be set before LocalPorts or RemotePorts in Windows Firewall COM.
		props := []struct {
			name string
			val  any
		}{
			{"Name", rule.Name},
			{"Description", rule.Description},
			{"Grouping", rule.Group},
			{"Direction", dir},
			{"Action", action},
			{"Protocol", proto},
		}
		if rule.LocalPorts != "" {
			props = append(props, struct {
				name string
				val  any
			}{"LocalPorts", rule.LocalPorts})
		}
		if rule.RemotePorts != "" {
			props = append(props, struct {
				name string
				val  any
			}{"RemotePorts", rule.RemotePorts})
		}
		if rule.Program != "" {
			props = append(props, struct {
				name string
				val  any
			}{"ApplicationName", rule.Program})
		}
		props = append(props,
			struct {
				name string
				val  any
			}{"Profiles", profiles},
			struct {
				name string
				val  any
			}{"Enabled", rule.Enabled},
		)
		for _, p := range props {
			if _, err := oleutil.PutProperty(ruleDisp, p.name, p.val); err != nil {
				return fmt.Errorf("set firewall rule property %s: %w", p.name, err)
			}
		}
		if _, err := oleutil.CallMethod(rules, "Add", ruleDisp); err != nil {
			return fmt.Errorf("Rules.Add: %w", err)
		}
		return nil
	})
}

func (windowsFirewallBackend) Remove(ctx context.Context, name string) error {
	return withFirewallRules(ctx, func(rules *ole.IDispatch) error {
		_, err := oleutil.CallMethod(rules, "Remove", name)
		return err
	})
}

func oleStringProp(disp *ole.IDispatch, name string) string {
	v, err := oleutil.GetProperty(disp, name)
	if err != nil {
		return ""
	}
	defer func() { _ = v.Clear() }()
	return v.ToString()
}

func oleIntProp(disp *ole.IDispatch, name string) int32 {
	v, err := oleutil.GetProperty(disp, name)
	if err != nil {
		return 0
	}
	defer func() { _ = v.Clear() }()
	if val, ok := v.Value().(int32); ok {
		return val
	}
	if val, ok := v.Value().(int64); ok {
		return int32(val)
	}
	if val, ok := v.Value().(int); ok {
		return int32(val)
	}
	return 0
}

func oleBoolProp(disp *ole.IDispatch, name string) bool {
	v, err := oleutil.GetProperty(disp, name)
	if err != nil {
		return false
	}
	defer func() { _ = v.Clear() }()
	if val, ok := v.Value().(bool); ok {
		return val
	}
	return false
}

func firewallDirFromCOM(v int32) string {
	switch v {
	case netFwRuleDirIn:
		return FirewallDirIn
	case netFwRuleDirOut:
		return FirewallDirOut
	default:
		return ""
	}
}

func firewallActionFromCOM(v int32) string {
	switch v {
	case netFwActionAllow:
		return FirewallRuleAllow
	case netFwActionBlock:
		return FirewallRuleBlock
	default:
		return ""
	}
}

func firewallProtoFromCOM(v int32) string {
	switch v {
	case netFwIPProtocolTCP:
		return FirewallProtoTCP
	case netFwIPProtocolUDP:
		return FirewallProtoUDP
	case netFwIPProtocolAny:
		return FirewallProtoAny
	default:
		return strconv.Itoa(int(v))
	}
}

func firewallProfileFromCOM(v int32) string {
	switch v {
	case netFwProfileDomain:
		return FirewallProfileDomain
	case netFwProfilePrivate:
		return FirewallProfilePrivate
	case netFwProfilePublic:
		return FirewallProfilePublic
	case netFwProfileAll, netFwProfileDomain | netFwProfilePrivate | netFwProfilePublic:
		return FirewallProfileAny
	default:
		return FirewallProfileAny
	}
}
