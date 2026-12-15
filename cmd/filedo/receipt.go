//go:build windows

package main

// Caller-named verifiable proof receipts - FILEDO-0326.
//
// Any FileDO operation accepts `--receipt <path.json>` (or `--receipt=<path>`).
// When requested, finishRun writes a self-contained UTF-8 JSON receipt
// atomically to that exact path (never inventing hidden files in the working
// directory) containing FileDO version, redacted command arguments, UTC timing,
// verdict, exit code, counts, privacy-screened artifacts, undo run ID (when
// applicable), per-item outcomes with sizes and SHA-256 digests, and a
// receipt-level SHA-256 integrity seal over the canonical payload.
//
// When `--receipt` is not passed, zero extra files are written and zero extra
// hashing runs.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	ProofReceiptSchemaVersion    = 1
	ProofReceiptType             = "filedo.proof-receipt"
	ProofReceiptAlgorithm        = "sha256"
	ProofReceiptCanonicalization = "json-compact-sorted-v1"
)

// ReceiptOptions carries the per-dispatch `--receipt <path>` setting.
type ReceiptOptions struct {
	Path     string
	Explicit bool
}

var (
	pendingReceiptMu sync.RWMutex
	pendingReceipt   ReceiptOptions
)

func activeReceipt() ReceiptOptions {
	pendingReceiptMu.RLock()
	o := pendingReceipt
	pendingReceiptMu.RUnlock()
	return o
}

func isReceiptEnabled() bool {
	pendingReceiptMu.RLock()
	on := pendingReceipt.Path != ""
	pendingReceiptMu.RUnlock()
	return on
}

func setActiveReceipt(o ReceiptOptions) ReceiptOptions {
	pendingReceiptMu.Lock()
	prev := pendingReceipt
	pendingReceipt = o
	pendingReceiptMu.Unlock()
	return prev
}

// extractReceiptFlags strips `--receipt <path>` / `--receipt=<path>` (and
// `-receipt`) from args, stopping at `--`.
func extractReceiptFlags(args []string) (filtered []string, opts ReceiptOptions, err error) {
	filtered = make([]string, 0, len(args))
	endOpts := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if !endOpts && arg == "--" {
			endOpts = true
			filtered = append(filtered, arg)
			continue
		}
		if !endOpts {
			key, inlineVal, hasEq := splitFlagToken(arg)
			switch key {
			case "--receipt", "-receipt":
				if opts.Explicit {
					return nil, ReceiptOptions{}, &jsonRefusalError{
						code:   10,
						reason: reasonBadArgument,
						err:    fmt.Errorf("%s may be specified only once", key),
					}
				}
				val, verr := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if verr != nil {
					return nil, ReceiptOptions{}, &jsonRefusalError{
						code:   10,
						reason: reasonBadArgument,
						err:    fmt.Errorf("%s requires a file path", key),
					}
				}
				val = strings.TrimSpace(val)
				if val == "" {
					return nil, ReceiptOptions{}, &jsonRefusalError{
						code:   10,
						reason: reasonBadArgument,
						err:    fmt.Errorf("%s requires a file path", key),
					}
				}
				if fdsecCredentialToken(val) {
					return nil, ReceiptOptions{}, &jsonRefusalError{
						code:   10,
						reason: reasonBadArgument,
						err:    fmt.Errorf("%s requires a file path, not a credential token", key),
					}
				}
				opts.Path = val
				opts.Explicit = true
				continue
			}
		}
		filtered = append(filtered, arg)
	}
	return filtered, opts, nil
}

func isReceiptRedactionSafeFlag(lowerTok string) bool {
	key, _, _ := splitFlagToken(lowerTok)
	return key == "--receipt" || key == "-receipt"
}

func isReceiptValueFlag(lowerTok string) bool {
	return lowerTok == "--receipt" || lowerTok == "-receipt"
}

// validateReceiptPath normalizes the caller-named receipt path and refuses
// directories or reparse points before any operation mutates user data.
func validateReceiptPath(rawPath string) (string, error) {
	rawPath = strings.TrimSpace(rawPath)
	if rawPath == "" {
		return "", &jsonRefusalError{
			code:   10,
			reason: reasonBadArgument,
			err:    fmt.Errorf("--receipt requires a file path"),
		}
	}
	cleaned := filepath.Clean(rawPath)
	if abs, err := filepath.Abs(cleaned); err == nil {
		cleaned = abs
	}
	if info, err := os.Lstat(cleaned); err == nil {
		if info.IsDir() {
			return "", &jsonRefusalError{
				code:   10,
				reason: reasonBadArgument,
				err:    fmt.Errorf("receipt output path %q is a directory", rawPath),
			}
		}
		if hasReparsePoint(cleaned) {
			return "", &jsonRefusalError{
				code:   10,
				reason: reasonBadArgument,
				err:    fmt.Errorf("receipt output path %q is a reparse point and is refused", rawPath),
			}
		}
	}
	return cleaned, nil
}

