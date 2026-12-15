//go:build windows

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReceipt_ExtractFlagsAndValidation(t *testing.T) {
	filtered, opts, err := extractReceiptFlags([]string{"copy", "a", "b", "--receipt", "proof.json"})
	if err != nil {
		t.Fatalf("extractReceiptFlags unexpected error: %v", err)
	}
	if !opts.Explicit || opts.Path != "proof.json" {
		t.Fatalf("got opts=%+v, want Explicit=true Path=proof.json", opts)
	}
	if strings.Join(filtered, " ") != "copy a b" {
		t.Fatalf("filtered=%v, want [copy a b]", filtered)
	}

	filtered, opts, err = extractReceiptFlags([]string{"--receipt=out/r.json", "backup", "src"})
	if err != nil {
		t.Fatalf("extractReceiptFlags inline unexpected error: %v", err)
	}
	if !opts.Explicit || opts.Path != "out/r.json" {
		t.Fatalf("got opts=%+v, want Explicit=true Path=out/r.json", opts)
	}
	if strings.Join(filtered, " ") != "backup src" {
		t.Fatalf("filtered=%v, want [backup src]", filtered)
	}

	// Stop parsing after `--`.
	filtered, opts, err = extractReceiptFlags([]string{"list", "--", "--receipt", "not-a-flag"})
	if err != nil {
		t.Fatalf("unexpected error after --: %v", err)
	}
	if opts.Explicit || opts.Path != "" {
		t.Fatalf("expected no receipt after --, got %+v", opts)
	}
	if len(filtered) != 4 {
		t.Fatalf("filtered=%v, want 4 tokens", filtered)
	}

	// Refusal cases: duplicate, missing value, empty value, credential token.
	for _, bad := range [][]string{
		{"copy", "a", "b", "--receipt"},
		{"copy", "a", "b", "--receipt="},
		{"copy", "a", "b", "--receipt", "p:secret123"},
		{"copy", "a", "b", "--receipt", "a.json", "--receipt", "b.json"},
	} {
		if _, _, err := extractReceiptFlags(bad); err == nil {
			t.Errorf("expected error for %v, got nil", bad)
		}
	}

	// Directory path must be refused before any mutation.
	dir := t.TempDir()
	if _, err := validateReceiptPath(dir); err == nil {
		t.Fatalf("expected validateReceiptPath(%q) to refuse directory", dir)
	}
}

func TestReceipt_RedactionHelpers(t *testing.T) {
	if !isReceiptRedactionSafeFlag("--receipt") || !isReceiptRedactionSafeFlag("--receipt=a.json") || !isReceiptRedactionSafeFlag("-receipt") {
		t.Fatalf("isReceiptRedactionSafeFlag should recognize --receipt spellings")
	}
	if !isReceiptValueFlag("--receipt") || !isReceiptValueFlag("-receipt") || isReceiptValueFlag("--receipt=a.json") {
		t.Fatalf("isReceiptValueFlag mismatch")
	}

	// fdsec line: keep --receipt and its path, redact password.
	secArgs := redactCredentialArgs([]string{"doc.txt", "secure", "p:TopSecret1", "--receipt", "proof.json"})
	joined := strings.Join(secArgs, " ")
	if strings.Contains(joined, "TopSecret1") {
		t.Fatalf("password leaked in fdsec redaction: %q", joined)
	}
	if !strings.Contains(joined, "--receipt proof.json") {
		t.Fatalf("receipt flag/path lost in fdsec redaction: %q", joined)
	}

	// backup line: keep --receipt and its path, redact password.
	bkArgs := redactCredentialArgs([]string{"backup", "src", "sec", "p:BackupSecret2", "--receipt", "bk.json"})
	bkJoined := strings.Join(bkArgs, " ")
	if strings.Contains(bkJoined, "BackupSecret2") {
		t.Fatalf("password leaked in backup redaction: %q", bkJoined)
	}
	if !strings.Contains(bkJoined, "--receipt bk.json") {
		t.Fatalf("receipt flag/path lost in backup redaction: %q", bkJoined)
	}

	// vd line: keep --receipt and its path, redact password.
	vdArgs := redactCredentialArgs([]string{"vd", "new", "vault.fdd", "64M", "p:VdSecret3", "--receipt", "vd.json"})
	vdJoined := strings.Join(vdArgs, " ")
	if strings.Contains(vdJoined, "VdSecret3") {
		t.Fatalf("password leaked in vd redaction: %q", vdJoined)
	}
	if !strings.Contains(vdJoined, "--receipt vd.json") {
		t.Fatalf("receipt flag/path lost in vd redaction: %q", vdJoined)
	}
}

