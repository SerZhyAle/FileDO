//go:build windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/sys/windows/registry"

	"filedo/fsx"
)

// Policy reader and structured input validator for FileDO MCP external program execution (FILEDO-1965).
//
// Policy lives under HKLM\Software\FileDO\McpPrograms, which only an elevated process may write;
// FileDO reads it strictly read-only and never writes to it (scripts/mcp-programs.ps1 manages it for the owner).
// When the key or Mode value is absent or unrecognized, execution fails closed in "disabled" mode.

type mcpProgramMode string

const (
	mcpProgramModeDisabled     mcpProgramMode = "disabled"
	mcpProgramModeApprovedList mcpProgramMode = "approved-list"
	mcpProgramModeRules        mcpProgramMode = "rules"
	mcpProgramModeFullLocal    mcpProgramMode = "full-local"

	reasonPolicyDenied  = "policy-denied"
	reasonOutsideFolder = "outside-folder"

	mcpProgramDefaultTimeout    = 2 * time.Minute
	mcpProgramMaxTimeout        = time.Hour
	mcpProgramMaxSilenceTimeout = time.Hour
	mcpProgramMaxProgramChars   = 1024
	mcpProgramMaxPathChars      = 4096
	mcpProgramMaxArgs           = 256
	mcpProgramMaxArgChars       = 16384
	mcpProgramMaxTotalArgChars  = 65536
	mcpProgramMaxEnvVars        = 64
	mcpProgramMaxEnvKeyChars    = 128
	mcpProgramMaxEnvValChars    = 8192
	mcpProgramMaxSecretEnv      = 32

	mcpProgramDefaultRuleOrder = 100
)

// mcpProgramHive and mcpProgramKeyPath point at HKLM; tests swap them to a scratch HKCU key.
var (
	mcpProgramHive    = registry.LOCAL_MACHINE
	mcpProgramKeyPath = `Software\FileDO\McpPrograms`
)

// mcpProgramRule is one ordered allow or deny entry under HKLM\Software\FileDO\McpPrograms\Rules\<name>.
type mcpProgramRule struct {
	Name      string
	Effect    string // "allow" or "deny"
	Order     uint32
	Program   string
	Folders   []string
	AllowArgs bool
	Timeout   time.Duration
}

// mcpProgramPolicy is a read-only snapshot of the owner's MCP program policy.
type mcpProgramPolicy struct {
	Mode                  mcpProgramMode
	DefaultTimeout        time.Duration
	MaxTimeout            time.Duration
	DefaultSilenceTimeout time.Duration
	AllowedFolders        []string
	Rules                 []mcpProgramRule
}

// mcpProgramRequest carries structured launch parameters validated before any process starts.
type mcpProgramRequest struct {
	Program        string
	Args           []string
	Cwd            string
	Env            map[string]string
	SecretEnv      []string
	Timeout        string
	SilenceTimeout string
	TimeoutDur     time.Duration
	SilenceDur     time.Duration
}

// mcpProgramDecision is the validated, policy-approved launch specification.
type mcpProgramDecision struct {
	Mode           mcpProgramMode
	MatchedRule    string
	Program        string
	Args           []string
	Cwd            string
	Env            map[string]string
	SecretEnv      []string
	Timeout        time.Duration
	SilenceTimeout time.Duration
}

func defaultMCPProgramPolicy() mcpProgramPolicy {
	return mcpProgramPolicy{
		Mode:           mcpProgramModeDisabled,
		DefaultTimeout: mcpProgramDefaultTimeout,
		MaxTimeout:     mcpProgramMaxTimeout,
	}
}

func parseMCPProgramMode(raw string) (mcpProgramMode, bool) {
	switch mcpProgramMode(strings.ToLower(strings.TrimSpace(raw))) {
	case mcpProgramModeDisabled:
		return mcpProgramModeDisabled, true
	case mcpProgramModeApprovedList:
		return mcpProgramModeApprovedList, true
	case mcpProgramModeRules:
		return mcpProgramModeRules, true
	case mcpProgramModeFullLocal:
		return mcpProgramModeFullLocal, true
	default:
		return mcpProgramModeDisabled, false
	}
}

