//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"filedo/privops"
	"filedo/servwire"

	"golang.org/x/sys/windows"
)

// `filedo priv` (FILEDO-2021) is the CLI gateway to the audited privileged
// operations served by filedoserv over servwire. It never bypasses the service
// and never spawns elevated shells. Every category switch is checked inside
// filedoserv against the calling account's administrator-owned HKLM policy key
// (HKLM\Software\FileDO\PrivilegedOps\Users\<SID>).

const (
	privUsage = "Expected priv status|service|env|firewall|hosts|installer|run|rollback ... Run filedo help"

	privStatusTimeout = 10 * time.Second
	privTypedTimeout  = 2*time.Minute + 30*time.Second
	privRunTimeout    = (privops.MaxElevatedTimeoutSeconds + 120) * time.Second

	reasonUnlisted         = "unlisted"
	reasonChecksumMismatch = "checksum-mismatch"
	reasonNotOwned         = "not-owned"
	reasonNotAllowed       = "not-allowed"
	reasonAuditFailed      = "audit-failed"
	reasonServiceDown      = "service-unavailable"
)

var (
	// privPolicySource is strictly read-only; tests redirect it to a scratch HKCU key.
	privPolicySource = privops.DefaultPolicySource(false)
	// privCallerSIDFn resolves the current process token SID; tests may replace it.
	privCallerSIDFn = currentProcessCallerSID
)

func currentProcessCallerSID() (string, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return "", err
	}
	sid := user.User.Sid.String()
	if err := privops.ValidateSID(sid); err != nil {
		return "", err
	}
	return sid, nil
}

// privCallService sends one privileged request exclusively through askIndexService
// (servwire.NewClient().Call in production), respecting ctx, limit, and stop files.
func privCallService(ctx context.Context, limit time.Duration, req servwire.Request) (*servwire.Answer, error) {
	if ctx == nil {
		ctx = inspectContext()
	}
	if limit > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, limit)
		defer cancel()
	} else {
		var cancel context.CancelFunc
		ctx, cancel = context.WithCancel(ctx)
		defer cancel()
	}
	done := make(chan struct{})
	defer close(done)
	go func() {
		tick := time.NewTicker(100 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				return
			case <-tick.C:
				if indexStopped() {
					return
				}
			}
		}
	}()
	a, err := askIndexService(ctx, req)
	switch {
	case indexStopped():
		return nil, errRunStopped
	case err != nil:
		return a, err
	case a == nil:
		return nil, errors.New("the FileDO service gave no answer")
	case !a.OK:
		return a, fmt.Errorf("%w: %s", servwire.ErrRefused, a.Refusal)
	}
	return a, nil
}

func privCategoryForRequest(req servwire.Request) (privops.Category, bool) {
	switch req.Op {
	case servwire.OpPrivService:
		return privops.CategoryServices, true
	case servwire.OpPrivEnv:
		return privops.CategoryEnv, true
	case servwire.OpPrivFirewall:
		return privops.CategoryFirewall, true
	case servwire.OpPrivHosts:
		return privops.CategoryHosts, true
	case servwire.OpPrivInstaller:
		return privops.CategoryInstaller, true
	case servwire.OpPrivElevatedRun:
		return privops.CategoryElevatedRun, true
	default:
		return "", false
	}
}

func privRequestTimeout(req servwire.Request) time.Duration {
	switch req.Op {
	case servwire.OpPrivStatus:
		return privStatusTimeout
	case servwire.OpPrivInstaller, servwire.OpPrivElevatedRun:
		return privRunTimeout
	default:
		return privTypedTimeout
	}
}

func privRefusalData(ref *privops.RefusalError) map[string]interface{} {
	if ref == nil {
		return nil
	}
	m := map[string]interface{}{
		"code":        ref.Code,
		"detail":      ref.Detail,
		"adminScript": privops.AdminScriptDisplay,
	}
	if ref.Category != "" {
		m["category"] = string(ref.Category)
	}
	if ref.SwitchName != "" {
		m["switchName"] = ref.SwitchName
	}
	if ref.SwitchPath != "" {
		m["switchPath"] = ref.SwitchPath
	}
	return m
}