func TestReceipt_CanonicalSealAndTamperDetection(t *testing.T) {
	dir := t.TempDir()
	receiptPath := filepath.Join(dir, "proof.json")
	sz := int64(5)
	payload := ProofReceiptPayload{
		FiledoVersion: "test-ver",
		Command:       "auto-copy",
		Args:          []string{"copy", "a", "b", "--receipt", receiptPath},
		CommandLine:   "copy a b --receipt " + receiptPath,
		StartedAt:     "2026-12-14T19:00:00Z",
		FinishedAt:    "2026-12-14T19:00:01Z",
		ElapsedMs:     1000,
		Status:        "done",
		Verdict:       "Done",
		ExitCode:      0,
		Counts:        map[string]interface{}{"copiedFiles": 1},
		Items: []ProofReceiptItem{
			{
				Action:    "copied",
				Path:      filepath.Join(dir, "out.txt"),
				SizeBytes: &sz,
				SHA256:    strings.Repeat("a", 64),
				Status:    "ok",
			},
		},
	}

	written, err := writeProofReceipt(receiptPath, payload)
	if err != nil {
		t.Fatalf("writeProofReceipt failed: %v", err)
	}
	if written == "" {
		t.Fatalf("expected non-empty written path")
	}

	// Valid receipt passes integrity verification.
	ans, _, code := runJSONDispatch(t, "receipt", "verify", receiptPath, "--json")
	if code != 0 || ans.Verdict != string(VerdictPassed) {
		t.Fatalf("valid receipt verify failed: code=%d ans=%+v", code, ans)
	}

	origBytes, err := os.ReadFile(receiptPath)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}

	// Re-indenting whitespace preserves canonical payload seal.
	var compactBuf bytes.Buffer
	if err := json.Compact(&compactBuf, origBytes); err != nil {
		t.Fatalf("json.Compact: %v", err)
	}
	reindented := filepath.Join(dir, "compact.json")
	if err := os.WriteFile(reindented, compactBuf.Bytes(), 0o644); err != nil {
		t.Fatalf("WriteFile compact: %v", err)
	}
	ans, _, code = runJSONDispatch(t, "receipt", "verify", reindented, "--json")
	if code != 0 || ans.Verdict != string(VerdictPassed) {
		t.Fatalf("whitespace-compacted receipt should still pass: code=%d ans=%+v", code, ans)
	}

	// Tampering cases: every mutation must exit 1 with reason "receipt-tampered".
	tamperCases := []struct {
		name   string
		mutate func([]byte) []byte
	}{
		{
			name: "edit payload elapsedMs",
			mutate: func(b []byte) []byte {
				return bytes.Replace(b, []byte(`"elapsedMs": 1000`), []byte(`"elapsedMs": 1001`), 1)
			},
		},
		{
			name: "edit schemaVersion",
			mutate: func(b []byte) []byte {
				return bytes.Replace(b, []byte(`"schemaVersion": 1`), []byte(`"schemaVersion": 2`), 1)
			},
		},
		{
			name: "edit integrity digest byte",
			mutate: func(b []byte) []byte {
				var r ProofReceipt
				_ = json.Unmarshal(b, &r)
				bad := "0" + r.Integrity.Digest[1:]
				if bad == r.Integrity.Digest {
					bad = "1" + r.Integrity.Digest[1:]
				}
				return bytes.Replace(b, []byte(r.Integrity.Digest), []byte(bad), 1)
			},
		},
		{
			name: "inject extra key in payload",
			mutate: func(b []byte) []byte {
				return bytes.Replace(b, []byte(`"exitCode": 0`), []byte(`"exitCode": 0, "injected": true`), 1)
			},
		},
		{
			name: "inject extra top-level key",
			mutate: func(b []byte) []byte {
				return bytes.Replace(b, []byte(`"schemaVersion": 1,`), []byte(`"schemaVersion": 1, "extra": 1,`), 1)
			},
		},
		{
			name: "broken JSON syntax",
			mutate: func(b []byte) []byte {
				return append(append([]byte{}, b[:len(b)-3]...), []byte("!!!")...)
			},
		},
		{
			name: "trailing garbage",
			mutate: func(b []byte) []byte {
				return append(append([]byte{}, b...), []byte("\n{}")...)
			},
		},
	}

	for _, tc := range tamperCases {
		t.Run(tc.name, func(t *testing.T) {
			mutated := tc.mutate(origBytes)
			if bytes.Equal(mutated, origBytes) {
				t.Fatalf("test mutation %q produced identical bytes", tc.name)
			}
			p := filepath.Join(dir, "tampered.json")
			if err := os.WriteFile(p, mutated, 0o644); err != nil {
				t.Fatalf("WriteFile: %v", err)
			}
			ans, _, code := runJSONDispatch(t, "receipt", "verify", p, "--json")
			if code != 1 || ans.Status != "defect" || ans.Reason != reasonReceiptTampered {
				t.Fatalf("%s: expected exit 1 defect/%s, got code=%d status=%q reason=%q msg=%q",
					tc.name, reasonReceiptTampered, code, ans.Status, ans.Reason, ans.Message)
			}
		})
	}
}

