//go:build windows

package main

import (
	"archive/zip"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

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
		{"a folder as the file", []string{"archive", "add", apks, filepath.Join(root, "in"), "--json"}, 10},
		{"a mask", []string{"archive", "add", apks, filepath.Join(root, "in", "*.txt"), "--json"}, 10},
		{"a sealed container", []string{"archive", "add", sealed, file, "--json"}, 10},
		{"a hostile entry name", []string{"archive", "add", apks, file, "--name-in-archive", "../up.txt", "--json"}, 10},
		{"a missing archive", []string{"archive", "add", filepath.Join(root, "none.apks"), file, "--json"}, 11},
		{"a missing file", []string{"archive", "add", apks, filepath.Join(root, "in", "none.txt"), "--json"}, 11},
		{"not a zip", []string{"archive", "add", notZip, file, "--json"}, 11},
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
