package backupzip

import (
	"archive/zip"
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filedo/fsx"
)

type seedEntry struct {
	name   string
	data   []byte
	method uint16
}

// seedZip writes a zip the way a foreign tool would: mixed stored and deflated
// entries, a folder entry, a comment.
func seedZip(t *testing.T, path, comment string, entries []seedEntry) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	if err := zw.SetComment(comment); err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		h := &zip.FileHeader{Name: e.name, Method: e.method, Modified: time.Date(2026, 1, 2, 3, 4, 6, 0, time.UTC)}
		w, err := zw.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasSuffix(e.name, "/") {
			if _, err := w.Write(e.data); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func defaultSeed() []seedEntry {
	return []seedEntry{
		{"META-INF/", nil, zip.Store},
		{"META-INF/MANIFEST.MF", []byte("Manifest-Version: 1.0\r\n"), zip.Deflate},
		{"classes.dex", bytes.Repeat([]byte("dex "), 5000), zip.Deflate},
		{"resources.arsc", noise(40 << 10), zip.Store},
		{"empty.txt", nil, zip.Store},
	}
}

func writeFile(t *testing.T, dir, name string, data []byte) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// rawOf is the stored form of every entry of a zip: its header facts and the
// bytes exactly as the zip keeps them.
type rawOf struct {
	name           string
	method         uint16
	crc            uint32
	comp, uncomp   uint64
	stored         []byte
	decodedContent []byte
}

func rawEntries(t *testing.T, path string) (list []rawOf, comment string) {
	t.Helper()
	zr, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	for _, f := range zr.File {
		r, err := f.OpenRaw()
		if err != nil {
			t.Fatal(err)
		}
		stored, err := io.ReadAll(r)
		if err != nil {
			t.Fatal(err)
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		dec, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatalf("%s does not decode: %v", f.Name, err)
		}
		list = append(list, rawOf{f.Name, f.Method, f.CRC32, f.CompressedSize64, f.UncompressedSize64, stored, dec})
	}
	return list, zr.Comment
}

func names(list []rawOf) []string {
	out := make([]string, len(list))
	for i, e := range list {
		out[i] = e.name
	}
	return out
}

func sameNames(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func leftovers(t *testing.T, dir string) []string {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range ents {
		if fsx.IsPartialName(e.Name()) {
			out = append(out, e.Name())
		}
	}
	return out
}

// TestAppendKeepsOrderAndEveryOldEntryByteIdentical is the owner's check one:
// two files added, the entries appear in the given order, and every other entry
// is byte-identical - header facts and stored bytes both.
func TestAppendKeepsOrderAndEveryOldEntryByteIdentical(t *testing.T) {
	dir := t.TempDir()
	zp := filepath.Join(dir, "out.apks")
	seedZip(t, zp, "built by a foreign tool", defaultSeed())
	before, _ := rawEntries(t, zp)

	z := writeFile(t, dir, "z-last-alphabetically.txt", []byte("zzz zzz zzz zzz zzz zzz"))
	a := writeFile(t, dir, "a-first-alphabetically.bin", noise(70<<10))
	res, err := Append(zp, []AppendItem{{Name: "z-last-alphabetically.txt", Path: z}, {Name: "a-first-alphabetically.bin", Path: a}}, AppendOptions{Level: -1})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Added) != 2 || len(res.Replaced) != 0 || res.Total != len(before)+2 || res.Existing != len(before) {
		t.Fatalf("result = %+v", res)
	}
	after, comment := rawEntries(t, zp)
	want := append(names(before), "z-last-alphabetically.txt", "a-first-alphabetically.bin")
	if !sameNames(names(after), want) {
		t.Fatalf("entries = %v, want %v", names(after), want)
	}
	if comment != "built by a foreign tool" {
		t.Errorf("comment = %q", comment)
	}
	for i, b := range before {
		g := after[i]
		if g.method != b.method || g.crc != b.crc || g.comp != b.comp || g.uncomp != b.uncomp || !bytes.Equal(g.stored, b.stored) {
			t.Errorf("entry %q changed: %+v != %+v", b.name, g, b)
		}
	}
	if !bytes.Equal(after[len(before)].decodedContent, []byte("zzz zzz zzz zzz zzz zzz")) {
		t.Error("the first new entry does not hold the file")
	}
	if got, _ := os.ReadFile(a); !bytes.Equal(after[len(before)+1].decodedContent, got) {
		t.Error("the second new entry does not hold the file")
	}
	if l := leftovers(t, dir); len(l) != 0 {
		t.Errorf("partial files left: %v", l)
	}
}

func TestAppendRefusesAnExistingNameAndChangesNothing(t *testing.T) {
	dir := t.TempDir()
	zp := filepath.Join(dir, "a.zip")
	seedZip(t, zp, "", defaultSeed())
	orig, _ := os.ReadFile(zp)
	f := writeFile(t, dir, "classes.dex", []byte("new"))
	for _, name := range []string{"classes.dex", "CLASSES.DEX"} {
		_, err := Append(zp, []AppendItem{{Name: name, Path: f}}, AppendOptions{Level: -1})
		var refused *RefusedError
		if !errors.As(err, &refused) || !strings.Contains(err.Error(), "--replace") {
			t.Fatalf("%s: err = %v, want a refusal that names --replace", name, err)
		}
	}
	if now, _ := os.ReadFile(zp); !bytes.Equal(now, orig) {
		t.Error("the zip changed although the append was refused")
	}
	if l := leftovers(t, dir); len(l) != 0 {
		t.Errorf("partial files left: %v", l)
	}
}

// TestAppendReplaceKeepsThePlaceOfTheOldEntry: the new file takes the entry's own
// position, so a jar's MANIFEST stays where readers expect it.
func TestAppendReplaceKeepsThePlaceOfTheOldEntry(t *testing.T) {
	dir := t.TempDir()
	zp := filepath.Join(dir, "a.jar")
	seedZip(t, zp, "", defaultSeed())
	before, _ := rawEntries(t, zp)
	mf := writeFile(t, dir, "mf", []byte("Manifest-Version: 2.0\r\n"))
	extra := writeFile(t, dir, "extra.txt", []byte("extra"))
	res, err := Append(zp, []AppendItem{{Name: "extra.txt", Path: extra}, {Name: "META-INF/MANIFEST.MF", Path: mf}}, AppendOptions{Level: -1, Replace: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Added) != 1 || len(res.Replaced) != 1 || res.Total != len(before)+1 {
		t.Fatalf("result = %+v", res)
	}
	after, _ := rawEntries(t, zp)
	want := append(names(before), "extra.txt")
	if !sameNames(names(after), want) {
		t.Fatalf("entries = %v, want %v", names(after), want)
	}
	if !bytes.Equal(after[1].decodedContent, []byte("Manifest-Version: 2.0\r\n")) {
		t.Errorf("the manifest was not replaced: %q", after[1].decodedContent)
	}
	for i, b := range before {
		if i == 1 {
			continue
		}
		if !bytes.Equal(after[i].stored, b.stored) || after[i].crc != b.crc {
			t.Errorf("entry %q changed", b.name)
		}
	}
}

func TestAppendRefusesNamesThatWouldNotRestore(t *testing.T) {
	dir := t.TempDir()
	zp := filepath.Join(dir, "a.zip")
	seedZip(t, zp, "", defaultSeed())
	f := writeFile(t, dir, "f", []byte("x"))
	for _, c := range []struct {
		name  string
		items []AppendItem
		why   string
	}{
		{"a folder of that name", []AppendItem{{Name: "META-INF", Path: f}}, "folder"},
		{"a parent that is a file", []AppendItem{{Name: "classes.dex/inner.txt", Path: f}}, "not a folder"},
		{"two files, one name", []AppendItem{{Name: "n.txt", Path: f}, {Name: "N.TXT", Path: f}}, "one entry name"},
		{"a file and its own parent", []AppendItem{{Name: "d/x", Path: f}, {Name: "d", Path: f}}, "folder"},
		{"a parent added in the same run", []AppendItem{{Name: "d", Path: f}, {Name: "d/x", Path: f}}, "same run"},
	} {
		_, err := Append(zp, c.items, AppendOptions{Level: -1, Replace: true})
		var refused *RefusedError
		if !errors.As(err, &refused) || !strings.Contains(err.Error(), c.why) {
			t.Errorf("%s: err = %v, want a refusal mentioning %q", c.name, err, c.why)
		}
	}
}

func TestEntryName(t *testing.T) {
	for in, want := range map[string]string{"a.txt": "a.txt", `dir\sub\a.txt`: "dir/sub/a.txt", " x/y.bin ": "x/y.bin", "con.txt": "con.txt"} {
		got, err := EntryName(in)
		if err != nil || got != want {
			t.Errorf("EntryName(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"", "/abs", `C:\x`, "../up", "a/../b", "dir/", "a:b"} {
		if got, err := EntryName(in); err == nil {
			t.Errorf("EntryName(%q) = %q, want a refusal", in, got)
		}
	}
}

func TestAppendRefusesTheZipItselfAndANonZip(t *testing.T) {
	dir := t.TempDir()
	zp := filepath.Join(dir, "a.zip")
	seedZip(t, zp, "", defaultSeed())
	if _, err := Append(zp, []AppendItem{{Name: "me.zip", Path: zp}}, AppendOptions{Level: -1}); err == nil || !strings.Contains(err.Error(), "the zip itself") {
		t.Errorf("adding the zip to itself: %v", err)
	}
	notZip := writeFile(t, dir, "plain.apks", []byte("this is not a zip at all"))
	f := writeFile(t, dir, "f", []byte("x"))
	if _, err := Append(notZip, []AppendItem{{Name: "f", Path: f}}, AppendOptions{Level: -1}); !errors.Is(err, zip.ErrFormat) {
		t.Errorf("a non-zip: err = %v, want zip.ErrFormat", err)
	}
	if b, _ := os.ReadFile(notZip); string(b) != "this is not a zip at all" {
		t.Error("the non-zip file was touched")
	}
}

// TestAppendStopAndLeftoverPartialLeaveTheOldZipAlone: a stop before the commit
// and a partial of an earlier run in the way both leave the old zip as it was.
func TestAppendStopAndLeftoverPartialLeaveTheOldZipAlone(t *testing.T) {
	dir := t.TempDir()
	zp := filepath.Join(dir, "a.zip")
	seedZip(t, zp, "", defaultSeed())
	orig, _ := os.ReadFile(zp)
	f := writeFile(t, dir, "big.bin", noise(3<<20))

	calls := 0
	_, err := Append(zp, []AppendItem{{Name: "big.bin", Path: f}}, AppendOptions{Level: -1, BufferSize: 64 << 10, Stop: func() bool { calls++; return calls > 8 }})
	if !errors.Is(err, ErrStopped) {
		t.Fatalf("err = %v, want ErrStopped", err)
	}
	if now, _ := os.ReadFile(zp); !bytes.Equal(now, orig) {
		t.Error("the zip changed on a stop")
	}
	if l := leftovers(t, dir); len(l) != 0 {
		t.Errorf("partial files left after a stop: %v", l)
	}

	if err := os.WriteFile(zp+fsx.PartialSuffix, []byte("earlier run"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = Append(zp, []AppendItem{{Name: "big.bin", Path: f}}, AppendOptions{Level: -1})
	var refused *RefusedError
	if !errors.As(err, &refused) || !strings.Contains(err.Error(), "left over") {
		t.Fatalf("err = %v, want a refusal about the leftover partial", err)
	}
	if b, _ := os.ReadFile(zp + fsx.PartialSuffix); string(b) != "earlier run" {
		t.Error("the leftover partial was touched")
	}
}

func TestAppendCommitFailureLeavesTheOldZip(t *testing.T) {
	dir := t.TempDir()
	zp := filepath.Join(dir, "a.zip")
	seedZip(t, zp, "", defaultSeed())
	orig, _ := os.ReadFile(zp)
	f := writeFile(t, dir, "f", []byte("x"))
	boom := errors.New("commit refused")
	_, err := Append(zp, []AppendItem{{Name: "f", Path: f}}, AppendOptions{Level: -1, Commit: func(pf *fsx.PartialFile) error { return boom }})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	if now, _ := os.ReadFile(zp); !bytes.Equal(now, orig) {
		t.Error("the zip changed although the commit failed")
	}
	if l := leftovers(t, dir); len(l) != 0 {
		t.Errorf("partial files left: %v", l)
	}
}

func TestAppendSameBytesAsStoreAndDeflate(t *testing.T) {
	dir := t.TempDir()
	data := bytes.Repeat([]byte("squeeze me "), 3000)
	f := writeFile(t, dir, "data.txt", data)
	var sizes [2]int64
	for i, level := range []int{0, 9} {
		zp := filepath.Join(dir, "l"+string(rune('0'+level))+".zip")
		seedZip(t, zp, "", defaultSeed()[:2])
		res, err := Append(zp, []AppendItem{{Name: "data.txt", Path: f}}, AppendOptions{Level: level})
		if err != nil {
			t.Fatal(err)
		}
		sizes[i] = res.Size
		list, _ := rawEntries(t, zp)
		last := list[len(list)-1]
		if !bytes.Equal(last.decodedContent, data) {
			t.Errorf("level %d: content differs", level)
		}
		if (level == 0) != (last.method == zip.Store) {
			t.Errorf("level %d: method = %d", level, last.method)
		}
	}
	if sizes[1] >= sizes[0] {
		t.Errorf("level 9 (%d B) is not smaller than store (%d B)", sizes[1], sizes[0])
	}
}

func TestPlanAppendWritesNothing(t *testing.T) {
	dir := t.TempDir()
	zp := filepath.Join(dir, "a.zip")
	seedZip(t, zp, "", defaultSeed())
	orig, _ := os.ReadFile(zp)
	f := writeFile(t, dir, "f.txt", []byte("12345"))
	plan, err := PlanAppend(zp, []AppendItem{{Name: "f.txt", Path: f}, {Name: "classes.dex", Path: f}}, AppendOptions{Replace: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Added) != 1 || len(plan.Replaced) != 1 || plan.AddedBytes != 10 || plan.Total != plan.Existing+1 {
		t.Errorf("plan = %+v", plan)
	}
	if now, _ := os.ReadFile(zp); !bytes.Equal(now, orig) {
		t.Error("PlanAppend changed the zip")
	}
	if l := leftovers(t, dir); len(l) != 0 {
		t.Errorf("PlanAppend left %v", l)
	}
}

func TestZipExtensions(t *testing.T) {
	for _, ok := range []string{"a.zip", "A.ZIP", "b.apk", "c.apks", "d.aab", "e.jar", "f.msix", "g.appx", `D:\x\y.Apks`} {
		if !HasZipExtension(ok) {
			t.Errorf("%q is not accepted", ok)
		}
	}
	for _, bad := range []string{"a.txt", "a", "a.fd-sec", "a.zip.bak", "a.7z", "a.tar"} {
		if HasZipExtension(bad) {
			t.Errorf("%q is accepted", bad)
		}
	}
}

func TestAppendFromZipPreservesDataAndTime(t *testing.T) {
	dir := t.TempDir()
	srcPath := filepath.Join(dir, "src.zip")
	wantTime := time.Date(2024, 7, 15, 10, 20, 30, 0, time.UTC)
	wantBytes := []byte{0x00, 0x01, 0x02, 'p', 'a', 'y', 'l', 'o', 'a', 'd', 0xfe, 0xff}

	// Build source zip with explicit modification time and both stored and deflated entries.
	sf, err := os.Create(srcPath)
	if err != nil {
		t.Fatal(err)
	}
	sw := zip.NewWriter(sf)
	for _, spec := range []struct {
		name   string
		data   []byte
		method uint16
	}{
		{"dir/keep.bin", wantBytes, zip.Deflate},
		{"meta/stamp.txt", []byte("stamped"), zip.Store},
		{"skip.txt", []byte("ignored"), zip.Deflate},
	} {
		h := &zip.FileHeader{Name: spec.name, Method: spec.method, Modified: wantTime}
		w, werr := sw.CreateHeader(h)
		if werr != nil {
			t.Fatal(werr)
		}
		if _, werr := w.Write(spec.data); werr != nil {
			t.Fatal(werr)
		}
	}
	if err := sw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := sf.Close(); err != nil {
		t.Fatal(err)
	}

	zr, err := zip.OpenReader(srcPath)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()

	dstPath := filepath.Join(dir, "dst.zip")
	items := []AppendItem{
		{Name: "dir/keep.bin", From: zr.File[0]},
		{Name: "renamed/stamp.txt", From: zr.File[1]},
	}
	plan, err := PlanAppend(dstPath, items, AppendOptions{Create: true})
	if err != nil {
		t.Fatalf("PlanAppend: %v", err)
	}
	if len(plan.Added) != 2 || plan.AddedBytes != int64(len(wantBytes)+len("stamped")) {
		t.Fatalf("unexpected plan: %+v", plan)
	}
	res, err := Append(dstPath, items, AppendOptions{Create: true})
	if err != nil {
		t.Fatalf("Append: %v", err)
	}
	if res.Total != 2 || res.AddedBytes != plan.AddedBytes {
		t.Fatalf("unexpected res: %+v", res)
	}

	got, err := zip.OpenReader(dstPath)
	if err != nil {
		t.Fatal(err)
	}
	defer got.Close()
	if len(got.File) != 2 {
		t.Fatalf("got %d entries, want 2", len(got.File))
	}
	for i, want := range []struct {
		name   string
		data   []byte
		method uint16
	}{
		{"dir/keep.bin", wantBytes, zip.Deflate},
		{"renamed/stamp.txt", []byte("stamped"), zip.Store},
	} {
		f := got.File[i]
		if f.Name != want.name {
			t.Errorf("entry %d name = %q, want %q", i, f.Name, want.name)
		}
		if f.Method != want.method {
			t.Errorf("entry %d method = %d, want %d", i, f.Method, want.method)
		}
		if !f.Modified.Equal(wantTime) {
			t.Errorf("entry %d modified = %v, want %v", i, f.Modified, wantTime)
		}
		rc, oerr := f.Open()
		if oerr != nil {
			t.Fatal(oerr)
		}
		b, rerr := io.ReadAll(rc)
		rc.Close()
		if rerr != nil {
			t.Fatal(rerr)
		}
		if !bytes.Equal(b, want.data) {
			t.Errorf("entry %d bytes = %x, want %x", i, b, want.data)
		}
	}
}

type failingReader struct {
	chunk []byte
	sent  bool
	err   error
	reads int
}

func (r *failingReader) Read(p []byte) (int, error) {
	r.reads++
	if !r.sent && len(r.chunk) > 0 {
		r.sent = true
		n := copy(p, r.chunk)
		return n, nil
	}
	return 0, r.err
}

type countingReader struct {
	r     io.Reader
	reads int
}

func (c *countingReader) Read(p []byte) (int, error) {
	c.reads++
	return c.r.Read(p)
}

func TestAppendFromReader(t *testing.T) {
	dir := t.TempDir()
	zp := filepath.Join(dir, "stream.zip")
	seedZip(t, zp, "keep comment", defaultSeed())
	before, _ := rawEntries(t, zp)

	payload := []byte{0x00, 0xff, 0x80, 'l', 'o', 'g', '\r', '\n', 'b', 'i', 'n'}
	wantTime := time.Date(2025, 3, 4, 5, 6, 8, 0, time.UTC)
	cr := &countingReader{r: bytes.NewReader(payload)}

	plan, err := PlanAppend(zp, []AppendItem{{Name: "logs/app.bin", Reader: cr, ModTime: wantTime}}, AppendOptions{})
	if err != nil {
		t.Fatalf("PlanAppend: %v", err)
	}
	if cr.reads != 0 || len(plan.Added) != 1 || plan.AddedBytes != 0 {
		t.Fatalf("PlanAppend consumed reader or wrong plan: reads=%d plan=%+v", cr.reads, plan)
	}

	res, err := Append(zp, []AppendItem{{Name: "logs/app.bin", Reader: cr, ModTime: wantTime}}, AppendOptions{Level: -1})
	if err != nil {
		t.Fatalf("Append: %v", err)
	}
	if res.AddedBytes != int64(len(payload)) || len(res.Added) != 1 || res.Total != len(before)+1 {
		t.Fatalf("unexpected res: %+v", res)
	}
	after, comment := rawEntries(t, zp)
	if comment != "keep comment" {
		t.Errorf("comment = %q", comment)
	}
	for i, b := range before {
		g := after[i]
		if g.method != b.method || g.crc != b.crc || g.comp != b.comp || g.uncomp != b.uncomp || !bytes.Equal(g.stored, b.stored) {
			t.Errorf("old entry %q changed", b.name)
		}
	}
	if last := after[len(after)-1]; last.name != "logs/app.bin" || !bytes.Equal(last.decodedContent, payload) {
		t.Fatalf("stream entry mismatch: %+v", last)
	}
	zr, err := zip.OpenReader(zp)
	if err != nil {
		t.Fatal(err)
	}
	if got := zr.File[len(zr.File)-1].Modified; !got.Equal(wantTime) {
		t.Errorf("stream entry modified = %v, want %v", got, wantTime)
	}
	zr.Close()

	// Empty stream and in-place replace.
	res, err = Append(zp, []AppendItem{{Name: "empty-stream.txt", Reader: bytes.NewReader(nil)}}, AppendOptions{Level: -1})
	if err != nil || res.AddedBytes != 0 {
		t.Fatalf("empty stream: res=%+v err=%v", res, err)
	}
	after, _ = rawEntries(t, zp)
	if last := after[len(after)-1]; last.name != "empty-stream.txt" || len(last.decodedContent) != 0 {
		t.Fatalf("empty stream entry mismatch: %+v", last)
	}

	repl := []byte("Manifest-Version: 3.0\r\n")
	res, err = Append(zp, []AppendItem{{Name: "META-INF/MANIFEST.MF", Reader: bytes.NewReader(repl)}}, AppendOptions{Level: -1, Replace: true})
	if err != nil || len(res.Replaced) != 1 || res.AddedBytes != int64(len(repl)) {
		t.Fatalf("replace stream: res=%+v err=%v", res, err)
	}
	after, _ = rawEntries(t, zp)
	if after[1].name != "META-INF/MANIFEST.MF" || !bytes.Equal(after[1].decodedContent, repl) {
		t.Fatalf("replaced stream entry mismatch: %+v", after[1])
	}

	// Read error and stop leave old zip untouched and remove partial.
	orig, _ := os.ReadFile(zp)
	boom := errors.New("stream failed")
	if _, err := Append(zp, []AppendItem{{Name: "bad.bin", Reader: &failingReader{chunk: []byte("part"), err: boom}}}, AppendOptions{Level: -1}); !errors.Is(err, boom) {
		t.Fatalf("read error: got %v, want %v", err, boom)
	}
	if now, _ := os.ReadFile(zp); !bytes.Equal(now, orig) {
		t.Error("zip changed on stream error")
	}
	if l := leftovers(t, dir); len(l) != 0 {
		t.Errorf("partial left on stream error: %v", l)
	}

	calls := 0
	if _, err := Append(zp, []AppendItem{{Name: "stopped.bin", Reader: bytes.NewReader(noise(256 << 10))}}, AppendOptions{
		Level: -1, BufferSize: 32 << 10, Stop: func() bool { calls++; return calls > 2 },
	}); !errors.Is(err, ErrStopped) {
		t.Fatalf("stop: got %v, want ErrStopped", err)
	}
	if now, _ := os.ReadFile(zp); !bytes.Equal(now, orig) {
		t.Error("zip changed on stream stop")
	}
	if l := leftovers(t, dir); len(l) != 0 {
		t.Errorf("partial left on stream stop: %v", l)
	}

	// Create mode with stream error creates neither zip nor partial.
	freshZip := filepath.Join(dir, "never.zip")
	if _, err := Append(freshZip, []AppendItem{{Name: "x.txt", Reader: &failingReader{chunk: []byte("hi"), err: boom}}}, AppendOptions{Create: true}); !errors.Is(err, boom) {
		t.Fatalf("create read error: got %v, want %v", err, boom)
	}
	if _, err := os.Stat(freshZip); !os.IsNotExist(err) {
		t.Errorf("target zip exists after failed create: %v", err)
	}
	if l := leftovers(t, dir); len(l) != 0 {
		t.Errorf("partial left after failed create: %v", l)
	}

	// Source validation rejects ambiguous or folder stream items.
	f := writeFile(t, dir, "f.txt", []byte("x"))
	for _, it := range []AppendItem{
		{Name: "a", Path: f, Reader: bytes.NewReader(nil)},
		{Name: "b", Dir: true, Reader: bytes.NewReader(nil)},
		{Name: "c"},
	} {
		if _, err := planAppend(nil, []AppendItem{it}, false); err == nil {
			t.Errorf("planAppend accepted invalid item %+v", it)
		}
	}
}
