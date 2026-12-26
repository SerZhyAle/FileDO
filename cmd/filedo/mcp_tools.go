//go:build windows

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"filedo/fsx"
)

// The function table of `filedo mcp` (FILEDO-1002). It is an allow list: a function is one command of the command
// database with the parameters named here, and nothing else can reach the command line. Types, enum values, ranges
// and texts come from command-help.json (help_catalog.go).
//
// Rules of the command line it builds: a path is made absolute, so it can never be read as a flag or a keyword, and
// any other value is glued to its own flag (`--name=<value>`), which the scanners of the shared flags leave alone.

// mcpTarget is a path parameter: the positional words of the command.
type mcpTarget struct {
	name        string
	many        bool
	ranged      bool // each path is an object {path, lines}: `--lines` belongs to the file before it
	required    bool
	description string
}

type mcpFunc struct {
	name        string
	title       string
	command     string // id in the command database
	description string // empty: the summary of the command database
	targets     []mcpTarget
	params      []string // ids of the command's parameters or shared options
	required    []string // of params
	fixed       []string // words every call gets
	readOnly    bool     // runs with nohist: no history entry
	noDevice    bool     // drive roots and raw devices are refused
}

// mcpTool is one function ready to serve: what the client sees and how its arguments become a command line.
type mcpTool struct {
	mcpFunc
	inputSchema map[string]interface{}
	params      map[string]mcpParam
}

type mcpParam struct {
	spelling string
	kind     string
	values   []string
	min, max any
	many     bool
}

var (
	mcpOnePath    = mcpTarget{name: "path", required: true, description: "File or folder; a relative path starts at the server's working folder."}
	mcpFolderPath = mcpTarget{name: "path", required: true, description: "Folder or share; a relative path starts at the server's working folder."}
	mcpSources    = mcpTarget{name: "sources", many: true, required: true, description: "Files or folders to take."}
	mcpDest       = mcpTarget{name: "destination", description: "Folder to put sources into (created when missing); each keeps its own name. Give destination or to, not both."}
	mcpExactTo    = mcpTarget{name: "to", description: "Exact target path for one source (rename or copy under a new name). Give destination or to, not both."}
)