// ProofReceipt is the top-level tamper-evident proof receipt written by
// `--receipt <path>` and verified by `filedo receipt verify <path>`.
type ProofReceipt struct {
	SchemaVersion int                   `json:"schemaVersion"`
	Type          string                `json:"type"`
	Payload       ProofReceiptPayload   `json:"payload"`
	Integrity     ProofReceiptIntegrity `json:"integrity"`
}

// ProofReceiptIntegrity holds the SHA-256 seal over the canonical envelope
// (`schemaVersion`, `type`, `payload`).
type ProofReceiptIntegrity struct {
	Algorithm        string `json:"algorithm"`
	Canonicalization string `json:"canonicalization"`
	Digest           string `json:"digest"`
}

// ProofReceiptPayload carries the complete operation attestation.
type ProofReceiptPayload struct {
	FiledoVersion string                 `json:"filedoVersion"`
	Command       string                 `json:"command"`
	Args          []string               `json:"args,omitempty"`
	CommandLine   string                 `json:"commandLine,omitempty"`
	StartedAt     string                 `json:"startedAt"`
	FinishedAt    string                 `json:"finishedAt"`
	ElapsedMs     int64                  `json:"elapsedMs"`
	Status        string                 `json:"status"`
	Verdict       string                 `json:"verdict"`
	ExitCode      int                    `json:"exitCode"`
	Reason        string                 `json:"reason,omitempty"`
	Message       string                 `json:"message,omitempty"`
	Counts        map[string]interface{} `json:"counts,omitempty"`
	Artifacts     map[string]string      `json:"artifacts,omitempty"`
	Undo          *outcomeUndo           `json:"undo,omitempty"`
	Items         []ProofReceiptItem     `json:"items,omitempty"`
	Steps         []ProofReceiptStep     `json:"steps,omitempty"`
}

// ProofReceiptItem records one per-file outcome inside a proof receipt.
// SizeBytes is a pointer so 0-byte files serialize `"sizeBytes": 0` explicitly.
type ProofReceiptItem struct {
	Action    string `json:"action"`
	Path      string `json:"path,omitempty"`
	Source    string `json:"source,omitempty"`
	SizeBytes *int64 `json:"sizeBytes,omitempty"`
	SHA256    string `json:"sha256,omitempty"`
	Deleted   bool   `json:"deleted,omitempty"`
	Verified  bool   `json:"verified,omitempty"`
	Status    string `json:"status,omitempty"`
	Reason    string `json:"reason,omitempty"`
}

// ProofReceiptStep records one step summary inside a batch proof receipt.
type ProofReceiptStep struct {
	Step      int                    `json:"step"`
	Command   string                 `json:"command"`
	Verb      string                 `json:"verb,omitempty"`
	Status    string                 `json:"status"`
	Verdict   string                 `json:"verdict"`
	ExitCode  int                    `json:"exitCode"`
	Reason    string                 `json:"reason,omitempty"`
	ElapsedMs int64                  `json:"elapsedMs"`
	Counts    map[string]interface{} `json:"counts,omitempty"`
	Undo      *outcomeUndo           `json:"undo,omitempty"`
}

type proofReceiptSignedEnvelope struct {
	SchemaVersion int                 `json:"schemaVersion"`
	Type          string              `json:"type"`
	Payload       ProofReceiptPayload `json:"payload"`
}

