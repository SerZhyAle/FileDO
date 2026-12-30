//go:build windows

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"filedo/netdiag"
)

// A call of a grouped function (FILEDO-1924): `help` is answered here; every other action is turned into the words of
// its command and then runs as any function does. A wrong action, argument or value is a refusal answered as the
// command line answers one, before a process exists.

// mcpGroupPlan is one checked call: the words of the command.
type mcpGroupPlan struct {
	verb *mcpGroupVerb
	line []string
}

func mcpGroupRefusalError(format string, a ...interface{}) error {
	return &jsonRefusalError{code: 10, reason: reasonBadArgument, err: fmt.Errorf(format, a...)}
}

// mcpGroupString reads the string argument `action`.
func mcpGroupString(raw json.RawMessage) string {
	var s string
	_ = json.Unmarshal(raw, &s)
	return strings.TrimSpace(s)
}

func (g *mcpGroup) find(action string) *mcpGroupVerb {
	for i := range g.actions {
		if mcpKeyFold(g.actions[i].name) == mcpKeyFold(action) {
			return &g.actions[i]
		}
	}
	return nil
}

func (g *mcpGroup) unknownAction(action string) error {
	return mcpGroupRefusalError("unknown action %q of %s; actions: %s", action, g.name, strings.Join(g.actionNames(), ", "))
}

// mcpGroupArgsObject reads `args`: an object, or one a client has sent as text.
func mcpGroupArgsObject(raw json.RawMessage) (map[string]json.RawMessage, error) {
	args := map[string]json.RawMessage{}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return args, nil
	}
	if trimmed[0] == '"' {
		var s string
		if json.Unmarshal(trimmed, &s) == nil {
			trimmed = []byte(strings.TrimSpace(s))
		}
	}
	if json.Unmarshal(trimmed, &args) != nil || args == nil {
		return nil, mcpGroupRefusalError("args must be an object")
	}
	for name, value := range args {
		if bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			delete(args, name)
		}
	}
	return args, nil
}

// named maps the given names onto the arguments of the action, in any case style, and refuses every other name.
func (v *mcpGroupVerb) named(group string, args map[string]json.RawMessage) (map[string]json.RawMessage, error) {
	out := make(map[string]json.RawMessage, len(args))
	names := make([]string, len(v.params))
	for i, p := range v.params {
		names[i] = p.name
	}
	for _, given := range slices.Sorted(maps.Keys(args)) {
		i := slices.IndexFunc(names, func(n string) bool { return mcpKeyFold(n) == mcpKeyFold(given) })
		if i < 0 {
			list := "none"
			if len(names) > 0 {
				list = strings.Join(names, ", ")
			}
			return nil, mcpGroupRefusalError("unknown argument %q of %s %s; arguments: %s", given, group, v.name, list)
		}
		if _, twice := out[names[i]]; twice {
			return nil, mcpGroupRefusalError("argument %q of %s %s is given twice", names[i], group, v.name)
		}
		out[names[i]] = args[given]
	}
	return out, nil
}

// mcpGroupWordValue refuses a value that would be read as an option or a keyword where it stands as a word of its own.
func mcpGroupWordValue(s string) (string, error) {
	if s == "" || hasControlChar(s) {
		return "", errors.New("must be non-empty text without control characters")
	}
	if strings.HasPrefix(s, "-") || strings.HasPrefix(s, "/") || isNoHistToken(s) {
		return "", fmt.Errorf("%q cannot be used here: it reads as an option", s)
	}
	return s, nil
}

