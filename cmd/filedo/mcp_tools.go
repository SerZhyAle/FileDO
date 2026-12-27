//go:build windows

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"os"
	"path/filepath"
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
	manifest    bool // a list of {src, dst, expectSha256}: handed over as the `--map-from` file
	required    bool
	flag        string // not positional: each path is glued to this flag
	description string
}

type mcpFunc struct {
	name        string
	title       string
	command     string // id in the command database
	description string // empty: the summary of the command database
	targets     []mcpTarget
	params      []string          // ids of the command's parameters or shared options
	required    []string          // of params
	fixed       []string          // words every call gets
	texts       map[string]string // shorter descriptions of params than the command database has
	readOnly    bool              // runs with nohist: no history entry
	noDevice    bool              // drive roots and raw devices are refused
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
	// checksum and file_info take one of the two (FILEDO-1610).
	mcpItemPath   = mcpTarget{name: "path", description: "File or folder; a relative path starts at the server's working folder. Give path or paths, not both."}
	mcpItemPaths  = mcpTarget{name: "paths", many: true, description: "Several items in one call; one row each."}
	mcpFolderPath = mcpTarget{name: "path", required: true, description: "Folder or share; a relative path starts at the server's working folder."}
	// `list` takes one of the two; `path` stays for the callers that hold it (FILEDO-1552).
	mcpListPath  = mcpTarget{name: "path", description: "Folder or share; a relative path starts at the server's working folder. Give path or paths, not both."}
	mcpListPaths = mcpTarget{name: "paths", many: true, description: "Several folders in one call; each entry names its folder in root."}
	mcpSources   = mcpTarget{name: "sources", many: true, required: true, description: "Files or folders to take."}
	mcpDest      = mcpTarget{name: "destination", description: "Folder to put sources into (created when missing); each keeps its own name. Give destination or to, not both."}
	mcpExactTo   = mcpTarget{name: "to", description: "Exact target path for one source (rename or copy under a new name). Give destination or to, not both."}
	mcpPairs     = mcpTarget{name: "items", many: true, manifest: true, required: true, description: "File pairs; each dst is the exact target file."}
)

