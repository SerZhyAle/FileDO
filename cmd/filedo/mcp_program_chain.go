//go:build windows

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"filedo/supervise"
)

// Shell-free multi-step MCP tool `run_chain` (FILEDO-1968, child 4/6 of FILEDO-1920).
//
// Links FileDO MCP tools (`kind: "filedo"`) and policy-gated external programs (`kind: "program"`)
// sequentially without spawning any shell interpreter:
// - Omitted from tools/list while HKLM\Software\FileDO\McpPrograms Mode is disabled.
// - Always recognized in tools/call so disabled calls return switch-off (exit 12).
// - Validates every step and policy-checks every "program" step via FILEDO-1965 before step 1 begins.
// - Passes data between steps via stdinFrom or discrete typed argv/argument refs (never re-split).
// - Stops cleanly on the first failing step without starting subsequent steps.
// - Caps returned per-step stdout/stderr at 64 KiB and writes masked audit history for the chain
//   and every external program step (even with `filedo mcp nohist`).

const (
	mcpProgramChainToolName = "run_chain"
	mcpProgramChainCommand  = "run-chain"

	mcpChainMaxSteps          = 16
	mcpChainMaxStepIDChars    = 64
	mcpChainMaxOutputBytes    = supervise.MaxOutputChunkBytes
	mcpChainMaxJSONParseBytes = 2 * 1024 * 1024
)

func mcpProgramChainTool() mcpTool {
	refSchema := map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"from":   map[string]interface{}{"type": "string", "description": "prev.stdout|stderr|json or step:<id>.stdout|stderr|json."},
			"path":   map[string]interface{}{"type": "string", "description": "Dot-separated path into .json output."},
			"prefix": map[string]interface{}{"type": "string", "description": "Text prepended to the resolved value."},
			"suffix": map[string]interface{}{"type": "string", "description": "Text appended to the resolved value."},
			"trim":   map[string]interface{}{"type": "boolean", "description": "Trim surrounding whitespace (default trims trailing CR/LF only)."},
		},
		"required":             []string{"from"},
		"additionalProperties": false,
	}
	stepSchema := map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"id":             map[string]interface{}{"type": "string", "description": "Optional unique step identifier."},
			"name":           map[string]interface{}{"type": "string", "description": "Alias for id when id is omitted."},
			"kind":           map[string]interface{}{"type": "string", "enum": []string{"filedo", "program"}, "description": "Step kind."},
			"tool":           map[string]interface{}{"type": "string", "description": "FileDO MCP tool name (kind: filedo)."},
			"arguments":      map[string]interface{}{"type": "object", "description": "Tool arguments; may contain {$ref, path, prefix, suffix, trim} objects (kind: filedo)."},
			"program":        map[string]interface{}{"type": "string", "description": "Program name or full path (kind: program)."},
			"args":           map[string]interface{}{"type": "array", "items": map[string]interface{}{"oneOf": []interface{}{map[string]interface{}{"type": "string"}, refSchema}}, "description": "Discrete argv elements: literal strings or typed ref objects (no shell)."},
			"cwd":            map[string]interface{}{"type": "string", "description": "Working folder (absolute path; defaults to chain cwd)."},
			"writePaths":     map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}, "description": mcpWritePathsDesc},
			"stdin":          map[string]interface{}{"type": "string", "description": "Literal standard input text (mutually exclusive with stdinFrom)."},
			"stdinFrom":      map[string]interface{}{"type": "string", "description": "prev.stdout|stderr|json or step:<id>.stdout|stderr|json."},
			"env":            map[string]interface{}{"type": "object", "additionalProperties": map[string]interface{}{"type": "string"}, "description": "Non-secret environment variables."},
			"secretEnv":      map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}, "description": "Host env var names to pass through (masked in history)."},
			"timeout":        map[string]interface{}{"type": "string", "description": "Wall-clock timeout (e.g. 30s, 2m)."},
			"silenceTimeout": map[string]interface{}{"type": "string", "description": "Silence timeout (e.g. 15s)."},
		},
		"required":             []string{"kind"},
		"additionalProperties": false,
	}
	return mcpTool{
		mcpFunc: mcpFunc{
			name:  mcpProgramChainToolName,
			title: "Run chain",
			description: "Run a shell-free sequence of FileDO MCP tools and policy-gated external programs when enabled by the owner. " +
				"Validates and policy-checks all steps before step 1, passes stdout/stderr/json via stdinFrom or discrete typed args, " +
				"and stops on the first failure with 64 KiB capped outputs.",
		},
		inputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"steps":      map[string]interface{}{"type": "array", "items": stepSchema, "minItems": 1, "maxItems": mcpChainMaxSteps, "description": "Ordered steps to execute."},
				"cwd":        map[string]interface{}{"type": "string", "description": "Default absolute working folder for program steps."},
				"writePaths": map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}, "description": mcpWritePathsDesc},
				"host":       map[string]interface{}{"type": "string", "description": mcpHostParamText},
				"timeout":    map[string]interface{}{"type": "string", "description": "Overall wall-clock timeout for the chain."},
			},
			"required":             []string{"steps"},
			"additionalProperties": false,
		},
	}
}

type mcpChainCallArgs struct {
	Steps      []mcpChainRawStep
	Cwd        string
	WritePaths []string
	Timeout    string
}

type mcpChainRawStep struct {
	ID             string
	Name           string
	Kind           string
	Tool           string
	Arguments      json.RawMessage
	Program        string
	Args           []mcpChainArgItem
	Cwd            string
	WritePaths     []string
	Stdin          string
	HasStdin       bool
	StdinFrom      string
	Env            map[string]string
	SecretEnv      []string
	Timeout        string
	SilenceTimeout string

	hasFileDoFields  []string
	hasProgramFields []string
}

type mcpChainValueRef struct {
	From   string
	Path   string
	Prefix string
	Suffix string
	Trim   *bool
}

type mcpChainParsedRef struct {
	UsePrev bool
	StepID  string
	Field   string // "stdout", "stderr", "json"
	Raw     string
}

type mcpChainArgItem struct {
	IsRef   bool
	Literal string
	Ref     mcpChainValueRef
}

type mcpChainStepPlan struct {
	index        int
	stepNum      int
	id           string
	kind         string
	raw          mcpChainRawStep
	tool         mcpTool
	hasArgRef    bool
	parsedArgs   map[string]json.RawMessage
	stdinRef     *mcpChainParsedRef
	argRefs      map[int]mcpChainParsedRef
	decision     mcpProgramDecision
	childEnv     []string
	secretValues []string
}

type mcpChainStepOutput struct {
	id         string
	kind       string
	stdoutText string // populated for filedo steps or cached small reads
	stderrText string
	stdoutPath string // populated for program steps
	stderrPath string
	jsonBytes  []byte
	hasJSON    bool
}

func isValidMCPChainStepID(id string) bool {
	if id == "" || len(id) > mcpChainMaxStepIDChars {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		ok := (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' || c == '-' || c == '.'
		if !ok {
			return false
		}
	}
	return true
}

func parseMCPChainRef(raw string) (mcpChainParsedRef, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return mcpChainParsedRef{}, fmt.Errorf("reference must not be empty")
	}
	var p mcpChainParsedRef
	p.Raw = s
	if strings.HasPrefix(s, "prev.") {
		p.UsePrev = true
		p.Field = strings.TrimPrefix(s, "prev.")
	} else if strings.HasPrefix(s, "step:") {
		rest := strings.TrimPrefix(s, "step:")
		dot := strings.IndexByte(rest, '.')
		if dot <= 0 || dot == len(rest)-1 {
			return mcpChainParsedRef{}, fmt.Errorf("invalid step reference %q (expected step:<id>.stdout|stderr|json)", raw)
		}
		p.StepID = rest[:dot]
		p.Field = rest[dot+1:]
		if !isValidMCPChainStepID(p.StepID) {
			return mcpChainParsedRef{}, fmt.Errorf("invalid step id %q in reference %q", p.StepID, raw)
		}
	} else {
		return mcpChainParsedRef{}, fmt.Errorf("invalid reference %q (expected prev.<field> or step:<id>.<field>)", raw)
	}
	switch p.Field {
	case "stdout", "stderr", "json":
	default:
		return mcpChainParsedRef{}, fmt.Errorf("invalid reference field %q in %q (expected stdout, stderr, or json)", p.Field, raw)
	}
	return p, nil
}