func TestReceipt_CopyAndVerifyEndToEnd(t *testing.T) {
	t.Setenv("FILEDO_STATE_DIR", t.TempDir())
	root := t.TempDir()
	srcDir := filepath.Join(root, "src")
	dstDir := filepath.Join(root, "dst")
	receiptPath := filepath.Join(root, "proof.json")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	payloadBytes := []byte("hello verifiable receipt world\n")
	if err := os.WriteFile(filepath.Join(srcDir, "hello.txt"), payloadBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "empty.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}

	ans, _, code := runJSONDispatch(t, "copy", srcDir, dstDir, "--receipt", receiptPath, "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("copy with --receipt failed: code=%d ans=%+v", code, ans)
	}
	if ans.Artifacts["receipt"] == "" {
		t.Fatalf("expected artifacts.receipt in JSON output, got %+v", ans.Artifacts)
	}
	if _, err := os.Stat(receiptPath); err != nil {
		t.Fatalf("receipt file was not written at %q: %v", receiptPath, err)
	}

	raw, err := os.ReadFile(receiptPath)
	if err != nil {
		t.Fatal(err)
	}
	var rcpt ProofReceipt
	if err := json.Unmarshal(raw, &rcpt); err != nil {
		t.Fatalf("receipt JSON unmarshal failed: %v", err)
	}
	if rcpt.Payload.FiledoVersion == "" || rcpt.Payload.StartedAt == "" || rcpt.Payload.FinishedAt == "" {
		t.Fatalf("missing version or timestamps in receipt payload: %+v", rcpt.Payload)
	}
	if len(rcpt.Payload.Items) != 2 {
		t.Fatalf("expected 2 copied items in receipt, got %d: %+v", len(rcpt.Payload.Items), rcpt.Payload.Items)
	}
	wantHelloSum := sha256.Sum256(payloadBytes)
	wantHelloHex := hex.EncodeToString(wantHelloSum[:])
	wantEmptySum := sha256.Sum256(nil)
	wantEmptyHex := hex.EncodeToString(wantEmptySum[:])
	foundHello, foundEmpty := false, false
	for _, it := range rcpt.Payload.Items {
		if strings.EqualFold(filepath.Base(it.Path), "hello.txt") {
			foundHello = true
			if it.SHA256 != wantHelloHex || it.SizeBytes == nil || *it.SizeBytes != int64(len(payloadBytes)) {
				t.Errorf("hello.txt item mismatch: %+v", it)
			}
		}
		if strings.EqualFold(filepath.Base(it.Path), "empty.txt") {
			foundEmpty = true
			if it.SHA256 != wantEmptyHex || it.SizeBytes == nil || *it.SizeBytes != 0 {
				t.Errorf("empty.txt item mismatch (0-byte size must be recorded): %+v", it)
			}
		}
	}
	if !foundHello || !foundEmpty {
		t.Fatalf("expected both hello.txt and empty.txt in receipt items: %+v", rcpt.Payload.Items)
	}

	// Verify receipt + on-disk files: must pass exit 0.
	vAns, _, vCode := runJSONDispatch(t, "receipt", "verify", receiptPath, "--check-files", "--json")
	if vCode != 0 || vAns.Verdict != string(VerdictPassed) {
		t.Fatalf("receipt verify --check-files failed: code=%d ans=%+v", vCode, vAns)
	}

	// Edit one byte in copied file -> must fail with file-mismatch (exit 1).
	copiedHello := filepath.Join(dstDir, "hello.txt")
	corrupted := append([]byte{}, payloadBytes...)
	corrupted[0] ^= 0x01
	if err := os.WriteFile(copiedHello, corrupted, 0o644); err != nil {
		t.Fatal(err)
	}
	vAns, _, vCode = runJSONDispatch(t, "receipt", "verify", receiptPath, "--check-files", "--json")
	if vCode != 1 || vAns.Status != "defect" || vAns.Reason != reasonFileMismatch {
		t.Fatalf("expected exit 1 file-mismatch after editing copied file, got code=%d ans=%+v", vCode, vAns)
	}

	// Remove copied file -> must fail with file-mismatch and missingFiles=1.
	if err := os.Remove(copiedHello); err != nil {
		t.Fatal(err)
	}
	vAns, _, vCode = runJSONDispatch(t, "receipt", "verify", receiptPath, "--check-files", "--json")
	if vCode != 1 || vAns.Status != "defect" || vAns.Reason != reasonFileMismatch {
		t.Fatalf("expected exit 1 file-mismatch after deleting copied file, got code=%d ans=%+v", vCode, vAns)
	}

	// Restore copied file and edit one byte in receipt -> must fail with receipt-tampered.
	if err := os.WriteFile(copiedHello, payloadBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	tampered := bytes.Replace(raw, []byte(wantHelloHex), []byte("0"+wantHelloHex[1:]), 1)
	if err := os.WriteFile(receiptPath, tampered, 0o644); err != nil {
		t.Fatal(err)
	}
	vAns, _, vCode = runJSONDispatch(t, "receipt", "verify", receiptPath, "--check-files", "--json")
	if vCode != 1 || vAns.Status != "defect" || vAns.Reason != reasonReceiptTampered {
		t.Fatalf("expected exit 1 receipt-tampered after editing receipt, got code=%d ans=%+v", vCode, vAns)
	}
}

func TestReceipt_BackupAndRestoreEndToEnd(t *testing.T) {
	t.Setenv("FILEDO_STATE_DIR", t.TempDir())
	root := t.TempDir()
	srcDir := filepath.Join(root, "data")
	archivePath := filepath.Join(root, "data.zip")
	restoreDir := filepath.Join(root, "restored")
	bkReceipt := filepath.Join(root, "backup-proof.json")
	rsReceipt := filepath.Join(root, "restore-proof.json")

	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "a.txt"), []byte("alpha"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "b.txt"), []byte("bravo"), 0o644); err != nil {
		t.Fatal(err)
	}

	ans, _, code := runJSONDispatch(t, "backup", srcDir, "to", archivePath, "--receipt", bkReceipt, "--json")
	if code != 0 || ans.Artifacts["receipt"] == "" {
		t.Fatalf("backup with --receipt failed: code=%d ans=%+v", code, ans)
	}
	vAns, _, vCode := runJSONDispatch(t, "receipt", "verify", bkReceipt, "--check-files", "--json")
	if vCode != 0 || vAns.Verdict != string(VerdictPassed) {
		t.Fatalf("backup receipt verify failed: code=%d ans=%+v", vCode, vAns)
	}

	ans, _, code = runJSONDispatch(t, "restore", archivePath, "to", restoreDir, "--receipt", rsReceipt, "--json")
	if code != 0 || ans.Artifacts["receipt"] == "" {
		t.Fatalf("restore with --receipt failed: code=%d ans=%+v", code, ans)
	}
	vAns, _, vCode = runJSONDispatch(t, "receipt", "verify", rsReceipt, "--check-files", "--json")
	if vCode != 0 || vAns.Verdict != string(VerdictPassed) {
		t.Fatalf("restore receipt verify failed: code=%d ans=%+v", vCode, vAns)
	}
}

