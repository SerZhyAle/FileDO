//go:build windows

package main

import (
	"archive/zip"
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"filedo/statedir"
)

func zipEntryNames(t *testing.T, zipPath string) []string {
	t.Helper()
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		t.Fatalf("open zip %s: %v", zipPath, err)
	}
	defer zr.Close()
	var out []string
	for _, f := range zr.File {
		out = append(out, f.Name)
	}
	return out
}

// seedApks makes out.apks through `archive` itself, so the test also holds the
// "a zip is written under another extension" half of FILEDO-0360.
func seedApks(t *testing.T, dir string) (apks string, files map[string]string) {
	t.Helper()
	files = map[string]string{"base.apk": "base-apk-bytes", "toc.pb": "table-of-contents"}
	var args []string
	args = append(args, "archive")
	for _, name := range []string{"base.apk", "toc.pb"} {
		writeArchiveFixtureFile(t, filepath.Join(dir, "src", name), files[name])
		args = append(args, filepath.Join(dir, "src", name))
	}
	apks = filepath.Join(dir, "bundle.apks")
	args = append(args, "to", apks, "--json")
	ans, raw, code := runJSONDispatch(t, args...)
	if code != 0 {
		t.Fatalf("archive to .apks failed: code=%d raw=%s", code, raw)
	}
	if ans.Data["format"] != "zip" {
		t.Errorf("the archive answer does not name the format: data=%v", ans.Data)
	}
	return apks, files
}

func TestArchiveAddAppendsInTheGivenOrderAndKeepsTheRest(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	root := t.TempDir()
	apks, seeded := seedApks(t, root)
	before := zipEntryNames(t, apks)

	zLast := filepath.Join(root, "in", "z-split.apk")
	aFirst := filepath.Join(root, "in", "a-split.apk")
	writeArchiveFixtureFile(t, zLast, "split-z")
	writeArchiveFixtureFile(t, aFirst, "split-a")

	ans, raw, code := runJSONDispatch(t, "archive", "add", apks, zLast, aFirst, "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("archive add failed: code=%d raw=%s", code, raw)
	}
	if ans.Data["format"] != "zip" || ans.Numbers["addedFiles"] != float64(2) || ans.Numbers["replacedFiles"] != float64(0) {
		t.Errorf("answer = data %v numbers %v", ans.Data, ans.Numbers)
	}
	want := append(append([]string{}, before...), "z-split.apk", "a-split.apk")
	if got := zipEntryNames(t, apks); !reflect.DeepEqual(got, want) {
		t.Fatalf("entries = %v, want %v", got, want)
	}
	got := readZipEntriesMap(t, apks)
	for name, content := range seeded {
		if got[name] != content {
			t.Errorf("old entry %s = %q, want %q", name, got[name], content)
		}
	}
	if got["z-split.apk"] != "split-z" || got["a-split.apk"] != "split-a" {
		t.Errorf("new entries = %q / %q", got["z-split.apk"], got["a-split.apk"])
	}
	if _, err := os.Stat(apks + ".filedo-partial"); !os.IsNotExist(err) {
		t.Errorf("a partial file is left: %v", err)
	}
}

func TestArchiveAddRefusesAnExistingEntryUnlessReplace(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	root := t.TempDir()
	apks, _ := seedApks(t, root)
	orig, _ := os.ReadFile(apks)
	order := zipEntryNames(t, apks)
	newer := filepath.Join(root, "in", "toc.pb")
	writeArchiveFixtureFile(t, newer, "newer-toc")

	ans, raw, code := runJSONDispatch(t, "archive", "add", apks, newer, "--json")
	if code != 10 || !strings.Contains(ans.Message+raw, "--replace") {
		t.Fatalf("expected a refusal naming --replace, got code=%d raw=%s", code, raw)
	}
	if now, _ := os.ReadFile(apks); string(now) != string(orig) {
		t.Fatal("the archive changed although the add was refused")
	}

	ans, raw, code = runJSONDispatch(t, "archive", "add", apks, newer, "--replace", "--json")
	if code != 0 {
		t.Fatalf("archive add --replace failed: code=%d raw=%s", code, raw)
	}
	if ans.Numbers["replacedFiles"] != float64(1) || ans.Numbers["addedFiles"] != float64(0) {
		t.Errorf("numbers = %v", ans.Numbers)
	}
	got := readZipEntriesMap(t, apks)
	if got["toc.pb"] != "newer-toc" || got["base.apk"] != "base-apk-bytes" {
		t.Errorf("entries = %v", got)
	}
	if names := zipEntryNames(t, apks); !reflect.DeepEqual(names, order) {
		t.Errorf("the replaced entry moved: %v, was %v", names, order)
	}
}

