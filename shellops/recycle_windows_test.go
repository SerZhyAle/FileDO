//go:build windows

package shellops

import (
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"golang.org/x/sys/windows"
)

type fakeRecycleBackend struct {
	roots    []RecycleBinRoot
	rootsErr error
	emptyErr error

	emptyCalls  []fakeEmptyCall
	notifyCalls []string
}

type fakeEmptyCall struct {
	rootPath string
	flags    uint32
}

func (f *fakeRecycleBackend) BinRoots(driveFilter string) ([]RecycleBinRoot, error) {
	if f.rootsErr != nil {
		return nil, f.rootsErr
	}
	if driveFilter == "" {
		return f.roots, nil
	}
	var out []RecycleBinRoot
	for _, r := range f.roots {
		if strings.EqualFold(normalizeVolumePrefix(r.VolumeRoot), normalizeVolumePrefix(driveFilter)) {
			out = append(out, r)
		}
	}
	return out, nil
}

func (f *fakeRecycleBackend) Empty(rootPath string, flags uint32) error {
	f.emptyCalls = append(f.emptyCalls, fakeEmptyCall{rootPath: rootPath, flags: flags})
	return f.emptyErr
}

func (f *fakeRecycleBackend) NotifyChange(path string) {
	f.notifyCalls = append(f.notifyCalls, path)
}

func useFakeRecycleBackend(t *testing.T, roots ...RecycleBinRoot) *fakeRecycleBackend {
	t.Helper()
	fb := &fakeRecycleBackend{roots: roots}
	prev := recycleBackend
	recycleBackend = fb
	t.Cleanup(func() { recycleBackend = prev })
	return fb
}

func encodeRecycleInfoV1(origPath string, sizeBytes int64, deletedAt time.Time) []byte {
	// Vista/7/8 $I v1 header is fixed 544 bytes: 8-byte version, 8-byte size,
	// 8-byte FILETIME, and 520-byte UTF-16LE path buffer (260 WCHARs).
	buf := make([]byte, 544)
	binary.LittleEndian.PutUint64(buf[0:8], 1)
	binary.LittleEndian.PutUint64(buf[8:16], uint64(sizeBytes))
	ft := windows.NsecToFiletime(deletedAt.UTC().UnixNano())
	ftRaw := uint64(ft.HighDateTime)<<32 | uint64(ft.LowDateTime)
	binary.LittleEndian.PutUint64(buf[16:24], ftRaw)

	u16 := utf16.Encode([]rune(origPath))
	if len(u16) > 259 {
		u16 = u16[:259]
	}
	for i, unit := range u16 {
		binary.LittleEndian.PutUint16(buf[24+i*2:26+i*2], unit)
	}
	return buf
}

func encodeRecycleInfoV2(origPath string, sizeBytes int64, deletedAt time.Time) []byte {
	// Windows 10/11 $I v2 header: 8-byte version, 8-byte size, 8-byte FILETIME,
	// 4-byte char length (including trailing NUL), and variable UTF-16LE path.
	u16 := append(utf16.Encode([]rune(origPath)), 0)
	buf := make([]byte, 28+len(u16)*2)
	binary.LittleEndian.PutUint64(buf[0:8], 2)
	binary.LittleEndian.PutUint64(buf[8:16], uint64(sizeBytes))
	ft := windows.NsecToFiletime(deletedAt.UTC().UnixNano())
	ftRaw := uint64(ft.HighDateTime)<<32 | uint64(ft.LowDateTime)
	binary.LittleEndian.PutUint64(buf[16:24], ftRaw)
	binary.LittleEndian.PutUint32(buf[24:28], uint32(len(u16)))
	for i, unit := range u16 {
		binary.LittleEndian.PutUint16(buf[28+i*2:30+i*2], unit)
	}
	return buf
}