func privRefusalExitAndReason(code string) (int, string) {
	switch code {
	case servwire.RefusalSwitchedOff:
		return 12, reasonSwitchOff
	case servwire.RefusalUnlisted:
		return 12, reasonUnlisted
	case servwire.RefusalChecksumMismatch:
		return 12, reasonChecksumMismatch
	case servwire.RefusalNotOwned:
		return 12, reasonNotOwned
	case servwire.RefusalNotAllowed, privops.RefusalOutsideFolder:
		return 12, reasonNotAllowed
	case servwire.RefusalAuditFailed:
		return 2, reasonAuditFailed
	case servwire.RefusalBadRequest:
		return 10, reasonBadArgument
	case servwire.RefusalBusy:
		return 2, "busy"
	default:
		return 2, "failed"
	}
}

func privSafeLocalSwitchOff(req servwire.Request) *privops.RefusalError {
	sid, err := privCallerSIDFn()
	if err != nil {
		return nil
	}
	pol := privPolicySource.ReadUser(sid)
	if cat, ok := privCategoryForRequest(req); ok {
		if !pol.CategoryEnabled(cat) {
			return privops.NewSwitchOffRefusal(cat, sid, pol.MasterNoAdmin)
		}
		return nil
	}
	if req.Op == servwire.OpPrivRollback && !pol.AnyEnabled() {
		ref := privops.NewSwitchOffRefusal(privops.CategoryServices, sid, pol.MasterNoAdmin)
		if !pol.MasterNoAdmin {
			ref.Category = ""
			ref.SwitchName = "Category*"
			ref.Detail = fmt.Sprintf(
				"privileged rollback is switched off for this account (%s); only the owner enables a category with Administrator rights via %s",
				ref.SwitchPath, privops.AdminScriptDisplay,
			)
		}
		return ref
	}
	return nil
}

// privMapServiceError translates a servwire answer or transport error into a
// structured refusal and a FileDO typed error carrying exit code and reason.
func privMapServiceError(req servwire.Request, a *servwire.Answer, err error) (*privops.RefusalError, error) {
	if errors.Is(err, errRunStopped) {
		return nil, errRunStopped
	}
	if a != nil && !a.OK {
		ref := a.PrivRefusal
		code := a.Refusal
		if ref == nil {
			cat, _ := privCategoryForRequest(req)
			msg := fmt.Sprintf("the FileDO service refused the privileged operation (%s)", code)
			if code == servwire.RefusalSwitchedOff {
				if sid, serr := privCallerSIDFn(); serr == nil {
					ref = privops.NewSwitchOffRefusal(cat, sid, false)
				}
			}
			if ref == nil {
				ref = privops.NewRefusal(code, cat, msg)
			}
		}
		if code == "" {
			code = ref.Code
		}
		exitCode, reason := privRefusalExitAndReason(code)
		return ref, &jsonRefusalError{
			code:   exitCode,
			reason: reason,
			err:    errors.New(ref.Detail),
		}
	}
	if errors.Is(err, servwire.ErrNoAnswer) {
		return nil, exitClassf(2, "the FileDO service did not answer after receiving the request; the requested change may have occurred")
	}
	if ref := privSafeLocalSwitchOff(req); ref != nil {
		return ref, &jsonRefusalError{
			code:   12,
			reason: reasonSwitchOff,
			err:    errors.New(ref.Detail),
		}
	}
	msg := "the FileDO background service is not running or cannot be reached"
	if err != nil {
		msg = fmt.Sprintf("%s: %v", msg, err)
	}
	return nil, &jsonRefusalError{
		code:   11,
		reason: reasonServiceDown,
		err:    errors.New(msg),
	}
}

func parsePrivTimeoutSeconds(raw string) (int, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, exitClassf(10, "--timeout requires a positive duration or number of seconds")
	}
	if n, err := strconv.Atoi(s); err == nil {
		if err := privops.ValidateTimeoutSeconds(n, privops.MaxElevatedTimeoutSeconds); err != nil {
			return 0, exitClassf(10, "--timeout: %v", err)
		}
		return n, nil
	}
	d, err := parseWaitDuration(s)
	if err != nil {
		return 0, exitClassf(10, "--timeout: %v", err)
	}
	sec := int((d + time.Second - 1) / time.Second)
	if sec < 1 || sec > privops.MaxElevatedTimeoutSeconds {
		return 0, exitClassf(10, "--timeout must be between 1s and %ds", privops.MaxElevatedTimeoutSeconds)
	}
	return sec, nil
}

