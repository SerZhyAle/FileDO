//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"time"

	"filedo/sessionhost"
)

// Managed per-user process session CLI (parent FILEDO-1916, ticket FILEDO-1938):
//
//	filedo session start     --profile <name> [--cwd <dir>] [--prompt <text>] [--title <text>] [--model <name>] [--env K=V]... [--slot <name>]... [--wait <dur>] [--sender <id>] [--agent-id <id>] [--project <key>] [--ticket <id>] [--json] [nohist]
//	filedo session list      [--all] [--json] [nohist]
//	filedo session status    <id> [--json] [nohist]
//	filedo session output    <id> [--offset <bytes>] [--max-bytes <n>] [--follow <dur>] [--json] [nohist]
//	filedo session message   <id> --text <text> [--sender <id>] [--json] [nohist]
//	filedo session interrupt <id> [--json] [nohist]
//	filedo session stop      <id> [--grace <dur>] [--json] [nohist]
//	filedo session resources [--json] [nohist]

const sessionUsage = "filedo session start|list|status|output|message|interrupt|stop|resources [options] [--json]"

// Injectable seams for unit tests.
var (
	sessionNewClient  = defaultSessionClient
	sessionLoadConfig = sessionhost.LoadConfig
	sessionGetenv     = os.Getenv
)

func defaultSessionClient() (*sessionhost.Client, error) {
	return sessionhost.NewClient(sessionhost.ClientOptions{})
}

type sessionOptions struct {
	op string

	// start options
	profile string
	cwd     string
	prompt  string
	title   string
	model   string
	env     map[string]string
	slots   []string
	wait    time.Duration
	hasWait bool
	sender  string
	agentID string
	project string
	ticket  string

	// list options
	all bool

	// shared target session id
	id string

	// output options
	offset   int64
	maxBytes int
	followMs int64

	// message options
	text string

	// stop options
	grace time.Duration
}