func parseMCPChainArgItem(raw json.RawMessage) (mcpChainArgItem, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return mcpChainArgItem{}, fmt.Errorf("%w: empty args element", errMcpUnknownArgument)
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return mcpChainArgItem{}, fmt.Errorf("%w: invalid string arg: %v", errMcpUnknownArgument, err)
		}
		return mcpChainArgItem{Literal: s}, nil
	}
	if trimmed[0] == '{' {
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(trimmed, &obj); err != nil {
			return mcpChainArgItem{}, fmt.Errorf("%w: invalid arg ref object: %v", errMcpUnknownArgument, err)
		}
		for k := range obj {
			switch k {
			case "from", "path", "prefix", "suffix", "trim":
			default:
				return mcpChainArgItem{}, fmt.Errorf("%w: unknown arg ref property %q", errMcpUnknownArgument, k)
			}
		}
		rawFrom, ok := obj["from"]
		if !ok {
			return mcpChainArgItem{}, fmt.Errorf("%w: arg ref object requires \"from\"", errMcpUnknownArgument)
		}
		var ref mcpChainValueRef
		if err := json.Unmarshal(rawFrom, &ref.From); err != nil {
			return mcpChainArgItem{}, fmt.Errorf("%w: arg ref \"from\" must be a string", errMcpUnknownArgument)
		}
		if v, ok := obj["path"]; ok {
			if err := json.Unmarshal(v, &ref.Path); err != nil {
				return mcpChainArgItem{}, fmt.Errorf("%w: arg ref \"path\" must be a string", errMcpUnknownArgument)
			}
		}
		if v, ok := obj["prefix"]; ok {
			if err := json.Unmarshal(v, &ref.Prefix); err != nil {
				return mcpChainArgItem{}, fmt.Errorf("%w: arg ref \"prefix\" must be a string", errMcpUnknownArgument)
			}
		}
		if v, ok := obj["suffix"]; ok {
			if err := json.Unmarshal(v, &ref.Suffix); err != nil {
				return mcpChainArgItem{}, fmt.Errorf("%w: arg ref \"suffix\" must be a string", errMcpUnknownArgument)
			}
		}
		if v, ok := obj["trim"]; ok {
			var b bool
			if err := json.Unmarshal(v, &b); err != nil {
				return mcpChainArgItem{}, fmt.Errorf("%w: arg ref \"trim\" must be a boolean", errMcpUnknownArgument)
			}
			ref.Trim = &b
		}
		return mcpChainArgItem{IsRef: true, Ref: ref}, nil
	}
	return mcpChainArgItem{}, fmt.Errorf("%w: args elements must be strings or ref objects", errMcpUnknownArgument)
}

func parseMCPChainCallArgs(arguments map[string]json.RawMessage) (mcpChainCallArgs, error) {
	var parsed mcpChainCallArgs
	for k := range arguments {
		switch k {
		case "steps", "cwd", "writePaths", "timeout":
		default:
			return parsed, fmt.Errorf("%w %q of %s", errMcpUnknownArgument, k, mcpProgramChainToolName)
		}
	}
	rawSteps, ok := arguments["steps"]
	if !ok {
		return parsed, fmt.Errorf("%w: steps must be a list of step objects", errMcpUnknownArgument)
	}
	var rawStepList []json.RawMessage
	if err := json.Unmarshal(rawSteps, &rawStepList); err != nil {
		return parsed, fmt.Errorf("%w: steps must be a list of step objects", errMcpUnknownArgument)
	}
	if raw, ok := arguments["cwd"]; ok {
		if err := json.Unmarshal(raw, &parsed.Cwd); err != nil {
			return parsed, fmt.Errorf("%w: cwd must be a string", errMcpUnknownArgument)
		}
	}
	if raw, ok := arguments["writePaths"]; ok {
		if err := json.Unmarshal(raw, &parsed.WritePaths); err != nil {
			return parsed, fmt.Errorf("%w: writePaths must be a list of strings", errMcpUnknownArgument)
		}
	}
	if raw, ok := arguments["timeout"]; ok {
		if err := json.Unmarshal(raw, &parsed.Timeout); err != nil {
			return parsed, fmt.Errorf("%w: timeout must be a duration string", errMcpUnknownArgument)
		}
	}

	parsed.Steps = make([]mcpChainRawStep, 0, len(rawStepList))
	for i, rawStep := range rawStepList {
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(rawStep, &obj); err != nil {
			return parsed, fmt.Errorf("%w: step %d must be an object", errMcpUnknownArgument, i+1)
		}
		var step mcpChainRawStep
		for k, v := range obj {
			switch k {
			case "id":
				if err := json.Unmarshal(v, &step.ID); err != nil {
					return parsed, fmt.Errorf("%w: step %d id must be a string", errMcpUnknownArgument, i+1)
				}
			case "name":
				if err := json.Unmarshal(v, &step.Name); err != nil {
					return parsed, fmt.Errorf("%w: step %d name must be a string", errMcpUnknownArgument, i+1)
				}
			case "kind":
				if err := json.Unmarshal(v, &step.Kind); err != nil {
					return parsed, fmt.Errorf("%w: step %d kind must be a string", errMcpUnknownArgument, i+1)
				}
			case "tool":
				step.hasFileDoFields = append(step.hasFileDoFields, k)
				if err := json.Unmarshal(v, &step.Tool); err != nil {
					return parsed, fmt.Errorf("%w: step %d tool must be a string", errMcpUnknownArgument, i+1)
				}
			case "arguments":
				step.hasFileDoFields = append(step.hasFileDoFields, k)
				trimmed := bytes.TrimSpace(v)
				if len(trimmed) == 0 || trimmed[0] != '{' {
					return parsed, fmt.Errorf("%w: step %d arguments must be an object", errMcpUnknownArgument, i+1)
				}
				step.Arguments = slices.Clone(trimmed)
			case "program":
				step.hasProgramFields = append(step.hasProgramFields, k)
				if err := json.Unmarshal(v, &step.Program); err != nil {
					return parsed, fmt.Errorf("%w: step %d program must be a string", errMcpUnknownArgument, i+1)
				}
			case "args":
				step.hasProgramFields = append(step.hasProgramFields, k)
				var rawArgs []json.RawMessage
				if err := json.Unmarshal(v, &rawArgs); err != nil {
					return parsed, fmt.Errorf("%w: step %d args must be a list of strings or ref objects", errMcpUnknownArgument, i+1)
				}
				step.Args = make([]mcpChainArgItem, 0, len(rawArgs))
				for j, rawItem := range rawArgs {
					item, err := parseMCPChainArgItem(rawItem)
					if err != nil {
						return parsed, fmt.Errorf("%w: step %d args[%d]: %v", errMcpUnknownArgument, i+1, j, err)
					}
					step.Args = append(step.Args, item)
				}
			case "cwd":
				step.hasProgramFields = append(step.hasProgramFields, k)
				if err := json.Unmarshal(v, &step.Cwd); err != nil {
					return parsed, fmt.Errorf("%w: step %d cwd must be a string", errMcpUnknownArgument, i+1)
				}
			case "writePaths":
				step.hasProgramFields = append(step.hasProgramFields, k)
				if err := json.Unmarshal(v, &step.WritePaths); err != nil {
					return parsed, fmt.Errorf("%w: step %d writePaths must be a list of strings", errMcpUnknownArgument, i+1)
				}
			case "stdin":
				step.hasProgramFields = append(step.hasProgramFields, k)
				step.HasStdin = true
				if err := json.Unmarshal(v, &step.Stdin); err != nil {
					return parsed, fmt.Errorf("%w: step %d stdin must be a string", errMcpUnknownArgument, i+1)
				}
			case "stdinFrom":
				step.hasProgramFields = append(step.hasProgramFields, k)
				if err := json.Unmarshal(v, &step.StdinFrom); err != nil {
					return parsed, fmt.Errorf("%w: step %d stdinFrom must be a string", errMcpUnknownArgument, i+1)
				}
			case "env":
				step.hasProgramFields = append(step.hasProgramFields, k)
				if err := json.Unmarshal(v, &step.Env); err != nil {
					return parsed, fmt.Errorf("%w: step %d env must be an object mapping strings to strings", errMcpUnknownArgument, i+1)
				}
			case "secretEnv":
				step.hasProgramFields = append(step.hasProgramFields, k)
				if err := json.Unmarshal(v, &step.SecretEnv); err != nil {
					return parsed, fmt.Errorf("%w: step %d secretEnv must be a list of variable names", errMcpUnknownArgument, i+1)
				}
			case "timeout":
				step.hasProgramFields = append(step.hasProgramFields, k)
				if err := json.Unmarshal(v, &step.Timeout); err != nil {
					return parsed, fmt.Errorf("%w: step %d timeout must be a duration string", errMcpUnknownArgument, i+1)
				}
			case "silenceTimeout":
				step.hasProgramFields = append(step.hasProgramFields, k)
				if err := json.Unmarshal(v, &step.SilenceTimeout); err != nil {
					return parsed, fmt.Errorf("%w: step %d silenceTimeout must be a duration string", errMcpUnknownArgument, i+1)
				}
			default:
				return parsed, fmt.Errorf("%w: step %d unknown property %q", errMcpUnknownArgument, i+1, k)
			}
		}
		sort.Strings(step.hasFileDoFields)
		sort.Strings(step.hasProgramFields)
		parsed.Steps = append(parsed.Steps, step)
	}
	return parsed, nil
}