func TestArchiveAddNameInArchiveAndDryRun(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	root := t.TempDir()
	apks, _ := seedApks(t, root)
	f1 := filepath.Join(root, "in", "one.bin")
	f2 := filepath.Join(root, "in", "two.bin")
	writeArchiveFixtureFile(t, f1, "1")
	writeArchiveFixtureFile(t, f2, "2")

	if _, raw, code := runJSONDispatch(t, "archive", "add", apks, f1, f2, "--name-in-archive", "x/y.bin", "--json"); code != 10 {
		t.Fatalf("--name-in-archive with two files: code=%d raw=%s, want 10", code, raw)
	}
	orig, _ := os.ReadFile(apks)
	if _, raw, code := runJSONDispatch(t, "archive", "add", apks, f1, "--name-in-archive", "splits/one.bin", "--dry-run", "--json"); code != 0 {
		t.Fatalf("dry run failed: code=%d raw=%s", code, raw)
	}
	if now, _ := os.ReadFile(apks); string(now) != string(orig) {
		t.Fatal("a dry run changed the archive")
	}
	if _, raw, code := runJSONDispatch(t, "archive", "add", apks, f1, "--name-in-archive", `splits\one.bin`, "--json"); code != 0 {
		t.Fatalf("add with --name-in-archive failed: code=%d raw=%s", code, raw)
	}
	if got := readZipEntriesMap(t, apks); got["splits/one.bin"] != "1" {
		t.Errorf("entries = %v", got)
	}
}

func TestArchiveAddRefusals(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	root := t.TempDir()
	apks, _ := seedApks(t, root)
	file := filepath.Join(root, "in", "f.txt")
	writeArchiveFixtureFile(t, file, "f")
	notZip := filepath.Join(root, "plain.apks")
	writeArchiveFixtureFile(t, notZip, "not a zip")
	sealed := filepath.Join(root, "x.fd-sec")
	writeArchiveFixtureFile(t, sealed, "sealed")

	for _, c := range []struct {
		name string
		args []string
		code int
	}{
		{"no files", []string{"archive", "add", apks, "--json"}, 10},
		{"no archive", []string{"archive", "add", "--json"}, 10},
		{"unknown option", []string{"archive", "add", apks, file, "--bogus", "--json"}, 10},
		{"a mask", []string{"archive", "add", apks, filepath.Join(root, "in", "*.txt"), "--json"}, 10},
		{"a sealed container", []string{"archive", "add", sealed, file, "--json"}, 10},
		{"a hostile entry name", []string{"archive", "add", apks, file, "--name-in-archive", "../up.txt", "--json"}, 10},
		{"a missing archive", []string{"archive", "add", filepath.Join(root, "none.apks"), file, "--json"}, 11},
		{"a missing file", []string{"archive", "add", apks, filepath.Join(root, "in", "none.txt"), "--json"}, 11},
		{"not a zip", []string{"archive", "add", notZip, file, "--json"}, 1},
	} {
		if _, raw, code := runJSONDispatch(t, c.args...); code != c.code {
			t.Errorf("%s: code=%d, want %d; raw=%s", c.name, code, c.code, raw)
		}
	}
	if b, _ := os.ReadFile(notZip); string(b) != "not a zip" {
		t.Error("the non-zip file was touched")
	}
}