func parsePrivFlagValue(args []string, i *int, flagName, hasVal string, okHasVal bool) (string, error) {
	if okHasVal {
		return hasVal, nil
	}
	if *i+1 >= len(args) {
		return "", exitClassf(10, "%s requires a value", flagName)
	}
	*i++
	return args[*i], nil
}

func stripPrivNoHist(args []string) (out []string, noHist bool) {
	endOpts := false
	for _, tok := range args {
		if !endOpts && tok == "--" {
			endOpts = true
			out = append(out, tok)
			continue
		}
		if !endOpts && isNoHistToken(tok) {
			noHist = true
			continue
		}
		out = append(out, tok)
	}
	return out, noHist
}

func parsePrivCommand(args []string) (command string, target string, req servwire.Request, safeArgs []string, err error) {
	if len(args) == 0 {
		return "priv", "", servwire.Request{}, args, exitClassf(10, "%s", privUsage)
	}
	safeArgs = append([]string(nil), args...)
	sub := strings.ToLower(args[0])
	rest := args[1:]
	switch sub {
	case "status":
		if len(rest) != 0 {
			return "priv status", "", servwire.Request{}, safeArgs, exitClassf(10, "priv status takes no arguments")
		}
		return "priv status", "", servwire.Request{Op: servwire.OpPrivStatus}, safeArgs, nil
	case "service":
		r, tgt, perr := parsePrivServiceArgs(rest)
		return "priv service", tgt, r, safeArgs, perr
	case "env":
		r, tgt, maskedRest, perr := parsePrivEnvArgs(rest)
		safeArgs = append([]string{"env"}, maskedRest...)
		return "priv env", tgt, r, safeArgs, perr
	case "firewall":
		r, tgt, perr := parsePrivFirewallArgs(rest)
		return "priv firewall", tgt, r, safeArgs, perr
	case "hosts":
		r, tgt, perr := parsePrivHostsArgs(rest)
		return "priv hosts", tgt, r, safeArgs, perr
	case "installer":
		r, tgt, perr := parsePrivInstallerArgs(rest)
		return "priv installer", tgt, r, safeArgs, perr
	case "run":
		r, tgt, perr := parsePrivRunArgs(rest)
		return "priv run", tgt, r, safeArgs, perr
	case "rollback":
		r, tgt, perr := parsePrivRollbackArgs(rest)
		return "priv rollback", tgt, r, safeArgs, perr
	default:
		return "priv", "", servwire.Request{}, safeArgs, exitClassf(10, "unknown priv subcommand %q. %s", args[0], privUsage)
	}
}

func parsePrivServiceArgs(args []string) (servwire.Request, string, error) {
	usage := "Expected priv service start|stop|restart <name>, startup <name> <automatic|manual|disabled>, or restore <snapshot-id>"
	if len(args) == 0 {
		return servwire.Request{}, "", exitClassf(10, "%s", usage)
	}
	action := strings.ToLower(args[0])
	switch action {
	case "start", "stop", "restart":
		if len(args) != 2 {
			return servwire.Request{}, "", exitClassf(10, "%s", usage)
		}
		sr := &privops.ServiceRequest{Action: action, Name: args[1]}
		return servwire.Request{Op: servwire.OpPrivService, PrivService: sr}, sr.Name, nil
	case "startup", "set-startup":
		if len(args) != 3 {
			return servwire.Request{}, "", exitClassf(10, "%s", usage)
		}
		mode := strings.ToLower(args[2])
		if mode != "automatic" && mode != "manual" && mode != "disabled" {
			return servwire.Request{}, "", exitClassf(10, "service startup mode must be automatic, manual, or disabled")
		}
		sr := &privops.ServiceRequest{Action: "set-startup", Name: args[1], Mode: mode}
		return servwire.Request{Op: servwire.OpPrivService, PrivService: sr}, sr.Name, nil
	case "restore":
		if len(args) != 2 {
			return servwire.Request{}, "", exitClassf(10, "%s", usage)
		}
		sr := &privops.ServiceRequest{Action: "restore", SnapshotID: args[1]}
		return servwire.Request{Op: servwire.OpPrivService, PrivService: sr}, sr.SnapshotID, nil
	default:
		return servwire.Request{}, "", exitClassf(10, "%s", usage)
	}
}