func TestReceipt_DeleteUndoAndWipeEndToEnd(t *testing.T) {
	t.Setenv("FILEDO_STATE_DIR", t.TempDir())
	newFakeRecycleBackend(t)

	root := t.TempDir()
	delFile := filepath.Join(root, "to-delete.txt")
	wipeFile := filepath.Join(root, "to-wipe.txt")
	delReceipt := filepath.Join(root, "delete-proof.json")
	wipeReceipt := filepath.Join(root, "wipe-proof.json")

	if err := os.WriteFile(delFile, []byte("delete me"), 0o644); err != nil {
		t.Fatal(err)
	}
	wipeContent := []byte("compliance wipe bytes")
	if err := os.WriteFile(wipeFile, wipeContent, 0o644); err != nil {
		t.Fatal(err)
	}

	ans, _, code := runJSONDispatch(t, "delete", delFile, "--yes", "--receipt", delReceipt, "--json")
	if code != 0 || ans.Artifacts["receipt"] == "" {
		t.Fatalf("delete with --receipt failed: code=%d ans=%+v", code, ans)
	}
	raw, err := os.ReadFile(delReceipt)
	if err != nil {
		t.Fatal(err)
	}
	var dRcpt ProofReceipt
	if err := json.Unmarshal(raw, &dRcpt); err != nil {
		t.Fatal(err)
	}
	if dRcpt.Payload.Undo == nil || !dRcpt.Payload.Undo.Available || dRcpt.Payload.Undo.RunID <= 0 {
		t.Fatalf("expected undo runId in delete receipt, got %+v", dRcpt.Payload.Undo)
	}
	if len(dRcpt.Payload.Items) != 1 || !dRcpt.Payload.Items[0].Deleted {
		t.Fatalf("expected 1 deleted item in delete receipt, got %+v", dRcpt.Payload.Items)
	}
	vAns, _, vCode := runJSONDispatch(t, "receipt", "verify", delReceipt, "--check-files", "--json")
	if vCode != 0 || vAns.Verdict != string(VerdictPassed) {
		t.Fatalf("delete receipt verify --check-files failed: code=%d ans=%+v", vCode, vAns)
	}

	ans, _, code = runJSONDispatch(t, "file", wipeFile, "wipe", "--yes", "--receipt", wipeReceipt, "--json")
	if code != 0 || ans.Artifacts["receipt"] == "" {
		t.Fatalf("wipe with --receipt failed: code=%d ans=%+v", code, ans)
	}
	raw, err = os.ReadFile(wipeReceipt)
	if err != nil {
		t.Fatal(err)
	}
	var wRcpt ProofReceipt
	if err := json.Unmarshal(raw, &wRcpt); err != nil {
		t.Fatal(err)
	}
	wantWipeSum := sha256.Sum256(wipeContent)
	if len(wRcpt.Payload.Items) != 1 || !wRcpt.Payload.Items[0].Deleted || wRcpt.Payload.Items[0].SHA256 != hex.EncodeToString(wantWipeSum[:]) {
		t.Fatalf("expected wiped item with pre-wipe sha256, got %+v", wRcpt.Payload.Items)
	}
	vAns, _, vCode = runJSONDispatch(t, "receipt", "verify", wipeReceipt, "--check-files", "--json")
	if vCode != 0 || vAns.Verdict != string(VerdictPassed) {
		t.Fatalf("wipe receipt verify --check-files failed: code=%d ans=%+v", vCode, vAns)
	}
}

