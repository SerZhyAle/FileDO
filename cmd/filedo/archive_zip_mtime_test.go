//go:build windows

package main

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filedo/backupzip"
)

func TestZipMtimeByteReproducible(t *testing.T) {
	root := filepath.Join(t.TempDir(), "pkg")
	os.MkdirAll(filepath.Join(root, "a"), 0o755)
	for _, rel := range []string{filepath.Join("a", "x.txt"), "a.txt", "B.txt"} {
		if err := os.WriteFile(filepath.Join(root, rel), []byte(strings.Repeat(rel, 100)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mod := time.Date(2026, 1, 2, 3, 4, 6, 0, time.UTC)
	pack := func(dst string) []byte {
		w, err := backupzip.Walk(root, backupzip.WalkOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := backupzip.Pack(dst, reproducibleWalk(w, mod), backupzip.PackOptions{Level: 6, Name: "pkg", Workers: 1}); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(dst)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	out := t.TempDir()
	first := pack(filepath.Join(out, "one.zip"))
	later := time.Now().Add(-time.Hour)
	if err := os.Chtimes(filepath.Join(root, "a.txt"), later, later); err != nil {
		t.Fatal(err)
	}
	second := pack(filepath.Join(out, "two.zip"))
	if !bytes.Equal(first, second) {
		t.Fatal("two packs gave different bytes")
	}
	zr, err := zip.NewReader(bytes.NewReader(first), int64(len(first)))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range zr.File {
		names = append(names, f.Name)
		if !f.Modified.Equal(mod) {
			t.Errorf("%s time %v, want %v", f.Name, f.Modified, mod)
		}
	}
	if got, want := strings.Join(names, " "), "B.txt a.txt a/ a/x.txt"; got != want {
		t.Errorf("order %q, want %q", got, want)
	}
}

func TestZipMtimeWords(t *testing.T) {
	o, err := parseArchiveArgs([]string{"src", "to", "x.zip", "mtime", "2026-01-02T03:04:05+02:00"})
	if err != nil || o.mtime == nil || o.mtime.Format(time.RFC3339) != "2026-01-02T01:04:05Z" {
		t.Fatalf("mtime: %+v %v", o, err)
	}
	for _, args := range [][]string{{"src", "mtime"}, {"src", "mtime", "yesterday"}, {"src", "sec", "mtime", "2026-01-02T03:04:05Z"}} {
		if _, err := parseArchiveArgs(args); err == nil {
			t.Errorf("%v was accepted", args)
		}
	}
}

func makeRawZipEntry(t *testing.T, name string, dosDate, dosTime uint16, extra []byte) *zip.File {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	fh := &zip.FileHeader{
		Name:         name,
		Method:       zip.Store,
		ModifiedDate: dosDate,
		ModifiedTime: dosTime,
		Extra:        extra,
	}
	w, err := zw.CreateHeader(fh)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("ok")); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	if len(zr.File) != 1 {
		t.Fatalf("got %d entries, want 1", len(zr.File))
	}
	return zr.File[0]
}

func TestZipEntryModifiedDosLocalVsExtended(t *testing.T) {
	// 2026-12-28 14:31:12 in MS-DOS date/time encoding.
	const dosDate uint16 = (2026-1980)<<9 | 12<<5 | 28
	const dosTime uint16 = 14<<11 | 31<<5 | 12/2
	utcPlus1 := time.FixedZone("UTC+1", 3600)
	utcMinus5 := time.FixedZone("UTC-5", -5*3600)

	// Plain DOS-only entry (as written by .NET ZipFile.CreateFromDirectory).
	dosOnly := makeRawZipEntry(t, "dos.txt", dosDate, dosTime, nil)
	if got, want := zipEntryModified(dosOnly, utcPlus1), time.Date(2026, 12, 28, 14, 31, 12, 0, utcPlus1); !got.Equal(want) {
		t.Errorf("dos-only UTC+1 = %s (%s), want %s (%s)", got, got.UTC(), want, want.UTC())
	}
	if got, want := zipEntryModified(dosOnly, utcMinus5), time.Date(2026, 12, 28, 14, 31, 12, 0, utcMinus5); !got.Equal(want) {
		t.Errorf("dos-only UTC-5 = %s (%s), want %s (%s)", got, got.UTC(), want, want.UTC())
	}

	// Extended timestamp (0x5455) carrying an explicit UTC instant stays unchanged.
	extInstant := time.Date(2026, 12, 28, 14, 31, 12, 0, time.UTC)
	extBuf := make([]byte, 9)
	binary.LittleEndian.PutUint16(extBuf[0:2], 0x5455)
	binary.LittleEndian.PutUint16(extBuf[2:4], 5)
	extBuf[4] = 1
	binary.LittleEndian.PutUint32(extBuf[5:9], uint32(extInstant.Unix()))
	withExt := makeRawZipEntry(t, "ext.txt", dosDate, dosTime, extBuf)
	if got := zipEntryModified(withExt, utcPlus1); !got.Equal(extInstant) {
		t.Errorf("0x5455 UTC+1 = %s, want %s", got.UTC(), extInstant)
	}

	// 0x5455 with zero DOS date/time still keeps the extended UTC instant.
	extZeroDos := makeRawZipEntry(t, "ext-zero-dos.txt", 0, 0, extBuf)
	if got := zipEntryModified(extZeroDos, utcPlus1); !got.Equal(extInstant) {
		t.Errorf("0x5455 zero-DOS UTC+1 = %s, want %s", got.UTC(), extInstant)
	}

	// 0x5455 without ModTime flag bit (only access time) falls back to DOS local time.
	atimeOnly := make([]byte, 9)
	binary.LittleEndian.PutUint16(atimeOnly[0:2], 0x5455)
	binary.LittleEndian.PutUint16(atimeOnly[2:4], 5)
	atimeOnly[4] = 2
	binary.LittleEndian.PutUint32(atimeOnly[5:9], uint32(extInstant.Unix()))
	withAtime := makeRawZipEntry(t, "atime.txt", dosDate, dosTime, atimeOnly)
	if got, want := zipEntryModified(withAtime, utcPlus1), time.Date(2026, 12, 28, 14, 31, 12, 0, utcPlus1); !got.Equal(want) {
		t.Errorf("0x5455 atime-only UTC+1 = %s, want %s", got.UTC(), want.UTC())
	}

	// NTFS timestamp (0x000a) carrying an explicit Windows FILETIME stays unchanged.
	ntfsEpoch := time.Date(1601, 1, 1, 0, 0, 0, 0, time.UTC)
	ticks := uint64(extInstant.Unix()-ntfsEpoch.Unix()) * 1e7
	ntfsBuf := make([]byte, 36)
	binary.LittleEndian.PutUint16(ntfsBuf[0:2], 0x000a)
	binary.LittleEndian.PutUint16(ntfsBuf[2:4], 32)
	binary.LittleEndian.PutUint16(ntfsBuf[8:10], 0x0001)
	binary.LittleEndian.PutUint16(ntfsBuf[10:12], 24)
	for off := 12; off < len(ntfsBuf); off += 8 {
		binary.LittleEndian.PutUint64(ntfsBuf[off:], ticks)
	}
	withNTFS := makeRawZipEntry(t, "ntfs.txt", dosDate, dosTime, ntfsBuf)
	if got := zipEntryModified(withNTFS, utcPlus1); !got.Equal(extInstant) {
		t.Errorf("0x000a UTC+1 = %s, want %s", got.UTC(), extInstant)
	}

	// 0x000a without tag 1 / size 24 falls back to DOS local time.
	badNTFS := make([]byte, 12)
	binary.LittleEndian.PutUint16(badNTFS[0:2], 0x000a)
	binary.LittleEndian.PutUint16(badNTFS[2:4], 8)
	binary.LittleEndian.PutUint16(badNTFS[8:10], 0x0002)
	binary.LittleEndian.PutUint16(badNTFS[10:12], 0)
	withBadNTFS := makeRawZipEntry(t, "bad-ntfs.txt", dosDate, dosTime, badNTFS)
	if got, want := zipEntryModified(withBadNTFS, utcPlus1), time.Date(2026, 12, 28, 14, 31, 12, 0, utcPlus1); !got.Equal(want) {
		t.Errorf("0x000a non-mtime UTC+1 = %s, want %s", got.UTC(), want.UTC())
	}

	// Unix extra field (0x5855) stays unchanged.
	unixBuf := make([]byte, 12)
	binary.LittleEndian.PutUint16(unixBuf[0:2], 0x5855)
	binary.LittleEndian.PutUint16(unixBuf[2:4], 8)
	binary.LittleEndian.PutUint32(unixBuf[4:8], uint32(extInstant.Unix()))
	binary.LittleEndian.PutUint32(unixBuf[8:12], uint32(extInstant.Unix()))
	withUnix := makeRawZipEntry(t, "unix.txt", dosDate, dosTime, unixBuf)
	if got := zipEntryModified(withUnix, utcPlus1); !got.Equal(extInstant) {
		t.Errorf("0x5855 UTC+1 = %s, want %s", got.UTC(), extInstant)
	}

	// Unset DOS date/time without extra fields keeps archive/zip's value unchanged.
	zeroDos := makeRawZipEntry(t, "zero.txt", 0, 0, nil)
	if got := zipEntryModified(zeroDos, utcPlus1); !got.Equal(zeroDos.Modified) {
		t.Errorf("zero-DOS UTC+1 = %s, want %s", got, zeroDos.Modified)
	}
}