func parsePrivEnvArgs(args []string) (servwire.Request, string, []string, error) {
	usage := "Expected priv env set <name> <value> [--expand], remove <name>, or restore <snapshot-id>"
	masked := append([]string(nil), args...)
	if len(args) == 0 {
		return servwire.Request{}, "", masked, exitClassf(10, "%s", usage)
	}
	action := strings.ToLower(args[0])
	switch action {
	case "set":
		expand := false
		var words []string
		for _, tok := range args[1:] {
			if strings.EqualFold(tok, "--expand") {
				expand = true
				continue
			}
			if strings.HasPrefix(tok, "-") && len(words) < 2 {
				return servwire.Request{}, "", masked, exitClassf(10, "unexpected option %q for priv env set", tok)
			}
			words = append(words, tok)
		}
		if len(words) != 2 {
			return servwire.Request{}, "", masked, exitClassf(10, "%s", usage)
		}
		name, val := words[0], words[1]
		if privops.IsSensitiveEnvName(name) {
			if len(val) >= 3 {
				rememberCredentialValues([]string{"p:" + val})
			}
			safeVal := privops.MaskEnvAuditValue(name, val)
			masked = []string{"set", name, safeVal}
			if expand {
				masked = append(masked, "--expand")
			}
		}
		er := &privops.EnvRequest{Action: "set", Name: name, Value: val, Expand: expand}
		return servwire.Request{Op: servwire.OpPrivEnv, PrivEnv: er}, name, masked, nil
	case "remove":
		if len(args) != 2 {
			return servwire.Request{}, "", masked, exitClassf(10, "%s", usage)
		}
		er := &privops.EnvRequest{Action: "remove", Name: args[1]}
		return servwire.Request{Op: servwire.OpPrivEnv, PrivEnv: er}, er.Name, masked, nil
	case "restore":
		if len(args) != 2 {
			return servwire.Request{}, "", masked, exitClassf(10, "%s", usage)
		}
		er := &privops.EnvRequest{Action: "restore", SnapshotID: args[1]}
		return servwire.Request{Op: servwire.OpPrivEnv, PrivEnv: er}, er.SnapshotID, masked, nil
	default:
		return servwire.Request{}, "", masked, exitClassf(10, "%s", usage)
	}
}

func parsePrivFirewallArgs(args []string) (servwire.Request, string, error) {
	usage := "Expected priv firewall add <name> [--direction in|out] [--action allow|block] [--protocol tcp|udp|any] [--local-ports <ports>] [--remote-ports <ports>] [--program <path>] [--profile domain|private|public|any], remove <name>, or list"
	if len(args) == 0 {
		return servwire.Request{}, "", exitClassf(10, "%s", usage)
	}
	action := strings.ToLower(args[0])
	switch action {
	case "list":
		if len(args) != 1 {
			return servwire.Request{}, "", exitClassf(10, "priv firewall list takes no arguments")
		}
		fr := &privops.FirewallRequest{Action: "list"}
		return servwire.Request{Op: servwire.OpPrivFirewall, PrivFirewall: fr}, "", nil
	case "remove":
		if len(args) != 2 {
			return servwire.Request{}, "", exitClassf(10, "%s", usage)
		}
		fr := &privops.FirewallRequest{Action: "remove", Name: args[1]}
		return servwire.Request{Op: servwire.OpPrivFirewall, PrivFirewall: fr}, fr.Name, nil
	case "add":
		fr := &privops.FirewallRequest{Action: "add"}
		for i := 1; i < len(args); i++ {
			tok := args[i]
			if !strings.HasPrefix(tok, "-") {
				if fr.Name != "" {
					return servwire.Request{}, "", exitClassf(10, "unexpected argument %q for priv firewall add", tok)
				}
				fr.Name = tok
				continue
			}
			key, val, hasVal := strings.Cut(tok, "=")
			v, err := parsePrivFlagValue(args, &i, key, val, hasVal)
			if err != nil {
				return servwire.Request{}, "", err
			}
			switch strings.ToLower(key) {
			case "--direction":
				fr.Direction = v
			case "--action":
				fr.RuleAction = v
			case "--protocol":
				fr.Protocol = v
			case "--local-ports":
				fr.LocalPorts = v
			case "--remote-ports":
				fr.RemotePorts = v
			case "--program":
				fr.Program = v
			case "--profile":
				fr.Profile = v
			default:
				return servwire.Request{}, "", exitClassf(10, "unknown option %q for priv firewall add", key)
			}
		}
		if fr.Name == "" {
			return servwire.Request{}, "", exitClassf(10, "%s", usage)
		}
		return servwire.Request{Op: servwire.OpPrivFirewall, PrivFirewall: fr}, fr.Name, nil
	default:
		return servwire.Request{}, "", exitClassf(10, "%s", usage)
	}
}