var mcpFuncs = []mcpFunc{
	{name: "sizes", title: "Folder sizes", command: "sizes", targets: []mcpTarget{mcpFolderPath},
		params: []string{"depth", "limit"}, readOnly: true, noDevice: true},
	{name: "list", title: "List files", command: "list", targets: []mcpTarget{mcpListPath, mcpListPaths},
		params: []string{"name", "newer", "older", "min-size", "max-size", "type", "depth", "sort", "asc", "desc", "limit", "links", "exclude-hidden", "summary-only", "hash", "fingerprint"}, readOnly: true,
		texts: map[string]string{"summary-only": "Totals only, no rows.", "hash": "Checksum per file.", "fingerprint": "fp1: SHA-256 tree fingerprint."}},
	{name: "checksum", title: "Checksum", command: "hash", targets: []mcpTarget{mcpItemPath, mcpItemPaths},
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
		description: "Read text files or parts of them, as UTF-8; an unreadable file is named, the others arrive. Up to 1 MB unless `max-bytes`. Read-only.",
		targets: []mcpTarget{{name: "files", many: true, ranged: true, description: "Files to read, or from-dir."},
			{name: "from-dir", many: true, flag: "--from-dir", description: "Folders whose files to read."}},
		params: []string{"head", "tail", "offset", "length", "max-bytes", "encoding", "keep-eol", "base64", "only", "if-exists", "include-stat", "name", "exclude-dir", "max-files"},
		fixed:  []string{"--only=text"}, readOnly: true,
		texts: map[string]string{"keep-eol": "Keep line endings.", "base64": "Exact bytes, binary too.", "only": "Default text.",
			"if-exists": "A missing file is a row, not an error.", "include-stat": "Add modTime and kind.",
			"name": "from-dir: file globs.", "exclude-dir": "from-dir: folders to skip.", "max-files": "from-dir: file cap."}},
	// `archive extract` writes files unless it has `--text` or `--base64`. commandLine always gives it one of the
	// two, and beside them the command refuses every option that writes; `out`, `to` and `replace` are not offered.
	{name: "read_archive", title: "Read archive entries", command: "archive.extract",
		description: "Read files inside a zip (apk, jar, msix too) as UTF-8 text, or exact bytes, CRC checked, without unpacking it. Up to 1 MB unless `max-bytes`. Read-only.",
		targets:     []mcpTarget{{name: "path", required: true, description: "Zip file."}},
		params:      []string{"entry", "encoding", "max-bytes", "base64"}, required: []string{"entry"},
		fixed: []string{"--text"}, readOnly: true, noDevice: true,
		texts: map[string]string{"entry": "Paths inside the archive.", "encoding": "Explicit input encoding.", "base64": "Exact bytes, binary too."}},
	{name: "replace_text", title: "Replace text", command: "replace-text",
		targets: []mcpTarget{{name: "paths", many: true, required: true, description: "Text files or wildcard patterns to change."}},
		params:  []string{"pairs", "regex", "dry-run"}, required: []string{"pairs"}, fixed: []string{"--no-undo"}},
	{name: "write_text", title: "Write text", command: "write-text",
		description: "Write one file (path) or many (writes) atomically; every item is checked before the first write. No undo.",
		targets:     []mcpTarget{{name: "path", description: "File to write."}}, // writes and mode: mcpWriteTextSchema
		params:      []string{"text", "base64", "create-parents", "if-changed"},
		texts:       map[string]string{"create-parents": "Make missing folders.", "if-changed": "Leave an identical file alone."}},
	{name: "copy", title: "Copy", command: "copy", targets: []mcpTarget{mcpSources, mcpDest, mcpExactTo},
		params: []string{"replace", "dry-run"}, fixed: []string{"--permanent"}},
	{name: "move", title: "Move", command: "move",
		description: "Move files or folders without using the Recycle Bin. Without `yes` nothing is moved and the answer asks for confirmation; `replace` overwrites existing targets.",
		targets:     []mcpTarget{mcpSources, mcpDest, mcpExactTo},
		params:      []string{"replace", "yes", "dry-run"}, fixed: []string{"--permanent"}},
	{name: "copy_batch", title: "Copy pairs", command: "copy", targets: []mcpTarget{mcpPairs},
		description: "Copy many files, each to its own exact path, in one call. All pairs are checked before the first write; data.files answers for each.",
		params:      []string{"create-parents", "replace", "verify-sha256", "dry-run"}, fixed: []string{"--permanent"},
		texts: mcpBatchTexts},
	{name: "move_batch", title: "Move pairs", command: "move", targets: []mcpTarget{mcpPairs},
		description: "Move many files, each to its own exact path, in one call, without the Recycle Bin. Needs `yes`; data.files answers for each pair.",
		params:      []string{"create-parents", "replace", "verify-sha256", "yes", "dry-run"}, fixed: []string{"--permanent"},
		texts: mcpBatchTexts},
	{name: "delete", title: "Delete", command: "delete",
		description: "Permanently delete files, folders or wildcard patterns (does not use the Recycle Bin). Without `yes` nothing is deleted and the answer asks for confirmation.",
		targets:     []mcpTarget{{name: "paths", many: true, required: true, description: "Files, folders or wildcard patterns to delete."}},
		params:      []string{"yes", "dry-run", "allow-missing"}, fixed: []string{"--permanent"},
		texts: map[string]string{"allow-missing": "Skip missing items."}},
	{name: "undo", title: "Undo", command: "undo",
		description: "Without `run-id`, list the runs that can be undone. With it, restore that run.",
		params:      []string{"run-id", "limit", "all", "dry-run"}},
	{name: "wait", title: "Wait", command: "wait",
		description: "Wait for a file, folder, text, PID or port, with timeout. Read-only.",
		targets:     []mcpTarget{{name: "path", description: "File or folder; omit for `pid` only."}},
		params:      []string{"exists", "absent", "stable", "unlocked", "contains", "from-start", "pid", "any", "all", "allow-missing", "port", "while-pid", "listen-pid", "timeout", "poll"},
		required:    []string{"timeout"}, readOnly: true,
		texts: map[string]string{
			"exists":        "Path exists.",
			"absent":        "Path gone.",
			"stable":        "Size stable.",
			"unlocked":      "File unlocked.",
			"from-start":    "From byte 0.",
			"pid":           "PID(s) to exit.",
			"any":           "Any PID exits.",
			"all":           "All PIDs (default); or contains from start.",
			"allow-missing": "Missing PID counts as exited.",
			"port":          "TCP host:port.",
			"while-pid":     "Port owner PID.",
			"listen-pid":    "PID to listen.",
			"timeout":       "Max wait.",
			"poll":          "Poll step.",
		}},
	{name: "file_info", title: "File information", command: "info", targets: []mcpTarget{mcpItemPath, mcpItemPaths},
		description: "Information on a file, folder or share; `hash` and `text` probe a file. Read-only.",
		params:      []string{"hash", "text", "only", "allow-missing"}, readOnly: true, noDevice: true,
		texts: map[string]string{"only": "Answer fields, such as size,modTime,version.", "allow-missing": "A missing item is a row, not an error."}},
	{name: "processes", title: "Processes", command: "query.processes",
		params: []string{"name", "pid", "details", "modules", "threads"}, readOnly: true},
	{name: "past", title: "Past activity", command: "query.past",
		params: []string{"topic", "last", "from", "to", "name", "text", "path", "limit"}, required: []string{"topic"}, readOnly: true},
	{name: "exists", title: "Path exists", command: "exists",
		targets: []mcpTarget{{name: "paths", many: true, required: true, description: "Files or folders to check."}},
		params:  []string{"resolve"}, readOnly: true},
}

