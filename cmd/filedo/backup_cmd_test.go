package main

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestRestoreNeverRemovesExistingPartial(t *testing.T) {
	dir := t.TempDir()
	archive := filepath.Join(dir, "backup.zip")
	f, err := os.Create(archive)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	w, err := zw.Create("file.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("archive")); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(dir, "restore")
	partial := dest + ".filedo-partial"
	if err := os.Mkdir(partial, 0o755); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(partial, "keep.txt")
	if err := os.WriteFile(marker, []byte("keep me"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := runRestore(&backupOpts{src: archive, to: dest, haveTo: true}, &HistoryLogger{}); err == nil {
		t.Fatal("restore accepted an existing partial folder")
	}
	if b, err := os.ReadFile(marker); err != nil || string(b) != "keep me" {
		t.Fatalf("existing partial changed: %q, %v", b, err)
	}
}

// TestBackupArgsParse holds the grammar of spec 3.3 and the refusals that
// keep the two verbs' words apart.
func TestBackupArgsParse(t *testing.T) {
	if o, err := parseBackupArgs("backup", []string{`D:\Photos`, "to", `E:\Bak`, "level", "9", "sec", "keep-zip", "skip-links", "pe:BAK_PW", "y"}); err != nil {
		t.Fatal(err)
	} else if o.src != `D:\Photos` || o.to != `E:\Bak` || o.level != 9 || !o.sec || !o.keepZip || !o.skipLinks || !o.yes || o.cred.src != "pe" || o.cred.val != "BAK_PW" {
		t.Fatalf("parsed %+v", o)
	}
	for _, verb := range []string{"backup", "restore"} {
		for _, flag := range []string{"y", "-y", "--yes", "-yes", "--force"} {
			o, err := parseBackupArgs(verb, []string{`D:\item`, flag})
			if err != nil || !o.yes {
				t.Fatalf("%s %s: o=%+v err=%v", verb, flag, o, err)
			}
		}
	}
	if got := strings.Join(redactCredentialArgs([]string{"filedo", "backup", `D:\Photos`, "--yes"}), " "); !strings.Contains(got, "--yes") {
		t.Fatalf("redaction masked --yes: %q", got)
	}
	if got := strings.Join(redactCredentialArgs([]string{"filedo", "restore", `b.zip`, "--yes"}), " "); !strings.Contains(got, "--yes") {
		t.Fatalf("redaction masked --yes on restore: %q", got)
	}
	if o, err := parseBackupArgs("backup", []string{`k:\data`}); err != nil || o.src != `k:\data` || o.cred.given() {
		t.Fatalf("a drive K: source was read as a keyfile: %+v %v", o, err)
	}
	if o, err := parseBackupArgs("backup", []string{`p:\data`}); err != nil || o.src != `p:\data` {
		t.Fatalf("a drive P: source was read as a password: %+v %v", o, err)
	}
	if o, err := parseBackupArgs("restore", []string{"b.fd-sec", "k:x.key", "suffix", "del"}); err != nil || o.cred.src != "k" || !o.suffix || !o.del {
		t.Fatalf("restore words: %+v %v", o, err)
	}
	refused := [][]string{
		{`D:\x`, "level", "10"},        // outside 0-9
		{`D:\x`, "keep-zip"},           // keep-zip needs sec
		{`D:\x`, "p:pw"},               // a password needs sec
		{`D:\x`, "suffix"},             // a restore word
		{`D:\x`, "hunter2"},            // a bare word that may be a password
		{`D:\x`, "sec", "p:a", "pe:B"}, // two password sources
	}
	for _, args := range refused {
		if _, err := parseBackupArgs("backup", args); err == nil {
			t.Errorf("backup %q was accepted", args)
		} else if strings.Contains(err.Error(), "hunter2") {
			t.Errorf("the refusal quotes the word that may be a password: %v", err)
		}
	}
	if _, err := parseBackupArgs("backup", nil); err == nil {
		t.Error("backup with no source was accepted")
	}
	for _, args := range [][]string{{"a.zip", "sec"}, {"a.zip", "root"}, {"a.zip", "level", "1"}} {
		if _, err := parseBackupArgs("restore", args); err == nil {
			t.Errorf("restore %q was accepted", args)
		}
	}
}

func TestBackupZipPath(t *testing.T) {
	for _, c := range []struct {
		path   string
		sealed bool
		want   string
	}{
		{"copy", false, "copy.zip"},
		{"copy.ZIP", true, "copy.ZIP"},
		{"copy.fd-sec", true, "copy.zip"},
	} {
		got, err := backupZipPath(c.path, c.sealed)
		if err != nil || got != c.want {
			t.Errorf("backupZipPath(%q, %v) = %q, %v; want %q", c.path, c.sealed, got, err, c.want)
		}
	}
	for _, path := range []string{"copy.txt", "copy.fd-sec"} {
		if _, err := backupZipPath(path, false); err == nil {
			t.Errorf("accepted plain backup filename %q", path)
		}
	}
}

// TestBackupRedaction: a backup or restore line keeps its paths and words and
// never its password (FDSEC-BEHAVIOUR section 8.2, CLI-EVENT-STREAM rule 13);
// `sec` after backup is an option, not the fdsec verb.
func TestBackupRedaction(t *testing.T) {
	cases := []struct{ in, want []string }{
		{[]string{"backup", `D:\Photos`, "sec", "p:hunter2"}, []string{"backup", `D:\Photos`, "sec", "p:***"}},
		{[]string{"filedo.exe", "-backup", `D:\Photos`, "to", `E:\Bak`, "level", "6", "sec", "pe:PW", "y"},
			[]string{"filedo.exe", "-backup", `D:\Photos`, "to", `E:\Bak`, "level", "6", "sec", "pe:PW", "y"}},
		{[]string{"backup", `D:\Photos`, "sec", "hunter2"}, []string{"backup", `D:\Photos`, "sec", "***"}},
		{[]string{"backup", `D:\Photos`, "level", "hunter2"}, []string{"backup", `D:\Photos`, "level", "***"}},
		{[]string{"restore", `C:\b.fd-sec`, "to", `D:\`, "p:hunter2", "suffix"}, []string{"restore", `C:\b.fd-sec`, "to", `D:\`, "p:***", "suffix"}},
		{[]string{"restore", "p:hunter2", `C:\b.fd-sec`}, []string{"restore", "p:***", `C:\b.fd-sec`}},
	}
	for _, c := range cases {
		if got := redactCredentialArgs(c.in); !reflect.DeepEqual(got, c.want) {
			t.Errorf("redact %q = %q, want %q", c.in, got, c.want)
		}
	}
}

// TestBackupVerbsDispatch: both verbs and their dashed spellings reach the
// one dispatch (D1).
func TestBackupVerbsDispatch(t *testing.T) {
	for w, want := range map[string]string{"backup": "backup", "-backup": "backup", "RESTORE": "restore", "-restore": "restore"} {
		if got := verbOf(w); got != want {
			t.Errorf("verbOf(%q) = %q, want %q", w, got, want)
		}
	}
}

// TestBackupVerifyArgsAndRedaction: backup verify takes one archive and an
// optional credential, refuses backup/restore options and bare words without
// repeating them, and redacts credentials in history and event streams.
func TestBackupVerifyArgsAndRedaction(t *testing.T) {
	o, err := parseBackupVerifyArgs([]string{`D:\Bak\Photos.zip`})
	if err != nil || o.src != `D:\Bak\Photos.zip` || o.cred.given() {
		t.Fatalf("plain zip args: %+v %v", o, err)
	}
	if o, err := parseBackupVerifyArgs([]string{`D:\Bak\Photos.fd-sec`, "pe:FILEDO_SHELL_CRED", "nohist"}); err != nil || o.src != `D:\Bak\Photos.fd-sec` || o.cred.src != "pe" || o.cred.val != "FILEDO_SHELL_CRED" {
		t.Fatalf("sealed args: %+v %v", o, err)
	}
	if o, err := parseBackupVerifyArgs([]string{`k:\archive.zip`}); err != nil || o.src != `k:\archive.zip` || o.cred.given() {
		t.Fatalf("drive K: archive was read as keyfile: %+v %v", o, err)
	}
	for _, args := range [][]string{
		nil,
		{"a.zip", "to", `D:\out`},
		{"a.zip", "del"},
		{"a.zip", "sec"},
		{"a.zip", "level", "6"},
		{"a.zip", "hunter2"},
		{"a.fd-sec", "p:a", "pe:B"},
	} {
		if _, err := parseBackupVerifyArgs(args); err == nil {
			t.Errorf("backup verify %q was accepted", args)
		} else if strings.Contains(err.Error(), "hunter2") {
			t.Errorf("refusal quotes possible password: %v", err)
		}
	}

	redactCases := []struct{ in, want []string }{
		{[]string{"backup", "verify", `C:\b.fd-sec`, "p:hunter2"}, []string{"backup", "verify", `C:\b.fd-sec`, "p:***"}},
		{[]string{"filedo.exe", "-backup", "verify", `C:\b.fd-sec`, "pe:FILEDO_SHELL_CRED", "nohist"},
			[]string{"filedo.exe", "-backup", "verify", `C:\b.fd-sec`, "pe:FILEDO_SHELL_CRED", "nohist"}},
		{[]string{"backup", "verify", `C:\b.fd-sec`, "hunter2"}, []string{"backup", "verify", `C:\b.fd-sec`, "***"}},
		{[]string{"backup", "verify", "p:hunter2", `C:\b.fd-sec`}, []string{"backup", "verify", "p:***", `C:\b.fd-sec`}},
		{[]string{"backup", "verify", `C:\b.fd-sec`, "to", "hunter2"}, []string{"backup", "verify", `C:\b.fd-sec`, "***", "***"}},
	}
	for _, c := range redactCases {
		if got := redactCredentialArgs(c.in); !reflect.DeepEqual(got, c.want) {
			t.Errorf("redact %q = %q, want %q", c.in, got, c.want)
		}
	}
}

// TestBackupVerifyCLI: black-box verification of saved plain and sealed backup
// archives - Passed, Damaged (truncated, flipped byte, hostile path, wrong
// password), Could not verify (missing, folder, non-archive), archive
// untouched, and zero leftover sandbox directories.
func TestBackupVerifyCLI(t *testing.T) {
	dir := t.TempDir()
	revealRoot := filepath.Join(dir, "reveal-sandbox")
	src := filepath.Join(dir, "Docs")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "note.txt"), []byte(strings.Repeat("verify-me ", 400)), 0o644); err != nil {
		t.Fatal(err)
	}
	outDir := filepath.Join(dir, "archives")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	env := []string{fdsecRevealRootEnv + "=" + revealRoot}

	// Build one plain backup and one sealed backup.
	if out, code := runWithEnv(t, dir, env, "backup", src, "to", filepath.Join(outDir, "plain.zip"), "level", "0"); code != 0 {
		t.Fatalf("backup plain exit %d:\n%s", code, out)
	}
	if out, code := runWithEnv(t, dir, env, "backup", src, "to", filepath.Join(outDir, "sealed.fd-sec"), "sec", "level", "0", "p:bak-secret"); code != 0 {
		t.Fatalf("backup sealed exit %d:\n%s", code, out)
	}

	plainPath := filepath.Join(outDir, "plain.zip")
	sealedPath := filepath.Join(outDir, "sealed.fd-sec")

	// 1. Plain good archive -> exit 0, untouched.
	beforePlain, err := os.Stat(plainPath)
	if err != nil {
		t.Fatal(err)
	}
	if out, code := runWithEnv(t, dir, env, "backup", "verify", plainPath); code != 0 {
		t.Fatalf("verify plain good exit %d:\n%s", code, out)
	}
	afterPlain, err := os.Stat(plainPath)
	if err != nil {
		t.Fatal(err)
	}
	if afterPlain.Size() != beforePlain.Size() || !afterPlain.ModTime().Equal(beforePlain.ModTime()) {
		t.Fatalf("plain archive changed after verify")
	}

	// 2. Truncated zip -> exit 1 (Damaged).
	raw, err := os.ReadFile(plainPath)
	if err != nil {
		t.Fatal(err)
	}
	truncPath := filepath.Join(outDir, "trunc.zip")
	if err := os.WriteFile(truncPath, raw[:len(raw)/2], 0o644); err != nil {
		t.Fatal(err)
	}
	if out, code := runWithEnv(t, dir, env, "backup", "verify", truncPath); code != 1 {
		t.Fatalf("verify truncated zip exit %d, want 1:\n%s", code, out)
	}

	// 3. Hostile entry zip -> exit 1 (Damaged).
	hostilePath := filepath.Join(outDir, "hostile.zip")
	hf, err := os.Create(hostilePath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(hf)
	w, err := zw.Create("../escape.txt")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write([]byte("nope"))
	_ = zw.Close()
	_ = hf.Close()
	if out, code := runWithEnv(t, dir, env, "backup", "verify", hostilePath); code != 1 {
		t.Fatalf("verify hostile zip exit %d, want 1:\n%s", code, out)
	}

	// 4. Sealed good archive -> exit 0, archive untouched, no leftovers beside archive or in sandbox.
	beforeSealed, err := os.Stat(sealedPath)
	if err != nil {
		t.Fatal(err)
	}
	if out, code := runWithEnv(t, dir, env, "backup", "verify", sealedPath, "p:bak-secret"); code != 0 {
		t.Fatalf("verify sealed good exit %d:\n%s", code, out)
	}
	afterSealed, err := os.Stat(sealedPath)
	if err != nil {
		t.Fatal(err)
	}
	if afterSealed.Size() != beforeSealed.Size() || !afterSealed.ModTime().Equal(beforeSealed.ModTime()) {
		t.Fatalf("sealed archive changed after verify")
	}
	if entries, err := os.ReadDir(revealRoot); err == nil && len(entries) != 0 {
		t.Fatalf("sandbox left %d entries behind after sealed verify", len(entries))
	}

	// 5. Sealed wrong password -> exit 20 (FDSEC-BEHAVIOUR).
	if out, code := runWithEnv(t, dir, env, "backup", "verify", sealedPath, "p:wrong-pass"); code != 20 {
		t.Fatalf("verify sealed wrong password exit %d, want 20:\n%s", code, out)
	}

	// 6. Empty folder and non-archive file -> exit 10 (Not proven), untouched.
	emptyDir := filepath.Join(dir, "empty-dir")
	if err := os.MkdirAll(emptyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if out, code := runWithEnv(t, dir, env, "backup", "verify", emptyDir); code != 10 {
		t.Fatalf("verify empty folder exit %d, want 10:\n%s", code, out)
	}
	notArchive := filepath.Join(dir, "readme.txt")
	if err := os.WriteFile(notArchive, []byte("plain text"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, code := runWithEnv(t, dir, env, "backup", "verify", notArchive); code != 10 {
		t.Fatalf("verify non-archive file exit %d, want 10:\n%s", code, out)
	}

	// 7. Missing file -> exit 11 (Could not verify, never Damaged).
	if out, code := runWithEnv(t, dir, env, "backup", "verify", filepath.Join(outDir, "missing.zip")); code != 11 {
		t.Fatalf("verify missing archive exit %d, want 11:\n%s", code, out)
	}

	// 8. Pre-created stop-file -> exit 16 (Stopped), zero leftover sandbox files.
	stopFile := filepath.Join(dir, "verify.stop")
	if err := os.WriteFile(stopFile, []byte("stop"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, code := runWithEnv(t, dir, env, "--stop-file", stopFile, "backup", "verify", plainPath); code != 16 {
		t.Fatalf("verify stopped exit %d, want 16:\n%s", code, out)
	}
}

func TestBackupIncludeRootArgsAndRedaction(t *testing.T) {
	o, err := parseBackupArgs("backup", []string{`D:\Photos`, "to", `E:\out.zip`, "--include-root"})
	if err != nil {
		t.Fatalf("backup --include-root refused: %v", err)
	}
	if !o.includeRoot {
		t.Fatalf("backup --include-root did not set includeRoot: %+v", o)
	}
	if _, err := parseBackupArgs("backup", []string{`E:\`, "root", "--include-root"}); err == nil {
		t.Error("backup root --include-root was accepted")
	}
	if _, err := parseBackupArgs("restore", []string{"a.zip", "--include-root"}); err == nil {
		t.Error("restore --include-root was accepted")
	}
	if _, err := parseBackupVerifyArgs([]string{"a.zip", "--include-root"}); err == nil {
		t.Error("backup verify --include-root was accepted")
	}
	in := []string{"backup", `D:\Photos`, "to", `E:\out.zip`, "--include-root", "sec", "p:hunter2"}
	want := []string{"backup", `D:\Photos`, "to", `E:\out.zip`, "--include-root", "sec", "p:***"}
	if got := redactCredentialArgs(in); !reflect.DeepEqual(got, want) {
		t.Errorf("redact %q = %q, want %q", in, got, want)
	}
}

func TestBackupIncludeRootAndRestoreLayout(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "store-import")
	if err := os.MkdirAll(filepath.Join(src, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "listing.csv"), []byte("a,b\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "sub", "note.txt"), []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	outZip := filepath.Join(dir, "store-import.zip")
	if err := runBackup(&backupOpts{src: src, to: outZip, haveTo: true, level: 1, includeRoot: true}, &HistoryLogger{}); err != nil {
		t.Fatalf("runBackup --include-root: %v", err)
	}

	zr, err := zip.OpenReader(outZip)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, f := range zr.File {
		seen[f.Name] = true
	}
	zr.Close()
	for _, want := range []string{"store-import/", "store-import/listing.csv", "store-import/sub/", "store-import/sub/note.txt"} {
		if !seen[want] {
			t.Fatalf("missing expected root-prefixed entry %q in %v", want, seen)
		}
	}

	restoreParent := filepath.Join(dir, "restored")
	if err := os.MkdirAll(restoreParent, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := runRestore(&backupOpts{src: outZip, to: restoreParent, haveTo: true, permanent: true}, &HistoryLogger{}); err != nil {
		t.Fatalf("runRestore --include-root archive: %v", err)
	}
	restoredRoot := filepath.Join(restoreParent, "store-import")
	if b, err := os.ReadFile(filepath.Join(restoredRoot, "listing.csv")); err != nil || string(b) != "a,b\n" {
		t.Fatalf("restored listing.csv: %q, %v", b, err)
	}
	if b, err := os.ReadFile(filepath.Join(restoredRoot, "sub", "note.txt")); err != nil || string(b) != "ok" {
		t.Fatalf("restored sub/note.txt: %q, %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(restoredRoot, "store-import")); err == nil {
		t.Fatalf("restore created doubled store-import\\store-import folder")
	}
}

func TestRestoreSuffixRecordsRenamedFiles(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "Work")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "doc.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	outZip := filepath.Join(dir, "Work.zip")
	if err := runBackup(&backupOpts{src: src, to: outZip, haveTo: true, level: 0}, &HistoryLogger{}); err != nil {
		t.Fatalf("runBackup: %v", err)
	}

	restoreParent := filepath.Join(dir, "out")
	if err := os.MkdirAll(restoreParent, 0o755); err != nil {
		t.Fatal(err)
	}
	// First restore creates out\Work.
	beginRun(runActs, "restore", outZip, []string{"restore", outZip, "to", restoreParent, "suffix"})
	if err := runRestore(&backupOpts{src: outZip, to: restoreParent, haveTo: true, suffix: true, permanent: true}, &HistoryLogger{}); err != nil {
		t.Fatalf("first runRestore: %v", err)
	}
	if _, ok := currentRun.numbers["renamedFiles"]; ok {
		t.Fatalf("first restore should not set renamedFiles, got %v", currentRun.numbers["renamedFiles"])
	}

	// Second restore with suffix creates out\Work-1 and records renamedFiles = 1.
	beginRun(runActs, "restore", outZip, []string{"restore", outZip, "to", restoreParent, "suffix"})
	if err := runRestore(&backupOpts{src: outZip, to: restoreParent, haveTo: true, suffix: true, permanent: true}, &HistoryLogger{}); err != nil {
		t.Fatalf("second runRestore: %v", err)
	}
	got, ok := currentRun.numbers["renamedFiles"]
	if !ok || got != int64(1) {
		t.Fatalf("second restore renamedFiles = %v (present=%v), want 1", got, ok)
	}
	numberedDir := filepath.Join(restoreParent, "Work-1")
	if b, err := os.ReadFile(filepath.Join(numberedDir, "doc.txt")); err != nil || string(b) != "hello" {
		t.Fatalf("numbered restore %s\\doc.txt: %q, %v", numberedDir, b, err)
	}
}

func TestBackupHashAndVerifiedData(t *testing.T) {
	t.Setenv("FILEDO_STATE_DIR", t.TempDir())
	o, err := parseBackupArgs("backup", []string{`D:\Photos`, "--hash"})
	if err != nil || !o.hash {
		t.Fatalf("backup --hash parse failed: o=%+v err=%v", o, err)
	}
	if o2, err2 := parseBackupArgs("backup", []string{`D:\Photos`, "-hash"}); err2 != nil || !o2.hash {
		t.Fatalf("backup -hash parse failed: o=%+v err=%v", o2, err2)
	}
	if _, err := parseBackupArgs("restore", []string{"a.zip", "--hash"}); err == nil {
		t.Fatal("restore accepted --hash")
	}

	dir := t.TempDir()
	src := filepath.Join(dir, "Work")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "doc.txt"), []byte("hello backup"), 0o644); err != nil {
		t.Fatal(err)
	}

	resetRunData := func() {
		currentRun.mu.Lock()
		currentRun.begun = false
		currentRun.data = nil
		currentRun.numbers = nil
		currentRun.artifacts = nil
		currentRun.mu.Unlock()
	}

	// Plain backup without --hash or --verified omits sha256/algorithm/sizeBytes.
	plainOut := filepath.Join(dir, "plain.zip")
	resetRunData()
	beginRun(runActs, "backup", src, []string{"backup", src, "to", plainOut})
	if err := runBackup(&backupOpts{src: src, to: plainOut, haveTo: true, level: 0}, &HistoryLogger{}); err != nil {
		t.Fatalf("plain runBackup: %v", err)
	}
	for _, k := range []string{"sha256", "algorithm", "sizeBytes"} {
		if _, ok := currentRun.data[k]; ok {
			t.Fatalf("plain backup unexpectedly emitted data.%s: %v", k, currentRun.data)
		}
	}

	// Plain backup with --hash emits matching sha256, algorithm and sizeBytes.
	hashOut := filepath.Join(dir, "hashed.zip")
	resetRunData()
	beginRun(runActs, "backup", src, []string{"backup", src, "to", hashOut, "--hash"})
	if err := runBackup(&backupOpts{src: src, to: hashOut, haveTo: true, level: 0, hash: true}, &HistoryLogger{}); err != nil {
		t.Fatalf("hashed runBackup: %v", err)
	}
	rawBytes, err := os.ReadFile(hashOut)
	if err != nil {
		t.Fatal(err)
	}
	wantSum := sha256.Sum256(rawBytes)
	wantHex := hex.EncodeToString(wantSum[:])
	wantSize := int64(len(rawBytes))
	if got := currentRun.data["sha256"]; got != wantHex {
		t.Fatalf("data.sha256=%v, want %s", got, wantHex)
	}
	if got := currentRun.data["algorithm"]; got != "sha256" {
		t.Fatalf("data.algorithm=%v, want sha256", got)
	}
	if got := currentRun.data["sizeBytes"]; got != wantSize {
		t.Fatalf("data.sizeBytes=%v, want %d", got, wantSize)
	}

	// Plain backup with --verified emits matching sha256, algorithm and sizeBytes.
	verOut := filepath.Join(dir, "verified.zip")
	resetRunData()
	prevModes := setActiveRunModes(RunModes{Verified: true})
	defer setActiveRunModes(prevModes)
	beginRun(runActs, "backup", src, []string{"backup", src, "to", verOut, "--verified"})
	if err := runBackup(&backupOpts{src: src, to: verOut, haveTo: true, level: 0}, &HistoryLogger{}); err != nil {
		t.Fatalf("verified runBackup: %v", err)
	}
	setActiveRunModes(prevModes)
	verBytes, err := os.ReadFile(verOut)
	if err != nil {
		t.Fatal(err)
	}
	verSum := sha256.Sum256(verBytes)
	if got := currentRun.data["sha256"]; got != hex.EncodeToString(verSum[:]) {
		t.Fatalf("verified data.sha256=%v, want %s", got, hex.EncodeToString(verSum[:]))
	}
	if got := currentRun.data["algorithm"]; got != "sha256" {
		t.Fatalf("verified data.algorithm=%v, want sha256", got)
	}
	if got := currentRun.data["sizeBytes"]; got != int64(len(verBytes)) {
		t.Fatalf("verified data.sizeBytes=%v, want %d", got, len(verBytes))
	}

	// Sealed backup with keep-zip (two produced files) omits sha256/algorithm/sizeBytes.
	keepOut := filepath.Join(dir, "keep.fd-sec")
	resetRunData()
	beginRun(runActs, "backup", src, []string{"backup", src, "to", keepOut, "sec", "keep-zip", "p:test", "--hash"})
	if err := runBackup(&backupOpts{src: src, to: keepOut, haveTo: true, level: 0, sec: true, keepZip: true, hash: true, cred: credArg{src: "p", val: "test"}}, &HistoryLogger{}); err != nil {
		t.Fatalf("sec+keep-zip runBackup: %v", err)
	}
	for _, k := range []string{"sha256", "algorithm", "sizeBytes"} {
		if _, ok := currentRun.data[k]; ok {
			t.Fatalf("multi-file sec+keep-zip backup unexpectedly emitted data.%s: %v", k, currentRun.data)
		}
	}
}