var mcpFuncs = []mcpFunc{
	{name: "sizes", title: "Folder sizes", command: "sizes", targets: []mcpTarget{mcpFolderPath},
		params: []string{"depth", "limit"}, readOnly: true, noDevice: true},
	{name: "list", title: "List files", command: "list", targets: []mcpTarget{mcpFolderPath},
		params: []string{"name", "newer", "older", "min-size", "max-size", "type", "depth", "sort", "asc", "desc", "limit"}, readOnly: true},
	{name: "checksum", title: "Checksum", command: "hash", targets: []mcpTarget{mcpOnePath},
		description: "SHA-256, SHA-384, SHA-512, SHA-1, MD5 or CRC32 of a file or of the files of a folder; `expect` checks one file against a known value. Read-only.",
		params:      []string{"algo", "expect"}, readOnly: true},
	{name: "compare", title: "Compare", command: "compare",
		description: "Differences between two folder trees or two files. Read-only; `strict` makes a difference a finding (exit code 1).",
		targets: []mcpTarget{{name: "source", required: true, description: "First folder or file."},
			{name: "destination", required: true, description: "Second folder or file."}},
		params: []string{"by-hash", "strict"}, readOnly: true},
	// `list-out` writes a file, so it is not offered.
	{name: "find_text", title: "Find text", command: "find-text",
		description: "Search the text of files and folder trees. Every `pattern` gets its own answer; `context` returns the lines around the matches. Read-only.",
		targets:     []mcpTarget{{name: "paths", many: true, required: true, description: "Folders or files to search."}},
		params:      []string{"pattern", "context", "regex", "ignore-case", "name", "exclude", "depth", "newer", "encoding", "max-matches", "files-only", "binary"},
		required:    []string{"pattern"}, readOnly: true, noDevice: true},
	{name: "read_text", title: "Read text", command: "read-text",
		description: "Read text files or parts of them, as UTF-8. An unreadable file is named; the others still arrive. The answer holds up to 1 MB unless `max-bytes` says otherwise. Read-only.",
		targets:     []mcpTarget{{name: "files", many: true, ranged: true, required: true, description: "Files to read."}},
		params:      []string{"head", "tail", "offset", "length", "max-bytes", "encoding"}, fixed: []string{"--only=text"}, readOnly: true},
	{name: "replace_text", title: "Replace text", command: "replace-text",
		targets: []mcpTarget{{name: "paths", many: true, required: true, description: "Text files or wildcard patterns to change."}},
		params:  []string{"pairs", "regex", "dry-run"}, required: []string{"pairs"}},
	{name: "copy", title: "Copy", command: "copy", targets: []mcpTarget{mcpSources, mcpDest, mcpExactTo},
		params: []string{"replace", "dry-run"}},
	{name: "move", title: "Move", command: "move",
		description: "Move files or folders and return an undo run number. Without `yes` nothing is moved and the answer asks for confirmation; `replace` moves overwritten targets to the Recycle Bin.",
		targets:     []mcpTarget{mcpSources, mcpDest, mcpExactTo},
		params:      []string{"replace", "yes", "dry-run"}},
	{name: "delete", title: "Delete to the Recycle Bin", command: "delete",
		description: "Move files, folders or wildcard patterns to the Recycle Bin and return an undo run number. Without `yes` nothing is deleted and the answer asks for confirmation; where there is no Recycle Bin the call is refused.",
		targets:     []mcpTarget{{name: "paths", many: true, required: true, description: "Files, folders or wildcard patterns to delete."}},
		params:      []string{"yes", "dry-run"}},
	{name: "undo", title: "Undo", command: "undo",
		description: "Without `run-id`, list the runs that can be undone. With it, restore that run.",
		params:      []string{"run-id", "limit", "all", "dry-run"}},
	{name: "wait", title: "Wait", command: "wait",
		targets:  []mcpTarget{{name: "path", description: "File or folder of the condition; leave out when waiting for `pid` only."}},
		params:   []string{"exists", "absent", "stable", "unlocked", "contains", "from-start", "pid", "allow-missing", "timeout", "poll"},
		required: []string{"timeout"}, readOnly: true},
	{name: "file_info", title: "File information", command: "info", targets: []mcpTarget{mcpOnePath},
		description: "Information on a file, folder or share; `hash` and `text` probe a file. Read-only.",
		params:      []string{"hash", "text"}, readOnly: true, noDevice: true},
	{name: "processes", title: "Processes", command: "query.processes",
		params: []string{"name", "pid", "details", "modules", "threads"}, readOnly: true},
	{name: "past", title: "Past activity", command: "query.past",
		params: []string{"topic", "last", "from", "to", "name", "text", "path", "limit"}, required: []string{"topic"}, readOnly: true},
	{name: "exists", title: "Path exists", command: "exists",
		targets: []mcpTarget{{name: "paths", many: true, required: true, description: "Files or folders to check."}},
		params:  []string{"resolve"}, readOnly: true},
}

var (
	mcpToolsOnce sync.Once
	mcpToolsData []mcpTool
	mcpToolsErr  error
)

func mcpToolList() ([]mcpTool, error) {
	mcpToolsOnce.Do(func() { mcpToolsData, mcpToolsErr = mcpBuildTools() })
	return mcpToolsData, mcpToolsErr
}

func mcpBuildTools() ([]mcpTool, error) {
	cat, err := loadHelpCatalog()
	if err != nil {
		return nil, err
	}
	commands := map[string]*helpCommand{}
	for i := range cat.Commands {
		commands[cat.Commands[i].ID] = &cat.Commands[i]
	}
	tools := make([]mcpTool, 0, len(mcpFuncs))
	for _, f := range mcpFuncs {
		c := commands[f.command]
		if c == nil {
			return nil, fmt.Errorf("function %s: no command %q in the command database", f.name, f.command)
		}
		if f.description == "" {
			f.description = c.Summary
		}
		t := mcpTool{mcpFunc: f, params: map[string]mcpParam{}}
		properties := map[string]interface{}{}
		required := []string{}
		for _, target := range f.targets {
			p := map[string]interface{}{"type": "string", "description": target.description}
			if target.many {
				p = map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}, "minItems": 1,
					"description": target.description}
			}
			if target.ranged {
				p["items"] = map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"path":  map[string]interface{}{"type": "string"},
						"lines": map[string]interface{}{"type": "string", "description": "Lines to read, such as 10-20, 5 or 300-, several with commas; without it the whole file."},
					},
					"required":             []string{"path"},
					"additionalProperties": false,
				}
			}
			properties[target.name] = p
			if target.required {
				required = append(required, target.name)
			}
		}
		for _, id := range f.params {
			param, description, ok := mcpCatalogParam(cat, c, id)
			if !ok {
				return nil, fmt.Errorf("function %s: the command database has no parameter %q of %q", f.name, id, f.command)
			}
			t.params[id] = param
			properties[id] = mcpParamSchema(id, param, description)
		}
		required = append(required, f.required...)
		t.inputSchema = map[string]interface{}{"type": "object", "properties": properties, "additionalProperties": false}
		if len(required) > 0 {
			t.inputSchema["required"] = required
		}
		tools = append(tools, t)
	}
	return tools, nil
}

