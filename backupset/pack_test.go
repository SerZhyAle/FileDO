package backupset

import (
	"archive/zip"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filedo/backupzip"
)

// The second root is another temporary folder: a test cannot count on a second
// drive.
func TestPackThreeFoldersAcrossTwoRoots(t *testing.T) {
	rootA, rootB := t.TempDir(), t.TempDir()
	dirs := []string{filepath.Join(rootA, "one"), filepath.Join(rootA, "two"), filepath.Join(rootB, "three")}
	writeFile(t, filepath.Join(dirs[0], "a.txt"), "alpha")
	writeFile(t, filepath.Join(dirs[0], ".env"), "SECRET=1")
	writeFile(t, filepath.Join(dirs[1], "sub", "b.txt"), "bravo!")
	if err := os.MkdirAll(dirs[2], 0o755); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	set, err := NewSet("three", now)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range dirs {
		set.Items = append(set.Items, Item{Kind: ItemKindDir, Path: d})
	}
	plan, err := Plan(set, PlanOptions{})
	if err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "three.zip")
	res, err := Pack(dst, plan, PackOptions{Level: 6, Now: now})
	if err != nil {
		t.Fatal(err)
	}

	m, err := ReadManifest(dst)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := IsSetArchive(dst); !ok || err != nil {
		t.Fatalf("IsSetArchive = %v, %v", ok, err)
	}
	if m.SchemaVersion != 1 || m.Format != ManifestFormat || m.SetName != "three" || !m.CreatedAt.Equal(now) {
		t.Fatalf("manifest header: %+v", m)
	}
	if m.ExcludedSummary != (ExcludedSummary{SecretExcluded: 1}) {
		t.Fatalf("summary: %+v", m.ExcludedSummary)
	}
	want := []struct {
		id           string
		files, bytes int64
	}{{"01_one", 1, 5}, {"02_two", 1, 6}, {"03_three", 0, 0}}
	if len(m.Items) != len(want) {
		t.Fatalf("items: %+v", m.Items)
	}
	for i, w := range want {
		it := m.Items[i]
		if it.ID != w.id || it.ZipPrefix != w.id+"/" || it.Files != w.files || it.Bytes != w.bytes ||
			it.Kind != ItemKindDir || it.OriginalPath != dirs[i] || it.PortablePath == "" {
			t.Fatalf("item %d: %+v", i, it)
		}
	}

	checked, err := backupzip.VerifyArchive(dst, backupzip.VerifyArchiveOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if checked.Files != 3 || checked.Files != res.Pack.Files || checked.SourceName != "three" {
		t.Fatalf("verify: %+v", checked)
	}
	zr, err := zip.OpenReader(dst)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	got := map[string]string{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		got[f.Name] = string(b)
	}
	if got["01_one/a.txt"] != "alpha" || got["02_two/sub/b.txt"] != "bravo!" {
		t.Fatalf("contents: %v", got)
	}
	if _, ok := got["03_three/"]; !ok {
		t.Fatalf("empty folder lost: %v", got)
	}
	if _, ok := got["01_one/.env"]; ok {
		t.Fatal("secret file was packed")
	}
}

func writeZip(t *testing.T, entries map[string]string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "x.zip")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zw := zip.NewWriter(f)
	for name, body := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(w, body); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestReadManifestRefuses(t *testing.T) {
	manifest := func(change func(*Manifest)) string {
		m := Manifest{SchemaVersion: 1, Format: ManifestFormat, SetName: "s", Items: []ManifestItem{
			{ID: "01_a", Kind: ItemKindDir, OriginalPath: `C:\a`, ZipPrefix: "01_a/"},
		}}
		change(&m)
		b, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	cases := map[string]string{
		"not json":       "{",
		"schema":         manifest(func(m *Manifest) { m.SchemaVersion = 2 }),
		"format":         manifest(func(m *Manifest) { m.Format = "other" }),
		"prefix escapes": manifest(func(m *Manifest) { m.Items[0].ZipPrefix = "../" }),
		"hostile id":     manifest(func(m *Manifest) { m.Items[0].ID, m.Items[0].ZipPrefix = "..", "../" }),
		"nested id":      manifest(func(m *Manifest) { m.Items[0].ID, m.Items[0].ZipPrefix = "a/b", "a/b/" }),
		"twin slots":     manifest(func(m *Manifest) { m.Items = append(m.Items, m.Items[0]) }),
	}
	for name, body := range cases {
		p := writeZip(t, map[string]string{ManifestEntryName: body})
		if _, err := ReadManifest(p); !errors.Is(err, ErrBadManifest) {
			t.Errorf("%s: %v", name, err)
		}
		if ok, err := IsSetArchive(p); ok || err == nil {
			t.Errorf("%s: IsSetArchive = %v, %v", name, ok, err)
		}
	}

	hostile := writeZip(t, map[string]string{ManifestEntryName: manifest(func(*Manifest) {}), "../evil.txt": "x"})
	if _, err := ReadManifest(hostile); !errors.Is(err, backupzip.ErrHostileEntry) {
		t.Errorf("hostile entry: %v", err)
	}
	plain := writeZip(t, map[string]string{"a.txt": "a"})
	if ok, err := IsSetArchive(plain); ok || err != nil {
		t.Errorf("plain zip: %v, %v", ok, err)
	}
}

func TestPortablePath(t *testing.T) {
	const profile = `C:\Users\u`
	local, roaming := profile+`\AppData\Local`, profile+`\AppData\Roaming`
	for in, want := range map[string]string{
		`c:\users\U\Documents`: `{USERPROFILE}\Documents`,
		local + `\App`:         `{LOCALAPPDATA}\App`,
		roaming:                `{APPDATA}`,
		`C:\Users\u2\x`:        `C:\Users\u2\x`,
	} {
		if got := portablePath(in, profile, local, roaming); !strings.EqualFold(got, want) {
			t.Errorf("%s: got %s, want %s", in, got, want)
		}
	}
}
