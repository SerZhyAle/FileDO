//go:build windows

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
)

// The function write_text (FILEDO-1605). Every call, one file or many, becomes a
// manifest of `write-text --writes-from`, so no text and no path of a file meets
// the command line.

// mcpWriteRowKeys are the fields of one entry of writes, the keys of a manifest row.
var mcpWriteRowKeys = []string{"path", "kind", "text", "base64", "mode", "encoding", "bom", "expect-version", "expectVersion"}

// mcpWriteTextSchema puts the shapes that the command database does not have
// into the properties of write_text.
func mcpWriteTextSchema(properties map[string]interface{}) {
	str := func(description string) map[string]interface{} {
		return map[string]interface{}{"type": "string", "description": description}
	}
	mode := func() map[string]interface{} {
		return map[string]interface{}{"type": "string", "enum": []string{"create", "replace", "append"},
			"description": "Default create: an existing file is refused."}
	}
	flag := map[string]interface{}{"type": "boolean"}
	properties["text"] = str("Content as UTF-8 text.")
	properties["base64"] = str("Content as base64 of the bytes.")
	properties["mode"] = mode()
	properties["writes"] = map[string]interface{}{
		"type": "array", "minItems": 1,
		"description": "Many files in one call, instead of path.",
		"items": map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"path": map[string]interface{}{"type": "string"}, "text": map[string]interface{}{"type": "string"},
				"base64": map[string]interface{}{"type": "string"}, "mode": mode(),
				"kind":           map[string]interface{}{"type": "string", "enum": []string{"file", "dir"}, "description": "dir: an empty folder."},
				"encoding":       map[string]interface{}{"type": "string"},
				"bom":            flag,
				"expect-version": map[string]interface{}{"type": "string"},
			},
			"required":             []string{"path"},
			"additionalProperties": false,
		},
	}
}

// writeTextLine is commandLine of write_text.
func (t mcpTool) writeTextLine(a map[string]json.RawMessage, tempDir string) (line []string, cleanup func(), err error) {
	cleanup = func() {}
	var rows []map[string]json.RawMessage
	if raw, many := a["writes"]; many {
		for _, one := range []string{"path", "text", "base64", "mode", "expect-version"} {
			if _, ok := a[one]; ok {
				return nil, cleanup, fmt.Errorf("give writes or %s, not both", one)
			}
		}
		if err := json.Unmarshal(raw, &rows); err != nil || len(rows) == 0 {
			return nil, cleanup, errors.New("writes must be a list of {path, text}")
		}
	} else {
		row := map[string]json.RawMessage{}
		for _, key := range []string{"path", "text", "base64", "mode", "expect-version", "expectVersion"} {
			if value, ok := a[key]; ok {
				row[key] = value
			}
		}
		rows = []map[string]json.RawMessage{row}
	}

	var manifest strings.Builder
	for i, row := range rows {
		for key := range row {
			known := false
			for _, k := range mcpWriteRowKeys {
				known = known || k == key
			}
			if !known {
				return nil, cleanup, fmt.Errorf("%w %q in writes", errMcpUnknownArgument, key)
			}
		}
		var path string
		if err := json.Unmarshal(row["path"], &path); err != nil {
			return nil, cleanup, fmt.Errorf("item %d: path is required", i+1)
		}
		abs, err := mcpPathArg(path)
		if err != nil {
			return nil, cleanup, fmt.Errorf("item %d: %w", i+1, err)
		}
		// Making a path absolute drops a trailing separator, which names a folder.
		var kind string
		_ = json.Unmarshal(row["kind"], &kind)
		if kind != "dir" && (strings.HasSuffix(path, `\`) || strings.HasSuffix(path, "/")) {
			return nil, cleanup, fmt.Errorf("item %d: %q ends with a path separator; give a file path or kind dir", i+1, path)
		}
		rawKebab, hasKebab := row["expect-version"]
		_, hasCamel := row["expectVersion"]
		if hasKebab && hasCamel {
			return nil, cleanup, fmt.Errorf("item %d: give expect-version or expectVersion, not both", i+1)
		}
		if hasKebab {
			row["expectVersion"] = rawKebab
			delete(row, "expect-version")
		}
		if rawExpect, ok := row["expectVersion"]; ok {
			if kind == "dir" {
				return nil, cleanup, fmt.Errorf("item %d: expect-version is not supported for kind dir", i+1)
			}
			var expectVer string
			if err := json.Unmarshal(rawExpect, &expectVer); err != nil {
				return nil, cleanup, fmt.Errorf("item %d: expect-version must be a string", i+1)
			}
		}
		if row["path"], err = json.Marshal(abs); err != nil {
			return nil, cleanup, err
		}
		body, err := json.Marshal(row)
		if err != nil {
			return nil, cleanup, err
		}
		manifest.Write(body)
		manifest.WriteByte('\n')
	}

	var switches []string
	for _, id := range []string{"create-parents", "if-changed", "no-flush"} {
		if raw, ok := a[id]; ok {
			var on bool
			if err := json.Unmarshal(raw, &on); err != nil {
				return nil, cleanup, fmt.Errorf("%s: must be true or false", id)
			}
			if on {
				switches = append(switches, "--"+id)
			}
		}
	}

	if raw, ok := a["line-endings"]; ok {
		words, err := t.paramWords("line-endings", raw)
		if err != nil {
			return nil, cleanup, fmt.Errorf("line-endings: %w", err)
		}
		switches = append(switches, words...)
	}

	f, err := os.CreateTemp(tempDir, "writes-*.jsonl")
	if err != nil {
		return nil, cleanup, fmt.Errorf("cannot write the manifest: %w", err)
	}
	_, werr := f.WriteString(manifest.String())
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		_ = os.Remove(f.Name())
		return nil, cleanup, fmt.Errorf("cannot write the manifest: %w", werr)
	}
	cleanup = func() { _ = os.Remove(f.Name()) }
	return append([]string{"write-text", "--writes-from=" + f.Name()}, switches...), cleanup, nil
}