// TestBackupWritesAZipUnderAnotherExtension is the owner's check two: backup to
// out.apks succeeds and restore reads it back; a sealed backup keeps .zip.
func TestBackupWritesAZipUnderAnotherExtension(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	t.Setenv("FD_TEST_SEAL_PW", "correct horse battery")
	root := t.TempDir()
	src := filepath.Join(root, "project")
	writeArchiveFixtureFile(t, filepath.Join(src, "data.txt"), "from-backup")
	for _, ext := range []string{".apks", ".APK", ".jar", ".msix", ".appx", ".aab"} {
		out := filepath.Join(root, "out"+ext)
		ans, raw, code := runJSONDispatch(t, "backup", src, "to", out, "level", "0", "--json")
		if code != 0 {
			t.Fatalf("backup to %s failed: code=%d raw=%s", ext, code, raw)
		}
		if ans.Data["format"] != "zip" {
			t.Errorf("%s: the answer does not name the format: %v", ext, ans.Data)
		}
		restored := filepath.Join(root, "restored"+strings.TrimPrefix(ext, "."))
		if err := os.MkdirAll(restored, 0o755); err != nil {
			t.Fatal(err)
		}
		if _, raw, code := runJSONDispatch(t, "restore", out, "to", restored, "--json"); code != 0 {
			t.Fatalf("restore of %s failed: code=%d raw=%s", ext, code, raw)
		}
		if b, err := os.ReadFile(filepath.Join(restored, "project", "data.txt")); err != nil || string(b) != "from-backup" {
			t.Errorf("%s: restored content = %q, %v", ext, b, err)
		}
		if _, raw, code := runJSONDispatch(t, "backup", "verify", out, "--json"); code != 0 {
			t.Errorf("backup verify of %s failed: code=%d raw=%s", ext, code, raw)
		}
	}
	for _, c := range [][]string{
		{"backup", src, "to", filepath.Join(root, "bad.txt"), "--json"},
		{"backup", src, "to", filepath.Join(root, "bad.7z"), "--json"},
		{"backup", src, "to", filepath.Join(root, "sealed.apks"), "sec", "pe:FD_TEST_SEAL_PW", "--json"},
	} {
		if _, raw, code := runJSONDispatch(t, c...); code != 10 {
			t.Errorf("%v: code=%d, want 10; raw=%s", c, code, raw)
		}
	}
}

func TestBackupZipPathZipExtensions(t *testing.T) {
	for _, ext := range []string{".apk", ".APKS", ".aab", ".jar", ".msix", ".appx"} {
		if got, err := backupZipPath("out"+ext, false); err != nil || got != "out"+ext {
			t.Errorf("plain %s: %q, %v", ext, got, err)
		}
		if _, err := backupZipPath("out"+ext, true); err == nil {
			t.Errorf("sealed %s was accepted: the zip inside a sealed backup stays .zip", ext)
		}
	}
	if got, err := backupZipPath("out", false); err != nil || got != "out.zip" {
		t.Errorf("no extension: %q, %v", got, err)
	}
}

func TestArchiveAddStoresAFolderAndMergesIt(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	root := t.TempDir()
	apks, _ := seedApks(t, root)
	before := zipEntryNames(t, apks)
	pack := filepath.Join(root, "in", "pack")
	writeArchiveFixtureFile(t, filepath.Join(pack, "deep", "a.txt"), "aa")
	if err := os.MkdirAll(filepath.Join(pack, "empty"), 0o755); err != nil {
		t.Fatal(err)
	}

	ans, raw, code := runJSONDispatch(t, "archive", "add", apks, pack, "--name-in-archive", "sub/pack", "--json")
	if code != 0 || ans.Numbers["addedFiles"] != float64(1) || ans.Numbers["addedFolders"] != float64(3) {
		t.Fatalf("archive add of a folder: code=%d raw=%s", code, raw)
	}
	if got := readZipEntriesMap(t, apks); got["sub/pack/deep/a.txt"] != "aa" {
		t.Errorf("entries = %v", got)
	}
	names := zipEntryNames(t, apks)
	if len(names) != len(before)+4 || !strings.Contains(strings.Join(names, "|")+"|", "sub/pack/empty/|") {
		t.Errorf("names = %v", names)
	}

	writeArchiveFixtureFile(t, filepath.Join(pack, "b.txt"), "bb")
	if _, raw, code = runJSONDispatch(t, "archive", "add", apks, pack, "--name-in-archive", "sub/pack", "--json"); code != 10 {
		t.Fatalf("a file name already there must be refused: code=%d raw=%s", code, raw)
	}
	ans, raw, code = runJSONDispatch(t, "archive", "add", apks, pack, "--name-in-archive", "sub/pack", "--replace", "--json")
	if code != 0 || ans.Numbers["addedFiles"] != float64(1) || ans.Numbers["replacedFiles"] != float64(1) || ans.Numbers["addedFolders"] != float64(0) {
		t.Fatalf("merge with --replace: code=%d raw=%s", code, raw)
	}
}