func TestReceipt_SecureAndUnsecureStrictSecrecy(t *testing.T) {
	t.Setenv("FILEDO_STATE_DIR", t.TempDir())
	root := t.TempDir()

	// 1. Single-file secure with password: password must not appear in receipt.
	secretPw := "UltraSecretPassword99!"
	srcFile := filepath.Join(root, "report.txt")
	if err := os.WriteFile(srcFile, []byte("classified content"), 0o644); err != nil {
		t.Fatal(err)
	}
	secReceipt := filepath.Join(root, "secure-proof.json")
	ans, _, code := runJSONDispatch(t, srcFile, "secure", "p:"+secretPw, "--receipt", secReceipt, "--json")
	if code != 0 || ans.Artifacts["receipt"] == "" {
		t.Fatalf("secure with --receipt failed: code=%d ans=%+v", code, ans)
	}
	secBytes, err := os.ReadFile(secReceipt)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(secBytes), secretPw) {
		t.Fatalf("password leaked into secure receipt: %s", string(secBytes))
	}
	vAns, _, vCode := runJSONDispatch(t, "receipt", "verify", secReceipt, "--check-files", "--json")
	if vCode != 0 || vAns.Verdict != string(VerdictPassed) {
		t.Fatalf("secure receipt verify failed: code=%d ans=%+v", vCode, vAns)
	}

	// 2. Single-file `secure rename`: neither password nor original filename nor
	//    anonymous container filename may appear in the receipt.
	renamePw := "RenameSecret88!"
	renameOrigName := "confidential_salary_plan.txt"
	renameFile := filepath.Join(root, renameOrigName)
	if err := os.WriteFile(renameFile, []byte("salary numbers"), 0o644); err != nil {
		t.Fatal(err)
	}
	renameReceipt := filepath.Join(root, "secure-rename-proof.json")
	ans, _, code = runJSONDispatch(t, renameFile, "secure", "rename", "p:"+renamePw, "--receipt", renameReceipt, "--json")
	if code != 0 || ans.Artifacts["receipt"] == "" {
		t.Fatalf("secure rename with --receipt failed: code=%d ans=%+v", code, ans)
	}
	renameBytes, err := os.ReadFile(renameReceipt)
	if err != nil {
		t.Fatal(err)
	}
	renameText := string(renameBytes)
	if strings.Contains(renameText, renamePw) {
		t.Fatalf("password leaked into secure rename receipt")
	}
	if strings.Contains(renameText, renameOrigName) {
		t.Fatalf("original sealed name %q leaked into secure rename receipt: %s", renameOrigName, renameText)
	}
	if containerPath := ans.Artifacts["container"]; containerPath != "" && strings.Contains(renameText, filepath.Base(containerPath)) {
		t.Fatalf("anonymous container basename %q leaked into secure rename receipt", filepath.Base(containerPath))
	}
	vAns, _, vCode = runJSONDispatch(t, "receipt", "verify", renameReceipt, "--check-files", "--json")
	if vCode != 0 || vAns.Verdict != string(VerdictPassed) {
		t.Fatalf("secure rename receipt verify failed: code=%d ans=%+v", vCode, vAns)
	}

	// 3. Folder `secure`: sealed internal filenames inside folder must not appear.
	folderPw := "FolderSecret77!"
	folderDir := filepath.Join(root, "vaultdir")
	innerName := "hidden_inner_blueprint.docx"
	if err := os.MkdirAll(folderDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folderDir, innerName), []byte("blueprint"), 0o644); err != nil {
		t.Fatal(err)
	}
	folderReceipt := filepath.Join(root, "folder-secure-proof.json")
	ans, _, code = runJSONDispatch(t, folderDir, "secure", "p:"+folderPw, "--receipt", folderReceipt, "--json")
	if code != 0 {
		t.Fatalf("folder secure with --receipt failed: code=%d ans=%+v", code, ans)
	}
	folderBytes, err := os.ReadFile(folderReceipt)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(folderBytes), folderPw) || strings.Contains(string(folderBytes), innerName) {
		t.Fatalf("password or sealed inner filename leaked into folder secure receipt: %s", string(folderBytes))
	}

	// 4. `unsecure`: sealed true name must not appear in receipt.
	unsecOut := filepath.Join(root, "unsec-out")
	if err := os.MkdirAll(unsecOut, 0o755); err != nil {
		t.Fatal(err)
	}
	containerPath := ans.Artifacts["container"]
	unsecReceipt := filepath.Join(root, "unsecure-proof.json")
	ans, _, code = runJSONDispatch(t, containerPath, "unsecure", "to", unsecOut, "p:"+folderPw, "--receipt", unsecReceipt, "--json")
	if code != 0 {
		t.Fatalf("unsecure with --receipt failed: code=%d ans=%+v", code, ans)
	}
	unsecBytes, err := os.ReadFile(unsecReceipt)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(unsecBytes), folderPw) || strings.Contains(string(unsecBytes), innerName) {
		t.Fatalf("password or sealed inner filename leaked into unsecure receipt: %s", string(unsecBytes))
	}
}