// canonicalizeJSONBytes decodes a JSON document using json.Number (preserving
// exact numeric precision) and re-emits compact deterministic UTF-8 JSON with
// lexicographically sorted object keys and unescaped HTML characters.
func canonicalizeJSONBytes(raw []byte) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var val interface{}
	if err := dec.Decode(&val); err != nil {
		return nil, err
	}
	var extra interface{}
	if err := dec.Decode(&extra); err != io.EOF {
		if err == nil {
			return nil, fmt.Errorf("unexpected trailing JSON content")
		}
		return nil, err
	}
	var buf bytes.Buffer
	if err := writeCanonicalJSONValue(&buf, val); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func writeCanonicalJSONValue(buf *bytes.Buffer, v interface{}) error {
	switch x := v.(type) {
	case nil:
		buf.WriteString("null")
	case bool:
		if x {
			buf.WriteString("true")
		} else {
			buf.WriteString("false")
		}
	case json.Number:
		buf.WriteString(x.String())
	case string:
		if err := writeCanonicalJSONString(buf, x); err != nil {
			return err
		}
	case []interface{}:
		buf.WriteByte('[')
		for i, elem := range x {
			if i > 0 {
				buf.WriteByte(',')
			}
			if err := writeCanonicalJSONValue(buf, elem); err != nil {
				return err
			}
		}
		buf.WriteByte(']')
	case map[string]interface{}:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		buf.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				buf.WriteByte(',')
			}
			if err := writeCanonicalJSONString(buf, k); err != nil {
				return err
			}
			buf.WriteByte(':')
			if err := writeCanonicalJSONValue(buf, x[k]); err != nil {
				return err
			}
		}
		buf.WriteByte('}')
	default:
		return fmt.Errorf("unsupported canonical JSON value type %T", v)
	}
	return nil
}

func writeCanonicalJSONString(buf *bytes.Buffer, s string) error {
	var tmp bytes.Buffer
	enc := json.NewEncoder(&tmp)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(s); err != nil {
		return err
	}
	b := tmp.Bytes()
	if len(b) > 0 && b[len(b)-1] == '\n' {
		b = b[:len(b)-1]
	}
	buf.Write(b)
	return nil
}

// canonicalDigestFromRawEnvelope computes the canonical SHA-256 digest over
// the raw JSON tokens of schemaVersion, type, and payload. Hashing the raw AST
// guarantees that any injected or altered field anywhere in the envelope is
// caught as tampering rather than silently dropped by struct decoding.
func canonicalDigestFromRawEnvelope(rawSchema, rawType, rawPayload json.RawMessage) (string, error) {
	var assembled bytes.Buffer
	assembled.WriteString(`{"payload":`)
	assembled.Write(rawPayload)
	assembled.WriteString(`,"schemaVersion":`)
	assembled.Write(rawSchema)
	assembled.WriteString(`,"type":`)
	assembled.Write(rawType)
	assembled.WriteByte('}')
	canon, err := canonicalizeJSONBytes(assembled.Bytes())
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(canon)
	return hex.EncodeToString(sum[:]), nil
}

// sealProofReceipt wraps payload in a ProofReceipt with its SHA-256 seal.
func sealProofReceipt(payload ProofReceiptPayload) (ProofReceipt, error) {
	env := proofReceiptSignedEnvelope{
		SchemaVersion: ProofReceiptSchemaVersion,
		Type:          ProofReceiptType,
		Payload:       payload,
	}
	var envBuf bytes.Buffer
	enc := json.NewEncoder(&envBuf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(env); err != nil {
		return ProofReceipt{}, fmt.Errorf("cannot encode receipt payload: %w", err)
	}
	canon, err := canonicalizeJSONBytes(envBuf.Bytes())
	if err != nil {
		return ProofReceipt{}, fmt.Errorf("cannot canonicalize receipt payload: %w", err)
	}
	sum := sha256.Sum256(canon)
	return ProofReceipt{
		SchemaVersion: ProofReceiptSchemaVersion,
		Type:          ProofReceiptType,
		Payload:       payload,
		Integrity: ProofReceiptIntegrity{
			Algorithm:        ProofReceiptAlgorithm,
			Canonicalization: ProofReceiptCanonicalization,
			Digest:           hex.EncodeToString(sum[:]),
		},
	}, nil
}

// writeProofReceipt seals payload and writes the UTF-8 JSON receipt atomically
// to the caller-named path.
func writeProofReceipt(rawPath string, payload ProofReceiptPayload) (string, error) {
	cleaned, err := validateReceiptPath(rawPath)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(cleaned), 0o755); err != nil {
		return "", fmt.Errorf("cannot create receipt directory for %q: %w", cleaned, err)
	}
	rcpt, err := sealProofReceipt(payload)
	if err != nil {
		return "", err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(rcpt); err != nil {
		return "", fmt.Errorf("cannot encode proof receipt: %w", err)
	}
	pf, err := createPartial(cleaned)
	if err != nil {
		return "", fmt.Errorf("cannot create receipt file %q: %w", cleaned, err)
	}
	defer pf.Abort()
	if _, err := writeAllBytes(pf, buf.Bytes()); err != nil {
		return "", fmt.Errorf("cannot write receipt file %q: %w", cleaned, err)
	}
	if err := pf.Commit(time.Time{}, true); err != nil {
		return "", fmt.Errorf("cannot finalize receipt file %q: %w", cleaned, err)
	}
	return cleaned, nil
}

// redactReceiptArgs returns command arguments screened by FileDO's credential
// redactor and with any `secure rename` hidden target paths replaced by their
// parent directory so receipts never link anonymous blobs to original names.
func redactReceiptArgs(rawArgs []string, hiddenTargets []string) []string {
	if len(rawArgs) == 0 {
		return nil
	}
	redacted := redactCredentialArgs(rawArgs)
	if len(hiddenTargets) == 0 {
		for i, a := range redacted {
			redacted[i] = redactCredentialText(a)
		}
		return redacted
	}
	type hiddenEntry struct {
		raw string
		abs string
		dir string
	}
	hidden := make([]hiddenEntry, 0, len(hiddenTargets))
	for _, h := range hiddenTargets {
		if strings.TrimSpace(h) == "" {
			continue
		}
		dir := filepath.Dir(h)
		abs := ""
		if a, err := filepath.Abs(h); err == nil {
			abs = a
			dir = filepath.Dir(a)
		}
		hidden = append(hidden, hiddenEntry{raw: h, abs: abs, dir: dir})
	}
	for i, a := range redacted {
		replaced := false
		for _, h := range hidden {
			if a == h.raw {
				redacted[i] = h.dir
				replaced = true
				break
			}
			if h.abs != "" {
				if aa, err := filepath.Abs(a); err == nil && strings.EqualFold(aa, h.abs) {
					redacted[i] = h.dir
					replaced = true
					break
				}
			}
		}
		if !replaced {
			redacted[i] = redactCredentialText(a)
		}
	}
	return redacted
}

func receiptAbsPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	cleaned := filepath.Clean(p)
	if abs, err := filepath.Abs(cleaned); err == nil {
		return abs
	}
	return cleaned
}

