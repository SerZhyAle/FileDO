//go:build windows

package main

import (
	"encoding/json"

	"filedo/inspectrule"
)

// parseNameGlob reads one written name or path pattern of an option into the
// simple patterns the filters take. label names the option in the refusal.
func parseNameGlob(label, v string) ([]string, error) {
	patterns, err := inspectrule.ExpandPattern(v)
	if err != nil {
		return nil, exitClassf(10, "invalid %s pattern %q: %v", label, v, err)
	}
	return patterns, nil
}

// forwardNameGlob is parseNameGlob for a pattern that goes to another computer.
// Its FileDO may be older than path globs, so it gets the simple patterns; a
// pattern that is simple already goes as written.
func forwardNameGlob(label, v string) ([]string, error) {
	patterns, err := parseNameGlob(label, v)
	if err != nil {
		return nil, err
	}
	if len(patterns) == 1 && patterns[0] == inspectrule.NormalizePattern(v) {
		return []string{v}, nil
	}
	return patterns, nil
}

// mcpForwardNameGlobs does the same to the `name` argument of a function call
// that goes to another computer.
func mcpForwardNameGlobs(tool string, a map[string]json.RawMessage) error {
	switch tool {
	case "list", "find_text", "read_text":
	default:
		return nil
	}
	raw, ok := a["name"]
	if !ok {
		return nil
	}
	names, err := mcpStrings(raw, true)
	if err != nil {
		return err
	}
	out := make([]string, 0, len(names))
	for _, v := range names {
		patterns, err := forwardNameGlob("name", v)
		if err != nil {
			return err
		}
		out = append(out, patterns...)
	}
	b, err := json.Marshal(out)
	if err != nil {
		return err
	}
	a["name"] = b
	return nil
}
