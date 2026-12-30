//go:build windows

package main

import (
	"fmt"
	"strconv"
	"strings"
)

// Cross-project agent activity listing and coordination messaging CLI
// (AGENT-MESSAGES 0.2; parent FILEDO-1918, ticket FILEDO-1959):
//
//	filedo agents list      [--project <key>] [--state alive|silent] [--json] [nohist]
//	filedo agents send      --kind stop|pause|attention|info (--to-agent <id>|--to-project <key>|--to-ticket <id>) --text <msg> [--ticket <id>] [--path <p>...] [--ttl-minutes <N>|--expires-at <ts>] [--msg-id <id>] [--agent-id <id>] [--agent-name <name>] [--program <prog>] [--project <key>] [--sender-ticket <id>] [--json] [nohist]
//	filedo agents read      [--agent-id <id>] [--agent-name <name>] [--program <prog>] [--project <key>] [--ticket <id>] [--kind <k>...] [--target-type agent|project|ticket] [--target-value <v>] [--include-confirmed] [--include-others] [--include-expired] [--sent-by-me] [--no-delivery-ack] [--json] [nohist]
//	filedo agents confirm   (--msg-id <id> | <msg-id>) [--note <text>] [--agent-id <id>] [--agent-name <name>] [--program <prog>] [--project <key>] [--ticket <id>] [--json] [nohist]
//	filedo agents ask       (--to-agent <id> | --exchange <id>) --ticket <id> --text <question> [--max-rounds <n>] [--agent-id <id>] [--agent-name <name>] [--program <prog>] [--project <key>] [--sender-ticket <id>] [--json] [nohist]
//	filedo agents answer    --exchange <id> --text <answer> [--agent-id <id>] [--agent-name <name>] [--program <prog>] [--project <key>] [--ticket <id>] [--json] [nohist]
//	filedo agents exchanges [--id <id>] [--ticket <id>] [--status open|closed] [--project <key>] [--json] [nohist]

const agentsUsage = "filedo agents list|send|read|confirm|ask|answer|exchanges [options] [--json]"

type agentsOptions struct {
	op string

	// Shared caller identity overrides (also used by list as project filter).
	agentID      string
	agentName    string
	program      string
	project      string
	ticket       string
	senderTicket string

	// list options
	state string

	// send options
	kind       string
	toAgent    string
	toProject  string
	toTicket   string
	text       string
	paths      []string
	ttlMinutes int
	hasTTL     bool
	expiresAt  string
	msgID      string

	// read options
	kinds            []string
	targetType       string
	targetValue      string
	includeConfirmed bool
	includeOthers    bool
	includeExpired   bool
	sentByMe         bool
	noDeliveryAck    bool

	// confirm options
	note string

	// ask / answer / exchanges options
	exchangeID     string
	maxRounds      int
	hasMaxRounds   bool
	exchangeStatus string
}