func cloneReceiptItem(it ProofReceiptItem) ProofReceiptItem {
	cp := it
	if it.SizeBytes != nil {
		v := *it.SizeBytes
		cp.SizeBytes = &v
	}
	return cp
}

// recordReceiptFile records one output/transferred file item with its size and
// SHA-256 digest when `--receipt` is active. Zero-cost no-op otherwise.
func recordReceiptFile(action, src, dst string, sizeBytes int64, shaHex string, verified bool) {
	if !isReceiptEnabled() {
		return
	}
	item := ProofReceiptItem{
		Action:   action,
		Path:     receiptAbsPath(dst),
		Source:   receiptAbsPath(src),
		SHA256:   strings.ToLower(strings.TrimSpace(shaHex)),
		Verified: verified,
		Status:   "ok",
	}
	if sizeBytes >= 0 {
		sz := sizeBytes
		item.SizeBytes = &sz
	}
	runReceiptItem(item)
}

// recordReceiptFileFromDisk computes the on-disk SHA-256 digest of dst and
// records it in the active proof receipt. Zero-cost no-op without `--receipt`.
func recordReceiptFileFromDisk(action, src, dst string, verified bool) {
	if !isReceiptEnabled() || strings.TrimSpace(dst) == "" {
		return
	}
	sum, sz, err := hashFileBufferedSHA256(context.Background(), dst)
	if err == nil {
		recordReceiptFile(action, src, dst, sz, hex.EncodeToString(sum[:]), verified)
		return
	}
	if fi, serr := os.Lstat(dst); serr == nil && fi.Mode().IsRegular() {
		recordReceiptFile(action, src, dst, fi.Size(), "", verified)
	}
}

// recordReceiptTreeFromDisk walks root in deterministic path order and hashes
// every regular file into the active proof receipt. Zero-cost no-op otherwise.
func recordReceiptTreeFromDisk(action, root string, verified bool) {
	if !isReceiptEnabled() || strings.TrimSpace(root) == "" {
		return
	}
	var files []string
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if hasReparsePoint(p) && p != root {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 || hasReparsePoint(p) {
			return nil
		}
		if d.Type().IsRegular() {
			files = append(files, p)
		}
		return nil
	})
	sort.Strings(files)
	for _, p := range files {
		if runStopRequested() {
			break
		}
		recordReceiptFileFromDisk(action, "", p, verified)
	}
}

// recordReceiptDeleted records a deleted or wiped entry in the active proof
// receipt. Deleted items are skipped by `receipt verify --check-files`.
func recordReceiptDeleted(action, path string, sizeBytes int64) {
	if !isReceiptEnabled() {
		return
	}
	recordReceiptDeletedWithHash(action, path, sizeBytes, "")
}