// texts reads one value, or a list, of a text argument; a number is taken for a size or a duration, and a JSON object
// or array for a record or an operation of data.
func (p mcpGroupParam) texts(raw json.RawMessage) ([]string, error) {
	trimmed := bytes.TrimSpace(raw)
	if (p.name == "record" || p.name == "ops") && len(trimmed) > 0 {
		asOne := trimmed[0] == '{'
		if trimmed[0] == '[' {
			var rows []json.RawMessage
			asOne = json.Unmarshal(trimmed, &rows) == nil && len(rows) > 0 && len(bytes.TrimSpace(rows[0])) > 0 && bytes.TrimSpace(rows[0])[0] != '"'
		}
		if asOne {
			var compact bytes.Buffer
			if err := json.Compact(&compact, trimmed); err != nil {
				return nil, errors.New("must be JSON")
			}
			return []string{compact.String()}, nil
		}
	}
	if len(trimmed) > 0 && (trimmed[0] >= '0' && trimmed[0] <= '9') && (p.kind == "size" || p.kind == "string") {
		return []string{string(trimmed)}, nil
	}
	values, err := mcpStrings(raw, p.many)
	if err != nil || len(values) == 0 && p.kind != mcpKindRaw {
		return nil, errors.New("must be " + map[bool]string{false: "a string", true: "a list of strings"}[p.many])
	}
	return values, nil
}

// words turns one argument into the words that carry its value, without the option's spelling.
func (p mcpGroupParam) words(raw json.RawMessage) ([]string, error) {
	if p.kind == "int" {
		list := []json.RawMessage{raw}
		if p.many {
			var several []json.RawMessage
			if json.Unmarshal(raw, &several) == nil {
				list = several
			}
		}
		var out []string
		for _, one := range list {
			var n float64
			if err := json.Unmarshal(one, &n); err != nil || n != math.Trunc(n) || n > math.MaxInt32 || n < 0 {
				return nil, errors.New("must be a whole number")
			}
			if least, ok := p.min.(float64); ok && n < least {
				return nil, fmt.Errorf("must be at least %v", least)
			}
			if most, ok := p.max.(float64); ok && n > most {
				return nil, fmt.Errorf("must be at most %v", most)
			}
			out = append(out, strconv.Itoa(int(n)))
		}
		if len(out) == 0 {
			return nil, errors.New("must be a whole number")
		}
		return out, nil
	}
	values, err := p.texts(raw)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(values))
	for _, s := range values {
		if s == "" && p.kind != mcpKindRaw || strings.ContainsRune(s, 0) {
			return nil, errors.New("must not be empty")
		}
		switch p.kind {
		case mcpKindPath, mcpKindAnyPath:
			abs, err := mcpPathArg(s)
			if err != nil {
				return nil, err
			}
			if p.kind == mcpKindPath && mcpIsDevice(abs) {
				return nil, fmt.Errorf("%s is a drive or a device; give a file, folder or share", abs)
			}
			s = abs
		case mcpKindWord:
			if s, err = mcpGroupWordValue(s); err != nil {
				return nil, err
			}
		case mcpKindHostPort:
			if _, err = mcpGroupWordValue(s); err != nil {
				return nil, err
			}
			if _, err = netdiag.ParseHostPort(s); err != nil {
				return nil, err
			}
		case mcpKindDrive:
			letter := strings.TrimRight(s, `\/`)
			letter = strings.TrimSuffix(letter, ":")
			if !isASCIILetter(letter) {
				return nil, fmt.Errorf("%q is not a drive letter such as E:", s)
			}
			s = strings.ToUpper(letter) + ":"
		case "enum":
			if !slices.Contains(p.values, s) {
				return nil, fmt.Errorf("must be one of %s", strings.Join(p.values, ", "))
			}
		}
		out = append(out, s)
	}
	return out, nil
}