func mcpCatalogParam(cat *helpCatalog, c *helpCommand, id string) (mcpParam, string, bool) {
	for _, p := range c.Parameters {
		if p.ID == id {
			return mcpParam{spelling: p.Spelling, kind: p.Kind, values: p.Values, min: p.Min, max: p.Max, many: p.Repeatable},
				p.Tooltip, true
		}
	}
	if s := cat.sharedByID[id]; s != nil && slices.Contains(c.SharedOptionRefs, id) {
		return mcpParam{spelling: s.Spelling, kind: s.Kind, values: s.Values, min: s.Min, max: s.Max}, s.Tooltip, true
	}
	return mcpParam{}, "", false
}

func mcpParamSchema(id string, p mcpParam, description string) map[string]interface{} {
	if id == "pairs" {
		return map[string]interface{}{
			"type": "array", "minItems": 1,
			"description": "Replacements, applied in order. Texts go in as they are, with line breaks and quotes.",
			"items": map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"old":    map[string]interface{}{"type": "string", "description": "Text to find."},
					"new":    map[string]interface{}{"type": "string", "description": "Text to put there."},
					"expect": map[string]interface{}{"type": []string{"integer", "string"}, "description": "Matches required in each file: a number (default 1) or \"all\"."},
				},
				"required":             []string{"old", "new"},
				"additionalProperties": false,
			},
		}
	}
	s := map[string]interface{}{"type": "string"}
	switch p.kind {
	case "bool":
		s["type"] = "boolean"
	case "int":
		s["type"] = "integer"
		if p.min != nil {
			s["minimum"] = p.min
		}
		if p.max != nil {
			s["maximum"] = p.max
		}
	case "enum":
		s["enum"] = p.values
	case "duration":
		description += " Example: 500ms, 30s, 5m."
	case "size":
		description += " Example: 500, 10KB, 1GB."
	}
	if p.many {
		s = map[string]interface{}{"type": "array", "items": s}
	}
	// The spelling of the option and its smallest value are for the console; here
	// the name and the schema say both, and every byte is paid for in each session.
	s["description"] = mcpConsoleHint.ReplaceAllString(description, "")
	return s
}

var mcpConsoleHint = regexp.MustCompile(` \((?:--[^()]*|min [0-9]+)\)`)

// errMcpUnknownArgument is a name that is not in the table: the request itself is wrong (-32602).
var errMcpUnknownArgument = errors.New("unknown argument")

// arguments reads the arguments object and refuses every name the table does not have.
func (t mcpTool) arguments(raw json.RawMessage) (map[string]json.RawMessage, error) {
	a := map[string]json.RawMessage{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &a); err != nil {
			return nil, fmt.Errorf("%w: arguments must be an object", errMcpUnknownArgument)
		}
	}
	properties := t.inputSchema["properties"].(map[string]interface{})
	for name, value := range a {
		if _, ok := properties[name]; !ok {
			return nil, fmt.Errorf("%w %q of %s", errMcpUnknownArgument, name, t.name)
		}
		if string(value) == "null" {
			delete(a, name)
		}
	}
	return a, nil
}