func parsePrivHostsEntry(raw string) (privops.HostsEntry, error) {
	ip, hostList, ok := strings.Cut(raw, "=")
	if !ok {
		return privops.HostsEntry{}, exitClassf(10, "--entry must have the form <ip>=<host1[,host2...]>")
	}
	ip = strings.TrimSpace(ip)
	if ip == "" {
		return privops.HostsEntry{}, exitClassf(10, "--entry IP address is required")
	}
	parts := strings.Split(hostList, ",")
	var hosts []string
	for _, p := range parts {
		h := strings.TrimSpace(p)
		if h != "" {
			hosts = append(hosts, h)
		}
	}
	if len(hosts) == 0 {
		return privops.HostsEntry{}, exitClassf(10, "--entry requires at least one hostname after '='")
	}
	return privops.HostsEntry{IP: ip, Hostnames: hosts}, nil
}

func parsePrivHostsArgs(args []string) (servwire.Request, string, error) {
	usage := "Expected priv hosts set <block-id> --entry <ip>=<host1[,host2...]> [--entry ...], remove <block-id>, or restore <snapshot-id>"
	if len(args) == 0 {
		return servwire.Request{}, "", exitClassf(10, "%s", usage)
	}
	action := strings.ToLower(args[0])
	switch action {
	case "remove":
		if len(args) != 2 {
			return servwire.Request{}, "", exitClassf(10, "%s", usage)
		}
		hr := &privops.HostsRequest{Action: "remove", BlockID: args[1]}
		return servwire.Request{Op: servwire.OpPrivHosts, PrivHosts: hr}, hr.BlockID, nil
	case "restore":
		if len(args) != 2 {
			return servwire.Request{}, "", exitClassf(10, "%s", usage)
		}
		hr := &privops.HostsRequest{Action: "restore", SnapshotID: args[1]}
		return servwire.Request{Op: servwire.OpPrivHosts, PrivHosts: hr}, hr.SnapshotID, nil
	case "set":
		hr := &privops.HostsRequest{Action: "set"}
		for i := 1; i < len(args); i++ {
			tok := args[i]
			if !strings.HasPrefix(tok, "-") {
				if hr.BlockID != "" {
					return servwire.Request{}, "", exitClassf(10, "unexpected argument %q for priv hosts set", tok)
				}
				hr.BlockID = tok
				continue
			}
			key, val, hasVal := strings.Cut(tok, "=")
			if !strings.EqualFold(key, "--entry") {
				return servwire.Request{}, "", exitClassf(10, "unknown option %q for priv hosts set", key)
			}
			v, err := parsePrivFlagValue(args, &i, key, val, hasVal)
			if err != nil {
				return servwire.Request{}, "", err
			}
			entry, err := parsePrivHostsEntry(v)
			if err != nil {
				return servwire.Request{}, "", err
			}
			hr.Entries = append(hr.Entries, entry)
		}
		if hr.BlockID == "" || len(hr.Entries) == 0 {
			return servwire.Request{}, "", exitClassf(10, "%s", usage)
		}
		return servwire.Request{Op: servwire.OpPrivHosts, PrivHosts: hr}, hr.BlockID, nil
	default:
		return servwire.Request{}, "", exitClassf(10, "%s", usage)
	}
}