// readMCPProgramPolicy reads the policy strictly read-only. Missing or unreadable keys fail closed to disabled.
func readMCPProgramPolicy() mcpProgramPolicy {
	p := defaultMCPProgramPolicy()
	k, err := registry.OpenKey(mcpProgramHive, mcpProgramKeyPath, registry.QUERY_VALUE|registry.ENUMERATE_SUB_KEYS|registry.WOW64_64KEY)
	if err != nil {
		return p
	}
	defer k.Close()

	rawMode, _, err := k.GetStringValue("Mode")
	if err != nil {
		return p
	}
	mode, ok := parseMCPProgramMode(rawMode)
	if !ok {
		return p
	}
	p.Mode = mode

	if v, _, err := k.GetIntegerValue("MaxTimeoutSeconds"); err == nil && v > 0 {
		p.MaxTimeout = clampDurationSeconds(v, mcpProgramMaxTimeout)
	}
	if v, _, err := k.GetIntegerValue("DefaultTimeoutSeconds"); err == nil && v > 0 {
		p.DefaultTimeout = clampDurationSeconds(v, p.MaxTimeout)
	}
	if p.DefaultTimeout > p.MaxTimeout {
		p.DefaultTimeout = p.MaxTimeout
	}
	if v, _, err := k.GetIntegerValue("DefaultSilenceTimeoutSeconds"); err == nil && v > 0 {
		p.DefaultSilenceTimeout = clampDurationSeconds(v, mcpProgramMaxSilenceTimeout)
	}
	if folders, _, err := k.GetStringsValue("AllowedFolders"); err == nil {
		p.AllowedFolders = filterNonEmptyStrings(folders)
	}

	rulesKey, err := registry.OpenKey(k, "Rules", registry.QUERY_VALUE|registry.ENUMERATE_SUB_KEYS|registry.WOW64_64KEY)
	if err != nil {
		return p
	}
	defer rulesKey.Close()

	names, err := rulesKey.ReadSubKeyNames(-1)
	if err != nil {
		return p
	}
	for _, name := range names {
		if r, ok := readMCPProgramRule(rulesKey, name, p.MaxTimeout); ok {
			p.Rules = append(p.Rules, r)
		}
	}
	sort.SliceStable(p.Rules, func(i, j int) bool {
		if p.Rules[i].Order != p.Rules[j].Order {
			return p.Rules[i].Order < p.Rules[j].Order
		}
		return strings.ToLower(p.Rules[i].Name) < strings.ToLower(p.Rules[j].Name)
	})
	return p
}

func readMCPProgramRule(rulesKey registry.Key, name string, maxTimeout time.Duration) (mcpProgramRule, bool) {
	r := mcpProgramRule{
		Name:      name,
		Order:     mcpProgramDefaultRuleOrder,
		AllowArgs: true,
	}
	k, err := registry.OpenKey(rulesKey, name, registry.QUERY_VALUE|registry.WOW64_64KEY)
	if err != nil {
		return r, false
	}
	defer k.Close()

	effect, _, err := k.GetStringValue("Effect")
	if err != nil {
		return r, false
	}
	effect = strings.ToLower(strings.TrimSpace(effect))
	if effect != "allow" && effect != "deny" {
		return r, false
	}
	r.Effect = effect

	prog, _, err := k.GetStringValue("Program")
	if err != nil || strings.TrimSpace(prog) == "" {
		return r, false
	}
	r.Program = strings.TrimSpace(prog)

	if v, _, err := k.GetIntegerValue("Order"); err == nil {
		if v > uint64(^uint32(0)) {
			r.Order = ^uint32(0)
		} else {
			r.Order = uint32(v)
		}
	}
	// A folder restriction that cannot be read must not silently widen an approval.
	folders, _, err := k.GetStringsValue("Folders")
	if err != nil {
		if err != registry.ErrNotExist {
			return r, false
		}
	} else {
		r.Folders = filterNonEmptyStrings(folders)
	}
	if v, _, err := k.GetIntegerValue("AllowArgs"); err == nil {
		r.AllowArgs = v == 1
	}
	if v, _, err := k.GetIntegerValue("TimeoutSeconds"); err == nil && v > 0 {
		r.Timeout = clampDurationSeconds(v, maxTimeout)
	}
	return r, true
}

