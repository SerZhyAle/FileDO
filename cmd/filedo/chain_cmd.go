package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Inline, stdin, and structured-file chain runner with pre-flight validation,
// per-argument artifact/output token binding, and fail-closed result gates.

// chainStdin is the input stream for `chain -` / `chain --stdin`; tests swap it.
var chainStdin io.Reader = os.Stdin

const (
	maxChainInputBytes  = 4 << 20
	chainPlaceholderArg = `C:\filedo-chain-placeholder\item.tmp`
)

var validChainStepNameRe = newLazyRegexp(`^[A-Za-z][A-Za-z0-9_-]*$`)

type chainOptions struct {
	detailFile         string
	overwrite          bool
	noUndo             bool
	withData           bool
	explicitWithData   bool
	maxStepDataBytes   int
	continueOnError    bool
	explicitErrorMode  bool
	fromStdin          bool
	fromFile           string
	jsonlSource        string
	itemsFile          string
	inputMode          string
	steps              []chainStepSpec
	inlineStepBuilders []chainRawStep
}

type chainRawStep struct {
	name      string
	gateExprs []string
	rawLine   string
	args      []string
}

type chainStepSpec struct {
	Index     int
	Name      string
	RawLine   string
	Args      []string
	Gates     []chainGate
	GateExprs []string
}

type chainGate struct {
	Raw       string
	Ref       string
	Kind      string
	Field     string
	Op        string
	Value     string
	NumValue  float64
	IsNumeric bool
}

type chainUndoRef struct {
	Step    int    `json:"step"`
	Name    string `json:"name,omitempty"`
	Command string `json:"command"`
	RunID   int64  `json:"runId"`
	Storage string `json:"storage"`
}

type chainStepRecord struct {
	Step          batchStepResult
	HistArtifacts map[string]string
	Name          string
}

type chainJSONEnvelope struct {
	StopOnError     *bool           `json:"stopOnError,omitempty"`
	ContinueOnError *bool           `json:"continueOnError,omitempty"`
	Steps           []chainJSONStep `json:"steps"`
}

type chainJSONStep struct {
	Name    string          `json:"name,omitempty"`
	Command string          `json:"command,omitempty"`
	Args    []string        `json:"args,omitempty"`
	Require json.RawMessage `json:"require,omitempty"`
	Gate    string          `json:"gate,omitempty"`
}

type chainJSONLStep struct {
	ID      string          `json:"id,omitempty"`
	Name    string          `json:"name,omitempty"`
	Command string          `json:"command,omitempty"`
	Args    []string        `json:"args,omitempty"`
	Require json.RawMessage `json:"require,omitempty"`
	Gate    string          `json:"gate,omitempty"`
}

func isChainInputFlag(lt string) bool {
	key, _, _ := splitFlagToken(lt)
	switch key {
	case "--step", "-step", "--as", "-as", "--name", "-name",
		"--require", "-require", "--gate", "-gate",
		"--file", "-file", "--jsonl", "-jsonl",
		"--max-step-data", "-max-step-data",
		"--detail-file", "-detail-file", itemsFromFlag:
		return true
	}
	return false
}

// parseChainArgs parses `filedo chain ...` arguments without reading files or
// mutating process state.
func parseChainArgs(rest []string) (chainOptions, error) {
	opts := chainOptions{inputMode: "inline"}
	endOpts := false
	lastInline := -1

	for i := 0; i < len(rest); i++ {
		arg := rest[i]
		if !endOpts && arg == "--" {
			endOpts = true
			continue
		}
		if !endOpts {
			if arg == "-" {
				opts.fromStdin = true
				continue
			}
			key, inlineVal, hasEq := splitFlagToken(arg)
			low := strings.ToLower(arg)
			switch {
			case low == "nohist" || low == "no_history":
				continue
			case key == "--overwrite" || key == "--force":
				if hasEq {
					b, berr := parseBoolFlagValue(key, inlineVal, true)
					if berr != nil {
						return opts, berr
					}
					opts.overwrite = b
				} else {
					opts.overwrite = true
				}
				continue
			case key == "--no-undo" || key == "--permanent":
				if hasEq {
					b, berr := parseBoolFlagValue(key, inlineVal, true)
					if berr != nil {
						return opts, berr
					}
					opts.noUndo = b
				} else {
					opts.noUndo = true
				}
				continue
			case key == "--continue-on-error" || key == "-continue-on-error":
				if hasEq {
					b, berr := parseBoolFlagValue(key, inlineVal, true)
					if berr != nil {
						return opts, berr
					}
					opts.continueOnError = b
				} else {
					opts.continueOnError = true
				}
				opts.explicitErrorMode = true
				continue
			case key == "--stop-on-error" || key == "-stop-on-error" || key == "--fail-fast" || key == "-fail-fast":
				if hasEq {
					b, berr := parseBoolFlagValue(key, inlineVal, true)
					if berr != nil {
						return opts, berr
					}
					opts.continueOnError = !b
				} else {
					opts.continueOnError = false
				}
				opts.explicitErrorMode = true
				continue
			case key == "--with-data" || key == "-with-data":
				opts.withData = true
				opts.explicitWithData = true
				if hasEq {
					b, berr := parseBoolFlagValue(key, inlineVal, true)
					if berr != nil {
						return opts, berr
					}
					opts.withData = b
				}
				continue
			case key == "--max-step-data" || key == "-max-step-data":
				val, verr := consumeFlagValue(rest, &i, key, inlineVal, hasEq)
				if verr != nil || strings.TrimSpace(val) == "" {
					return opts, exitClassf(10, "%s requires a byte size (for example 16KB or 1MB)", key)
				}
				n, serr := parseByteSize(val)
				if serr != nil {
					return opts, exitClassf(10, "invalid %s value %q: %v", key, val, serr)
				}
				if n <= 0 || n > itemsFileMaxBytes {
					return opts, exitClassf(10, "%s must be between 1B and %s", key, formatBytesInt64(itemsFileMaxBytes))
				}
				opts.maxStepDataBytes = int(n)
				continue
			case key == "--jsonl" || key == "-jsonl":
				val, verr := consumeFlagValue(rest, &i, key, inlineVal, hasEq)
				if verr != nil || strings.TrimSpace(val) == "" {
					return opts, exitClassf(10, "%s requires a JSONL file path or '-'", key)
				}
				if opts.jsonlSource != "" {
					return opts, exitClassf(10, "%s may be specified only once", key)
				}
				opts.jsonlSource = strings.TrimSpace(val)
				continue
			case key == "--stdin" || key == "-stdin":
				if hasEq {
					b, berr := parseBoolFlagValue(key, inlineVal, true)
					if berr != nil {
						return opts, berr
					}
					opts.fromStdin = b
				} else {
					opts.fromStdin = true
				}
				continue
			case key == "--file" || key == "-file":
				val, verr := consumeFlagValue(rest, &i, key, inlineVal, hasEq)
				if verr != nil || strings.TrimSpace(val) == "" {
					return opts, exitClassf(10, "%s requires a file path", key)
				}
				if opts.fromFile != "" {
					return opts, exitClassf(10, "%s may be specified only once", key)
				}
				opts.fromFile = strings.TrimSpace(val)
				continue
			case key == itemsFromFlag:
				val, verr := consumeFlagValue(rest, &i, key, inlineVal, hasEq)
				if verr != nil || strings.TrimSpace(val) == "" {
					return opts, exitClassf(10, "%s requires a list file path", key)
				}
				if opts.itemsFile != "" {
					return opts, exitClassf(10, "%s is given twice; put every item into one list file", key)
				}
				opts.itemsFile = strings.TrimSpace(val)
				continue
			case key == "--detail-file" || key == "-detail-file":
				val, verr := consumeFlagValue(rest, &i, key, inlineVal, hasEq)
				if verr != nil || strings.TrimSpace(val) == "" {
					return opts, exitClassf(10, "%s requires a file path", key)
				}
				opts.detailFile = strings.TrimSpace(val)
				continue
			case key == "--step" || key == "-step":
				val, verr := consumeFlagValue(rest, &i, key, inlineVal, hasEq)
				if verr != nil || strings.TrimSpace(val) == "" {
					return opts, exitClassf(10, "%s requires a command string", key)
				}
				opts.inlineStepBuilders = append(opts.inlineStepBuilders, chainRawStep{rawLine: val})
				lastInline = len(opts.inlineStepBuilders) - 1
				continue
			case key == "--as" || key == "-as" || key == "--name" || key == "-name":
				val, verr := consumeFlagValue(rest, &i, key, inlineVal, hasEq)
				if verr != nil || strings.TrimSpace(val) == "" {
					return opts, exitClassf(10, "%s requires a step name", key)
				}
				if lastInline < 0 {
					return opts, exitClassf(10, "%s must follow a --step or inline step", key)
				}
				if opts.inlineStepBuilders[lastInline].name != "" {
					return opts, exitClassf(10, "step %d already has name %q", lastInline+1, opts.inlineStepBuilders[lastInline].name)
				}
				opts.inlineStepBuilders[lastInline].name = strings.TrimSpace(val)
				continue
			case key == "--require" || key == "-require" || key == "--gate" || key == "-gate":
				val, verr := consumeFlagValue(rest, &i, key, inlineVal, hasEq)
				if verr != nil || strings.TrimSpace(val) == "" {
					return opts, exitClassf(10, "%s requires a gate expression", key)
				}
				if lastInline < 0 {
					return opts, exitClassf(10, "%s must follow a --step or inline step", key)
				}
				opts.inlineStepBuilders[lastInline].gateExprs = append(opts.inlineStepBuilders[lastInline].gateExprs, splitChainGateList(val)...)
				continue
			case strings.HasPrefix(arg, "-"):
				return opts, exitClassf(10, "unknown option %q for chain", arg)
			}
		}
		if strings.TrimSpace(arg) == "" {
			return opts, exitClassf(10, "inline chain step cannot be empty")
		}
		opts.inlineStepBuilders = append(opts.inlineStepBuilders, chainRawStep{rawLine: arg})
		lastInline = len(opts.inlineStepBuilders) - 1
	}

	if opts.fromStdin && opts.fromFile != "" {
		return opts, exitClassf(10, "cannot combine stdin (-) with --file")
	}
	if opts.jsonlSource != "" && (opts.fromStdin || opts.fromFile != "") {
		return opts, exitClassf(10, "cannot combine --jsonl with stdin (-) or --file")
	}
	if (opts.fromStdin || opts.fromFile != "" || opts.jsonlSource != "") && len(opts.inlineStepBuilders) > 0 {
		return opts, exitClassf(10, "cannot combine inline steps with stdin, --file or --jsonl")
	}
	if opts.maxStepDataBytes > 0 {
		if opts.explicitWithData && !opts.withData {
			return opts, exitClassf(10, "--max-step-data requires --with-data")
		}
		opts.withData = true
	}
	switch {
	case opts.jsonlSource != "":
		opts.inputMode = "jsonl"
	case opts.fromStdin:
		opts.inputMode = "stdin"
	case opts.fromFile != "":
		opts.inputMode = "file"
	default:
		opts.inputMode = "inline"
		if len(opts.inlineStepBuilders) == 0 {
			return opts, exitClassf(10, "chain requires at least one step (use --step <cmd>, positional steps, '-' for stdin, --file <path>, or --jsonl <file|->)")
		}
	}
	return opts, nil
}

// splitChainGateList splits comma-separated shorthand gates (e.g. "passed,nonempty")
// while keeping comparison expressions intact.
func splitChainGateList(raw string) []string {
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		t := strings.TrimSpace(p)
		if t != "" {
			out = append(out, t)
		}
	}
	return out
}

