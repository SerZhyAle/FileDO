package structdata

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"filedo/fsx"

	"golang.org/x/sys/windows"
)

const defaultDiffContext = 3

// PatchOp is one field modification applied by PlanPatch.
type PatchOp struct {
	Kind        string // "set" or "delete"
	Path        string
	Value       string
	ForceString bool
}

// PatchOptions configures PlanPatchWithOptions.
type PatchOptions struct {
	Create       bool          // allow "set" to create a missing final key or attribute when its parent exists
	RetryLocked  time.Duration // 0 fails fast in PlanPatch; positive retries lock/sharing violations up to this limit
	ContextLines int           // 0 uses the default of 3 context lines
	CSV          CSVOptions    // CSV only
}

// DiffHunk is one contiguous changed region in a patch preview.
type DiffHunk struct {
	OrigStart int      // 1-based starting line in the original text (0 if empty)
	OrigCount int      // number of original lines in the hunk
	NewStart  int      // 1-based starting line in the patched text (0 if empty)
	NewCount  int      // number of new lines in the hunk
	Lines     []string // lines prefixed with " ", "-", or "+"
}

// PatchPlan holds the validated patch result and dry-run diff without modifying disk.
type PatchPlan struct {
	Path       string
	Format     Format
	Meta       FileMeta
	Changed    bool
	OpsApplied int
	OrigBytes  int
	NewBytes   int
	Hunks      []DiffHunk
	NewContent []byte

	origRaw []byte
}

// CommitFunc runs after the staged partial file is written and flushed, and
// before the atomic rename. Returning an error aborts the patch and removes
// the .filedo-partial file, leaving the target file untouched.
type CommitFunc func(origBytes, newBytes []byte) error

// PlanPatch validates path strictly, applies ops in memory, and builds a compact
// line diff without modifying the file on disk.
func PlanPatch(path string, format Format, explicitEnc string, ops []PatchOp) (*PatchPlan, error) {
	return PlanPatchWithOptions(path, format, explicitEnc, ops, PatchOptions{})
}

// PlanPatchWithOptions behaves like PlanPatch with optional key creation, lock
// retry duration, and diff context size.
func PlanPatchWithOptions(path string, format Format, explicitEnc string, ops []PatchOp, opts PatchOptions) (*PatchPlan, error) {
	if len(ops) == 0 {
		return nil, fmt.Errorf("no patch operations specified")
	}
	normOps := make([]PatchOp, len(ops))
	for i, op := range ops {
		kind := strings.ToLower(strings.TrimSpace(op.Kind))
		if kind != "set" && kind != "delete" {
			return nil, fmt.Errorf("op %d: unsupported patch kind %q (supported: set, delete)", i, op.Kind)
		}
		op.Kind = kind
		normOps[i] = op
	}
	if ext := strings.ToLower(filepath.Ext(path)); nonTextExtensions[ext] {
		return nil, &BinaryError{Reason: "non-text format " + ext}
	}
	detected, err := DetectFormat(path, string(format))
	if err != nil {
		return nil, err
	}
	if detected == FormatJSONL {
		return nil, fmt.Errorf("patching JSONL files is not supported; use data append for JSONL journals")
	}
	raw, err := readFileCheckingLock(path, opts.RetryLocked)
	if err != nil {
		return nil, err
	}
	if err := CheckContent(path, raw); err != nil {
		return nil, err
	}
	text, meta, err := DecodeBytes(raw, explicitEnc)
	if err != nil {
		return nil, err
	}
	var newText string
	var applied int
	encodeMeta := meta
	switch detected {
	case FormatCSV:
		var csvOpts CSVOptions
		newText, csvOpts, applied, err = applyCSVPatchOps(text, normOps, opts.CSV, opts.Create)
		if err == nil {
			err = ValidateCSVSyntax(newText, csvOpts)
		}
		// Line breaks inside quoted fields and at the end of the file are data:
		// EncodeBytes must not rewrite, add or trim any of them.
		encodeMeta.MixedEOL = true
		encodeMeta.TrailingNewline = strings.HasSuffix(newText, "\n") || strings.HasSuffix(newText, "\r")
	case FormatJSON:
		newText, applied, err = applyJSONPatchOps(text, meta, normOps, opts.Create)
		if err == nil {
			err = ValidateJSON(newText)
		}
	case FormatXML:
		newText, applied, err = applyXMLPatchOps(text, meta, normOps, opts.Create)
		if err == nil {
			err = ValidateXML(newText)
		}
	case FormatINI:
		newText, applied, err = applyINIPatchOps(text, meta, normOps, opts.Create)
		if err == nil {
			err = ValidateINI(newText)
		}
	default:
		return nil, fmt.Errorf("%w %q", ErrUnknownFormat, detected)
	}
	if err != nil {
		return nil, err
	}
	newContent, err := EncodeBytes(newText, encodeMeta)
	if err != nil {
		return nil, err
	}
	changed := !bytes.Equal(raw, newContent)
	ctxLines := opts.ContextLines
	if ctxLines <= 0 {
		ctxLines = defaultDiffContext
	}
	var hunks []DiffHunk
	if changed {
		// Decode the exact bytes we would write so the diff reflects final EOL/newline rules.
		finalText, _, derr := DecodeBytes(newContent, meta.Encoding)
		if derr != nil {
			finalText = newText
		}
		hunks = buildDiffHunks(text, finalText, ctxLines)
	}
	return &PatchPlan{
		Path:       path,
		Format:     detected,
		Meta:       meta,
		Changed:    changed,
		OpsApplied: applied,
		OrigBytes:  len(raw),
		NewBytes:   len(newContent),
		Hunks:      hunks,
		NewContent: newContent,
		origRaw:    raw,
	}, nil
}

