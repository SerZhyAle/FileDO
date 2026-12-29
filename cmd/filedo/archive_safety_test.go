//go:build windows

package main

import (
	"archive/zip"
	"bytes"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filedo/statedir"
)

// writeHostileZip holds one plain file, one Unix symlink, one encrypted-flag
// entry and one entry that expands far more than 10 times.
func writeHostileZip(t *testing.T, path string) {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	add := func(h *zip.FileHeader, content string) {
		e, err := w.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	add(&zip.FileHeader{Name: "plain.txt", Method: zip.Store}, "plain")
	add(&zip.FileHeader{Name: "link", Method: zip.Store, CreatorVersion: 3 << 8, ExternalAttrs: 0xA1FF0000}, "plain.txt")
	add(&zip.FileHeader{Name: "secret.bin", Method: zip.Store, Flags: 1}, "xxxx")
	add(&zip.FileHeader{Name: "bomb.txt", Method: zip.Deflate}, strings.Repeat("a", 100000))
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestArchiveListSecurityFields(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	z := filepath.Join(t.TempDir(), "h.zip")
	writeHostileZip(t, z)
	ans, raw, code := runJSONDispatch(t, "archive", "list", z, "--json")
	rows, _ := ans.Data["entries"].([]interface{})
	if code != 0 || len(rows) != 4 {
		t.Fatalf("code=%d raw=%s", code, raw)
	}
	for i, want := range []struct{ link, encrypted bool }{{}, {link: true}, {encrypted: true}, {}} {
		row := rows[i].(map[string]interface{})
		if row["isLink"] != want.link || row["encrypted"] != want.encrypted || row["split"] != false {
			t.Errorf("row %d = %v", i, row)
		}
	}
	if got := rows[1].(map[string]interface{})["externalAttributes"]; got != float64(0xA1FF0000) {
		t.Errorf("externalAttributes = %v", got)
	}
}

func TestArchiveExtractSafetyFlagsWriteNothing(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	root := t.TempDir()
	z := filepath.Join(root, "h.zip")
	writeHostileZip(t, z)
	dest := filepath.Join(root, "out")
	one := filepath.Join(root, "one.bin")
	for _, c := range []struct {
		args []string
		code string
	}{
		{[]string{"to", dest, "--reject-links"}, reasonLinkEntry},
		{[]string{"to", dest, "--max-ratio", "10"}, reasonRatioExceeded},
		{[]string{"to", dest, "--reject-links", "--dry-run"}, reasonLinkEntry},
		{[]string{"--entry", "link", "--out", one, "--reject-links"}, reasonLinkEntry},
		{[]string{"--entry", "bomb.txt", "--out", one, "--max-ratio=10"}, reasonRatioExceeded},
	} {
		args := append([]string{"archive", "extract", z}, c.args...)
		ans, raw, code := runJSONDispatch(t, append(args, "--json")...)
		if code != 12 || !strings.Contains(raw, `"reasonCode":"`+c.code+`"`) || ans.Numbers["refusedEntries"] != float64(1) {
			t.Errorf("%v: code=%d raw=%s", c.args, code, raw)
		}
		for _, p := range []string{dest, one} {
			if _, err := os.Lstat(p); !os.IsNotExist(err) {
				t.Fatalf("%v wrote %s", c.args, p)
			}
		}
	}
	// What the flags do not name is extracted as before.
	_, raw, code := runJSONDispatch(t, "archive", "extract", z, "to", dest, "--entry", "plain.txt", "--reject-links", "--max-ratio", "10", "--json")
	if code != 0 {
		t.Fatalf("code=%d raw=%s", code, raw)
	}
}

func TestArchiveSafetyParsingAndRules(t *testing.T) {
	for _, bad := range [][]string{
		{"list", "a.zip", "--reject-links"},
		{"extract", "a.zip", "to", "d", "--max-ratio", "0"},
		{"extract", "a.zip", "--entry", "x", "--text", "--reject-links"},
	} {
		if _, err := parseArchiveEntryArgs(bad); err == nil {
			t.Errorf("%v was accepted", bad)
		}
	}
	for _, c := range []struct {
		u, p uint64
		want bool
	}{{100, 10, false}, {101, 10, true}, {1, 0, true}, {0, 0, false}, {1<<64 - 1, 1, true}} {
		if got := ratioExceeds(c.u, c.p, 10); got != c.want {
			t.Errorf("ratioExceeds(%d, %d) = %v", c.u, c.p, got)
		}
	}
	z := filepath.Join(t.TempDir(), "split.zip")
	end := make([]byte, 22)
	copy(end, "PK\x05\x06")
	end[4], end[6] = 1, 1
	if err := os.WriteFile(z, end, 0o644); err != nil {
		t.Fatal(err)
	}
	if !zipIsSplit(z) {
		t.Error("a second volume was not seen as split")
	}
	// FILEDO-1620 point 3: nohist beside pe: is not a second password.
	o, err := parseFdsecArgs([]string{"pe:VAR", "nohist"}, "verify")
	if err != nil || o.credVal != "VAR" {
		t.Errorf("verify pe:VAR nohist: %+v %v", o, err)
	}
}

type fakeArchiveEntry struct {
	name    string
	dir     bool
	size    uint64
	hasSize bool
	packed  uint64
	hasPack bool
	crc     uint32
	hasCRC  bool
	mod     time.Time
	ext     uint32
	winAttr uint32
	link    bool
	enc     bool
	split   bool
	data    string
}

func (f *fakeArchiveEntry) Name() string               { return f.name }
func (f *fakeArchiveEntry) IsDir() bool                { return f.dir }
func (f *fakeArchiveEntry) UncompressedSize() uint64   { return f.size }
func (f *fakeArchiveEntry) HasUncompressedSize() bool  { return f.hasSize }
func (f *fakeArchiveEntry) CompressedSize() uint64     { return f.packed }
func (f *fakeArchiveEntry) HasCompressedSize() bool    { return f.hasPack }
func (f *fakeArchiveEntry) CRC32() uint32              { return f.crc }
func (f *fakeArchiveEntry) HasCRC32() bool             { return f.hasCRC }
func (f *fakeArchiveEntry) Modified() time.Time        { return f.mod }
func (f *fakeArchiveEntry) ExternalAttributes() uint32 { return f.ext }
func (f *fakeArchiveEntry) WindowsAttrs() uint32       { return f.winAttr }
func (f *fakeArchiveEntry) IsLink() bool               { return f.link }
func (f *fakeArchiveEntry) Encrypted() bool            { return f.enc }
func (f *fakeArchiveEntry) Split() bool                { return f.split }
func (f *fakeArchiveEntry) Open() (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader(f.data)), nil
}

type fakeArchiveReader struct {
	entries    []archiveEntry
	split      bool
	totalBytes int64
}

func (r *fakeArchiveReader) Entries() []archiveEntry           { return r.entries }
func (r *fakeArchiveReader) IsSplit() bool                     { return r.split }
func (r *fakeArchiveReader) TotalArchiveBytes() (int64, error) { return r.totalBytes, nil }
func (r *fakeArchiveReader) Close() error                      { return nil }

func TestArchiveRatioBudgetAndUnknownSizeEntry(t *testing.T) {
	// Exact integer overflow saturation.
	if b := newArchiveRatioBudget(10, "big.7z", math.MaxInt64); b.maxBytes != math.MaxUint64 {
		t.Fatalf("overflow maxBytes = %d, want MaxUint64", b.maxBytes)
	}
	if b := newArchiveRatioBudget(0, "any.7z", 10); b != nil {
		t.Fatalf("limit 0 returned non-nil budget")
	}

	// Unknown-size entry passes preflight (cannot check ratio from headers),
	// then streaming budget stops decompression before writing past limit*totalBytes.
	e := &fakeArchiveEntry{name: "solid.bin", data: strings.Repeat("A", 120)}
	ar := &fakeArchiveReader{entries: []archiveEntry{e}, totalBytes: 10}
	o := &archiveEntryOpts{sub: "extract", maxRatio: 10}
	budget, err := checkArchiveSafety(o, ar, "solid.7z", []archiveEntry{e})
	if err != nil || budget == nil || budget.maxBytes != 100 {
		t.Fatalf("checkArchiveSafety: budget=%+v err=%v", budget, err)
	}
	rc, _ := e.Open()
	defer rc.Close()
	run := &archiveExtractRun{ratioBudget: budget}
	var out bytes.Buffer
	_, rerr := copyArchiveEntry(&out, archiveReader{r: rc, run: run, entryName: e.Name()}, e)
	if !isRatioExceededErr(rerr) || budget.refusedEntry != "solid.bin" {
		t.Fatalf("expected ratio-exceeded refusal, got err=%v refused=%q", rerr, budget.refusedEntry)
	}
	if out.Len() > 100 {
		t.Fatalf("wrote %d bytes past streaming budget 100", out.Len())
	}

	// Unknown-size link entry is still refused by --reject-links.
	link := &fakeArchiveEntry{name: "lnk", link: true}
	if _, lerr := checkArchiveSafety(&archiveEntryOpts{sub: "extract", rejectLinks: true}, ar, "solid.7z", []archiveEntry{link}); jsonRefusalReason(lerr) != reasonLinkEntry {
		t.Fatalf("expected link-entry refusal, got %v", lerr)
	}

	// Unknown-size text read is still bounded by --max-bytes.
	big := &fakeArchiveEntry{name: "huge.txt", data: strings.Repeat("x", 64)}
	if _, _, _, _, terr := readArchiveTextEntry(big, "", 32, 32); jsonRefusalReason(terr) != reasonFileTooLarge {
		t.Fatalf("expected file-too-large refusal for unknown-size text entry, got %v", terr)
	}
}