func clampDurationSeconds(v uint64, maxDur time.Duration) time.Duration {
	maxSec := uint64(maxDur / time.Second)
	if maxSec == 0 {
		return maxDur
	}
	if v > maxSec {
		v = maxSec
	}
	return time.Duration(v) * time.Second
}

func filterNonEmptyStrings(in []string) []string {
	var out []string
	for _, s := range in {
		if t := strings.TrimSpace(s); t != "" {
			out = append(out, t)
		}
	}
	return out
}

func mcpProgramEnabled() bool {
	return readMCPProgramPolicy().Mode != mcpProgramModeDisabled
}

func mcpProgramRefusal(code int, reason, format string, a ...interface{}) error {
	return &jsonRefusalError{code: code, reason: reason, err: fmt.Errorf(format, a...)}
}

// evaluateMCPProgramRequest reads the current HKLM policy and evaluates req before any process exists.
func evaluateMCPProgramRequest(req mcpProgramRequest) (mcpProgramDecision, error) {
	return readMCPProgramPolicy().Evaluate(req)
}

// Evaluate validates req and checks it against policy p. Every refusal happens here before any process starts.
func (p mcpProgramPolicy) Evaluate(req mcpProgramRequest) (mcpProgramDecision, error) {
	var none mcpProgramDecision
	if p.Mode == "" || p.Mode == mcpProgramModeDisabled {
		return none, mcpProgramRefusal(12, reasonSwitchOff,
			`MCP program execution is refused: policy mode is disabled (HKLM\%s, value Mode; modes: disabled, approved-list, rules, full-local); only the owner enables it with Administrator rights via scripts/mcp-programs.ps1`,
			mcpProgramKeyPath)
	}

	maxTimeout := p.MaxTimeout
	if maxTimeout <= 0 {
		maxTimeout = mcpProgramMaxTimeout
	}
	defaultTimeout := p.DefaultTimeout
	if defaultTimeout <= 0 || defaultTimeout > maxTimeout {
		defaultTimeout = min(mcpProgramDefaultTimeout, maxTimeout)
	}

	timeout, explicitTimeout, err := resolveMCPProgramTimeout(req.Timeout, req.TimeoutDur, defaultTimeout, maxTimeout, "timeout")
	if err != nil {
		return none, err
	}
	silenceTimeout, explicitSilence, err := resolveMCPProgramTimeout(req.SilenceTimeout, req.SilenceDur, p.DefaultSilenceTimeout, mcpProgramMaxSilenceTimeout, "silenceTimeout")
	if err != nil {
		return none, err
	}
	if silenceTimeout > 0 && timeout > 0 && silenceTimeout > timeout {
		return none, mcpProgramRefusal(10, reasonBadArgument, "silenceTimeout (%s) must not exceed timeout (%s)", silenceTimeout, timeout)
	}

	if err := validateMCPProgramInputs(req); err != nil {
		return none, err
	}

	effectiveCwd := req.Cwd
	if effectiveCwd == "" {
		effectiveCwd, _ = os.Getwd()
	}

	target := resolveMCPProgramTarget(req.Program, effectiveCwd)

	decision := mcpProgramDecision{
		Mode:           p.Mode,
		Program:        req.Program,
		Args:           slices.Clone(req.Args),
		Cwd:            req.Cwd,
		Env:            cloneStringMap(req.Env),
		SecretEnv:      slices.Clone(req.SecretEnv),
		Timeout:        timeout,
		SilenceTimeout: silenceTimeout,
	}

	applyRuleLimits := func(r mcpProgramRule) error {
		if !r.AllowArgs && len(req.Args) > 0 {
			return mcpProgramRefusal(12, reasonPolicyDenied, "rule %q does not allow caller arguments", r.Name)
		}
		if r.Timeout > 0 && decision.Timeout > r.Timeout {
			if explicitTimeout {
				return mcpProgramRefusal(10, reasonBadArgument, "timeout (%s) exceeds rule %q limit (%s)", decision.Timeout, r.Name, r.Timeout)
			}
			decision.Timeout = r.Timeout
			if decision.SilenceTimeout > decision.Timeout {
				if explicitSilence {
					return mcpProgramRefusal(10, reasonBadArgument, "silenceTimeout (%s) must not exceed rule %q timeout (%s)", decision.SilenceTimeout, r.Name, decision.Timeout)
				}
				decision.SilenceTimeout = decision.Timeout
			}
		}
		decision.MatchedRule = r.Name
		return nil
	}

	switch p.Mode {
	case mcpProgramModeFullLocal:
		if r, denied := findMatchingMCPDenyRule(p.Rules, target, effectiveCwd); denied {
			return none, mcpProgramRefusal(12, reasonPolicyDenied, "program %q is denied by rule %q (mode: %s)", req.Program, r.Name, p.Mode)
		}
		if len(p.AllowedFolders) > 0 && !mcpProgramWithinAnyFolder(effectiveCwd, p.AllowedFolders) {
			return none, mcpProgramRefusal(12, reasonOutsideFolder, "working folder %q is outside AllowedFolders (mode: %s)", effectiveCwd, p.Mode)
		}
		return decision, nil

	case mcpProgramModeApprovedList:
		if r, denied := findMatchingMCPDenyRule(p.Rules, target, effectiveCwd); denied {
			return none, mcpProgramRefusal(12, reasonPolicyDenied, "program %q is denied by rule %q (mode: %s)", req.Program, r.Name, p.Mode)
		}
		outsideRule := ""
		for _, r := range p.Rules {
			if r.Effect != "allow" {
				continue
			}
			if !mcpProgramMatchesRule(r.Program, target, false) {
				continue
			}
			if len(r.Folders) > 0 && !mcpProgramWithinAnyFolder(effectiveCwd, r.Folders) {
				if outsideRule == "" {
					outsideRule = r.Name
				}
				continue
			}
			if len(p.AllowedFolders) > 0 && !mcpProgramWithinAnyFolder(effectiveCwd, p.AllowedFolders) {
				return none, mcpProgramRefusal(12, reasonOutsideFolder, "working folder %q is outside AllowedFolders (mode: %s)", effectiveCwd, p.Mode)
			}
			if err := applyRuleLimits(r); err != nil {
				return none, err
			}
			return decision, nil
		}
		if outsideRule != "" {
			return none, mcpProgramRefusal(12, reasonOutsideFolder, "working folder %q is outside folders allowed by rule %q (mode: %s)", effectiveCwd, outsideRule, p.Mode)
		}
		return none, mcpProgramRefusal(12, reasonPolicyDenied, "program %q is not approved (mode: %s)", req.Program, p.Mode)

	case mcpProgramModeRules:
		outsideRule := ""
		for _, r := range p.Rules {
			if !mcpProgramMatchesRule(r.Program, target, true) {
				continue
			}
			if r.Effect == "deny" {
				if len(r.Folders) == 0 || mcpProgramWithinAnyFolder(effectiveCwd, r.Folders) {
					return none, mcpProgramRefusal(12, reasonPolicyDenied, "program %q is denied by rule %q (mode: %s)", req.Program, r.Name, p.Mode)
				}
				continue
			}
			if r.Effect != "allow" {
				continue
			}
			if len(r.Folders) > 0 && !mcpProgramWithinAnyFolder(effectiveCwd, r.Folders) {
				if outsideRule == "" {
					outsideRule = r.Name
				}
				continue
			}
			if len(p.AllowedFolders) > 0 && !mcpProgramWithinAnyFolder(effectiveCwd, p.AllowedFolders) {
				return none, mcpProgramRefusal(12, reasonOutsideFolder, "working folder %q is outside AllowedFolders (mode: %s)", effectiveCwd, p.Mode)
			}
			if err := applyRuleLimits(r); err != nil {
				return none, err
			}
			return decision, nil
		}
		if outsideRule != "" {
			return none, mcpProgramRefusal(12, reasonOutsideFolder, "working folder %q is outside folders allowed by rule %q (mode: %s)", effectiveCwd, outsideRule, p.Mode)
		}
		return none, mcpProgramRefusal(12, reasonPolicyDenied, "program %q is denied by default (mode: %s)", req.Program, p.Mode)

	default:
		return none, mcpProgramRefusal(12, reasonSwitchOff,
			`MCP program execution is refused: policy mode is disabled (HKLM\%s, value Mode; modes: disabled, approved-list, rules, full-local); only the owner enables it with Administrator rights via scripts/mcp-programs.ps1`,
			mcpProgramKeyPath)
	}
}