func parsePrivInstallerArgs(args []string) (servwire.Request, string, error) {
	usage := "Expected priv installer run <path> --sha256 <64-hex> [--timeout <sec|dur>] [--arg <value>...] [-- <args...>]"
	if len(args) == 0 || !strings.EqualFold(args[0], "run") {
		return servwire.Request{}, "", exitClassf(10, "%s", usage)
	}
	ir := &privops.InstallerRequest{}
	endOpts := false
	for i := 1; i < len(args); i++ {
		tok := args[i]
		if !endOpts && tok == "--" {
			endOpts = true
			continue
		}
		if endOpts {
			ir.Args = append(ir.Args, tok)
			continue
		}
		if !strings.HasPrefix(tok, "-") {
			if ir.Path != "" {
				return servwire.Request{}, "", exitClassf(10, "unexpected argument %q for priv installer run (pass installer args after -- or --arg)", tok)
			}
			ir.Path = tok
			continue
		}
		key, val, hasVal := strings.Cut(tok, "=")
		v, err := parsePrivFlagValue(args, &i, key, val, hasVal)
		if err != nil {
			return servwire.Request{}, "", err
		}
		switch strings.ToLower(key) {
		case "--sha256":
			ir.SHA256 = v
		case "--timeout":
			sec, err := parsePrivTimeoutSeconds(v)
			if err != nil {
				return servwire.Request{}, "", err
			}
			ir.TimeoutSeconds = sec
		case "--arg":
			ir.Args = append(ir.Args, v)
		default:
			return servwire.Request{}, "", exitClassf(10, "unknown option %q for priv installer run", key)
		}
	}
	if ir.Path == "" || ir.SHA256 == "" {
		return servwire.Request{}, "", exitClassf(10, "%s", usage)
	}
	return servwire.Request{Op: servwire.OpPrivInstaller, PrivInstaller: ir}, ir.Path, nil
}

func parsePrivRunArgs(args []string) (servwire.Request, string, error) {
	usage := "Expected priv run <program> [--cwd <dir>] [--sha256 <64-hex>] [--timeout <sec|dur>] [--arg <value>...] [-- <args...>]"
	er := &privops.ElevatedRunRequest{}
	endOpts := false
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if !endOpts && tok == "--" {
			endOpts = true
			continue
		}
		if endOpts {
			er.Args = append(er.Args, tok)
			continue
		}
		if !strings.HasPrefix(tok, "-") {
			if er.Program != "" {
				return servwire.Request{}, "", exitClassf(10, "unexpected argument %q for priv run (pass program args after -- or --arg)", tok)
			}
			er.Program = tok
			continue
		}
		key, val, hasVal := strings.Cut(tok, "=")
		v, err := parsePrivFlagValue(args, &i, key, val, hasVal)
		if err != nil {
			return servwire.Request{}, "", err
		}
		switch strings.ToLower(key) {
		case "--cwd":
			er.Cwd = v
		case "--sha256":
			er.SHA256 = v
		case "--timeout":
			sec, err := parsePrivTimeoutSeconds(v)
			if err != nil {
				return servwire.Request{}, "", err
			}
			er.TimeoutSeconds = sec
		case "--arg":
			er.Args = append(er.Args, v)
		default:
			return servwire.Request{}, "", exitClassf(10, "unknown option %q for priv run", key)
		}
	}
	if er.Program == "" {
		return servwire.Request{}, "", exitClassf(10, "%s", usage)
	}
	return servwire.Request{Op: servwire.OpPrivElevatedRun, PrivElevatedRun: er}, er.Program, nil
}

func parsePrivRollbackArgs(args []string) (servwire.Request, string, error) {
	usage := "Expected priv rollback list or priv rollback [restore] <snapshot-id>"
	if len(args) == 0 {
		return servwire.Request{}, "", exitClassf(10, "%s", usage)
	}
	first := strings.ToLower(args[0])
	switch {
	case first == "list":
		if len(args) != 1 {
			return servwire.Request{}, "", exitClassf(10, "priv rollback list takes no arguments")
		}
		rr := &privops.RollbackRequest{Action: "list"}
		return servwire.Request{Op: servwire.OpPrivRollback, PrivRollback: rr}, "", nil
	case first == "restore":
		if len(args) != 2 {
			return servwire.Request{}, "", exitClassf(10, "%s", usage)
		}
		rr := &privops.RollbackRequest{Action: "restore", SnapshotID: args[1]}
		return servwire.Request{Op: servwire.OpPrivRollback, PrivRollback: rr}, rr.SnapshotID, nil
	case len(args) == 1 && !strings.HasPrefix(args[0], "-"):
		rr := &privops.RollbackRequest{Action: "restore", SnapshotID: args[0]}
		return servwire.Request{Op: servwire.OpPrivRollback, PrivRollback: rr}, rr.SnapshotID, nil
	default:
		return servwire.Request{}, "", exitClassf(10, "%s", usage)
	}
}