// commandLine turns the arguments into the words of the command. cleanup removes the temporary file it may have
// written into tempDir.
func (t mcpTool) commandLine(a map[string]json.RawMessage, tempDir string) (line []string, cleanup func(), err error) {
	cleanup = func() {}
	line = strings.Split(t.command, ".")
	if t.command == "info" {
		line = nil // target-first: `<path> info`
	}
	var (
		sources        []string
		hasDest, hasTo bool
		absDest        string
		rawTo, absTo   string
	)
	isCopyMove := t.command == "copy" || t.command == "move"
	for _, target := range t.targets {
		raw, ok := a[target.name]
		if !ok {
			if target.required {
				return nil, cleanup, fmt.Errorf("%s is required", target.name)
			}
			continue
		}
		var paths, ranges []string
		var err error
		if target.ranged {
			if paths, ranges, err = mcpRangedPaths(raw); err != nil {
				return nil, cleanup, fmt.Errorf("%s: %w", target.name, err)
			}
		} else if paths, err = mcpStrings(raw, target.many); err != nil || len(paths) == 0 {
			return nil, cleanup, fmt.Errorf("%s must be %s", target.name, map[bool]string{false: "a path", true: "a list of paths"}[target.many])
		}
		for i, p := range paths {
			abs, err := mcpPathArg(p)
			if err != nil {
				return nil, cleanup, fmt.Errorf("%s: %w", target.name, err)
			}
			if t.noDevice && mcpIsDevice(abs) {
				return nil, cleanup, fmt.Errorf("%s: %s is a drive or a device; give a file, folder or share", target.name, abs)
			}
			if isCopyMove {
				switch target.name {
				case mcpSources.name:
					sources = append(sources, abs)
				case mcpDest.name:
					hasDest, absDest = true, abs
					continue
				case mcpExactTo.name:
					hasTo, rawTo, absTo = true, p, abs
					continue
				}
			}
			line = append(line, abs)
			if target.ranged && ranges[i] != "" {
				line = append(line, "--lines="+ranges[i])
			}
		}
	}
	if isCopyMove {
		switch {
		case hasDest && hasTo:
			return nil, cleanup, errors.New("give destination or to, not both")
		case !hasDest && !hasTo:
			return nil, cleanup, errors.New("give destination (a folder) or to (the exact target path)")
		case hasDest:
			dest, err := mcpIntoFolder(t.command, sources, absDest)
			if err != nil {
				return nil, cleanup, fmt.Errorf("%s: %w", mcpDest.name, err)
			}
			line = append(line, dest)
		case hasTo:
			target, err := mcpExactTarget(t.command, sources, rawTo, absTo)
			if err != nil {
				return nil, cleanup, fmt.Errorf("%s: %w", mcpExactTo.name, err)
			}
			line = append(line, target)
			// Refuse atomically if a folder appears at `to` before move runs (FILEDO-1494).
			// Skip for replace (incompatible), dry-run (keeps conflict preview), and cross-volume moves.
			if t.command == "move" && !mcpBoolOn(a["replace"]) && !mcpBoolOn(a["dry-run"]) && sameVolumePath(sources[0], target) {
				line = append(line, "--exact")
			}
		}
	}
	if t.command == "info" {
		line = append(line, "info")
	}
	for _, id := range t.mcpFunc.params {
		raw, ok := a[id]
		if !ok {
			if slices.Contains(t.required, id) {
				return nil, cleanup, fmt.Errorf("%s is required", id)
			}
			continue
		}
		if id == "pairs" {
			file, err := mcpWritePairs(raw, tempDir)
			if err != nil {
				return nil, cleanup, err
			}
			cleanup = func() { _ = os.Remove(file) }
			line = append(line, t.params[id].spelling+"="+file)
			continue
		}
		words, err := t.paramWords(id, raw)
		if err != nil {
			cleanup()
			return nil, func() {}, fmt.Errorf("%s: %w", id, err)
		}
		line = append(line, words...)
	}
	line = append(line, t.fixed...)
	if _, undoing := a["run-id"]; t.readOnly || (t.command == "undo" && !undoing) {
		line = append(line, "nohist")
	}
	return line, cleanup, nil
}

