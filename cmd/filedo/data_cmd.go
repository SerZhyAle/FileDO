//go:build windows

package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"filedo/fsx"
	"filedo/structdata"

	"golang.org/x/term"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/unicode"
	"golang.org/x/text/transform"
)

// Phase A structured-data CLI (FILEDO-1229):
//
//	filedo data validate <file> [--format json|jsonl|xml|ini|csv] [--encoding <name>]
//	                  [--delimiter <char|tab>] [--no-header] [--json] [nohist]
//	filedo data get <file> <path> [--format json|jsonl|xml|ini|csv] [--encoding <name>]
//	                  [--delimiter <char|tab>] [--no-header] [--json] [nohist]
//	filedo data query <file> [--path <path>] [--where "<field> <op> <value>"].. [--columns <f1,f2>]
//	                  [--sort <field[:asc|:desc]>] [--limit <N>|--all] [--tail <N>] [--count]
//	                  [--format json|jsonl|xml|ini|csv] [--encoding <name>]
//	                  [--delimiter <char|tab>] [--no-header] [--json] [nohist]
//	filedo data append <file.jsonl> (--record <json> | --stdin | --record-file <path>)
//	                   [--lines] [--retry-locked <dur>] [--encoding <name>] [--json] [nohist]
//	filedo data patch <file> (--set <path>=<value> | --delete <path> | --ops <json|@file>)..
//	                  [--string] [--create] [--dry-run] [--no-undo]
//	                  [--format json|xml|ini|csv] [--encoding <name>] [--retry-locked <dur>]
//	                  [--delimiter <char|tab>] [--no-header] [--json] [nohist]

const (
	dataUsageText          = "usage: filedo data <validate|get|query|append|patch> ..."
	maxStructDataDocBytes  = hardReadTextMaxBytes // 64 MiB safety cap for in-memory JSON/XML/INI documents
	dataHeadProbeBytes     = 64 << 10
	dataJSONLDefaultEncMsg = "utf-8"
)

// dataAppendStdin is the input stream for `data append --stdin`; tests replace it.
var dataAppendStdin io.Reader = os.Stdin

type dataCommonOpts struct {
	target   string
	format   string
	encoding string
	// CSV only.
	delimiter rune // 0 means detect
	noHeader  bool
}

func (o *dataCommonOpts) csvOptions() structdata.CSVOptions {
	return structdata.CSVOptions{Delimiter: o.delimiter, NoHeader: o.noHeader}
}

type dataQueryOpts struct {
	dataCommonOpts
	path      string
	where     []string
	columns   []string
	sortField string
	sortDesc  bool
	hasLimit  bool
	limit     int
	all       bool
	tail      int
	countOnly bool
}

type dataAppendOpts struct {
	dataCommonOpts
	hasRecord  bool
	record     string
	fromStdin  bool
	recordFile string
	lines      bool // the input is one record per line
}

func handleDataCommand(args []string, hl *HistoryLogger) error {
	sub := ""
	rest := args
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") && !isNoHistToken(args[0]) {
		sub = strings.ToLower(args[0])
		rest = args[1:]
	}
	cmdName := "data"
	if sub != "" {
		cmdName = "data " + sub
	}
	kind := runActs
	if sub == "validate" {
		kind = runJudges
	}

	targetSummary := ""
	if len(rest) > 0 && !strings.HasPrefix(rest[0], "-") && !isNoHistToken(rest[0]) {
		targetSummary = rest[0]
	}
	hl.SetCommand(cmdName, targetSummary, cmdName)
	beginRun(kind, cmdName, targetSummary, append([]string{"data"}, args...))

	if sub == "append" {
		if isDryRun() {
			return exitClassf(10, "--dry-run is not supported on data append")
		}
		if isAtomicMode() {
			return refuseAtomicIrreversible("data append", "data append writes directly under an exclusive lock and does not support --atomic rollback")
		}
	} else if sub == "patch" {
		if isAtomicMode() {
			return refuseAtomicIrreversible("data patch", "data patch does not support --atomic rollback; use --dry-run to preview or default undo journal")
		}
	} else {
		if isAtomicMode() {
			return refuseAtomicOnReadOnly(cmdName, "structured data inspection is read-only")
		}
		if isDryRun() {
			return refuseDryRunOnReadOnly(cmdName, "structured data inspection is read-only")
		}
	}
	if perr := refusePlanOutUnsupported(cmdName); perr != nil {
		return perr
	}
	restoreModes, rmErr := applyPendingRunModes("data")
	if rmErr != nil {
		return rmErr
	}
	defer restoreModes()

	switch sub {
	case "":
		return exitClassf(10, "data requires a subcommand (validate, get, query, append, patch); %s", dataUsageText)
	case "validate":
		o, err := parseDataValidateArgs(rest)
		if err != nil {
			return err
		}
		return runDataValidate(o)
	case "get":
		o, fieldPath, err := parseDataGetArgs(rest)
		if err != nil {
			return err
		}
		return runDataGet(o, fieldPath)
	case "query":
		o, err := parseDataQueryArgs(rest)
		if err != nil {
			return err
		}
		return runDataQuery(o)
	case "append":
		o, err := parseDataAppendArgs(rest)
		if err != nil {
			return err
		}
		return runDataAppend(o)
	case "patch":
		o, err := parseDataPatchArgs(rest)
		if err != nil {
			return err
		}
		return runDataPatch(o)
	default:
		return exitClassf(10, "unknown data subcommand %q (supported: validate, get, query, append, patch)", sub)
	}
}

