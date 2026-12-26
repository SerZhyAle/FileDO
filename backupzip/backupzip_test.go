package backupzip

import (
	"archive/zip"
	"bytes"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filedo/fsx"
)

func writeTree(t *testing.T, root string, files map[string][]byte) {
	t.Helper()
	for rel, b := range files {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func readTree(t *testing.T, root string) map[string][]byte {
	t.Helper()
	out := map[string][]byte{}
	err := filepath.Walk(root, func(p string, fi os.FileInfo, err error) error {
		if err != nil || fi.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		b, rerr := os.ReadFile(p)
		out[filepath.ToSlash(rel)] = b
		return rerr
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func noise(n int) []byte {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return b
}

// TestRoundTrip packs a tree and restores it byte for byte, the empty folder
// included, with the source name in the comment and never a path.
func TestRoundTrip(t *testing.T) {
	src := filepath.Join(t.TempDir(), "Photos")
	files := map[string][]byte{
		"a.txt":              bytes.Repeat([]byte("text compresses well "), 4000),
		"sub/b.bin":          noise(300 << 10),
		"sub/deeper/с.txt":   []byte("a non-ASCII name"),
		"sub/empty-file.dat": {},
	}
	writeTree(t, src, files)
	if err := os.MkdirAll(filepath.Join(src, "empty-dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	w, err := Walk(src, WalkOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if w.Files != 4 {
		t.Fatalf("walk found %d files, want 4", w.Files)
	}
	dst := filepath.Join(t.TempDir(), "Photos-2611101530.zip")
	res, err := Pack(dst, w, PackOptions{Level: 6, Name: "Photos"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Path != dst || res.Files != 4 {
		t.Fatalf("pack result %+v", res)
	}
	if _, err := os.Stat(dst + "." + "filedo-partial"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the partial file is still there: %v", err)
	}
	zr, err := zip.OpenReader(dst)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	if got := SourceName(zr.Comment); got != "Photos" {
		t.Fatalf("recorded name %q, want Photos", got)
	}
	if strings.Contains(zr.Comment, string(filepath.Separator)) {
		t.Fatalf("the comment carries a path: %q", zr.Comment)
	}
	entries, err := ScreenEntries(zr.File)
	if err != nil {
		t.Fatal(err)
	}
	back := filepath.Join(t.TempDir(), "back")
	if err := os.Mkdir(back, 0o755); err != nil {
		t.Fatal(err)
	}
	n, _, err := Unpack(back, entries, UnpackOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if n != 4 {
		t.Fatalf("unpacked %d files, want 4", n)
	}
	got := readTree(t, back)
	for rel, want := range files {
		if !bytes.Equal(got[rel], want) {
			t.Errorf("%s differs after the round trip", rel)
		}
	}
	if fi, err := os.Stat(filepath.Join(back, "empty-dir")); err != nil || !fi.IsDir() {
		t.Errorf("the empty folder was not restored: %v", err)
	}
}

// TestPackNeverReplaces is the no-replace write of spec 3.3.
func TestPackNeverReplaces(t *testing.T) {
	src := t.TempDir()
	writeTree(t, src, map[string][]byte{"a.txt": []byte("x")})
	w, err := Walk(src, WalkOptions{})
	if err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "taken.zip")
	if err := os.WriteFile(dst, []byte("keep me"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Pack(dst, w, PackOptions{Level: 1, Name: "x"}); err == nil {
		t.Fatal("Pack wrote over an existing file")
	}
	if b, _ := os.ReadFile(dst); string(b) != "keep me" {
		t.Fatal("the existing file was changed")
	}
}

func TestPackNeverReplacesExistingPartial(t *testing.T) {
	dst := filepath.Join(t.TempDir(), "backup.zip")
	partial := dst + ".filedo-partial"
	if err := os.WriteFile(partial, []byte("keep me"), 0o644); err != nil {
		t.Fatal(err)
	}
	registered := false
	_, err := Pack(dst, Walked{}, PackOptions{Level: 0, Name: "x", RegisterCleanup: func(func()) func() {
		registered = true
		return func() {}
	}})
	if err == nil || registered {
		t.Fatalf("existing partial was accepted or registered for cleanup: %v", err)
	}
	if b, err := os.ReadFile(partial); err != nil || string(b) != "keep me" {
		t.Fatalf("existing partial changed: %q, %v", b, err)
	}
}

// TestPackStopLeavesNothing: a stop ends with ErrStopped and no file under
// the final name or the partial one (spec 3.7).
func TestPackStopLeavesNothing(t *testing.T) {
	src := t.TempDir()
	writeTree(t, src, map[string][]byte{"a.bin": noise(3 << 20), "b.bin": noise(3 << 20)})
	w, err := Walk(src, WalkOptions{})
	if err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "stopped.zip")
	calls := 0
	_, err = Pack(dst, w, PackOptions{Level: 1, Name: "x", Stop: func() bool { calls++; return calls > 3 }})
	if !errors.Is(err, ErrStopped) {
		t.Fatalf("want ErrStopped, got %v", err)
	}
	for _, p := range []string{dst, dst + ".filedo-partial"} {
		if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s is left after a stop", p)
		}
	}
}

func TestPackStopAfterLastEntryLeavesNothing(t *testing.T) {
	dst := filepath.Join(t.TempDir(), "empty.zip")
	_, err := Pack(dst, Walked{}, PackOptions{Level: 0, Name: "empty", Stop: func() bool { return true }})
	if !errors.Is(err, ErrStopped) {
		t.Fatalf("want ErrStopped, got %v", err)
	}
	for _, p := range []string{dst, dst + ".filedo-partial"} {
		if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s is left after a stop: %v", p, err)
		}
	}
}

// TestPackKeepLeavesThePartialName: the intermediate zip of a sealed backup
// never carries the final name.
func TestPackKeepLeavesThePartialName(t *testing.T) {
	src := t.TempDir()
	writeTree(t, src, map[string][]byte{"a.txt": []byte("x")})
	w, _ := Walk(src, WalkOptions{})
	dst := filepath.Join(t.TempDir(), "sealed.zip")
	res, err := Pack(dst, w, PackOptions{Level: 1, Name: "x", Keep: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.Path != dst+".filedo-partial" {
		t.Fatalf("Keep returned %s", res.Path)
	}
	if _, err := os.Stat(dst); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("Keep committed the final name")
	}
}

// TestPackKeepBesideATakenName: a sealed backup whose intermediate zip would
// share its name with a plain backup of the same minute still packs, and the
// plain backup is left exactly as it was (the operations run found this).
func TestPackKeepBesideATakenName(t *testing.T) {
	src := t.TempDir()
	writeTree(t, src, map[string][]byte{"a.txt": []byte("x")})
	w, _ := Walk(src, WalkOptions{})
	dst := filepath.Join(t.TempDir(), "src-2611110234.zip")
	if err := os.WriteFile(dst, []byte("plain backup"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := Pack(dst, w, PackOptions{Level: 1, Name: "x", Keep: true})
	if err != nil {
		t.Fatalf("Keep refused beside a taken final name: %v", err)
	}
	defer os.Remove(res.Path)
	if got, _ := os.ReadFile(dst); string(got) != "plain backup" {
		t.Fatal("the plain backup at the final name was changed")
	}
	if _, err := Pack(dst, w, PackOptions{Level: 1, Name: "x"}); err == nil {
		t.Fatal("without Keep a taken final name must still be refused")
	}
}

// TestWalkLinks: a link refuses the walk naming it, unless SkipLinks lists it
// instead (D7).
func TestWalkLinks(t *testing.T) {
	src := t.TempDir()
	writeTree(t, src, map[string][]byte{"a.txt": []byte("x"), "link/inside.txt": []byte("y")})
	isLink := func(p string) bool { return filepath.Base(p) == "link" }
	_, err := Walk(src, WalkOptions{IsLink: isLink})
	var le *LinkError
	if !errors.As(err, &le) || filepath.Base(le.Path) != "link" {
		t.Fatalf("want a LinkError naming link, got %v", err)
	}
	w, err := Walk(src, WalkOptions{IsLink: isLink, SkipLinks: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(w.SkippedLinks) != 1 || w.SkippedLinks[0] != "link" || w.Files != 1 {
		t.Fatalf("skip-links walk: %+v", w)
	}
}

// TestWalkSkipsSystemFilesAtTheRootOnly (D6).
func TestWalkSkipsSystemFilesAtTheRootOnly(t *testing.T) {
	src := t.TempDir()
	writeTree(t, src, map[string][]byte{"pagefile.sys": []byte("p"), "sub/pagefile.sys": []byte("q"), "a.txt": []byte("a")})
	w, err := Walk(src, WalkOptions{SkipSystem: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(w.SkippedSystem) != 1 || w.Files != 2 {
		t.Fatalf("system skip: %+v", w)
	}
}

// TestChooseLevel is the rule the Q3 measurements froze.
func TestChooseLevel(t *testing.T) {
	cases := []struct {
		name   string
		saving map[int]float64
		want   int
	}{
		{"media", map[int]float64{1: -5.1, 6: 0.3, 9: 0.3}, 0},
		{"text, level 6 adds a lot, 9 nothing", map[int]float64{1: 29.6, 6: 37.5, 9: 37.5}, 6},
		{"sources, 9 adds under a point", map[int]float64{1: 33.9, 6: 43.7, 9: 44.4}, 6},
		{"9 adds a point", map[int]float64{1: 30, 6: 40, 9: 41}, 9},
		{"6 adds under a point", map[int]float64{1: 70, 6: 70.5, 9: 75}, 1},
		{"deadline after level 1", map[int]float64{1: 40}, 1},
		{"deadline after level 1, media", map[int]float64{1: 1}, 0},
		{"nothing measured", map[int]float64{}, 6},
	}
	for _, c := range cases {
		if got := chooseLevel(ProbeResult{SampleBytes: 1, Saving: c.saving}); got != c.want {
			t.Errorf("%s: level %d, want %d", c.name, got, c.want)
		}
	}
	if got := chooseLevel(ProbeResult{}); got != 0 {
		t.Errorf("empty sample: level %d, want 0", got)
	}
}

// TestProbeMediaAndText: incompressible content stores, text compresses, and
// the probe ends inside its deadline.
func TestProbeMediaAndText(t *testing.T) {
	media := t.TempDir()
	writeTree(t, media, map[string][]byte{"a.jpg": noise(2 << 20), "b.mp4": noise(2 << 20)})
	text := t.TempDir()
	writeTree(t, text, map[string][]byte{"a.txt": bytes.Repeat([]byte("the quick brown fox jumps over the lazy dog, "), 50000)})
	for _, c := range []struct {
		dir  string
		zero bool
	}{{media, true}, {text, false}} {
		w, err := Walk(c.dir, WalkOptions{})
		if err != nil {
			t.Fatal(err)
		}
		p, err := Probe(w, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if (p.Level == 0) != c.zero {
			t.Errorf("%s: level %d", c.dir, p.Level)
		}
		if p.Seconds > ProbeDeadline.Seconds() {
			t.Errorf("the probe took %.1f s", p.Seconds)
		}
	}
}

// TestProbeDeadline: a clock past the deadline stops the probe and it still
// answers.
func TestProbeDeadline(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, map[string][]byte{"a.txt": bytes.Repeat([]byte("abc "), 10000)})
	w, _ := Walk(dir, WalkOptions{})
	saved := probeClock
	defer func() { probeClock = saved }()
	start := time.Now()
	calls := 0
	probeClock = func() time.Time {
		calls++
		if calls > 3 {
			return start.Add(time.Minute)
		}
		return start
	}
	p, err := Probe(w, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !p.TimedOut {
		t.Fatal("the probe did not report its deadline")
	}
}

// TestScreenEntriesRefusesHostileNames is the hostile-vector set of spec 3.6:
// every one refuses the whole archive.
func TestScreenEntriesRefusesHostileNames(t *testing.T) {
	hostile := []string{
		"../x", "a/../../x", `..\x`, `a\..\..\x`, "/abs", `\abs`, "C:/x", `C:\x`, "c:x",
		"//server/share/x", `\\server\share\x`, "a/./b", "a//b", "trail.", "trail ", "a:stream", "a\x01b", "q?", "a*b", `a"b`, "a|b", "a<b", "a>b",
	}
	for _, name := range hostile {
		zr := zipOf(t, []string{"ok.txt", name})
		if _, err := ScreenEntries(zr.File); !errors.Is(err, ErrHostileEntry) {
			t.Errorf("%q was not refused: %v", name, err)
		}
	}
	for _, pair := range [][]string{{"A.txt", "a.TXT"}, {"x", "x/y"}, {"Dir/a", "dir"}} {
		zr := zipOf(t, pair)
		if _, err := ScreenEntries(zr.File); !errors.Is(err, ErrHostileEntry) {
			t.Errorf("%q was not refused as one name: %v", pair, err)
		}
	}
	zr := zipOf(t, []string{"dir/", "dir/a.txt", "DIR/b.txt", "con-not-reserved.txt", "nul2.txt",
		// written as ordinary files (FILEDO-1177)
		"CON", "con.txt", "a/NUL", "LPT1.log", "aux.tar.gz"})
	if _, err := ScreenEntries(zr.File); err != nil {
		t.Errorf("an ordinary archive was refused: %v", err)
	}
}

// TestUnpackDamagedEntry: a byte flipped inside a stored entry is the
// archive's checksum failure, a judgement about the archive.
func TestUnpackDamagedEntry(t *testing.T) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	fw, _ := zw.CreateHeader(&zip.FileHeader{Name: "a.bin", Method: zip.Store})
	payload := bytes.Repeat([]byte{0x41}, 4096)
	_, _ = fw.Write(payload)
	_ = zw.Close()
	b := buf.Bytes()
	i := bytes.Index(b, payload)
	b[i+100] ^= 0xFF
	zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	s, err := ScreenEntries(zr.File)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if _, _, err := Unpack(root, s, UnpackOptions{}); !errors.Is(err, ErrChecksum) {
		t.Fatalf("want ErrChecksum, got %v", err)
	}
}

func TestUnpackStoppedAfterLastEntry(t *testing.T) {
	zr := zipOf(t, []string{"last.txt"})
	entries, err := ScreenEntries(zr.File)
	if err != nil {
		t.Fatal(err)
	}
	stopped := false
	_, _, err = Unpack(t.TempDir(), entries, UnpackOptions{
		Stop:     func() bool { return stopped },
		Progress: func(_, _ int64) { stopped = true },
	})
	if !errors.Is(err, ErrStopped) {
		t.Fatalf("stop during the last entry: got %v, want ErrStopped", err)
	}
}

func zipOf(t *testing.T, names []string) *zip.Reader {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, n := range names {
		w, err := zw.CreateHeader(&zip.FileHeader{Name: n, Method: zip.Store})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasSuffix(n, "/") {
			_, _ = w.Write([]byte("x"))
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	// With GODEBUG zipinsecurepath=0 the reader also reports a name it finds
	// insecure; the archive is still read, and the screening is what refuses.
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil && !errors.Is(err, zip.ErrInsecurePath) {
		t.Fatal(err)
	}
	return zr
}

func TestIncludeRootRoundTrip(t *testing.T) {
	for _, workers := range []int{1, 2} {
		src := filepath.Join(t.TempDir(), "Photos")
		files := map[string][]byte{
			"a.txt":     bytes.Repeat([]byte("hello world "), 100),
			"sub/b.txt": []byte("nested"),
		}
		writeTree(t, src, files)
		if err := os.MkdirAll(filepath.Join(src, "empty-dir"), 0o755); err != nil {
			t.Fatal(err)
		}
		fi, err := os.Stat(src)
		if err != nil {
			t.Fatal(err)
		}
		w, err := Walk(src, WalkOptions{})
		if err != nil {
			t.Fatal(err)
		}
		dst := filepath.Join(t.TempDir(), "Photos.zip")
		res, err := Pack(dst, w, PackOptions{
			Level:       6,
			Name:        "Photos",
			IncludeRoot: true,
			RootModTime: fi.ModTime(),
			Workers:     workers,
		})
		if err != nil {
			t.Fatalf("workers=%d pack: %v", workers, err)
		}
		if res.Files != 2 {
			t.Fatalf("workers=%d packed %d files, want 2", workers, res.Files)
		}
		if err := Verify(dst, res.Files, res.Bytes, nil); err != nil {
			t.Fatalf("workers=%d verify: %v", workers, err)
		}

		zr, err := zip.OpenReader(dst)
		if err != nil {
			t.Fatal(err)
		}
		name, includeRoot := ParseComment(zr.Comment)
		if name != "Photos" || !includeRoot {
			zr.Close()
			t.Fatalf("workers=%d ParseComment(%q) = (%q, %v), want (Photos, true)", workers, zr.Comment, name, includeRoot)
		}
		if got := SourceName(zr.Comment); got != "Photos" {
			zr.Close()
			t.Fatalf("workers=%d SourceName(%q) = %q, want Photos", workers, zr.Comment, got)
		}
		seen := map[string]bool{}
		for _, f := range zr.File {
			seen[f.Name] = true
		}
		for _, want := range []string{"Photos/", "Photos/a.txt", "Photos/sub/", "Photos/sub/b.txt", "Photos/empty-dir/"} {
			if !seen[want] {
				zr.Close()
				t.Fatalf("workers=%d missing entry %q in %v", workers, want, seen)
			}
		}

		entries, err := ScreenEntries(zr.File)
		if err != nil {
			zr.Close()
			t.Fatal(err)
		}
		entries = StripRootPrefix(entries, name)
		back := filepath.Join(t.TempDir(), "Photos")
		if err := os.Mkdir(back, 0o755); err != nil {
			zr.Close()
			t.Fatal(err)
		}
		n, _, err := Unpack(back, entries, UnpackOptions{})
		zr.Close()
		if err != nil {
			t.Fatalf("workers=%d unpack: %v", workers, err)
		}
		if n != 2 {
			t.Fatalf("workers=%d unpacked %d files, want 2", workers, n)
		}
		got := readTree(t, back)
		for rel, want := range files {
			if !bytes.Equal(got[rel], want) {
				t.Errorf("workers=%d %s differs after round trip", workers, rel)
			}
		}
		if _, err := os.Stat(filepath.Join(back, "Photos")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("workers=%d doubled Photos/Photos folder exists", workers)
		}
		if efi, err := os.Stat(filepath.Join(back, "empty-dir")); err != nil || !efi.IsDir() {
			t.Errorf("workers=%d empty-dir missing after restore: %v", workers, err)
		}
	}
}

func TestIncludeRootEmptyDirAndNestedSameName(t *testing.T) {
	// Empty dir still carries the root directory entry.
	empty := filepath.Join(t.TempDir(), "Empty")
	if err := os.Mkdir(empty, 0o755); err != nil {
		t.Fatal(err)
	}
	w, err := Walk(empty, WalkOptions{})
	if err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "Empty.zip")
	if _, err := Pack(dst, w, PackOptions{Level: 0, Name: "Empty", IncludeRoot: true}); err != nil {
		t.Fatal(err)
	}
	zr, err := zip.OpenReader(dst)
	if err != nil {
		t.Fatal(err)
	}
	if len(zr.File) != 1 || zr.File[0].Name != "Empty/" {
		zr.Close()
		t.Fatalf("empty include-root zip entries = %v, want [Empty/]", zr.File)
	}
	entries, err := ScreenEntries(zr.File)
	zr.Close()
	if err != nil {
		t.Fatal(err)
	}
	if stripped := StripRootPrefix(entries, "Empty"); len(stripped) != 0 {
		t.Fatalf("StripRootPrefix on empty root dir left %d entries", len(stripped))
	}

	// Genuine nested same-name folder Photos/Photos/inner.txt keeps inner Photos/.
	nested := filepath.Join(t.TempDir(), "Photos")
	writeTree(t, nested, map[string][]byte{"Photos/inner.txt": []byte("deep")})
	w2, err := Walk(nested, WalkOptions{})
	if err != nil {
		t.Fatal(err)
	}
	dst2 := filepath.Join(t.TempDir(), "Nested.zip")
	if _, err := Pack(dst2, w2, PackOptions{Level: 1, Name: "Photos", IncludeRoot: true}); err != nil {
		t.Fatal(err)
	}
	zr2, err := zip.OpenReader(dst2)
	if err != nil {
		t.Fatal(err)
	}
	entries2, err := ScreenEntries(zr2.File)
	if err != nil {
		zr2.Close()
		t.Fatal(err)
	}
	entries2 = StripRootPrefix(entries2, "Photos")
	back := filepath.Join(t.TempDir(), "Photos")
	if err := os.Mkdir(back, 0o755); err != nil {
		zr2.Close()
		t.Fatal(err)
	}
	if _, _, err := Unpack(back, entries2, UnpackOptions{}); err != nil {
		zr2.Close()
		t.Fatal(err)
	}
	zr2.Close()
	got := readTree(t, back)
	if string(got["Photos/inner.txt"]) != "deep" {
		t.Fatalf("nested same-name folder lost: got %v", got)
	}
}

func TestStripRootPrefixFallbackAndParseComment(t *testing.T) {
	zr := zipOf(t, []string{"Photos/a.txt", "Other/b.txt"})
	entries, err := ScreenEntries(zr.File)
	if err != nil {
		t.Fatal(err)
	}
	got := StripRootPrefix(entries, "Photos")
	if len(got) != len(entries) {
		t.Fatalf("StripRootPrefix altered mixed-root archive: got %d, want %d", len(got), len(entries))
	}
	if name, inc := ParseComment("FileDO backup of: Photos\nunknown-flag"); name != "" || inc {
		t.Fatalf("ParseComment accepted unknown second line: (%q, %v)", name, inc)
	}
	if name, inc := ParseComment("FileDO backup of: Photos"); name != "Photos" || inc {
		t.Fatalf("ParseComment ordinary comment = (%q, %v), want (Photos, false)", name, inc)
	}
}

func TestPackUnpack_KeepsOutOfRangeTimesAndAttributes(t *testing.T) {
	wantOld := time.Date(1601, 1, 2, 0, 0, 0, 0, time.UTC)
	wantFuture := time.Date(2150, 1, 1, 0, 0, 0, 0, time.UTC)

	src := t.TempDir()
	oldFile := filepath.Join(src, "old.txt")
	futureFile := filepath.Join(src, "future.txt")
	if err := os.WriteFile(oldFile, []byte("ancient"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(futureFile, []byte("future"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := fsx.SetFileTimes(oldFile, wantOld, wantOld); err != nil {
		t.Fatalf("SetFileTimes(old): %v", err)
	}
	if err := fsx.SetFileTimes(futureFile, wantFuture, wantFuture); err != nil {
		t.Fatalf("SetFileTimes(future): %v", err)
	}

	if err := fsx.AddAttrs(oldFile, fsx.KeptAttrs); err != nil {
		t.Fatal(err)
	}
	hidden := filepath.Join(src, "hidden")
	if err := os.Mkdir(hidden, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := fsx.AddAttrs(hidden, 2); err != nil {
		t.Fatal(err)
	}

	w, err := Walk(src, WalkOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		level   int
		workers int
	}{
		{"store-seq", 0, 1},
		{"deflate-par", 6, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			arc := filepath.Join(t.TempDir(), "edge.zip")
			if _, err := Pack(arc, w, PackOptions{Level: tc.level, Workers: tc.workers, Name: "Edge"}); err != nil {
				t.Fatalf("Pack: %v", err)
			}
			zr, err := zip.OpenReader(arc)
			if err != nil {
				t.Fatal(err)
			}
			entries, err := ScreenEntries(zr.File)
			if err != nil {
				zr.Close()
				t.Fatal(err)
			}
			for _, f := range zr.File {
				got := f.Modified.UTC()
				switch f.Name {
				case "old.txt":
					if !got.Equal(wantOld) {
						t.Errorf("zip %s Modified = %s, want %s", f.Name, got.Format(time.RFC3339), wantOld.Format(time.RFC3339))
					}
				case "future.txt":
					if !got.Equal(wantFuture) {
						t.Errorf("zip %s Modified = %s, want %s", f.Name, got.Format(time.RFC3339), wantFuture.Format(time.RFC3339))
					}
				}
			}
			out := t.TempDir()
			if _, _, err := Unpack(out, entries, UnpackOptions{}); err != nil {
				zr.Close()
				t.Fatalf("Unpack: %v", err)
			}
			zr.Close()
			oi, err := os.Stat(filepath.Join(out, "old.txt"))
			if err != nil {
				t.Fatal(err)
			}
			if got := fsx.ModTimeOf(oi).UTC(); !got.Equal(wantOld) {
				t.Errorf("restored old.txt = %s, want %s", got.Format(time.RFC3339), wantOld.Format(time.RFC3339))
			}
			for name, want := range map[string]uint32{"old.txt": fsx.KeptAttrs, "hidden": 2, "future.txt": 0} {
				ai, err := os.Stat(filepath.Join(out, name))
				if err != nil {
					t.Fatal(err)
				}
				if got := fsx.AttrsOf(ai); got != want {
					t.Errorf("restored %s attributes = %#x, want %#x", name, got, want)
				}
			}
			fi, err := os.Stat(filepath.Join(out, "future.txt"))
			if err != nil {
				t.Fatal(err)
			}
			if got := fsx.ModTimeOf(fi).UTC(); !got.Equal(wantFuture) {
				t.Errorf("restored future.txt = %s, want %s", got.Format(time.RFC3339), wantFuture.Format(time.RFC3339))
			}
		})
	}
}