func parseAgentsArgs(args []string) (agentsOptions, error) {
	var o agentsOptions
	if len(args) == 0 {
		return o, exitClassf(10, "agents takes list, send, read, confirm, ask, answer, or exchanges: %s", agentsUsage)
	}

	// Scan for subcommand word first while skipping nohist tokens.
	var opIdx = -1
	for i, tok := range args {
		if tok == "--" {
			break
		}
		if isNoHistToken(tok) {
			continue
		}
		if strings.HasPrefix(tok, "-") {
			return o, exitClassf(10, "agents takes list, send, read, confirm, ask, answer, or exchanges before options: %s", agentsUsage)
		}
		opIdx = i
		break
	}
	if opIdx < 0 {
		return o, exitClassf(10, "agents takes list, send, read, confirm, ask, answer, or exchanges: %s", agentsUsage)
	}
	o.op = strings.ToLower(args[opIdx])
	switch o.op {
	case "list", "send", "read", "confirm", "ask", "answer", "exchanges":
	default:
		return o, exitClassf(10, "unknown agents subcommand %q; expected list, send, read, confirm, ask, answer, or exchanges: %s", args[opIdx], agentsUsage)
	}

	rest := args[opIdx+1:]
	var pos []string
	endOpts := false

	takeValue := func(i *int, name, inlineVal string, hasInline bool) (string, error) {
		if hasInline {
			return inlineVal, nil
		}
		if *i+1 >= len(rest) {
			return "", exitClassf(10, "agents %s: %s needs a value", o.op, name)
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
			return false, exitClassf(10, "agents %s: invalid boolean value %q for %s", o.op, val, name)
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
				case "--project":
					v, err := takeValue(&i, name, value, inline)
					if err != nil {
						return o, err
					}
					o.project = v
				case "--state":
					if o.op != "list" {
						return o, exitClassf(10, "agents %s: --state belongs to agents list", o.op)
					}
					v, err := takeValue(&i, name, value, inline)
					if err != nil {
						return o, err
					}
					lv := strings.ToLower(strings.TrimSpace(v))
					if lv != "alive" && lv != "silent" {
						return o, exitClassf(10, "agents list: --state must be alive or silent, not %q", v)
					}
					o.state = lv
				case "--agent-id":
					if o.op == "list" {
						return o, exitClassf(10, "agents list: %s is not valid for agents list", name)
					}
					v, err := takeValue(&i, name, value, inline)
					if err != nil {
						return o, err
					}
					o.agentID = v
				case "--agent-name":
					if o.op == "list" {
						return o, exitClassf(10, "agents list: %s is not valid for agents list", name)
					}
					v, err := takeValue(&i, name, value, inline)
					if err != nil {
						return o, err
					}
					o.agentName = v
				case "--program":
					if o.op == "list" {
						return o, exitClassf(10, "agents list: %s is not valid for agents list", name)
					}
					v, err := takeValue(&i, name, value, inline)
					if err != nil {
						return o, err
					}
					o.program = v
				case "--ticket":
					if o.op == "list" {
						return o, exitClassf(10, "agents list: %s is not valid for agents list", name)
					}
					v, err := takeValue(&i, name, value, inline)
					if err != nil {
						return o, err
					}
					o.ticket = v
				case "--sender-ticket":
					if o.op != "send" && o.op != "ask" {
						return o, exitClassf(10, "agents %s: --sender-ticket belongs to agents send or ask", o.op)
					}
					v, err := takeValue(&i, name, value, inline)
					if err != nil {
						return o, err
					}
					o.senderTicket = v
				case "--kind":
					if o.op != "send" && o.op != "read" {
						return o, exitClassf(10, "agents %s: --kind belongs to agents send or read", o.op)
					}
					v, err := takeValue(&i, name, value, inline)
					if err != nil {
						return o, err
					}
					if o.op == "send" {
						o.kind = v
					} else {
						for _, part := range strings.Split(v, ",") {
							if p := strings.TrimSpace(part); p != "" {
								o.kinds = append(o.kinds, p)
							}
						}
					}
				case "--to-agent":
					if o.op != "send" && o.op != "ask" {
						return o, exitClassf(10, "agents %s: --to-agent belongs to agents send or ask", o.op)
					}
					v, err := takeValue(&i, name, value, inline)
					if err != nil {
						return o, err
					}
					o.toAgent = v
				case "--to-project":
					if o.op != "send" {
						return o, exitClassf(10, "agents %s: --to-project belongs to agents send", o.op)
					}
					v, err := takeValue(&i, name, value, inline)
					if err != nil {
						return o, err
					}
					o.toProject = v
				case "--to-ticket":
					if o.op != "send" {
						return o, exitClassf(10, "agents %s: --to-ticket belongs to agents send", o.op)
					}
					v, err := takeValue(&i, name, value, inline)
					if err != nil {
						return o, err
					}
					o.toTicket = v
				case "--text":
					if o.op != "send" && o.op != "ask" && o.op != "answer" {
						return o, exitClassf(10, "agents %s: --text belongs to agents send, ask, or answer", o.op)
					}
					v, err := takeValue(&i, name, value, inline)
					if err != nil {
						return o, err
					}
					o.text = v
				case "--path":
					if o.op != "send" {
						return o, exitClassf(10, "agents %s: --path belongs to agents send", o.op)
					}
					v, err := takeValue(&i, name, value, inline)
					if err != nil {
						return o, err
					}
					o.paths = append(o.paths, v)
				case "--ttl-minutes":
					if o.op != "send" {
						return o, exitClassf(10, "agents %s: --ttl-minutes belongs to agents send", o.op)
					}
					v, err := takeValue(&i, name, value, inline)
					if err != nil {
						return o, err
					}
					n, nerr := strconv.Atoi(strings.TrimSpace(v))
					if nerr != nil || n <= 0 {
						return o, exitClassf(10, "agents send: --ttl-minutes must be a positive integer, not %q", v)
					}
					o.ttlMinutes = n
					o.hasTTL = true
				case "--expires-at":
					if o.op != "send" {
						return o, exitClassf(10, "agents %s: --expires-at belongs to agents send", o.op)
					}
					v, err := takeValue(&i, name, value, inline)
					if err != nil {
						return o, err
					}
					o.expiresAt = v
				case "--msg-id":
					if o.op != "send" && o.op != "confirm" {
						return o, exitClassf(10, "agents %s: --msg-id belongs to agents send or confirm", o.op)
					}
					v, err := takeValue(&i, name, value, inline)
					if err != nil {
						return o, err
					}
					o.msgID = v
				case "--target-type":
					if o.op != "read" {
						return o, exitClassf(10, "agents %s: --target-type belongs to agents read", o.op)
					}
					v, err := takeValue(&i, name, value, inline)
					if err != nil {
						return o, err
					}
					o.targetType = v
				case "--target-value":
					if o.op != "read" {
						return o, exitClassf(10, "agents %s: --target-value belongs to agents read", o.op)
					}
					v, err := takeValue(&i, name, value, inline)
					if err != nil {
						return o, err
					}
					o.targetValue = v
				case "--include-confirmed":
					if o.op != "read" {
						return o, exitClassf(10, "agents %s: --include-confirmed belongs to agents read", o.op)
					}
					b, err := parseBoolOpt(name, value, inline)
					if err != nil {
						return o, err
					}
					o.includeConfirmed = b
				case "--include-others":
					if o.op != "read" {
						return o, exitClassf(10, "agents %s: --include-others belongs to agents read", o.op)
					}
					b, err := parseBoolOpt(name, value, inline)
					if err != nil {
						return o, err
					}
					o.includeOthers = b
				case "--include-expired":
					if o.op != "read" {
						return o, exitClassf(10, "agents %s: --include-expired belongs to agents read", o.op)
					}
					b, err := parseBoolOpt(name, value, inline)
					if err != nil {
						return o, err
					}
					o.includeExpired = b
				case "--sent-by-me":
					if o.op != "read" {
						return o, exitClassf(10, "agents %s: --sent-by-me belongs to agents read", o.op)
					}
					b, err := parseBoolOpt(name, value, inline)
					if err != nil {
						return o, err
					}
					o.sentByMe = b
				case "--no-delivery-ack":
					if o.op != "read" {
						return o, exitClassf(10, "agents %s: --no-delivery-ack belongs to agents read", o.op)
					}
					b, err := parseBoolOpt(name, value, inline)
					if err != nil {
						return o, err
					}
					o.noDeliveryAck = b
				case "--note":
					if o.op != "confirm" {
						return o, exitClassf(10, "agents %s: --note belongs to agents confirm", o.op)
					}
					v, err := takeValue(&i, name, value, inline)
					if err != nil {
						return o, err
					}
					o.note = v
				case "--exchange":
					if o.op != "ask" && o.op != "answer" {
						return o, exitClassf(10, "agents %s: --exchange belongs to agents ask or answer", o.op)
					}
					v, err := takeValue(&i, name, value, inline)
					if err != nil {
						return o, err
					}
					o.exchangeID = v
				case "--max-rounds":
					if o.op != "ask" {
						return o, exitClassf(10, "agents %s: --max-rounds belongs to agents ask", o.op)
					}
					v, err := takeValue(&i, name, value, inline)
					if err != nil {
						return o, err
					}
					n, nerr := strconv.Atoi(strings.TrimSpace(v))
					if nerr != nil || n <= 0 {
						return o, exitClassf(10, "agents ask: --max-rounds must be a positive integer, not %q", v)
					}
					o.maxRounds = n
					o.hasMaxRounds = true
				case "--id":
					if o.op != "exchanges" {
						return o, exitClassf(10, "agents %s: --id belongs to agents exchanges", o.op)
					}
					v, err := takeValue(&i, name, value, inline)
					if err != nil {
						return o, err
					}
					o.exchangeID = v
				case "--status":
					if o.op != "exchanges" {
						return o, exitClassf(10, "agents %s: --status belongs to agents exchanges", o.op)
					}
					v, err := takeValue(&i, name, value, inline)
					if err != nil {
						return o, err
					}
					lv := strings.ToLower(strings.TrimSpace(v))
					if lv != agentExchangeStatusOpen && lv != agentExchangeStatusClosed {
						return o, exitClassf(10, "agents exchanges: --status must be open or closed, not %q", v)
					}
					o.exchangeStatus = lv
				default:
					return o, exitClassf(10, "unknown option %q for agents %s", tok, o.op)
				}
				continue
			}
		}
		pos = append(pos, tok)
	}

	switch o.op {
	case "list", "read":
		if len(pos) > 0 {
			return o, exitClassf(10, "agents %s takes no positional arguments (got %q)", o.op, pos[0])
		}
	case "send":
		if len(pos) > 0 {
			return o, exitClassf(10, "agents send takes no positional arguments (got %q)", pos[0])
		}
		if strings.TrimSpace(o.kind) == "" {
			return o, exitClassf(10, "agents send requires --kind (stop, pause, attention, or info)")
		}
	case "confirm":
		if len(pos) > 1 {
			return o, exitClassf(10, "agents confirm takes at most one message id (got %q)", pos[1])
		}
		if len(pos) == 1 {
			if o.msgID != "" {
				return o, exitClassf(10, "agents confirm: pass either positional <msg-id> or --msg-id, not both")
			}
			o.msgID = pos[0]
		}
		if strings.TrimSpace(o.msgID) == "" {
			return o, exitClassf(10, "agents confirm requires --msg-id <id> or positional <msg-id>")
		}
	case "ask":
		if len(pos) > 0 {
			return o, exitClassf(10, "agents ask takes no positional arguments (got %q)", pos[0])
		}
		if strings.TrimSpace(o.ticket) == "" {
			return o, exitClassf(10, "agents ask requires --ticket <id>")
		}
		if strings.TrimSpace(o.text) == "" {
			return o, exitClassf(10, "agents ask requires --text <question>")
		}
		if strings.TrimSpace(o.exchangeID) == "" && strings.TrimSpace(o.toAgent) == "" {
			return o, exitClassf(10, "agents ask requires --to-agent <id> or --exchange <id>")
		}
	case "answer":
		if len(pos) > 0 {
			return o, exitClassf(10, "agents answer takes no positional arguments (got %q)", pos[0])
		}
		if strings.TrimSpace(o.exchangeID) == "" {
			return o, exitClassf(10, "agents answer requires --exchange <id>")
		}
		if strings.TrimSpace(o.text) == "" {
			return o, exitClassf(10, "agents answer requires --text <answer>")
		}
	case "exchanges":
		if len(pos) > 0 {
			return o, exitClassf(10, "agents exchanges takes no positional arguments (got %q)", pos[0])
		}
	}

	return o, nil
}