func TestArchiveAddFromZipPreservesDataAndTime(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	root := t.TempDir()
	srcZip := filepath.Join(root, "bundle.aab")
	wantTime := time.Date(2024, 5, 6, 7, 8, 10, 0, time.UTC)

	sf, err := os.Create(srcZip)
	if err != nil {
		t.Fatal(err)
	}
	sw := zip.NewWriter(sf)
	for _, spec := range []struct {
		name string
		data string
	}{
		{"BUNDLE-METADATA/com.android.tools.build.obfuscation/proguard.map", "map-data-v1"},
		{"base/manifest/AndroidManifest.xml", "manifest-bytes"},
		{"base/dex/classes.dex", "dex-bytes"},
	} {
		h := &zip.FileHeader{Name: spec.name, Method: zip.Deflate, Modified: wantTime}
		w, werr := sw.CreateHeader(h)
		if werr != nil {
			t.Fatal(werr)
		}
		if _, werr := w.Write([]byte(spec.data)); werr != nil {
			t.Fatal(werr)
		}
	}
	if err := sw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := sf.Close(); err != nil {
		t.Fatal(err)
	}

	dstZip := filepath.Join(root, "retained.zip")
	ans, raw, code := runJSONDispatch(t, "archive", "add", dstZip,
		"--from", srcZip,
		"--entry", "base/manifest/AndroidManifest.xml",
		"--entry", "BUNDLE-METADATA/com.android.tools.build.obfuscation/proguard.map",
		"--create", "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("archive add --from --create failed: code=%d raw=%s", code, raw)
	}
	if ans.Numbers["addedFiles"] != float64(2) || ans.Data["created"] != true {
		t.Fatalf("unexpected answer: data=%v numbers=%v", ans.Data, ans.Numbers)
	}
	wantOrder := []string{
		"base/manifest/AndroidManifest.xml",
		"BUNDLE-METADATA/com.android.tools.build.obfuscation/proguard.map",
	}
	if got := zipEntryNames(t, dstZip); !reflect.DeepEqual(got, wantOrder) {
		t.Fatalf("entries = %v, want %v", got, wantOrder)
	}
	zr, err := zip.OpenReader(dstZip)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range zr.File {
		if !f.Modified.Equal(wantTime) {
			t.Errorf("entry %s modified = %v, want %v", f.Name, f.Modified, wantTime)
		}
	}
	zr.Close()
	gotData := readZipEntriesMap(t, dstZip)
	if gotData["base/manifest/AndroidManifest.xml"] != "manifest-bytes" ||
		gotData["BUNDLE-METADATA/com.android.tools.build.obfuscation/proguard.map"] != "map-data-v1" {
		t.Fatalf("copied data mismatch: %v", gotData)
	}

	// Single-entry rename via --name-in-archive and --replace.
	ans2, raw2, code2 := runJSONDispatch(t, "archive", "add", dstZip,
		"--from", srcZip,
		"--entry", "base/dex/classes.dex",
		"--name-in-archive", "renamed.dex",
		"--json")
	if code2 != 0 || ans2.Numbers["addedFiles"] != float64(1) {
		t.Fatalf("archive add --from --name-in-archive failed: code=%d raw=%s", code2, raw2)
	}
	if readZipEntriesMap(t, dstZip)["renamed.dex"] != "dex-bytes" {
		t.Fatalf("renamed entry missing or wrong")
	}

	// Missing entry -> exit 11; bad combinations and self-copy -> exit 10.
	if _, r, c := runJSONDispatch(t, "archive", "add", dstZip, "--from", srcZip, "--entry", "nope.txt", "--json"); c != 11 {
		t.Fatalf("missing entry: got exit %d, want 11 (raw=%s)", c, r)
	}
	extraFile := filepath.Join(root, "extra.txt")
	writeArchiveFixtureFile(t, extraFile, "x")
	for _, bad := range [][]string{
		{"archive", "add", dstZip, "--from", srcZip, "--json"},
		{"archive", "add", dstZip, "--from", srcZip, "--entry", "base/dex/classes.dex", extraFile, "--json"},
		{"archive", "add", dstZip, "--entry", "base/dex/classes.dex", "--json"},
		{"archive", "add", srcZip, "--from", srcZip, "--entry", "base/dex/classes.dex", "--json"},
		{"archive", "add", dstZip, "--from", srcZip, "--entry", "base/dex/classes.dex", "--entry", "base/manifest/AndroidManifest.xml", "--name-in-archive", "x", "--json"},
	} {
		if _, r, c := runJSONDispatch(t, bad...); c != 10 {
			t.Errorf("%v: got exit %d, want 10 (raw=%s)", bad, c, r)
		}
	}
}