func (t mcpTool) paramWords(id string, raw json.RawMessage) ([]string, error) {
	p := t.params[id]
	flag := p.spelling
	if id == "replace" {
		flag = "--replace" // the database spells the keyword form of copy
	}
	switch p.kind {
	case "bool":
		var on bool
		if err := json.Unmarshal(raw, &on); err != nil {
			return nil, errors.New("must be true or false")
		}
		if !on {
			return nil, nil
		}
		return []string{flag}, nil
	case "int":
		list := []json.RawMessage{raw}
		if p.many {
			// One number is taken as well: a client may hold the older description.
			var several []json.RawMessage
			if json.Unmarshal(raw, &several) == nil {
				list = several
			}
		}
		var words []string
		for _, one := range list {
			var n float64
			if err := json.Unmarshal(one, &n); err != nil || n != math.Trunc(n) || n > math.MaxInt32 || n < 0 {
				return nil, errors.New("must be a whole number")
			}
			if min, ok := p.min.(float64); ok && n < min {
				return nil, fmt.Errorf("must be at least %v", min)
			}
			value := strconv.Itoa(int(n))
			switch {
			case id == "run-id":
				words = append(words, value)
			case t.command == "query.processes":
				words = append(words, flag, value)
			default:
				words = append(words, flag+"="+value)
			}
		}
		return words, nil
	}
	values, err := mcpStrings(raw, p.many)
	if err != nil {
		return nil, errors.New("must be " + map[bool]string{false: "a string", true: "a list of strings"}[p.many])
	}
	var words []string
	for _, v := range values {
		if v == "" || strings.ContainsRune(v, 0) {
			return nil, errors.New("must not be empty")
		}
		if p.kind == "enum" && !slices.Contains(p.values, v) {
			return nil, fmt.Errorf("must be one of %s", strings.Join(p.values, ", "))
		}
		if id == "topic" && t.command == "query.past" {
			words = append(words, v)
			continue
		}
		if t.command == "query.processes" {
			// Two words: the value must not look like a flag or the history keyword.
			if strings.HasPrefix(v, "-") || strings.HasPrefix(v, "/") || isNoHistToken(v) {
				return nil, fmt.Errorf("%q is not an executable name", v)
			}
			words = append(words, flag, v)
			continue
		}
		words = append(words, flag+"="+v)
	}
	return words, nil
}

func mcpStrings(raw json.RawMessage, many bool) ([]string, error) {
	if many {
		var list []string
		err := json.Unmarshal(raw, &list)
		if err == nil {
			return list, nil
		}
		// One string is a list of one: a client may hold the older description.
	}
	var one string
	err := json.Unmarshal(raw, &one)
	return []string{one}, err
}

// mcpRangedPaths reads a list of {path, lines}; an empty range means the whole file.
func mcpRangedPaths(raw json.RawMessage) (paths, ranges []string, err error) {
	var files []map[string]string
	if err := json.Unmarshal(raw, &files); err != nil || len(files) == 0 {
		return nil, nil, errors.New("must be a list of {path, lines}")
	}
	for _, file := range files {
		for name := range file {
			if name != "path" && name != "lines" {
				return nil, nil, fmt.Errorf("%w %q", errMcpUnknownArgument, name)
			}
		}
		if strings.ContainsRune(file["lines"], 0) {
			return nil, nil, errors.New("lines must be a range such as 10-20")
		}
		paths, ranges = append(paths, file["path"]), append(ranges, file["lines"])
	}
	return paths, ranges, nil
}