// line spells the command: the verb, the positional words in the order of the table, the options, `nohist` for a
// read and what stands after `--`.
func (v *mcpGroupVerb) line(args map[string]json.RawMessage) ([]string, error) {
	verb := v.verb
	if verb == "" {
		verb = strings.ReplaceAll(v.command, ".", " ")
	}
	line := strings.Fields(verb)
	var tail []string
	for _, p := range v.params {
		raw, ok := args[p.name]
		if !ok {
			if p.required {
				return nil, mcpGroupRefusalError("%s is required", p.name)
			}
			continue
		}
		if p.kind == "bool" {
			var on bool
			if err := json.Unmarshal(raw, &on); err != nil {
				return nil, mcpGroupRefusalError("%s: must be true or false", p.name)
			}
			if on {
				line = append(line, p.spelling)
			}
			continue
		}
		words, err := p.words(raw)
		if err != nil {
			return nil, mcpGroupRefusalError("%s: %v", p.name, err)
		}
		switch {
		case p.tail:
			tail = append(tail, words...)
		case p.pos:
			line = append(line, words...)
		case strings.HasPrefix(p.spelling, "-") && !p.spaced:
			for _, w := range words {
				line = append(line, p.spelling+"="+w)
			}
		default: // a keyword, or an option that takes no `=`, and its value as two words
			for _, w := range words {
				if p.kind != mcpKindPath && p.kind != mcpKindAnyPath {
					if _, err := mcpGroupWordValue(w); err != nil {
						return nil, mcpGroupRefusalError("%s: %v", p.name, err)
					}
				}
				line = append(line, p.spelling, w)
			}
		}
	}
	if v.readOnly {
		line = append(line, "nohist")
	}
	if tail != nil {
		line = append(append(line, "--"), tail...)
	}
	return line, nil
}

// plan checks one call and spells its command. `task register` runs a program later, so it passes the owner's
// policy of run_program first and registers the program that policy approved.
func (g *mcpGroup) plan(a map[string]json.RawMessage) (mcpGroupPlan, error) {
	var none mcpGroupPlan
	action := mcpGroupString(a["action"])
	if action == "" {
		return none, mcpGroupRefusalError("action is required; actions: %s", strings.Join(g.actionNames(), ", "))
	}
	verb := g.find(action)
	if verb == nil {
		return none, g.unknownAction(action)
	}
	raw, err := mcpGroupArgsObject(a["args"])
	if err != nil {
		return none, err
	}
	args, err := verb.named(g.name, raw)
	if err != nil {
		return none, err
	}
	line, err := verb.line(args)
	if err != nil {
		return none, err
	}
	if verb.command == "task.register" {
		sep := slices.Index(line, "--")
		if sep < 0 || sep+1 >= len(line) {
			return none, mcpGroupRefusalError("program is required")
		}
		req := mcpProgramRequest{Program: line[sep+1], Args: slices.Clone(line[sep+2:])}
		if in, ok := args["start-in"]; ok {
			if abs, err := mcpPathArg(mcpGroupString(in)); err == nil {
				req.Cwd = abs
			}
		}
		decision, err := evaluateMCPProgramRequest(req)
		if err != nil {
			return none, err
		}
		line[sep+1] = decision.Program
	}
	return mcpGroupPlan{verb: verb, line: line}, nil
}

// groupLine is commandLine of a grouped function and of the one a grouped call runs through.
func (t mcpTool) groupLine(a map[string]json.RawMessage) ([]string, func(), error) {
	if t.prebuilt != nil {
		return slices.Clone(t.prebuilt), func() {}, nil
	}
	p, err := t.group.plan(a)
	return p.line, func() {}, err
}

// mcpGroupAnswer is the envelope of an answer the server gives itself.
func mcpGroupAnswer(command string, verdict Verdict, code int, reason, message string, data map[string]interface{}) map[string]interface{} {
	now := time.Now().UTC()
	status, reason := machineStatusAndReason(verdict, code, "", reason, false)
	return mcpAnswerResult(machineAnswer{
		SchemaVersion: SchemaVersion,
		Command:       command,
		Status:        status,
		Verdict:       string(verdict),
		ExitCode:      code,
		Reason:        reason,
		Message:       message,
		StartedAt:     now.Format(time.RFC3339Nano),
		FinishedAt:    now.Format(time.RFC3339Nano),
		Next:          deriveDefaultNext(verdict, code, reason, message, nil),
		Data:          data,
	})
}