// ApplyPatch writes plan.NewContent atomically via fsx.CreatePartialUnique, flush,
// optional commitFn hook, and fsx.RenameReplace. Any failure removes the
// .filedo-partial file and leaves the target untouched.
func ApplyPatch(path string, plan *PatchPlan, commitFn CommitFunc) error {
	if plan == nil {
		return errors.New("patch plan is nil")
	}
	if !plan.Changed {
		return nil
	}
	if path == "" {
		path = plan.Path
	}
	if path == "" {
		return errors.New("patch target path is empty")
	}
	orig := plan.origRaw
	if orig == nil {
		var err error
		orig, err = os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("read %s: %w", path, err)
		}
	}
	pf, err := fsx.CreatePartialUnique(path)
	if err != nil {
		return err
	}
	defer pf.Abort()

	written := 0
	for written < len(plan.NewContent) {
		n, werr := pf.Write(plan.NewContent[written:])
		written += n
		if werr != nil {
			return fmt.Errorf("write partial for %s: %w", path, werr)
		}
		if n == 0 {
			return fmt.Errorf("write partial for %s: %w", path, io.ErrShortWrite)
		}
	}
	var verify func(string) error
	if commitFn != nil {
		verify = func(string) error {
			return commitFn(orig, plan.NewContent)
		}
	}
	return pf.CommitWithVerify(time.Time{}, true, verify)
}

// FormatDiff renders hunks in compact unified diff form.
func FormatDiff(hunks []DiffHunk) string {
	var b strings.Builder
	for _, h := range hunks {
		b.WriteString("@@ -")
		b.WriteString(strconv.Itoa(h.OrigStart))
		b.WriteByte(',')
		b.WriteString(strconv.Itoa(h.OrigCount))
		b.WriteString(" +")
		b.WriteString(strconv.Itoa(h.NewStart))
		b.WriteByte(',')
		b.WriteString(strconv.Itoa(h.NewCount))
		b.WriteString(" @@\n")
		for _, line := range h.Lines {
			b.WriteString(line)
			b.WriteByte('\n')
		}
	}
	return b.String()
}