type trackingArchiveReader struct {
	r     io.Reader
	reads int
	err   error
}

func (tr *trackingArchiveReader) Read(p []byte) (int, error) {
	tr.reads++
	if tr.err != nil {
		if tr.reads == 1 && tr.r != nil {
			n, _ := tr.r.Read(p)
			if n > 0 {
				return n, nil
			}
		}
		return 0, tr.err
	}
	return tr.r.Read(p)
}

func TestArchiveAddFromStdin(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	origStdin := archiveAddStdin
	origNow := inspectNow
	t.Cleanup(func() {
		archiveAddStdin = origStdin
		inspectNow = origNow
	})
	wantTime := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)
	inspectNow = func() time.Time { return wantTime }

	root := t.TempDir()
	zp := filepath.Join(root, "diag.zip")
	payload := []byte{0x00, 0xff, 'r', 'e', 'd', 'a', 'c', 't', 'e', 'd', '\r', '\n', 0x80}

	// Missing archive without --create refuses before reading stdin.
	noRead := &trackingArchiveReader{r: bytes.NewReader(payload)}
	archiveAddStdin = noRead
	if _, raw, code := runJSONDispatch(t, "archive", "add", zp, "--stdin", "--name-in-archive", "logs/app.log", "--json"); code != 11 {
		t.Fatalf("missing archive: code=%d want 11 raw=%s", code, raw)
	}
	if noRead.reads != 0 {
		t.Fatalf("stdin was read on missing archive: %d", noRead.reads)
	}

	// --create writes a binary entry directly via partial file and verifies it.
	archiveAddStdin = bytes.NewReader(payload)
	ans, raw, code := runJSONDispatch(t, "archive", "add", zp, "--stdin", "--name-in-archive", `logs\app.log`, "--create", "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("stdin --create failed: code=%d raw=%s", code, raw)
	}
	if ans.Data["created"] != true || ans.Data["verified"] != true || ans.Numbers["addedFiles"] != float64(1) || ans.Numbers["bytes"] != float64(len(payload)) {
		t.Fatalf("unexpected answer: data=%v numbers=%v", ans.Data, ans.Numbers)
	}
	if got := readZipEntriesMap(t, zp); got["logs/app.log"] != string(payload) {
		t.Fatalf("stored entry mismatch: %x", []byte(got["logs/app.log"]))
	}
	zr, err := zip.OpenReader(zp)
	if err != nil {
		t.Fatal(err)
	}
	if got := zr.File[0].Modified; !got.Equal(wantTime) {
		t.Errorf("modified = %v, want %v", got, wantTime)
	}
	zr.Close()
	if _, err := os.Stat(zp + ".filedo-partial"); !os.IsNotExist(err) {
		t.Errorf("leftover partial: %v", err)
	}

	// Empty stdin entry is appended in order.
	archiveAddStdin = bytes.NewReader(nil)
	ans, raw, code = runJSONDispatch(t, "archive", "add", zp, "--stdin", "--name-in-archive", "empty.txt", "--json")
	if code != 0 || ans.Numbers["bytes"] != float64(0) || ans.Numbers["addedFiles"] != float64(1) {
		t.Fatalf("empty stdin failed: code=%d raw=%s", code, raw)
	}
	wantOrder := []string{"logs/app.log", "empty.txt"}
	if got := zipEntryNames(t, zp); !reflect.DeepEqual(got, wantOrder) {
		t.Fatalf("entries = %v, want %v", got, wantOrder)
	}

	// Collision without --replace and --dry-run do not read stdin or touch archive.
	origBytes, _ := os.ReadFile(zp)
	noRead = &trackingArchiveReader{r: bytes.NewReader([]byte("new"))}
	archiveAddStdin = noRead
	if _, raw, code := runJSONDispatch(t, "archive", "add", zp, "--stdin", "--name-in-archive", "logs/app.log", "--json"); code != 10 || !strings.Contains(raw, "--replace") {
		t.Fatalf("collision: code=%d raw=%s", code, raw)
	}
	if _, raw, code := runJSONDispatch(t, "archive", "add", zp, "--stdin", "--name-in-archive", "dry.txt", "--dry-run", "--json"); code != 0 {
		t.Fatalf("dry-run: code=%d raw=%s", code, raw)
	}
	if noRead.reads != 0 {
		t.Fatalf("stdin was read during refusal/dry-run: %d", noRead.reads)
	}
	if now, _ := os.ReadFile(zp); !bytes.Equal(now, origBytes) {
		t.Fatal("archive changed on refusal/dry-run")
	}

	// --replace keeps entry order and swaps bytes.
	archiveAddStdin = bytes.NewReader([]byte("updated"))
	ans, raw, code = runJSONDispatch(t, "archive", "add", zp, "--stdin", "--name-in-archive", "logs/app.log", "--replace", "--json")
	if code != 0 || ans.Numbers["replacedFiles"] != float64(1) || ans.Numbers["bytes"] != float64(len("updated")) {
		t.Fatalf("replace failed: code=%d raw=%s", code, raw)
	}
	if got := zipEntryNames(t, zp); !reflect.DeepEqual(got, wantOrder) {
		t.Fatalf("replaced entry moved: %v, want %v", got, wantOrder)
	}
	if got := readZipEntriesMap(t, zp); got["logs/app.log"] != "updated" || got["empty.txt"] != "" {
		t.Fatalf("entries after replace: %v", got)
	}

	// Stream read error leaves archive untouched and removes partial.
	beforeErr, _ := os.ReadFile(zp)
	archiveAddStdin = &trackingArchiveReader{r: bytes.NewReader([]byte("partial")), err: errors.New("broken pipe")}
	if _, raw, code := runJSONDispatch(t, "archive", "add", zp, "--stdin", "--name-in-archive", "broken.log", "--json"); code == 0 {
		t.Fatalf("expected error on broken stream: %s", raw)
	}
	if now, _ := os.ReadFile(zp); !bytes.Equal(now, beforeErr) {
		t.Fatal("archive changed after stream error")
	}
	if _, err := os.Stat(zp + ".filedo-partial"); !os.IsNotExist(err) {
		t.Errorf("leftover partial after stream error: %v", err)
	}

	// CLI refusals and chain preflight refusal.
	extra := filepath.Join(root, "extra.txt")
	writeArchiveFixtureFile(t, extra, "x")
	list := filepath.Join(root, "names.txt")
	writeArchiveFixtureFile(t, list, extra+"|x.txt\n")
	for _, bad := range [][]string{
		{"archive", "add", zp, "--stdin", "--json"},
		{"archive", "add", zp, "--stdin=true", "--name-in-archive", "a.txt", "--json"},
		{"archive", "add", zp, "--stdin", "--name-in-archive", "a.txt", extra, "--json"},
		{"archive", "add", zp, "--stdin", "--name-in-archive", "a.txt", "--names-from", list, "--json"},
		{"archive", "add", zp, "--stdin", "--name-in-archive", "a.txt", "--from", zp, "--entry", "empty.txt", "--json"},
		{"archive", "add", zp, "--stdin", "--name-in-archive", "../up.txt", "--json"},
		{"archive", "add", zp, "--stdin", "--name-in-archive", "dir/", "--json"},
	} {
		if _, raw, code := runJSONDispatch(t, bad...); code != 10 {
			t.Errorf("%v: code=%d want 10 raw=%s", bad, code, raw)
		}
	}
	if err := preflightChainArchiveArgs([]string{"add", zp, "--stdin", "--name-in-archive", "a.txt"}); err == nil {
		t.Error("chain preflight accepted archive add --stdin")
	}
}