func resolveMCPProgramTimeout(raw string, dur time.Duration, defaultDur, maxDur time.Duration, name string) (time.Duration, bool, error) {
	if raw != "" {
		parsed, err := parseGuardDuration(raw)
		if err != nil {
			return 0, true, mcpProgramRefusal(10, reasonBadArgument, "%s: %v", name, err)
		}
		if parsed > maxDur {
			return 0, true, mcpProgramRefusal(10, reasonBadArgument, "%s (%s) exceeds maximum (%s)", name, parsed, maxDur)
		}
		return parsed, true, nil
	}
	if dur < 0 {
		return 0, true, mcpProgramRefusal(10, reasonBadArgument, "%s must be positive", name)
	}
	if dur > 0 {
		if dur > maxDur {
			return 0, true, mcpProgramRefusal(10, reasonBadArgument, "%s (%s) exceeds maximum (%s)", name, dur, maxDur)
		}
		return dur, true, nil
	}
	return defaultDur, false, nil
}

func validateMCPProgramInputs(req mcpProgramRequest) error {
	if strings.TrimSpace(req.Program) == "" {
		return mcpProgramRefusal(10, reasonBadArgument, "program is required")
	}
	if !utf8.ValidString(req.Program) || utf8.RuneCountInString(req.Program) > mcpProgramMaxProgramChars {
		return mcpProgramRefusal(10, reasonBadArgument, "program must be valid UTF-8 of at most %d characters", mcpProgramMaxProgramChars)
	}
	if strings.ContainsRune(req.Program, 0) {
		return mcpProgramRefusal(10, reasonBadArgument, "program contains a NUL byte")
	}
	if strings.ContainsFunc(req.Program, unicode.IsControl) {
		return mcpProgramRefusal(10, reasonBadArgument, "program contains a control character")
	}

	if len(req.Args) > mcpProgramMaxArgs {
		return mcpProgramRefusal(10, reasonBadArgument, "%d arguments supplied; at most %d are allowed", len(req.Args), mcpProgramMaxArgs)
	}
	totalRunes := 0
	for i, arg := range req.Args {
		if !utf8.ValidString(arg) {
			return mcpProgramRefusal(10, reasonBadArgument, "argument %d is not valid UTF-8", i+1)
		}
		if strings.ContainsRune(arg, 0) {
			return mcpProgramRefusal(10, reasonBadArgument, "argument %d contains a NUL byte", i+1)
		}
		if strings.ContainsFunc(arg, unicode.IsControl) {
			return mcpProgramRefusal(10, reasonBadArgument, "argument %d contains a control character", i+1)
		}
		n := utf8.RuneCountInString(arg)
		if n > mcpProgramMaxArgChars {
			return mcpProgramRefusal(10, reasonBadArgument, "argument %d exceeds %d characters", i+1, mcpProgramMaxArgChars)
		}
		totalRunes += n
		if totalRunes > mcpProgramMaxTotalArgChars {
			return mcpProgramRefusal(10, reasonBadArgument, "total argument length exceeds %d characters", mcpProgramMaxTotalArgChars)
		}
	}

	if req.Cwd != "" {
		if !utf8.ValidString(req.Cwd) || utf8.RuneCountInString(req.Cwd) > mcpProgramMaxPathChars {
			return mcpProgramRefusal(10, reasonBadArgument, "cwd must be valid UTF-8 of at most %d characters", mcpProgramMaxPathChars)
		}
		if strings.ContainsRune(req.Cwd, 0) {
			return mcpProgramRefusal(10, reasonBadArgument, "cwd contains a NUL byte")
		}
		if strings.ContainsFunc(req.Cwd, unicode.IsControl) {
			return mcpProgramRefusal(10, reasonBadArgument, "cwd contains a control character")
		}
		if !filepath.IsAbs(req.Cwd) {
			return mcpProgramRefusal(10, reasonBadArgument, "cwd must be an absolute path")
		}
	}

	if len(req.Env) > mcpProgramMaxEnvVars {
		return mcpProgramRefusal(10, reasonBadArgument, "%d env variables supplied; at most %d are allowed", len(req.Env), mcpProgramMaxEnvVars)
	}
	envSeen := make(map[string]struct{}, len(req.Env))
	for k, v := range req.Env {
		if !isValidMCPEnvName(k) {
			return mcpProgramRefusal(10, reasonBadArgument, "env key %q is not a valid environment variable name", k)
		}
		lk := strings.ToLower(k)
		if _, dup := envSeen[lk]; dup {
			return mcpProgramRefusal(10, reasonBadArgument, "env contains duplicate variable name %q (case-insensitive)", k)
		}
		envSeen[lk] = struct{}{}
		if !utf8.ValidString(v) || utf8.RuneCountInString(v) > mcpProgramMaxEnvValChars {
			return mcpProgramRefusal(10, reasonBadArgument, "env value for %q must be valid UTF-8 of at most %d characters", k, mcpProgramMaxEnvValChars)
		}
		if strings.ContainsRune(v, 0) {
			return mcpProgramRefusal(10, reasonBadArgument, "env value for %q contains a NUL byte", k)
		}
		if strings.ContainsFunc(v, func(r rune) bool { return unicode.IsControl(r) && r != '\t' }) {
			return mcpProgramRefusal(10, reasonBadArgument, "env value for %q contains a control character", k)
		}
	}

	if len(req.SecretEnv) > mcpProgramMaxSecretEnv {
		return mcpProgramRefusal(10, reasonBadArgument, "%d secretEnv names supplied; at most %d are allowed", len(req.SecretEnv), mcpProgramMaxSecretEnv)
	}
	secretSeen := make(map[string]struct{}, len(req.SecretEnv))
	for _, name := range req.SecretEnv {
		if strings.ContainsRune(name, '=') {
			return mcpProgramRefusal(10, reasonBadArgument, "secretEnv takes environment variable names only, never KEY=VALUE pairs")
		}
		if !isValidMCPEnvName(name) {
			return mcpProgramRefusal(10, reasonBadArgument, "secretEnv entry %q is not a valid environment variable name", name)
		}
		ln := strings.ToLower(name)
		if _, dup := secretSeen[ln]; dup {
			return mcpProgramRefusal(10, reasonBadArgument, "secretEnv contains duplicate variable name %q (case-insensitive)", name)
		}
		if _, clash := envSeen[ln]; clash {
			return mcpProgramRefusal(10, reasonBadArgument, "variable %q cannot appear in both env and secretEnv", name)
		}
		secretSeen[ln] = struct{}{}
	}
	return nil
}