// callGroupTool answers one call of a grouped function.
func (s *mcpServer) callGroupTool(c *mcpCall, t mcpTool, a map[string]json.RawMessage, wantAnswerOnce bool) (map[string]interface{}, error) {
	g := t.group
	refused := func(err error) (map[string]interface{}, error) {
		return mcpGroupAnswer(t.name, VerdictNotProven, failureExitCode(err), jsonRefusalReason(err), err.Error(), map[string]interface{}{"tool": t.name}), nil
	}
	if strings.EqualFold(mcpGroupString(a["action"]), mcpGroupHelpWord) {
		data, err := g.helpData(a["args"])
		if err != nil {
			return refused(err)
		}
		return mcpGroupAnswer("mcp help", VerdictDone, 0, "", "", data), nil
	}
	plan, err := g.plan(a)
	if err != nil {
		return refused(err)
	}
	run := mcpTool{
		mcpFunc:     mcpFunc{name: t.name + "." + plan.verb.name, command: mcpGroupRunCommand},
		inputSchema: map[string]interface{}{"type": "object", "properties": map[string]interface{}{}},
		prebuilt:    plan.line,
	}
	return s.callWithAnswerOnce(c, run, map[string]json.RawMessage{}, wantAnswerOnce)
}

// helpData answers the action `help`: every action in one line, or the arguments of the one asked.
func (g *mcpGroup) helpData(raw json.RawMessage) (map[string]interface{}, error) {
	args, err := mcpGroupArgsObject(raw)
	if err != nil {
		return nil, err
	}
	for name := range args {
		if name != "action" {
			return nil, mcpGroupRefusalError("unknown argument %q of %s help; arguments: action", name, g.name)
		}
	}
	summary := func(v *mcpGroupVerb) string {
		if v.help.Short != "" {
			return v.help.Short
		}
		return v.help.Summary
	}
	asked := mcpGroupString(args["action"])
	if asked == "" {
		list := make([]map[string]interface{}, 0, len(g.actions))
		for i := range g.actions {
			v := &g.actions[i]
			list = append(list, map[string]interface{}{"action": v.name, "summary": summary(v), "readOnly": v.readOnly})
		}
		return map[string]interface{}{"tool": g.name, "actions": list,
			"hint": `{"action":"help","args":{"action":name}} lists the arguments of one action`}, nil
	}
	v := g.find(asked)
	if v == nil {
		return nil, g.unknownAction(asked)
	}
	list := make([]map[string]interface{}, 0, len(v.params))
	for _, p := range v.params {
		kind := map[string]string{"bool": "boolean", "int": "integer"}[p.kind]
		if kind == "" {
			kind = "string"
		}
		if p.many {
			kind = "array of " + kind
		}
		row := map[string]interface{}{"name": p.name, "type": kind, "required": p.required,
			"description": mcpConsoleHint.ReplaceAllString(p.text, "")}
		switch p.kind {
		case "enum":
			row["values"] = p.values
		case "duration":
			row["format"] = "duration, such as 500ms, 30s, 5m"
		case "size":
			row["format"] = "size, such as 500, 10KB, 1GB"
		case mcpKindPath, mcpKindAnyPath:
			row["format"] = "path; a relative one starts at the server's working folder"
		}
		if least, ok := p.min.(float64); ok && p.kind == "int" {
			row["minimum"] = least
		}
		if most, ok := p.max.(float64); ok && p.kind == "int" {
			row["maximum"] = most
		}
		list = append(list, row)
	}
	return map[string]interface{}{"tool": g.name, "action": v.name, "command": v.help.Name, "summary": v.help.Summary,
		"readOnly": v.readOnly, "arguments": list,
		"example": map[string]interface{}{"action": v.name, "args": json.RawMessage(v.example)}}, nil
}
