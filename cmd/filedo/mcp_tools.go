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
	"time"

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
	group       *mcpGroup // a grouped function (FILEDO-1924): {action, args}
	prebuilt    []string  // the words a grouped call has spelled already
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

const (
	mcpHostParamText     = "Remote computer."
	mcpFromHostParamText = "Source computer."
	mcpToHostParamText   = "Destination computer."

	mcpFindTextDefaultMaxMatches     = 250
	mcpFindTextDefaultMaxAnswerBytes = 48 << 10 // 49152 bytes, safely below MCP client tool-result limits
)

var mcpFuncs = []mcpFunc{
	{name: "sizes", title: "Folder sizes", command: "sizes", targets: []mcpTarget{mcpFolderPath},
		params: []string{"depth", "limit", "host"}, readOnly: true, noDevice: true},
	{name: "list", title: "List files", command: "list", targets: []mcpTarget{mcpListPath, mcpListPaths},
		params: []string{"name", "newer", "older", "min-size", "max-size", "type", "depth", "sort", "asc", "desc", "limit", "links", "exclude-hidden", "gitignore", "summary-only", "hash", "fingerprint", "host"}, readOnly: true,
		texts: map[string]string{"name": "Name or path glob, e.g. *.go, src/**/*.{ts,tsx}.", "gitignore": "Honor .gitignore.", "summary-only": "Totals only, no rows.", "hash": "Checksum per file.", "fingerprint": "fp1: SHA-256 tree fingerprint."}},
	{name: "checksum", title: "Checksum", command: "hash", targets: []mcpTarget{mcpItemPath, mcpItemPaths},
		description: "SHA-256, SHA-384, SHA-512, SHA-1, MD5 or CRC32 of a file or of the files of a folder; `expect` checks one file against a known value. Read-only.",
		params:      []string{"algo", "expect", "host"}, readOnly: true},
	{name: "compare", title: "Compare", command: "compare",
		description: "Differences between two folder trees or two files. Read-only; `strict` makes a difference a finding (exit code 1).",
		targets: []mcpTarget{{name: "source", required: true, description: "First folder or file."},
			{name: "destination", required: true, description: "Second folder or file."}},
		params: []string{"by-hash", "strict", "host", "from-host", "to-host"}, readOnly: true},
	// `list-out` writes a file, so it is not offered.
	{name: "find_text", title: "Find text", command: "find-text",
		description: "Search the text of files and folder trees. Every `pattern` gets its own answer; `context` returns the lines around the matches. Read-only.",
		targets:     []mcpTarget{{name: "paths", many: true, required: true, description: "Folders or files to search."}},
		params:      []string{"pattern", "context", "before", "after", "regex", "ignore-case", "multiline", "type", "name", "exclude", "depth", "newer", "encoding", "max-matches", "max-file-bytes", "offset", "files-only", "count", "only-matching", "binary", "in-archive", "gitignore", "max-line-chars", "exclude-line", "compact", "host"},
		required:    []string{"pattern"}, readOnly: true, noDevice: true,
		texts: map[string]string{"before": "Lines before.", "after": "Lines after.", "multiline": "Match across lines.", "type": "File type preset.", "max-matches": "Cap per pattern (default 250; 0 = all).", "max-file-bytes": "Skip larger files (default 64MB).", "offset": "Skip N sorted items; page with nextOffset.", "count": "Counts per file.", "only-matching": "Match text only.", "in-archive": "Search zip/msix entries.", "gitignore": "Honor .gitignore.", "max-line-chars": "Cut each line.", "exclude-line": "Drop matching lines.", "compact": "Group hits by file."}},
	{name: "read_text", title: "Read text", command: "read-text",
		description: "Read text files or parts of them, as UTF-8; an unreadable file is named, the others arrive. Up to 1 MB unless `max-bytes`. Read-only.",
		targets: []mcpTarget{{name: "files", many: true, ranged: true, description: "Files to read, or from-dir."},
			{name: "from-dir", many: true, flag: "--from-dir", description: "Folders whose files to read."}},
		params: []string{"head", "tail", "offset", "length", "max-bytes", "encoding", "keep-eol", "base64", "only", "if-exists", "include-stat", "name", "exclude-dir", "max-files", "max-line-chars", "include-line", "exclude-line", "compact", "regex", "ignore-case", "host"},
		fixed:  []string{"--only=text"}, readOnly: true,
		texts: map[string]string{"keep-eol": "Keep line endings.", "base64": "Exact bytes, binary too.", "only": "Default text.",
			"if-exists": "A missing file is a row, not an error.", "include-stat": "Add modTime and kind.",
			"name": "from-dir: file globs.", "exclude-dir": "from-dir: folders to skip.", "max-files": "from-dir: file cap.",
			"max-line-chars": "Cut each line.", "include-line": "Keep matching lines.", "exclude-line": "Drop matching lines.",
			"compact": "Short answer.",
			"regex":   "Line patterns are .NET regex.", "ignore-case": "In line patterns."}},
	// `archive extract` writes files unless it has `--text` or `--base64`. commandLine always gives it one of the
	// two, and beside them the command refuses every option that writes; `out`, `to` and `replace` are not offered.
	{name: "read_archive", title: "Read archive entries", command: "archive.extract",
		description: "Read files inside a zip (apk, jar, msix too) as UTF-8 text, or exact bytes, CRC checked, without unpacking it. Up to 1 MB unless `max-bytes`. Read-only.",
		targets:     []mcpTarget{{name: "path", required: true, description: "Zip file."}},
		params:      []string{"entry", "encoding", "max-bytes", "base64", "host"}, required: []string{"entry"},
		fixed: []string{"--text"}, readOnly: true, noDevice: true,
		texts: map[string]string{"entry": "Paths inside the archive.", "encoding": "Explicit input encoding.", "base64": "Exact bytes, binary too."}},
	{name: "replace_text", title: "Replace text", command: "replace-text",
		targets: []mcpTarget{{name: "paths", many: true, required: true, description: "Text files or wildcard patterns to change."}},
		params:  []string{"pairs", "regex", "line-endings", "dry-run", "host"}, fixed: []string{"--no-undo"},
		texts: map[string]string{"line-endings": "After the pairs, or without them: give every line ending of the file this form (auto: the one it uses most)."}},
	{name: "write_text", title: "Write text", command: "write-text",
		description: "Write one file (path) or many (writes) atomically; every item is checked before the first write. No undo.",
		targets:     []mcpTarget{{name: "path", description: "File to write."}}, // writes and mode: mcpWriteTextSchema
		params:      []string{"text", "base64", "create-parents", "if-changed", "expect-version", "line-endings", "host"},
		texts: map[string]string{"create-parents": "Make missing folders.", "if-changed": "Leave an identical file alone.", "expect-version": "Expected version from read_text.",
			"line-endings": "Line endings of the text written; default as given, auto follows the existing file (use it with append)."}},
	{name: "copy", title: "Copy", command: "copy", targets: []mcpTarget{mcpSources, mcpDest, mcpExactTo},
		description: "Copy files or folders with automatic strategy selection and safe no-replace writes. With replace, an overwritten version is lost for good: no Recycle Bin, no undo. A copy of many items names a clash list and a failed-items list (clashList, failedList) to run again with --items-from.",
		params:      []string{"replace", "dry-run", "host", "from-host", "to-host"}, fixed: []string{"--permanent"}},
	{name: "move", title: "Move", command: "move",
		description: "Move files or folders without using the Recycle Bin. Without `yes` nothing is moved and the answer asks for confirmation; `replace` overwrites existing targets.",
		targets:     []mcpTarget{mcpSources, mcpDest, mcpExactTo},
		params:      []string{"replace", "yes", "dry-run", "host", "from-host", "to-host"}, fixed: []string{"--permanent"}},
	{name: "copy_batch", title: "Copy pairs", command: "copy", targets: []mcpTarget{mcpPairs},
		description: "Copy many files, each to its own exact path, in one call. All pairs are checked before the first write; data.files answers for each. With replace, an overwritten version is lost for good: no Recycle Bin, no undo.",
		params:      []string{"create-parents", "replace", "verify-sha256", "dry-run", "host", "from-host", "to-host"}, fixed: []string{"--permanent"},
		texts: mcpBatchTexts},
	{name: "move_batch", title: "Move pairs", command: "move", targets: []mcpTarget{mcpPairs},
		description: "Move many files, each to its own exact path, in one call, without the Recycle Bin. Needs `yes`; data.files answers for each pair.",
		params:      []string{"create-parents", "replace", "verify-sha256", "yes", "dry-run", "host", "from-host", "to-host"}, fixed: []string{"--permanent"},
		texts: mcpBatchTexts},
	{name: "delete", title: "Delete", command: "delete",
		description: "Permanently delete files, folders or wildcard patterns (does not use the Recycle Bin). Without `yes` nothing is deleted and the answer asks for confirmation.",
		targets:     []mcpTarget{{name: "paths", many: true, required: true, description: "Files, folders or wildcard patterns to delete."}},
		params:      []string{"yes", "dry-run", "allow-missing", "host"}, fixed: []string{"--permanent"},
		texts: map[string]string{"allow-missing": "Skip missing items."}},
	{name: "undo", title: "Undo", command: "undo",
		description: "Without `run-id`, list the runs that can be undone. With it, restore that run.",
		params:      []string{"run-id", "limit", "all", "dry-run", "host"}},
	{name: "wait", title: "Wait", command: "wait",
		description: "Wait for a file, folder, text, PID, port or agent message, with timeout. Read-only.",
		targets:     []mcpTarget{{name: "path", description: "File or folder."}},
		params:      []string{"exists", "absent", "stable", "unlocked", "contains", "from-start", "pid", "any", "all", "allow-missing", "port", "while-pid", "listen-pid", "message", "kind", "agent-id", "project", "ticket", "timeout", "poll", "host"},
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
			"message":       "New agent message.",
			"kind":          "Message kinds.",
			"agent-id":      "Caller agent id.",
			"project":       "Caller project.",
			"ticket":        "Caller ticket.",
			"timeout":       "Max wait.",
			"poll":          "Poll step.",
		}},
	{name: "file_info", title: "File information", command: "info", targets: []mcpTarget{mcpItemPath, mcpItemPaths},
		description: "Information on a file, folder or share; `hash` and `text` probe a file. Read-only.",
		params:      []string{"hash", "text", "only", "allow-missing", "host"}, readOnly: true, noDevice: true,
		texts: map[string]string{"only": "Answer fields, such as size,modTime,version.", "allow-missing": "A missing item is a row, not an error."}},
	{name: "processes", title: "Processes", command: "query.processes",
		params: []string{"name", "pid", "details", "modules", "threads", "host"}, readOnly: true},
	{name: "past", title: "Past activity", command: "query.past",
		params: []string{"topic", "last", "from", "to", "name", "text", "path", "limit", "host"}, required: []string{"topic"}, readOnly: true},
	{name: "exists", title: "Path exists", command: "exists",
		targets: []mcpTarget{{name: "paths", many: true, required: true, description: "Files or folders to check."}},
		params:  []string{"resolve", "host"}, readOnly: true},
	{name: "android_log", title: "Android logcat", command: "android.log",
		description: "Read Android logcat over adb or wait for text. Never clears unless clear is true; requires Android host.",
		params:      []string{"app", "tag", "level", "limit", "timeout", "contains", "from-start", "all", "clear", "host"},
		texts: map[string]string{
			"app":        "Package name.",
			"tag":        "Logcat tag filter.",
			"level":      "Min priority level.",
			"limit":      "Max lines (default 200).",
			"timeout":    "Max wait or capture.",
			"contains":   "Wait for text.",
			"from-start": "Wait from buffer start.",
			"all":        "Match all contains.",
			"clear":      "Run logcat -c first.",
		}},
	{name: "android_packages", title: "Android packages", command: "android.packages",
		description: "List Android packages with versions, or update in place via local APK (install -r). No uninstall or clear data; requires Android host.",
		params:      []string{"name", "third-party", "system", "limit", "install", "host"},
		texts: map[string]string{
			"name":        "Package substring.",
			"third-party": "User-installed only.",
			"system":      "System packages only.",
			"limit":       "Max rows.",
			"install":     "Local .apk update path.",
		}},
	{name: "power", title: "Computer power", command: "power",
		description: "Shut down, restart, sleep or hibernate a computer, switch its screen off or on, wake another one by Wake-on-LAN, or cancel a waiting change. Changes need `yes` and the owner's switch; ask first when a person uses that computer. `status` only reads.",
		params:      []string{"action", "delay", "wake-after", "mac", "reopen-apps", "force", "yes", "host"}, required: []string{"action"},
		texts: map[string]string{
			"action":      "What to do.",
			"delay":       "Waiting time before it; 15s for shutdown and restart, 5s for sleep.",
			"wake-after":  "Wake from sleep after this time.",
			"mac":         "wake: network adapter address.",
			"reopen-apps": "restart: sign in again and reopen programs.",
			"force":       "shutdown, restart: close programs by force; unsaved work is lost.",
		}},
	{name: "devices", title: "Devices", command: "devices",
		description: "List computers and Android devices with connectivity and lease state, or claim, release, renew or sweep leases.",
		params:      []string{"fresh", "kind", "name", "timeout"}, readOnly: false,
		texts: map[string]string{
			"fresh":   "Bypass probe cache.",
			"kind":    "Filter by kind.",
			"name":    "Filter by name or serial.",
			"timeout": "Per-probe timeout.",
		}},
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
			} else if id == "host" {
				description = mcpHostParamText
			} else if id == "from-host" {
				description = mcpFromHostParamText
			} else if id == "to-host" {
				description = mcpToHostParamText
			}
			t.params[id] = param
			properties[id] = mcpParamSchema(id, param, description)
		}
		if f.command == "write-text" {
			mcpWriteTextSchema(properties)
		}
		if f.command == "devices" {
			mcpDevicesSchema(properties)
		}
		if isMCPBackgroundTool(f.name) {
			properties["background"] = map[string]interface{}{
				"type":        "boolean",
				"description": mcpBackgroundParamText,
			}
		}
		required = append(required, f.required...)
		t.inputSchema = map[string]interface{}{"type": "object", "properties": properties, "additionalProperties": false}
		if len(required) > 0 {
			t.inputSchema["required"] = required
		}
		tools = append(tools, t)
	}
	tools = append(tools, mcpBackgroundRunTool(), mcpSessionTool(), mcpAgentsTool())
	grouped, err := mcpGroupTools(cat, commands)
	if err != nil {
		return nil, err
	}
	return append(tools, grouped...), nil
}