func resolveDataEncoding(raw string) (string, *charmap.Charmap, error) {
	name := strings.ToLower(strings.TrimSpace(raw))
	switch name {
	case "":
		return "", nil, nil
	case "utf-8", "utf8":
		return "utf-8", nil, nil
	case "utf-16le", "utf16le":
		return "utf-16le", nil, nil
	case "utf-16be", "utf16be":
		return "utf-16be", nil, nil
	case "windows-1251", "cp1251", "win1251":
		return "windows-1251", charmap.Windows1251, nil
	case "windows-1252", "cp1252", "win1252":
		return "windows-1252", charmap.Windows1252, nil
	case "iso-8859-1", "iso8859-1", "latin1":
		return "iso-8859-1", charmap.ISO8859_1, nil
	case "cp866", "ibm866", "866":
		return "cp866", charmap.CodePage866, nil
	case "koi8-r", "koi8r":
		return "koi8-r", charmap.KOI8R, nil
	default:
		return "", nil, &jsonRefusalError{
			code:   10,
			reason: reasonEncodingRefused,
			err:    fmt.Errorf("unsupported encoding %q (supported: utf-8, utf-16le, utf-16be, windows-1251, windows-1252, iso-8859-1, cp866, koi8-r)", raw),
		}
	}
}

func resolveDataFilePath(raw string) (string, error) {
	p := fsx.Typed(raw)
	if p == "" {
		return "", &jsonRefusalError{
			code:   10,
			reason: reasonBadArgument,
			err:    errors.New("data: file path is empty"),
		}
	}
	if strings.ContainsRune(p, 0) {
		return "", &jsonRefusalError{
			code:   10,
			reason: reasonBadArgument,
			err:    fmt.Errorf("data: file path %q contains a NUL character", raw),
		}
	}
	if strings.HasSuffix(p, "/") || strings.HasSuffix(p, `\`) {
		return "", &jsonRefusalError{
			code:   10,
			reason: reasonBadArgument,
			err:    fmt.Errorf("data: target %q ends with a path separator; pass a file path", raw),
		}
	}
	if err := refuseRawDeviceOrAbs(p); err != nil {
		return "", err
	}
	if strings.HasPrefix(p, "//") {
		p = `\\` + strings.ReplaceAll(strings.TrimPrefix(p, "//"), "/", `\`)
	}
	var abs string
	if strings.HasPrefix(p, `\\?\`) || strings.HasPrefix(p, `\\`) {
		abs = filepath.Clean(p)
	} else {
		var err error
		abs, err = fsx.Abs(p)
		if err != nil {
			return "", fmt.Errorf("cannot resolve path %q: %w", raw, err)
		}
		abs = filepath.Clean(abs)
	}
	if err := refuseRawDeviceOrAbs(abs); err != nil {
		return "", err
	}
	return abs, nil
}

func parseDataFormatFlag(raw string) (string, error) {
	v := strings.ToLower(strings.TrimSpace(raw))
	if v == "" {
		return "", exitClassf(10, "--format requires one of: json, jsonl, xml, ini, csv")
	}
	if _, err := structdata.DetectFormat("", v); err != nil {
		return "", &jsonRefusalError{code: 10, reason: reasonBadArgument, err: err}
	}
	return v, nil
}

// parseDataCSVFlag reads --delimiter or --no-header into o and reports whether
// args[*i] was one of them.
func parseDataCSVFlag(o *dataCommonOpts, args []string, i *int, key, inlineVal string, hasEq bool) (bool, error) {
	switch key {
	case "--delimiter", "-delimiter":
		v, err := consumeFlagValue(args, i, key, inlineVal, hasEq)
		if err != nil {
			return true, err
		}
		if strings.EqualFold(v, "tab") {
			v = "\t"
		}
		r, size := utf8.DecodeRuneInString(v)
		if size == 0 || size != len(v) || r == utf8.RuneError || strings.ContainsRune("\"\r\n\uFEFF\x00", r) {
			return true, exitClassf(10, "%s expects one character or tab (not a quote or a line break), not %q", key, v)
		}
		o.delimiter = r
		return true, nil
	case "--no-header", "-no-header":
		if hasEq {
			return true, exitClassf(10, "%s does not take a value", key)
		}
		o.noHeader = true
		return true, nil
	}
	return false, nil
}

func parseDataValidateArgs(args []string) (*dataCommonOpts, error) {
	o := &dataCommonOpts{}
	var pos []string
	endOpts := false
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if !endOpts && tok == "--" {
			endOpts = true
			continue
		}
		if !endOpts {
			if isNoHistToken(tok) {
				continue
			}
			key, inlineVal, hasEq := splitFlagToken(tok)
			if ok, err := parseDataCSVFlag(o, args, &i, key, inlineVal, hasEq); ok {
				if err != nil {
					return nil, err
				}
				continue
			}
			switch key {
			case "--format", "-format":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				f, err := parseDataFormatFlag(v)
				if err != nil {
					return nil, err
				}
				o.format = f
				continue
			case "--encoding", "-encoding":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				canon, _, err := resolveDataEncoding(v)
				if err != nil {
					return nil, err
				}
				if canon == "" {
					return nil, exitClassf(10, "--encoding value cannot be empty")
				}
				o.encoding = canon
				continue
			}
			if strings.HasPrefix(tok, "-") {
				return nil, exitClassf(10, "unknown option %q for data validate", tok)
			}
		}
		pos = append(pos, tok)
	}
	if err := refuseSplattedNohist(pos); err != nil {
		return nil, err
	}
	if len(pos) != 1 {
		return nil, exitClassf(10, "data validate requires one file path: filedo data validate <file> [--format json|jsonl|xml|ini|csv] [--encoding <name>] [--delimiter <char|tab>] [--no-header] [--json]")
	}
	o.target = pos[0]
	return o, nil
}

func parseDataGetArgs(args []string) (*dataCommonOpts, string, error) {
	o := &dataCommonOpts{}
	var pos []string
	endOpts := false
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if !endOpts && tok == "--" {
			endOpts = true
			continue
		}
		if !endOpts {
			if isNoHistToken(tok) {
				continue
			}
			key, inlineVal, hasEq := splitFlagToken(tok)
			if ok, err := parseDataCSVFlag(o, args, &i, key, inlineVal, hasEq); ok {
				if err != nil {
					return nil, "", err
				}
				continue
			}
			switch key {
			case "--format", "-format":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, "", err
				}
				f, err := parseDataFormatFlag(v)
				if err != nil {
					return nil, "", err
				}
				o.format = f
				continue
			case "--encoding", "-encoding":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, "", err
				}
				canon, _, err := resolveDataEncoding(v)
				if err != nil {
					return nil, "", err
				}
				if canon == "" {
					return nil, "", exitClassf(10, "--encoding value cannot be empty")
				}
				o.encoding = canon
				continue
			}
			if strings.HasPrefix(tok, "-") {
				return nil, "", exitClassf(10, "unknown option %q for data get", tok)
			}
		}
		pos = append(pos, tok)
	}
	if err := refuseSplattedNohist(pos); err != nil {
		return nil, "", err
	}
	if len(pos) != 2 {
		return nil, "", exitClassf(10, "data get requires a file path and a field path: filedo data get <file> <path> [--format json|jsonl|xml|ini|csv] [--encoding <name>] [--delimiter <char|tab>] [--no-header] [--json]")
	}
	o.target = pos[0]
	return o, pos[1], nil
}

func parseDataSortSpec(raw string) (field string, desc bool, err error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", false, exitClassf(10, "--sort requires a field name (optionally followed by :asc or :desc)")
	}
	if idx := strings.LastIndexByte(s, ':'); idx >= 0 {
		dir := strings.ToLower(strings.TrimSpace(s[idx+1:]))
		switch dir {
		case "asc":
			field = strings.TrimSpace(s[:idx])
			desc = false
		case "desc":
			field = strings.TrimSpace(s[:idx])
			desc = true
		default:
			field = s
		}
	} else {
		field = s
	}
	if field == "" {
		return "", false, exitClassf(10, "--sort field name cannot be empty in %q", raw)
	}
	return field, desc, nil
}

func parseDataQueryArgs(args []string) (*dataQueryOpts, error) {
	o := &dataQueryOpts{limit: structdata.DefaultLimit}
	var pos []string
	endOpts := false
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if !endOpts && tok == "--" {
			endOpts = true
			continue
		}
		if !endOpts {
			if isNoHistToken(tok) {
				continue
			}
			key, inlineVal, hasEq := splitFlagToken(tok)
			if ok, err := parseDataCSVFlag(&o.dataCommonOpts, args, &i, key, inlineVal, hasEq); ok {
				if err != nil {
					return nil, err
				}
				continue
			}
			switch key {
			case "--format", "-format":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				f, err := parseDataFormatFlag(v)
				if err != nil {
					return nil, err
				}
				o.format = f
				continue
			case "--encoding", "-encoding":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				canon, _, err := resolveDataEncoding(v)
				if err != nil {
					return nil, err
				}
				if canon == "" {
					return nil, exitClassf(10, "--encoding value cannot be empty")
				}
				o.encoding = canon
				continue
			case "--path", "-path":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				o.path = v
				continue
			case "--where", "-where":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				if strings.TrimSpace(v) == "" {
					return nil, exitClassf(10, "%s expression cannot be empty", key)
				}
				o.where = append(o.where, v)
				continue
			case "--columns", "-columns":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				parts := strings.Split(v, ",")
				added := 0
				for _, p := range parts {
					c := strings.TrimSpace(p)
					if c != "" {
						o.columns = append(o.columns, c)
						added++
					}
				}
				if added == 0 {
					return nil, exitClassf(10, "%s requires at least one column name", key)
				}
				continue
			case "--sort", "-sort":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				field, desc, err := parseDataSortSpec(v)
				if err != nil {
					return nil, err
				}
				o.sortField = field
				o.sortDesc = desc
				continue
			case "--limit", "-limit":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				n, err := strconv.Atoi(strings.TrimSpace(v))
				if err != nil || n < 0 {
					return nil, exitClassf(10, "%s expects a non-negative integer (0 means all), not %q", key, v)
				}
				o.hasLimit = true
				o.limit = n
				continue
			case "--all", "-all":
				if hasEq {
					return nil, exitClassf(10, "%s does not take a value", key)
				}
				o.all = true
				continue
			case "--tail", "-tail":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				n, err := strconv.Atoi(strings.TrimSpace(v))
				if err != nil || n < 1 {
					return nil, exitClassf(10, "%s expects a positive integer >= 1, not %q", key, v)
				}
				o.tail = n
				continue
			case "--count", "-count":
				if hasEq {
					return nil, exitClassf(10, "%s does not take a value", key)
				}
				o.countOnly = true
				continue
			}
			if strings.HasPrefix(tok, "-") {
				return nil, exitClassf(10, "unknown option %q for data query", tok)
			}
		}
		pos = append(pos, tok)
	}
	if err := refuseSplattedNohist(pos); err != nil {
		return nil, err
	}
	if len(pos) != 1 {
		return nil, exitClassf(10, "data query requires one file path: filedo data query <file> [--path <path>] [--where <expr>] [--columns <f1,f2>] [--sort <field[:asc|:desc]>] [--limit <N>|--all] [--tail <N>] [--count] [--format json|jsonl|xml|ini|csv] [--encoding <name>] [--delimiter <char|tab>] [--no-header] [--json]")
	}
	if o.hasLimit && o.all {
		return nil, exitClassf(10, "data query: --limit and --all cannot be combined")
	}
	if o.tail > 0 && (o.hasLimit || o.all) {
		return nil, exitClassf(10, "data query: --tail cannot be combined with --limit or --all")
	}
	if o.all {
		o.limit = 0
	}
	o.target = pos[0]
	return o, nil
}

func parseDataAppendArgs(args []string) (*dataAppendOpts, error) {
	o := &dataAppendOpts{}
	var pos []string
	endOpts := false
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if !endOpts && tok == "--" {
			endOpts = true
			continue
		}
		if !endOpts {
			if isNoHistToken(tok) {
				continue
			}
			key, inlineVal, hasEq := splitFlagToken(tok)
			switch key {
			case "--record", "-record":
				if o.hasRecord {
					return nil, exitClassf(10, "data append: %s cannot be specified more than once", key)
				}
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				o.hasRecord = true
				o.record = v
				continue
			case "--stdin", "-stdin":
				if hasEq {
					return nil, exitClassf(10, "--stdin does not take a value")
				}
				o.fromStdin = true
				continue
			case "--lines", "-lines":
				if hasEq {
					return nil, exitClassf(10, "--lines does not take a value")
				}
				o.lines = true
				continue
			case "--record-file", "-record-file":
				if o.recordFile != "" {
					return nil, exitClassf(10, "data append: %s cannot be specified more than once", key)
				}
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				if strings.TrimSpace(v) == "" {
					return nil, exitClassf(10, "%s requires a file path", key)
				}
				o.recordFile = v
				continue
			case "--format", "-format":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				f, err := parseDataFormatFlag(v)
				if err != nil {
					return nil, err
				}
				if f != string(structdata.FormatJSONL) {
					return nil, exitClassf(10, "data append only supports jsonl format, not %q", f)
				}
				o.format = f
				continue
			case "--encoding", "-encoding":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				canon, _, err := resolveDataEncoding(v)
				if err != nil {
					return nil, err
				}
				if canon == "" {
					return nil, exitClassf(10, "--encoding value cannot be empty")
				}
				o.encoding = canon
				continue
			}
			if strings.HasPrefix(tok, "-") {
				return nil, exitClassf(10, "unknown option %q for data append", tok)
			}
		}
		pos = append(pos, tok)
	}
	if err := refuseSplattedNohist(pos); err != nil {
		return nil, err
	}
	if len(pos) != 1 {
		return nil, exitClassf(10, "data append requires one file path: filedo data append <file.jsonl> (--record <json> | --stdin | --record-file <path>) [--lines] [--retry-locked <dur>] [--encoding <name>] [--json]")
	}
	sources := 0
	if o.hasRecord {
		sources++
	}
	if o.fromStdin {
		sources++
	}
	if o.recordFile != "" {
		sources++
	}
	if sources != 1 {
		return nil, exitClassf(10, "data append requires exactly one input source: --record <json>, --stdin, or --record-file <path>")
	}
	if o.lines && o.hasRecord {
		return nil, exitClassf(10, "data append: --lines reads --stdin or --record-file, not --record")
	}
	o.target = pos[0]
	return o, nil
}

func mapStructDataError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, errRunStopped) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return errRunStopped
	}
	if errors.Is(err, structdata.ErrLocked) {
		return &jsonRefusalError{
			code:        12,
			reason:      reasonFileInUse,
			allowOption: "--retry-locked <duration>",
			err:         err,
		}
	}
	var binErr *structdata.BinaryError
	if errors.As(err, &binErr) {
		return &jsonRefusalError{code: 10, reason: reasonBinaryFile, err: err}
	}
	if errors.Is(err, structdata.ErrEmptyFile) {
		return &jsonRefusalError{code: 10, reason: reasonEmptySourceRefused, err: err}
	}
	if errors.Is(err, structdata.ErrUnknownFormat) {
		return &jsonRefusalError{code: 10, reason: reasonBadArgument, err: err}
	}
	var pathErr *structdata.PathError
	if errors.As(err, &pathErr) {
		return &jsonRefusalError{code: 10, reason: reasonBadArgument, err: err}
	}
	var missingErr *structdata.MissingKeyError
	if errors.As(err, &missingErr) {
		return exitClassf(10, "%s", missingErr.Error())
	}
	var synErr *structdata.SyntaxError
	if errors.As(err, &synErr) {
		return exitClassf(10, "%s", synErr.Error())
	}
	var jr *jsonRefusalError
	if errors.As(err, &jr) {
		return err
	}
	var ec *exitClassError
	if errors.As(err, &ec) {
		return err
	}
	return err
}

func openDataReadTarget(o *dataCommonOpts) (abs string, format structdata.Format, info os.FileInfo, err error) {
	abs, err = resolveDataFilePath(o.target)
	if err != nil {
		return "", "", nil, err
	}
	info, err = inspectStat(abs)
	if err != nil {
		return "", "", nil, preRunError(fmt.Errorf("data: %q cannot be opened: %w", abs, err))
	}
	if info.IsDir() {
		return "", "", nil, exitClassf(10, "data: %q is a folder; pass a file path", abs)
	}
	format, err = structdata.DetectFormat(abs, o.format)
	if err != nil {
		return "", "", nil, mapStructDataError(err)
	}
	if format != structdata.FormatCSV && (o.delimiter != 0 || o.noHeader) {
		return "", "", nil, &jsonRefusalError{
			code:   10,
			reason: reasonBadArgument,
			err:    fmt.Errorf("--delimiter and --no-header apply to CSV only, not %s", format),
		}
	}
	return abs, format, info, nil
}

func readDataDocument(abs string, size int64, encoding string) (text string, meta structdata.FileMeta, err error) {
	if size > maxStructDataDocBytes {
		return "", meta, &jsonRefusalError{
			code:   10,
			reason: reasonFileTooLarge,
			err: fmt.Errorf("data refused %q: file size %s exceeds maximum limit %s",
				abs, formatBytesInt64(size), formatBytesInt64(maxStructDataDocBytes)),
		}
	}
	if inspectStopped() {
		return "", meta, errRunStopped
	}
	raw, rerr := os.ReadFile(abs)
	if rerr != nil {
		return "", meta, rerr
	}
	if inspectStopped() {
		return "", meta, errRunStopped
	}
	if cerr := structdata.CheckContent(abs, raw); cerr != nil {
		return "", meta, mapStructDataError(cerr)
	}
	text, meta, derr := structdata.DecodeBytes(raw, encoding)
	if derr != nil {
		return "", meta, &jsonRefusalError{code: 10, reason: reasonEncodingRefused, err: derr}
	}
	return text, meta, nil
}

func openDataJSONLReader(abs, encoding string) (*os.File, io.Reader, string, error) {
	encCanon, cm, err := resolveDataEncoding(encoding)
	if err != nil {
		return nil, nil, "", err
	}
	f, err := inspectOpen(abs)
	if err != nil {
		return nil, nil, "", preRunError(fmt.Errorf("data: %q cannot be opened: %w", abs, err))
	}
	head := make([]byte, dataHeadProbeBytes)
	n, herr := io.ReadFull(f, head)
	if herr != nil && herr != io.EOF && herr != io.ErrUnexpectedEOF {
		_ = f.Close()
		return nil, nil, "", herr
	}
	head = head[:n]
	if cerr := structdata.CheckContent(abs, head); cerr != nil {
		_ = f.Close()
		return nil, nil, "", mapStructDataError(cerr)
	}
	if _, serr := f.Seek(0, io.SeekStart); serr != nil {
		_ = f.Close()
		return nil, nil, "", serr
	}

	bomEnc := ""
	switch {
	case bytes.HasPrefix(head, []byte{0xFF, 0xFE, 0, 0}), bytes.HasPrefix(head, []byte{0, 0, 0xFE, 0xFF}):
		_ = f.Close()
		return nil, nil, "", &jsonRefusalError{
			code:   10,
			reason: reasonEncodingRefused,
			err:    errors.New("UTF-32 is not supported"),
		}
	case bytes.HasPrefix(head, []byte{0xEF, 0xBB, 0xBF}):
		bomEnc = "utf-8"
	case bytes.HasPrefix(head, []byte{0xFF, 0xFE}):
		bomEnc = "utf-16le"
	case bytes.HasPrefix(head, []byte{0xFE, 0xFF}):
		bomEnc = "utf-16be"
	}
	if bomEnc != "" && encCanon != "" && encCanon != bomEnc {
		_ = f.Close()
		return nil, nil, "", &jsonRefusalError{
			code:   10,
			reason: reasonEncodingRefused,
			err:    fmt.Errorf("file has a %s byte order mark, encoding %s was requested", bomEnc, encCanon),
		}
	}

	effectiveEnc := bomEnc
	if effectiveEnc == "" {
		effectiveEnc = encCanon
	}
	if effectiveEnc == "" {
		effectiveEnc = dataJSONLDefaultEncMsg
	}

	br := bufio.NewReaderSize(f, 64<<10)
	var r io.Reader = br
	if cm != nil {
		r = transform.NewReader(br, cm.NewDecoder())
	} else if bomEnc == "" && encCanon == "utf-16le" {
		r = transform.NewReader(br, unicode.UTF16(unicode.LittleEndian, unicode.IgnoreBOM).NewDecoder())
	} else if bomEnc == "" && encCanon == "utf-16be" {
		r = transform.NewReader(br, unicode.UTF16(unicode.BigEndian, unicode.IgnoreBOM).NewDecoder())
	}
	return f, r, effectiveEnc, nil
}

func runDataValidate(o *dataCommonOpts) error {
	if inspectStopped() {
		return errRunStopped
	}
	abs, format, info, err := openDataReadTarget(o)
	if err != nil {
		return err
	}
	runStep("validate", fmt.Sprintf("Validating %s file %s", format, abs))

	if format == structdata.FormatJSONL {
		f, r, enc, err := openDataJSONLReader(abs, o.encoding)
		if err != nil {
			return err
		}
		defer f.Close()
		rep, verr := structdata.ValidateJSONL(inspectContext(), r)
		if verr != nil {
			return mapStructDataError(verr)
		}
		runNumber("totalLines", rep.TotalLines)
		runNumber("validLines", rep.ValidLines)
		runNumber("damagedCount", rep.DamagedCount)
		runData("path", abs)
		runData("format", string(format))
		runData("encoding", enc)
		runData("totalLines", rep.TotalLines)
		runData("validLines", rep.ValidLines)
		runData("damagedCount", rep.DamagedCount)
		if len(rep.DamagedLines) > 0 {
			runData("damagedLines", rep.DamagedLines)
		}
		if rep.DamagedCount > 0 {
			runData("valid", false)
			msg := fmt.Sprintf("%s has %d damaged JSONL line(s) (first lines: %v)", abs, rep.DamagedCount, rep.DamagedLines)
			fmt.Println("Invalid:", msg)
			return recordedDefect("invalid-syntax", msg, map[string]interface{}{
				"format":       string(format),
				"damagedCount": rep.DamagedCount,
				"damagedLines": rep.DamagedLines,
			})
		}
		runData("valid", true)
		fmt.Printf("Valid JSONL: %s (%d valid line(s), %d total)\n", abs, rep.ValidLines, rep.TotalLines)
		return nil
	}

	text, meta, err := readDataDocument(abs, info.Size(), o.encoding)
	if err != nil {
		return err
	}
	var verr error
	switch format {
	case structdata.FormatJSON:
		verr = structdata.ValidateJSON(text)
	case structdata.FormatXML:
		verr = structdata.ValidateXML(text)
	case structdata.FormatINI:
		verr = structdata.ValidateINI(text)
	case structdata.FormatCSV:
		doc, perr := structdata.ParseCSV(text, o.csvOptions())
		if perr != nil {
			verr = perr
			break
		}
		runCSVDialect(doc)
		verr = doc.Validate()
	}
	runData("path", abs)
	runData("format", string(format))
	runData("encoding", meta.Encoding)
	runData("bom", meta.BOM)
	if verr != nil {
		runData("valid", false)
		details := map[string]interface{}{"format": string(format)}
		var syn *structdata.SyntaxError
		if errors.As(verr, &syn) {
			runData("line", syn.Line)
			runData("column", syn.Column)
			runData("error", syn.Msg)
			details["line"] = syn.Line
			details["column"] = syn.Column
		} else {
			runData("error", verr.Error())
		}
		fmt.Println("Invalid:", verr.Error())
		return recordedDefect("invalid-syntax", verr.Error(), details)
	}
	runData("valid", true)
	fmt.Printf("Valid %s: %s (encoding: %s, BOM: %v)\n", strings.ToUpper(string(format)), abs, meta.Encoding, meta.BOM)
	return nil
}

// runCSVDialect answers how a CSV file was read.
func runCSVDialect(d *structdata.CSVDocument) {
	runData("delimiter", string(d.Delimiter))
	runData("header", d.Header != nil)
}

// jsonRawValue carries source JSON into a machine answer on one line. Decoding it
// would round integers above 2^53 and sort object members (FILEDO-1334). Text that
// is not valid JSON is answered as a string.
func jsonRawValue(raw string) json.RawMessage {
	var b bytes.Buffer
	if err := json.Compact(&b, []byte(raw)); err != nil {
		return json.RawMessage(quoteDataString(raw))
	}
	return b.Bytes()
}

func quoteDataString(s string) []byte {
	out, _ := json.Marshal(s) // a string cannot fail
	return out
}

func jsonKindName(k structdata.JSONKind) string {
	switch k {
	case structdata.JSONNullKind:
		return "null"
	case structdata.JSONBoolKind:
		return "bool"
	case structdata.JSONNumberKind:
		return "number"
	case structdata.JSONStringKind:
		return "string"
	case structdata.JSONObjectKind:
		return "object"
	case structdata.JSONArrayKind:
		return "array"
	default:
		return "unknown"
	}
}

func xmlNodeToAny(n *structdata.XMLNode) any {
	var children []*structdata.XMLNode
	for _, c := range n.Children {
		if c.Kind == structdata.XMLElementKind {
			children = append(children, c)
		}
	}
	if len(n.Attrs) == 0 && len(children) == 0 {
		return n.InnerText()
	}
	out := make(map[string]any, len(n.Attrs)+len(children)+1)
	for _, a := range n.Attrs {
		out["@"+a.Name] = a.Value
	}
	byName := make(map[string][]any)
	for _, c := range children {
		byName[c.Name] = append(byName[c.Name], xmlNodeToAny(c))
	}
	for name, vals := range byName {
		if len(vals) == 1 {
			out[name] = vals[0]
		} else {
			out[name] = vals
		}
	}
	if txt := n.InnerText(); txt != "" {
		out["#text"] = txt
	}
	return out
}

func xmlNodeRaw(n *structdata.XMLNode) string {
	var b strings.Builder
	var write func(*structdata.XMLNode)
	write = func(cur *structdata.XMLNode) {
		b.WriteString(cur.Raw)
		for _, c := range cur.Children {
			write(c)
		}
		b.WriteString(cur.RawEnd)
	}
	write(n)
	return b.String()
}

func runDataGet(o *dataCommonOpts, fieldPath string) error {
	if inspectStopped() {
		return errRunStopped
	}
	abs, format, info, err := openDataReadTarget(o)
	if err != nil {
		return err
	}
	if format == structdata.FormatJSONL {
		return exitClassf(10, "data get does not support JSONL streams; use 'filedo data query %q --columns <field> --tail <N>' instead", abs)
	}
	text, meta, err := readDataDocument(abs, info.Size(), o.encoding)
	if err != nil {
		return err
	}
	runStep("get", fmt.Sprintf("Reading %s from %s", fieldPath, abs))
	runData("path", abs)
	runData("format", string(format))
	runData("encoding", meta.Encoding)
	runData("queryPath", fieldPath)

	recordMissing := func(err error) error {
		var mk *structdata.MissingKeyError
		if errors.As(err, &mk) {
			runData("missingSegment", mk.Segment)
			if len(mk.Available) > 0 {
				runData("available", mk.Available)
			}
		}
		return mapStructDataError(err)
	}

	switch format {
	case structdata.FormatJSON:
		doc, perr := structdata.ParseJSON(text)
		if perr != nil {
			return mapStructDataError(perr)
		}
		node, gerr := structdata.GetJSON(doc, fieldPath)
		if gerr != nil {
			return recordMissing(gerr)
		}
		val := jsonRawValue(node.Raw)
		runNumber("found", 1)
		runData("kind", jsonKindName(node.Kind))
		runData("value", val)
		runData("raw", node.Raw)
		fmt.Println(node.Text())
		return nil

	case structdata.FormatXML:
		doc, perr := structdata.ParseXML(text)
		if perr != nil {
			return mapStructDataError(perr)
		}
		xv, gerr := structdata.GetXML(doc, fieldPath)
		if gerr != nil {
			return recordMissing(gerr)
		}
		runNumber("found", 1)
		switch xv.Kind {
		case structdata.SegmentAttr:
			runData("kind", "attr")
			runData("value", xv.Value)
			fmt.Println(xv.Value)
		case structdata.SegmentText:
			runData("kind", "text")
			runData("value", xv.Value)
			fmt.Println(xv.Value)
		default:
			val := xmlNodeToAny(xv.Node)
			if _, isStr := val.(string); isStr {
				runData("kind", "text")
			} else {
				runData("kind", "element")
			}
			runData("value", val)
			runData("raw", xmlNodeRaw(xv.Node))
			if s, ok := val.(string); ok {
				fmt.Println(s)
			} else if enc, merr := json.Marshal(val); merr == nil {
				fmt.Println(string(enc))
			} else {
				fmt.Println(xv.Value)
			}
		}
		return nil

	case structdata.FormatINI:
		doc, perr := structdata.ParseINI(text)
		if perr != nil {
			return mapStructDataError(perr)
		}
		iv, gerr := structdata.GetINI(doc, fieldPath)
		if gerr != nil {
			return recordMissing(gerr)
		}
		runNumber("found", 1)
		if iv.Line != nil {
			runData("kind", "value")
			runData("section", iv.Line.Section)
			runData("key", iv.Line.Key)
			runData("value", iv.Line.Value)
			fmt.Println(iv.Line.Value)
			return nil
		}
		if strings.TrimSpace(fieldPath) == "" {
			rows := make([]map[string]string, 0, len(iv.Pairs))
			for _, p := range iv.Pairs {
				rows = append(rows, map[string]string{
					"section": p.Section,
					"key":     p.Key,
					"value":   p.Value,
				})
				if p.Section != "" {
					fmt.Printf("%s.%s=%s\n", p.Section, p.Key, p.Value)
				} else {
					fmt.Printf("%s=%s\n", p.Key, p.Value)
				}
			}
			runData("kind", "root")
			runData("value", rows)
			return nil
		}
		m := make(map[string]string, len(iv.Pairs))
		for _, p := range iv.Pairs {
			m[p.Key] = p.Value
			fmt.Printf("%s=%s\n", p.Key, p.Value)
		}
		runData("kind", "section")
		runData("value", m)
		return nil

	case structdata.FormatCSV:
		doc, perr := structdata.ParseCSV(text, o.csvOptions())
		if perr != nil {
			return mapStructDataError(perr)
		}
		runCSVDialect(doc)
		cm, gerr := structdata.GetCSV(doc, fieldPath)
		if gerr != nil {
			var mk *structdata.MissingKeyError
			if errors.As(gerr, &mk) {
				return recordMissing(gerr)
			}
			return &jsonRefusalError{code: 10, reason: reasonBadArgument, err: gerr}
		}
		runNumber("found", 1)
		if f := cm.Field; f != nil {
			runData("kind", "string")
			runData("value", f.Value)
			runData("raw", text[f.Start:f.End])
			fmt.Println(f.Value)
			return nil
		}
		runData("kind", "object")
		runData("value", jsonRawValue(cm.Row.Raw))
		runData("raw", strings.TrimRight(text[cm.Record.Start:cm.Record.End], "\r\n"))
		fmt.Println(cm.Row.Raw)
		return nil
	}
	return exitClassf(10, "unsupported format %q", format)
}

func jsonRawRows(nodes []*structdata.JSONNode) []json.RawMessage {
	out := make([]json.RawMessage, 0, len(nodes))
	for _, n := range nodes {
		out = append(out, jsonRawValue(n.Raw))
	}
	return out
}

func runDataQuery(o *dataQueryOpts) error {
	if inspectStopped() {
		return errRunStopped
	}
	abs, format, info, err := openDataReadTarget(&o.dataCommonOpts)
	if err != nil {
		return err
	}
	conds, err := structdata.ParseConditions(o.where)
	if err != nil {
		return &jsonRefusalError{code: 10, reason: reasonBadArgument, err: err}
	}
	qopts := structdata.QueryOptions{
		Path:      o.path,
		Where:     conds,
		Columns:   o.columns,
		SortField: o.sortField,
		SortDesc:  o.sortDesc,
		Limit:     o.limit,
		Tail:      o.tail,
		CountOnly: o.countOnly,
	}
	if format == structdata.FormatJSONL && qopts.Path != "" {
		return &jsonRefusalError{
			code:   10,
			reason: reasonBadArgument,
			err:    errors.New("a row --path is not supported for JSONL"),
		}
	}
	if format == structdata.FormatCSV && qopts.Path != "" {
		return &jsonRefusalError{
			code:   10,
			reason: reasonBadArgument,
			err:    errors.New("a row --path is not supported for CSV"),
		}
	}

	runStep("query", fmt.Sprintf("Querying %s file %s", format, abs))
	var res *structdata.QueryResult
	var enc string

	if format == structdata.FormatJSONL {
		f, r, detEnc, oerr := openDataJSONLReader(abs, o.encoding)
		if oerr != nil {
			return oerr
		}
		defer f.Close()
		enc = detEnc
		res, err = structdata.QueryJSONL(inspectContext(), r, qopts)
		if err != nil {
			return mapStructDataError(err)
		}
	} else {
		text, meta, derr := readDataDocument(abs, info.Size(), o.encoding)
		if derr != nil {
			return derr
		}
		enc = meta.Encoding
		var doc any
		switch format {
		case structdata.FormatJSON:
			doc, err = structdata.ParseJSON(text)
		case structdata.FormatXML:
			doc, err = structdata.ParseXML(text)
		case structdata.FormatINI:
			doc, err = structdata.ParseINI(text)
		case structdata.FormatCSV:
			var csvDoc *structdata.CSVDocument
			if csvDoc, err = structdata.ParseCSV(text, o.csvOptions()); err == nil {
				runCSVDialect(csvDoc)
				doc = csvDoc
			}
		}
		if err != nil {
			return mapStructDataError(err)
		}
		res, err = structdata.QueryDocument(inspectContext(), doc, qopts)
		if err != nil {
			return mapStructDataError(err)
		}
	}

	runNumber("totalMatched", res.TotalMatched)
	runNumber("returned", res.Returned)
	runNumber("damagedCount", res.DamagedCount)

	runData("path", abs)
	runData("format", string(format))
	runData("encoding", enc)
	runData("totalMatched", res.TotalMatched)
	runData("returned", res.Returned)
	runData("truncated", res.Truncated)
	runData("damagedCount", res.DamagedCount)
	if len(res.DamagedLines) > 0 {
		runData("damagedLines", res.DamagedLines)
	}
	if len(res.AvailableKeys) > 0 {
		runData("availableKeys", res.AvailableKeys)
	}
	if o.countOnly {
		runData("count", res.TotalMatched)
		fmt.Println(res.TotalMatched)
	} else {
		runData("rows", jsonRawRows(res.Rows))
		for _, r := range res.Rows {
			fmt.Println(r.Raw)
		}
		if res.Truncated {
			fmt.Printf("Showing %d of %d matching row(s) (use --limit <N> or --all to adjust).\n", res.Returned, res.TotalMatched)
		}
	}
	if len(res.MissingFields) > 0 {
		missing := make([]map[string]any, 0, len(res.MissingFields))
		for _, m := range res.MissingFields {
			entry := map[string]any{"field": m.Path, "segment": m.Segment}
			if len(m.Available) > 0 {
				entry["available"] = m.Available
			}
			missing = append(missing, entry)
			fmt.Printf("Note: no row has this field: %v\n", m)
		}
		runData("missingFields", missing)
	}
	if res.DamagedCount > 0 {
		fmt.Printf("Warning: skipped %d damaged JSONL line(s) (first lines: %v).\n", res.DamagedCount, res.DamagedLines)
	}
	return nil
}

func readDataAppendRecord(o *dataAppendOpts) ([]byte, string, error) {
	if o.hasRecord {
		raw := []byte(o.record)
		if int64(len(raw)) > hardReadTextMaxBytes {
			return nil, "record", &jsonRefusalError{
				code:   10,
				reason: reasonFileTooLarge,
				err:    fmt.Errorf("data append refused record: exceeds limit %s", formatBytesInt64(hardReadTextMaxBytes)),
			}
		}
		if !utf8.Valid(raw) {
			return nil, "record", &jsonRefusalError{
				code:   10,
				reason: reasonEncodingRefused,
				err:    errors.New("data append refused record: input is not valid UTF-8"),
			}
		}
		return raw, "record", nil
	}
	if o.recordFile != "" {
		recPath, err := resolveDataFilePath(o.recordFile)
		if err != nil {
			return nil, "record-file", err
		}
		info, serr := inspectStat(recPath)
		if serr != nil {
			return nil, "record-file", preRunError(fmt.Errorf("data append: record file %q cannot be opened: %w", recPath, serr))
		}
		if info.IsDir() {
			return nil, "record-file", exitClassf(10, "data append: record file %q is a folder", recPath)
		}
		if info.Size() > hardReadTextMaxBytes {
			return nil, "record-file", &jsonRefusalError{
				code:   10,
				reason: reasonFileTooLarge,
				err:    fmt.Errorf("data append refused record file %q: exceeds limit %s", recPath, formatBytesInt64(hardReadTextMaxBytes)),
			}
		}
		if inspectStopped() {
			return nil, "record-file", errRunStopped
		}
		raw, rerr := os.ReadFile(recPath)
		if rerr != nil {
			return nil, "record-file", rerr
		}
		return raw, "record-file", nil
	}

	if dataAppendStdin == os.Stdin && jsonOutputMode && term.IsTerminal(int(os.Stdin.Fd())) {
		return nil, "stdin", &jsonRefusalError{
			code:   10,
			reason: reasonBadArgument,
			err:    errors.New("data append: cannot read --stdin from an interactive console in --json mode; pipe input or use --record"),
		}
	}
	var buf bytes.Buffer
	chunk := make([]byte, 32*1024)
	for {
		if inspectStopped() {
			return nil, "stdin", errRunStopped
		}
		n, rerr := dataAppendStdin.Read(chunk)
		if n > 0 {
			if int64(buf.Len())+int64(n) > hardReadTextMaxBytes {
				return nil, "stdin", &jsonRefusalError{
					code:   10,
					reason: reasonFileTooLarge,
					err:    fmt.Errorf("data append refused stdin record: exceeds limit %s", formatBytesInt64(hardReadTextMaxBytes)),
				}
			}
			buf.Write(chunk[:n])
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return nil, "stdin", fmt.Errorf("data append: failed reading stdin: %w", rerr)
		}
	}
	return buf.Bytes(), "stdin", nil
}

func runDataAppend(o *dataAppendOpts) error {
	if inspectStopped() {
		return errRunStopped
	}
	abs, err := normalizeWriteTextTarget(o.target)
	if err != nil {
		return err
	}
	if _, err := validateWriteTextTarget(o.target, abs, true); err != nil {
		return err
	}
	if o.format == "" {
		f, ferr := structdata.DetectFormat(abs, "")
		if ferr != nil || f != structdata.FormatJSONL {
			return &jsonRefusalError{
				code:        10,
				reason:      reasonBadArgument,
				allowOption: "--format jsonl",
				err:         fmt.Errorf("data append writes JSONL journals (.jsonl or .ndjson); target %q is not one (pass --format jsonl to override)", abs),
			}
		}
	}

	raw, sourceName, err := readDataAppendRecord(o)
	if err != nil {
		return err
	}
	var records [][]byte
	if o.lines {
		records, err = compactDataBatch(raw)
		if err != nil {
			return err
		}
	} else {
		record, refusal := compactDataRecord(raw)
		if refusal != nil {
			return refusal
		}
		records = [][]byte{record}
	}
	if inspectStopped() {
		return errRunStopped
	}

	lr := activeLockRetry()
	retry := lr.Budget
	if lr.Explicit && retry == 0 {
		retry = time.Duration(-1) // explicit --retry-locked 0 means a single attempt
	}

	noun := "records"
	if len(records) == 1 {
		noun = "record"
	}
	runStep("append", fmt.Sprintf("Appending %d JSONL %s to %s", len(records), noun, abs))
	if aerr := structdata.AppendJSONL(inspectContext(), abs, structdata.AppendOptions{
		RetryLocked: retry,
		Encoding:    o.encoding,
	}, records...); aerr != nil {
		return mapStructDataError(aerr)
	}

	var size int64
	for _, r := range records {
		size += int64(len(r))
	}
	runUndo(false, "none", 0)
	runNumber("appended", len(records))
	runNumber("bytesWritten", size)
	runData("path", abs)
	runData("format", string(structdata.FormatJSONL))
	runData("appended", len(records))
	runData("source", sourceName)
	runData("bytesWritten", size)
	fmt.Printf("Appended %d JSONL %s to %s\n", len(records), noun, abs)
	return nil
}

// compactDataRecord returns a record as one line of JSON, or the refusal for it.
func compactDataRecord(raw []byte) ([]byte, *jsonRefusalError) {
	refuse := func(reason string, err error) ([]byte, *jsonRefusalError) {
		return nil, &jsonRefusalError{code: 10, reason: reason, err: err}
	}
	trimmed := bytes.TrimSpace(raw)
	switch {
	case len(trimmed) == 0:
		return refuse(reasonEmptySourceRefused, errors.New("record is empty"))
	case bytes.ContainsAny(trimmed, "\r\n"):
		return refuse(reasonBadArgument, errors.New("record spans several lines; a JSONL record is one line"))
	case !utf8.Valid(trimmed):
		return refuse(reasonEncodingRefused, errors.New("record is not valid UTF-8"))
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, trimmed); err != nil {
		return refuse(reasonBadArgument, fmt.Errorf("record is not valid JSON: %w", err))
	}
	return compact.Bytes(), nil
}

// compactDataBatch splits a --lines input into records and checks all of them, so
// one bad line refuses the batch before the target is opened.
func compactDataBatch(raw []byte) ([][]byte, error) {
	// Shells add a byte order mark at the start and blank lines at the end.
	raw = bytes.TrimRight(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}), " \t\r\n")
	if len(raw) == 0 {
		return nil, &jsonRefusalError{code: 10, reason: reasonEmptySourceRefused, err: errors.New("no record to append")}
	}
	var records [][]byte
	for i, line := range bytes.Split(raw, []byte{'\n'}) {
		if i%1024 == 0 && inspectStopped() {
			return nil, errRunStopped
		}
		record, refusal := compactDataRecord(line)
		if refusal != nil {
			refusal.err = fmt.Errorf("line %d: %w", i+1, refusal.err)
			return nil, refusal
		}
		records = append(records, record)
	}
	return records, nil
}
