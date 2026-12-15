//go:build windows

package main

// Dedicated proof receipt verifier (`filedo receipt verify`) - FILEDO-0326.
//
// Validates both the receipt's canonical SHA-256 integrity seal (detecting
// tampering or corruption) and, when `--check-files` is passed, confirms that
// all non-deleted recorded output files on disk still match their recorded
// sizes and SHA-256 digests.

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

const (
	reasonReceiptTampered = "receipt-tampered"
	reasonFileMismatch    = "file-mismatch"
)

type receiptVerifyOpts struct {
	path       string
	checkFiles bool
}

type receiptFileMismatch struct {
	Path           string `json:"path"`
	Kind           string `json:"kind"` // "missing", "mismatch"
	Reason         string `json:"reason"`
	ExpectedSize   *int64 `json:"expectedSize,omitempty"`
	ActualSize     *int64 `json:"actualSize,omitempty"`
	ExpectedSHA256 string `json:"expectedSha256,omitempty"`
	ActualSHA256   string `json:"actualSha256,omitempty"`
}

func parseReceiptVerifyArgs(args []string) (receiptVerifyOpts, error) {
	var o receiptVerifyOpts
	endOpts := false
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if !endOpts && tok == "--" {
			endOpts = true
			continue
		}
		if !endOpts {
			low := strings.ToLower(tok)
			if low == "nohist" || low == "no_history" {
				continue
			}
			key, val, hasEq := splitFlagToken(tok)
			switch key {
			case "--check-files", "-check-files":
				b, err := parseBoolFlagValue(key, val, hasEq)
				if err != nil {
					return receiptVerifyOpts{}, err
				}
				o.checkFiles = b
				continue
			}
			if strings.HasPrefix(tok, "-") && o.path != "" {
				return receiptVerifyOpts{}, exitClassf(10, "unknown option %q for receipt verify (supported: --check-files, --json)", tok)
			}
			if strings.HasPrefix(tok, "-") && o.path == "" {
				if _, serr := os.Stat(tok); serr != nil {
					return receiptVerifyOpts{}, exitClassf(10, "unknown option %q for receipt verify (supported: --check-files, --json)", tok)
				}
			}
		}
		if o.path != "" {
			return receiptVerifyOpts{}, exitClassf(10, "receipt verify accepts exactly one receipt file path, got extra argument %q", tok)
		}
		o.path = tok
	}
	if strings.TrimSpace(o.path) == "" {
		return receiptVerifyOpts{}, exitClassf(10, "receipt verify requires a receipt file path: filedo receipt verify <proof.json> [--check-files]")
	}
	return o, nil
}

func handleReceiptCommand(args []string, hl *HistoryLogger) error {
	fullArgs := append([]string{"receipt"}, args...)
	if aErr := refuseAtomicOnReadOnly("receipt", "verifying a proof receipt is read-only"); aErr != nil {
		beginRun(runJudges, "receipt", "", fullArgs)
		return aErr
	}
	if isDryRun() {
		if dErr := refuseDryRunOnReadOnly("receipt", "verifying a proof receipt is read-only"); dErr != nil {
			beginRun(runJudges, "receipt", "", fullArgs)
			return dErr
		}
	}
	if pErr := refusePlanOutUnsupported("receipt"); pErr != nil {
		beginRun(runJudges, "receipt", "", fullArgs)
		return pErr
	}
	if len(args) == 0 {
		beginRun(runJudges, "receipt", "", fullArgs)
		return exitClassf(10, "receipt requires a subcommand: filedo receipt verify <proof.json> [--check-files]")
	}
	sub := strings.ToLower(strings.TrimSpace(args[0]))
	if sub != "verify" {
		beginRun(runJudges, "receipt", "", fullArgs)
		return exitClassf(10, "unknown receipt subcommand %q (supported: verify)", args[0])
	}
	opts, err := parseReceiptVerifyArgs(args[1:])
	if err != nil {
		beginRun(runJudges, "receipt verify", "", fullArgs)
		return err
	}
	hl.SetCommand("receipt verify", opts.path, "receipt verify")
	beginRun(runJudges, "receipt verify", opts.path, fullArgs)
	restoreModes, rmErr := applyPendingRunModes("receipt verify")
	if rmErr != nil {
		return rmErr
	}
	defer restoreModes()

	ctx := context.Background()
	if globalInterruptHandler != nil {
		ctx = globalInterruptHandler.Context()
	}
	return verifyProofReceiptFile(ctx, opts.path, opts.checkFiles)
}