func isValidMCPEnvName(name string) bool {
	if name == "" || len(name) > mcpProgramMaxEnvKeyChars {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		isAlpha := (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || c == '_'
		if i == 0 {
			if !isAlpha {
				return false
			}
			continue
		}
		isDigit := c >= '0' && c <= '9'
		if !isAlpha && !isDigit && c != '.' && c != '-' {
			return false
		}
	}
	return true
}

type mcpProgramTarget struct {
	raw          string
	isPath       bool
	absPath      string
	resolvedPath string
	baseName     string
	resolvedBase string
}

func resolveMCPProgramTarget(program, effectiveCwd string) mcpProgramTarget {
	t := mcpProgramTarget{
		raw:      program,
		isPath:   strings.ContainsAny(program, `\/`) || (len(program) >= 2 && program[1] == ':'),
		baseName: filepath.Base(program),
	}
	if t.isPath {
		abs := program
		if !filepath.IsAbs(abs) && effectiveCwd != "" {
			abs = filepath.Join(effectiveCwd, abs)
		}
		t.absPath = filepath.Clean(abs)
		if resolved, err := fsx.Resolve(t.absPath); err == nil && resolved != "" {
			t.resolvedPath = filepath.Clean(resolved)
			t.resolvedBase = filepath.Base(t.resolvedPath)
		}
	} else {
		if found, err := exec.LookPath(program); err == nil && found != "" {
			t.absPath = filepath.Clean(found)
			if resolved, err := fsx.Resolve(t.absPath); err == nil && resolved != "" {
				t.resolvedPath = filepath.Clean(resolved)
				t.resolvedBase = filepath.Base(t.resolvedPath)
			}
		}
	}
	return t
}

func findMatchingMCPDenyRule(rules []mcpProgramRule, target mcpProgramTarget, effectiveCwd string) (mcpProgramRule, bool) {
	for _, r := range rules {
		if r.Effect != "deny" {
			continue
		}
		if !mcpProgramMatchesRule(r.Program, target, true) {
			continue
		}
		if len(r.Folders) == 0 || mcpProgramWithinAnyFolder(effectiveCwd, r.Folders) {
			return r, true
		}
	}
	return mcpProgramRule{}, false
}

func mcpProgramMatchesRule(ruleProg string, target mcpProgramTarget, allowWildcards bool) bool {
	ruleProg = strings.TrimSpace(ruleProg)
	if ruleProg == "" {
		return false
	}
	hasWildcard := strings.ContainsAny(ruleProg, "*?")
	if hasWildcard && !allowWildcards {
		return false
	}

	ruleHasPath := strings.ContainsAny(ruleProg, `\/`) || (len(ruleProg) >= 2 && ruleProg[1] == ':')
	if ruleHasPath {
		ruleNorm := strings.ToLower(filepath.Clean(strings.ReplaceAll(ruleProg, "/", `\`)))
		if hasWildcard {
			for _, candidate := range []string{target.absPath, target.resolvedPath} {
				if candidate == "" {
					continue
				}
				candNorm := strings.ToLower(filepath.Clean(strings.ReplaceAll(candidate, "/", `\`)))
				if ok, err := filepath.Match(ruleNorm, candNorm); err == nil && ok {
					return true
				}
			}
			return false
		}
		ruleResolved := ruleNorm
		if resolved, err := fsx.Resolve(ruleProg); err == nil && resolved != "" {
			ruleResolved = strings.ToLower(filepath.Clean(strings.ReplaceAll(resolved, "/", `\`)))
		}
		for _, candidate := range []string{target.absPath, target.resolvedPath} {
			if candidate == "" {
				continue
			}
			candNorm := strings.ToLower(filepath.Clean(strings.ReplaceAll(candidate, "/", `\`)))
			if candNorm == ruleNorm || candNorm == ruleResolved {
				return true
			}
			if same, err := fsx.SameFile(ruleProg, candidate); err == nil && same {
				return true
			}
		}
		return false
	}

	ruleLower := strings.ToLower(ruleProg)
	for _, base := range []string{target.baseName, target.resolvedBase} {
		if base == "" {
			continue
		}
		baseLower := strings.ToLower(base)
		if hasWildcard {
			if ok, err := filepath.Match(ruleLower, baseLower); err == nil && ok {
				return true
			}
			continue
		}
		if baseLower == ruleLower {
			return true
		}
		// Match bare Windows executable names with or without the .exe suffix.
		if strings.TrimSuffix(baseLower, ".exe") == strings.TrimSuffix(ruleLower, ".exe") {
			return true
		}
	}
	return false
}

func mcpProgramWithinAnyFolder(cwd string, folders []string) bool {
	if strings.TrimSpace(cwd) == "" {
		return false
	}
	for _, folder := range folders {
		if !filepath.IsAbs(folder) {
			continue
		}
		if inside, err := fsx.Within(cwd, folder); err == nil && inside {
			return true
		}
	}
	return false
}

func cloneStringMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}