func isMCPChainableTool(name string) bool {
	switch name {
	case mcpProgramChainToolName, mcpProgramToolName, mcpScriptToolName, mcpBackgroundRunToolName, mcpSessionToolName:
		return false
	default:
		// A grouped function is no step: the chain's write-path and remote guards do not know its actions.
		return !isMCPGroupTool(name)
	}
}

func mcpChainStepLabel(stepNum int, id string) string {
	if id != "" {
		return fmt.Sprintf("step %d (%s)", stepNum, id)
	}
	return fmt.Sprintf("step %d", stepNum)
}

func mcpChainStepRefusal(stepNum int, id string, code int, reason string, err error) error {
	return &jsonRefusalError{
		code:   code,
		reason: reason,
		err:    fmt.Errorf("%s: %w", mcpChainStepLabel(stepNum, id), err),
	}
}

func validateMCPChainRefTarget(ref mcpChainParsedRef, stepIdx int, seenIDs map[string]int) error {
	if ref.UsePrev {
		if stepIdx == 0 {
			return fmt.Errorf("reference %q cannot be used in step 1", ref.Raw)
		}
		return nil
	}
	targetIdx, ok := seenIDs[strings.ToLower(ref.StepID)]
	if !ok || targetIdx >= stepIdx {
		return fmt.Errorf("reference %q must refer to an earlier step", ref.Raw)
	}
	return nil
}

func validateMCPChainValueRef(ref mcpChainValueRef, stepIdx int, seenIDs map[string]int) (mcpChainParsedRef, error) {
	parsed, err := parseMCPChainRef(ref.From)
	if err != nil {
		return parsed, err
	}
	if err := validateMCPChainRefTarget(parsed, stepIdx, seenIDs); err != nil {
		return parsed, err
	}
	if ref.Path != "" && parsed.Field != "json" {
		return parsed, fmt.Errorf("reference %q cannot use \"path\" unless field is .json", ref.From)
	}
	return parsed, nil
}

func parseMCPDollarRefObject(obj map[string]json.RawMessage) (mcpChainValueRef, bool, error) {
	rawRef, hasRef := obj["$ref"]
	if !hasRef {
		return mcpChainValueRef{}, false, nil
	}
	var ref mcpChainValueRef
	for k := range obj {
		switch k {
		case "$ref", "path", "prefix", "suffix", "trim":
		default:
			return ref, true, fmt.Errorf("unknown $ref property %q", k)
		}
	}
	if err := json.Unmarshal(rawRef, &ref.From); err != nil {
		return ref, true, fmt.Errorf("$ref must be a string")
	}
	if v, ok := obj["path"]; ok {
		if err := json.Unmarshal(v, &ref.Path); err != nil {
			return ref, true, fmt.Errorf("$ref \"path\" must be a string")
		}
	}
	if v, ok := obj["prefix"]; ok {
		if err := json.Unmarshal(v, &ref.Prefix); err != nil {
			return ref, true, fmt.Errorf("$ref \"prefix\" must be a string")
		}
	}
	if v, ok := obj["suffix"]; ok {
		if err := json.Unmarshal(v, &ref.Suffix); err != nil {
			return ref, true, fmt.Errorf("$ref \"suffix\" must be a string")
		}
	}
	if v, ok := obj["trim"]; ok {
		var b bool
		if err := json.Unmarshal(v, &b); err != nil {
			return ref, true, fmt.Errorf("$ref \"trim\" must be a boolean")
		}
		ref.Trim = &b
	}
	return ref, true, nil
}

func validateMCPDollarRefs(raw json.RawMessage, stepIdx int, seenIDs map[string]int) (bool, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return false, nil
	}
	switch trimmed[0] {
	case '{':
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(trimmed, &obj); err != nil {
			return false, err
		}
		ref, isRef, err := parseMCPDollarRefObject(obj)
		if isRef {
			if err != nil {
				return true, err
			}
			_, err = validateMCPChainValueRef(ref, stepIdx, seenIDs)
			return true, err
		}
		found := false
		for _, v := range obj {
			has, err := validateMCPDollarRefs(v, stepIdx, seenIDs)
			if err != nil {
				return true, err
			}
			if has {
				found = true
			}
		}
		return found, nil
	case '[':
		var arr []json.RawMessage
		if err := json.Unmarshal(trimmed, &arr); err != nil {
			return false, err
		}
		found := false
		for _, elem := range arr {
			has, err := validateMCPDollarRefs(elem, stepIdx, seenIDs)
			if err != nil {
				return true, err
			}
			if has {
				found = true
			}
		}
		return found, nil
	default:
		return false, nil
	}
}

func resolveMCPDollarRefs(raw json.RawMessage, stepIdx int, outputs []mcpChainStepOutput, byID map[string]int) (json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return trimmed, nil
	}
	switch trimmed[0] {
	case '{':
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(trimmed, &obj); err != nil {
			return nil, err
		}
		ref, isRef, err := parseMCPDollarRefObject(obj)
		if isRef {
			if err != nil {
				return nil, err
			}
			val, err := resolveMCPChainValueRef(ref, stepIdx, outputs, byID, true)
			if err != nil {
				return nil, err
			}
			return json.Marshal(val)
		}
		out := make(map[string]json.RawMessage, len(obj))
		for k, v := range obj {
			rv, err := resolveMCPDollarRefs(v, stepIdx, outputs, byID)
			if err != nil {
				return nil, err
			}
			out[k] = rv
		}
		return json.Marshal(out)
	case '[':
		var arr []json.RawMessage
		if err := json.Unmarshal(trimmed, &arr); err != nil {
			return nil, err
		}
		out := make([]json.RawMessage, len(arr))
		for i, elem := range arr {
			rv, err := resolveMCPDollarRefs(elem, stepIdx, outputs, byID)
			if err != nil {
				return nil, err
			}
			out[i] = rv
		}
		return json.Marshal(out)
	default:
		return trimmed, nil
	}
}

func lookupMCPChainStepOutput(ref mcpChainParsedRef, currentIdx int, outputs []mcpChainStepOutput, byID map[string]int) (mcpChainStepOutput, error) {
	idx := -1
	if ref.UsePrev {
		idx = currentIdx - 1
	} else {
		var ok bool
		idx, ok = byID[strings.ToLower(ref.StepID)]
		if !ok {
			return mcpChainStepOutput{}, fmt.Errorf("reference %q: unknown step %q", ref.Raw, ref.StepID)
		}
	}
	if idx < 0 || idx >= currentIdx || idx >= len(outputs) {
		return mcpChainStepOutput{}, fmt.Errorf("reference %q: step has not run", ref.Raw)
	}
	return outputs[idx], nil
}