var mcpBatchTexts = map[string]string{"create-parents": "Make missing folders.", "verify-sha256": "Compare SHA-256 after writing."}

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
			if target.manifest {
				text := map[string]interface{}{"type": "string"}
				p["items"] = map[string]interface{}{
					"type": "object", "properties": map[string]interface{}{"src": text, "dst": text, "expectSha256": text},
					"required": []string{"src", "dst"}, "additionalProperties": false,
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
			if short := f.texts[id]; short != "" {
				description = short
			}
			t.params[id] = param
			properties[id] = mcpParamSchema(id, param, description)
		}
		if f.command == "write-text" {
			mcpWriteTextSchema(properties)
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

var mcpConsoleHint = newLazyRegexp(` \((?:--[^()]*|min [0-9]+)\)`)

// errMcpUnknownArgument is a name that is not in the table: the request itself is wrong (-32602).
var errMcpUnknownArgument = errors.New("unknown argument")

// mcpArgAliases maps unambiguous singular/plural caller aliases onto canonical
// schema property names without changing the advertised tool schemas.
var mcpArgAliases = map[string]map[string]string{
	"list":         {"summary_only": "summary-only"},
	"copy":         {"source": "sources"},
	"move":         {"source": "sources"},
	"delete":       {"path": "paths", "allow_missing": "allow-missing"},
	"find_text":    {"path": "paths"},
	"replace_text": {"path": "paths"},
	"exists":       {"path": "paths"},
	"write_text":   {"create_parents": "create-parents", "if_changed": "if-changed"},
	"read_text": {"file": "files", "path": "files", "paths": "files",
		"keep_eol": "keep-eol", "max_bytes": "max-bytes", "max_file_bytes": "max-bytes",
		"if_exists": "if-exists", "allow_missing": "if-exists", "include_stat": "include-stat",
		"from_dirs": "from-dir", "from_dir": "from-dir", "exclude_dir": "exclude-dir", "max_files": "max-files"},
}

// mcpExclusiveArgs lists canonical parameter pairs that may never appear together.
var mcpExclusiveArgs = map[string][][2]string{
	"list": {{"path", "paths"}},
	"copy": {{"destination", "to"}},
	"move": {{"destination", "to"}},
	// The command refuses --from-dir beside file paths (FILEDO-1741).
	"read_text": {{"files", "from-dir"}},
}

// arguments reads the arguments object, normalizes unambiguous aliases and
// parameter shapes, rejects conflicting pairs, and refuses every name the table
// does not have.
func (t mcpTool) arguments(raw json.RawMessage) (map[string]json.RawMessage, error) {
	a := map[string]json.RawMessage{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &a); err != nil {
			return nil, fmt.Errorf("%w: arguments must be an object", errMcpUnknownArgument)
		}
	}
	for name, value := range a {
		if bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			delete(a, name)
		}
	}
	if err := t.normalizeArguments(a); err != nil {
		return nil, err
	}
	properties := t.inputSchema["properties"].(map[string]interface{})
	for name := range a {
		if _, ok := properties[name]; !ok {
			return nil, fmt.Errorf("%w %q of %s", errMcpUnknownArgument, name, t.name)
		}
	}
	return a, nil
}