func mcpDevicesSchema(properties map[string]interface{}) {
	properties["action"] = map[string]interface{}{
		"type":        "string",
		"enum":        []string{"list", "claim", "release", "renew", "sweep"},
		"description": "Action; default list.",
	}
	properties["targets"] = map[string]interface{}{
		"type":        "array",
		"items":       map[string]interface{}{"type": "string"},
		"minItems":    1,
		"description": "Device names or lease keys.",
	}
	properties["any"] = map[string]interface{}{
		"type":        "boolean",
		"description": "claim: first free target.",
	}
	properties["all"] = map[string]interface{}{
		"type":        "boolean",
		"description": "release/renew: all caller leases.",
	}
	properties["reason"] = map[string]interface{}{
		"type":        "string",
		"description": "claim: lease reason.",
	}
	properties["holder"] = map[string]interface{}{
		"type":        "string",
		"description": "Holder label.",
	}
	properties["session"] = map[string]interface{}{
		"type":        "string",
		"description": "Caller session id.",
	}
	properties["project"] = map[string]interface{}{
		"type":        "string",
		"description": "claim: project name.",
	}
	properties["owner-session"] = map[string]interface{}{
		"type":        "string",
		"description": "release: finished session id.",
	}
}

func (t mcpTool) devicesCommandLine(a map[string]json.RawMessage) ([]string, func(), error) {
	action := "list"
	if rawAction, ok := a["action"]; ok {
		if err := json.Unmarshal(rawAction, &action); err != nil {
			return nil, func() {}, errors.New("action must be a string")
		}
		action = strings.ToLower(strings.TrimSpace(action))
	}
	var allowed map[string]bool
	switch action {
	case "list":
		allowed = map[string]bool{"action": true, "fresh": true, "kind": true, "name": true, "timeout": true}
	case "claim":
		allowed = map[string]bool{"action": true, "targets": true, "any": true, "reason": true, "holder": true, "session": true, "project": true}
	case "release":
		allowed = map[string]bool{"action": true, "targets": true, "all": true, "holder": true, "session": true, "owner-session": true}
	case "renew":
		allowed = map[string]bool{"action": true, "targets": true, "all": true, "holder": true, "session": true}
	case "sweep":
		allowed = map[string]bool{"action": true}
	default:
		return nil, func() {}, fmt.Errorf("action must be one of list, claim, release, renew, sweep, not %q", action)
	}
	for _, key := range slices.Sorted(maps.Keys(a)) {
		if !allowed[key] {
			return nil, func() {}, fmt.Errorf("%s is not valid for devices %s", key, action)
		}
	}

	if action == "list" {
		line := []string{"devices"}
		for _, id := range []string{"fresh", "kind", "name", "timeout"} {
			raw, ok := a[id]
			if !ok {
				continue
			}
			words, err := t.paramWords(id, raw)
			if err != nil {
				return nil, func() {}, fmt.Errorf("%s: %w", id, err)
			}
			line = append(line, words...)
		}
		return append(line, "nohist"), func() {}, nil
	}
	if action == "sweep" {
		return []string{"devices", "sweep"}, func() {}, nil
	}

	line := []string{"devices", action}
	for _, flagKey := range []string{"any", "all"} {
		if !allowed[flagKey] {
			continue
		}
		if raw, ok := a[flagKey]; ok {
			var on bool
			if err := json.Unmarshal(raw, &on); err != nil {
				return nil, func() {}, fmt.Errorf("%s: must be true or false", flagKey)
			}
			if on {
				line = append(line, "--"+flagKey)
			}
		}
	}
	for _, key := range []string{"reason", "holder"} {
		if !allowed[key] {
			continue
		}
		if raw, ok := a[key]; ok {
			var v string
			if err := json.Unmarshal(raw, &v); err != nil {
				return nil, func() {}, fmt.Errorf("%s: must be a string", key)
			}
			if hasControlChar(v) {
				return nil, func() {}, fmt.Errorf("%s: must not contain control characters", key)
			}
			line = append(line, "--"+key+"="+v)
		}
	}
	for _, key := range []string{"session", "project", "owner-session"} {
		if !allowed[key] {
			continue
		}
		if raw, ok := a[key]; ok {
			var v string
			if err := json.Unmarshal(raw, &v); err != nil {
				return nil, func() {}, fmt.Errorf("%s: must be a string", key)
			}
			v = strings.TrimSpace(v)
			if v == "" || hasControlChar(v) {
				return nil, func() {}, fmt.Errorf("%s: must be non-empty without control characters", key)
			}
			line = append(line, "--"+key+"="+v)
		}
	}

	rawTargets, hasTargets := a["targets"]
	if action == "claim" && !hasTargets {
		return nil, func() {}, errors.New("targets is required for devices claim")
	}
	if hasTargets {
		vals, err := mcpStrings(rawTargets, true)
		if err != nil || len(vals) == 0 {
			return nil, func() {}, errors.New("targets must be a non-empty list of device names or lease keys")
		}
		line = append(line, "--")
		for _, v := range vals {
			tVal := strings.TrimSpace(v)
			if tVal == "" || hasControlChar(tVal) {
				return nil, func() {}, errors.New("targets must be non-empty without control characters")
			}
			line = append(line, tVal)
		}
	}
	return line, func() {}, nil
}