// splitChainLine parses one step command string using MSVC/cmd.exe rules and
// rejects unclosed double quotes so syntax mistakes fail pre-flight.
func splitChainLine(line string) ([]string, error) {
	var args []string
	var cur strings.Builder
	inArg, inQuote := false, false
	r := []rune(line)
	for i := 0; i < len(r); i++ {
		c := r[i]
		switch {
		case c == '\\':
			n := 0
			for i < len(r) && r[i] == '\\' {
				n++
				i++
			}
			if i < len(r) && r[i] == '"' {
				cur.WriteString(strings.Repeat(`\`, n/2))
				if n%2 == 1 {
					cur.WriteRune('"')
				} else {
					inQuote = !inQuote
				}
			} else {
				cur.WriteString(strings.Repeat(`\`, n))
				i--
			}
			inArg = true
		case c == '"':
			if inQuote && i+1 < len(r) && r[i+1] == '"' {
				cur.WriteRune('"')
				i++
			} else {
				inQuote = !inQuote
			}
			inArg = true
		case (c == ' ' || c == '\t') && !inQuote:
			if inArg {
				args = append(args, cur.String())
				cur.Reset()
				inArg = false
			}
		default:
			cur.WriteRune(c)
			inArg = true
		}
	}
	if inQuote {
		return nil, exitClassf(10, "unclosed double quote in chain step %q", redactCredentialText(line))
	}
	if inArg {
		args = append(args, cur.String())
	}
	return args, nil
}

// extractStepDirectives reads leading `as:<name>` / `name:<name>` and
// `require:<gate>` / `gate:<gate>` prefixes from a tokenized step line and
// strips an optional leading `filedo`/`filedo.exe` word.
func extractStepDirectives(tokens []string) (name string, gates []string, cmdArgs []string, err error) {
	idx := 0
	for idx < len(tokens) {
		tok := tokens[idx]
		low := strings.ToLower(tok)
		switch {
		case strings.HasPrefix(low, "as:") || strings.HasPrefix(low, "name:"):
			colon := strings.IndexByte(tok, ':')
			val := strings.TrimSpace(tok[colon+1:])
			if val == "" {
				return "", nil, nil, exitClassf(10, "empty step name in directive %q", tok)
			}
			if name != "" {
				return "", nil, nil, exitClassf(10, "duplicate step name directive %q", tok)
			}
			name = val
			idx++
		case strings.HasPrefix(low, "require:") || strings.HasPrefix(low, "gate:"):
			colon := strings.IndexByte(tok, ':')
			val := strings.TrimSpace(tok[colon+1:])
			if val == "" {
				return "", nil, nil, exitClassf(10, "empty gate in directive %q", tok)
			}
			gates = append(gates, splitChainGateList(val)...)
			idx++
		case idx == 0 && isFiledoProgramWord(tok):
			idx++
		default:
			cmdArgs = append([]string{}, tokens[idx:]...)
			if len(cmdArgs) > 0 && isFiledoProgramWord(cmdArgs[0]) {
				cmdArgs = cmdArgs[1:]
			}
			return name, gates, cmdArgs, nil
		}
	}
	return name, gates, nil, nil
}

func validateChainStepName(name string, stepIdx int, seen map[string]int) error {
	if name == "" {
		return nil
	}
	if !validChainStepNameRe.MatchString(name) {
		return exitClassf(10, "step %d name %q must start with a letter and contain only letters, digits, '-' or '_'", stepIdx, name)
	}
	low := strings.ToLower(name)
	switch low {
	case "prev", "last", "step", "steps":
		return exitClassf(10, "step %d name %q is reserved", stepIdx, name)
	}
	if strings.HasPrefix(low, "step") && len(low) > 4 {
		if _, err := strconv.Atoi(low[4:]); err == nil {
			return exitClassf(10, "step %d name %q collides with numbered step reference", stepIdx, name)
		}
	}
	if prevIdx, dup := seen[low]; dup {
		return exitClassf(10, "duplicate step name %q (used by steps %d and %d)", name, prevIdx, stepIdx)
	}
	seen[low] = stepIdx
	return nil
}

func parseJSONRequireField(raw json.RawMessage) ([]string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	if trimmed[0] == '"' {
		var single string
		if err := json.Unmarshal(trimmed, &single); err != nil {
			return nil, exitClassf(10, "invalid require string in chain JSON: %v", err)
		}
		return splitChainGateList(single), nil
	}
	if trimmed[0] == '[' {
		var list []string
		if err := json.Unmarshal(trimmed, &list); err != nil {
			return nil, exitClassf(10, "invalid require array in chain JSON: %v", err)
		}
		var out []string
		for _, item := range list {
			out = append(out, splitChainGateList(item)...)
		}
		return out, nil
	}
	return nil, exitClassf(10, "chain JSON require field must be a string or array of strings")
}

func buildChainStepsFromRaw(rawSteps []chainRawStep) ([]chainStepSpec, error) {
	if len(rawSteps) == 0 {
		return nil, exitClassf(10, "chain requires at least one step")
	}
	steps := make([]chainStepSpec, 0, len(rawSteps))
	priorNames := make(map[string]int)
	for i, rs := range rawSteps {
		stepIdx := i + 1
		var tokens []string
		if len(rs.args) > 0 {
			tokens = append([]string{}, rs.args...)
		} else {
			var serr error
			tokens, serr = splitChainLine(rs.rawLine)
			if serr != nil {
				return nil, serr
			}
		}
		dName, dGates, cmdArgs, derr := extractStepDirectives(tokens)
		if derr != nil {
			return nil, derr
		}
		name := rs.name
		if dName != "" {
			if name != "" {
				return nil, exitClassf(10, "step %d sets name twice (%q and %q)", stepIdx, name, dName)
			}
			name = dName
		}
		if err := validateChainStepName(name, stepIdx, priorNames); err != nil {
			return nil, err
		}
		if len(cmdArgs) == 0 {
			return nil, exitClassf(10, "step %d has no FileDO command", stepIdx)
		}
		allGateExprs := append([]string{}, dGates...)
		allGateExprs = append(allGateExprs, rs.gateExprs...)

		priorLookup := make(map[string]int, len(priorNames))
		for k, v := range priorNames {
			if v < stepIdx {
				priorLookup[k] = v
			}
		}
		parsedGates := make([]chainGate, 0, len(allGateExprs))
		for _, ge := range allGateExprs {
			g, gerr := parseChainGate(ge, stepIdx, priorLookup)
			if gerr != nil {
				return nil, gerr
			}
			parsedGates = append(parsedGates, g)
		}
		rawLine := strings.TrimSpace(rs.rawLine)
		if rawLine == "" {
			rawLine = strings.Join(redactCredentialArgs(cmdArgs), " ")
		}
		steps = append(steps, chainStepSpec{
			Index:     stepIdx,
			Name:      name,
			RawLine:   rawLine,
			Args:      cmdArgs,
			Gates:     parsedGates,
			GateExprs: allGateExprs,
		})
	}
	return steps, nil
}

func readBoundedChainInput(r io.Reader, sourceLabel string) ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(r, maxChainInputBytes+1))
	if err != nil {
		return nil, preRunError(fmt.Errorf("cannot read chain %s: %w", sourceLabel, err))
	}
	if len(raw) > maxChainInputBytes {
		return nil, exitClassf(10, "chain %s exceeds %d bytes limit", sourceLabel, maxChainInputBytes)
	}
	return raw, nil
}

func loadChainSteps(opts *chainOptions) error {
	if opts.inputMode == "inline" {
		steps, err := buildChainStepsFromRaw(opts.inlineStepBuilders)
		if err != nil {
			return err
		}
		opts.steps = steps
		return nil
	}

	var raw []byte
	var err error
	switch opts.inputMode {
	case "stdin":
		raw, err = readBoundedChainInput(chainStdin, "stdin")
		if err != nil {
			return err
		}
	case "jsonl":
		if opts.jsonlSource == "-" {
			if jsonOutputMode && chainStdin == os.Stdin && itemsStdinIsTerminal() {
				return exitClassf(10, "--jsonl - cannot read standard input from an interactive console in --json mode; pipe JSONL in or pass a file path")
			}
			raw, err = readBoundedChainInput(chainStdin, "jsonl stdin")
			if err != nil {
				return err
			}
		} else {
			f, oerr := os.Open(opts.jsonlSource)
			if oerr != nil {
				return preRunError(fmt.Errorf("cannot open chain JSONL file %q: %w", opts.jsonlSource, oerr))
			}
			raw, err = readBoundedChainInput(f, fmt.Sprintf("JSONL file %q", opts.jsonlSource))
			_ = f.Close()
			if err != nil {
				return err
			}
		}
		lines, lerr := batchLines(raw)
		if lerr != nil {
			return exitClassf(10, "cannot decode chain JSONL input: %v", lerr)
		}
		var rawSteps []chainRawStep
		for lineNo, ln := range lines {
			t := strings.TrimSpace(ln)
			if t == "" || strings.HasPrefix(t, "#") {
				continue
			}
			if !lineIsUTF8(t) {
				return exitClassf(10, "JSONL line %d: %s", lineNo+1, notUTF8Text)
			}
			if t[0] != '{' {
				return exitClassf(10, "JSONL line %d must be a JSON object", lineNo+1)
			}
			var row chainJSONLStep
			dec := json.NewDecoder(strings.NewReader(t))
			dec.DisallowUnknownFields()
			if derr := dec.Decode(&row); derr != nil {
				return exitClassf(10, "JSONL line %d is invalid: %v", lineNo+1, derr)
			}
			if err := dec.Decode(&struct{}{}); err != io.EOF {
				return exitClassf(10, "JSONL line %d has trailing data after JSON object", lineNo+1)
			}
			id := strings.TrimSpace(row.ID)
			name := strings.TrimSpace(row.Name)
			if id != "" && name != "" && id != name {
				return exitClassf(10, "JSONL line %d specifies conflicting 'id' (%q) and 'name' (%q)", lineNo+1, id, name)
			}
			if name == "" {
				name = id
			}
			rs, rerr := jsonStepToRaw(len(rawSteps)+1, chainJSONStep{
				Name:    name,
				Command: row.Command,
				Args:    row.Args,
				Require: row.Require,
				Gate:    row.Gate,
			})
			if rerr != nil {
				return exitClassf(10, "JSONL line %d: %v", lineNo+1, rerr)
			}
			rawSteps = append(rawSteps, rs)
		}
		steps, berr := buildChainStepsFromRaw(rawSteps)
		if berr != nil {
			return berr
		}
		opts.steps = steps
		return nil
	default:
		f, oerr := os.Open(opts.fromFile)
		if oerr != nil {
			return preRunError(fmt.Errorf("cannot open chain file %q: %w", opts.fromFile, oerr))
		}
		raw, err = readBoundedChainInput(f, fmt.Sprintf("file %q", opts.fromFile))
		_ = f.Close()
		if err != nil {
			return err
		}
	}

	// Strip UTF-8 BOM before checking for structured JSON.
	trimmedJSON := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}))
	if len(trimmedJSON) > 0 && (trimmedJSON[0] == '{' || trimmedJSON[0] == '[') {
		var rawSteps []chainRawStep
		if trimmedJSON[0] == '{' {
			var env chainJSONEnvelope
			if uerr := json.Unmarshal(trimmedJSON, &env); uerr != nil {
				return exitClassf(10, "invalid JSON chain input: %v", uerr)
			}
			if !opts.explicitErrorMode {
				if env.ContinueOnError != nil {
					opts.continueOnError = *env.ContinueOnError
				} else if env.StopOnError != nil {
					opts.continueOnError = !*env.StopOnError
				}
			}
			for idx, js := range env.Steps {
				rs, rerr := jsonStepToRaw(idx+1, js)
				if rerr != nil {
					return rerr
				}
				rawSteps = append(rawSteps, rs)
			}
		} else {
			var arr []chainJSONStep
			if uerr := json.Unmarshal(trimmedJSON, &arr); uerr != nil {
				return exitClassf(10, "invalid JSON chain input: %v", uerr)
			}
			for idx, js := range arr {
				rs, rerr := jsonStepToRaw(idx+1, js)
				if rerr != nil {
					return rerr
				}
				rawSteps = append(rawSteps, rs)
			}
		}
		steps, berr := buildChainStepsFromRaw(rawSteps)
		if berr != nil {
			return berr
		}
		opts.steps = steps
		return nil
	}

	lines, lerr := batchLines(raw)
	if lerr != nil {
		return exitClassf(10, "cannot decode chain input: %v", lerr)
	}
	var rawSteps []chainRawStep
	for _, ln := range lines {
		t := strings.TrimSpace(ln)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		if !lineIsUTF8(t) {
			return exitClassf(10, "step %d: %s", len(rawSteps)+1, notUTF8Text)
		}
		rawSteps = append(rawSteps, chainRawStep{rawLine: t})
	}
	steps, berr := buildChainStepsFromRaw(rawSteps)
	if berr != nil {
		return berr
	}
	opts.steps = steps
	return nil
}

func jsonStepToRaw(stepIdx int, js chainJSONStep) (chainRawStep, error) {
	hasCmd := strings.TrimSpace(js.Command) != ""
	hasArgs := len(js.Args) > 0
	if hasCmd && hasArgs {
		return chainRawStep{}, exitClassf(10, "JSON step %d must specify either 'command' or 'args', not both", stepIdx)
	}
	if !hasCmd && !hasArgs {
		return chainRawStep{}, exitClassf(10, "JSON step %d must specify 'command' or 'args'", stepIdx)
	}
	gates, gerr := parseJSONRequireField(js.Require)
	if gerr != nil {
		return chainRawStep{}, gerr
	}
	if strings.TrimSpace(js.Gate) != "" {
		gates = append(gates, splitChainGateList(js.Gate)...)
	}
	return chainRawStep{
		name:      strings.TrimSpace(js.Name),
		gateExprs: gates,
		rawLine:   js.Command,
		args:      js.Args,
	}, nil
}

// resolveChainStepRef validates and resolves a step reference (`prev`, `step<N>`,
// or a prior step name) strictly to a step index < curIdx.
func resolveChainStepRef(ref string, curIdx int, priorNames map[string]int) (int, error) {
	r := strings.TrimSpace(ref)
	low := strings.ToLower(r)
	switch {
	case low == "prev" || low == "last":
		if curIdx <= 1 {
			return 0, exitClassf(10, "step %d cannot reference %q before step 1 has run", curIdx, r)
		}
		return curIdx - 1, nil
	case strings.HasPrefix(low, "step") && len(low) > 4:
		if n, err := strconv.Atoi(low[4:]); err == nil {
			if n < 1 || n >= curIdx {
				return 0, exitClassf(10, "step %d cannot reference step %d (only earlier steps 1..%d are visible)", curIdx, n, curIdx-1)
			}
			return n, nil
		}
	}
	if n, err := strconv.Atoi(r); err == nil {
		if n < 1 || n >= curIdx {
			return 0, exitClassf(10, "step %d cannot reference step %d (only earlier steps 1..%d are visible)", curIdx, n, curIdx-1)
		}
		return n, nil
	}
	if idx, ok := priorNames[low]; ok && idx >= 1 && idx < curIdx {
		return idx, nil
	}
	return 0, exitClassf(10, "step %d references unknown or later step %q", curIdx, ref)
}

// parseChainPlaceholderExpr splits `expr` into (stepIndex, fieldPath).
// Callers only pass brace contents that contain at least one dot `.`.
func parseChainPlaceholderExpr(expr string, curIdx int, priorNames map[string]int) (int, string, error) {
	parts := strings.Split(expr, ".")
	if len(parts) < 2 {
		return 0, "", exitClassf(10, "step %d placeholder {%s} must be <step>.<field>", curIdx, expr)
	}
	for _, p := range parts {
		if strings.TrimSpace(p) == "" {
			return 0, "", exitClassf(10, "step %d placeholder {%s} has an empty segment", curIdx, expr)
		}
	}
	if strings.EqualFold(parts[0], "steps") {
		if len(parts) < 3 {
			return 0, "", exitClassf(10, "step %d placeholder {%s} must be steps.<ref>.<field>", curIdx, expr)
		}
		idx, err := resolveChainStepRef(parts[1], curIdx, priorNames)
		if err != nil {
			return 0, "", err
		}
		return idx, strings.Join(parts[2:], "."), nil
	}
	idx, err := resolveChainStepRef(parts[0], curIdx, priorNames)
	if err != nil {
		return 0, "", err
	}
	return idx, strings.Join(parts[1:], "."), nil
}

// scanChainPlaceholders validates placeholders in one argument and returns the
// synthetic argument string for preflight parsing plus whether any placeholder
// existed. Dotless `{...}` (such as Windows `\\?\Volume{guid}\`) is kept verbatim.
func scanChainPlaceholders(arg string, curIdx int, priorNames map[string]int) (synthetic string, hasPlaceholder bool, err error) {
	var b strings.Builder
	for i := 0; i < len(arg); {
		if arg[i] == '{' {
			if i+1 < len(arg) && arg[i+1] == '{' {
				b.WriteByte('{')
				i += 2
				continue
			}
			end := -1
			for j := i + 1; j < len(arg); j++ {
				if arg[j] == '{' {
					break
				}
				if arg[j] == '}' {
					end = j
					break
				}
			}
			if end > i+1 {
				expr := arg[i+1 : end]
				if strings.Contains(expr, ".") {
					if _, _, perr := parseChainPlaceholderExpr(expr, curIdx, priorNames); perr != nil {
						return "", false, perr
					}
					hasPlaceholder = true
					b.WriteString(chainPlaceholderArg)
					i = end + 1
					continue
				}
			}
		} else if arg[i] == '}' && i+1 < len(arg) && arg[i+1] == '}' {
			b.WriteByte('}')
			i += 2
			continue
		}
		b.WriteByte(arg[i])
		i++
	}
	return b.String(), hasPlaceholder, nil
}

// chainArgsUsePlanned reports whether any resolved argument is a path that an
// earlier dry-run step only planned (FILEDO-0553).
func chainArgsUsePlanned(args []string, planned map[string]bool) bool {
	if len(planned) == 0 {
		return false
	}
	for _, a := range args {
		if planned[a] {
			return true
		}
	}
	return false
}

func resolveChainStepArgs(step chainStepSpec, completed map[int]chainStepRecord, byName map[string]int) (resolved []string, hiddenPaths []string, err error) {
	resolved = make([]string, 0, len(step.Args))
	seenHidden := make(map[string]bool)
	for _, arg := range step.Args {
		var b strings.Builder
		for i := 0; i < len(arg); {
			if arg[i] == '{' {
				if i+1 < len(arg) && arg[i+1] == '{' {
					b.WriteByte('{')
					i += 2
					continue
				}
				end := -1
				for j := i + 1; j < len(arg); j++ {
					if arg[j] == '{' {
						break
					}
					if arg[j] == '}' {
						end = j
						break
					}
				}
				if end > i+1 {
					expr := arg[i+1 : end]
					if strings.Contains(expr, ".") {
						targetIdx, fieldPath, perr := parseChainPlaceholderExpr(expr, step.Index, byName)
						if perr != nil {
							return nil, nil, perr
						}
						rec, ok := completed[targetIdx]
						if !ok {
							return nil, nil, &jsonRefusalError{
								code:   10,
								reason: reasonMissingBinding,
								err:    fmt.Errorf("step %d cannot bind {%s}: step %d did not complete", step.Index, expr, targetIdx),
							}
						}
						val, isHidden, found := lookupChainField(rec, fieldPath)
						if !found || val == "" {
							return nil, nil, &jsonRefusalError{
								code:   10,
								reason: reasonMissingBinding,
								err:    fmt.Errorf("step %d cannot bind {%s}: step %d produced no %q value", step.Index, expr, targetIdx, fieldPath),
							}
						}
						if isHidden && !seenHidden[val] {
							seenHidden[val] = true
							hiddenPaths = append(hiddenPaths, val)
						}
						b.WriteString(val)
						i = end + 1
						continue
					}
				}
			} else if arg[i] == '}' && i+1 < len(arg) && arg[i+1] == '}' {
				b.WriteByte('}')
				i += 2
				continue
			}
			b.WriteByte(arg[i])
			i++
		}
		resolved = append(resolved, b.String())
	}
	return resolved, hiddenPaths, nil
}

var primaryArtifactOrder = []string{
	"archive", "container", "restored", "destination", "manifest",
	"plan", "report", "image", "zip", "sandbox", "damagedList", "testFile",
}

func formatChainNumberValue(v interface{}) (string, bool) {
	switch n := v.(type) {
	case int:
		return strconv.Itoa(n), true
	case int64:
		return strconv.FormatInt(n, 10), true
	case uint64:
		return strconv.FormatUint(n, 10), true
	case float64:
		if n == float64(int64(n)) {
			return strconv.FormatInt(int64(n), 10), true
		}
		return strconv.FormatFloat(n, 'f', -1, 64), true
	case string:
		return n, n != ""
	case bool:
		return strconv.FormatBool(n), true
	}
	return "", false
}

func lookupArtifactRole(rec chainStepRecord, role string) (val string, isHidden bool, ok bool) {
	if len(rec.Step.Artifacts) == 0 {
		return "", false, false
	}
	if v, exists := rec.Step.Artifacts[role]; exists && v != "" {
		histV := rec.HistArtifacts[role]
		return v, histV == "" || histV != v, true
	}
	for k, v := range rec.Step.Artifacts {
		if strings.EqualFold(k, role) && v != "" {
			histV := rec.HistArtifacts[k]
			return v, histV == "" || histV != v, true
		}
	}
	return "", false, false
}

func lookupChainField(rec chainStepRecord, fieldPath string) (val string, isHidden bool, ok bool) {
	fp := strings.TrimSpace(fieldPath)
	low := strings.ToLower(fp)
	switch {
	case low == "artifact":
		for _, role := range primaryArtifactOrder {
			if v, hidden, found := lookupArtifactRole(rec, role); found {
				return v, hidden, true
			}
		}
		if len(rec.Step.Artifacts) == 1 {
			for role, v := range rec.Step.Artifacts {
				if v != "" {
					histV := rec.HistArtifacts[role]
					return v, histV == "" || histV != v, true
				}
			}
		}
		return "", false, false
	case strings.HasPrefix(low, "artifacts."):
		role := fp[len("artifacts."):]
		return lookupArtifactRole(rec, role)
	case low == "runid" || low == "undo.runid":
		if rec.Step.Undo != nil && rec.Step.Undo.RunID > 0 {
			return strconv.FormatInt(rec.Step.Undo.RunID, 10), false, true
		}
		if v, exists := rec.Step.Numbers["runId"]; exists {
			if s, sok := formatChainNumberValue(v); sok && s != "0" {
				return s, false, true
			}
		}
		return "", false, false
	case low == "undo.command":
		if rec.Step.Undo != nil && rec.Step.Undo.Command != "" {
			return rec.Step.Undo.Command, false, true
		}
		return "", false, false
	case low == "undo.storage":
		if rec.Step.Undo != nil && rec.Step.Undo.Storage != "" {
			return rec.Step.Undo.Storage, false, true
		}
		return "", false, false
	case low == "detailfile":
		if rec.Step.DetailFile != "" {
			return rec.Step.DetailFile, false, true
		}
		return "", false, false
	case low == "status":
		return rec.Step.Status, false, rec.Step.Status != ""
	case low == "verdict":
		return rec.Step.Verdict, false, rec.Step.Verdict != ""
	case low == "exitcode":
		return strconv.Itoa(rec.Step.ExitCode), false, true
	case low == "verb":
		return rec.Step.Verb, false, rec.Step.Verb != ""
	case low == "reason":
		return rec.Step.Reason, false, rec.Step.Reason != ""
	case strings.HasPrefix(low, "numbers."):
		key := fp[len("numbers."):]
		return lookupMapScalar(rec.Step.Numbers, key)
	case strings.HasPrefix(low, "data."):
		key := fp[len("data."):]
		return lookupMapScalar(rec.Step.Data, key)
	}

	if v, hidden, found := lookupArtifactRole(rec, fp); found {
		return v, hidden, true
	}
	if v, _, found := lookupMapScalar(rec.Step.Numbers, fp); found {
		return v, false, true
	}
	if v, _, found := lookupMapScalar(rec.Step.Data, fp); found {
		return v, false, true
	}
	return "", false, false
}

func lookupMapScalar(m map[string]interface{}, key string) (string, bool, bool) {
	if len(m) == 0 {
		return "", false, false
	}
	if v, exists := m[key]; exists {
		s, ok := formatChainNumberValue(v)
		return s, false, ok
	}
	for k, v := range m {
		if strings.EqualFold(k, key) {
			s, ok := formatChainNumberValue(v)
			return s, false, ok
		}
	}
	return "", false, false
}

func parseChainGate(raw string, curIdx int, priorNames map[string]int) (chainGate, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return chainGate{}, exitClassf(10, "step %d has an empty gate expression", curIdx)
	}
	for _, op := range []string{"==", "!=", ">=", "<=", ">", "<"} {
		if idx := strings.Index(s, op); idx >= 0 {
			lhs := strings.TrimSpace(s[:idx])
			rhs := strings.TrimSpace(s[idx+len(op):])
			if lhs == "" || rhs == "" {
				return chainGate{}, exitClassf(10, "step %d invalid gate comparison %q", curIdx, raw)
			}
			lhs = strings.TrimSuffix(strings.TrimPrefix(lhs, "{"), "}")
			targetIdx, fieldPath, perr := parseChainPlaceholderExpr(lhs, curIdx, priorNames)
			if perr != nil {
				return chainGate{}, perr
			}
			numVal, nerr := strconv.ParseFloat(rhs, 64)
			isNum := nerr == nil
			if (op == ">" || op == ">=" || op == "<" || op == "<=") && !isNum {
				return chainGate{}, exitClassf(10, "step %d numeric gate %q requires a numeric right-hand value", curIdx, raw)
			}
			return chainGate{
				Raw:       s,
				Ref:       fmt.Sprintf("step%d", targetIdx),
				Kind:      "cmp",
				Field:     fieldPath,
				Op:        op,
				Value:     rhs,
				NumValue:  numVal,
				IsNumeric: isNum,
			}, nil
		}
	}

	ref := "prev"
	spec := s
	if strings.HasPrefix(strings.ToLower(s), "has:") {
		spec = s
	} else if colon := strings.IndexByte(s, ':'); colon > 0 {
		ref = strings.TrimSpace(s[:colon])
		spec = strings.TrimSpace(s[colon+1:])
	}
	targetIdx, err := resolveChainStepRef(ref, curIdx, priorNames)
	if err != nil {
		return chainGate{}, err
	}
	resolvedRef := fmt.Sprintf("step%d", targetIdx)
	lowSpec := strings.ToLower(spec)
	switch {
	case lowSpec == "passed":
		return chainGate{Raw: s, Ref: resolvedRef, Kind: "passed"}, nil
	case lowSpec == "done" || lowSpec == "ok":
		return chainGate{Raw: s, Ref: resolvedRef, Kind: "done"}, nil
	case lowSpec == "nonempty" || lowSpec == "non-empty":
		return chainGate{Raw: s, Ref: resolvedRef, Kind: "nonempty"}, nil
	case lowSpec == "empty":
		return chainGate{Raw: s, Ref: resolvedRef, Kind: "empty"}, nil
	case lowSpec == "has-artifact" || lowSpec == "artifact":
		return chainGate{Raw: s, Ref: resolvedRef, Kind: "has-artifact"}, nil
	case strings.HasPrefix(lowSpec, "has:"):
		role := strings.TrimSpace(spec[4:])
		if role == "" {
			return chainGate{}, exitClassf(10, "step %d gate %q requires a field or artifact name after has:", curIdx, raw)
		}
		return chainGate{Raw: s, Ref: resolvedRef, Kind: "has", Field: role}, nil
	default:
		return chainGate{}, exitClassf(10, "step %d unknown gate %q (supported: passed, done, nonempty, empty, has-artifact, has:<role>, or <ref>.<field><op><value>)", curIdx, raw)
	}
}

func chainStepItemCount(s batchStepResult) (int64, bool) {
	primaryKeys := []string{
		"matchedFiles", "matched", "duplicatesFound", "duplicateGroups",
		"filesChanged", "replacements", "archivedFiles", "copiedFiles",
		"movedFiles", "deletedFiles", "createdFolders", "hashedFiles", "restoredFiles",
		"totalFiles", "files", "entries", "count",
	}
	for _, k := range primaryKeys {
		if v, exists := s.Numbers[k]; exists {
			if n, ok := asInt64(v); ok {
				return n, true
			}
		}
	}
	if v, exists := s.Numbers["scannedFiles"]; exists {
		if n, ok := asInt64(v); ok {
			return n, true
		}
	}
	if len(s.Artifacts) > 0 {
		return int64(len(s.Artifacts)), true
	}
	if len(s.Items) > 0 {
		return int64(len(s.Items)), true
	}
	return 0, false
}

func asInt64(v interface{}) (int64, bool) {
	switch n := v.(type) {
	case int:
		return int64(n), true
	case int64:
		return n, true
	case uint64:
		return int64(n), true
	case float64:
		return int64(n), true
	}
	return 0, false
}

func evalChainGate(g chainGate, curIdx int, completed map[int]chainStepRecord, byName map[string]int) (bool, string) {
	targetIdx, err := resolveChainStepRef(g.Ref, curIdx, byName)
	if err != nil {
		return false, err.Error()
	}
	rec, ok := completed[targetIdx]
	if !ok {
		return false, fmt.Sprintf("step %d did not complete", targetIdx)
	}
	switch g.Kind {
	case "passed":
		if rec.Step.ExitCode == 0 && rec.Step.Verdict == string(VerdictPassed) {
			return true, ""
		}
		return false, fmt.Sprintf("step %d ended with verdict %q (exit %d), expected Passed", targetIdx, rec.Step.Verdict, rec.Step.ExitCode)
	case "done":
		if rec.Step.ExitCode == 0 && (rec.Step.Verdict == string(VerdictDone) || rec.Step.Verdict == string(VerdictPassed)) {
			return true, ""
		}
		return false, fmt.Sprintf("step %d ended with verdict %q (exit %d), expected Done/Passed", targetIdx, rec.Step.Verdict, rec.Step.ExitCode)
	case "nonempty":
		if rec.Step.ExitCode != 0 {
			return false, fmt.Sprintf("step %d failed (exit %d)", targetIdx, rec.Step.ExitCode)
		}
		cnt, has := chainStepItemCount(rec.Step)
		if !has || cnt <= 0 {
			return false, fmt.Sprintf("step %d matched 0 items", targetIdx)
		}
		return true, ""
	case "empty":
		if rec.Step.ExitCode != 0 {
			return false, fmt.Sprintf("step %d failed (exit %d)", targetIdx, rec.Step.ExitCode)
		}
		cnt, has := chainStepItemCount(rec.Step)
		if has && cnt > 0 {
			return false, fmt.Sprintf("step %d matched %d item(s), expected 0", targetIdx, cnt)
		}
		return true, ""
	case "has-artifact":
		if rec.Step.ExitCode != 0 {
			return false, fmt.Sprintf("step %d failed (exit %d)", targetIdx, rec.Step.ExitCode)
		}
		if _, _, found := lookupChainField(rec, "artifact"); !found {
			return false, fmt.Sprintf("step %d produced no artifact", targetIdx)
		}
		return true, ""
	case "has":
		if rec.Step.ExitCode != 0 {
			return false, fmt.Sprintf("step %d failed (exit %d)", targetIdx, rec.Step.ExitCode)
		}
		if v, _, found := lookupChainField(rec, g.Field); !found || v == "" {
			return false, fmt.Sprintf("step %d produced no %q", targetIdx, g.Field)
		}
		return true, ""
	case "cmp":
		if rec.Step.ExitCode != 0 {
			return false, fmt.Sprintf("step %d failed (exit %d)", targetIdx, rec.Step.ExitCode)
		}
		got, _, found := lookupChainField(rec, g.Field)
		if !found {
			return false, fmt.Sprintf("step %d has no field %q", targetIdx, g.Field)
		}
		if g.IsNumeric {
			if lhsNum, nerr := strconv.ParseFloat(got, 64); nerr == nil {
				switch g.Op {
				case "==":
					if lhsNum == g.NumValue {
						return true, ""
					}
				case "!=":
					if lhsNum != g.NumValue {
						return true, ""
					}
				case ">":
					if lhsNum > g.NumValue {
						return true, ""
					}
				case ">=":
					if lhsNum >= g.NumValue {
						return true, ""
					}
				case "<":
					if lhsNum < g.NumValue {
						return true, ""
					}
				case "<=":
					if lhsNum <= g.NumValue {
						return true, ""
					}
				}
				return false, fmt.Sprintf("%s=%s did not satisfy %s %s", g.Field, got, g.Op, g.Value)
			}
		}
		switch g.Op {
		case "==":
			if strings.EqualFold(got, g.Value) {
				return true, ""
			}
		case "!=":
			if !strings.EqualFold(got, g.Value) {
				return true, ""
			}
		default:
			return false, fmt.Sprintf("%s=%q is not numeric for operator %s", g.Field, got, g.Op)
		}
		return false, fmt.Sprintf("%s=%q did not satisfy %s %q", g.Field, got, g.Op, g.Value)
	}
	return false, "unknown gate"
}

func preflightChainSteps(opts *chainOptions) error {
	if isAtomicMode() && opts.continueOnError {
		return exitClassf(10, "--atomic cannot be combined with --continue-on-error on chain")
	}

	priorNames := make(map[string]int)
	for _, step := range opts.steps {
		synthArgs := make([]string, len(step.Args))
		isPlaceholderArg := make([]bool, len(step.Args))
		for i, a := range step.Args {
			s, hp, perr := scanChainPlaceholders(a, step.Index, priorNames)
			if perr != nil {
				return perr
			}
			synthArgs[i] = s
			isPlaceholderArg[i] = hp
		}
		if err := preflightOneChainStep(step.Index, step.Args, synthArgs, isPlaceholderArg); err != nil {
			return err
		}
		if step.Name != "" {
			priorNames[strings.ToLower(step.Name)] = step.Index
		}
	}
	return nil
}

// preflightChainArchiveArgs checks an archive step with the parser handleArchiveCommand
// picks for it: a .tar.gz, a reserved subcommand (add, extract, list, test) or a pack.
func preflightChainArchiveArgs(args []string) error {
	var err error
	switch {
	case tarGzEntryRequested(args) || (!isArchiveEntrySubcommand(args) && tarGzCreateRequested(args)):
		_, err = parseTarGzArgs(args)
	case gzExtractRequested(args):
		_, err = parseGzExtractArgs(args)
	case !isArchiveEntrySubcommand(args):
		_, err = parseArchiveArgs(args)
	case args[0] == "add":
		var ao *archiveAddOpts
		ao, err = parseArchiveAddArgs(args)
		if err == nil && ao.stdin {
			err = exitClassf(10, "archive add --stdin cannot read standard input inside a chain; pass a file")
		}
	default:
		_, err = parseArchiveEntryArgs(args)
	}
	return err
}

func preflightOneChainStep(stepIdx int, origArgs, synthArgs []string, isPlaceholder []bool) error {
	for _, a := range origArgs {
		low := strings.ToLower(a)
		key, _, _ := splitFlagToken(low)
		switch key {
		case "--json", "--receipt", "-receipt", "--events", "--stop-file", "--pause", "-pause", "/pause", "--no-ui", "--logon-task":
			return exitClassf(10, "step %d: %s applies to the outer filedo chain command, not to an individual step", stepIdx, key)
		}
	}

	origArgs, synthArgs, isPlaceholder, err := expandChainStepItems(stepIdx, origArgs, synthArgs, isPlaceholder)
	if err != nil {
		return err
	}

	stripped, dryOpts, err := extractDryRunFlags(synthArgs)
	if err != nil {
		return exitClassf(10, "step %d: %v", stepIdx, err)
	}
	stripped, _, err = extractLockRetryFlags(stripped)
	if err != nil {
		return exitClassf(10, "step %d: %v", stepIdx, err)
	}
	stripped, atomicOpts, err := extractAtomicFlags(stripped)
	if err != nil {
		return exitClassf(10, "step %d: %v", stepIdx, err)
	}
	stripped, gCaps, err := extractGuardrailFlags(stripped)
	if err != nil {
		return exitClassf(10, "step %d: %v", stepIdx, err)
	}
	stripped, rOpts, err := extractResumeFlags(stripped)
	if err != nil {
		return exitClassf(10, "step %d: %v", stepIdx, err)
	}
	stripped, lineModes, err := extractRunModeFlags(stripped)
	if err != nil {
		return exitClassf(10, "step %d: %v", stepIdx, err)
	}
	if _, err := pendingRunModes.Merge(lineModes); err != nil {
		return exitClassf(10, "step %d: %v", stepIdx, err)
	}
	if len(stripped) == 0 {
		return exitClassf(10, "step %d has no command", stepIdx)
	}

	if err := preflightChainStepCredentials(stepIdx, origArgs); err != nil {
		return err
	}

	if isAtomicMode() && !isDryRun() && !dryOpts.DryRun {
		if aerr := preflightAtomicStepArgs(fmt.Sprintf("step %d", stepIdx), synthArgs); aerr != nil {
			return aerr
		}
	}

	first := stripped[0]
	lower := strings.ToLower(first)
	if isHelpWord(first) {
		return exitClassf(10, "step %d: help cannot run inside a chain", stepIdx)
	}
	if isAppCommandWord(first) {
		return exitClassf(10, "step %d: %s is a window command and cannot run inside a chain", stepIdx, lower)
	}
	if isProbeWord(first) {
		return exitClassf(10, "step %d: %s answers about FileDO itself and cannot run inside a chain", stepIdx, lower)
	}

	// Target-first fdsec (`<target> secure|unsecure|reveal ...`)
	if len(stripped) >= 2 && isFdsecOp(stripped[1]) {
		op := canonicalFdsecOp(stripped[1])
		if gCaps.any() {
			return exitClassf(10, "step %d: %v", stepIdx, refuseUnsupportedGuardrails("container", gCaps))
		}
		if rOpts.Any() && op == "reveal" {
			return exitClassf(10, "step %d: %v", stepIdx, refuseUnsupportedResume("reveal", rOpts))
		}
		if dryOpts.PlanOut != "" {
			return exitClassf(10, "step %d: --plan-out is not supported on %s", stepIdx, op)
		}
		if _, perr := parseFdsecArgs(stripped[2:], op); perr != nil {
			return exitClassf(10, "step %d: %v", stepIdx, perr)
		}
		if err := preflightChainProtectedTargets(stepIdx, op, origArgs, isPlaceholder); err != nil {
			return err
		}
		return nil
	}

	// Target-first vd (`<file.fdd> <verb> ...`)
	if vdClaims(stripped) {
		if gCaps.any() {
			return exitClassf(10, "step %d: %v", stepIdx, refuseUnsupportedGuardrails("container", gCaps))
		}
		if dryOpts.PlanOut != "" {
			return exitClassf(10, "step %d: --plan-out is not supported on vd", stepIdx)
		}
		return nil
	}

	verb := verbOf(first)
	if verb == "" {
		if contains(list_of_flags_for_wipe, lower) {
			return exitClassf(10, "step %d: wipe takes its target first: <target> wipe [--force]", stepIdx)
		}
		if len(stripped) >= 2 && isOperationWord(stripped[1]) {
			opName, _ := canonicalGenericOp(stripped[1], stripped[2:])
			if gerr := refuseUnsupportedGuardrails(opName, gCaps); gerr != nil {
				return exitClassf(10, "step %d: %v", stepIdx, gerr)
			}
			if rOpts.Any() {
				return exitClassf(10, "step %d: %v", stepIdx, refuseUnsupportedResume(opName, rOpts))
			}
			if strings.EqualFold(stripped[1], "wipe") || strings.EqualFold(stripped[1], "w") {
				if atomicOpts.Atomic {
					return refuseAtomicIrreversible("wipe", "wiped data cannot be rolled back")
				}
				if err := preflightChainProtectedTargets(stepIdx, "wipe", origArgs, isPlaceholder); err != nil {
					return err
				}
			}
			return nil
		}
		if len(stripped) == 1 && looksLikeChainPathTarget(first, isPlaceholder) {
			if gerr := refuseUnsupportedGuardrails("info", gCaps); gerr != nil {
				return exitClassf(10, "step %d: %v", stepIdx, gerr)
			}
			if rOpts.Any() {
				return exitClassf(10, "step %d: %v", stepIdx, refuseUnsupportedResume("info", rOpts))
			}
			return nil
		}
		return exitClassf(10, "step %d: unknown command %q; chain runs only built-in FileDO commands, never external programs", stepIdx, first)
	}

	if verb == "ui" || verb == "dm" {
		return exitClassf(10, "step %d: cannot launch GUI window (%s) from a chain", stepIdx, verb)
	}

	if verb != "device" && verb != "folder" && verb != "file" && verb != "network" {
		capVerb := verb
		if verb == "fetch" && len(stripped) >= 2 {
			capVerb = "fetch " + strings.ToLower(stripped[1])
		}
		if gerr := refuseUnsupportedGuardrails(capVerb, gCaps); gerr != nil {
			return exitClassf(10, "step %d: %v", stepIdx, gerr)
		}
		if verb != "fdsec" && verb != "vd" && verb != "backup" {
			if rerr := refuseUnsupportedResume(verb, rOpts); rerr != nil {
				return exitClassf(10, "step %d: %v", stepIdx, rerr)
			}
		}
	}

	rest := stripped[1:]
	mergedModes, _ := pendingRunModes.Merge(lineModes)
	if !mergedModes.IsDefault() {
		modeOp := verb
		switch verb {
		case "copy":
			modeOp = "auto-copy"
		case "backup":
			if len(rest) >= 1 && strings.EqualFold(rest[0], "verify") {
				modeOp = "backup verify"
			}
		case "hash":
			if ho, herr := parseHashArgs(rest); herr == nil && ho.writePath != "" {
				modeOp = "hash-write"
			}
		case "replace-text":
			if dryOpts.DryRun {
				modeOp = "replace-text-dry-run"
			}
		}
		if modeOp != "device" && modeOp != "folder" && modeOp != "file" && modeOp != "network" && modeOp != "fdsec" && modeOp != "vd" {
			if verr := validateRunModes(modeOp, mergedModes); verr != nil {
				return exitClassf(10, "step %d: %v", stepIdx, verr)
			}
		}
	}

	switch verb {
	case "device", "folder", "file", "network":
		if len(rest) == 0 {
			return exitClassf(10, "step %d: %s requires a target path", stepIdx, verb)
		}
		if rerr := refuseUnsupportedResume(verb, rOpts); rerr != nil {
			return exitClassf(10, "step %d: %v", stepIdx, rerr)
		}
		opName := "info"
		if len(rest) >= 2 && isOperationWord(rest[1]) {
			opName, _ = canonicalGenericOp(rest[1], rest[2:])
		}
		if gerr := refuseUnsupportedGuardrails(opName, gCaps); gerr != nil {
			return exitClassf(10, "step %d: %v", stepIdx, gerr)
		}
		if len(rest) >= 2 && (strings.EqualFold(rest[1], "wipe") || strings.EqualFold(rest[1], "w")) {
			if err := preflightChainProtectedTargets(stepIdx, "wipe", origArgs, isPlaceholder); err != nil {
				return err
			}
		}
	case "backup":
		if len(rest) >= 1 && strings.EqualFold(rest[0], "verify") {
			if _, perr := parseBackupVerifyArgs(rest[1:]); perr != nil {
				return exitClassf(10, "step %d: %v", stepIdx, perr)
			}
		} else {
			if isBackupSetLine(rest) {
				if _, perr := parseBackupSetArgs(rest[1:]); perr != nil {
					return exitClassf(10, "step %d: %v", stepIdx, perr)
				}
			} else if _, perr := parseBackupArgs("backup", rest); perr != nil {
				return exitClassf(10, "step %d: %v", stepIdx, perr)
			}
		}
	case "restore":
		if _, perr := parseBackupArgs("restore", rest); perr != nil {
			return exitClassf(10, "step %d: %v", stepIdx, perr)
		}
		if err := preflightChainProtectedTargets(stepIdx, "restore", origArgs, isPlaceholder); err != nil {
			return err
		}
	case "archive":
		if perr := preflightChainArchiveArgs(rest); perr != nil {
			return exitClassf(10, "step %d: %v", stepIdx, perr)
		}
		if err := preflightChainProtectedTargets(stepIdx, "archive", origArgs, isPlaceholder); err != nil {
			return err
		}
	case "select":
		if _, perr := parseSelectArgs(rest, time.Now()); perr != nil {
			return exitClassf(10, "step %d: %v", stepIdx, perr)
		}
		if err := preflightChainProtectedTargets(stepIdx, "select", origArgs, isPlaceholder); err != nil {
			return err
		}
	case "list":
		if _, perr := parseListArgs(rest, time.Now()); perr != nil {
			return exitClassf(10, "step %d: %v", stepIdx, perr)
		}
	case "sizes":
		if _, perr := parseSizesArgs(rest); perr != nil {
			return exitClassf(10, "step %d: %v", stepIdx, perr)
		}
	case "hash":
		if _, perr := parseHashArgs(rest); perr != nil {
			return exitClassf(10, "step %d: %v", stepIdx, perr)
		}
	case "exists":
		if _, _, perr := parseExistsArgs(rest); perr != nil {
			return exitClassf(10, "step %d: %v", stepIdx, perr)
		}
	case "wait":
		if _, perr := parseWaitArgs(rest); perr != nil {
			return exitClassf(10, "step %d: %v", stepIdx, perr)
		}
	case "text-info":
		if _, perr := parseTextInfoArgs(rest); perr != nil {
			return exitClassf(10, "step %d: %v", stepIdx, perr)
		}
	case "read-text":
		ro, perr := parseReadTextArgs(rest)
		if perr != nil {
			return exitClassf(10, "step %d: %v", stepIdx, perr)
		}
		if ro.rangesStdin {
			return exitClassf(10, "step %d: read-text --ranges-stdin cannot read standard input inside a chain", stepIdx)
		}
	case "write-text":
		wo, perr := parseWriteTextArgs(rest)
		if perr != nil {
			return exitClassf(10, "step %d: %v", stepIdx, perr)
		}
		if wo.writesFrom == "-" {
			return exitClassf(10, "step %d: write-text --writes-from - cannot read standard input inside a chain; pass a manifest file", stepIdx)
		}
		if wo.target != "" && wo.target != chainPlaceholderArg && !(strings.Contains(wo.target, "{") && strings.Contains(wo.target, "}")) {
			if _, nerr := normalizeWriteTextTarget(wo.target); nerr != nil {
				return fmt.Errorf("step %d: %w", stepIdx, nerr)
			}
		}
		if wo.writesFrom == "" {
			if err := checkConcreteProtectedPaths(stepIdx, []string{wo.target}, origArgs, isPlaceholder); err != nil {
				return err
			}
		}
	case "find-text":
		if _, perr := parseFindTextArgs(rest, inspectNow()); perr != nil {
			return exitClassf(10, "step %d: %v", stepIdx, perr)
		}
	case "replace-text":
		ro, perr := parseReplaceTextArgs(rest)
		if perr != nil {
			return exitClassf(10, "step %d: %v", stepIdx, perr)
		}
		if ro.planSource == "-" {
			return exitClassf(10, "step %d: replace-text --plan - cannot read standard input inside a chain; pass a plan file", stepIdx)
		}
		if err := preflightChainProtectedTargets(stepIdx, "replace-text", origArgs, isPlaceholder); err != nil {
			return err
		}
	case "rehash":
		if _, perr := parseRehashArgs(rest); perr != nil {
			return exitClassf(10, "step %d: %v", stepIdx, perr)
		}
		if err := preflightChainProtectedTargets(stepIdx, "rehash", origArgs, isPlaceholder); err != nil {
			return err
		}
	case "from":
		if _, _, perr := parseBatchArgs(rest); perr != nil {
			return exitClassf(10, "step %d: %v", stepIdx, perr)
		}
	case "chain":
		if batchDepth+1 >= maxBatchDepth {
			return usagef("chain nests more than %d deep; refusing step %d", maxBatchDepth, stepIdx)
		}
		if _, perr := parseChainArgs(rest); perr != nil {
			return exitClassf(10, "step %d: %v", stepIdx, perr)
		}
	case "copy", "fastcopy", "synccopy", "balanced", "maxcopy", "smartcopy", "safecopy":
		if len(rest) < 2 {
			return exitClassf(10, "step %d: %s requires source and target paths", stepIdx, verb)
		}
		extras := rest[2:]
		// Three or more paths are many items into one folder (copy_many.go).
		if pos, more := splitCopyPositionals(rest); len(pos) >= 3 {
			extras = more
		}
		saved := snapshotCopyFlags()
		perr := parseCopyFlags(verb, extras)
		restoreCopyFlags(saved)
		if perr != nil {
			return exitClassf(10, "step %d: %v", stepIdx, perr)
		}
	case "compare":
		if len(rest) < 2 {
			return exitClassf(10, "step %d: compare requires source and target paths", stepIdx)
		}
	case "check":
		if len(rest) < 1 {
			return exitClassf(10, "step %d: check requires a folder or file path", stepIdx)
		}
	case "delete":
		targets, derr := preflightDeleteTargets(stepIdx, rest)
		if derr != nil {
			return derr
		}
		if err := checkConcreteProtectedPaths(stepIdx, targets, origArgs, isPlaceholder); err != nil {
			return err
		}
	case "mkdir":
		mOpts, merr := parseMkdirArgs(rest)
		if merr != nil {
			return exitClassf(10, "step %d: %v", stepIdx, merr)
		}
		for _, t := range mOpts.targets {
			if t == "" || t == chainPlaceholderArg || (strings.Contains(t, "{") && strings.Contains(t, "}")) {
				continue
			}
			if _, nerr := normalizeMkdirTarget(t); nerr != nil {
				return fmt.Errorf("step %d: %w", stepIdx, nerr)
			}
		}
		if err := checkConcreteProtectedPaths(stepIdx, mOpts.targets, origArgs, isPlaceholder); err != nil {
			return err
		}
	case "move":
		sources, merr := preflightMoveSources(stepIdx, rest)
		if merr != nil {
			return merr
		}
		if err := checkConcreteProtectedPaths(stepIdx, sources, origArgs, isPlaceholder); err != nil {
			return err
		}
	case "fdsec":
		if len(rest) < 1 {
			return exitClassf(10, "step %d: fdsec requires a subcommand", stepIdx)
		}
		sub := strings.ToLower(rest[0])
		switch sub {
		case "info", "verify":
			if len(rest) < 2 {
				return exitClassf(10, "step %d: fdsec %s requires a container path", stepIdx, sub)
			}
			if _, perr := parseFdsecArgs(rest[2:], sub); perr != nil {
				return exitClassf(10, "step %d: %v", stepIdx, perr)
			}
		case "register", "unregister":
		default:
			return exitClassf(10, "step %d: unknown fdsec subcommand %q", stepIdx, rest[0])
		}
	case "vd":
		if len(rest) < 1 {
			return exitClassf(10, "step %d: vd requires a subcommand", stepIdx)
		}
		if _, ok := vdVerbOf(strings.ToLower(rest[0])); !ok {
			return exitClassf(10, "step %d: unknown vd subcommand %q", stepIdx, rest[0])
		}
	case "check-duplicates":
		if len(rest) < 1 || !strings.EqualFold(rest[0], "from") {
			return exitClassf(10, "step %d: check-duplicates verb-first form requires 'from list <file>'", stepIdx)
		}
	}

	if dryOpts.PlanOut != "" {
		switch verb {
		case "from", "chain", "hist", "check", "undo", "query", "list", "select", "sizes", "exists", "hash", "text-info", "read-text", "write-text", "find-text", "wait", "watch", "tail", "backup", "rehash", "replace-text", "archive":
			return exitClassf(10, "step %d: --plan-out is not supported on %s", stepIdx, verb)
		}
	}
	return nil
}

func canonicalFdsecOp(word string) string {
	switch strings.ToLower(word) {
	case "secure", "sec":
		return "secure"
	case "unsecure", "uns", "unsec":
		return "unsecure"
	case "reveal", "rev":
		return "reveal"
	default:
		return strings.ToLower(word)
	}
}

func looksLikeChainPathTarget(first string, isPlaceholder []bool) bool {
	if len(isPlaceholder) > 0 && isPlaceholder[0] {
		return true
	}
	if strings.HasPrefix(first, `\\`) || strings.HasPrefix(first, "//") {
		return true
	}
	if isASCIILetter(first) || driveRootSpelling.MatchString(first) {
		return true
	}
	return strings.ContainsAny(first, `.:\/`)
}

func preflightDeleteTargets(stepIdx int, args []string) ([]string, error) {
	var targets []string
	endOpts := false
	for _, arg := range args {
		if !endOpts && arg == "--" {
			endOpts = true
			continue
		}
		if !endOpts {
			low := strings.ToLower(arg)
			switch low {
			case "--yes", "-y", "--force", "/y", "--permanent", "--no-undo", "--empty-only", "--allow-missing", "--if-exists", "--ignore-missing", "--contents-only", "nohist", "no_history":
				continue
			}
			if strings.HasPrefix(arg, "-") {
				return nil, exitClassf(10, "step %d: unknown option %q for delete", stepIdx, arg)
			}
		}
		targets = append(targets, arg)
	}
	if len(targets) == 0 {
		return nil, exitClassf(10, "step %d: delete requires at least one target", stepIdx)
	}
	return targets, nil
}

func preflightMoveSources(stepIdx int, args []string) ([]string, error) {
	var pos []string
	endOpts := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if !endOpts && arg == "--" {
			endOpts = true
			continue
		}
		if !endOpts {
			if isFlag, _, _ := isConflictFlagToken(arg); isFlag {
				if _, perr := consumeConflictFlag(args, &i); perr != nil {
					return nil, exitClassf(10, "step %d: %v", stepIdx, perr)
				}
				continue
			}
			low := strings.ToLower(arg)
			switch low {
			case "--yes", "-y", "--force", "/y", "--resume", "--reset", "--replace", "replace", "--rename", "--permanent", "--no-undo",
				copyKeepFolderDatesFlag, "-keep-folder-dates", "nohist", "no_history":
				continue
			}
			if strings.HasPrefix(arg, "-") {
				return nil, exitClassf(10, "step %d: unknown option %q for move", stepIdx, arg)
			}
		}
		pos = append(pos, arg)
	}
	if len(pos) < 2 {
		return nil, exitClassf(10, "step %d: move requires source(s) and destination", stepIdx)
	}
	if len(pos) >= 3 && strings.EqualFold(pos[len(pos)-2], "to") {
		return pos[:len(pos)-2], nil
	}
	return pos[:len(pos)-1], nil
}

func preflightChainStepCredentials(stepIdx int, origArgs []string) error {
	for _, tok := range origArgs {
		if strings.Contains(tok, "{") && strings.Contains(tok, "}") {
			continue
		}
		cred, ok := credentialToken(tok)
		if !ok {
			continue
		}
		switch cred.src {
		case "pf", "k":
			if strings.TrimSpace(cred.val) == "" {
				return exitClassf(10, "step %d: credential file token %q has an empty path", stepIdx, tok)
			}
			info, err := os.Stat(cred.val)
			if err != nil {
				return preRunError(fmt.Errorf("step %d: credential file %q is not accessible: %w", stepIdx, cred.val, err))
			}
			if info.IsDir() {
				return exitClassf(10, "step %d: credential path %q is a directory", stepIdx, cred.val)
			}
		case "pe":
			if strings.TrimSpace(cred.val) == "" {
				return exitClassf(10, "step %d: environment credential token %q has an empty variable name", stepIdx, tok)
			}
			fdsecConsumedEnvMu.Lock()
			v, known := fdsecConsumedEnv[strings.ToUpper(cred.val)]
			fdsecConsumedEnvMu.Unlock()
			if !known {
				v, known = os.LookupEnv(cred.val)
			}
			if !known {
				return exitClassf(10, "step %d: environment variable %s is not set", stepIdx, cred.val)
			}
			if v == "" {
				return exitClassf(10, "step %d: environment variable %s is empty", stepIdx, cred.val)
			}
		}
	}
	return nil
}

func preflightChainProtectedTargets(stepIdx int, op string, origArgs []string, isPlaceholder []bool) error {
	var candidates []string
	switch op {
	case "wipe", "secure", "unsecure":
		if len(origArgs) > 0 && !(len(isPlaceholder) > 0 && isPlaceholder[0]) {
			candidates = append(candidates, origArgs[0])
		}
	case "restore":
		hasDel := false
		for _, a := range origArgs[1:] {
			if strings.EqualFold(a, "del") || strings.EqualFold(a, "delete") {
				hasDel = true
				break
			}
		}
		if hasDel && len(origArgs) >= 2 && !(len(isPlaceholder) > 1 && isPlaceholder[1]) {
			candidates = append(candidates, origArgs[1])
		}
	case "archive":
		hasMut := false
		for _, a := range origArgs[1:] {
			low := strings.ToLower(a)
			if low == "del" || low == "delete" || low == "--del" || low == "--delete" || low == "--delete-sources" ||
				low == "wipe" || low == "--wipe" || low == "--wipe-sources" {
				hasMut = true
				break
			}
		}
		if hasMut {
			if parsed, err := parseArchiveArgs(origArgs[1:]); err == nil {
				candidates = append(candidates, parsed.rawSources...)
			}
		}
	case "rehash":
		if parsed, err := parseRehashArgs(origArgs[1:]); err == nil {
			candidates = append(candidates, parsed.src)
		}
	case "replace-text":
		if parsed, err := parseReplaceTextArgs(origArgs[1:]); err == nil {
			candidates = append(candidates, parsed.targets...)
		}
	case "select":
		if parsed, err := parseSelectArgs(origArgs[1:], time.Now()); err == nil && selectActionIsDestructive(parsed) && !parsed.hasFilter {
			candidates = append(candidates, parsed.target)
		}
	}
	return checkConcreteProtectedPaths(stepIdx, candidates, origArgs, isPlaceholder)
}

func checkConcreteProtectedPaths(stepIdx int, paths, origArgs []string, isPlaceholder []bool) error {
	placeholderSet := make(map[string]bool)
	for i, a := range origArgs {
		if i < len(isPlaceholder) && isPlaceholder[i] {
			placeholderSet[a] = true
		}
	}
	var protection wipeProtection // read once for all of them
	for _, p := range paths {
		if p == "" || p == chainPlaceholderArg || placeholderSet[p] || (strings.Contains(p, "{") && strings.Contains(p, "}")) {
			continue
		}
		checkPath := p
		if strings.ContainsAny(p, "*?") {
			checkPath = filepath.Dir(p)
		}
		abs, aerr := filepath.Abs(checkPath)
		if aerr == nil {
			checkPath = abs
		}
		if err := protection.checkUndoProtectedPath(checkPath); err != nil {
			return fmt.Errorf("step %d: %w", stepIdx, err)
		}
	}
	return nil
}

func appendSkippedChainSteps(stepsSpecs []chainStepSpec, steps []batchStepResult, verdict Verdict, exitCode int, reason, msg string) ([]batchStepResult, int) {
	added := 0
	for _, spec := range stepsSpecs {
		added++
		steps = append(steps, batchStepResult{
			Step:      spec.Index,
			Name:      spec.Name,
			Command:   strings.Join(redactCredentialArgs(spec.Args), " "),
			Verb:      canonicalBatchVerb(spec.Args),
			Status:    "skipped",
			Verdict:   string(verdict),
			ExitCode:  exitCode,
			Reason:    reason,
			Message:   msg,
			Gates:     spec.GateExprs,
			ElapsedMs: 0,
		})
	}
	return steps, added
}

func handleChainCommand(rest []string, hl *HistoryLogger) error {
	opts, parseErr := parseChainArgs(rest)
	targetLabel := "inline"
	switch opts.inputMode {
	case "stdin":
		targetLabel = "stdin"
	case "file":
		targetLabel = opts.fromFile
	case "jsonl":
		if opts.jsonlSource == "-" {
			targetLabel = "stdin"
		} else {
			targetLabel = opts.jsonlSource
		}
	}
	hl.SetCommand("chain", targetLabel, "chain")
	beginRun(runActs, "chain", targetLabel, append([]string{"chain"}, rest...))

	if parseErr != nil {
		return parseErr
	}
	if err := refusePlanOutUnsupported("chain"); err != nil {
		return err
	}
	if opts.noUndo {
		if aerr := refuseAtomicWithPermanent("chain"); aerr != nil {
			return aerr
		}
	}
	restoreModes, rmErr := applyPendingRunModes("chain")
	if rmErr != nil {
		return rmErr
	}
	defer restoreModes()

	var detailPath string
	if opts.detailFile != "" {
		var derr error
		detailPath, derr = validateBatchDetailPath(opts.detailFile, opts.overwrite)
		if derr != nil {
			return derr
		}
	}

	if batchDepth >= maxBatchDepth {
		return usagef("chain nests more than %d deep; refusing", maxBatchDepth)
	}
	var fileKey string
	var absFile string
	sourceFile := opts.fromFile
	if opts.inputMode == "jsonl" && opts.jsonlSource != "-" {
		sourceFile = opts.jsonlSource
	}
	if sourceFile != "" {
		abs, aerr := filepath.Abs(sourceFile)
		if aerr != nil {
			abs = sourceFile
		}
		absFile = abs
		fileKey = strings.ToLower(filepath.Clean(abs))
		if batchOpen[fileKey] {
			return usagef("%s is already running (it includes itself); refusing to run it again", sourceFile)
		}
		batchOpen[fileKey] = true
	}
	batchDepth++
	// Retention must keep every step's journal until the chain's own run pins them (FILEDO-0921).
	releaseUndoRuns := collectUndoRuns()
	defer releaseUndoRuns()
	defer func() {
		if fileKey != "" {
			delete(batchOpen, fileKey)
		}
		batchDepth--
	}()

	if err := loadChainSteps(&opts); err != nil {
		return err
	}
	if err := bindChainItems(&opts); err != nil {
		return err
	}
	if err := preflightChainSteps(&opts); err != nil {
		if isAtomicMode() && !isDryRun() && jsonRefusalReason(err) == reasonCannotUndo {
			recordAtomicPreflightFailure(targetLabel, err)
		}
		return err
	}

	if isDryRun() {
		fmt.Println("Dry run (chain): simulating commands without modifying disk.")
	}

	stopOnError := !opts.continueOnError || isAtomicMode()
	totalSteps := len(opts.steps)
	executedCount := 0
	succeededCount := 0
	failedCount := 0
	stoppedCount := 0
	skippedCount := 0
	gateFailedCount := 0
	stoppedOnError := false
	stoppedOnGate := false
	failedStep := 0
	gateFailedStep := 0
	lastGateMsg := ""

	// Named before the first step runs (FILEDO-0427).
	var gaps []chainUndoGap
	journalArchive := map[int]bool{}
	if !opts.noUndo {
		gaps, journalArchive = chainUndoGaps(opts.steps)
	}
	for _, g := range gaps {
		line := fmt.Sprintf("Cannot be undone: step %d (%s) - %s", g.Step, g.Command, g.Reason)
		fmt.Println(line)
		EmitNoteEvent(line)
	}

	completed := make(map[int]chainStepRecord, totalSteps)
	byName := make(map[string]int, totalSteps)
	plannedArtifacts := make(map[string]bool)
	outputs := make(map[string]interface{})
	steps := make([]batchStepResult, 0, totalSteps)

	for i, spec := range opts.steps {
		if runStopRequested() {
			var add int
			steps, add = appendSkippedChainSteps(opts.steps[i:], steps, VerdictStopped, 16, "stopped", "")
			skippedCount += add
			break
		}
		if guardTimeBudgetExpired() {
			var add int
			steps, add = appendSkippedChainSteps(opts.steps[i:], steps, VerdictNotProven, 2, "max-duration limit reached", "")
			skippedCount += add
			break
		}

		// Evaluate fail-closed result gates before resolving or executing the step.
		gatePassed := true
		gateMsg := ""
		for _, g := range spec.Gates {
			ok, detail := evalChainGate(g, spec.Index, completed, byName)
			if !ok {
				gatePassed = false
				gateMsg = fmt.Sprintf("gate %q not met: %s", g.Raw, detail)
				break
			}
		}
		if !gatePassed {
			gateFailedCount++
			skippedCount++
			lastGateMsg = gateMsg
			steps = append(steps, batchStepResult{
				Step:      spec.Index,
				Name:      spec.Name,
				Command:   strings.Join(redactCredentialArgs(spec.Args), " "),
				Verb:      canonicalBatchVerb(spec.Args),
				Status:    "skipped",
				Verdict:   string(VerdictNotProven),
				ExitCode:  0,
				Reason:    reasonGateNotMet,
				Message:   gateMsg,
				Gates:     spec.GateExprs,
				ElapsedMs: 0,
			})
			fmt.Printf("\n[%d] Skipped (%s): %s\n", spec.Index, reasonGateNotMet, gateMsg)
			if stopOnError {
				stoppedOnGate = true
				gateFailedStep = spec.Index
				if i+1 < len(opts.steps) {
					var add int
					steps, add = appendSkippedChainSteps(opts.steps[i+1:], steps, VerdictNotProven, 0, reasonGateNotMet, gateMsg)
					skippedCount += add
				}
				break
			}
			continue
		}

		resolvedArgs, hiddenPaths, bindErr := resolveChainStepArgs(spec, completed, byName)
		if bindErr != nil {
			failedCount++
			executedCount++
			redactedCmd := strings.Join(redactCredentialArgs(spec.Args), " ")
			steps = append(steps, batchStepResult{
				Step:      spec.Index,
				Name:      spec.Name,
				Command:   redactedCmd,
				Verb:      canonicalBatchVerb(spec.Args),
				Status:    "refused",
				Verdict:   string(VerdictNotProven),
				ExitCode:  10,
				Reason:    reasonMissingBinding,
				Message:   bindErr.Error(),
				Gates:     spec.GateExprs,
				ElapsedMs: 0,
			})
			runFailure(bindErr)
			runItem("failed", redactedCmd, bindErr.Error())
			if stopOnError {
				stoppedOnError = true
				failedStep = spec.Index
				if i+1 < len(opts.steps) {
					var add int
					steps, add = appendSkippedChainSteps(opts.steps[i+1:], steps, VerdictNotProven, 0, "prior-step-failed", "")
					skippedCount += add
				}
				break
			}
			continue
		}

		// A dry run writes nothing, so a step bound to a planned artifact has no
		// real input to preview against: show the resolved command and go on.
		if isDryRun() && chainArgsUsePlanned(resolvedArgs, plannedArtifacts) {
			executedCount++
			succeededCount++
			cmdLine := strings.Join(redactCredentialArgs(resolvedArgs), " ")
			status, reason := machineStatusAndReason(VerdictDone, 0, "", "", false)
			fmt.Printf("\n[%d] Dry run: would execute (bound to a planned artifact): %s\n", spec.Index, cmdLine)
			plannedRes := batchStepResult{
				Step:    spec.Index,
				Name:    spec.Name,
				Command: cmdLine,
				Verb:    canonicalBatchVerb(resolvedArgs),
				Status:  status,
				Verdict: string(VerdictDone),
				Reason:  reason,
				Message: "dry run: input is an artifact an earlier step would create; not previewed further",
				Gates:   spec.GateExprs,
			}
			steps = append(steps, plannedRes)
			completed[spec.Index] = chainStepRecord{Step: plannedRes, Name: spec.Name}
			if spec.Name != "" {
				byName[strings.ToLower(spec.Name)] = spec.Index
			}
			continue
		}

		executedCount++
		notef("\n[%d] Executing: %s\n", spec.Index, strings.Join(redactCredentialArgs(resolvedArgs), " "))
		leaveStep := enterChainStep(spec.Index, totalSteps, canonicalBatchVerb(resolvedArgs))
		outerJournal := chainJournalArchive
		chainJournalArchive = journalArchive[spec.Index] && !isDryRun()
		stepRes, histSnap, stepErr := executeBatchStepWithHistory(spec.Index, resolvedArgs, hiddenPaths)
		chainJournalArchive = outerJournal
		leaveStep()
		stepRes.Name = spec.Name
		stepRes.Gates = spec.GateExprs
		steps = append(steps, stepRes)

		completed[spec.Index] = chainStepRecord{
			Step:          stepRes,
			HistArtifacts: histSnap.artifacts,
			Name:          spec.Name,
		}
		// A dry-run archive writes nothing but reports where it would; that
		// planned path stands in as the step's artifact for later bindings
		// (FILEDO-0553). It is not added to the step's own output.
		if isDryRun() && stepErr == nil && len(stepRes.Artifacts) == 0 {
			if planned, _ := stepRes.Data["archivePath"].(string); planned != "" {
				rec := completed[spec.Index]
				rec.Step.Artifacts = map[string]string{"archive": planned}
				rec.HistArtifacts = map[string]string{"archive": planned}
				completed[spec.Index] = rec
				plannedArtifacts[planned] = true
			}
		}
		if spec.Name != "" {
			byName[strings.ToLower(spec.Name)] = spec.Index
		}

		if len(stepRes.Artifacts) > 0 || (stepRes.Undo != nil && stepRes.Undo.Available && stepRes.Undo.RunID > 0) {
			stepOut := make(map[string]interface{})
			for role, p := range stepRes.Artifacts {
				stepOut[role] = p
				histVal := histSnap.artifacts[role]
				runArtifactWithHistory(role, p, histVal)
			}
			if stepRes.Undo != nil && stepRes.Undo.Available && stepRes.Undo.RunID > 0 {
				stepOut["runId"] = stepRes.Undo.RunID
			}
			outKey := spec.Name
			if outKey == "" {
				outKey = fmt.Sprintf("step%d", spec.Index)
			}
			outputs[outKey] = stepOut
		}

		if stepErr != nil {
			if stepRes.Verdict == string(VerdictStopped) && stepRes.ExitCode != 0 {
				stoppedCount++
				fmt.Printf("Step %d stopped\n", spec.Index)
			} else {
				failedCount++
				failMsg := stepRes.Message
				if failMsg == "" {
					failMsg = eventSafeErrorMessage(stepErr)
				}
				runItem("failed", stepRes.Command, failMsg)
				fmt.Printf("Step %d failed%s\n", spec.Index, stepEndText(stepRes.ExitCode, stepRes.Reason))
			}
			if stopOnError {
				stoppedOnError = true
				failedStep = spec.Index
				if i+1 < len(opts.steps) {
					skipVerdict, skipCode, skipReason := VerdictNotProven, 0, "prior-step-failed"
					if runStopRequested() {
						skipVerdict, skipCode, skipReason = VerdictStopped, 16, "stopped"
					}
					var add int
					steps, add = appendSkippedChainSteps(opts.steps[i+1:], steps, skipVerdict, skipCode, skipReason, "")
					skippedCount += add
				}
				break
			}
		} else {
			succeededCount++
		}
	}

	EmitProgressEvent(int64(succeededCount), int64(totalSteps), 0, 0, 0,
		fmt.Sprintf("%d of %d steps done", succeededCount, totalSteps))

	chainNumbers := map[string]interface{}{
		"totalSteps":     totalSteps,
		"succeededSteps": succeededCount,
		"failedSteps":    failedCount,
		"skippedSteps":   skippedCount,
	}
	runNumber("totalSteps", totalSteps)
	runNumber("succeededSteps", succeededCount)
	runNumber("failedSteps", failedCount)
	runNumber("skippedSteps", skippedCount)
	if stoppedCount > 0 {
		chainNumbers["stoppedSteps"] = stoppedCount
		runNumber("stoppedSteps", stoppedCount)
	}

	inlineCount := len(steps)
	truncated := false
	moreSteps := 0
	if inlineCount > maxInlineBatchSteps {
		moreSteps = inlineCount - maxInlineBatchSteps
		inlineCount = maxInlineBatchSteps
		truncated = true
	}
	inlineSteps := make([]batchStepResult, inlineCount)
	for i := 0; i < inlineCount; i++ {
		inlineSteps[i] = compactBatchStep(steps[i])
		if opts.withData {
			inlineSteps[i].Data = steps[i].Data
		}
	}
	stepDataLimit := maxChainDataBytes
	if opts.maxStepDataBytes > 0 {
		stepDataLimit = opts.maxStepDataBytes
	}
	dataCut := opts.withData && capChainDataLimit(inlineSteps, stepDataLimit)

	type chainChildUndo struct {
		step    int
		name    string
		runID   int64
		command string
		storage string
		files   int64
		bytes   int64
	}
	var childRuns []chainChildUndo
	var childIDs []int64
	var undoRefs []chainUndoRef
	hasNonUndoableStep := false
	if !isDryRun() {
		for _, s := range steps {
			if s.Undo == nil {
				continue
			}
			if s.Undo.Available && s.Undo.RunID > 0 {
				childRuns = append(childRuns, chainChildUndo{
					step:    s.Step,
					name:    s.Name,
					runID:   s.Undo.RunID,
					command: s.Command,
					storage: s.Undo.Storage,
				})
				childIDs = append(childIDs, s.Undo.RunID)
				undoRefs = append(undoRefs, chainUndoRef{
					Step:    s.Step,
					Name:    s.Name,
					Command: s.Command,
					RunID:   s.Undo.RunID,
					Storage: s.Undo.Storage,
				})
			} else {
				hasNonUndoableStep = true
			}
		}
	}

	var chainUndoRunID int64
	chainUndoStorage := "none"
	chainUndoable := false
	var atomicReport *atomicRollbackReport
	chainHasAtomicFailure := !isDryRun() && isAtomicMode() && (failedCount > 0 || gateFailedCount > 0 || stoppedCount > 0 || runStopRequested())

	createChainUndoJournal := func(statusLabel string) {
		chainUndoStorage = "in-place"
		var totalChildFiles, totalChildBytes, totalDisplacedBytes int64
		for idx := range childRuns {
			if childRuns[idx].storage == "recycle-bin" {
				chainUndoStorage = "recycle-bin"
			}
			if st, lerr := loadUndoRun(childRuns[idx].runID); lerr == nil {
				sum := summarizeUndoRun(st)
				childRuns[idx].files = sum.Files
				childRuns[idx].bytes = sum.Bytes
				totalChildFiles += sum.Files
				totalChildBytes += sum.Bytes
				if st.Finished != nil {
					totalDisplacedBytes += st.Finished.DisplacedBytes
				}
			}
		}
		if j, jerr := openUndoJournal(undoRunHeader{
			Operation:    "chain",
			Summary:      fmt.Sprintf("chain %s (%d step(s))", targetLabel, len(childRuns)),
			Undoable:     true,
			Storage:      chainUndoStorage,
			PlannedFiles: totalChildFiles,
			PlannedBytes: totalChildBytes,
		}); jerr == nil {
			lines := make([]undoJournalLine, len(childRuns))
			for idx, cr := range childRuns {
				lines[idx] = undoJournalLine{
					Kind:       undoJournalEntry,
					Seq:        idx + 1,
					Op:         undoOpChildRun,
					Phase:      undoPhaseDone,
					ChildRunID: cr.runID,
					Src:        cr.command,
					FileCount:  cr.files,
					Size:       cr.bytes,
				}
			}
			_ = j.recordEntries(lines)
			_ = j.closeFinish(statusLabel, totalChildFiles, totalChildBytes, totalDisplacedBytes)
			chainUndoRunID = j.runID
			chainUndoable = true
		}
	}

	if chainHasAtomicFailure {
		var revertedTotal int
		var unreverted []atomicUnrevertedItem
		visited := map[int64]bool{}
		for ci := len(childRuns) - 1; ci >= 0; ci-- {
			cr := childRuns[ci]
			st, lerr := loadUndoRun(cr.runID)
			if lerr != nil {
				reason := fmt.Sprintf("cannot load undo run %d (%s): %v", cr.runID, cr.command, lerr)
				unreverted = append(unreverted, atomicUnrevertedItem{Path: cr.command, Status: "failed", Reason: reason})
				runItem("rollback-failed", cr.command, reason)
				continue
			}
			cres := executeUndoRunWithMode(cr.runID, st, visited, true)
			revertedTotal += cres.restored
			unreverted = append(unreverted, cres.unreverted...)
		}
		if hasNonUndoableStep {
			reason := "one or more executed chain steps had no undo journal"
			unreverted = append(unreverted, atomicUnrevertedItem{Path: "non-undoable chain step", Status: "not-undoable", Reason: reason})
			runItem("rollback-failed", "non-undoable chain step", reason)
		}
		clean := len(unreverted) == 0 && !hasNonUndoableStep
		atomicReport = &atomicRollbackReport{
			Enabled:         true,
			RolledBack:      len(childRuns) > 0,
			RollbackClean:   clean,
			RevertedItems:   revertedTotal,
			UnrevertedCount: len(unreverted),
			Unreverted:      unreverted,
		}
		if !clean && len(childRuns) > 0 {
			createChainUndoJournal("partial")
		}
	} else if !isDryRun() && len(childRuns) > 0 && !opts.noUndo {
		statusLabel := "completed"
		if stoppedCount > 0 || runStopRequested() {
			statusLabel = "stopped"
		} else if failedCount > 0 || gateFailedCount > 0 {
			statusLabel = "partial"
		}
		createChainUndoJournal(statusLabel)
	}

	data := map[string]interface{}{
		"inputMode":   opts.inputMode,
		"stopOnError": stopOnError,
		"steps":       inlineSteps,
		"totalSteps":  len(steps),
		"truncated":   truncated,
	}
	if dataCut {
		data[chainDataCutKey] = true
		data["dataLimitBytes"] = stepDataLimit
	}
	if absFile != "" {
		data["chainFile"] = redactCredentialText(absFile)
	}
	if opts.itemsFile != "" {
		data["itemsFile"] = redactCredentialText(opts.itemsFile)
	}
	if len(gaps) > 0 {
		data["notUndoable"] = gaps
	}
	if len(outputs) > 0 {
		data["outputs"] = outputs
	}
	if len(undoRefs) > 0 {
		data["undoRuns"] = undoRefs
	}
	if isDryRun() {
		data["dryRun"] = true
	}
	if stoppedOnError {
		data["stoppedOnError"] = true
		data["failedStep"] = failedStep
	}
	if stoppedOnGate {
		data["stoppedOnGate"] = true
		data["gateFailedStep"] = gateFailedStep
	}
	if moreSteps > 0 {
		data["moreSteps"] = moreSteps
	}
	if isDryRun() && isAtomicMode() {
		data["atomic"] = map[string]interface{}{"enabled": true, "dryRun": true}
	} else if atomicReport != nil {
		data["atomic"] = *atomicReport
		data["artifactsRemaining"] = !atomicReport.RollbackClean
	} else if !isDryRun() && isAtomicMode() && failedCount == 0 && gateFailedCount == 0 && stoppedCount == 0 && !runStopRequested() {
		data["atomic"] = atomicRollbackReport{Enabled: true, RolledBack: false, RollbackClean: true}
	}
	if chainUndoable && chainUndoRunID > 0 {
		data["runId"] = chainUndoRunID
		data["childUndoRunIds"] = childIDs
		data["undoable"] = true
		data["storage"] = chainUndoStorage
		if hasNonUndoableStep {
			data["partialUndo"] = true
		}
	} else if !isDryRun() && ((opts.noUndo && len(childRuns) > 0) || hasNonUndoableStep) {
		data["undoable"] = false
		data["storage"] = "none"
	}

	runSetData(data)
	runBatchSteps(steps)
	if atomicReport != nil {
		if atomicReport.RollbackClean {
			clearRunReceiptItems()
		}
		recordAtomicRollbackOutcome(*atomicReport, chainUndoRunID, chainUndoStorage)
	} else if chainUndoable && chainUndoRunID > 0 {
		runNumber("runId", chainUndoRunID)
		runUndo(true, chainUndoStorage, chainUndoRunID)
	} else if !isDryRun() && ((opts.noUndo && len(childRuns) > 0) || hasNonUndoableStep) {
		runUndo(false, "none", 0)
	}

	if detailPath != "" {
		doc := batchDetailDocument{
			SchemaVersion: SchemaVersion,
			Command:       "chain",
			BatchFile:     redactCredentialText(targetLabel),
			Numbers:       chainNumbers,
			TotalSteps:    len(steps),
			Steps:         steps,
		}
		if err := writeBatchDetailFile(detailPath, opts.overwrite, doc); err != nil {
			return err
		}
		runDetailFile(detailPath)
	}

	if skippedCount > 0 && stoppedOnError {
		fmt.Printf("\nStopped on error at step %d: %d remaining step(s) not run.\n", failedStep, skippedCount)
	}
	fmt.Printf("\nChain execution complete: %d/%d steps succeeded\n", succeededCount, totalSteps)
	if chainUndoable && chainUndoRunID > 0 {
		fmt.Printf("Chain undo run %d: links %d undoable step(s); roll back in reverse order with: filedo undo %d\n",
			chainUndoRunID, len(childRuns), chainUndoRunID)
	}
	hl.SetResult("totalSteps", totalSteps)
	hl.SetResult("succeededSteps", succeededCount)
	hl.SetResult("failedSteps", failedCount)
	if skippedCount > 0 {
		hl.SetResult("skippedSteps", skippedCount)
	}

	if guardTimeBudgetExpired() && !runStopRequested() {
		return guardBudgetErr(fmt.Sprintf("ran %d of %d step(s) (%d succeeded, %d skipped)", executedCount, totalSteps, succeededCount, skippedCount))
	}
	if gateFailedCount > 0 && failedCount == 0 && stoppedCount == 0 && !runStopRequested() {
		return &jsonRefusalError{
			code:   10,
			reason: reasonGateNotMet,
			err:    fmt.Errorf("chain stopped at step %d: %s", gateFailedStep, lastGateMsg),
		}
	}
	if failedCount > 0 {
		hl.SetError(fmt.Errorf("chain execution failed: %d out of %d step(s) failed", failedCount, totalSteps))
		return nil
	}
	hl.SetSuccess()
	return nil
}