func TestReceipt_NoReceiptWritesNoExtraFiles(t *testing.T) {
	t.Setenv("FILEDO_STATE_DIR", t.TempDir())
	root := t.TempDir()
	src := filepath.Join(root, "a.txt")
	dst := filepath.Join(root, "b.txt")
	if err := os.WriteFile(src, []byte("plain copy"), 0o644); err != nil {
		t.Fatal(err)
	}
	ans, _, code := runJSONDispatch(t, "copy", src, dst, "--json")
	if code != 0 {
		t.Fatalf("plain copy failed: code=%d ans=%+v", code, ans)
	}
	if ans.Artifacts["receipt"] != "" {
		t.Fatalf("unexpected receipt artifact when --receipt was omitted: %+v", ans.Artifacts)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("expected exactly 2 files (a.txt, b.txt), got %d", len(entries))
	}
}

func TestReceipt_VerifyCLIValidation(t *testing.T) {
	t.Setenv("FILEDO_STATE_DIR", t.TempDir())
	root := t.TempDir()

	// Missing subcommand -> exit 10.
	_, _, code := runJSONDispatch(t, "receipt", "--json")
	if code != 10 {
		t.Fatalf("receipt with no subcommand: got exit %d, want 10", code)
	}

	// Unknown subcommand -> exit 10.
	_, _, code = runJSONDispatch(t, "receipt", "bogus", "--json")
	if code != 10 {
		t.Fatalf("receipt bogus: got exit %d, want 10", code)
	}

	// Missing receipt file -> exit 11.
	_, _, code = runJSONDispatch(t, "receipt", "verify", filepath.Join(root, "missing.json"), "--json")
	if code != 11 {
		t.Fatalf("receipt verify missing: got exit %d, want 11", code)
	}

	// --dry-run and --atomic refused on read-only receipt verify -> exit 10.
	_, _, code = runJSONDispatch(t, "receipt", "verify", filepath.Join(root, "x.json"), "--dry-run", "--json")
	if code != 10 {
		t.Fatalf("receipt verify --dry-run: got exit %d, want 10", code)
	}
	_, _, code = runJSONDispatch(t, "receipt", "verify", filepath.Join(root, "x.json"), "--atomic", "--json")
	if code != 10 {
		t.Fatalf("receipt verify --atomic: got exit %d, want 10", code)
	}
}