func readFileCapped(path string, maxBytes int64) ([]byte, error) {
	if path == "" {
		return nil, nil
	}
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if info.Size() > maxBytes {
		return nil, fmt.Errorf("output size (%d bytes) exceeds reference cap (%d bytes)", info.Size(), maxBytes)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("output exceeds reference cap (%d bytes)", maxBytes)
	}
	return data, nil
}

func readMCPChainOutputBytes(out mcpChainStepOutput, field string, maxBytes int64) ([]byte, error) {
	switch field {
	case "stdout":
		if out.kind == "program" {
			return readFileCapped(out.stdoutPath, maxBytes)
		}
		if int64(len(out.stdoutText)) > maxBytes {
			return nil, fmt.Errorf("step output exceeds reference cap (%d bytes)", maxBytes)
		}
		return []byte(out.stdoutText), nil
	case "stderr":
		if out.kind == "program" {
			return readFileCapped(out.stderrPath, maxBytes)
		}
		if int64(len(out.stderrText)) > maxBytes {
			return nil, fmt.Errorf("step error output exceeds reference cap (%d bytes)", maxBytes)
		}
		return []byte(out.stderrText), nil
	case "json":
		if out.hasJSON {
			if int64(len(out.jsonBytes)) > maxBytes {
				return nil, fmt.Errorf("step JSON output exceeds reference cap (%d bytes)", maxBytes)
			}
			return out.jsonBytes, nil
		}
		if out.kind == "program" {
			return readFileCapped(out.stdoutPath, maxBytes)
		}
		if int64(len(out.stdoutText)) > maxBytes {
			return nil, fmt.Errorf("step JSON output exceeds reference cap (%d bytes)", maxBytes)
		}
		return []byte(out.stdoutText), nil
	default:
		return nil, fmt.Errorf("unsupported reference field %q", field)
	}
}

func decodeMCPChainJSON(data []byte, refRaw string) (interface{}, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("reference %q: output is empty, not valid JSON", refRaw)
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	var val interface{}
	if err := dec.Decode(&val); err != nil {
		return nil, fmt.Errorf("reference %q: output is not valid JSON: %v", refRaw, err)
	}
	var trailing interface{}
	if err := dec.Decode(&trailing); err != io.EOF {
		return nil, fmt.Errorf("reference %q: output contains trailing non-JSON data", refRaw)
	}
	return val, nil
}

func resolveChainJSONPath(val interface{}, path, refRaw string) (interface{}, error) {
	p := strings.TrimSpace(path)
	p = strings.TrimPrefix(p, "$.")
	if p == "" || p == "$" {
		return val, nil
	}
	cur := val
	for _, seg := range strings.Split(p, ".") {
		if seg == "" {
			return nil, fmt.Errorf("reference %q: invalid empty segment in path %q", refRaw, path)
		}
		switch node := cur.(type) {
		case map[string]interface{}:
			next, ok := node[seg]
			if !ok {
				return nil, fmt.Errorf("reference %q: path %q missing key %q", refRaw, path, seg)
			}
			cur = next
		case []interface{}:
			idx, err := strconv.Atoi(seg)
			if err != nil || idx < 0 || idx >= len(node) {
				return nil, fmt.Errorf("reference %q: path %q index %q out of range", refRaw, path, seg)
			}
			cur = node[idx]
		default:
			return nil, fmt.Errorf("reference %q: path %q cannot traverse %q", refRaw, path, seg)
		}
	}
	if cur == nil {
		return nil, fmt.Errorf("reference %q: path %q resolved to null", refRaw, path)
	}
	return cur, nil
}

func formatChainJSONScalar(val interface{}) (string, error) {
	switch v := val.(type) {
	case string:
		return v, nil
	case json.Number:
		return v.String(), nil
	case bool:
		return strconv.FormatBool(v), nil
	default:
		b, err := json.Marshal(v)
		if err != nil {
			return "", err
		}
		return string(b), nil
	}
}

func resolveMCPChainValueRef(ref mcpChainValueRef, currentIdx int, outputs []mcpChainStepOutput, byID map[string]int, applyTrim bool) (string, error) {
	parsed, err := parseMCPChainRef(ref.From)
	if err != nil {
		return "", err
	}
	out, err := lookupMCPChainStepOutput(parsed, currentIdx, outputs, byID)
	if err != nil {
		return "", err
	}
	rawBytes, err := readMCPChainOutputBytes(out, parsed.Field, mcpChainMaxJSONParseBytes)
	if err != nil {
		return "", fmt.Errorf("reference %q: %v", ref.From, err)
	}
	var val string
	if parsed.Field == "json" {
		decoded, err := decodeMCPChainJSON(rawBytes, ref.From)
		if err != nil {
			return "", err
		}
		if ref.Path != "" {
			decoded, err = resolveChainJSONPath(decoded, ref.Path, ref.From)
			if err != nil {
				return "", err
			}
		}
		val, err = formatChainJSONScalar(decoded)
		if err != nil {
			return "", err
		}
	} else {
		val = string(rawBytes)
	}
	if applyTrim {
		if ref.Trim == nil {
			val = strings.TrimRight(val, "\r\n")
		} else if *ref.Trim {
			val = strings.TrimSpace(val)
		}
	}
	return ref.Prefix + val + ref.Suffix, nil
}

func validateMCPChainCwd(cwd string) error {
	if cwd == "" {
		return nil
	}
	if !utf8.ValidString(cwd) || utf8.RuneCountInString(cwd) > mcpProgramMaxPathChars {
		return mcpProgramRefusal(10, reasonBadArgument, "cwd must be valid UTF-8 of at most %d characters", mcpProgramMaxPathChars)
	}
	if strings.ContainsRune(cwd, 0) {
		return mcpProgramRefusal(10, reasonBadArgument, "cwd contains a NUL byte")
	}
	if strings.ContainsFunc(cwd, unicode.IsControl) {
		return mcpProgramRefusal(10, reasonBadArgument, "cwd contains a control character")
	}
	if !filepathIsAbsWin(cwd) {
		return mcpProgramRefusal(10, reasonBadArgument, "cwd must be an absolute path")
	}
	info, err := os.Stat(cwd)
	if err != nil {
		return exitClassf(11, "working folder not found: %s", cwd)
	}
	if !info.IsDir() {
		return mcpProgramRefusal(10, reasonBadArgument, "working folder is not a directory: %s", cwd)
	}
	return nil
}

func filepathIsAbsWin(p string) bool {
	if len(p) >= 3 && ((p[0] >= 'A' && p[0] <= 'Z') || (p[0] >= 'a' && p[0] <= 'z')) && p[1] == ':' && (p[2] == '\\' || p[2] == '/') {
		return true
	}
	return strings.HasPrefix(p, `\\`) || strings.HasPrefix(p, "//")
}

func mcpChainLine(plans []mcpChainStepPlan, rawSteps []mcpChainRawStep, secretValues []string) string {
	parts := make([]string, 0, 1+len(rawSteps))
	parts = append(parts, mcpProgramChainToolName)
	for i, rs := range rawSteps {
		label := rs.Kind
		if i < len(plans) && plans[i].id != "" {
			label = plans[i].id + ":" + rs.Kind
		}
		switch rs.Kind {
		case "filedo":
			parts = append(parts, label+"("+rs.Tool+")")
		case "program":
			parts = append(parts, label+"("+rs.Program+")")
		default:
			parts = append(parts, label)
		}
	}
	return maskMCPProgramText(strings.Join(parts, " "), secretValues)
}