func writeFileMust(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestParseRecycleInfoV1AndV2(t *testing.T) {
	ts := time.Date(2026, 12, 29, 14, 15, 16, 0, time.UTC)

	v1Path := `C:\Users\demo\report.txt`
	v1Raw := encodeRecycleInfoV1(v1Path, 4096, ts)
	if len(v1Raw) != 544 {
		t.Fatalf("expected 544-byte v1 record, got %d", len(v1Raw))
	}
	gotPath, gotSize, gotTime, gotVer, err := parseRecycleInfoBytes(v1Raw)
	if err != nil {
		t.Fatalf("parse v1: %v", err)
	}
	if gotVer != 1 || gotPath != v1Path || gotSize != 4096 || !gotTime.Equal(ts) || gotTime.Location() != time.UTC {
		t.Fatalf("unexpected v1 parse: ver=%d path=%q size=%d time=%v (%v)", gotVer, gotPath, gotSize, gotTime, gotTime.Location())
	}

	v2Path := `D:\Archive\very-long-unicode-тест-файл.docx`
	v2Raw := encodeRecycleInfoV2(v2Path, 987654, ts.Add(time.Minute))
	gotPath, gotSize, gotTime, gotVer, err = parseRecycleInfoBytes(v2Raw)
	if err != nil {
		t.Fatalf("parse v2: %v", err)
	}
	if gotVer != 2 || gotPath != v2Path || gotSize != 987654 || !gotTime.Equal(ts.Add(time.Minute)) || gotTime.Location() != time.UTC {
		t.Fatalf("unexpected v2 parse: ver=%d path=%q size=%d time=%v (%v)", gotVer, gotPath, gotSize, gotTime, gotTime.Location())
	}

	// Oversized v2 charLen clamps safely instead of panicking or overflowing.
	clamped := append([]byte(nil), v2Raw...)
	binary.LittleEndian.PutUint32(clamped[24:28], 0xFFFFFFFF)
	gotPath, _, _, gotVer, err = parseRecycleInfoBytes(clamped)
	if err != nil || gotVer != 2 || gotPath != v2Path {
		t.Fatalf("expected clamped v2 parse to succeed, got ver=%d path=%q err=%v", gotVer, gotPath, err)
	}

	// Malformed records.
	badCases := map[string][]byte{
		"too short":          make([]byte, 12),
		"unknown version":    make([]byte, 32),
		"v2 zero charLen":    func() []byte { b := make([]byte, 32); binary.LittleEndian.PutUint64(b[0:8], 2); return b }(),
		"v1 empty path":      encodeRecycleInfoV1("", 10, ts),
		"v2 whitespace path": encodeRecycleInfoV2("   ", 10, ts),
		"size overflow": func() []byte {
			b := encodeRecycleInfoV2(`C:\a.txt`, 1, ts)
			binary.LittleEndian.PutUint64(b[8:16], ^uint64(0))
			return b
		}(),
	}
	for name, raw := range badCases {
		if _, _, _, _, err := parseRecycleInfoBytes(raw); err == nil {
			t.Errorf("case %q: expected error, got nil", name)
		}
	}
}

func TestListRecycleBinMultiVolumeFiltersAndLimit(t *testing.T) {
	base := t.TempDir()
	binC := filepath.Join(base, "binC")
	binD := filepath.Join(base, "binD")
	useFakeRecycleBackend(t,
		RecycleBinRoot{VolumeRoot: `C:\`, BinDir: binC},
		RecycleBinRoot{VolumeRoot: `D:\`, BinDir: binD},
	)

	t0 := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	// C: v1 file with payload
	writeFileMust(t, filepath.Join(binC, "$IAAA111.txt"), encodeRecycleInfoV1(`C:\Docs\alpha.txt`, 100, t0))
	writeFileMust(t, filepath.Join(binC, "$RAAA111.txt"), []byte("alpha"))
	// C: v2 orphan (missing $R)
	writeFileMust(t, filepath.Join(binC, "$IBBB222.log"), encodeRecycleInfoV2(`C:\Logs\orphan.log`, 200, t0.Add(2*time.Hour)))
	// C: ignored non-$I and corrupt $I
	writeFileMust(t, filepath.Join(binC, "desktop.ini"), []byte("ignored"))
	writeFileMust(t, filepath.Join(binC, "$ICORRUPT.bin"), []byte("bad"))
	// D: v2 directory with payload (newest)
	writeFileMust(t, filepath.Join(binD, "$ICCC333"), encodeRecycleInfoV2(`D:\Media\folder-one`, 500, t0.Add(4*time.Hour)))
	if err := os.MkdirAll(filepath.Join(binD, "$RCCC333", "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFileMust(t, filepath.Join(binD, "$RCCC333", "sub", "item.bin"), []byte("123"))

	// Full listing sorted newest-first.
	all, err := ListRecycleBin(RecycleListRequest{})
	if err != nil {
		t.Fatalf("ListRecycleBin all: %v", err)
	}
	if all.TotalCount != 3 || all.TotalBytes != 800 || all.Truncated {
		t.Fatalf("unexpected totals: %+v", all)
	}
	if all.Items[0].ID != "D:CCC333" || !all.Items[0].IsDir || !all.Items[0].PayloadExists || all.Items[0].InfoVersion != 2 {
		t.Fatalf("unexpected item[0]: %+v", all.Items[0])
	}
	if all.Items[1].ID != "C:BBB222.log" || all.Items[1].PayloadExists {
		t.Fatalf("unexpected item[1]: %+v", all.Items[1])
	}
	if all.Items[2].ID != "C:AAA111.txt" || !all.Items[2].PayloadExists || all.Items[2].InfoVersion != 1 {
		t.Fatalf("unexpected item[2]: %+v", all.Items[2])
	}

	// Drive filter.
	onlyD, err := ListRecycleBin(RecycleListRequest{Drive: "d"})
	if err != nil || onlyD.TotalCount != 1 || onlyD.Drive != `D:\` || onlyD.Items[0].ID != "D:CCC333" {
		t.Fatalf("unexpected drive filter result: %+v err=%v", onlyD, err)
	}

	// Substring match (case-insensitive).
	sub, err := ListRecycleBin(RecycleListRequest{Match: "ALPHA"})
	if err != nil || sub.TotalCount != 1 || sub.Items[0].ID != "C:AAA111.txt" {
		t.Fatalf("unexpected substring result: %+v err=%v", sub, err)
	}

	// Glob match on basename.
	glob, err := ListRecycleBin(RecycleListRequest{Match: "*.log"})
	if err != nil || glob.TotalCount != 1 || glob.Items[0].ID != "C:BBB222.log" {
		t.Fatalf("unexpected glob result: %+v err=%v", glob, err)
	}

	// Limit keeps totals across full match set and sets Truncated.
	lim, err := ListRecycleBin(RecycleListRequest{Limit: 2})
	if err != nil || !lim.Truncated || lim.TotalCount != 3 || lim.TotalBytes != 800 || len(lim.Items) != 2 {
		t.Fatalf("unexpected limit result: %+v err=%v", lim, err)
	}

	// Invalid inputs.
	if _, err := ListRecycleBin(RecycleListRequest{Limit: -1}); !errors.Is(err, ErrInvalidTarget) {
		t.Errorf("negative limit: got %v, want ErrInvalidTarget", err)
	}
	if _, err := ListRecycleBin(RecycleListRequest{Match: "[bad"}); !errors.Is(err, ErrInvalidTarget) {
		t.Errorf("bad glob: got %v, want ErrInvalidTarget", err)
	}
	if _, err := ListRecycleBin(RecycleListRequest{Drive: "BAD:"}); !errors.Is(err, ErrInvalidTarget) {
		t.Errorf("bad drive: got %v, want ErrInvalidTarget", err)
	}
	if _, err := ListRecycleBin(RecycleListRequest{Drive: `\\.\PhysicalDrive0`}); !errors.Is(err, ErrRefused) {
		t.Errorf("raw device drive: got %v, want ErrRefused", err)
	}
}

func TestRestoreRecycleItemByIDAndPath(t *testing.T) {
	base := t.TempDir()
	binC := filepath.Join(base, "binC")
	binD := filepath.Join(base, "binD")
	fb := useFakeRecycleBackend(t,
		RecycleBinRoot{VolumeRoot: `C:\`, BinDir: binC},
		RecycleBinRoot{VolumeRoot: `D:\`, BinDir: binD},
	)

	t0 := time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)

	// 1. Restore v1 item by ID into missing parent directories.
	orig1 := filepath.Join(base, "restored", "nested", "note.txt")
	info1 := filepath.Join(binC, "$IV1ID.txt")
	data1 := filepath.Join(binC, "$RV1ID.txt")
	writeFileMust(t, info1, encodeRecycleInfoV1(orig1, 5, t0))
	writeFileMust(t, data1, []byte("hello"))

	res1, err := RestoreRecycleItem(RecycleRestoreRequest{ID: "C:V1ID.txt"})
	if err != nil {
		t.Fatalf("restore v1 by ID: %v", err)
	}
	if !res1.Restored || !res1.CreatedParents || !res1.InfoRemoved || res1.DestinationPath != orig1 {
		t.Fatalf("unexpected res1: %+v", res1)
	}
	got, err := os.ReadFile(orig1)
	if err != nil || string(got) != "hello" {
		t.Fatalf("restored file mismatch: %q err=%v", string(got), err)
	}
	if _, err := os.Lstat(info1); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected $I removed, got err=%v", err)
	}
	if _, err := os.Lstat(data1); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected $R moved, got err=%v", err)
	}
	if len(fb.notifyCalls) != 2 {
		t.Fatalf("expected 2 NotifyChange calls, got %v", fb.notifyCalls)
	}

	// 2. Restore v2 item by original path into TargetDir (duplicate path: newest wins).
	dupOrig := filepath.Join(base, "docs", "dup.txt")
	writeFileMust(t, filepath.Join(binC, "$IOLD.txt"), encodeRecycleInfoV2(dupOrig, 3, t0))
	writeFileMust(t, filepath.Join(binC, "$ROLD.txt"), []byte("old"))
	writeFileMust(t, filepath.Join(binC, "$INEW.txt"), encodeRecycleInfoV2(dupOrig, 3, t0.Add(time.Hour)))
	writeFileMust(t, filepath.Join(binC, "$RNEW.txt"), []byte("new"))

	targetDir := filepath.Join(base, "alt-target")
	res2, err := RestoreRecycleItem(RecycleRestoreRequest{OriginalPath: dupOrig, TargetDir: targetDir})
	if err != nil {
		t.Fatalf("restore v2 newest by path: %v", err)
	}
	wantDest2 := filepath.Join(targetDir, "dup.txt")
	if !res2.Restored || res2.Item.ID != "C:NEW.txt" || res2.DestinationPath != wantDest2 {
		t.Fatalf("unexpected res2: %+v", res2)
	}
	got2, err := os.ReadFile(wantDest2)
	if err != nil || string(got2) != "new" {
		t.Fatalf("unexpected dup content: %q err=%v", string(got2), err)
	}

	// 3. Restore directory payload by bare suffix ID (stripping optional $I prefix).
	origDir := filepath.Join(base, "dirs", "myfolder")
	writeFileMust(t, filepath.Join(binC, "$IDIR123"), encodeRecycleInfoV2(origDir, 9, t0))
	writeFileMust(t, filepath.Join(binC, "$RDIR123", "inner.txt"), []byte("inside"))

	res3, err := RestoreRecycleItem(RecycleRestoreRequest{ID: "$IDIR123"})
	if err != nil {
		t.Fatalf("restore dir by bare suffix: %v", err)
	}
	if !res3.Restored || !res3.Item.IsDir {
		t.Fatalf("unexpected res3: %+v", res3)
	}
	got3, err := os.ReadFile(filepath.Join(origDir, "inner.txt"))
	if err != nil || string(got3) != "inside" {
		t.Fatalf("unexpected dir file content: %q err=%v", string(got3), err)
	}

	// 4. Bare suffix ambiguous across two volumes is refused.
	writeFileMust(t, filepath.Join(binC, "$ISAME.txt"), encodeRecycleInfoV2(filepath.Join(base, "c.txt"), 1, t0))
	writeFileMust(t, filepath.Join(binC, "$RSAME.txt"), []byte("c"))
	writeFileMust(t, filepath.Join(binD, "$ISAME.txt"), encodeRecycleInfoV2(filepath.Join(base, "d.txt"), 1, t0))
	writeFileMust(t, filepath.Join(binD, "$RSAME.txt"), []byte("d"))
	if _, err := RestoreRecycleItem(RecycleRestoreRequest{ID: "SAME.txt"}); !errors.Is(err, ErrRefused) {
		t.Fatalf("ambiguous ID: got %v, want ErrRefused", err)
	}
}

func TestRestoreRecycleItemRefusesOverwriteOnCollision(t *testing.T) {
	base := t.TempDir()
	binC := filepath.Join(base, "binC")
	fb := useFakeRecycleBackend(t, RecycleBinRoot{VolumeRoot: `C:\`, BinDir: binC})

	t0 := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)

	// Existing file at original path.
	origFile := filepath.Join(base, "existing.txt")
	writeFileMust(t, origFile, []byte("keep-me"))
	infoFile := filepath.Join(binC, "$ICOLL1.txt")
	dataFile := filepath.Join(binC, "$RCOLL1.txt")
	writeFileMust(t, infoFile, encodeRecycleInfoV2(origFile, 7, t0))
	writeFileMust(t, dataFile, []byte("trashed"))

	if _, err := RestoreRecycleItem(RecycleRestoreRequest{ID: "C:COLL1.txt"}); !errors.Is(err, ErrRefused) {
		t.Fatalf("file collision: got %v, want ErrRefused", err)
	}
	if got, _ := os.ReadFile(origFile); string(got) != "keep-me" {
		t.Fatalf("existing file was overwritten: %q", string(got))
	}
	if _, err := os.Lstat(infoFile); err != nil {
		t.Fatalf("$I should remain intact after refused restore: %v", err)
	}
	if _, err := os.Lstat(dataFile); err != nil {
		t.Fatalf("$R should remain intact after refused restore: %v", err)
	}

	// Existing directory at original path.
	origDir := filepath.Join(base, "existing-dir")
	if err := os.MkdirAll(origDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFileMust(t, filepath.Join(binC, "$ICOLL2"), encodeRecycleInfoV2(origDir, 10, t0))
	writeFileMust(t, filepath.Join(binC, "$RCOLL2"), []byte("payload"))
	if _, err := RestoreRecycleItem(RecycleRestoreRequest{ID: "C:COLL2"}); !errors.Is(err, ErrRefused) {
		t.Fatalf("dir collision: got %v, want ErrRefused", err)
	}

	// Collision inside TargetDir.
	altDir := filepath.Join(base, "alt")
	writeFileMust(t, filepath.Join(altDir, "existing.txt"), []byte("alt-keep"))
	if _, err := RestoreRecycleItem(RecycleRestoreRequest{ID: "C:COLL1.txt", TargetDir: altDir}); !errors.Is(err, ErrRefused) {
		t.Fatalf("targetDir collision: got %v, want ErrRefused", err)
	}

	// Orphan $I (missing $R).
	writeFileMust(t, filepath.Join(binC, "$IORPH.txt"), encodeRecycleInfoV2(filepath.Join(base, "ghost.txt"), 1, t0))
	if _, err := RestoreRecycleItem(RecycleRestoreRequest{ID: "C:ORPH.txt"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("orphan restore: got %v, want ErrNotFound", err)
	}

	// Not found and invalid/raw-device inputs.
	if _, err := RestoreRecycleItem(RecycleRestoreRequest{ID: "C:MISSING.txt"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing ID: got %v, want ErrNotFound", err)
	}
	if _, err := RestoreRecycleItem(RecycleRestoreRequest{}); !errors.Is(err, ErrInvalidTarget) {
		t.Fatalf("empty request: got %v, want ErrInvalidTarget", err)
	}
	if _, err := RestoreRecycleItem(RecycleRestoreRequest{OriginalPath: `\\.\PhysicalDrive0`}); !errors.Is(err, ErrRefused) {
		t.Fatalf("raw device originalPath: got %v, want ErrRefused", err)
	}
	if _, err := RestoreRecycleItem(RecycleRestoreRequest{ID: "C:COLL1.txt", TargetDir: `\\?\Volume{abc}`}); !errors.Is(err, ErrRefused) {
		t.Fatalf("raw device targetDir: got %v, want ErrRefused", err)
	}
	if len(fb.notifyCalls) != 0 {
		t.Fatalf("no NotifyChange calls expected on refused restores, got %v", fb.notifyCalls)
	}
}

func TestRestoreRecycleItemDryRun(t *testing.T) {
	base := t.TempDir()
	binC := filepath.Join(base, "binC")
	fb := useFakeRecycleBackend(t, RecycleBinRoot{VolumeRoot: `C:\`, BinDir: binC})

	t0 := time.Date(2026, 12, 27, 8, 30, 0, 0, time.UTC)
	orig := filepath.Join(base, "future", "dir", "plan.txt")
	info := filepath.Join(binC, "$IDRY.txt")
	data := filepath.Join(binC, "$RDRY.txt")
	writeFileMust(t, info, encodeRecycleInfoV2(orig, 42, t0))
	writeFileMust(t, data, []byte("preview"))

	res, err := RestoreRecycleItem(RecycleRestoreRequest{ID: "C:DRY.txt", DryRun: true})
	if err != nil {
		t.Fatalf("dry-run restore: %v", err)
	}
	if !res.DryRun || res.Restored || res.InfoRemoved || !res.CreatedParents || res.DestinationPath != orig {
		t.Fatalf("unexpected dry-run result: %+v", res)
	}
	if _, err := os.Lstat(orig); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("dry-run created destination: %v", err)
	}
	if _, err := os.Lstat(info); err != nil {
		t.Fatalf("dry-run removed $I: %v", err)
	}
	if _, err := os.Lstat(data); err != nil {
		t.Fatalf("dry-run moved $R: %v", err)
	}
	if len(fb.notifyCalls) != 0 {
		t.Fatalf("dry-run called NotifyChange: %v", fb.notifyCalls)
	}

	// Dry-run still refuses collisions.
	writeFileMust(t, orig, []byte("taken"))
	if _, err := RestoreRecycleItem(RecycleRestoreRequest{ID: "C:DRY.txt", DryRun: true}); !errors.Is(err, ErrRefused) {
		t.Fatalf("dry-run collision: got %v, want ErrRefused", err)
	}
}

func TestEmptyRecycleBinConfirmationGateAndDryRun(t *testing.T) {
	base := t.TempDir()
	binC := filepath.Join(base, "binC")
	binD := filepath.Join(base, "binD")
	fb := useFakeRecycleBackend(t,
		RecycleBinRoot{VolumeRoot: `C:\`, BinDir: binC},
		RecycleBinRoot{VolumeRoot: `D:\`, BinDir: binD},
	)

	t0 := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	writeFileMust(t, filepath.Join(binC, "$I1.txt"), encodeRecycleInfoV1(`C:\a.txt`, 150, t0))
	writeFileMust(t, filepath.Join(binC, "$R1.txt"), []byte("a"))
	writeFileMust(t, filepath.Join(binD, "$I2.txt"), encodeRecycleInfoV2(`D:\b.txt`, 250, t0))
	writeFileMust(t, filepath.Join(binD, "$R2.txt"), []byte("b"))

	// Dry-run preview all drives without Confirm.
	prevAll, err := EmptyRecycleBin(RecycleEmptyRequest{DryRun: true})
	if err != nil {
		t.Fatalf("dry-run empty all: %v", err)
	}
	if !prevAll.DryRun || prevAll.Emptied || prevAll.ItemCount != 2 || prevAll.TotalBytes != 400 || prevAll.Drive != "" {
		t.Fatalf("unexpected dry-run all: %+v", prevAll)
	}

	// Dry-run preview drive-scoped.
	prevD, err := EmptyRecycleBin(RecycleEmptyRequest{Drive: "d:", DryRun: true})
	if err != nil {
		t.Fatalf("dry-run empty D: %v", err)
	}
	if prevD.ItemCount != 1 || prevD.TotalBytes != 250 || prevD.Drive != `D:\` {
		t.Fatalf("unexpected dry-run D: %+v", prevD)
	}

	// Non-bypassable confirmation gate refuses missing/lowercase/padded/wrong tokens even with Force & Yes.
	for _, token := range []string{"", "empty", "EMPTY ", " EMPTY", "YES", "DELETE"} {
		res, err := EmptyRecycleBin(RecycleEmptyRequest{Confirm: token, Force: true, Yes: true})
		if !errors.Is(err, ErrConfirmationRequired) {
			t.Errorf("confirm=%q (Force=true,Yes=true): got %v, want ErrConfirmationRequired", token, err)
		}
		if res.Emptied {
			t.Errorf("confirm=%q unexpectedly marked Emptied=true", token)
		}
	}
	if len(fb.emptyCalls) != 0 {
		t.Fatalf("backend Empty must never run without exact EMPTY token, got %+v", fb.emptyCalls)
	}

	// Exact token EMPTY succeeds for all drives and drive-scoped.
	resAll, err := EmptyRecycleBin(RecycleEmptyRequest{Confirm: RecycleEmptyConfirmToken})
	if err != nil {
		t.Fatalf("empty all: %v", err)
	}
	if !resAll.Emptied || resAll.DryRun || resAll.ItemCount != 2 || resAll.TotalBytes != 400 {
		t.Fatalf("unexpected empty all result: %+v", resAll)
	}
	if len(fb.emptyCalls) != 1 || fb.emptyCalls[0].rootPath != "" || fb.emptyCalls[0].flags != sherbDefaultFlags {
		t.Fatalf("unexpected empty call for all drives: %+v", fb.emptyCalls)
	}

	resD, err := EmptyRecycleBin(RecycleEmptyRequest{Drive: "d", Confirm: "EMPTY"})
	if err != nil || !resD.Emptied || resD.Drive != `D:\` {
		t.Fatalf("unexpected empty D result: %+v err=%v", resD, err)
	}
	if len(fb.emptyCalls) != 2 || fb.emptyCalls[1].rootPath != `D:\` || fb.emptyCalls[1].flags != sherbDefaultFlags {
		t.Fatalf("unexpected empty call for D: %+v", fb.emptyCalls)
	}

	// E_UNEXPECTED is ignored ONLY when the bin was already empty.
	fb.emptyErr = errRecycleBinAlreadyEmpty
	if _, err := EmptyRecycleBin(RecycleEmptyRequest{Confirm: "EMPTY"}); err == nil {
		t.Fatal("expected E_UNEXPECTED to propagate when items exist")
	}
	emptyBin := filepath.Join(base, "binEmpty")
	useFakeRecycleBackend(t, RecycleBinRoot{VolumeRoot: `E:\`, BinDir: emptyBin}).emptyErr = errRecycleBinAlreadyEmpty
	if res, err := EmptyRecycleBin(RecycleEmptyRequest{Drive: "E:", Confirm: "EMPTY"}); err != nil || !res.Emptied {
		t.Fatalf("expected already-empty quirk to succeed on empty bin, got res=%+v err=%v", res, err)
	}

	// Invalid drive is refused.
	if _, err := EmptyRecycleBin(RecycleEmptyRequest{Drive: "1:", Confirm: "EMPTY"}); !errors.Is(err, ErrInvalidTarget) {
		t.Fatalf("invalid drive: got %v, want ErrInvalidTarget", err)
	}
}

func TestWindowsRecycleBackendCurrentUserSID(t *testing.T) {
	sid, err := currentRecycleUserSID()
	if err != nil {
		t.Fatalf("currentRecycleUserSID: %v", err)
	}
	if !strings.HasPrefix(sid, "S-1-") {
		t.Fatalf("unexpected SID format: %q", sid)
	}
}