const mcpAgentsToolName = "agents"

func mcpAgentsTool() mcpTool {
	return mcpTool{
		mcpFunc: mcpFunc{
			name:        mcpAgentsToolName,
			title:       "Agents",
			command:     "agents",
			description: "List active agents, send/read/confirm messages, or run ticket-scoped Q&A exchanges (authority: agent, not owner).",
		},
		inputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"action":            map[string]interface{}{"type": "string", "enum": []string{"list", "send", "read", "confirm", "ask", "answer", "exchanges"}, "description": "Action."},
				"project":           map[string]interface{}{"type": "string", "description": "list: filter; others: caller project."},
				"state":             map[string]interface{}{"type": "string", "enum": []string{"alive", "silent"}, "description": "list: state filter."},
				"kind":              map[string]interface{}{"type": "string", "description": "send: stop|pause|attention|info; read: kind filter."},
				"to-agent":          map[string]interface{}{"type": "string", "description": "send/ask: target agent id."},
				"to-project":        map[string]interface{}{"type": "string", "description": "send: target project."},
				"to-ticket":         map[string]interface{}{"type": "string", "description": "send: target ticket."},
				"text":              map[string]interface{}{"type": "string", "description": "send/ask/answer: text."},
				"ticket":            map[string]interface{}{"type": "string", "description": "Ticket id."},
				"exchange":          map[string]interface{}{"type": "string", "description": "ask/answer/exchanges: exchange id."},
				"max-rounds":        map[string]interface{}{"type": "integer", "minimum": 1, "description": "ask: max Q&A rounds."},
				"status":            map[string]interface{}{"type": "string", "enum": []string{"open", "closed"}, "description": "exchanges: status filter."},
				"paths":             map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}, "description": "send: related paths."},
				"ttl-minutes":       map[string]interface{}{"type": "integer", "minimum": 1, "description": "send: expiry minutes."},
				"expires-at":        map[string]interface{}{"type": "string", "description": "send: expiry RFC3339."},
				"msg-id":            map[string]interface{}{"type": "string", "description": "send/confirm: message id."},
				"agent-id":          map[string]interface{}{"type": "string", "description": "Caller agent id."},
				"agent-name":        map[string]interface{}{"type": "string", "description": "Caller name."},
				"program":           map[string]interface{}{"type": "string", "description": "Caller program."},
				"sender-ticket":     map[string]interface{}{"type": "string", "description": "send: sender ticket."},
				"target-type":       map[string]interface{}{"type": "string", "enum": []string{"agent", "project", "ticket"}, "description": "read: target type."},
				"target-value":      map[string]interface{}{"type": "string", "description": "read: target value."},
				"include-confirmed": map[string]interface{}{"type": "boolean", "description": "read: include confirmed."},
				"include-others":    map[string]interface{}{"type": "boolean", "description": "read: include others."},
				"include-expired":   map[string]interface{}{"type": "boolean", "description": "read: include expired."},
				"sent-by-me":        map[string]interface{}{"type": "boolean", "description": "read: own sent messages."},
				"no-delivery-ack":   map[string]interface{}{"type": "boolean", "description": "read: skip delivery ack."},
				"note":              map[string]interface{}{"type": "string", "description": "confirm: note."},
			},
			"required":             []string{"action"},
			"additionalProperties": false,
		},
	}
}