// parseSessionDuration accepts a non-negative Go duration (e.g. 0, 0s, 500ms, 5s)
// or bare non-negative seconds. Negative or malformed values fail with an error.
func parseSessionDuration(word string) (time.Duration, error) {
	s := strings.TrimSpace(strings.ToLower(word))
	if s == "" {
		return 0, fmt.Errorf("no duration in %q", word)
	}
	if d, err := time.ParseDuration(s); err == nil {
		if d < 0 {
			return 0, fmt.Errorf("duration %q must not be negative", word)
		}
		return d, nil
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || v < 0 || v != v {
		return 0, fmt.Errorf("%q is not a duration (use 0, 500ms, 5s, 1m or seconds)", word)
	}
	return time.Duration(v * float64(time.Second)), nil
}

func durationToRoundUpMs(d time.Duration) int64 {
	if d <= 0 {
		return 0
	}
	ms := d.Milliseconds()
	if ms == 0 {
		return 1
	}
	return ms
}

func parseSessionArgs(args []string) (sessionOptions, error) {
	var o sessionOptions
	if len(args) == 0 {
		return o, exitClassf(10, "session takes start, list, status, output, message, interrupt, stop, or resources: %s", sessionUsage)
	}

	opIdx := -1
	for i, tok := range args {
		if tok == "--" {
			break
		}
		if isNoHistToken(tok) {
			continue
		}
		if strings.HasPrefix(tok, "-") {
			return o, exitClassf(10, "session takes a subcommand before options: %s", sessionUsage)
		}
		opIdx = i
		break
	}
	if opIdx < 0 {
		return o, exitClassf(10, "session takes start, list, status, output, message, interrupt, stop, or resources: %s", sessionUsage)
	}

	o.op = strings.ToLower(args[opIdx])
	switch o.op {
	case "start", "list", "status", "output", "message", "interrupt", "stop", "resources":
	default:
		return o, exitClassf(10, "unknown session subcommand %q; expected start, list, status, output, message, interrupt, stop, or resources: %s", args[opIdx], sessionUsage)
	}

	rest := args[opIdx+1:]
	var pos []string
	endOpts := false

	takeValue := func(i *int, name, inlineVal string, hasInline bool) (string, error) {
		if hasInline {
			return inlineVal, nil
		}
		if *i+1 >= len(rest) {
			return "", exitClassf(10, "session %s: %s needs a value", o.op, name)
		}
		*i++
		return rest[*i], nil
	}

	parseBoolOpt := func(name, val string, hasInline bool) (bool, error) {
		if !hasInline {
			return true, nil
		}
		switch strings.ToLower(strings.TrimSpace(val)) {
		case "true", "1", "yes":
			return true, nil
		case "false", "0", "no":
			return false, nil
		default:
			return false, exitClassf(10, "session %s: invalid boolean value %q for %s", o.op, val, name)
		}
	}

	for i := 0; i < len(rest); i++ {
		tok := rest[i]
		if !endOpts {
			if tok == "--" {
				endOpts = true
				continue
			}
			if isNoHistToken(tok) {
				continue
			}
			if strings.HasPrefix(tok, "-") {
				name, value, inline := strings.Cut(tok, "=")
				name = strings.ToLower(name)
				switch name {
				case "--profile":
					if o.op != "start" {
						return o, exitClassf(10, "session %s: --profile belongs to session start", o.op)
					}
					v, err := takeValue(&i, name, value, inline)
					if err != nil {
						return o, err
					}
					o.profile = v
				case "--cwd":
					if o.op != "start" {
						return o, exitClassf(10, "session %s: --cwd belongs to session start", o.op)
					}
					v, err := takeValue(&i, name, value, inline)
					if err != nil {
						return o, err
					}
					o.cwd = v
				case "--prompt":
					if o.op != "start" {
						return o, exitClassf(10, "session %s: --prompt belongs to session start", o.op)
					}
					v, err := takeValue(&i, name, value, inline)
					if err != nil {
						return o, err
					}
					o.prompt = v
				case "--title":
					if o.op != "start" {
						return o, exitClassf(10, "session %s: --title belongs to session start", o.op)
					}
					v, err := takeValue(&i, name, value, inline)
					if err != nil {
						return o, err
					}
					o.title = v
				case "--model":
					if o.op != "start" {
						return o, exitClassf(10, "session %s: --model belongs to session start", o.op)
					}
					v, err := takeValue(&i, name, value, inline)
					if err != nil {
						return o, err
					}
					o.model = v
				case "--env":
					if o.op != "start" {
						return o, exitClassf(10, "session %s: --env belongs to session start", o.op)
					}
					v, err := takeValue(&i, name, value, inline)
					if err != nil {
						return o, err
					}
					key, val, ok := strings.Cut(v, "=")
					if !ok || strings.TrimSpace(key) == "" {
						return o, &jsonRefusalError{
							code:   10,
							reason: string(sessionhost.ReasonEnvInvalid),
							err:    errors.New("session start: --env expects KEY=VALUE"),
						}
					}
					if err := sessionhost.ValidateEnvKey(key); err != nil {
						return o, &jsonRefusalError{
							code:   10,
							reason: string(sessionhost.ReasonEnvInvalid),
							err:    fmt.Errorf("session start: invalid environment variable name %q: %v", key, err),
						}
					}
					if o.env == nil {
						o.env = make(map[string]string)
					}
					o.env[key] = val
				case "--slot":
					if o.op != "start" {
						return o, exitClassf(10, "session %s: --slot belongs to session start", o.op)
					}
					v, err := takeValue(&i, name, value, inline)
					if err != nil {
						return o, err
					}
					trimmed := strings.TrimSpace(v)
					if trimmed == "" {
						return o, exitClassf(10, "session start: --slot requires a non-empty slot name")
					}
					o.slots = append(o.slots, trimmed)
				case "--wait":
					if o.op != "start" {
						return o, exitClassf(10, "session %s: --wait belongs to session start", o.op)
					}
					v, err := takeValue(&i, name, value, inline)
					if err != nil {
						return o, err
					}
					d, derr := parseSessionDuration(v)
					if derr != nil {
						return o, exitClassf(10, "session start: invalid --wait value: %v", derr)
					}
					o.wait = d
					o.hasWait = true
				case "--sender":
					if o.op != "start" && o.op != "message" {
						return o, exitClassf(10, "session %s: --sender belongs to session start or message", o.op)
					}
					v, err := takeValue(&i, name, value, inline)
					if err != nil {
						return o, err
					}
					o.sender = v
				case "--agent-id":
					if o.op != "start" {
						return o, exitClassf(10, "session %s: %s belongs to session start", o.op, name)
					}
					v, err := takeValue(&i, name, value, inline)
					if err != nil {
						return o, err
					}
					o.agentID = v
				case "--project":
					if o.op != "start" {
						return o, exitClassf(10, "session %s: %s belongs to session start", o.op, name)
					}
					v, err := takeValue(&i, name, value, inline)
					if err != nil {
						return o, err
					}
					o.project = v
				case "--ticket":
					if o.op != "start" {
						return o, exitClassf(10, "session %s: %s belongs to session start", o.op, name)
					}
					v, err := takeValue(&i, name, value, inline)
					if err != nil {
						return o, err
					}
					o.ticket = v
				case "--all":
					if o.op != "list" {
						return o, exitClassf(10, "session %s: --all belongs to session list", o.op)
					}
					b, err := parseBoolOpt(name, value, inline)
					if err != nil {
						return o, err
					}
					o.all = b
				case "--offset":
					if o.op != "output" {
						return o, exitClassf(10, "session %s: --offset belongs to session output", o.op)
					}
					v, err := takeValue(&i, name, value, inline)
					if err != nil {
						return o, err
					}
					n, nerr := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
					if nerr != nil || n < 0 {
						return o, exitClassf(10, "session output: --offset must be a non-negative byte offset, not %q", v)
					}
					o.offset = n
				case "--max-bytes":
					if o.op != "output" {
						return o, exitClassf(10, "session %s: --max-bytes belongs to session output", o.op)
					}
					v, err := takeValue(&i, name, value, inline)
					if err != nil {
						return o, err
					}
					n, nerr := parseGuardBytes(v)
					if nerr != nil {
						return o, exitClassf(10, "session output: invalid --max-bytes value: %v", nerr)
					}
					if n > math.MaxInt {
						n = math.MaxInt
					}
					o.maxBytes = int(n)
				case "--follow":
					if o.op != "output" {
						return o, exitClassf(10, "session %s: --follow belongs to session output", o.op)
					}
					v, err := takeValue(&i, name, value, inline)
					if err != nil {
						return o, err
					}
					d, derr := parseSessionDuration(v)
					if derr != nil {
						return o, exitClassf(10, "session output: invalid --follow value: %v", derr)
					}
					o.followMs = durationToRoundUpMs(d)
				case "--text":
					if o.op != "message" {
						return o, exitClassf(10, "session %s: --text belongs to session message", o.op)
					}
					v, err := takeValue(&i, name, value, inline)
					if err != nil {
						return o, err
					}
					o.text = v
				case "--grace":
					if o.op != "stop" {
						return o, exitClassf(10, "session %s: --grace belongs to session stop", o.op)
					}
					v, err := takeValue(&i, name, value, inline)
					if err != nil {
						return o, err
					}
					d, derr := parseSessionDuration(v)
					if derr != nil {
						return o, exitClassf(10, "session stop: invalid --grace value: %v", derr)
					}
					o.grace = d
				default:
					return o, exitClassf(10, "unknown option %q for session %s", tok, o.op)
				}
				continue
			}
		}
		pos = append(pos, tok)
	}

	switch o.op {
	case "start":
		if len(pos) > 0 {
			return o, exitClassf(10, "session start takes no positional arguments (got %q)", pos[0])
		}
		if strings.TrimSpace(o.profile) == "" {
			return o, exitClassf(10, "session start requires --profile <name>")
		}
	case "list":
		if len(pos) > 0 {
			return o, exitClassf(10, "session list takes no positional arguments (got %q)", pos[0])
		}
	case "resources":
		if len(pos) > 0 {
			return o, exitClassf(10, "session resources takes no positional arguments (got %q)", pos[0])
		}
	case "status", "output", "interrupt", "stop":
		if len(pos) != 1 {
			return o, exitClassf(10, "session %s requires exactly one session id", o.op)
		}
		o.id = pos[0]
	case "message":
		if len(pos) != 1 {
			return o, exitClassf(10, "session message requires exactly one session id")
		}
		o.id = pos[0]
		if strings.TrimSpace(o.text) == "" {
			return o, exitClassf(10, "session message requires --text <text>")
		}
	}

	return o, nil
}

// redactSessionRawArgs scrubs secret-bearing values of --prompt, --text,
// --title, --sender, and always masks --env values as KEY=*** before arguments
// enter beginRun, --events, or HistoryLogger.
func redactSessionRawArgs(args []string) []string {
	out := make([]string, len(args))
	copy(out, args)
	endOpts := false
	maskEnv := func(v string) string {
		if k, _, ok := strings.Cut(v, "="); ok && strings.TrimSpace(k) != "" {
			return k + "=***"
		}
		return "***"
	}
	for i := 0; i < len(out); i++ {
		tok := out[i]
		if !endOpts && tok == "--" {
			endOpts = true
			continue
		}
		if endOpts {
			continue
		}
		name, value, inline := strings.Cut(tok, "=")
		switch strings.ToLower(name) {
		case "--env":
			if inline {
				out[i] = name + "=" + maskEnv(value)
			} else if i+1 < len(out) {
				out[i+1] = maskEnv(out[i+1])
				i++
			}
		case "--prompt", "--text", "--title", "--sender", "--agent-id", "--project", "--ticket":
			if inline {
				out[i] = name + "=" + sessionhost.RedactText(value)
			} else if i+1 < len(out) {
				out[i+1] = sessionhost.RedactText(out[i+1])
				i++
			}
		}
	}
	return out
}

func isSessionAgentCallerWith(getenv func(string) string, isMCP bool, origin string) bool {
	if isMCP || strings.EqualFold(strings.TrimSpace(origin), "agent") {
		return true
	}
	for _, key := range []string{sessionhost.EnvSessionID, sessionhost.EnvSessionDepth, "FILEDO_AGENT_ID"} {
		if strings.TrimSpace(getenv(key)) != "" {
			return true
		}
	}
	for _, key := range agentEnvVars {
		if strings.TrimSpace(getenv(key)) != "" {
			return true
		}
	}
	return false
}

// resolveSessionCaller determines sender role and name. Inside any agent, MCP,
// or managed-session environment, role is always forced to "agent" so an agent
// can never spoof the owner (even if --origin owner or --sender owner is passed).
func resolveSessionCaller(explicitSender string) (sessionhost.SenderRole, string) {
	sender := strings.TrimSpace(explicitSender)
	if isSessionAgentCallerWith(sessionGetenv, mcpCallChild, runIdentity.origin) {
		if sender == "" {
			for _, key := range []string{sessionhost.EnvSessionID, "FILEDO_AGENT_ID", "SZA_AGENT_ID"} {
				if v := strings.TrimSpace(sessionGetenv(key)); v != "" {
					sender = v
					break
				}
			}
		}
		if sender == "" {
			sender = string(sessionhost.SenderRoleAgent)
		}
		return sessionhost.SenderRoleAgent, sender
	}
	if sender == "" {
		sender = string(sessionhost.SenderRoleOwner)
	}
	return sessionhost.SenderRoleOwner, sender
}

func sessionContext() context.Context {
	if globalInterruptHandler != nil {
		if ctx := globalInterruptHandler.Context(); ctx != nil {
			return ctx
		}
	}
	return context.Background()
}

func classifySessionError(op, id string, err error, extraSecrets ...string) error {
	prefix := "session " + op
	safeErr := sessionhost.RedactText(err.Error(), extraSecrets...)

	var re *sessionhost.RefusalError
	if errors.As(err, &re) {
		return &jsonRefusalError{
			code:   10,
			reason: string(re.Reason),
			err:    fmt.Errorf("%s: %s", prefix, sessionhost.RedactText(re.Message, extraSecrets...)),
		}
	}

	var he *sessionhost.HostError
	if errors.As(err, &he) {
		msg := sessionhost.RedactText(he.Message, extraSecrets...)
		if msg == "" {
			msg = safeErr
		}
		switch he.Code {
		case sessionhost.ErrCodeNotFound:
			return &jsonRefusalError{code: 11, reason: "target-missing", err: fmt.Errorf("%s: %s", prefix, msg)}
		case sessionhost.ErrCodeEnded:
			return &jsonRefusalError{code: 10, reason: reasonProcessExited, err: fmt.Errorf("%s: %s", prefix, msg)}
		case sessionhost.ErrCodeBadRequest:
			return &jsonRefusalError{code: 10, reason: reasonBadArgument, err: fmt.Errorf("%s: %s", prefix, msg)}
		case sessionhost.ErrCodeUnauthorized:
			return &jsonRefusalError{code: 12, reason: "permission", err: fmt.Errorf("%s: %s", prefix, msg)}
		default:
			return &jsonRefusalError{code: 2, reason: "not-proven", err: fmt.Errorf("%s: %s", prefix, msg)}
		}
	}

	if errors.Is(err, sessionhost.ErrSessionNotFound) {
		return &jsonRefusalError{code: 11, reason: "target-missing", err: fmt.Errorf("%s: %s", prefix, safeErr)}
	}
	if errors.Is(err, sessionhost.ErrHostNotRunning) {
		if op == "output" {
			return &jsonRefusalError{code: 11, reason: "target-missing", err: fmt.Errorf("%s: session %q not found and host is not running", prefix, id)}
		}
		return &jsonRefusalError{code: 11, reason: "not-running", err: fmt.Errorf("%s: %s", prefix, safeErr)}
	}
	if errors.Is(err, sessionhost.ErrWrongPipeOwner) {
		return &jsonRefusalError{code: 12, reason: "permission", err: fmt.Errorf("%s: %s", prefix, safeErr)}
	}
	if errors.Is(err, context.Canceled) || runStopRequested() {
		return exitClassf(16, "%s: stopped by caller", prefix)
	}
	return &jsonRefusalError{code: 2, reason: "not-proven", err: fmt.Errorf("%s: %s", prefix, safeErr)}
}

func handleSessionCommand(args []string, hl *HistoryLogger) error {
	o, err := parseSessionArgs(args)
	command := "session"
	switch o.op {
	case "start", "list", "status", "output", "message", "interrupt", "stop", "resources":
		command += " " + o.op
	}
	safeArgs := append([]string{"session"}, redactSessionRawArgs(args)...)
	setRunRawArgs(safeArgs)
	hl.SetCommand("session", "", command)
	beginRun(runActs, command, "", safeArgs)

	if isDryRun() {
		return refuseDryRunOnReadOnly(command, "managed process session commands do not support --dry-run")
	}
	if perr := refusePlanOutUnsupported(command); perr != nil {
		return perr
	}
	if !pendingRunModes.IsDefault() {
		if rerr := validateRunModes(command, pendingRunModes); rerr != nil {
			return rerr
		}
	}
	if err != nil {
		return err
	}

	switch o.op {
	case "start":
		return runSessionStart(o)
	case "list":
		return runSessionList(o)
	case "status":
		return runSessionStatus(o)
	case "output":
		return runSessionOutput(o)
	case "message":
		return runSessionMessage(o)
	case "interrupt":
		return runSessionInterrupt(o)
	case "stop":
		return runSessionStop(o)
	case "resources":
		return runSessionResources()
	default:
		return exitClassf(10, "session takes start, list, status, output, message, interrupt, stop, or resources: %s", sessionUsage)
	}
}

func runSessionStart(o sessionOptions) error {
	extraSecrets := sessionhost.SecretValuesFromEnv(o.env)

	cfg, cfgErr := sessionLoadConfig()
	if cfgErr != nil {
		return &jsonRefusalError{
			code:   2,
			reason: reasonUnreadable,
			err:    fmt.Errorf("session start: %s", sessionhost.RedactText(cfgErr.Error(), extraSecrets...)),
		}
	}

	req := sessionhost.StartRequest{
		Profile: o.profile,
		Cwd:     o.cwd,
		Prompt:  o.prompt,
		Title:   o.title,
		Model:   o.model,
		Env:     o.env,
		Slots:   o.slots,
		AgentID: o.agentID,
		Project: o.project,
		Ticket:  o.ticket,
	}
	if o.hasWait {
		var secs int
		if o.wait > 0 {
			d := o.wait
			maxD := time.Duration(sessionhost.MaxAllowedSlotWaitSeconds) * time.Second
			if d > maxD {
				secs = sessionhost.MaxAllowedSlotWaitSeconds
			} else {
				secs = int((d + time.Second - 1) / time.Second)
			}
		}
		req.WaitSeconds = &secs
	}
	// Pre-validate locally before dialing so disabled/unknown-profile/env/depth/slot
	// refusals fail fast without auto-starting a resident host.
	if _, verr := sessionhost.ValidateStart(cfg, req, 0); verr != nil {
		return classifySessionError("start", "", verr, extraSecrets...)
	}

	client, err := sessionNewClient()
	if err != nil {
		return classifySessionError("start", "", err, extraSecrets...)
	}
	role, sender := resolveSessionCaller(o.sender)
	res, err := client.StartDetailed(sessionContext(), req, sender, role)
	if err != nil {
		if mfe, ok := sessionhost.IsMemoryFloorError(err); ok {
			mfeCopy := *mfe
			mfeCopy.Reason = sessionhost.RedactText(mfeCopy.Reason, extraSecrets...)
			runSetData(map[string]interface{}{"memoryFloor": mfeCopy})
			runNumber("minFreeMemoryMB", mfeCopy.MinFreeMemoryMB)
			if mfeCopy.AvailableMB != nil {
				runNumber("availableMB", *mfeCopy.AvailableMB)
			}
			if mfeCopy.TotalMB != nil {
				runNumber("totalMB", *mfeCopy.TotalMB)
			}
		}
		return classifySessionError("start", "", err, extraSecrets...)
	}
	if res.Status == sessionhost.StartStatusSlotFull || res.SlotFull != nil {
		var sfCopy sessionhost.SlotFullError
		if res.SlotFull != nil {
			sfCopy = *res.SlotFull
		}
		fullSlots := make([]sessionhost.FullSlotDetail, len(sfCopy.FullSlots))
		for i, fs := range sfCopy.FullSlots {
			holders := make([]sessionhost.SlotHolder, len(fs.Holders))
			for j, h := range fs.Holders {
				h.Profile = sessionhost.RedactText(h.Profile, extraSecrets...)
				h.Title = sessionhost.RedactText(h.Title, extraSecrets...)
				holders[j] = h
			}
			fullSlots[i] = sessionhost.FullSlotDetail{
				Name:    fs.Name,
				Limit:   fs.Limit,
				Used:    fs.Used,
				Holders: holders,
			}
		}
		sfCopy.FullSlots = fullSlots
		runSetData(map[string]interface{}{
			"status":   sessionhost.StartStatusSlotFull,
			"slotFull": sfCopy,
		})
		summary := sfCopy.Error()
		runSummary(summary)
		if !jsonOutputMode {
			fmt.Println(summary)
		}
		return nil
	}
	info := res.Session.Redacted(extraSecrets...)
	runSetData(map[string]interface{}{
		"status":  sessionhost.StartStatusStarted,
		"session": info,
	})
	summary := fmt.Sprintf("Started session %s (profile=%s state=%s)", info.ID, info.Profile, info.State)
	runSummary(summary)
	if !jsonOutputMode {
		fmt.Println(summary)
	}
	return nil
}

func runSessionList(o sessionOptions) error {
	client, err := sessionNewClient()
	if err != nil {
		return classifySessionError("list", "", err)
	}
	res, err := client.List(sessionContext(), o.all)
	if err != nil {
		return classifySessionError("list", "", err)
	}
	sessions := sessionhost.RedactSessionList(res.Sessions)
	if sessions == nil {
		sessions = []sessionhost.SessionInfo{}
	}
	data := map[string]interface{}{
		"hostRunning": res.HostRunning,
		"sessions":    sessions,
	}
	if res.HostPID > 0 {
		data["hostPid"] = res.HostPID
	}
	runNumber("sessionCount", len(sessions))
	runSetData(data)

	if !res.HostRunning {
		summary := "Session host is not running (0 sessions)"
		runSummary(summary)
		fmt.Println(summary)
		return nil
	}
	for _, s := range sessions {
		line := fmt.Sprintf("[%s] %s profile=%s program=%s", s.State, s.ID, s.Profile, s.Program)
		if s.Model != "" {
			line += " model=" + s.Model
		}
		if s.Title != "" {
			line += " title=" + s.Title
		}
		line += fmt.Sprintf(" depth=%d age=%ds", s.Depth, s.LastOutputAgeSeconds)
		if s.ParentSessionID != "" {
			line += " parent=" + s.ParentSessionID
		}
		if s.AgentID != "" {
			line += " agentId=" + s.AgentID
		}
		if s.Project != "" {
			line += " project=" + s.Project
		}
		if s.Ticket != "" {
			line += " ticket=" + s.Ticket
		}
		if s.Paused {
			line += " paused=true"
			if !s.PausedUntil.IsZero() {
				line += " pausedUntil=" + s.PausedUntil.UTC().Format(time.RFC3339)
			}
		}
		fmt.Println(line)
	}
	summary := fmt.Sprintf("Listed %d session(s)", len(sessions))
	runSummary(summary)
	fmt.Println(summary)
	return nil
}

func runSessionStatus(o sessionOptions) error {
	client, err := sessionNewClient()
	if err != nil {
		return classifySessionError("status", o.id, err)
	}
	res, err := client.Status(sessionContext(), o.id)
	if err != nil {
		return classifySessionError("status", o.id, err)
	}
	info := res.Session.Redacted()
	msgs := make([]sessionhost.MessageRecord, len(res.Messages))
	for i, m := range res.Messages {
		msgs[i] = m.Redacted()
	}
	providerID := sessionhost.RedactText(res.ProviderSessionID)
	data := map[string]interface{}{
		"session":  info,
		"messages": msgs,
	}
	if providerID != "" {
		data["providerSessionId"] = providerID
	}
	runNumber("messageCount", len(msgs))
	runSetData(data)

	line := fmt.Sprintf("Session %s [%s] profile=%s program=%s depth=%d age=%ds", info.ID, info.State, info.Profile, info.Program, info.Depth, info.LastOutputAgeSeconds)
	if info.Model != "" {
		line += " model=" + info.Model
	}
	if info.Cwd != "" {
		line += " cwd=" + info.Cwd
	}
	if info.Title != "" {
		line += " title=" + info.Title
	}
	if info.AgentID != "" {
		line += " agentId=" + info.AgentID
	}
	if info.Project != "" {
		line += " project=" + info.Project
	}
	if info.Ticket != "" {
		line += " ticket=" + info.Ticket
	}
	if info.Paused {
		line += " paused=true"
		if !info.PausedUntil.IsZero() {
			line += " pausedUntil=" + info.PausedUntil.UTC().Format(time.RFC3339)
		}
	}
	if info.ExitCode != nil {
		line += fmt.Sprintf(" exit=%d", *info.ExitCode)
	}
	if info.StopReason != "" {
		line += " reason=" + info.StopReason
	}
	runSummary(line)
	fmt.Println(line)
	return nil
}

func runSessionOutput(o sessionOptions) error {
	client, err := sessionNewClient()
	if err != nil {
		return classifySessionError("output", o.id, err)
	}
	res, err := client.Output(sessionContext(), sessionhost.IPCOutputParams{
		ID:       o.id,
		Offset:   o.offset,
		MaxBytes: o.maxBytes,
		FollowMs: o.followMs,
	})
	if err != nil {
		return classifySessionError("output", o.id, err)
	}
	text := sessionhost.RedactText(res.Data)
	logPath := sessionhost.RedactText(res.LogPath)
	data := map[string]interface{}{
		"id":         res.ID,
		"data":       text,
		"offset":     res.Offset,
		"nextOffset": res.NextOffset,
		"totalSize":  res.TotalSize,
		"eof":        res.EOF,
		"done":       res.Done,
	}
	if res.State != "" {
		data["state"] = res.State
	}
	if logPath != "" {
		data["logPath"] = logPath
	}
	runNumber("bytes", len(text))
	runNumber("offset", res.Offset)
	runNumber("nextOffset", res.NextOffset)
	runNumber("totalSize", res.TotalSize)
	runSetData(data)

	if text != "" {
		fmt.Print(text)
		if !strings.HasSuffix(text, "\n") {
			fmt.Println()
		}
	}
	runSummary(fmt.Sprintf("Read %d byte(s) from session %s (offset %d -> %d, total %d)", len(text), res.ID, res.Offset, res.NextOffset, res.TotalSize))
	return nil
}

func runSessionMessage(o sessionOptions) error {
	client, err := sessionNewClient()
	if err != nil {
		return classifySessionError("message", o.id, err)
	}
	role, sender := resolveSessionCaller(o.sender)
	res, err := client.Message(sessionContext(), o.id, sender, role, o.text)
	if err != nil {
		return classifySessionError("message", o.id, err)
	}
	rec := res.Record.Redacted()
	runSetData(map[string]interface{}{
		"id":     res.ID,
		"state":  res.State,
		"record": rec,
	})
	summary := fmt.Sprintf("Sent message to session %s (delivery=%s sender=%s role=%s)", res.ID, rec.DeliveryMode, rec.Sender, rec.SenderRole)
	runSummary(summary)
	fmt.Println(summary)
	return nil
}

func runSessionInterrupt(o sessionOptions) error {
	client, err := sessionNewClient()
	if err != nil {
		return classifySessionError("interrupt", o.id, err)
	}
	res, err := client.Interrupt(sessionContext(), o.id)
	if err != nil {
		return classifySessionError("interrupt", o.id, err)
	}
	runSetData(map[string]interface{}{
		"id":        res.ID,
		"supported": res.Supported,
		"state":     res.State,
	})
	summary := fmt.Sprintf("Interrupted session %s (supported=%t state=%s)", res.ID, res.Supported, res.State)
	runSummary(summary)
	fmt.Println(summary)
	return nil
}

func runSessionStop(o sessionOptions) error {
	client, err := sessionNewClient()
	if err != nil {
		return classifySessionError("stop", o.id, err)
	}
	info, err := client.Stop(sessionContext(), o.id, o.grace)
	if err != nil {
		return classifySessionError("stop", o.id, err)
	}
	info = info.Redacted()
	runSetData(map[string]interface{}{"session": info})
	summary := fmt.Sprintf("Stopped session %s (state=%s", info.ID, info.State)
	if info.ExitCode != nil {
		summary += fmt.Sprintf(" exit=%d", *info.ExitCode)
	}
	if info.StopReason != "" {
		summary += " reason=" + info.StopReason
	}
	summary += ")"
	runSummary(summary)
	fmt.Println(summary)
	return nil
}