func (t mcpTool) normalizeArguments(a map[string]json.RawMessage) error {
	if aliases := mcpArgAliases[t.name]; len(aliases) > 0 {
		origin := map[string]string{}
		for _, name := range slices.Sorted(maps.Keys(a)) {
			canon := name
			if target, ok := aliases[name]; ok {
				canon = target
			}
			if prev, exists := origin[canon]; exists {
				return fmt.Errorf("conflicting arguments %q and %q of %s", prev, name, t.name)
			}
			origin[canon] = name
		}
		for alias, canon := range aliases {
			if value, ok := a[alias]; ok {
				a[canon] = value
				delete(a, alias)
			}
		}
	}
	for _, pair := range mcpExclusiveArgs[t.name] {
		_, has0 := a[pair[0]]
		_, has1 := a[pair[1]]
		if has0 && has1 {
			return fmt.Errorf("conflicting arguments %q and %q of %s", pair[0], pair[1], t.name)
		}
	}
	if t.name == "list" {
		if raw, ok := a["path"]; ok {
			if list, isArr := mcpUnwrapStringArray(raw); isArr {
				b, err := json.Marshal(list)
				if err != nil {
					return err
				}
				a["paths"] = b
				delete(a, "path")
			}
		}
	}
	properties := t.inputSchema["properties"].(map[string]interface{})
	for name, raw := range a {
		if prop, ok := properties[name]; ok && mcpIsStringArraySchema(prop) {
			a[name] = mcpNormalizeStringArray(raw)
		}
	}
	if t.name == "read_text" {
		if raw, ok := a["files"]; ok {
			a["files"] = mcpNormalizeRangedFiles(raw)
		}
	}
	return nil
}

func mcpIsStringArraySchema(prop interface{}) bool {
	m, ok := prop.(map[string]interface{})
	if !ok || m["type"] != "array" {
		return false
	}
	items, ok := m["items"].(map[string]interface{})
	return ok && items["type"] == "string"
}

func mcpUnwrapStringArray(raw json.RawMessage) ([]string, bool) {
	var list []string
	if err := json.Unmarshal(raw, &list); err == nil {
		if list == nil {
			list = []string{}
		}
		return list, true
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		trimmed := strings.TrimSpace(s)
		if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
			var inner []string
			if err := json.Unmarshal([]byte(trimmed), &inner); err == nil {
				if inner == nil {
					inner = []string{}
				}
				return inner, true
			}
		}
	}
	return nil, false
}

func mcpNormalizeStringArray(raw json.RawMessage) json.RawMessage {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] == '[' {
		return raw
	}
	if list, ok := mcpUnwrapStringArray(trimmed); ok {
		if b, err := json.Marshal(list); err == nil {
			return b
		}
		return raw
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err == nil {
		if b, err := json.Marshal([]string{s}); err == nil {
			return b
		}
	}
	return raw
}

