package structdata

import (
	"errors"
	"fmt"
	"strings"
)

// ValidateCSVSyntax reports a parse error only; records may differ in length.
func ValidateCSVSyntax(text string, opts CSVOptions) error {
	_, err := ParseCSV(text, opts)
	return err
}

// applyCSVPatchOps applies ops in order, parsing the text again after each one.
// Only the span of the changed field or deleted record is rewritten. The returned
// options carry the delimiter the text was first read with.
func applyCSVPatchOps(text string, ops []PatchOp, opts CSVOptions, create bool) (string, CSVOptions, int, error) {
	if create {
		return "", opts, 0, errors.New("creating records or columns is not supported for CSV")
	}
	cur := text
	applied := 0
	for _, op := range ops {
		doc, err := ParseCSV(cur, opts)
		if err != nil {
			return "", opts, applied, err
		}
		// An edit must not change how the rest of the file is split.
		opts.Delimiter = doc.Delimiter
		m, err := GetCSV(doc, op.Path)
		if err != nil {
			return "", opts, applied, err
		}
		if op.Kind == "delete" {
			if m.Field != nil {
				return "", opts, applied, fmt.Errorf("path %q: only a whole CSV record [n] can be deleted, not a field or a column", op.Path)
			}
			cur = cur[:m.Record.Start] + cur[m.Record.End:]
		} else {
			if m.Field == nil {
				return "", opts, applied, fmt.Errorf("path %q: set takes one CSV field, [n].name or [n][i]", op.Path)
			}
			f := m.Field
			repl := formatCSVField(op.Value, f.Quoted, len(m.Record.Fields) == 1, doc.Delimiter)
			cur = cur[:f.Start] + repl + cur[f.End:]
		}
		applied++
	}
	return cur, opts, applied, nil
}

// formatCSVField writes value in place of a field. A quoted field stays quoted.
// An empty only field of a record is quoted too: a blank line is not a record.
func formatCSVField(value string, quoted, only bool, delim rune) string {
	if !quoted {
		quoted = strings.ContainsRune(value, delim) || strings.ContainsAny(value, "\"\r\n") ||
			strings.HasPrefix(value, " ") || strings.HasSuffix(value, " ") ||
			strings.HasPrefix(value, "\uFEFF") || (only && value == "")
	}
	if !quoted {
		return value
	}
	return `"` + strings.ReplaceAll(value, `"`, `""`) + `"`
}