// mcpPathArg makes a path absolute against the working folder: the command line cannot read `--permanent`,
// `/pause` or `nohist` given as a path as anything but that file.
func mcpPathArg(p string) (string, error) {
	if p == "" || strings.ContainsRune(p, 0) {
		return "", errors.New("the path is empty")
	}
	p = filepath.FromSlash(p)
	if len(p) == 2 && p[1] == ':' && isASCIILetter(p[:1]) {
		return p + `\`, nil // a bare drive letter is the drive, not the folder last used on it
	}
	if !strings.HasPrefix(p, `\\?\`) {
		abs, err := filepath.Abs(p) // turns a reserved name such as NUL into its device
		if err != nil {
			return "", err
		}
		p = abs
	}
	if mcpIsRawDevice(p) {
		return "", fmt.Errorf("%s is a raw device; give a file, folder or share", p)
	}
	return p, nil
}

// mcpIntoFolder spells the destination of copy and move so that it is always the folder the sources go into, as its
// description says (FILEDO-1090). With two paths the commands read it differently: a folder copied alone gives its
// contents, and a destination that does not exist becomes the new name of the one item.
func mcpIntoFolder(command string, sources []string, dest string) (string, error) {
	info, err := os.Stat(dest)
	if err == nil && !info.IsDir() {
		return "", fmt.Errorf("%s is a file; give a folder", dest)
	}
	if command == "copy" && len(sources) == 1 {
		// A trailing separator means nothing to a folder copy, so the folder is named in full. A root has no name.
		if source, serr := os.Stat(sources[0]); serr == nil && source.IsDir() {
			if name := filepath.Base(sources[0]); name != string(filepath.Separator) {
				return filepath.Join(dest, name), nil
			}
		}
	}
	if err != nil && !strings.HasSuffix(dest, `\`) {
		dest += `\`
	}
	return dest, nil
}

// mcpBoolOn reports whether a raw JSON argument is the boolean literal true.
// Malformed values return false and are rejected later by paramWords.
func mcpBoolOn(raw json.RawMessage) bool {
	var on bool
	return len(raw) > 0 && json.Unmarshal(raw, &on) == nil && on
}

// mcpExactTarget validates `to` for copy and move: one concrete source going
// to one exact path, never silently nested inside a folder (FILEDO-1436).
func mcpExactTarget(command string, sources []string, rawTo, absTo string) (string, error) {
	if len(sources) != 1 {
		return "", errors.New("takes one source; use destination for several sources")
	}
	if fsx.HasMask(sources[0]) {
		return "", errors.New("does not take wildcard patterns; use destination for a folder")
	}
	if strings.HasSuffix(rawTo, `\`) || strings.HasSuffix(rawTo, "/") {
		return "", errors.New("is an exact path, not a folder; use destination for a folder")
	}
	if mcpIsDevice(absTo) {
		return "", fmt.Errorf("%s is a drive; use destination for a folder", absTo)
	}
	if info, err := os.Stat(absTo); err == nil && info.IsDir() {
		if !(command == "move" && isCaseOnlyRename(sources[0], absTo)) {
			return "", fmt.Errorf("%s is an existing folder; use destination to put the source into it", absTo)
		}
	}
	return absTo, nil
}

// mcpIsRawDevice tells a path in the device namespace that names no file, folder or share: `\\.\PhysicalDrive0`,
// `\\?\GLOBALROOT\..`, the volume `\\.\C:`. No function takes one: this mode offers no disk operations.
func mcpIsRawDevice(abs string) bool {
	if !strings.HasPrefix(abs, `\\.\`) && !strings.HasPrefix(abs, `\\?\`) {
		return false
	}
	rest := abs[4:]
	if len(rest) >= 3 && isASCIILetter(rest[:1]) && rest[1] == ':' && rest[2] == '\\' {
		return false
	}
	return !hasPrefixFold(rest, `UNC\`) && !(hasPrefixFold(rest, `Volume{`) && strings.Contains(rest, `}\`))
}

// mcpIsDevice tells a drive root or a raw device from a file, folder or share.
func mcpIsDevice(abs string) bool {
	if strings.HasPrefix(abs, `\\.\`) {
		return true
	}
	rest := strings.TrimPrefix(abs, `\\?\`)
	return len(rest) >= 2 && rest[1] == ':' && strings.Trim(rest[2:], `\`) == ""
}

// mcpWritePairs puts the replacements into a file for `--pairs`, so no text meets the command line. Only the three
// fields of the table go in: the file form also reads texts from files, which this function does not offer.
func mcpWritePairs(raw json.RawMessage, tempDir string) (string, error) {
	var pairs []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &pairs); err != nil || len(pairs) == 0 {
		return "", errors.New("pairs must be a list of {old, new, expect}")
	}
	for _, pair := range pairs {
		for name := range pair {
			if name != "old" && name != "new" && name != "expect" {
				return "", fmt.Errorf("%w %q in pairs", errMcpUnknownArgument, name)
			}
		}
	}
	body, err := json.Marshal(map[string]interface{}{"pairs": pairs})
	if err != nil {
		return "", err
	}
	f, err := os.CreateTemp(tempDir, "pairs-*.json")
	if err != nil {
		return "", fmt.Errorf("cannot write the replacements: %w", err)
	}
	_, werr := f.Write(body)
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		_ = os.Remove(f.Name())
		return "", fmt.Errorf("cannot write the replacements: %w", werr)
	}
	return f.Name(), nil
}