func mcpNormalizeRangedFiles(raw json.RawMessage) json.RawMessage {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return raw
	}
	switch trimmed[0] {
	case '"':
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return raw
		}
		inner := strings.TrimSpace(s)
		if strings.HasPrefix(inner, "[") && strings.HasSuffix(inner, "]") {
			var elems []json.RawMessage
			if err := json.Unmarshal([]byte(inner), &elems); err == nil && mcpArePathsOrObjects(elems) {
				return mcpNormalizeRangedSlice(elems, json.RawMessage(inner))
			}
		}
		if b, err := json.Marshal([]map[string]string{{"path": s}}); err == nil {
			return b
		}
		return raw
	case '{':
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(trimmed, &obj); err != nil {
			return raw
		}
		out := make([]byte, 0, len(trimmed)+2)
		out = append(out, '[')
		out = append(out, trimmed...)
		out = append(out, ']')
		return out
	case '[':
		var elems []json.RawMessage
		if err := json.Unmarshal(trimmed, &elems); err != nil {
			return raw
		}
		return mcpNormalizeRangedSlice(elems, raw)
	default:
		return raw
	}
}

func mcpArePathsOrObjects(elems []json.RawMessage) bool {
	for _, elem := range elems {
		t := bytes.TrimSpace(elem)
		if len(t) == 0 || (t[0] != '"' && t[0] != '{') {
			return false
		}
	}
	return true
}

func mcpNormalizeRangedSlice(elems []json.RawMessage, fallback json.RawMessage) json.RawMessage {
	if len(elems) == 0 {
		return fallback
	}
	out := make([]json.RawMessage, 0, len(elems))
	changed := false
	for _, elem := range elems {
		t := bytes.TrimSpace(elem)
		if len(t) > 0 && t[0] == '"' {
			var s string
			if err := json.Unmarshal(t, &s); err != nil {
				return fallback
			}
			b, err := json.Marshal(map[string]string{"path": s})
			if err != nil {
				return fallback
			}
			out = append(out, b)
			changed = true
			continue
		}
		out = append(out, elem)
	}
	if !changed {
		return fallback
	}
	b, err := json.Marshal(out)
	if err != nil {
		return fallback
	}
	return b
}