func verifyProofReceiptFile(ctx context.Context, rawPath string, checkFiles bool) error {
	absPath := receiptAbsPath(rawPath)
	fi, err := os.Stat(rawPath)
	if err != nil {
		if os.IsNotExist(err) {
			return preRunError(fmt.Errorf("receipt file %q does not exist: %w", rawPath, err))
		}
		return preRunError(fmt.Errorf("cannot access receipt file %q: %w", rawPath, err))
	}
	if fi.IsDir() {
		return exitClassf(10, "receipt path %q is a directory, not a file", rawPath)
	}
	raw, err := os.ReadFile(rawPath)
	if err != nil {
		return preRunError(fmt.Errorf("cannot read receipt file %q: %w", rawPath, err))
	}

	runData("receiptPath", absPath)
	runData("checkFiles", checkFiles)

	rawMap, derr := decodeStrictTopLevelMap(raw)
	if derr != nil {
		runData("integrityValid", false)
		return recordedDefect(reasonReceiptTampered, fmt.Sprintf("receipt %s is corrupted or tampered: %v", rawPath, derr), map[string]interface{}{
			"path": absPath,
		})
	}
	for k := range rawMap {
		switch k {
		case "schemaVersion", "type", "payload", "integrity":
		default:
			runData("integrityValid", false)
			return recordedDefect(reasonReceiptTampered, fmt.Sprintf("receipt %s contains unexpected top-level field %q (tampered)", rawPath, k), map[string]interface{}{
				"path": absPath,
			})
		}
	}
	rawSchema, okSchema := rawMap["schemaVersion"]
	rawType, okType := rawMap["type"]
	rawPayload, okPayload := rawMap["payload"]
	rawIntegrity, okIntegrity := rawMap["integrity"]
	if !okSchema || !okType || !okPayload || !okIntegrity {
		runData("integrityValid", false)
		return recordedDefect(reasonReceiptTampered, fmt.Sprintf("receipt %s is missing required envelope fields (corrupted or tampered)", rawPath), map[string]interface{}{
			"path": absPath,
		})
	}

	var integrity ProofReceiptIntegrity
	intDec := json.NewDecoder(bytes.NewReader(rawIntegrity))
	intDec.DisallowUnknownFields()
	if ierr := intDec.Decode(&integrity); ierr != nil {
		runData("integrityValid", false)
		return recordedDefect(reasonReceiptTampered, fmt.Sprintf("receipt %s has invalid integrity block (tampered): %v", rawPath, ierr), map[string]interface{}{
			"path": absPath,
		})
	}
	expectedDigest := strings.ToLower(strings.TrimSpace(integrity.Digest))
	if integrity.Algorithm != ProofReceiptAlgorithm || integrity.Canonicalization != ProofReceiptCanonicalization || len(expectedDigest) != 64 || !isHexString(expectedDigest) {
		runData("integrityValid", false)
		return recordedDefect(reasonReceiptTampered, fmt.Sprintf("receipt %s has invalid integrity metadata (algorithm=%q, canonicalization=%q)", rawPath, integrity.Algorithm, integrity.Canonicalization), map[string]interface{}{
			"path": absPath,
		})
	}

	computedDigest, cerr := canonicalDigestFromRawEnvelope(rawSchema, rawType, rawPayload)
	if cerr != nil {
		runData("integrityValid", false)
		return recordedDefect(reasonReceiptTampered, fmt.Sprintf("receipt %s payload cannot be canonicalized (tampered): %v", rawPath, cerr), map[string]interface{}{
			"path": absPath,
		})
	}
	if computedDigest != expectedDigest {
		runData("integrityValid", false)
		runData("expectedDigest", expectedDigest)
		runData("actualDigest", computedDigest)
		return recordedDefect(reasonReceiptTampered, fmt.Sprintf("receipt %s integrity mismatch (tampered): expected %s, computed %s", rawPath, expectedDigest, computedDigest), map[string]interface{}{
			"path":           absPath,
			"expectedDigest": expectedDigest,
			"actualDigest":   computedDigest,
		})
	}

	var rcpt ProofReceipt
	rcptDec := json.NewDecoder(bytes.NewReader(raw))
	rcptDec.DisallowUnknownFields()
	if rerr := rcptDec.Decode(&rcpt); rerr != nil {
		runData("integrityValid", false)
		return recordedDefect(reasonReceiptTampered, fmt.Sprintf("receipt %s failed structural validation: %v", rawPath, rerr), map[string]interface{}{
			"path": absPath,
		})
	}
	if rcpt.Type != ProofReceiptType {
		runData("integrityValid", false)
		return recordedDefect(reasonReceiptTampered, fmt.Sprintf("receipt %s has unexpected type %q", rawPath, rcpt.Type), map[string]interface{}{
			"path": absPath,
		})
	}
	if rcpt.SchemaVersion != ProofReceiptSchemaVersion {
		return exitClassf(10, "receipt %s uses unsupported schema version %d", rawPath, rcpt.SchemaVersion)
	}

	runData("integrityValid", true)
	runData("receiptDigest", computedDigest)
	runData("receiptCommand", rcpt.Payload.Command)
	runData("receiptVerdict", rcpt.Payload.Verdict)
	runData("receiptExitCode", rcpt.Payload.ExitCode)
	runData("receiptFiledoVersion", rcpt.Payload.FiledoVersion)
	runData("receiptStartedAt", rcpt.Payload.StartedAt)
	runData("receiptFinishedAt", rcpt.Payload.FinishedAt)
	runNumber("totalItems", len(rcpt.Payload.Items))

	if !checkFiles {
		fmt.Printf("OK: receipt integrity verified (%s, command=%s, verdict=%s, exit=%d, items=%d, sha256=%s)\n",
			absPath, rcpt.Payload.Command, rcpt.Payload.Verdict, rcpt.Payload.ExitCode, len(rcpt.Payload.Items), computedDigest[:16])
		return nil
	}

	var (
		checked        int
		matched        int
		mismatched     int
		missing        int
		skippedDeleted int
		skippedHidden  int
		skippedNonOk   int
		ioErrs         int
		causes         causeKeeper
		mismatches     []receiptFileMismatch
	)

	for _, it := range rcpt.Payload.Items {
		if runStopRequested() || ctx.Err() != nil {
			return nil
		}
		if it.Deleted {
			skippedDeleted++
			continue
		}
		if it.Status != "" && it.Status != "ok" {
			skippedNonOk++
			continue
		}
		if strings.TrimSpace(it.Path) == "" {
			skippedHidden++
			continue
		}
		checked++

		st, serr := os.Lstat(it.Path)
		if serr != nil {
			if os.IsNotExist(serr) {
				missing++
				msg := "recorded output file is missing on disk"
				runItem("missing", it.Path, msg)
				mismatches = append(mismatches, receiptFileMismatch{
					Path:           it.Path,
					Kind:           "missing",
					Reason:         msg,
					ExpectedSize:   it.SizeBytes,
					ExpectedSHA256: it.SHA256,
				})
				continue
			}
			ioErrs++
			causes.keep(serr)
			runItem("failed", it.Path, serr.Error())
			continue
		}
		if st.IsDir() {
			mismatched++
			msg := "expected regular file, found directory"
			runItem("mismatch", it.Path, msg)
			mismatches = append(mismatches, receiptFileMismatch{
				Path:           it.Path,
				Kind:           "mismatch",
				Reason:         msg,
				ExpectedSize:   it.SizeBytes,
				ExpectedSHA256: it.SHA256,
			})
			continue
		}

		actualSz := st.Size()
		if it.SizeBytes != nil && actualSz != *it.SizeBytes {
			mismatched++
			msg := fmt.Sprintf("size mismatch: expected %d bytes, got %d bytes", *it.SizeBytes, actualSz)
			runItem("mismatch", it.Path, msg)
			mismatches = append(mismatches, receiptFileMismatch{
				Path:           it.Path,
				Kind:           "mismatch",
				Reason:         msg,
				ExpectedSize:   it.SizeBytes,
				ActualSize:     &actualSz,
				ExpectedSHA256: it.SHA256,
			})
			continue
		}

		if it.SHA256 != "" {
			sum, _, herr := hashFileBufferedSHA256(ctx, it.Path)
			if herr != nil {
				if errors.Is(herr, context.Canceled) || runStopRequested() {
					return nil
				}
				ioErrs++
				causes.keep(herr)
				runItem("failed", it.Path, herr.Error())
				continue
			}
			actualHex := hex.EncodeToString(sum[:])
			if !strings.EqualFold(actualHex, it.SHA256) {
				mismatched++
				msg := fmt.Sprintf("sha256 mismatch: expected %s, got %s", strings.ToLower(it.SHA256), actualHex)
				runItem("mismatch", it.Path, msg)
				mismatches = append(mismatches, receiptFileMismatch{
					Path:           it.Path,
					Kind:           "mismatch",
					Reason:         msg,
					ExpectedSize:   it.SizeBytes,
					ActualSize:     &actualSz,
					ExpectedSHA256: strings.ToLower(it.SHA256),
					ActualSHA256:   actualHex,
				})
				continue
			}
		}

		matched++
	}

	runNumber("checkedFiles", checked)
	runNumber("matchedFiles", matched)
	runNumber("mismatchedFiles", mismatched)
	runNumber("missingFiles", missing)
	runNumber("skippedDeleted", skippedDeleted)
	if skippedHidden > 0 {
		runNumber("skippedHidden", skippedHidden)
	}
	if skippedNonOk > 0 {
		runNumber("skippedNonOk", skippedNonOk)
	}
	if len(mismatches) > 0 {
		runData("mismatches", mismatches)
	}

	if mismatched > 0 || missing > 0 {
		return recordedDefect(reasonFileMismatch, fmt.Sprintf("receipt file check failed: %d mismatched, %d missing out of %d checked file(s)", mismatched, missing, checked), map[string]interface{}{
			"path":            absPath,
			"checkedFiles":    checked,
			"matchedFiles":    matched,
			"mismatchedFiles": mismatched,
			"missingFiles":    missing,
		})
	}
	if ioErrs > 0 {
		return causes.classify(fmt.Errorf("could not verify %d file(s) from receipt %s", ioErrs, rawPath))
	}

	fmt.Printf("OK: receipt integrity and %d/%d output file(s) verified (%s, sha256=%s)\n",
		matched, checked, absPath, computedDigest[:16])
	return nil
}

func decodeStrictTopLevelMap(raw []byte) (map[string]json.RawMessage, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	var m map[string]json.RawMessage
	if err := dec.Decode(&m); err != nil {
		return nil, err
	}
	if m == nil {
		return nil, fmt.Errorf("expected JSON object")
	}
	var extra interface{}
	if err := dec.Decode(&extra); err != io.EOF {
		if err == nil {
			return nil, fmt.Errorf("unexpected trailing JSON content")
		}
		return nil, err
	}
	return m, nil
}