// readFileCheckingLock opens path with FILE_SHARE_READ only so exclusive opens
// and concurrent writers trigger ERROR_SHARING_VIOLATION, and tests a shared
// LockFileEx lock so exclusive byte-range locks trigger ERROR_LOCK_VIOLATION.
func readFileCheckingLock(path string, retryLimit time.Duration) (data []byte, err error) {
	if retryLimit == 0 {
		retryLimit = -1 // fail fast during PlanPatch unless RetryLocked is specified
	}
	name, err := windows.UTF16PtrFromString(fsx.LongPath(path))
	if err != nil {
		return nil, err
	}
	var handle windows.Handle
	err = retryLocked(context.Background(), retryLimit, func() (e error) {
		handle, e = windows.CreateFile(name, windows.GENERIC_READ,
			windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
		return e
	})
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	f := os.NewFile(uintptr(handle), path)
	defer func() {
		if cerr := f.Close(); err == nil {
			err = cerr
		}
	}()
	var overlapped windows.Overlapped
	err = retryLocked(context.Background(), retryLimit, func() error {
		return windows.LockFileEx(handle, windows.LOCKFILE_FAIL_IMMEDIATELY,
			0, math.MaxUint32, math.MaxUint32, &overlapped)
	})
	if err != nil {
		return nil, fmt.Errorf("lock %s: %w", path, err)
	}
	defer func() {
		if uerr := windows.UnlockFileEx(handle, 0, math.MaxUint32, math.MaxUint32, &overlapped); err == nil {
			err = uerr
		}
	}()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if info.IsDir() {
		return nil, fmt.Errorf("%s is a directory", path)
	}
	return io.ReadAll(f)
}

func effectiveEOL(meta FileMeta) string {
	if meta.EOL != "" {
		return meta.EOL
	}
	return "\n"
}

type diffOp struct {
	kind byte // ' ', '-', '+'
	text string
}

func splitDiffLines(text string) []string {
	if text == "" {
		return nil
	}
	norm := strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
	lines := strings.Split(norm, "\n")
	if strings.HasSuffix(norm, "\n") {
		lines = lines[:len(lines)-1]
	}
	return lines
}

func buildDiffHunks(origText, newText string, contextLines int) []DiffHunk {
	a := splitDiffLines(origText)
	b := splitDiffLines(newText)
	ops := diffLines(a, b)

	origTrail := strings.HasSuffix(origText, "\n") || strings.HasSuffix(origText, "\r")
	newTrail := strings.HasSuffix(newText, "\n") || strings.HasSuffix(newText, "\r")
	if origText == newText {
		return nil
	}
	if !hasDiffChange(ops) {
		// Only line endings or trailing newline differed.
		h := DiffHunk{
			OrigStart: min(1, len(a)),
			OrigCount: len(a),
			NewStart:  min(1, len(b)),
			NewCount:  len(b),
		}
		for _, line := range a {
			h.Lines = append(h.Lines, "-"+line)
		}
		for _, line := range b {
			h.Lines = append(h.Lines, "+"+line)
		}
		if origTrail != newTrail {
			h.Lines = append(h.Lines, "\\ Trailing newline changed")
		} else {
			h.Lines = append(h.Lines, "\\ Line endings changed")
		}
		return []DiffHunk{h}
	}

	var changed []int
	for i, op := range ops {
		if op.kind != ' ' {
			changed = append(changed, i)
		}
	}
	if len(changed) == 0 {
		return nil
	}

	// Track 1-based line numbers before each op.
	origLine := make([]int, len(ops)+1)
	newLine := make([]int, len(ops)+1)
	origLine[0], newLine[0] = 1, 1
	for i, op := range ops {
		origLine[i+1], newLine[i+1] = origLine[i], newLine[i]
		if op.kind != '+' {
			origLine[i+1]++
		}
		if op.kind != '-' {
			newLine[i+1]++
		}
	}

	var hunks []DiffHunk
	for g := 0; g < len(changed); {
		start := max(0, changed[g]-contextLines)
		end := min(len(ops), changed[g]+contextLines+1)
		for g++; g < len(changed); g++ {
			nextStart := max(0, changed[g]-contextLines)
			if nextStart > end {
				break
			}
			end = min(len(ops), changed[g]+contextLines+1)
		}
		h := DiffHunk{
			OrigStart: origLine[start],
			NewStart:  newLine[start],
		}
		for _, op := range ops[start:end] {
			h.Lines = append(h.Lines, string(op.kind)+op.text)
			if op.kind != '+' {
				h.OrigCount++
			}
			if op.kind != '-' {
				h.NewCount++
			}
		}
		if h.OrigCount == 0 {
			h.OrigStart = max(0, h.OrigStart-1)
		}
		if h.NewCount == 0 {
			h.NewStart = max(0, h.NewStart-1)
		}
		hunks = append(hunks, h)
	}
	return hunks
}

func hasDiffChange(ops []diffOp) bool {
	for _, op := range ops {
		if op.kind != ' ' {
			return true
		}
	}
	return false
}

func diffLines(a, b []string) []diffOp {
	prefix := 0
	for prefix < len(a) && prefix < len(b) && a[prefix] == b[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < len(a)-prefix && suffix < len(b)-prefix && a[len(a)-1-suffix] == b[len(b)-1-suffix] {
		suffix++
	}
	midA := a[prefix : len(a)-suffix]
	midB := b[prefix : len(b)-suffix]

	var ops []diffOp
	for _, line := range a[:prefix] {
		ops = append(ops, diffOp{kind: ' ', text: line})
	}
	// Bound the DP table so huge divergent files stay fast.
	if len(midA)*len(midB) > 4_000_000 {
		for _, line := range midA {
			ops = append(ops, diffOp{kind: '-', text: line})
		}
		for _, line := range midB {
			ops = append(ops, diffOp{kind: '+', text: line})
		}
	} else {
		ops = append(ops, lcsDiff(midA, midB)...)
	}
	for _, line := range a[len(a)-suffix:] {
		ops = append(ops, diffOp{kind: ' ', text: line})
	}
	return ops
}

func lcsDiff(a, b []string) []diffOp {
	m, n := len(a), len(b)
	if m == 0 && n == 0 {
		return nil
	}
	stride := n + 1
	dp := make([]int, (m+1)*stride)
	for i := m - 1; i >= 0; i-- {
		for j := n - 1; j >= 0; j-- {
			if a[i] == b[j] {
				dp[i*stride+j] = dp[(i+1)*stride+(j+1)] + 1
			} else {
				dp[i*stride+j] = max(dp[(i+1)*stride+j], dp[i*stride+(j+1)])
			}
		}
	}
	var ops []diffOp
	for i, j := 0, 0; i < m || j < n; {
		switch {
		case i < m && j < n && a[i] == b[j]:
			ops = append(ops, diffOp{kind: ' ', text: a[i]})
			i++
			j++
		case i < m && (j == n || dp[(i+1)*stride+j] >= dp[i*stride+(j+1)]):
			ops = append(ops, diffOp{kind: '-', text: a[i]})
			i++
		default:
			ops = append(ops, diffOp{kind: '+', text: b[j]})
			j++
		}
	}
	return ops
}
