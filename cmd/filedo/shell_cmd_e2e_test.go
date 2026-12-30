//go:build windows

package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf16"

	"filedo/shellops"
	"filedo/statedir"
)

// e2eV2RecycleBackend writes real Vista+ v2 $I metadata files alongside $R
// payloads inside an isolated temporary directory, satisfying both undoRecycle
// (for `filedo delete`) and shellops.RecycleBackend (for `filedo shell recycle`).
type e2eV2RecycleBackend struct {
	mu      sync.Mutex
	binDir  string
	volRoot string
	counter int
	items   map[string]recycleRecord
	emptied []string
}

func newE2EV2RecycleBackend(t *testing.T, workDir string) *e2eV2RecycleBackend {
	t.Helper()
	binDir := filepath.Join(t.TempDir(), "v2-recycle-bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	volRoot := filepath.VolumeName(workDir)
	if volRoot == "" {
		volRoot = "C:"
	}
	volRoot += `\`
	b := &e2eV2RecycleBackend{
		binDir:  binDir,
		volRoot: volRoot,
		items:   make(map[string]recycleRecord),
	}
	prevUndo := undoRecycle
	undoRecycle = b
	t.Cleanup(func() { undoRecycle = prevUndo })
	restoreShell := shellops.SetRecycleBackend(b)
	t.Cleanup(restoreShell)
	return b
}

func (b *e2eV2RecycleBackend) writeV2Info(infoPath, origPath string, sizeBytes int64, deletedAt time.Time) error {
	// Vista+ v2 $I header: version(8) + size(8) + FILETIME(8) + pathLenChars(4) + UTF-16LE NUL-terminated path.
	u16 := utf16.Encode([]rune(origPath))
	u16 = append(u16, 0)
	buf := new(bytes.Buffer)
	_ = binary.Write(buf, binary.LittleEndian, int64(2))
	_ = binary.Write(buf, binary.LittleEndian, sizeBytes)
	ft := uint64(deletedAt.UTC().UnixNano()/100) + 116444736000000000
	_ = binary.Write(buf, binary.LittleEndian, ft)
	_ = binary.Write(buf, binary.LittleEndian, uint32(len(u16)))
	for _, ch := range u16 {
		_ = binary.Write(buf, binary.LittleEndian, ch)
	}
	return os.WriteFile(infoPath, buf.Bytes(), 0o644)
}

func (b *e2eV2RecycleBackend) CheckVolume(volRoot string) (recycleVolumeInfo, error) {
	return recycleVolumeInfo{
		Supported:        true,
		VolumeRoot:       ensureTrailingSepLocal(stripWin32PrefixForShell(volRoot)),
		MaxCapacityBytes: 100 * 1024 * 1024,
		RecycleBinDir:    b.binDir,
	}, nil
}

func (b *e2eV2RecycleBackend) recycleOne(absPath string) (recycleRecord, error) {
	winPath := filepath.Clean(stripWin32PrefixForShell(absPath))
	fi, err := os.Stat(winPath)
	if err != nil {
		return recycleRecord{}, err
	}
	b.mu.Lock()
	b.counter++
	suffix := fmt.Sprintf("E2E%04d%s", b.counter, filepath.Ext(winPath))
	b.mu.Unlock()
	infoPath := filepath.Join(b.binDir, "$I"+suffix)
	dataPath := filepath.Join(b.binDir, "$R"+suffix)
	now := time.Now().UTC()
	if err := os.Rename(winPath, dataPath); err != nil {
		return recycleRecord{}, err
	}
	if err := b.writeV2Info(infoPath, winPath, fi.Size(), now); err != nil {
		_ = os.Rename(dataPath, winPath)
		return recycleRecord{}, err
	}
	rec := recycleRecord{
		InfoPath:   infoPath,
		DataPath:   dataPath,
		OrigPath:   winPath,
		VolumeRoot: b.volRoot,
		DeletedAt:  now,
	}
	b.mu.Lock()
	b.items[strings.ToLower(winPath)] = rec
	b.mu.Unlock()
	return rec, nil
}

func (b *e2eV2RecycleBackend) Recycle(absPath string) (recycleRecord, error) {
	return b.recycleOne(absPath)
}

func (b *e2eV2RecycleBackend) RecycleBatch(absPaths []string) ([]recycleRecord, []error) {
	recs := make([]recycleRecord, len(absPaths))
	errs := make([]error, len(absPaths))
	for i, p := range absPaths {
		recs[i], errs[i] = b.recycleOne(p)
	}
	return recs, errs
}

func (b *e2eV2RecycleBackend) FindRecycled(absPath string, since time.Time) (recycleRecord, bool) {
	winPath := filepath.Clean(stripWin32PrefixForShell(absPath))
	b.mu.Lock()
	defer b.mu.Unlock()
	rec, ok := b.items[strings.ToLower(winPath)]
	if !ok {
		return recycleRecord{}, false
	}
	return rec, true
}

func (b *e2eV2RecycleBackend) Exists(rec recycleRecord) bool {
	_, err := os.Lstat(rec.DataPath)
	return err == nil
}

func (b *e2eV2RecycleBackend) RestoreFile(rec recycleRecord, origPath string) error {
	if err := os.MkdirAll(filepath.Dir(origPath), 0o755); err != nil {
		return err
	}
	if err := os.Rename(rec.DataPath, origPath); err != nil {
		return err
	}
	_ = os.Remove(rec.InfoPath)
	return nil
}

func (b *e2eV2RecycleBackend) RemoveMetadata(rec recycleRecord) error {
	err := os.Remove(rec.InfoPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func (b *e2eV2RecycleBackend) BinRoots(driveFilter string) ([]shellops.RecycleBinRoot, error) {
	if driveFilter != "" && !strings.EqualFold(driveFilter, b.volRoot) {
		return []shellops.RecycleBinRoot{}, nil
	}
	return []shellops.RecycleBinRoot{{VolumeRoot: b.volRoot, BinDir: b.binDir}}, nil
}

func (b *e2eV2RecycleBackend) Empty(rootPath string, _ uint32) error {
	b.mu.Lock()
	b.emptied = append(b.emptied, rootPath)
	b.mu.Unlock()
	entries, err := os.ReadDir(b.binDir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		_ = os.RemoveAll(filepath.Join(b.binDir, e.Name()))
	}
	return nil
}

func (b *e2eV2RecycleBackend) NotifyChange(string) {}

// e2eFakeDriveBackend implements shellops.NetDriveBackend strictly in memory.
type e2eFakeDriveBackend struct {
	mu         sync.Mutex
	connected  []shellops.NetResource
	remembered []shellops.NetResource
	usedMask   uint32
	lastPass   string
	lastUser   string
	lastLocal  string
	lastRemote string
}

func (f *e2eFakeDriveBackend) Enumerate(scope uint32) ([]shellops.NetResource, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if scope == 1 {
		return slices.Clone(f.connected), nil
	}
	return slices.Clone(f.remembered), nil
}

func (f *e2eFakeDriveBackend) AddConnection(local, remote, username string, password *string, _ uint32) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastLocal = local
	f.lastRemote = remote
	f.lastUser = username
	if password != nil {
		f.lastPass = *password
	} else {
		f.lastPass = ""
	}
	f.connected = append(f.connected, shellops.NetResource{LocalName: local, RemoteName: remote, Provider: "Microsoft Windows Network"})
	if len(local) >= 2 {
		f.usedMask |= 1 << (strings.ToUpper(local)[0] - 'A')
	}
	return nil
}

func (f *e2eFakeDriveBackend) CancelConnection(name string, _ uint32, _ bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	kept := f.connected[:0]
	for _, r := range f.connected {
		if !strings.EqualFold(r.LocalName, name) && !strings.EqualFold(r.RemoteName, name) {
			kept = append(kept, r)
		}
	}
	f.connected = kept
	return nil
}

func (f *e2eFakeDriveBackend) GetConnection(local string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.connected {
		if strings.EqualFold(r.LocalName, local) {
			return r.RemoteName, nil
		}
	}
	return "", fmt.Errorf("not connected")
}

func (f *e2eFakeDriveBackend) LogicalDrives() (uint32, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.usedMask, nil
}

// e2eMemClipboardBackend implements shellops.ClipboardBackend strictly in memory.
type e2eMemClipboardBackend struct {
	mu      sync.Mutex
	formats map[uint32][]byte
	nextReg uint32
	regMap  map[string]uint32
	files   []string
}

func newE2EMemClipboardBackend() *e2eMemClipboardBackend {
	return &e2eMemClipboardBackend{
		formats: make(map[uint32][]byte),
		nextReg: 0xC000,
		regMap:  make(map[string]uint32),
	}
}

func (m *e2eMemClipboardBackend) LockThread() func()            { return func() {} }
func (m *e2eMemClipboardBackend) CreateOwner() (uintptr, error) { return 1, nil }
func (m *e2eMemClipboardBackend) DestroyOwner(uintptr)          {}
func (m *e2eMemClipboardBackend) Open(uintptr) error            { return nil }
func (m *e2eMemClipboardBackend) Close()                        {}
func (m *e2eMemClipboardBackend) Sleep(time.Duration)           {}

func (m *e2eMemClipboardBackend) Empty() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.formats = make(map[uint32][]byte)
	m.files = nil
	return nil
}

func (m *e2eMemClipboardBackend) IsFormatAvailable(format uint32) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.formats[format]
	return ok
}

func (m *e2eMemClipboardBackend) RegisterFormat(name string) (uint32, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if id, ok := m.regMap[name]; ok {
		return id, nil
	}
	m.nextReg++
	m.regMap[name] = m.nextReg
	return m.nextReg, nil
}

func (m *e2eMemClipboardBackend) GetRawData(format uint32, maxBytes int) (int, []byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	b, ok := m.formats[format]
	if !ok {
		return 0, nil, errors.New("format unavailable")
	}
	if maxBytes > 0 && len(b) > maxBytes {
		return len(b), nil, shellops.ErrOversized
	}
	return len(b), slices.Clone(b), nil
}

func (m *e2eMemClipboardBackend) SetRawData(format uint32, data []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.formats[format] = slices.Clone(data)
	return nil
}

func (m *e2eMemClipboardBackend) GetHDropFiles(maxFiles int) (int, []string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.files) > maxFiles {
		return len(m.files), nil, shellops.ErrOversized
	}
	return len(m.files), slices.Clone(m.files), nil
}

func TestShellE2E_OpenAndReveal(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	doc := filepath.Join(t.TempDir(), "hello.txt")
	if err := os.WriteFile(doc, []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Real shellops.Open dry-run on file and URL.
	ans, raw, code := runJSONDispatch(t, "shell", "open", doc, "--dry-run", "--json")
	if code != 0 || ans.Data["targetKind"] != "file" || ans.Data["dryRun"] != true {
		t.Fatalf("open file dry-run: exit %d: %s", code, raw)
	}
	ans, raw, code = runJSONDispatch(t, "shell", "open", "https://example.com", "--dry-run", "--json")
	if code != 0 || ans.Data["targetKind"] != "url" {
		t.Fatalf("open url dry-run: exit %d: %s", code, raw)
	}

	// Refusal on dangerous URI and raw device path.
	if _, raw, code := runJSONDispatch(t, "shell", "open", "javascript:alert(1)", "--dry-run", "--json"); code != 10 {
		t.Fatalf("javascript URI should refuse with 10, got %d: %s", code, raw)
	}
	if _, raw, code := runJSONDispatch(t, "shell", "open", `\\.\PhysicalDrive0`, "--dry-run", "--json"); code != 10 {
		t.Fatalf("raw device path should refuse with 10, got %d: %s", code, raw)
	}

	// Real shellops.Reveal dry-run with explicit Explorer selects the file.
	ans, raw, code = runJSONDispatch(t, "shell", "reveal", doc, "--app=explorer", "--dry-run", "--json")
	if code != 0 || ans.Data["usedApp"] != "explorer" {
		t.Fatalf("reveal explorer dry-run: exit %d: %s", code, raw)
	}
	if got := fmt.Sprint(ans.Data["args"]); !strings.Contains(got, "/select,") {
		t.Fatalf("explorer reveal args should contain /select,: %v", got)
	}

	// Injected non-dry-run open & reveal (Commander-default + Explorer fallback).
	prevOpen, prevReveal := shellOpenFn, shellRevealFn
	t.Cleanup(func() { shellOpenFn, shellRevealFn = prevOpen, prevReveal })
	shellOpenFn = func(req shellops.OpenRequest) (shellops.OpenResult, error) {
		return shellops.OpenResult{Target: req.Target, Resolved: req.Target, TargetKind: "file", Launched: true}, nil
	}
	ans, raw, code = runJSONDispatch(t, "shell", "open", doc, "--json")
	if code != 0 || ans.Data["launched"] != true {
		t.Fatalf("injected open: exit %d: %s", code, raw)
	}

	shellRevealFn = func(req shellops.RevealRequest) (shellops.RevealResult, error) {
		used := "commander"
		if req.App == "explorer" {
			used = "explorer"
		}
		return shellops.RevealResult{Path: req.Path, Resolved: req.Path, RequestedApp: req.App, UsedApp: used, Launched: true}, nil
	}
	ans, raw, code = runJSONDispatch(t, "shell", "reveal", doc, "--json")
	if code != 0 || ans.Data["usedApp"] != "commander" || ans.Data["launched"] != true {
		t.Fatalf("reveal commander-default: exit %d: %s", code, raw)
	}
	ans, raw, code = runJSONDispatch(t, "shell", "reveal", doc, "--app=explorer", "--json")
	if code != 0 || ans.Data["usedApp"] != "explorer" || ans.Data["launched"] != true {
		t.Fatalf("reveal explorer fallback: exit %d: %s", code, raw)
	}
}

func TestShellE2E_ShortcutRoundTripAndHistoryMask(t *testing.T) {
	stateDir := t.TempDir()
	t.Setenv(statedir.EnvOverride, stateDir)
	dir := t.TempDir()
	lnk := filepath.Join(dir, "sample.lnk")
	target := filepath.Join(dir, "app.exe")
	if err := os.WriteFile(target, []byte("exe"), 0o644); err != nil {
		t.Fatal(err)
	}
	icon := filepath.Join(dir, "app.ico")
	if err := os.WriteFile(icon, []byte("ico"), 0o644); err != nil {
		t.Fatal(err)
	}
	secretToken := "super_secret_token_9876"

	// Dry-run does not create the shortcut file.
	ans, raw, code := runJSONDispatch(t, "shell", "shortcut", "create", lnk, "--target", target, "--dry-run", "--json")
	if code != 0 || ans.Data["dryRun"] != true || ans.Data["written"] != false {
		t.Fatalf("shortcut create dry-run: exit %d: %s", code, raw)
	}
	if _, err := os.Stat(lnk); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("dry-run should not write %s", lnk)
	}

	// Real COM create + read back.
	_, raw, code = runJSONDispatch(t, "shell", "shortcut", "create", lnk,
		"--target", target,
		"--args", "--token="+secretToken,
		"--working-dir", dir,
		"--description", "Sample Shortcut",
		"--icon", icon,
		"--icon-index", "2",
		"--window-style", "minimized",
		"--json")
	if code != 0 {
		t.Fatalf("shortcut create: exit %d: %s", code, raw)
	}
	ans, raw, code = runJSONDispatch(t, "shell", "shortcut", "read", lnk, "--json")
	if code != 0 {
		t.Fatalf("shortcut read: exit %d: %s", code, raw)
	}
	if !strings.EqualFold(fmt.Sprint(ans.Data["targetPath"]), target) {
		t.Errorf("targetPath=%v, want %v", ans.Data["targetPath"], target)
	}
	if ans.Data["arguments"] != "--token="+secretToken {
		t.Errorf("arguments=%v, want --token=%s", ans.Data["arguments"], secretToken)
	}
	if !strings.EqualFold(fmt.Sprint(ans.Data["workingDir"]), dir) {
		t.Errorf("workingDir=%v, want %v", ans.Data["workingDir"], dir)
	}
	if !strings.EqualFold(fmt.Sprint(ans.Data["iconPath"]), icon) {
		t.Errorf("iconPath=%v, want %v", ans.Data["iconPath"], icon)
	}
	if ans.Data["windowStyle"] != "minimized" {
		t.Errorf("windowStyle=%v, want minimized", ans.Data["windowStyle"])
	}

	// Overwrite refused without --overwrite.
	if ans, raw, code = runJSONDispatch(t, "shell", "shortcut", "create", lnk, "--target", target, "--json"); code != 10 || ans.Reason != reasonConflict {
		t.Fatalf("overwrite without flag should refuse (10 conflict), got %d %s: %s", code, ans.Reason, raw)
	}

	// Update description only.
	ans, raw, code = runJSONDispatch(t, "shell", "shortcut", "update", lnk, "--description", "Updated Desc", "--json")
	if code != 0 || ans.Data["description"] != "Updated Desc" {
		t.Fatalf("shortcut update: exit %d: %s", code, raw)
	}

	// Verify history redaction masks secret inside --args.
	redacted := strings.Join(redactCredentialArgs([]string{"filedo", "shell", "shortcut", "create", lnk, "--target", target, "--args", "--token=" + secretToken}), " ")
	if strings.Contains(redacted, secretToken) {
		t.Fatalf("secret token leaked after redactCredentialArgs: %s", redacted)
	}
}

func TestShellE2E_RecycleDeleteListRestoreAndEmptyGuard(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	t.Setenv("FILEDO_AUTO_CONFIRM", "")
	work := t.TempDir()
	bin := newE2EV2RecycleBackend(t, work)
	target := filepath.Join(work, "precious.txt")
	const body = "do-not-lose-this-data"
	if err := os.WriteFile(target, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}

	// Delete via FileDO (to isolated v2 recycle bin).
	_, raw, code := runJSONDispatch(t, "delete", target, "--yes", "--json")
	if code != 0 {
		t.Fatalf("filedo delete: exit %d: %s", code, raw)
	}
	if _, err := os.Stat(target); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("file should have moved out of %s", target)
	}

	// List recycle bin and locate item.
	ans, raw, code := runJSONDispatch(t, "shell", "recycle", "list", "--json")
	if code != 0 {
		t.Fatalf("recycle list: exit %d: %s", code, raw)
	}
	items, _ := ans.Data["items"].([]interface{})
	if len(items) != 1 {
		t.Fatalf("expected 1 recycle item, got %d: %s", len(items), raw)
	}
	item := items[0].(map[string]interface{})
	id := fmt.Sprint(item["id"])

	// Refuse empty without confirm token, even with --force and --yes.
	for _, args := range [][]string{
		{"shell", "recycle", "empty", "--json"},
		{"shell", "recycle", "empty", "--force", "--yes", "--json"},
		{"shell", "recycle", "empty", "--confirm", "wrong", "--force", "--yes", "--json"},
	} {
		ans, raw, code = runJSONDispatch(t, args...)
		if code != 10 || ans.Reason != reasonNeedsConfirmation {
			t.Fatalf("empty %v should refuse with 10/%s, got %d/%s: %s", args, reasonNeedsConfirmation, code, ans.Reason, raw)
		}
	}
	if len(bin.emptied) != 0 {
		t.Fatalf("bin must not be emptied without confirm=EMPTY")
	}

	// Restore item selectively.
	ans, raw, code = runJSONDispatch(t, "shell", "recycle", "restore", "--id", id, "--json")
	if code != 0 || ans.Data["restored"] != true {
		t.Fatalf("recycle restore: exit %d: %s", code, raw)
	}
	gotBody, err := os.ReadFile(target)
	if err != nil || string(gotBody) != body {
		t.Fatalf("restored content mismatch: %q err=%v", gotBody, err)
	}

	// Refuse silent overwrite on restore when destination already exists.
	other := filepath.Join(work, "clash.txt")
	if err := os.WriteFile(other, []byte("recycled"), 0o644); err != nil {
		t.Fatal(err)
	}
	rec, err := bin.Recycle(other)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(other, []byte("keep-existing"), 0o644); err != nil {
		t.Fatal(err)
	}
	clashID := strings.TrimPrefix(filepath.Base(rec.InfoPath), "$I")
	ans, raw, code = runJSONDispatch(t, "shell", "recycle", "restore", "--id", clashID, "--json")
	if code != 10 || ans.Reason != reasonConflict {
		t.Fatalf("restore over existing file should refuse (10 conflict), got %d/%s: %s", code, ans.Reason, raw)
	}

	// Dry-run empty succeeds without touching bin; explicit --confirm EMPTY empties.
	ans, raw, code = runJSONDispatch(t, "shell", "recycle", "empty", "--dry-run", "--json")
	if code != 0 || ans.Data["dryRun"] != true || ans.Data["emptied"] != false {
		t.Fatalf("empty dry-run: exit %d: %s", code, raw)
	}
	ans, raw, code = runJSONDispatch(t, "shell", "recycle", "empty", "--confirm", "EMPTY", "--json")
	if code != 0 || ans.Data["emptied"] != true {
		t.Fatalf("empty with EMPTY confirm: exit %d: %s", code, raw)
	}
}

func TestShellE2E_HandlerReadOnly(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	ans, raw, code := runJSONDispatch(t, "shell", "handler", ".txt", "--json")
	if code != 0 || ans.Data["readOnly"] != true || ans.Data["queryKind"] != "extension" {
		t.Fatalf("handler .txt: exit %d: %s", code, raw)
	}
	if _, raw, code = runJSONDispatch(t, "shell", "handler", ".filedo-no-such-ext-9999", "--json"); code != 11 {
		t.Fatalf("unknown extension should exit 11, got %d: %s", code, raw)
	}
	if _, raw, code = runJSONDispatch(t, "shell", "handler", "javascript:", "--json"); code != 10 {
		t.Fatalf("javascript: handler query should refuse with 10, got %d: %s", code, raw)
	}
}

func TestShellE2E_DriveAndCredentialSafety(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	fake := &e2eFakeDriveBackend{usedMask: 1 << 2} // C: used
	restore := shellops.SetNetDriveBackend(fake)
	t.Cleanup(restore)

	const envName = "FILEDO_TEST_SHARE_PW_2027"
	const envSecret = "SuperSecretDrivePass!42"
	t.Setenv(envName, envSecret)

	// Inline --password is refused and redacted in history screening.
	_, raw, code := runJSONDispatch(t, "shell", "drive", "connect", `\\srv\share`, "--drive", "Z:", "--password", envSecret, "--json")
	if code != 10 {
		t.Fatalf("inline --password should refuse with 10, got %d: %s", code, raw)
	}
	if strings.Contains(raw, envSecret) {
		t.Fatalf("inline password leaked in JSON output: %s", raw)
	}
	redacted := strings.Join(redactCredentialArgs([]string{"filedo", "shell", "drive", "connect", `\\srv\share`, "--drive", "Z:", "--password", envSecret}), " ")
	if strings.Contains(redacted, envSecret) {
		t.Fatalf("inline password leaked after redactCredentialArgs: %s", redacted)
	}

	// Connect using --password-env succeeds.
	ans, raw, code := runJSONDispatch(t, "shell", "drive", "connect", `\\srv\share`, "--drive", "Z:", "--username", "alice", "--password-env", envName, "--json")
	if code != 0 || ans.Data["connected"] != true || fake.lastPass != envSecret {
		t.Fatalf("drive connect: exit %d: %s", code, raw)
	}

	// List shows Z:.
	ans, raw, code = runJSONDispatch(t, "shell", "drive", "list", "--json")
	if code != 0 || fmt.Sprint(ans.Data["count"]) != "1" {
		t.Fatalf("drive list: exit %d: %s", code, raw)
	}

	// Disconnect refuses system drive C:.
	if _, raw, code = runJSONDispatch(t, "shell", "drive", "disconnect", "C:", "--json"); code != 10 {
		t.Fatalf("disconnect C: should refuse with 10, got %d: %s", code, raw)
	}

	// Disconnect Z: succeeds.
	ans, raw, code = runJSONDispatch(t, "shell", "drive", "disconnect", "Z:", "--json")
	if code != 0 || ans.Data["disconnected"] != true {
		t.Fatalf("drive disconnect Z:: exit %d: %s", code, raw)
	}
}

func TestShellE2E_ClipboardGuardsAndHistorySafety(t *testing.T) {
	stateDir := t.TempDir()
	t.Setenv(statedir.EnvOverride, stateDir)
	mem := newE2EMemClipboardBackend()
	restore := shellops.SetClipboardBackend(mem)
	t.Cleanup(restore)

	// Write and read round-trip within size cap.
	payload := "clipboard-payload-unique-2027"
	ans, raw, code := runJSONDispatch(t, "shell", "clipboard", "write", "--text", payload, "--max-bytes", "64", "--json")
	if code != 0 || ans.Data["written"] != true {
		t.Fatalf("clipboard write: exit %d: %s", code, raw)
	}
	ans, raw, code = runJSONDispatch(t, "shell", "clipboard", "read", "--format", "text", "--max-bytes", "64", "--json")
	if code != 0 || ans.Data["text"] != payload {
		t.Fatalf("clipboard read: exit %d: %s", code, raw)
	}

	// Oversized reject via --max-bytes guardrail.
	ans, raw, code = runJSONDispatch(t, "shell", "clipboard", "write", "--text", strings.Repeat("x", 100), "--max-bytes", "32", "--json")
	if code != 10 || ans.Reason != reasonFileTooLarge {
		t.Fatalf("oversized write should exit 10/%s, got %d/%s: %s", reasonFileTooLarge, code, ans.Reason, raw)
	}

	// Secret guard refuse on write.
	fakeSecret := "ghp_1234567890abcdefghijklmnop"
	ans, raw, code = runJSONDispatch(t, "shell", "clipboard", "write", "--text", fakeSecret, "--secret-mode", "refuse", "--json")
	if code != 12 || ans.Reason != "secret-detected" {
		t.Fatalf("secret write refuse should exit 12/secret-detected, got %d/%s: %s", code, ans.Reason, raw)
	}

	// Secret warn write + mask read.
	ans, raw, code = runJSONDispatch(t, "shell", "clipboard", "write", "--text", "token="+fakeSecret, "--secret-mode", "warn", "--json")
	if code != 0 || ans.Data["secretWarning"] != true {
		t.Fatalf("secret write warn: exit %d: %s", code, raw)
	}
	ans, raw, code = runJSONDispatch(t, "shell", "clipboard", "read", "--format", "text", "--secret-mode", "mask", "--json")
	if code != 0 || strings.Contains(fmt.Sprint(ans.Data["text"]), fakeSecret) || ans.Data["masked"] != true {
		t.Fatalf("secret read mask: exit %d: %s", code, raw)
	}

	// Clear clipboard.
	ans, raw, code = runJSONDispatch(t, "shell", "clipboard", "clear", "--json")
	if code != 0 || ans.Data["cleared"] != true {
		t.Fatalf("clipboard clear: exit %d: %s", code, raw)
	}

	// Verify clipboard payload is never preserved in redactCredentialArgs.
	redacted := strings.Join(redactCredentialArgs([]string{"filedo", "shell", "clipboard", "write", "--text", payload}), " ")
	if strings.Contains(redacted, payload) {
		t.Fatalf("clipboard payload leaked after redactCredentialArgs: %s", redacted)
	}
}

func TestShellE2E_McpDesktopTool(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	mem := newE2EMemClipboardBackend()
	restoreClip := shellops.SetClipboardBackend(mem)
	t.Cleanup(restoreClip)
	bin := newE2EV2RecycleBackend(t, t.TempDir())
	_ = bin

	tools := mcpTestTools(t)
	desk, ok := tools["desktop"]
	if !ok || desk.group == nil {
		t.Fatalf("desktop grouped tool missing from mcpToolList()")
	}
	if len(desk.group.actions) != 15 {
		t.Fatalf("desktop has %d actions, want 15", len(desk.group.actions))
	}

	// Non-bypassable recycle_empty confirmation and drive_connect password-env-only schema.
	ans, raw, code := mcpTestRun(t, "desktop", mcpGroupTestArgs("recycle_empty", `{}`))
	if code != 10 || ans.Reason != reasonNeedsConfirmation {
		t.Fatalf("MCP recycle_empty without confirm should refuse (10/%s), got %d/%s: %s", reasonNeedsConfirmation, code, ans.Reason, raw)
	}
	if _, err := mcpTestLine(t, "desktop", mcpGroupTestArgs("recycle_empty", `{"force":true}`)); err == nil || failureExitCode(err) != 10 {
		t.Fatalf("MCP recycle_empty must not expose force, got %v", err)
	}
	if _, err := mcpTestLine(t, "desktop", mcpGroupTestArgs("drive_connect", `{"remote":"\\\\srv\\share","password":"secret"}`)); err == nil || failureExitCode(err) != 10 {
		t.Fatalf("MCP drive_connect must refuse inline password, got %v", err)
	}
	if _, err := mcpTestLine(t, "desktop", mcpGroupTestArgs("drive_connect", `{"remote":"\\\\srv\\share","password-env":"SHARE_PW","dry-run":true}`)); err != nil {
		t.Fatalf("MCP drive_connect password-env should succeed: %v", err)
	}

	// Real handler + clipboard round-trip through MCP dispatch.
	ans, raw, code = mcpTestRun(t, "desktop", mcpGroupTestArgs("handler", `{"target":".txt"}`))
	if code != 0 || ans.Data["readOnly"] != true {
		t.Fatalf("MCP desktop handler .txt: exit %d: %s", code, raw)
	}
	ans, raw, code = mcpTestRun(t, "desktop", mcpGroupTestArgs("clipboard_write", `{"text":"from-mcp"}`))
	if code != 0 || ans.Data["written"] != true {
		t.Fatalf("MCP desktop clipboard_write: exit %d: %s", code, raw)
	}
	ans, raw, code = mcpTestRun(t, "desktop", mcpGroupTestArgs("clipboard_read", `{"format":"text"}`))
	if code != 0 || ans.Data["text"] != "from-mcp" {
		t.Fatalf("MCP desktop clipboard_read: exit %d: %s", code, raw)
	}

	// Shortcut create + read via MCP.
	dir := t.TempDir()
	lnk := filepath.Join(dir, "mcp.lnk")
	target := filepath.Join(dir, "t.exe")
	if err := os.WriteFile(target, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	createArgs, _ := json.Marshal(map[string]any{"path": lnk, "target": target, "description": "MCP Link"})
	ans, raw, code = mcpTestRun(t, "desktop", mcpGroupTestArgs("shortcut_create", string(createArgs)))
	if code != 0 || ans.Data["written"] != true {
		t.Fatalf("MCP desktop shortcut_create: exit %d: %s", code, raw)
	}
	readArgs, _ := json.Marshal(map[string]any{"path": lnk})
	ans, raw, code = mcpTestRun(t, "desktop", mcpGroupTestArgs("shortcut_read", string(readArgs)))
	if code != 0 || ans.Data["description"] != "MCP Link" {
		t.Fatalf("MCP desktop shortcut_read: exit %d: %s", code, raw)
	}
}