func mcpChainHistory(raw mcpChainCallArgs, plans []mcpChainStepPlan, mode mcpProgramMode, secretValues []string, results map[string]interface{}, code int, reason, summary string, started time.Time) {
	verdict := VerdictDone
	switch code {
	case 0:
	case 1:
		verdict = VerdictFailed
	default:
		verdict = VerdictNotProven
	}
	params := map[string]interface{}{
		"steps": len(raw.Steps),
	}
	if mode != "" {
		params["mode"] = string(mode)
	}
	if raw.Cwd != "" {
		params["cwd"] = maskMCPProgramText(raw.Cwd, secretValues)
	}
	if raw.Timeout != "" {
		params["timeout"] = raw.Timeout
	}
	var stepSummaries []string
	for i, rs := range raw.Steps {
		id := rs.ID
		if id == "" {
			id = rs.Name
		}
		if i < len(plans) && plans[i].id != "" {
			id = plans[i].id
		}
		entry := rs.Kind
		if id != "" {
			entry = id + ":" + entry
		}
		if rs.Kind == "filedo" && rs.Tool != "" {
			entry += ":" + rs.Tool
		} else if rs.Kind == "program" && rs.Program != "" {
			entry += ":" + maskMCPProgramText(rs.Program, secretValues)
		}
		stepSummaries = append(stepSummaries, entry)
	}
	if len(stepSummaries) > 0 {
		params["stepPlan"] = stepSummaries
	}

	maskedSummary := maskMCPProgramText(summary, secretValues)
	rec := remoteWriteHistoryRecord{
		Command:     mcpProgramChainCommand,
		Target:      fmt.Sprintf("%d steps", len(raw.Steps)),
		Operation:   mcpProgramChainToolName,
		FullCommand: "mcp " + mcpChainLine(plans, raw.Steps, secretValues),
		Parameters:  params,
		Results:     maskMCPProgramResults(results, secretValues),
		Summary:     maskedSummary,
		ExitCode:    code,
		Verdict:     string(verdict),
		Reason:      reason,
		ElapsedMs:   max(time.Since(started).Milliseconds(), 0),
		Origin:      "mcp",
		NoHistory:   false, // run_chain is always recorded, even with `filedo mcp nohist`
	}
	if code != 0 {
		rec.ErrorMsg = maskedSummary
	}
	if err := recordRemoteWriteHistory(rec); err != nil {
		fmt.Fprintf(os.Stderr, "filedo mcp: the history of a chain run was not written: %v\n", err)
	}
}

func mcpChainRefusalResult(started time.Time, mode mcpProgramMode, totalSteps, failedStep int, failedStepID string, err error) map[string]interface{} {
	code := failureExitCode(err)
	if code == 0 {
		code = 10
	}
	reason := jsonRefusalReason(err)
	status, normReason := machineStatusAndReason(VerdictNotProven, code, "", reason, false)
	data := map[string]interface{}{
		"steps":          []map[string]interface{}{},
		"completedSteps": 0,
		"executedSteps":  0,
		"totalSteps":     totalSteps,
	}
	if mode != "" {
		data["mode"] = string(mode)
	}
	if failedStep > 0 {
		data["failedStep"] = failedStep
	}
	if failedStepID != "" {
		data["failedStepId"] = failedStepID
	}
	var next *outcomeNext
	if allow := jsonRefusalAllowOption(err); allow != "" {
		next = &outcomeNext{AllowOption: allow}
	} else {
		next = &outcomeNext{Retryable: false}
	}
	return mcpAnswerResult(machineAnswer{
		SchemaVersion: SchemaVersion,
		Command:       mcpProgramChainCommand,
		Status:        status,
		Verdict:       string(VerdictNotProven),
		ExitCode:      code,
		Reason:        normReason,
		Message:       err.Error(),
		ElapsedMs:     max(time.Since(started).Milliseconds(), 0),
		StartedAt:     started.UTC().Format(time.RFC3339Nano),
		Data:          data,
		Next:          next,
	})
}