// recordReceiptDeletedWithHash records a deleted or wiped entry along with its
// pre-deletion SHA-256 digest (when computed before overwrite/removal).
func recordReceiptDeletedWithHash(action, path string, sizeBytes int64, shaHex string) {
	if !isReceiptEnabled() {
		return
	}
	item := ProofReceiptItem{
		Action:  action,
		Path:    receiptAbsPath(path),
		SHA256:  strings.ToLower(strings.TrimSpace(shaHex)),
		Deleted: true,
		Status:  "ok",
	}
	if sizeBytes >= 0 {
		sz := sizeBytes
		item.SizeBytes = &sz
	}
	runReceiptItem(item)
}

// recordReceiptSecuredContainer hashes the written `.fd-sec` container for the
// active proof receipt while respecting FDSEC secrecy rules: sealed internal
// names are never recorded, and when hidden is true (`secure rename`), both
// Path and Source are omitted so no mapping exists between original and blob.
func recordReceiptSecuredContainer(dstPath string, sizeBytes int64, hidden bool) {
	if !isReceiptEnabled() {
		return
	}
	shaHex := ""
	sz := sizeBytes
	if sum, hsz, err := hashFileBufferedSHA256(context.Background(), dstPath); err == nil {
		shaHex = hex.EncodeToString(sum[:])
		sz = hsz
	}
	item := ProofReceiptItem{
		Action:   "secured",
		SHA256:   shaHex,
		Verified: true,
		Status:   "ok",
	}
	if sz >= 0 {
		s := sz
		item.SizeBytes = &s
	}
	if !hidden {
		item.Path = receiptAbsPath(dstPath)
	}
	runReceiptItem(item)
}

// buildReceiptPayload assembles a ProofReceiptPayload from a finished run's
// outcome snapshot.
func buildReceiptPayload(
	command string,
	rawArgs []string,
	hiddenTargets []string,
	startedAt, finishedAt time.Time,
	elapsedMs int64,
	v Verdict,
	exitCode int,
	defectReason, failureReason, failureMsg string,
	numbers map[string]interface{},
	historyArtifacts map[string]string,
	undo *outcomeUndo,
	items []ProofReceiptItem,
	batchSteps []batchStepResult,
) ProofReceiptPayload {
	if strings.TrimSpace(command) == "" {
		command = "unknown"
	}
	if elapsedMs < 0 {
		elapsedMs = 0
	}
	status, reason := machineStatusAndReason(v, exitCode, defectReason, failureReason, false)
	safeArgs := redactReceiptArgs(rawArgs, hiddenTargets)
	payload := ProofReceiptPayload{
		FiledoVersion: version,
		Command:       command,
		Args:          safeArgs,
		CommandLine:   strings.Join(safeArgs, " "),
		StartedAt:     startedAt.UTC().Format(time.RFC3339Nano),
		FinishedAt:    finishedAt.UTC().Format(time.RFC3339Nano),
		ElapsedMs:     elapsedMs,
		Status:        status,
		Verdict:       string(v),
		ExitCode:      exitCode,
		Reason:        reason,
		Message:       redactCredentialText(strings.TrimSpace(failureMsg)),
	}
	if len(numbers) > 0 {
		if safe, ok := jsonSafe(numbers).(map[string]interface{}); ok && len(safe) > 0 {
			payload.Counts = safe
		}
	}
	if len(historyArtifacts) > 0 {
		arts := make(map[string]string, len(historyArtifacts))
		for k, val := range historyArtifacts {
			if k != "" && val != "" {
				arts[k] = redactCredentialText(val)
			}
		}
		if len(arts) > 0 {
			payload.Artifacts = arts
		}
	}
	if undo != nil {
		u := *undo
		payload.Undo = &u
	}
	if len(items) > 0 {
		cp := make([]ProofReceiptItem, len(items))
		for i, it := range items {
			cp[i] = cloneReceiptItem(it)
		}
		payload.Items = cp
	}
	if len(batchSteps) > 0 {
		st := make([]ProofReceiptStep, 0, len(batchSteps))
		for _, s := range batchSteps {
			rs := ProofReceiptStep{
				Step:      s.Step,
				Command:   redactCredentialText(s.Command),
				Verb:      s.Verb,
				Status:    s.Status,
				Verdict:   s.Verdict,
				ExitCode:  s.ExitCode,
				Reason:    s.Reason,
				ElapsedMs: s.ElapsedMs,
				Counts:    s.Numbers,
			}
			if s.Undo != nil {
				u := *s.Undo
				rs.Undo = &u
			}
			st = append(st, rs)
		}
		payload.Steps = st
	}
	return payload
}
