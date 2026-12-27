package main

import (
	"bytes"
	"encoding/json"
)

// The layout json.MarshalIndent(history, "", "  ") gives a non-empty history.
// A JSON string holds no raw newline and a nested object is indented deeper, so
// these bytes occur only where a top level entry begins, ends or meets the next.
const (
	historyHead     = "[\n  {"
	historyTail     = "\n  }\n]"
	historyBoundary = "\n  },\n  {"
)

// appendToHistoryBytes adds one entry to the text of history.json and drops the
// oldest ones over limit, without decoding the entries already there: decoding
// and re-encoding a full history cost more than the rest of a small call
// (FILEDO-1122). ok is false when data is empty, is not valid JSON or is not in
// the layout FileDO writes; the caller then takes the whole read-and-rewrite
// path, which also sets a damaged file aside (CLI-16).
func appendToHistoryBytes(data []byte, entry HistoryEntry, limit int) (out []byte, ok bool, err error) {
	return appendManyToHistoryBytes(data, []HistoryEntry{entry}, limit)
}

// appendManyToHistoryBytes is appendToHistoryBytes for several entries in one
// pass, oldest first.
func appendManyToHistoryBytes(data []byte, entries []HistoryEntry, limit int) (out []byte, ok bool, err error) {
	data = bytes.TrimSpace(data)
	if limit < 1 || !bytes.HasPrefix(data, []byte(historyHead)) || !bytes.HasSuffix(data, []byte(historyTail)) || !json.Valid(data) {
		return nil, false, nil
	}
	if len(entries) > limit {
		entries = entries[len(entries)-limit:]
	}
	items := make([][]byte, len(entries))
	size := 0
	for i, entry := range entries {
		if items[i], err = json.MarshalIndent(entry, "  ", "  "); err != nil {
			return nil, false, err
		}
		size += len(items[i]) + 4
	}

	// old runs from the '{' of the oldest entry to the '}' of the newest one.
	old := data[len(historyHead)-1 : len(data)-len("\n]")]
	// There is one entry more than boundaries, and the new ones are about to be added.
	for drop := bytes.Count(old, []byte(historyBoundary)) + 1 + len(items) - limit; drop > 0 && old != nil; drop-- {
		if i := bytes.Index(old, []byte(historyBoundary)); i >= 0 {
			old = old[i+len(historyBoundary)-1:]
		} else {
			old = nil
		}
	}

	out = make([]byte, 0, len(old)+size+16)
	out = append(out, "[\n  "...)
	out = append(out, old...)
	for i, item := range items {
		if old != nil || i > 0 {
			out = append(out, ",\n  "...)
		}
		out = append(out, item...)
	}
	out = append(out, "\n]"...)
	return out, true, nil
}