func (s *mcpServer) callRunChain(c *mcpCall, arguments map[string]json.RawMessage) (map[string]interface{}, error) {
	started := time.Now()
	hostName, remoteArgs, hasHost, err := extractMCPHost(arguments)
	if err != nil {
		return nil, err
	}
	if hasHost {
		return s.callRunChainRemote(c, hostName, remoteArgs)
	}
	raw, err := parseMCPChainCallArgs(arguments)
	if err != nil {
		return nil, err
	}

	pol := readMCPProgramPolicy()
	if pol.Mode == "" || pol.Mode == mcpProgramModeDisabled {
		refusal := mcpProgramRefusal(12, reasonSwitchOff,
			`MCP program execution is refused: policy mode is disabled (HKLM\%s, value Mode; modes: disabled, approved-list, rules, full-local); only the owner enables it with Administrator rights via scripts/mcp-programs.ps1`,
			mcpProgramKeyPath)
		mcpChainHistory(raw, nil, pol.Mode, nil, map[string]interface{}{"completedSteps": 0, "executedSteps": 0}, 12, reasonSwitchOff, refusal.Error(), started)
		return mcpChainRefusalResult(started, pol.Mode, len(raw.Steps), 0, "", refusal), nil
	}

	if len(raw.Steps) == 0 || len(raw.Steps) > mcpChainMaxSteps {
		refusal := mcpProgramRefusal(10, reasonBadArgument, "steps must contain between 1 and %d steps (got %d)", mcpChainMaxSteps, len(raw.Steps))
		mcpChainHistory(raw, nil, pol.Mode, nil, map[string]interface{}{"completedSteps": 0, "executedSteps": 0}, 10, reasonBadArgument, refusal.Error(), started)
		return mcpChainRefusalResult(started, pol.Mode, len(raw.Steps), 0, "", refusal), nil
	}

	maxTimeout := pol.MaxTimeout
	if maxTimeout <= 0 {
		maxTimeout = mcpProgramMaxTimeout
	}
	chainTimeout, hasChainTimeout, err := resolveMCPProgramTimeout(raw.Timeout, 0, 0, maxTimeout, "timeout")
	if err != nil {
		mcpChainHistory(raw, nil, pol.Mode, nil, map[string]interface{}{"completedSteps": 0, "executedSteps": 0}, failureExitCode(err), jsonRefusalReason(err), err.Error(), started)
		return mcpChainRefusalResult(started, pol.Mode, len(raw.Steps), 0, "", err), nil
	}
	if err := validateMCPChainCwd(raw.Cwd); err != nil {
		mcpChainHistory(raw, nil, pol.Mode, nil, map[string]interface{}{"completedSteps": 0, "executedSteps": 0}, failureExitCode(err), jsonRefusalReason(err), err.Error(), started)
		return mcpChainRefusalResult(started, pol.Mode, len(raw.Steps), 0, "", err), nil
	}
	if err := validateMCPWritePaths(raw.WritePaths); err != nil {
		mcpChainHistory(raw, nil, pol.Mode, nil, map[string]interface{}{"completedSteps": 0, "executedSteps": 0}, failureExitCode(err), jsonRefusalReason(err), err.Error(), started)
		return mcpChainRefusalResult(started, pol.Mode, len(raw.Steps), 0, "", err), nil
	}

	tools, err := mcpToolList()
	if err != nil {
		return mcpFailedCall("internal error: " + err.Error()), nil
	}
	toolMap := make(map[string]mcpTool, len(tools))
	for _, t := range tools {
		toolMap[t.name] = t
	}

	// Pre-flight validation and policy check for ALL steps before step 1 begins.
	plans := make([]mcpChainStepPlan, 0, len(raw.Steps))
	seenIDs := make(map[string]int, len(raw.Steps))
	var allChainSecrets []string

	refusePreflight := func(stepNum int, id string, refusal error) (map[string]interface{}, error) {
		res := map[string]interface{}{
			"completedSteps": 0,
			"executedSteps":  0,
			"totalSteps":     len(raw.Steps),
		}
		if stepNum > 0 {
			res["failedStep"] = stepNum
		}
		if id != "" {
			res["failedStepId"] = id
		}
		mcpChainHistory(raw, plans, pol.Mode, allChainSecrets, res, failureExitCode(refusal), jsonRefusalReason(refusal), refusal.Error(), started)
		return mcpChainRefusalResult(started, pol.Mode, len(raw.Steps), stepNum, id, refusal), nil
	}

	for i, rs := range raw.Steps {
		stepNum := i + 1
		if rs.ID != "" && rs.Name != "" && rs.ID != rs.Name {
			return refusePreflight(stepNum, rs.ID, mcpChainStepRefusal(stepNum, rs.ID, 10, reasonBadArgument, fmt.Errorf("conflicting id %q and name %q", rs.ID, rs.Name)))
		}
		id := rs.ID
		if id == "" {
			id = rs.Name
		}
		if id != "" {
			if strings.EqualFold(id, "prev") {
				return refusePreflight(stepNum, id, mcpChainStepRefusal(stepNum, id, 10, reasonBadArgument, fmt.Errorf("step id %q is reserved", id)))
			}
			if !isValidMCPChainStepID(id) {
				return refusePreflight(stepNum, id, mcpChainStepRefusal(stepNum, id, 10, reasonBadArgument, fmt.Errorf("step id %q contains invalid characters", id)))
			}
			lk := strings.ToLower(id)
			if _, dup := seenIDs[lk]; dup {
				return refusePreflight(stepNum, id, mcpChainStepRefusal(stepNum, id, 10, reasonBadArgument, fmt.Errorf("duplicate step id %q", id)))
			}
		}

		plan := mcpChainStepPlan{
			index:   i,
			stepNum: stepNum,
			id:      id,
			kind:    rs.Kind,
			raw:     rs,
			argRefs: make(map[int]mcpChainParsedRef),
		}

		switch rs.Kind {
		case "filedo":
			if len(rs.hasProgramFields) > 0 {
				return refusePreflight(stepNum, id, mcpChainStepRefusal(stepNum, id, 10, reasonBadArgument,
					fmt.Errorf("filedo step cannot use program field(s): %s", strings.Join(rs.hasProgramFields, ", "))))
			}
			if strings.TrimSpace(rs.Tool) == "" {
				return refusePreflight(stepNum, id, mcpChainStepRefusal(stepNum, id, 10, reasonBadArgument, fmt.Errorf("tool is required")))
			}
			if !isMCPChainableTool(rs.Tool) {
				return refusePreflight(stepNum, id, mcpChainStepRefusal(stepNum, id, 10, reasonBadArgument, fmt.Errorf("tool %q cannot be used inside run_chain", rs.Tool)))
			}
			t, ok := toolMap[rs.Tool]
			if !ok {
				return refusePreflight(stepNum, id, mcpChainStepRefusal(stepNum, id, 10, reasonBadArgument, fmt.Errorf("unknown tool %q", rs.Tool)))
			}
			plan.tool = t

			rawArgs := rs.Arguments
			if len(rawArgs) == 0 {
				rawArgs = json.RawMessage(`{}`)
			}
			var topArgs map[string]json.RawMessage
			if err := json.Unmarshal(rawArgs, &topArgs); err != nil {
				return refusePreflight(stepNum, id, mcpChainStepRefusal(stepNum, id, 10, reasonBadArgument, fmt.Errorf("invalid arguments: %v", err)))
			}
			if rawBg, hasBg := topArgs["background"]; hasBg {
				var bg bool
				if err := json.Unmarshal(rawBg, &bg); err != nil || bg {
					return refusePreflight(stepNum, id, mcpChainStepRefusal(stepNum, id, 10, reasonBadArgument, fmt.Errorf("background: true is not allowed inside run_chain")))
				}
			}
			hasRef, err := validateMCPDollarRefs(rawArgs, i, seenIDs)
			if err != nil {
				return refusePreflight(stepNum, id, mcpChainStepRefusal(stepNum, id, 10, reasonBadArgument, err))
			}
			plan.hasArgRef = hasRef
			if !hasRef {
				parsedArgs, err := t.arguments(rawArgs)
				if err != nil {
					return refusePreflight(stepNum, id, mcpChainStepRefusal(stepNum, id, 10, reasonBadArgument, err))
				}
				plan.parsedArgs = parsedArgs
			} else {
				// Validate top-level property names against the tool schema before step 1 runs.
				props, _ := t.inputSchema["properties"].(map[string]interface{})
				norm := maps.Clone(topArgs)
				if err := mcpNormalizeObjectKeys(norm, props, mcpArgAliases[t.name], t.name); err != nil {
					return refusePreflight(stepNum, id, mcpChainStepRefusal(stepNum, id, 10, reasonBadArgument, err))
				}
				for k := range norm {
					if _, ok := props[k]; !ok {
						return refusePreflight(stepNum, id, mcpChainStepRefusal(stepNum, id, 10, reasonBadArgument, fmt.Errorf("%w %q of %s", errMcpUnknownArgument, k, t.name)))
					}
				}
			}

		case "program":
			if len(rs.hasFileDoFields) > 0 {
				return refusePreflight(stepNum, id, mcpChainStepRefusal(stepNum, id, 10, reasonBadArgument,
					fmt.Errorf("program step cannot use filedo field(s): %s", strings.Join(rs.hasFileDoFields, ", "))))
			}
			if rs.HasStdin && rs.StdinFrom != "" {
				return refusePreflight(stepNum, id, mcpChainStepRefusal(stepNum, id, 10, reasonBadArgument, fmt.Errorf("stdin and stdinFrom are mutually exclusive")))
			}
			if rs.HasStdin && int64(len(rs.Stdin)) > supervise.MaxStdinBytes {
				return refusePreflight(stepNum, id, mcpChainStepRefusal(stepNum, id, 10, reasonBadArgument,
					fmt.Errorf("stdin exceeds maximum size (%d bytes)", supervise.MaxStdinBytes)))
			}
			if rs.StdinFrom != "" {
				ref, err := parseMCPChainRef(rs.StdinFrom)
				if err != nil {
					return refusePreflight(stepNum, id, mcpChainStepRefusal(stepNum, id, 10, reasonBadArgument, err))
				}
				if err := validateMCPChainRefTarget(ref, i, seenIDs); err != nil {
					return refusePreflight(stepNum, id, mcpChainStepRefusal(stepNum, id, 10, reasonBadArgument, err))
				}
				plan.stdinRef = &ref
			}
			preflightArgs := make([]string, len(rs.Args))
			for j, item := range rs.Args {
				if item.IsRef {
					ref, err := validateMCPChainValueRef(item.Ref, i, seenIDs)
					if err != nil {
						return refusePreflight(stepNum, id, mcpChainStepRefusal(stepNum, id, 10, reasonBadArgument, fmt.Errorf("args[%d]: %v", j, err)))
					}
					plan.argRefs[j] = ref
					// Preserve slice length so AllowArgs: false rules refuse before step 1 runs.
					preflightArgs[j] = "__ref__"
				} else {
					preflightArgs[j] = item.Literal
				}
			}
			cwd := rs.Cwd
			if cwd == "" {
				cwd = raw.Cwd
			}
			preflightReq := mcpProgramRequest{
				Program:        rs.Program,
				Args:           preflightArgs,
				Cwd:            cwd,
				Env:            rs.Env,
				SecretEnv:      rs.SecretEnv,
				Timeout:        rs.Timeout,
				SilenceTimeout: rs.SilenceTimeout,
			}
			dec, err := pol.Evaluate(preflightReq)
			if err != nil {
				return refusePreflight(stepNum, id, mcpChainStepRefusal(stepNum, id, failureExitCode(err), jsonRefusalReason(err), err))
			}
			if err := validateMCPChainCwd(dec.Cwd); err != nil {
				return refusePreflight(stepNum, id, mcpChainStepRefusal(stepNum, id, failureExitCode(err), jsonRefusalReason(err), err))
			}
			if err := validateMCPWritePaths(rs.WritePaths); err != nil {
				return refusePreflight(stepNum, id, mcpChainStepRefusal(stepNum, id, failureExitCode(err), jsonRefusalReason(err), err))
			}
			if len(dec.Env) > 0 || len(dec.SecretEnv) > 0 {
				childEnv, secretValues, err := supervise.MergeEnv(nil, dec.Env, dec.SecretEnv)
				allChainSecrets = append(allChainSecrets, secretValues...)
				if err != nil {
					return refusePreflight(stepNum, id, mcpChainStepRefusal(stepNum, id, 10, reasonBadArgument, err))
				}
				plan.childEnv = childEnv
				plan.secretValues = secretValues
			}
			plan.decision = dec

		default:
			return refusePreflight(stepNum, id, mcpChainStepRefusal(stepNum, id, 10, reasonBadArgument,
				fmt.Errorf("kind must be \"filedo\" or \"program\", got %q", rs.Kind)))
		}

		if id != "" {
			seenIDs[strings.ToLower(id)] = i
		}
		plans = append(plans, plan)
	}

	// Sequential execution without holding s.slots across filedo steps.
	ctx, cancel := s.remoteContext(c)
	if hasChainTimeout && chainTimeout > 0 {
		var tcancel context.CancelFunc
		ctx, tcancel = context.WithTimeout(ctx, chainTimeout)
		defer tcancel()
	}
	defer cancel()

	outputs := make([]mcpChainStepOutput, 0, len(plans))
	stepResults := make([]map[string]interface{}, 0, len(plans))
	completedSteps := 0
	executedSteps := 0
	failedStep := 0
	failedStepID := ""
	overallCode := 0
	overallStatus := "done"
	overallVerdict := string(VerdictDone)
	overallReason := ""
	overallMessage := ""

	recordFailure := func(plan mcpChainStepPlan, code int, status, verdict, reason, msg string) {
		failedStep = plan.stepNum
		failedStepID = plan.id
		overallCode = code
		overallStatus = status
		overallVerdict = verdict
		overallReason = reason
		overallMessage = fmt.Sprintf("%s failed: %s", mcpChainStepLabel(plan.stepNum, plan.id), msg)
	}

	for _, plan := range plans {
		s.mu.Lock()
		stopping := s.stopping
		s.mu.Unlock()
		if stopping {
			recordFailure(plan, 2, "not-proven", string(VerdictNotProven), "run-cancelled", "the server is stopping")
			break
		}
		if err := ctx.Err(); err != nil {
			if c.isCancelled() {
				return nil, nil
			}
			recordFailure(plan, 2, "not-proven", string(VerdictNotProven), reasonTimeout, "chain time limit reached")
			break
		}

		stepStarted := time.Now()
		stepEntry := map[string]interface{}{
			"step": plan.stepNum,
			"kind": plan.kind,
		}
		if plan.id != "" {
			stepEntry["id"] = plan.id
		}

		if plan.kind == "filedo" {
			stepEntry["tool"] = plan.raw.Tool
			parsedArgs := plan.parsedArgs
			if plan.hasArgRef {
				resolvedRaw, err := resolveMCPDollarRefs(plan.raw.Arguments, plan.index, outputs, seenIDs)
				if err != nil {
					stepEntry["status"] = "refused"
					stepEntry["exitCode"] = 10
					stepEntry["reason"] = reasonBadArgument
					stepEntry["message"] = err.Error()
					stepEntry["durationMs"] = max(time.Since(stepStarted).Milliseconds(), 0)
					stepResults = append(stepResults, stepEntry)
					recordFailure(plan, 10, "refused", string(VerdictNotProven), reasonBadArgument, err.Error())
					break
				}
				var err2 error
				parsedArgs, err2 = plan.tool.arguments(resolvedRaw)
				if err2 != nil {
					stepEntry["status"] = "refused"
					stepEntry["exitCode"] = 10
					stepEntry["reason"] = reasonBadArgument
					stepEntry["message"] = err2.Error()
					stepEntry["durationMs"] = max(time.Since(stepStarted).Milliseconds(), 0)
					stepResults = append(stepResults, stepEntry)
					recordFailure(plan, 10, "refused", string(VerdictNotProven), reasonBadArgument, err2.Error())
					break
				}
			}

			executedSteps++
			res, err := s.callWithAnswerOnce(c, plan.tool, parsedArgs, false)
			elapsed := max(time.Since(stepStarted).Milliseconds(), 0)
			stepEntry["durationMs"] = elapsed
			if c.isCancelled() {
				return nil, nil
			}
			if err != nil {
				stepEntry["status"] = "refused"
				stepEntry["exitCode"] = 10
				stepEntry["reason"] = reasonBadArgument
				stepEntry["message"] = err.Error()
				stepResults = append(stepResults, stepEntry)
				recordFailure(plan, 10, "refused", string(VerdictNotProven), reasonBadArgument, err.Error())
				break
			}
			if res == nil {
				return nil, nil
			}

			isErr, _ := res["isError"].(bool)
			var rawOut []byte
			if sc, ok := res["structuredContent"].(json.RawMessage); ok {
				rawOut = sc
			} else if content, ok := res["content"].([]map[string]interface{}); ok && len(content) > 0 {
				if txt, ok := content[0]["text"].(string); ok {
					rawOut = []byte(txt)
				}
			}
			outStr := string(rawOut)
			stepOut := mcpChainStepOutput{
				id:         plan.id,
				kind:       "filedo",
				stdoutText: outStr,
			}
			if json.Valid(rawOut) {
				stepOut.jsonBytes = slices.Clone(rawOut)
				stepOut.hasJSON = true
			}
			stepCode := 0
			stepStatus := "done"
			stepVerdict := string(VerdictDone)
			stepReason := ""
			stepMsg := ""
			var ans machineAnswer
			if len(rawOut) > 0 && json.Unmarshal(rawOut, &ans) == nil && ans.Command != "" {
				stepCode = ans.ExitCode
				stepStatus = ans.Status
				stepVerdict = ans.Verdict
				stepReason = ans.Reason
				stepMsg = ans.Message
			} else if isErr {
				stepCode = 1
				stepStatus = "defect"
				stepVerdict = string(VerdictFailed)
				stepMsg = outStr
			}
			stepEntry["status"] = stepStatus
			stepEntry["exitCode"] = stepCode
			if stepReason != "" {
				stepEntry["reason"] = stepReason
			}
			if stepMsg != "" {
				stepEntry["message"] = stepMsg
			}
			stepEntry["sizeBytes"] = len(outStr)
			if len(outStr) > mcpChainMaxOutputBytes {
				stepEntry["output"] = truncateUTF8Bytes(outStr, mcpChainMaxOutputBytes)
				stepEntry["outputTruncated"] = true
			} else {
				stepEntry["output"] = outStr
			}
			stepResults = append(stepResults, stepEntry)

			if isErr || stepCode != 0 {
				stepOut.stderrText = stepMsg
				outputs = append(outputs, stepOut)
				if stepCode == 0 {
					stepCode = 1
				}
				if stepMsg == "" {
					stepMsg = fmt.Sprintf("tool %q exited with code %d", plan.raw.Tool, stepCode)
				}
				recordFailure(plan, stepCode, stepStatus, stepVerdict, stepReason, stepMsg)
				break
			}
			outputs = append(outputs, stepOut)
			completedSteps++
			continue
		}

		// kind == "program"
		stepEntry["program"] = plan.decision.Program
		if plan.decision.MatchedRule != "" {
			stepEntry["matchedRule"] = plan.decision.MatchedRule
		}

		resolvedArgs := make([]string, len(plan.raw.Args))
		argFailed := false
		for j, item := range plan.raw.Args {
			if item.IsRef {
				val, err := resolveMCPChainValueRef(item.Ref, plan.index, outputs, seenIDs, true)
				if err != nil {
					stepEntry["status"] = "refused"
					stepEntry["exitCode"] = 10
					stepEntry["reason"] = reasonBadArgument
					stepEntry["message"] = err.Error()
					stepEntry["durationMs"] = max(time.Since(stepStarted).Milliseconds(), 0)
					stepResults = append(stepResults, stepEntry)
					recordFailure(plan, 10, "refused", string(VerdictNotProven), reasonBadArgument, err.Error())
					argFailed = true
					break
				}
				resolvedArgs[j] = val
			} else {
				resolvedArgs[j] = item.Literal
			}
		}
		if argFailed {
			break
		}

		execReq := mcpProgramRequest{
			Program:        plan.decision.Program,
			Args:           resolvedArgs,
			Cwd:            plan.decision.Cwd,
			Env:            plan.decision.Env,
			SecretEnv:      plan.decision.SecretEnv,
			TimeoutDur:     plan.decision.Timeout,
			SilenceDur:     plan.decision.SilenceTimeout,
		}
		if err := validateMCPProgramInputs(execReq); err != nil {
			code := failureExitCode(err)
			reason := jsonRefusalReason(err)
			stepEntry["status"] = "refused"
			stepEntry["exitCode"] = code
			stepEntry["reason"] = reason
			stepEntry["message"] = err.Error()
			stepEntry["durationMs"] = max(time.Since(stepStarted).Milliseconds(), 0)
			stepResults = append(stepResults, stepEntry)
			recordFailure(plan, code, "refused", string(VerdictNotProven), reason, err.Error())
			break
		}

		cfg := supervise.Config{
			Program:        plan.decision.Program,
			Args:           resolvedArgs,
			Dir:            plan.decision.Cwd,
			Env:            plan.childEnv,
			Timeout:        plan.decision.Timeout,
			SilenceTimeout: plan.decision.SilenceTimeout,
			NoWindow:       true,
			StopGrace:      time.Millisecond,
		}
		hasStdin := false
		if plan.raw.HasStdin {
			hasStdin = len(plan.raw.Stdin) > 0
			if hasStdin {
				cfg.StdinData = []byte(plan.raw.Stdin)
			}
		} else if plan.stdinRef != nil {
			prevOut, err := lookupMCPChainStepOutput(*plan.stdinRef, plan.index, outputs, seenIDs)
			if err != nil {
				stepEntry["status"] = "refused"
				stepEntry["exitCode"] = 10
				stepEntry["reason"] = reasonBadArgument
				stepEntry["message"] = err.Error()
				stepEntry["durationMs"] = max(time.Since(stepStarted).Milliseconds(), 0)
				stepResults = append(stepResults, stepEntry)
				recordFailure(plan, 10, "refused", string(VerdictNotProven), reasonBadArgument, err.Error())
				break
			}
			if prevOut.kind == "program" && (plan.stdinRef.Field == "stdout" || plan.stdinRef.Field == "stderr") {
				srcPath := prevOut.stdoutPath
				if plan.stdinRef.Field == "stderr" {
					srcPath = prevOut.stderrPath
				}
				if srcPath != "" {
					if info, serr := os.Stat(srcPath); serr == nil {
						if info.Size() > supervise.MaxStdinBytes {
							msg := fmt.Sprintf("stdinFrom %q (%d bytes) exceeds maximum size (%d bytes)", plan.stdinRef.Raw, info.Size(), supervise.MaxStdinBytes)
							stepEntry["status"] = "refused"
							stepEntry["exitCode"] = 10
							stepEntry["reason"] = reasonBadArgument
							stepEntry["message"] = msg
							stepEntry["durationMs"] = max(time.Since(stepStarted).Milliseconds(), 0)
							stepResults = append(stepResults, stepEntry)
							recordFailure(plan, 10, "refused", string(VerdictNotProven), reasonBadArgument, msg)
							break
						}
						if info.Size() > 0 {
							cfg.StdinPath = srcPath
							hasStdin = true
						}
					}
				}
			} else {
				data, err := readMCPChainOutputBytes(prevOut, plan.stdinRef.Field, supervise.MaxStdinBytes)
				if err != nil {
					stepEntry["status"] = "refused"
					stepEntry["exitCode"] = 10
					stepEntry["reason"] = reasonBadArgument
					stepEntry["message"] = err.Error()
					stepEntry["durationMs"] = max(time.Since(stepStarted).Milliseconds(), 0)
					stepResults = append(stepResults, stepEntry)
					recordFailure(plan, 10, "refused", string(VerdictNotProven), reasonBadArgument, err.Error())
					break
				}
				if plan.stdinRef.Field == "json" {
					if _, err := decodeMCPChainJSON(data, plan.stdinRef.Raw); err != nil {
						stepEntry["status"] = "refused"
						stepEntry["exitCode"] = 10
						stepEntry["reason"] = reasonBadArgument
						stepEntry["message"] = err.Error()
						stepEntry["durationMs"] = max(time.Since(stepStarted).Milliseconds(), 0)
						stepResults = append(stepResults, stepEntry)
						recordFailure(plan, 10, "refused", string(VerdictNotProven), reasonBadArgument, err.Error())
						break
					}
				}
				if len(data) > 0 {
					cfg.StdinData = data
					hasStdin = true
				}
			}
		}

		// Clamp step timeout to remaining chain deadline when one is set.
		if deadline, ok := ctx.Deadline(); ok {
			rem := time.Until(deadline)
			if rem <= 0 {
				recordFailure(plan, 2, "not-proven", string(VerdictNotProven), reasonTimeout, "chain time limit reached")
				break
			}
			if cfg.Timeout == 0 || rem < cfg.Timeout {
				cfg.Timeout = rem
			}
		}

		select {
		case s.slots <- struct{}{}:
		case <-c.cancel:
			return nil, nil
		}

		cfg.LogPath, err = foregroundLog()
		if err != nil {
			<-s.slots
			msg := fmt.Sprintf("cannot make a log: %v", err)
			mcpProgramHistory(execReq, plan.decision, hasStdin, false, allChainSecrets, map[string]interface{}{"chainStep": plan.stepNum}, 11, reasonDidNotStart, msg, stepStarted)
			stepEntry["status"] = "not-proven"
			stepEntry["exitCode"] = 11
			stepEntry["reason"] = reasonDidNotStart
			stepEntry["message"] = msg
			stepResults = append(stepResults, stepEntry)
			recordFailure(plan, 11, "not-proven", string(VerdictNotProven), reasonDidNotStart, msg)
			break
		}
		cfg.ErrLogPath = strings.TrimSuffix(cfg.LogPath, ".log") + ".err.log"

		executedSteps++
		res, runErr := supervise.Run(ctx, cfg)
		<-s.slots

		ans := mcpProgramAnswer(res, runErr, stepStarted, plan.decision)
		histResults := map[string]interface{}{
			"status":    string(res.Status),
			"chainStep": plan.stepNum,
		}
		if plan.id != "" {
			histResults["chainStepId"] = plan.id
		}
		if res.Status == supervise.StatusPassed || res.Status == supervise.StatusFailed {
			histResults["exitCode"] = res.ExitCode
		}
		mcpProgramHistory(execReq, plan.decision, hasStdin, false, allChainSecrets, histResults, ans.ExitCode, ans.Reason, ans.Message, stepStarted)
		if c.isCancelled() {
			return nil, nil
		}

		for k, v := range ans.Data {
			stepEntry[k] = v
		}
		stepEntry["status"] = string(res.Status)
		if ans.Reason != "" {
			stepEntry["reason"] = ans.Reason
		}
		if ans.Message != "" {
			stepEntry["message"] = ans.Message
		}
		stepResults = append(stepResults, stepEntry)

		outputs = append(outputs, mcpChainStepOutput{
			id:         plan.id,
			kind:       "program",
			stdoutPath: res.LogPath,
			stderrPath: res.ErrLogPath,
		})

		if res.Status != supervise.StatusPassed {
			msg := ans.Message
			if msg == "" {
				msg = fmt.Sprintf("program ended with status %s", res.Status)
			}
			recordFailure(plan, ans.ExitCode, ans.Status, ans.Verdict, ans.Reason, msg)
			break
		}
		completedSteps++
	}

	data := map[string]interface{}{
		"mode":           string(pol.Mode),
		"steps":          stepResults,
		"completedSteps": completedSteps,
		"executedSteps":  executedSteps,
		"totalSteps":     len(plans),
	}
	histRes := map[string]interface{}{
		"completedSteps": completedSteps,
		"executedSteps":  executedSteps,
		"totalSteps":     len(plans),
	}
	if failedStep > 0 {
		data["failedStep"] = failedStep
		histRes["failedStep"] = failedStep
	}
	if failedStepID != "" {
		data["failedStepId"] = failedStepID
		histRes["failedStepId"] = failedStepID
	}

	mcpChainHistory(raw, plans, pol.Mode, allChainSecrets, histRes, overallCode, overallReason, overallMessage, started)
	if c.isCancelled() {
		return nil, nil
	}
	return mcpAnswerResult(machineAnswer{
		SchemaVersion: SchemaVersion,
		Command:       mcpProgramChainCommand,
		Status:        overallStatus,
		Verdict:       overallVerdict,
		ExitCode:      overallCode,
		Reason:        overallReason,
		Message:       overallMessage,
		ElapsedMs:     max(time.Since(started).Milliseconds(), 0),
		StartedAt:     started.UTC().Format(time.RFC3339Nano),
		Data:          data,
	}), nil
}
