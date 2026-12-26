//go:build windows

package main

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filedo/statedir"
	"golang.org/x/sys/windows"
)

type fakeModeFileInfo struct {
	fs.FileInfo
	mode fs.FileMode
}

func (f fakeModeFileInfo) Mode() fs.FileMode { return f.mode }
func (f fakeModeFileInfo) IsDir() bool       { return f.mode.IsDir() }

type stubModeFileInfo struct {
	name string
	mode fs.FileMode
}

func (s stubModeFileInfo) Name() string       { return s.name }
func (s stubModeFileInfo) Size() int64        { return 10 }
func (s stubModeFileInfo) Mode() fs.FileMode  { return s.mode }
func (s stubModeFileInfo) ModTime() time.Time { return time.Time{} }
func (s stubModeFileInfo) IsDir() bool        { return s.mode.IsDir() }
func (s stubModeFileInfo) Sys() any           { return nil }

func TestIsInspectRegularFile(t *testing.T) {
	oldHook := inspectDataReparseFile
	t.Cleanup(func() { inspectDataReparseFile = oldHook })

	calls := 0
	var hookAns bool
	inspectDataReparseFile = func(string) bool {
		calls++
		return hookAns
	}

	cases := []struct {
		name      string
		fi        fs.FileInfo
		hookAns   bool
		want      bool
		wantCalls int
	}{
		{"nil info", nil, true, false, 0},
		{"plain file skips Windows lookup", stubModeFileInfo{"a.txt", 0o666}, false, true, 0},
		{"directory", stubModeFileInfo{"dir", fs.ModeDir | 0o777}, true, false, 0},
		{"cloud directory (dir+irregular)", stubModeFileInfo{"cdir", fs.ModeDir | fs.ModeIrregular | 0o777}, true, false, 0},
		{"symlink", stubModeFileInfo{"link", fs.ModeSymlink | 0o666}, true, false, 0},
		{"socket", stubModeFileInfo{"sock", fs.ModeSocket | 0o666}, true, false, 0},
		{"named pipe", stubModeFileInfo{"pipe", fs.ModeNamedPipe | 0o666}, true, false, 0},
		{"cloud/WOF/OneDrive data reparse file", stubModeFileInfo{"cloud.txt", fs.ModeIrregular | 0o666}, true, true, 1},
		{"non-data irregular reparse (alias/junction/unknown)", stubModeFileInfo{"alias.exe", fs.ModeIrregular | 0o666}, false, false, 1},
	}

	for _, tc := range cases {
		calls = 0
		hookAns = tc.hookAns
		if got := isInspectRegularFile(`C:\fake\`+tc.name, tc.fi); got != tc.want {
			t.Errorf("%s: isInspectRegularFile = %v, want %v", tc.name, got, tc.want)
		}
		if calls != tc.wantCalls {
			t.Errorf("%s: inspectDataReparseFile calls = %d, want %d", tc.name, calls, tc.wantCalls)
		}
	}
}

func TestFdsecDataReparseFile(t *testing.T) {
	tmp := t.TempDir()
	plain := filepath.Join(tmp, "plain.txt")
	if err := os.WriteFile(plain, []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	if fdsecDataReparseFile(plain) {
		t.Error("plain file must not be classified as a data reparse file")
	}
	if fdsecDataReparseFile(tmp) {
		t.Error("plain folder must not be classified as a data reparse file")
	}
	if fdsecDataReparseFile(filepath.Join(tmp, "does-not-exist.txt")) {
		t.Error("missing path must fail closed to false")
	}

	target := filepath.Join(tmp, "target")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	junc := filepath.Join(tmp, "junc")
	if exec.Command("cmd", "/c", "mklink", "/J", junc, target).Run() == nil {
		if fdsecDataReparseFile(junc) {
			t.Error("directory junction must not be classified as a data reparse file")
		}
	}
}

func TestInspectWalksCountDataReparseFiles(t *testing.T) {
	tmp := t.TempDir()
	const payload = "cloud-reparse-needle\n"
	plainPath := filepath.Join(tmp, "plain.txt")
	cloudPath := filepath.Join(tmp, "cloud.txt")
	aliasPath := filepath.Join(tmp, "alias.exe")
	for _, p := range []string{plainPath, cloudPath, aliasPath} {
		if err := os.WriteFile(p, []byte(payload), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	oldLstat := inspectLstat
	oldEntryInfo := inspectEntryInfo
	oldDataReparse := inspectDataReparseFile
	t.Cleanup(func() {
		inspectLstat = oldLstat
		inspectEntryInfo = oldEntryInfo
		inspectDataReparseFile = oldDataReparse
	})

	inspectLstat = func(path string) (fs.FileInfo, error) {
		fi, err := oldLstat(path)
		if err != nil {
			return nil, err
		}
		base := strings.ToLower(filepath.Base(path))
		if base == "cloud.txt" || base == "alias.exe" {
			return fakeModeFileInfo{FileInfo: fi, mode: fs.ModeIrregular | 0o666}, nil
		}
		return fi, nil
	}
	// list reads a file's facts from its folder entry, not by name.
	inspectEntryInfo = func(de fs.DirEntry) (fs.FileInfo, error) {
		return inspectLstat(filepath.Join(tmp, de.Name()))
	}
	inspectDataReparseFile = func(path string) bool {
		return strings.EqualFold(filepath.Base(path), "cloud.txt")
	}

	// 1. gatherList counts plain.txt and cloud.txt, skips alias.exe.
	listRes, err := gatherList(&listOpts{target: tmp, kind: "file", sortBy: "name"}, tmp)
	if err != nil {
		t.Fatalf("gatherList: %v", err)
	}
	if listRes.matchedCount != 2 || listRes.scannedFiles != 2 {
		t.Errorf("gatherList matched=%d scanned=%d, want 2/2 (shown=%+v)", listRes.matchedCount, listRes.scannedFiles, listRes.shown)
	}
	gotList := map[string]bool{}
	for _, e := range listRes.shown {
		gotList[e.Path] = true
	}
	if !gotList["plain.txt"] || !gotList["cloud.txt"] || gotList["alias.exe"] {
		t.Errorf("gatherList paths = %v, want plain.txt and cloud.txt only", gotList)
	}

	// 2. gatherSizes counts both files and their exact byte total.
	sizesRes, err := gatherSizes(&sizesOpts{target: tmp}, tmp)
	if err != nil {
		t.Fatalf("gatherSizes: %v", err)
	}
	wantBytes := int64(2 * len(payload))
	if sizesRes.total.files != 2 || sizesRes.total.bytes != wantBytes || sizesRes.rootFiles != 2 {
		t.Errorf("gatherSizes files=%d rootFiles=%d bytes=%d, want 2/2/%d", sizesRes.total.files, sizesRes.rootFiles, sizesRes.total.bytes, wantBytes)
	}

	// 3. scanSelectFiles selects plain.txt and cloud.txt, skips alias.exe.
	selRes, err := scanSelectFiles(&selectOpts{target: tmp, sortBy: "name"}, nil)
	if err != nil {
		t.Fatalf("scanSelectFiles: %v", err)
	}
	if selRes.matchedCount != 2 || selRes.scannedFiles != 2 {
		t.Errorf("scanSelectFiles matched=%d scanned=%d, want 2/2", selRes.matchedCount, selRes.scannedFiles)
	}
	gotSel := map[string]bool{}
	for _, e := range selRes.matched {
		gotSel[e.Path] = true
	}
	if !gotSel["plain.txt"] || !gotSel["cloud.txt"] || gotSel["alias.exe"] {
		t.Errorf("scanSelectFiles paths = %v, want plain.txt and cloud.txt only", gotSel)
	}

	// 4. find-text searches plain.txt and cloud.txt, skips alias.exe.
	ansFT, rawFT, codeFT := runJSONDispatch(t, "find-text", tmp, "--pattern", "cloud-reparse-needle", "--json")
	if codeFT != 0 {
		t.Fatalf("find-text code=%d raw=%s", codeFT, rawFT)
	}
	if got := int(ansFT.Numbers["matchedFiles"].(float64)); got != 2 {
		t.Errorf("find-text matchedFiles=%d, want 2 (raw=%s)", got, rawFT)
	}
	if got := int(ansFT.Numbers["scannedFiles"].(float64)); got != 2 {
		t.Errorf("find-text scannedFiles=%d, want 2 (raw=%s)", got, rawFT)
	}
}

func TestInspectOpenAndReadTextShareDelete(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	tmp := t.TempDir()
	target := filepath.Join(tmp, "shared.txt")
	const original = "line one\nline two\n"
	if err := os.WriteFile(target, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}

	ptr, err := windows.UTF16PtrFromString(target)
	if err != nil {
		t.Fatal(err)
	}
	// Match the PowerShell DeleteOnClose repro: another handle holds DELETE access.
	const shareAll = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE
	h, err := windows.CreateFile(ptr, windows.GENERIC_READ|windows.DELETE, shareAll, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_DELETE_ON_CLOSE, 0)
	if err != nil {
		t.Fatal(err)
	}
	closed := false
	closeHolder := func() {
		if !closed {
			closed = true
			_ = windows.CloseHandle(h)
		}
	}
	defer closeHolder()

	f, err := inspectOpen(target)
	if err != nil {
		t.Fatalf("inspectOpen while DeleteOnClose holder is open: %v", err)
	}
	gotBytes, rerr := io.ReadAll(f)
	_ = f.Close()
	if rerr != nil || string(gotBytes) != original {
		t.Fatalf("inspectOpen read = %q, %v; want %q", gotBytes, rerr, original)
	}

	ans, raw, code := runJSONDispatch(t, "read-text", target, "--json")
	if code != 0 || ans.Data["text"] != strings.TrimSuffix(original, "\n") {
		t.Fatalf("read-text whole while DeleteOnClose held: code=%d raw=%s", code, raw)
	}
	ans, raw, code = runJSONDispatch(t, "read-text", target, "--offset", "0", "--json")
	if code != 0 || ans.Data["text"] != strings.TrimSuffix(original, "\n") {
		t.Fatalf("read-text window while DeleteOnClose held: code=%d raw=%s", code, raw)
	}
	if _, raw, code = runJSONDispatch(t, "text-info", target, "--json"); code != 0 {
		t.Fatalf("text-info while DeleteOnClose held: code=%d raw=%s", code, raw)
	}
	closeHolder()

	// Reverse direction: while inspectOpen holds the file, DELETE open and rename-away succeed.
	// Note: classic Win32 MoveFileEx(..., MOVEFILE_REPLACE_EXISTING) returns ERROR_ACCESS_DENIED
	// on NTFS for any open destination handle (even FileShare.ReadWrite|Delete) without POSIX rename flags.
	if err := os.WriteFile(target, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	aside := filepath.Join(tmp, "aside.txt")
	replacement := filepath.Join(tmp, "replacement.txt")
	if err := os.WriteFile(replacement, []byte("replaced\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	held, err := inspectOpen(target)
	if err != nil {
		t.Fatal(err)
	}

	delH, err := windows.CreateFile(ptr, windows.DELETE, shareAll, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		_ = held.Close()
		t.Fatalf("opening with DELETE while inspectOpen holds handle: %v", err)
	}
	_ = windows.CloseHandle(delH)

	asidePtr, err := windows.UTF16PtrFromString(aside)
	if err != nil {
		_ = held.Close()
		t.Fatal(err)
	}
	if err := windows.MoveFileEx(ptr, asidePtr, 0); err != nil {
		_ = held.Close()
		t.Fatalf("MoveFileEx rename-away while inspectOpen holds handle: %v", err)
	}
	srcPtr, err := windows.UTF16PtrFromString(replacement)
	if err != nil {
		_ = held.Close()
		t.Fatal(err)
	}
	if err := windows.MoveFileEx(srcPtr, ptr, 0); err != nil {
		_ = held.Close()
		t.Fatalf("MoveFileEx into vacated path while inspectOpen holds old file: %v", err)
	}
	oldRead, rerr := io.ReadAll(held)
	_ = held.Close()
	if rerr != nil || string(oldRead) != original {
		t.Fatalf("reading original handle after rename-away = %q, %v; want %q", oldRead, rerr, original)
	}
	if asideRead, err := os.ReadFile(aside); err != nil || string(asideRead) != original {
		t.Fatalf("aside after rename-away = %q, %v; want %q", asideRead, err, original)
	}
	if newRead, err := os.ReadFile(target); err != nil || string(newRead) != "replaced\n" {
		t.Fatalf("target after replacement = %q, %v; want %q", newRead, err, "replaced\n")
	}

	// Exclusive holder (no FILE_SHARE_READ) still reports a sharing violation.
	exclH, err := windows.CreateFile(ptr, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(exclH)
	if _, err := inspectOpen(target); err == nil || !errors.Is(err, windows.ERROR_SHARING_VIOLATION) || !isLockError(err) {
		t.Fatalf("inspectOpen on exclusive handle = %v; want ERROR_SHARING_VIOLATION", err)
	}
}