func handlePrivCommand(args []string, hl *HistoryLogger) error {
	cleanArgs, noHist := stripPrivNoHist(args)
	if noHist && hl != nil {
		hl.enabled = false
	}
	command, target, req, safeArgs, parseErr := parsePrivCommand(cleanArgs)
	rawSafe := append([]string{"priv"}, safeArgs...)
	setRunRawArgs(rawSafe)
	hl.SetCommand(command, target, command)
	beginRun(runActs, command, target, rawSafe)

	if isDryRun() {
		return refuseDryRunOnReadOnly(command, "privileged service operations do not support --dry-run")
	}
	if perr := refusePlanOutUnsupported(command); perr != nil {
		return perr
	}
	if !pendingRunModes.IsDefault() {
		if rerr := validateRunModes(command, pendingRunModes); rerr != nil {
			return rerr
		}
	}
	if parseErr != nil {
		return parseErr
	}

	runStep(command, "calling the FileDO service")
	a, err := privCallService(inspectContext(), privRequestTimeout(req), req)
	if err != nil {
		ref, mapped := privMapServiceError(req, a, err)
		if ref != nil {
			runSetData(map[string]interface{}{"privRefusal": privRefusalData(ref)})
		}
		return mapped
	}

	data, summary, postErr := formatPrivAnswer(req, a)
	if data != nil {
		runSetData(data)
	}
	if summary != "" {
		runSummary(summary)
		if !jsonOutputMode {
			fmt.Println(summary)
		}
	}
	return postErr
}