// redactAgentsRawArgs scrubs secret-bearing values of --text and --note before
// passing command arguments to beginRun, --events, or HistoryLogger.
func redactAgentsRawArgs(args []string) []string {
	out := make([]string, len(args))
	copy(out, args)
	endOpts := false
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
		lower := strings.ToLower(name)
		if lower == "--text" || lower == "--note" {
			if inline {
				out[i] = name + "=" + redactAgentMessageText(value)
			} else if i+1 < len(out) {
				out[i+1] = redactAgentMessageText(out[i+1])
				i++
			}
		}
	}
	return out
}

func handleAgentsCommand(args []string, hl *HistoryLogger) error {
	o, err := parseAgentsArgs(args)
	command := "agents"
	switch o.op {
	case "list", "send", "read", "confirm", "ask", "answer", "exchanges":
		command += " " + o.op
	}
	safeArgs := append([]string{"agents"}, redactAgentsRawArgs(args)...)
	setRunRawArgs(safeArgs)
	hl.SetCommand("agents", "", command)
	beginRun(runActs, command, "", safeArgs)

	if isDryRun() {
		return refuseDryRunOnReadOnly(command, "agent coordination commands do not support --dry-run")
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

	cfg, cfgErr := loadAgentsConfig()
	if cfgErr != nil {
		runSetData(map[string]interface{}{"status": agentsStatusUnknown})
		return &jsonRefusalError{
			code:   2,
			reason: reasonUnreadable,
			err:    fmt.Errorf("agents %s: %s", o.op, redactAgentMessageText(cfgErr.Error())),
		}
	}

	switch o.op {
	case "list":
		return runAgentsList(cfg, o)
	case "send":
		return runAgentsSend(cfg, o)
	case "read":
		return runAgentsRead(cfg, o)
	case "confirm":
		return runAgentsConfirm(cfg, o)
	case "ask":
		return runAgentsAsk(cfg, o)
	case "answer":
		return runAgentsAnswer(cfg, o)
	case "exchanges":
		return runAgentsExchanges(cfg, o)
	default:
		return exitClassf(10, "agents takes list, send, read, confirm, ask, answer, or exchanges: %s", agentsUsage)
	}
}

func printAgentDeliveryOutcomes(outcomes []agentDeliveryOutcome) {
	for _, d := range outcomes {
		line := fmt.Sprintf("  delivery %s: channel=%s status=%s", d.ReceiverID, d.Channel, d.Status)
		if d.SessionID != "" {
			line += " session=" + d.SessionID
		}
		if d.Via != "" {
			line += " via=" + d.Via
		}
		if d.DeliveryMode != "" {
			line += " mode=" + d.DeliveryMode
		}
		if d.Interrupted {
			line += " interrupted=true"
		}
		if d.Paused {
			line += " paused=true"
		}
		if d.PausedUntil != "" {
			line += " pausedUntil=" + d.PausedUntil
		}
		if d.Error != "" {
			line += " error=" + d.Error
		}
		fmt.Println(line)
	}
}

func runAgentsList(cfg agentsConfig, o agentsOptions) error {
	res := ListAgents(cfg)
	agents := make([]agentActivityRecord, 0, len(res.Agents))
	for _, a := range res.Agents {
		if o.project != "" && !strings.EqualFold(a.Project, strings.TrimSpace(o.project)) {
			continue
		}
		if o.state != "" && !strings.EqualFold(a.State, o.state) {
			continue
		}
		agents = append(agents, a)
	}

	data := map[string]interface{}{
		"status":           res.Status,
		"silentMinutes":    res.SilentMinutes,
		"retentionMinutes": res.RetentionMinutes,
		"unknownRoots":     res.UnknownRoots,
		"agents":           agents,
	}
	if len(res.Roots) > 0 {
		data["roots"] = res.Roots
	}
	runNumber("agentCount", len(agents))
	runNumber("unknownRoots", res.UnknownRoots)
	runSetData(data)

	if res.Status == agentsStatusNotConfigured {
		runSummary(res.Message)
		return &jsonRefusalError{
			code:   2,
			reason: reasonNotConfigured,
			err:    fmt.Errorf("agents list: %s", res.Message),
		}
	}

	for _, a := range agents {
		line := fmt.Sprintf("[%s] %s (%s) program=%s project=%s", a.State, a.Name, a.ID, a.Program, a.Project)
		if a.Ticket != "" {
			line += " ticket=" + a.Ticket
		}
		line += fmt.Sprintf(" age=%ds activity=%s", a.AgeSeconds, a.Activity.Kind)
		if a.Activity.Phase != "" {
			line += "/" + a.Activity.Phase
		}
		if a.Activity.Note != "" {
			line += " - " + redactAgentMessageText(a.Activity.Note)
		}
		fmt.Println(line)
	}

	if res.Status == agentsStatusUnknown {
		summary := fmt.Sprintf("Found %d agent(s), but %d activity root(s) could not be read (status: unknown)", len(agents), res.UnknownRoots)
		runSummary(summary)
		fmt.Println(summary)
		return &jsonRefusalError{
			code:   2,
			reason: reasonUnreadable,
			err:    fmt.Errorf("agents list: %s", res.Message),
		}
	}

	summary := fmt.Sprintf("Found %d agent(s) across %d root(s)", len(agents), len(res.Roots))
	runSummary(summary)
	fmt.Println(summary)
	return nil
}

func runAgentsSend(cfg agentsConfig, o agentsOptions) error {
	caller := resolveCallerIdentity(cfg, agentIdentityOptions{
		ExplicitAgentID: o.agentID,
		ExplicitName:    o.agentName,
		ExplicitProgram: o.program,
		ExplicitProject: o.project,
		ExplicitTicket:  o.senderTicket,
		ClientInfo:      mcpClientInfoFromEnv(),
	})
	res := SendAgentMessage(cfg, agentSendRequest{
		Kind:       o.kind,
		ToAgent:    o.toAgent,
		ToProject:  o.toProject,
		ToTicket:   o.toTicket,
		Sender:     caller,
		Text:       o.text,
		Ticket:     o.ticket,
		Paths:      o.paths,
		TTLMinutes: o.ttlMinutes,
		ExpiresAt:  o.expiresAt,
		MsgID:      o.msgID,
	})

	data := map[string]interface{}{
		"status":    res.Status,
		"authority": agentMessageAuthority,
		"caller":    caller,
	}
	if res.Path != "" {
		data["path"] = res.Path
	}
	if res.Sent != nil {
		data["sent"] = res.Sent
	}
	if len(res.Delivery) > 0 {
		data["delivery"] = res.Delivery
	}
	runSetData(data)

	switch res.Status {
	case agentsStatusNotConfigured:
		runSummary(res.Message)
		return &jsonRefusalError{
			code:   2,
			reason: reasonNotConfigured,
			err:    fmt.Errorf("agents send: %s", res.Message),
		}
	case agentsStatusInvalid:
		runSummary(res.Message)
		return &jsonRefusalError{
			code:   10,
			reason: reasonBadArgument,
			err:    fmt.Errorf("agents send: %s", res.Message),
		}
	case agentsStatusUnknown:
		runSummary(res.Message)
		return &jsonRefusalError{
			code:   2,
			reason: reasonUnreadable,
			err:    fmt.Errorf("agents send: %s", res.Message),
		}
	}

	sent := res.Sent
	line := fmt.Sprintf("Sent %s (%s) to %s:%s from %s (%s, program=%s) authority=agent (not owner)",
		sent.ID, sent.Kind, sent.Target.Type, sent.Target.Value,
		sent.Sender.Name, sent.Sender.ID, sent.Sender.Program)
	if sent.ExpiresAt != "" {
		line += " expires=" + sent.ExpiresAt
	}
	line += ": " + sent.Text
	runSummary(fmt.Sprintf("Sent %s message %s to %s:%s (authority=agent)", sent.Kind, sent.ID, sent.Target.Type, sent.Target.Value))
	fmt.Println(line)
	printAgentDeliveryOutcomes(res.Delivery)
	return nil
}

func runAgentsRead(cfg agentsConfig, o agentsOptions) error {
	caller := resolveCallerIdentity(cfg, agentIdentityOptions{
		ExplicitAgentID: o.agentID,
		ExplicitName:    o.agentName,
		ExplicitProgram: o.program,
		ExplicitProject: o.project,
		ExplicitTicket:  o.ticket,
		ClientInfo:      mcpClientInfoFromEnv(),
	})
	res := ReadAgentMessages(cfg, agentReadRequest{
		Caller:           caller,
		IncludeConfirmed: o.includeConfirmed,
		IncludeOthers:    o.includeOthers,
		IncludeExpired:   o.includeExpired,
		SentByMe:         o.sentByMe,
		NoDeliveryAck:    o.noDeliveryAck,
		Kinds:            o.kinds,
		TargetType:       o.targetType,
		TargetValue:      o.targetValue,
	})

	msgs := res.Messages
	if msgs == nil {
		msgs = []agentMessageView{}
	}
	data := map[string]interface{}{
		"status":   res.Status,
		"caller":   caller,
		"messages": msgs,
	}
	if res.SkippedFiles > 0 {
		data["skippedFiles"] = res.SkippedFiles
	}
	runNumber("messageCount", len(msgs))
	runNumber("skippedFiles", res.SkippedFiles)
	runSetData(data)

	switch res.Status {
	case agentsStatusNotConfigured:
		runSummary(res.Message)
		return &jsonRefusalError{
			code:   2,
			reason: reasonNotConfigured,
			err:    fmt.Errorf("agents read: %s", res.Message),
		}
	case agentsStatusInvalid:
		runSummary(res.Message)
		return &jsonRefusalError{
			code:   10,
			reason: reasonBadArgument,
			err:    fmt.Errorf("agents read: %s", res.Message),
		}
	case agentsStatusUnknown:
		runSummary(res.Message)
		return &jsonRefusalError{
			code:   2,
			reason: reasonUnreadable,
			err:    fmt.Errorf("agents read: %s", res.Message),
		}
	}

	for _, mv := range msgs {
		header := fmt.Sprintf("[%s] %s target=%s:%s from=%s (%s, program=%s",
			mv.Kind, mv.ID, mv.Target.Type, mv.Target.Value,
			mv.Sender.Name, mv.Sender.ID, mv.Sender.Program)
		if mv.Sender.Project != "" {
			header += ", project=" + mv.Sender.Project
		}
		header += fmt.Sprintf(") authority=%s (not owner) at=%s", mv.Authority, mv.At)
		if mv.ExpiresAt != "" {
			header += " expires=" + mv.ExpiresAt
		}
		if mv.Ticket != "" {
			header += " ticket=" + mv.Ticket
		}
		fmt.Println(header)
		fmt.Println("  " + mv.Text)
		if len(mv.Paths) > 0 {
			fmt.Println("  paths: " + strings.Join(mv.Paths, ", "))
		}
		if len(mv.DeliveredTo) > 0 || len(mv.ConfirmedBy) > 0 {
			line := fmt.Sprintf("  delivered=%d", len(mv.DeliveredTo))
			if len(mv.DeliveredTo) > 0 {
				parts := make([]string, 0, len(mv.DeliveredTo))
				for _, d := range mv.DeliveredTo {
					entry := d.ReceiverID
					if d.Via != "" {
						entry += "(via=" + d.Via + ")"
					}
					parts = append(parts, entry)
				}
				line += " [" + strings.Join(parts, ", ") + "]"
			}
			line += fmt.Sprintf(" confirmed=%d", len(mv.ConfirmedBy))
			if len(mv.ConfirmedBy) > 0 {
				parts := make([]string, 0, len(mv.ConfirmedBy))
				for _, c := range mv.ConfirmedBy {
					parts = append(parts, c.ReceiverID)
				}
				line += " [" + strings.Join(parts, ", ") + "]"
			}
			fmt.Println(line)
		}
	}

	summary := fmt.Sprintf("Read %d message(s) for %s", len(msgs), caller.ID)
	runSummary(summary)
	fmt.Println(summary)
	return nil
}

func runAgentsConfirm(cfg agentsConfig, o agentsOptions) error {
	caller := resolveCallerIdentity(cfg, agentIdentityOptions{
		ExplicitAgentID: o.agentID,
		ExplicitName:    o.agentName,
		ExplicitProgram: o.program,
		ExplicitProject: o.project,
		ExplicitTicket:  o.ticket,
		ClientInfo:      mcpClientInfoFromEnv(),
	})
	res := ConfirmAgentMessage(cfg, agentConfirmRequest{
		MsgID:    o.msgID,
		Receiver: caller,
		Note:     o.note,
	})

	data := map[string]interface{}{
		"status":           res.Status,
		"caller":           caller,
		"alreadyConfirmed": res.AlreadyConfirmed,
	}
	if res.Path != "" {
		data["path"] = res.Path
	}
	if res.Ack != nil {
		data["ack"] = res.Ack
	}
	runSetData(data)

	switch res.Status {
	case agentsStatusNotConfigured:
		runSummary(res.Message)
		return &jsonRefusalError{
			code:   2,
			reason: reasonNotConfigured,
			err:    fmt.Errorf("agents confirm: %s", res.Message),
		}
	case agentsStatusInvalid:
		runSummary(res.Message)
		return &jsonRefusalError{
			code:   10,
			reason: reasonBadArgument,
			err:    fmt.Errorf("agents confirm: %s", res.Message),
		}
	case agentsStatusUnknown:
		runSummary(res.Message)
		return &jsonRefusalError{
			code:   2,
			reason: reasonUnreadable,
			err:    fmt.Errorf("agents confirm: %s", res.Message),
		}
	}

	verb := "Confirmed"
	if res.AlreadyConfirmed {
		verb = "Already confirmed"
	}
	summary := fmt.Sprintf("%s %s for %s (%s)", verb, o.msgID, caller.Name, caller.ID)
	runSummary(summary)
	fmt.Println(summary)
	return nil
}

func runAgentsAsk(cfg agentsConfig, o agentsOptions) error {
	caller := resolveCallerIdentity(cfg, agentIdentityOptions{
		ExplicitAgentID: o.agentID,
		ExplicitName:    o.agentName,
		ExplicitProgram: o.program,
		ExplicitProject: o.project,
		ExplicitTicket:  o.senderTicket,
		ClientInfo:      mcpClientInfoFromEnv(),
	})
	res := AskAgentQuestion(cfg, agentAskRequest{
		ToAgent:    o.toAgent,
		Ticket:     o.ticket,
		Text:       o.text,
		ExchangeID: o.exchangeID,
		MaxRounds:  o.maxRounds,
		Sender:     caller,
	})

	data := map[string]interface{}{
		"status":    res.Status,
		"authority": agentMessageAuthority,
		"caller":    caller,
	}
	if res.Path != "" {
		data["path"] = res.Path
	}
	if res.Exchange != nil {
		data["exchange"] = res.Exchange
	}
	if res.Sent != nil {
		data["sent"] = res.Sent
	}
	if len(res.Delivery) > 0 {
		data["delivery"] = res.Delivery
	}
	runSetData(data)

	switch res.Status {
	case agentsStatusNotConfigured:
		runSummary(res.Message)
		return &jsonRefusalError{
			code:   2,
			reason: reasonNotConfigured,
			err:    fmt.Errorf("agents ask: %s", res.Message),
		}
	case agentsStatusInvalid:
		runSummary(res.Message)
		return &jsonRefusalError{
			code:   10,
			reason: reasonBadArgument,
			err:    fmt.Errorf("agents ask: %s", res.Message),
		}
	case agentsStatusUnknown:
		runSummary(res.Message)
		return &jsonRefusalError{
			code:   2,
			reason: reasonUnreadable,
			err:    fmt.Errorf("agents ask: %s", res.Message),
		}
	}

	ex := res.Exchange
	roundNum := ex.RoundsUsed + 1
	if len(ex.Turns) > 0 {
		roundNum = ex.Turns[len(ex.Turns)-1].Round
	}
	line := fmt.Sprintf("Asked %s round %d/%d ticket=%s to=%s from=%s (%s, program=%s) authority=agent (not owner)",
		ex.ID, roundNum, ex.MaxRounds, ex.Ticket, ex.ResponderID,
		caller.Name, caller.ID, caller.Program)
	if len(ex.Turns) > 0 {
		line += ": " + ex.Turns[len(ex.Turns)-1].Text
	}
	runSummary(fmt.Sprintf("Asked question on exchange %s round %d/%d to %s (authority=agent)", ex.ID, roundNum, ex.MaxRounds, ex.ResponderID))
	fmt.Println(line)
	printAgentDeliveryOutcomes(res.Delivery)
	return nil
}

func runAgentsAnswer(cfg agentsConfig, o agentsOptions) error {
	caller := resolveCallerIdentity(cfg, agentIdentityOptions{
		ExplicitAgentID: o.agentID,
		ExplicitName:    o.agentName,
		ExplicitProgram: o.program,
		ExplicitProject: o.project,
		ExplicitTicket:  o.ticket,
		ClientInfo:      mcpClientInfoFromEnv(),
	})
	res := AnswerAgentQuestion(cfg, agentAnswerRequest{
		ExchangeID: o.exchangeID,
		Text:       o.text,
		Sender:     caller,
	})

	data := map[string]interface{}{
		"status":    res.Status,
		"authority": agentMessageAuthority,
		"caller":    caller,
	}
	if res.Path != "" {
		data["path"] = res.Path
	}
	if res.Exchange != nil {
		data["exchange"] = res.Exchange
	}
	if res.Sent != nil {
		data["sent"] = res.Sent
	}
	if len(res.Delivery) > 0 {
		data["delivery"] = res.Delivery
	}
	runSetData(data)

	switch res.Status {
	case agentsStatusNotConfigured:
		runSummary(res.Message)
		return &jsonRefusalError{
			code:   2,
			reason: reasonNotConfigured,
			err:    fmt.Errorf("agents answer: %s", res.Message),
		}
	case agentsStatusInvalid:
		runSummary(res.Message)
		return &jsonRefusalError{
			code:   10,
			reason: reasonBadArgument,
			err:    fmt.Errorf("agents answer: %s", res.Message),
		}
	case agentsStatusUnknown:
		runSummary(res.Message)
		return &jsonRefusalError{
			code:   2,
			reason: reasonUnreadable,
			err:    fmt.Errorf("agents answer: %s", res.Message),
		}
	}

	ex := res.Exchange
	statusLabel := ex.Status
	if ex.CloseReason != "" {
		statusLabel += " (" + ex.CloseReason + ")"
	}
	line := fmt.Sprintf("Answered %s [%s] rounds=%d/%d ticket=%s to=%s from=%s (%s, program=%s) authority=agent (not owner)",
		ex.ID, statusLabel, ex.RoundsUsed, ex.MaxRounds, ex.Ticket, ex.Initiator.ID,
		caller.Name, caller.ID, caller.Program)
	if len(ex.Turns) > 0 {
		line += ": " + ex.Turns[len(ex.Turns)-1].Text
	}
	runSummary(fmt.Sprintf("Answered exchange %s [%s] rounds %d/%d (authority=agent)", ex.ID, ex.Status, ex.RoundsUsed, ex.MaxRounds))
	fmt.Println(line)
	printAgentDeliveryOutcomes(res.Delivery)
	return nil
}

func runAgentsExchanges(cfg agentsConfig, o agentsOptions) error {
	res := ListAgentExchanges(cfg, agentExchangeListRequest{
		ID:     o.exchangeID,
		Ticket: o.ticket,
		Status: o.exchangeStatus,
	})

	exchanges := res.Exchanges
	if exchanges == nil {
		exchanges = []agentExchange{}
	}
	data := map[string]interface{}{
		"status":    res.Status,
		"exchanges": exchanges,
	}
	if res.SkippedFiles > 0 {
		data["skippedFiles"] = res.SkippedFiles
	}
	runNumber("exchangeCount", len(exchanges))
	runNumber("skippedFiles", res.SkippedFiles)
	runSetData(data)

	switch res.Status {
	case agentsStatusNotConfigured:
		runSummary(res.Message)
		return &jsonRefusalError{
			code:   2,
			reason: reasonNotConfigured,
			err:    fmt.Errorf("agents exchanges: %s", res.Message),
		}
	case agentsStatusInvalid:
		runSummary(res.Message)
		return &jsonRefusalError{
			code:   10,
			reason: reasonBadArgument,
			err:    fmt.Errorf("agents exchanges: %s", res.Message),
		}
	case agentsStatusUnknown:
		runSummary(res.Message)
		return &jsonRefusalError{
			code:   2,
			reason: reasonUnreadable,
			err:    fmt.Errorf("agents exchanges: %s", res.Message),
		}
	}

	for _, ex := range exchanges {
		header := fmt.Sprintf("[%s] %s ticket=%s rounds=%d/%d initiator=%s responder=%s authority=%s",
			ex.Status, ex.ID, ex.Ticket, ex.RoundsUsed, ex.MaxRounds, ex.Initiator.ID, ex.ResponderID, ex.Authority)
		if ex.CloseReason != "" {
			header += " closeReason=" + ex.CloseReason
		}
		fmt.Println(header)
		for _, turn := range ex.Turns {
			fmt.Printf("  round %d %s from=%s (%s) at=%s: %s\n",
				turn.Round, turn.Role, turn.Sender.Name, turn.Sender.ID, turn.At, turn.Text)
		}
	}

	summary := fmt.Sprintf("Found %d exchange(s)", len(exchanges))
	runSummary(summary)
	fmt.Println(summary)
	return nil
}