// commandLine turns the arguments into the words of the command. cleanup removes the temporary file it may have
// written into tempDir.
func (t mcpTool) commandLine(a map[string]json.RawMessage, tempDir string) (line []string, cleanup func(), err error) {
	if t.command == "write-text" {
		return t.writeTextLine(a, tempDir)
	}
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
		items          []string // paths of checksum and file_info
	)
	isCopyMove := t.name == "copy" || t.name == "move"
	for _, target := range t.targets {
		raw, ok := a[target.name]
		if !ok {
			if target.required {
				return nil, cleanup, fmt.Errorf("%s is required", target.name)
			}
			continue
		}
		if target.manifest {
			file, err := mcpWriteManifest(raw, tempDir)
			if err != nil {
				return nil, cleanup, err
			}
			cleanup = func() { _ = os.Remove(file) }
			line = append(line, mapFromFlag+"="+file)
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
			if target.name == mcpItemPaths.name && (t.command == "hash" || t.command == "info") {
				items = append(items, abs)
				continue
			}
			if target.flag != "" {
				line = append(line, target.flag+"="+abs)
				continue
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
			if mcpToIsExistingFolder(t.command, sources, absTo) {
				dest, err := mcpIntoFolder(t.command, sources, absTo)
				if err != nil {
					return nil, cleanup, fmt.Errorf("%s: %w", mcpExactTo.name, err)
				}
				line = append(line, dest)
				break
			}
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
	if t.command == "list" {
		_, one := a[mcpListPath.name]
		if _, several := a[mcpListPaths.name]; one == several {
			return nil, cleanup, errors.New("give path (one folder) or paths (a list of folders), not both")
		}
	}
	if t.command == "read-text" && a["files"] == nil && a["from-dir"] == nil {
		return nil, cleanup, errors.New("give files or from-dir")
	}
	if t.command == "hash" || t.command == "info" {
		_, one := a[mcpItemPath.name]
		if _, several := a[mcpItemPaths.name]; one == several {
			return nil, cleanup, errors.New("give path (one item) or paths (a list of items), not both")
		}
	}
	if items != nil {
		file, err := mcpWriteItems(items, tempDir)
		if err != nil {
			return nil, cleanup, err
		}
		cleanup = func() { _ = os.Remove(file) }
		line = append(line, itemsFromFlag+"="+file)
	}
	if t.command == "info" {
		// Rows are asked word first; the single-item answer stays target first.
		if items != nil || a["only"] != nil || mcpBoolOn(a["allow-missing"]) {
			line = append([]string{"info"}, line...)
		} else {
			line = append(line, "info")
		}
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
	fixed := t.fixed
	// `--only=text` is the default of read_text, not a rule: `only` replaces it and `base64` takes none.
	if t.command == "read-text" && (a["only"] != nil || mcpBoolOn(a["base64"])) {
		fixed = nil
	}
	if t.command == "archive.extract" && mcpBoolOn(a["base64"]) {
		fixed = nil // `--base64` stands instead of `--text`
	}
	line = append(line, fixed...)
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

// mcpToIsExistingFolder reports whether copy/move `to` names an existing
// non-device folder that should receive the sources via mcpIntoFolder, while
// keeping case-only folder renames on move routed through mcpExactTarget.
func mcpToIsExistingFolder(command string, sources []string, absTo string) bool {
	if mcpIsDevice(absTo) {
		return false
	}
	info, err := os.Stat(absTo)
	if err != nil || !info.IsDir() {
		return false
	}
	if command == "move" && len(sources) == 1 && isCaseOnlyRename(sources[0], absTo) {
		return false
	}
	return true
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

// mcpWriteManifest puts the pairs into a manifest file for `--map-from`. Each path is made absolute here, so the
// server's working folder decides it and no path meets the command line.
func mcpWriteManifest(raw json.RawMessage, tempDir string) (string, error) {
	var items []map[string]string
	if err := json.Unmarshal(raw, &items); err != nil || len(items) == 0 {
		return "", errors.New("items must be a list of {src, dst, expectSha256}")
	}
	var body bytes.Buffer
	for i, item := range items {
		for name := range item {
			if name != "src" && name != "dst" && name != "expectSha256" {
				return "", fmt.Errorf("%w %q in items", errMcpUnknownArgument, name)
			}
		}
		row := mapFromRow{ExpectSha256: item["expectSha256"]}
		for name, to := range map[string]*string{"src": &row.Src, "dst": &row.Dst} {
			given := item[name]
			abs, err := mcpPathArg(given)
			if err != nil {
				return "", fmt.Errorf("items[%d].%s: %w", i, name, err)
			}
			// Making a path absolute drops a trailing separator, which the command refuses in dst.
			if name == "dst" && (strings.HasSuffix(given, `\`) || strings.HasSuffix(given, "/")) && !strings.HasSuffix(abs, `\`) {
				abs += `\`
			}
			*to = abs
		}
		line, err := json.Marshal(row)
		if err != nil {
			return "", err
		}
		body.Write(line)
		body.WriteByte('\n')
	}
	f, err := os.CreateTemp(tempDir, "pairs-*.jsonl")
	if err != nil {
		return "", fmt.Errorf("cannot write the pairs: %w", err)
	}
	_, werr := f.Write(body.Bytes())
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		_ = os.Remove(f.Name())
		return "", fmt.Errorf("cannot write the pairs: %w", werr)
	}
	return f.Name(), nil
}

// mcpWritePairs puts the replacements into a file for `--pairs`, so no text meets the command line. Only the three
// fields of the table go in: the file form also reads texts from files, which this function does not offer.
// mcpWriteItems hands several paths over as the --items-from list, so the
// answer is rows and no command line grows with the list.
func mcpWriteItems(items []string, tempDir string) (string, error) {
	f, err := os.CreateTemp(tempDir, "items-*.txt")
	if err != nil {
		return "", fmt.Errorf("cannot write the list of paths: %w", err)
	}
	_, werr := f.WriteString(strings.Join(items, "\n") + "\n")
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		_ = os.Remove(f.Name())
		return "", fmt.Errorf("cannot write the list of paths: %w", werr)
	}
	return f.Name(), nil
}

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