func (t mcpTool) agentsCommandLine(a map[string]json.RawMessage) ([]string, func(), error) {
	rawAction, ok := a["action"]
	if !ok {
		return nil, func() {}, errors.New("action is required")
	}
	var action string
	if err := json.Unmarshal(rawAction, &action); err != nil {
		return nil, func() {}, errors.New("action must be a string")
	}
	action = strings.ToLower(strings.TrimSpace(action))
	switch action {
	case "list", "send", "read", "confirm", "ask", "answer", "exchanges":
	default:
		return nil, func() {}, fmt.Errorf("action must be one of list, send, read, confirm, ask, answer, exchanges, not %q", action)
	}
	line := []string{"agents", action}
	stringKeys := []string{
		"project", "state", "to-agent", "to-project", "to-ticket", "text", "ticket",
		"expires-at", "msg-id", "agent-id", "agent-name", "program", "sender-ticket",
		"target-type", "target-value", "note", "status",
	}
	for _, key := range stringKeys {
		raw, present := a[key]
		if !present {
			continue
		}
		var v string
		if err := json.Unmarshal(raw, &v); err != nil {
			return nil, func() {}, fmt.Errorf("%s: must be a string", key)
		}
		if strings.ContainsRune(v, 0) {
			return nil, func() {}, fmt.Errorf("%s: must not contain NUL bytes", key)
		}
		line = append(line, "--"+key+"="+v)
	}
	if raw, present := a["exchange"]; present {
		var v string
		if err := json.Unmarshal(raw, &v); err != nil {
			return nil, func() {}, errors.New("exchange: must be a string")
		}
		if strings.ContainsRune(v, 0) {
			return nil, func() {}, errors.New("exchange: must not contain NUL bytes")
		}
		if action == "exchanges" {
			line = append(line, "--id="+v)
		} else {
			line = append(line, "--exchange="+v)
		}
	}
	if raw, present := a["max-rounds"]; present {
		var n float64
		if err := json.Unmarshal(raw, &n); err != nil || n != math.Trunc(n) || n < 1 || n > math.MaxInt32 {
			return nil, func() {}, errors.New("max-rounds: must be a positive whole number")
		}
		line = append(line, "--max-rounds="+strconv.Itoa(int(n)))
	}
	if raw, present := a["kind"]; present {
		vals, err := mcpStrings(raw, true)
		if err != nil {
			return nil, func() {}, errors.New("kind: must be a string")
		}
		for _, v := range vals {
			if strings.ContainsRune(v, 0) {
				return nil, func() {}, errors.New("kind: must not contain NUL bytes")
			}
			line = append(line, "--kind="+v)
		}
	}
	if raw, present := a["paths"]; present {
		vals, err := mcpStrings(raw, true)
		if err != nil {
			return nil, func() {}, errors.New("paths: must be a list of strings")
		}
		for _, v := range vals {
			if strings.ContainsRune(v, 0) {
				return nil, func() {}, errors.New("paths: must not contain NUL bytes")
			}
			line = append(line, "--path="+v)
		}
	}
	if raw, present := a["ttl-minutes"]; present {
		var n float64
		if err := json.Unmarshal(raw, &n); err != nil || n != math.Trunc(n) || n < 1 || n > math.MaxInt32 {
			return nil, func() {}, errors.New("ttl-minutes: must be a positive whole number")
		}
		line = append(line, "--ttl-minutes="+strconv.Itoa(int(n)))
	}
	for _, key := range []string{"include-confirmed", "include-others", "include-expired", "sent-by-me", "no-delivery-ack"} {
		raw, present := a[key]
		if !present {
			continue
		}
		var on bool
		if err := json.Unmarshal(raw, &on); err != nil {
			return nil, func() {}, fmt.Errorf("%s: must be true or false", key)
		}
		if on {
			line = append(line, "--"+key)
		}
	}
	if action == "list" || action == "exchanges" {
		line = append(line, "nohist")
	}
	return line, func() {}, nil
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
			"description": "Replacements, applied in order. Texts go in as they are, with line breaks and quotes. \\n matches any line ending (\\r never does) and is written as the ending found there.",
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

var errMcpNoReplacement = errors.New("give pairs or line-endings")

// mcpArgAliases maps unambiguous semantic or singular/plural caller aliases
// onto canonical schema property names without changing the advertised tool
// schemas. Case-style variants (snake_case, camelCase, PascalCase, flat) of
// canonical property names and of these aliases are folded generically by
// mcpNormalizeObjectKeys.
var mcpArgAliases = map[string]map[string]string{
	"copy":         {"source": "sources"},
	"move":         {"source": "sources"},
	"delete":       {"path": "paths"},
	"list":         {"glob": "name", "pattern": "name"},
	"find_text":    {"path": "paths", "file-type": "type", "glob": "name", "max-bytes": "max-file-bytes"},
	"replace_text": {"path": "paths"},
	"exists":       {"path": "paths"},
	"agents":       {"path": "paths"},
	"devices":      {"target": "targets"},
	"session":      {"slot": "slots"},
	"read_text": {
		"file": "files", "path": "files", "paths": "files",
		"max-file-bytes": "max-bytes",
		"allow-missing":  "if-exists",
		"from-dirs":      "from-dir",
	},
}

// mcpKeyFold normalizes an MCP argument name for case-style matching by
// stripping ASCII '-' and '_' separators and lowercasing ASCII letters.
func mcpKeyFold(name string) string {
	var b strings.Builder
	b.Grow(len(name))
	for i := 0; i < len(name); i++ {
		c := name[i]
		if c == '-' || c == '_' {
			continue
		}
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		b.WriteByte(c)
	}
	return b.String()
}

// mcpNormalizeObjectKeys maps case-style variants and aliases in obj onto their
// canonical property names from properties. Unknown keys are left untouched for
// downstream allow-list rejection; two keys resolving to the same canonical
// property return a conflict error.
func mcpNormalizeObjectKeys(obj map[string]json.RawMessage, properties map[string]interface{}, aliases map[string]string, owner string) error {
	folded := make(map[string]string, len(properties)+len(aliases))
	for prop := range properties {
		folded[mcpKeyFold(prop)] = prop
	}
	for alias, canon := range aliases {
		folded[mcpKeyFold(alias)] = canon
	}
	origin := make(map[string]string, len(obj))
	renames := make(map[string]string)
	for _, name := range slices.Sorted(maps.Keys(obj)) {
		canon := name
		if _, exact := properties[name]; !exact {
			if target, ok := folded[mcpKeyFold(name)]; ok {
				canon = target
			}
		}
		if prev, exists := origin[canon]; exists {
			return fmt.Errorf("conflicting arguments %q and %q of %s", prev, name, owner)
		}
		origin[canon] = name
		if canon != name {
			renames[name] = canon
		}
	}
	for oldName, canon := range renames {
		obj[canon] = obj[oldName]
		delete(obj, oldName)
	}
	return nil
}

func mcpObjectArrayItemProperties(prop interface{}) (map[string]interface{}, bool) {
	m, ok := prop.(map[string]interface{})
	if !ok || m["type"] != "array" {
		return nil, false
	}
	items, ok := m["items"].(map[string]interface{})
	if !ok || items["type"] != "object" {
		return nil, false
	}
	props, ok := items["properties"].(map[string]interface{})
	return props, ok && len(props) > 0
}

func mcpNormalizeArrayObjectItems(raw json.RawMessage, itemProps map[string]interface{}, owner string) (json.RawMessage, error) {
	var elems []json.RawMessage
	if err := json.Unmarshal(raw, &elems); err != nil || len(elems) == 0 {
		return raw, nil
	}
	changed := false
	for i, elem := range elems {
		trimmed := bytes.TrimSpace(elem)
		if len(trimmed) == 0 || trimmed[0] != '{' {
			continue
		}
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(trimmed, &obj); err != nil {
			continue
		}
		hadDiff := false
		for k := range obj {
			if _, ok := itemProps[k]; !ok {
				hadDiff = true
				break
			}
		}
		if !hadDiff {
			continue
		}
		if err := mcpNormalizeObjectKeys(obj, itemProps, nil, owner); err != nil {
			return nil, err
		}
		b, err := json.Marshal(obj)
		if err != nil {
			return nil, err
		}
		elems[i] = b
		changed = true
	}
	if !changed {
		return raw, nil
	}
	b, err := json.Marshal(elems)
	if err != nil {
		return nil, err
	}
	return b, nil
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
	properties := t.inputSchema["properties"].(map[string]interface{})
	if err := mcpNormalizeObjectKeys(a, properties, mcpArgAliases[t.name], t.name); err != nil {
		return err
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
	for _, name := range slices.Sorted(maps.Keys(a)) {
		if prop, ok := properties[name]; ok {
			if itemProps, isObjArr := mcpObjectArrayItemProperties(prop); isObjArr {
				norm, err := mcpNormalizeArrayObjectItems(a[name], itemProps, t.name+"."+name)
				if err != nil {
					return err
				}
				a[name] = norm
			}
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
	if t.group != nil || t.prebuilt != nil {
		return t.groupLine(a)
	}
	if t.command == "write-text" {
		return t.writeTextLine(a, tempDir)
	}
	if t.name == mcpAgentsToolName {
		return t.agentsCommandLine(a)
	}
	if t.command == "devices" {
		return t.devicesCommandLine(a)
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
	if t.command == "replace-text" && a["pairs"] == nil && a["line-endings"] == nil {
		return nil, cleanup, errMcpNoReplacement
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
	if t.command == "find-text" {
		if raw, ok := a["max-matches"]; !ok {
			line = append(line,
				"--max-matches="+strconv.Itoa(mcpFindTextDefaultMaxMatches),
				"--max-answer-bytes="+strconv.Itoa(mcpFindTextDefaultMaxAnswerBytes),
			)
		} else {
			var n float64
			if json.Unmarshal(raw, &n) == nil && n > 0 {
				line = append(line, "--max-answer-bytes="+strconv.Itoa(mcpFindTextDefaultMaxAnswerBytes))
			}
		}
	}
	line = append(line, fixed...)
	if t.command == "power" && slices.ContainsFunc(line, func(w string) bool {
		return w == "shutdown" || w == "restart" || w == "sleep" || w == "hibernate"
	}) {
		// The computer that goes cannot answer: a copy carries it out, and the call ends before it.
		line = append(line, "--no-wait")
	}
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
		if (id == "topic" && t.command == "query.past") || (id == "action" && t.command == "power") {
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

func parseMCPHostValue(key string, raw json.RawMessage) (string, error) {
	var host string
	if err := json.Unmarshal(raw, &host); err != nil {
		return "", fmt.Errorf("%w: %s must be a string", errMcpUnknownArgument, key)
	}
	host = strings.TrimSpace(host)
	if host == "" {
		return "", fmt.Errorf("%w: %s must not be empty", errMcpUnknownArgument, key)
	}
	if hasControlChar(host) {
		return "", fmt.Errorf("%w: %s must not contain control characters", errMcpUnknownArgument, key)
	}
	if fdsecCredentialToken(host) {
		return "", fmt.Errorf("%w: %s must be a remote computer name, not a credential token", errMcpUnknownArgument, key)
	}
	return host, nil
}

// extractMCPHost reads and strips the optional "host" selector without allocating
// or touching arguments when absent (local calls).
func extractMCPHost(a map[string]json.RawMessage) (host string, stripped map[string]json.RawMessage, hasHost bool, err error) {
	raw, ok := a["host"]
	if !ok {
		return "", a, false, nil
	}
	host, err = parseMCPHostValue("host", raw)
	if err != nil {
		return "", nil, false, err
	}
	stripped = make(map[string]json.RawMessage, len(a)-1)
	for k, v := range a {
		if k != "host" {
			stripped[k] = v
		}
	}
	return host, stripped, true, nil
}

// extractMCPCrossHost reads and strips optional "from-host" and "to-host"
// selectors, refusing combinations with "host". Omitted endpoints default to
// "local" when the other endpoint is provided.
func extractMCPCrossHost(a map[string]json.RawMessage) (fromHost, toHost string, stripped map[string]json.RawMessage, hasCross bool, err error) {
	rawFrom, hasFrom := a["from-host"]
	rawTo, hasTo := a["to-host"]
	if !hasFrom && !hasTo {
		return "", "", a, false, nil
	}
	if _, hasHost := a["host"]; hasHost {
		return "", "", nil, false, fmt.Errorf("%w: host cannot be combined with from-host or to-host", errMcpUnknownArgument)
	}
	if hasFrom {
		fromHost, err = parseMCPHostValue("from-host", rawFrom)
		if err != nil {
			return "", "", nil, false, err
		}
	} else {
		fromHost = crossHostLocalName
	}
	if hasTo {
		toHost, err = parseMCPHostValue("to-host", rawTo)
		if err != nil {
			return "", "", nil, false, err
		}
	} else {
		toHost = crossHostLocalName
	}
	stripped = make(map[string]json.RawMessage, len(a))
	for k, v := range a {
		if k != "from-host" && k != "to-host" {
			stripped[k] = v
		}
	}
	return fromHost, toHost, stripped, true, nil
}

func mcpIsReservedDeviceName(norm string) bool {
	trimmed := strings.TrimRight(norm, `\`)
	if trimmed == "" {
		return false
	}
	base := trimmed
	if i := strings.LastIndexByte(trimmed, '\\'); i >= 0 {
		base = trimmed[i+1:]
	}
	if i := strings.IndexAny(base, ".:"); i >= 0 {
		base = base[:i]
	}
	switch strings.ToUpper(strings.TrimRight(base, " ")) {
	case "CON", "PRN", "AUX", "NUL",
		"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return true
	}
	return false
}

// mcpCheckRemotePath validates a path meant for a remote computer without
// calling filepath.Abs so remote Windows paths pass through intact while
// raw device paths and (when noDevice) drive roots are still refused.
func mcpCheckRemotePath(p string, noDevice bool) error {
	if p == "" || strings.ContainsRune(p, 0) {
		return errors.New("the path is empty")
	}
	norm := strings.ReplaceAll(p, "/", `\`)
	if strings.HasPrefix(norm, `\\.\`) || strings.HasPrefix(norm, `\\?\`) {
		if mcpIsRawDevice(norm) {
			return fmt.Errorf("%s is a raw device; give a file, folder or share", p)
		}
	} else if mcpIsReservedDeviceName(norm) {
		return fmt.Errorf("%s is a raw device; give a file, folder or share", p)
	}
	if noDevice && (mcpIsDevice(norm) || (len(norm) == 2 && norm[1] == ':' && isASCIILetter(norm[:1]))) {
		return fmt.Errorf("%s is a drive or a device; give a file, folder or share", p)
	}
	return nil
}

// mcpCheckAndroidPath validates a path meant for an Android adb host without
// calling filepath.Abs or rejecting POSIX names that look like Windows reserved
// device names (such as AUX or NUL). When allowLocal is true (copy/copy_batch),
// Windows local path forms (X:\..., X:/..., \\..., local:...) are also checked
// for raw devices.
func mcpCheckAndroidPath(p string, allowLocal bool) error {
	if p == "" || strings.ContainsRune(p, 0) {
		return errors.New("the path is empty")
	}
	if hasControlChar(p) {
		return errors.New("the path must not contain control characters")
	}
	if strings.HasPrefix(p, "/") || (len(p) >= len("run-as:") && strings.EqualFold(p[:len("run-as:")], "run-as:")) {
		return nil
	}
	if allowLocal {
		if len(p) >= len("local:") && strings.EqualFold(p[:len("local:")], "local:") {
			return mcpCheckRemotePath(p[len("local:"):], false)
		}
		isDriveAbs := len(p) >= 3 && isASCIILetter(p[:1]) && p[1] == ':' && (p[2] == '\\' || p[2] == '/')
		isUNC := strings.HasPrefix(p, `\\`)
		if isDriveAbs || isUNC {
			return mcpCheckRemotePath(p, false)
		}
	}
	norm := strings.ReplaceAll(p, "/", `\`)
	if (strings.HasPrefix(norm, `\\.\`) || strings.HasPrefix(norm, `\\?\`)) && mcpIsRawDevice(norm) {
		return fmt.Errorf("%s is a raw device; give a file, folder or share", p)
	}
	return nil
}

// validateRemoteArgs checks targets, exclusivity and required parameters for a
// remote call without resolving paths against the local working folder.
func (t mcpTool) validateRemoteArgs(a map[string]json.RawMessage) error {
	return t.validateRemoteArgsFor(a, false)
}

func (t mcpTool) validateRemoteArgsFor(a map[string]json.RawMessage, isAndroid bool) error {
	var (
		sources        []string
		hasDest, hasTo bool
		rawTo          string
	)
	isCopyMove := t.name == "copy" || t.name == "move"
	allowLocal := isAndroid && (t.name == "copy" || t.name == "copy_batch")
	checkPath := func(p string) error {
		if isAndroid {
			return mcpCheckAndroidPath(p, allowLocal)
		}
		return mcpCheckRemotePath(p, t.noDevice)
	}
	for _, target := range t.targets {
		raw, ok := a[target.name]
		if !ok {
			if target.required {
				return fmt.Errorf("%s is required", target.name)
			}
			continue
		}
		if target.manifest {
			if err := mcpValidateRemoteManifestFor(raw, isAndroid, allowLocal); err != nil {
				return err
			}
			continue
		}
		var paths []string
		var err error
		if target.ranged {
			paths, _, err = mcpRangedPaths(raw)
			if err != nil {
				return fmt.Errorf("%s: %w", target.name, err)
			}
		} else if paths, err = mcpStrings(raw, target.many); err != nil || len(paths) == 0 {
			return fmt.Errorf("%s must be %s", target.name, map[bool]string{false: "a path", true: "a list of paths"}[target.many])
		}
		for _, p := range paths {
			if err := checkPath(p); err != nil {
				return fmt.Errorf("%s: %w", target.name, err)
			}
		}
		if isCopyMove {
			switch target.name {
			case mcpSources.name:
				sources = paths
			case mcpDest.name:
				hasDest = true
			case mcpExactTo.name:
				hasTo, rawTo = true, paths[0]
			}
		}
	}
	if isCopyMove {
		switch {
		case hasDest && hasTo:
			return errors.New("give destination or to, not both")
		case !hasDest && !hasTo:
			return errors.New("give destination (a folder) or to (the exact target path)")
		case hasTo:
			if len(sources) != 1 {
				return fmt.Errorf("%s: takes one source; use destination for several sources", mcpExactTo.name)
			}
			if fsx.HasMask(sources[0]) {
				return fmt.Errorf("%s: does not take wildcard patterns; use destination for a folder", mcpExactTo.name)
			}
			if strings.HasSuffix(rawTo, `\`) || strings.HasSuffix(rawTo, "/") {
				return fmt.Errorf("%s: is an exact path, not a folder; use destination for a folder", mcpExactTo.name)
			}
			if (!isAndroid || (!strings.HasPrefix(rawTo, "/") && !(len(rawTo) >= len("run-as:") && strings.EqualFold(rawTo[:len("run-as:")], "run-as:")))) &&
				mcpIsDevice(strings.ReplaceAll(rawTo, "/", `\`)) {
				return fmt.Errorf("%s: %s is a drive; use destination for a folder", mcpExactTo.name, rawTo)
			}
		}
	}
	switch t.command {
	case "list":
		_, one := a[mcpListPath.name]
		if _, several := a[mcpListPaths.name]; one == several {
			return errors.New("give path (one folder) or paths (a list of folders), not both")
		}
	case "read-text":
		if a["files"] == nil && a["from-dir"] == nil {
			return errors.New("give files or from-dir")
		}
	case "hash":
		_, one := a[mcpItemPath.name]
		if _, several := a[mcpItemPaths.name]; one == several {
			return errors.New("give path (one item) or paths (a list of items), not both")
		}
	case "info":
		_, one := a[mcpItemPath.name]
		_, several := a[mcpItemPaths.name]
		if one && several {
			return errors.New("give path (one item) or paths (a list of items), not both")
		}
		if !one && !several {
			if !isAndroid {
				return errors.New("give path (one item) or paths (a list of items), not both")
			}
			if raw, ok := a["hash"]; ok {
				algo, _, err := adbArgHashAlgo(map[string]json.RawMessage{"hash": raw}, "hash")
				if err != nil {
					return err
				}
				if algo != "" {
					return errors.New("hash is not supported for Android device facts; provide path or paths")
				}
			}
			if raw, ok := a["text"]; ok {
				on, _, err := adbArgBool(map[string]json.RawMessage{"text": raw}, "text")
				if err != nil {
					return err
				}
				if on {
					return errors.New("text is not supported for Android device facts; provide path or paths")
				}
			}
			if raw, ok := a["allow-missing"]; ok {
				on, _, err := adbArgBool(map[string]json.RawMessage{"allow-missing": raw}, "allow-missing")
				if err != nil {
					return err
				}
				if on {
					return errors.New("allow-missing is not supported for Android device facts; provide path or paths")
				}
			}
		}
	case "write-text":
		if err := mcpValidateRemoteWriteText(a); err != nil {
			return err
		}
	case "replace-text":
		if a["pairs"] == nil && a["line-endings"] == nil {
			return errMcpNoReplacement
		}
		if raw, ok := a["pairs"]; ok {
			if err := mcpValidateRemotePairs(raw); err != nil {
				return err
			}
		}
	case "wait":
		if mcpBoolOn(a["message"]) {
			return errors.New("wait --message is local-only and cannot be used with host")
		}
		for _, key := range []string{"kind", "agent-id", "project", "ticket"} {
			if _, ok := a[key]; ok {
				return fmt.Errorf("wait --%s is local-only and cannot be used with host", key)
			}
		}
	}
	for _, id := range t.required {
		if _, ok := a[id]; !ok {
			return fmt.Errorf("%s is required", id)
		}
	}
	for _, id := range t.mcpFunc.params {
		if id == "host" || id == "from-host" || id == "to-host" || id == "pairs" {
			continue
		}
		if t.command == "write-text" && (id == "text" || id == "base64" || id == "create-parents" || id == "if-changed" || id == "expect-version") {
			continue
		}
		raw, ok := a[id]
		if !ok {
			continue
		}
		if _, err := t.paramWords(id, raw); err != nil {
			return fmt.Errorf("%s: %w", id, err)
		}
	}
	return nil
}

func mcpValidateRemoteManifest(raw json.RawMessage) error {
	return mcpValidateRemoteManifestFor(raw, false, false)
}

func mcpValidateRemoteManifestFor(raw json.RawMessage, isAndroid, allowLocal bool) error {
	var items []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil || len(items) == 0 {
		return errors.New("items must be a list of {src, dst, expectSha256}")
	}
	for i, item := range items {
		for name := range item {
			if name != "src" && name != "dst" && name != "expectSha256" {
				return fmt.Errorf("%w %q in items", errMcpUnknownArgument, name)
			}
		}
		for _, name := range []string{"src", "dst"} {
			val, ok := item[name]
			if !ok {
				return fmt.Errorf("items[%d].%s: the path is empty", i, name)
			}
			var p string
			if err := json.Unmarshal(val, &p); err != nil {
				return fmt.Errorf("items[%d].%s: must be a string", i, name)
			}
			var cerr error
			if isAndroid {
				cerr = mcpCheckAndroidPath(p, allowLocal)
			} else {
				cerr = mcpCheckRemotePath(p, false)
			}
			if cerr != nil {
				return fmt.Errorf("items[%d].%s: %w", i, name, cerr)
			}
		}
		if val, ok := item["expectSha256"]; ok && !bytes.Equal(bytes.TrimSpace(val), []byte("null")) {
			var h string
			if err := json.Unmarshal(val, &h); err != nil {
				return fmt.Errorf("items[%d].expectSha256: must be a string", i)
			}
		}
	}
	return nil
}

func mcpValidateRemotePairs(raw json.RawMessage) error {
	var pairs []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &pairs); err != nil || len(pairs) == 0 {
		return errors.New("pairs must be a list of {old, new, expect}")
	}
	for i, pair := range pairs {
		for name := range pair {
			if name != "old" && name != "new" && name != "expect" {
				return fmt.Errorf("%w %q in pairs", errMcpUnknownArgument, name)
			}
		}
		for _, field := range []string{"old", "new"} {
			val, ok := pair[field]
			if !ok {
				return fmt.Errorf("pairs[%d]: %s is required", i, field)
			}
			var s string
			if err := json.Unmarshal(val, &s); err != nil {
				return fmt.Errorf("pairs[%d].%s: must be a string", i, field)
			}
		}
	}
	return nil
}

func mcpValidateRemoteWriteMode(raw json.RawMessage) error {
	var mode string
	if err := json.Unmarshal(raw, &mode); err != nil {
		return errors.New("mode must be one of create, replace, append")
	}
	if mode != "create" && mode != "replace" && mode != "append" {
		return fmt.Errorf("mode must be one of create, replace, append, not %q", mode)
	}
	return nil
}

func mcpValidateRemoteWriteText(a map[string]json.RawMessage) error {
	if raw, many := a["writes"]; many {
		for _, one := range []string{"path", "text", "base64", "mode", "expect-version"} {
			if _, ok := a[one]; ok {
				return fmt.Errorf("give writes or %s, not both", one)
			}
		}
		var rows []map[string]json.RawMessage
		if err := json.Unmarshal(raw, &rows); err != nil || len(rows) == 0 {
			return errors.New("writes must be a list of {path, text}")
		}
		for i, row := range rows {
			for key := range row {
				if !slices.Contains(mcpWriteRowKeys, key) {
					return fmt.Errorf("%w %q in writes", errMcpUnknownArgument, key)
				}
			}
			var path string
			if err := json.Unmarshal(row["path"], &path); err != nil {
				return fmt.Errorf("item %d: path is required", i+1)
			}
			if err := mcpCheckRemotePath(path, false); err != nil {
				return fmt.Errorf("item %d: %w", i+1, err)
			}
			var kind string
			if rawKind, ok := row["kind"]; ok {
				if err := json.Unmarshal(rawKind, &kind); err != nil || (kind != "file" && kind != "dir") {
					return fmt.Errorf("item %d: kind must be file or dir", i+1)
				}
			}
			if kind != "dir" && (strings.HasSuffix(path, `\`) || strings.HasSuffix(path, "/")) {
				return fmt.Errorf("item %d: %q ends with a path separator; give a file path or kind dir", i+1, path)
			}
			_, hasExpectKebab := row["expect-version"]
			_, hasExpectCamel := row["expectVersion"]
			if hasExpectKebab && hasExpectCamel {
				return fmt.Errorf("item %d: give expect-version or expectVersion, not both", i+1)
			}
			if kind == "dir" && (hasExpectKebab || hasExpectCamel) {
				return fmt.Errorf("item %d: expect-version is not supported for kind dir", i+1)
			}
			if rawMode, ok := row["mode"]; ok {
				if err := mcpValidateRemoteWriteMode(rawMode); err != nil {
					return fmt.Errorf("item %d: %w", i+1, err)
				}
			}
			for _, field := range []string{"text", "base64", "encoding", "expect-version", "expectVersion"} {
				if val, ok := row[field]; ok {
					var s string
					if err := json.Unmarshal(val, &s); err != nil {
						return fmt.Errorf("item %d: %s must be a string", i+1, field)
					}
				}
			}
			if rawBom, ok := row["bom"]; ok {
				var on bool
				if err := json.Unmarshal(rawBom, &on); err != nil {
					return fmt.Errorf("item %d: bom must be true or false", i+1)
				}
			}
		}
	} else {
		rawPath, ok := a["path"]
		if !ok {
			return errors.New("give path or writes")
		}
		var path string
		if err := json.Unmarshal(rawPath, &path); err != nil {
			return errors.New("path is required")
		}
		if strings.HasSuffix(path, `\`) || strings.HasSuffix(path, "/") {
			return fmt.Errorf("%q ends with a path separator; give a file path or writes with kind dir", path)
		}
		if rawMode, ok := a["mode"]; ok {
			if err := mcpValidateRemoteWriteMode(rawMode); err != nil {
				return err
			}
		}
		for _, field := range []string{"text", "base64", "expect-version"} {
			if val, ok := a[field]; ok {
				var s string
				if err := json.Unmarshal(val, &s); err != nil {
					return fmt.Errorf("%s must be a string", field)
				}
			}
		}
	}
	for _, id := range []string{"create-parents", "if-changed"} {
		if raw, ok := a[id]; ok {
			var on bool
			if err := json.Unmarshal(raw, &on); err != nil {
				return fmt.Errorf("%s: must be true or false", id)
			}
		}
	}
	return nil
}

// mcpParseRemoteWaitArgs parses wait arguments when host is set and reports
// whether the call is a host-online / host-absent probe rather than a remote
// condition wait.
func mcpParseRemoteWaitArgs(a map[string]json.RawMessage) (probeMode, absent bool, timeout, poll time.Duration, err error) {
	rawTimeout, ok := a["timeout"]
	if !ok {
		return false, false, 0, 0, errors.New("timeout is required")
	}
	var timeoutStr string
	if err := json.Unmarshal(rawTimeout, &timeoutStr); err != nil {
		return false, false, 0, 0, errors.New("timeout: must be a duration string")
	}
	timeout, err = parseWaitDuration(timeoutStr)
	if err != nil {
		return false, false, 0, 0, fmt.Errorf("timeout: %w", err)
	}

	poll = defaultRemoteWaitPoll
	if rawPoll, ok := a["poll"]; ok {
		var pollStr string
		if err := json.Unmarshal(rawPoll, &pollStr); err != nil {
			return false, false, 0, 0, errors.New("poll: must be a duration string")
		}
		poll, err = parseWaitDuration(pollStr)
		if err != nil {
			return false, false, 0, 0, fmt.Errorf("poll: %w", err)
		}
	}

	if rawAbsent, ok := a["absent"]; ok {
		if err := json.Unmarshal(rawAbsent, &absent); err != nil {
			return false, false, 0, 0, errors.New("absent: must be true or false")
		}
	}

	if rawMsg, ok := a["message"]; ok {
		var on bool
		if err := json.Unmarshal(rawMsg, &on); err != nil {
			return false, false, 0, 0, errors.New("message: must be true or false")
		}
		if on {
			return false, false, 0, 0, errors.New("wait --message is local-only and cannot be used with host")
		}
	}
	for _, key := range []string{"kind", "agent-id", "project", "ticket"} {
		if _, ok := a[key]; ok {
			return false, false, 0, 0, fmt.Errorf("wait --%s is local-only and cannot be used with host", key)
		}
	}

	hasOtherCond := false
	if _, ok := a["path"]; ok {
		hasOtherCond = true
	}
	for _, flag := range []string{"exists", "unlocked", "from-start", "any", "all", "allow-missing"} {
		if raw, ok := a[flag]; ok {
			var on bool
			if err := json.Unmarshal(raw, &on); err != nil {
				return false, false, 0, 0, fmt.Errorf("%s: must be true or false", flag)
			}
			if on {
				hasOtherCond = true
			}
		}
	}
	for _, key := range []string{"stable", "contains", "pid", "port", "while-pid", "listen-pid"} {
		if _, ok := a[key]; ok {
			hasOtherCond = true
		}
	}
	return !hasOtherCond, absent, timeout, poll, nil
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