func formatPrivAnswer(req servwire.Request, a *servwire.Answer) (map[string]interface{}, string, error) {
	switch req.Op {
	case servwire.OpPrivStatus:
		if a.PrivStatus == nil {
			return nil, "", errors.New("the FileDO service returned no status payload")
		}
		st := a.PrivStatus
		lines := []string{fmt.Sprintf("Privileged ops status for %s (master NoAdminQueries=%t)", st.CallerSID, st.MasterNoAdmin)}
		for _, cat := range privops.AllCategories() {
			state := "off"
			if st.Categories[cat] {
				state = "on"
			}
			lines = append(lines, fmt.Sprintf("  %-12s %s", cat, state))
		}
		return map[string]interface{}{
			"masterNoAdmin":     st.MasterNoAdmin,
			"callerSid":         st.CallerSID,
			"categories":        st.Categories,
			"elevatedAllowList": st.ElevatedAllowList,
		}, strings.Join(lines, "\n"), nil

	case servwire.OpPrivService:
		if a.PrivService == nil {
			return nil, "", errors.New("the FileDO service returned no service result")
		}
		r := a.PrivService
		data := map[string]interface{}{"action": r.Action, "name": r.Name}
		if r.PreviousMode != "" {
			data["previousMode"] = r.PreviousMode
		}
		if r.Mode != "" {
			data["mode"] = r.Mode
		}
		if r.State != "" {
			data["state"] = r.State
		}
		if r.RollbackID != "" {
			data["rollbackId"] = r.RollbackID
		}
		msg := fmt.Sprintf("Service %s: %s", r.Name, r.Action)
		if r.State != "" {
			msg += fmt.Sprintf(" (state=%s)", r.State)
		}
		if r.RollbackID != "" {
			msg += fmt.Sprintf(" rollbackId=%s", r.RollbackID)
		}
		return data, msg, nil

	case servwire.OpPrivEnv:
		if a.PrivEnv == nil {
			return nil, "", errors.New("the FileDO service returned no environment result")
		}
		r := a.PrivEnv
		data := map[string]interface{}{"action": r.Action, "name": r.Name, "existed": r.Existed}
		if r.RollbackID != "" {
			data["rollbackId"] = r.RollbackID
		}
		msg := fmt.Sprintf("Environment %s: %s", r.Name, r.Action)
		if r.RollbackID != "" {
			msg += fmt.Sprintf(" rollbackId=%s", r.RollbackID)
		}
		return data, msg, nil

	case servwire.OpPrivFirewall:
		if a.PrivFirewall == nil {
			return nil, "", errors.New("the FileDO service returned no firewall result")
		}
		r := a.PrivFirewall
		data := map[string]interface{}{"action": r.Action}
		if r.Name != "" {
			data["name"] = r.Name
		}
		if r.Rules != nil {
			data["rules"] = r.Rules
		}
		msg := fmt.Sprintf("Firewall %s", r.Action)
		if r.Name != "" {
			msg += ": " + r.Name
		} else if r.Action == "list" {
			msg += fmt.Sprintf(": %d rule(s)", len(r.Rules))
		}
		return data, msg, nil

	case servwire.OpPrivHosts:
		if a.PrivHosts == nil {
			return nil, "", errors.New("the FileDO service returned no hosts result")
		}
		r := a.PrivHosts
		data := map[string]interface{}{"action": r.Action}
		if r.BlockID != "" {
			data["blockId"] = r.BlockID
		}
		if r.Entries > 0 {
			data["entries"] = r.Entries
		}
		if r.RollbackID != "" {
			data["rollbackId"] = r.RollbackID
		}
		msg := fmt.Sprintf("Hosts %s: %s", r.Action, r.BlockID)
		if r.RollbackID != "" {
			msg += fmt.Sprintf(" rollbackId=%s", r.RollbackID)
		}
		return data, msg, nil

	case servwire.OpPrivInstaller:
		if a.PrivInstaller == nil {
			return nil, "", errors.New("the FileDO service returned no installer result")
		}
		r := a.PrivInstaller
		data := map[string]interface{}{
			"path":      r.Path,
			"sha256":    r.SHA256,
			"exitCode":  r.ExitCode,
			"timedOut":  r.TimedOut,
			"stdout":    r.Stdout,
			"stderr":    r.Stderr,
			"truncated": r.Truncated,
		}
		if r.TimedOut {
			return data, fmt.Sprintf("Installer %s timed out", r.Path), &jsonRefusalError{
				code:   2,
				reason: reasonTimeout,
				err:    fmt.Errorf("installer %s timed out", r.Path),
			}
		}
		if r.ExitCode != 0 {
			return data, fmt.Sprintf("Installer %s exited with code %d", r.Path, r.ExitCode),
				defectf("installer %s exited with code %d", r.Path, r.ExitCode)
		}
		return data, fmt.Sprintf("Installer %s exited with code 0 (sha256=%s)", r.Path, r.SHA256), nil

	case servwire.OpPrivElevatedRun:
		if a.PrivElevatedRun == nil {
			return nil, "", errors.New("the FileDO service returned no elevated-run result")
		}
		r := a.PrivElevatedRun
		data := map[string]interface{}{
			"matchedName": r.MatchedName,
			"program":     r.Program,
			"sha256":      r.SHA256,
			"exitCode":    r.ExitCode,
			"timedOut":    r.TimedOut,
			"stdout":      r.Stdout,
			"stderr":      r.Stderr,
			"truncated":   r.Truncated,
		}
		if r.TimedOut {
			return data, fmt.Sprintf("Elevated run %s timed out", r.Program), &jsonRefusalError{
				code:   2,
				reason: reasonTimeout,
				err:    fmt.Errorf("elevated run %s timed out", r.Program),
			}
		}
		if r.ExitCode != 0 {
			return data, fmt.Sprintf("Elevated run %s exited with code %d", r.Program, r.ExitCode),
				defectf("elevated run %s exited with code %d", r.Program, r.ExitCode)
		}
		return data, fmt.Sprintf("Elevated run %s exited with code 0 (sha256=%s)", r.Program, r.SHA256), nil

	case servwire.OpPrivRollback:
		if a.PrivRollback == nil {
			return nil, "", errors.New("the FileDO service returned no rollback result")
		}
		r := a.PrivRollback
		data := map[string]interface{}{"action": r.Action}
		if r.Restored != nil {
			data["restored"] = r.Restored
		}
		if r.Snapshots != nil {
			data["snapshots"] = r.Snapshots
		}
		msg := fmt.Sprintf("Rollback %s", r.Action)
		if r.Restored != nil {
			msg += fmt.Sprintf(": restored %s (%s %s)", r.Restored.ID, r.Restored.Category, r.Restored.Target)
		} else if r.Action == "list" {
			msg += fmt.Sprintf(": %d snapshot(s)", len(r.Snapshots))
		}
		return data, msg, nil
	default:
		return nil, "", errors.New("unknown privileged operation")
	}
}
