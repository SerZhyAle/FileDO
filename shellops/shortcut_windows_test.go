//go:build windows

package shellops

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/go-ole/go-ole"
)

func strPtr(s string) *string { return &s }
func i32Ptr(v int32) *int32   { return &v }

func makeShortcutFixtures(t *testing.T) (target, workDir, iconPath string) {
	t.Helper()
	dir := t.TempDir()
	// Windows stores the long path; TEMP may hold a short one (RUNNER~1).
	if long, err := filepath.EvalSymlinks(dir); err == nil {
		dir = long
	}
	target = filepath.Join(dir, "sample app.exe")
	iconPath = filepath.Join(dir, "sample icon.ico")
	workDir = filepath.Join(dir, "work dir")
	if err := os.WriteFile(target, []byte("MZ"), 0o600); err != nil {
		t.Fatalf("write target fixture: %v", err)
	}
	if err := os.WriteFile(iconPath, []byte("ICO"), 0o600); err != nil {
		t.Fatalf("write icon fixture: %v", err)
	}
	if err := os.Mkdir(workDir, 0o700); err != nil {
		t.Fatalf("mkdir workDir fixture: %v", err)
	}
	return target, workDir, iconPath
}

func TestShortcutCreateAndReadRoundTrip(t *testing.T) {
	target, workDir, iconPath := makeShortcutFixtures(t)
	lnkDir := t.TempDir()
	lnkPath := filepath.Join(lnkDir, "my shortcut.lnk")

	created, err := CreateShortcut(CreateShortcutRequest{
		Path:        lnkPath,
		TargetPath:  target,
		Arguments:   `--mode fast --label "alpha beta"`,
		WorkingDir:  workDir,
		Description: "FileDO round-trip shortcut",
		IconPath:    iconPath,
		IconIndex:   2,
		WindowStyle: WindowStyleMaximized,
	})
	if err != nil {
		t.Fatalf("CreateShortcut failed: %v", err)
	}
	if !created.Written || created.DryRun || created.Overwrote {
		t.Fatalf("unexpected flags: written=%v dryRun=%v overwrote=%v", created.Written, created.DryRun, created.Overwrote)
	}

	got, err := ReadShortcut(lnkPath)
	if err != nil {
		t.Fatalf("ReadShortcut failed: %v", err)
	}
	if !strings.EqualFold(got.TargetPath, target) {
		t.Errorf("TargetPath = %q, want %q", got.TargetPath, target)
	}
	if got.Arguments != `--mode fast --label "alpha beta"` {
		t.Errorf("Arguments = %q, want %q", got.Arguments, `--mode fast --label "alpha beta"`)
	}
	if !strings.EqualFold(got.WorkingDir, workDir) {
		t.Errorf("WorkingDir = %q, want %q", got.WorkingDir, workDir)
	}
	if got.Description != "FileDO round-trip shortcut" {
		t.Errorf("Description = %q, want %q", got.Description, "FileDO round-trip shortcut")
	}
	if !strings.EqualFold(got.IconPath, iconPath) {
		t.Errorf("IconPath = %q, want %q", got.IconPath, iconPath)
	}
	if got.IconIndex != 2 {
		t.Errorf("IconIndex = %d, want 2", got.IconIndex)
	}
	if got.WindowStyle != WindowStyleMaximized || got.ShowCmd != ShowCmdMaximized {
		t.Errorf("WindowStyle/ShowCmd = (%q, %d), want (%q, %d)", got.WindowStyle, got.ShowCmd, WindowStyleMaximized, ShowCmdMaximized)
	}
	if got.Summary == "" {
		t.Error("expected non-empty Summary")
	}

	entries, err := os.ReadDir(lnkDir)
	if err != nil {
		t.Fatalf("ReadDir failed: %v", err)
	}
	for _, e := range entries {
		if strings.Contains(e.Name(), ".filedo-tmp-") {
			t.Errorf("leftover temp file found: %s", e.Name())
		}
	}
}

func TestShortcutWindowStylesRoundTrip(t *testing.T) {
	target, _, _ := makeShortcutFixtures(t)
	cases := []struct {
		name      string
		reqStyle  string
		wantStyle string
		wantShow  int32
	}{
		{name: "default_empty", reqStyle: "", wantStyle: WindowStyleNormal, wantShow: ShowCmdNormal},
		{name: "normal", reqStyle: "normal", wantStyle: WindowStyleNormal, wantShow: ShowCmdNormal},
		{name: "minimized", reqStyle: "MINIMIZED", wantStyle: WindowStyleMinimized, wantShow: ShowCmdMinimized},
		{name: "maximized", reqStyle: "Maximized", wantStyle: WindowStyleMaximized, wantShow: ShowCmdMaximized},
		{name: "hidden", reqStyle: "hidden", wantStyle: WindowStyleHidden, wantShow: ShowCmdHidden},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			lnkPath := filepath.Join(t.TempDir(), tc.name+".lnk")
			res, err := CreateShortcut(CreateShortcutRequest{
				Path:        lnkPath,
				TargetPath:  target,
				WindowStyle: tc.reqStyle,
			})
			if err != nil {
				t.Fatalf("CreateShortcut(%q) failed: %v", tc.reqStyle, err)
			}
			if res.WindowStyle != tc.wantStyle || res.ShowCmd != tc.wantShow {
				t.Fatalf("create result = (%q, %d), want (%q, %d)", res.WindowStyle, res.ShowCmd, tc.wantStyle, tc.wantShow)
			}
			got, err := ReadShortcut(lnkPath)
			if err != nil {
				t.Fatalf("ReadShortcut(%q) failed: %v", tc.reqStyle, err)
			}
			if got.WindowStyle != tc.wantStyle || got.ShowCmd != tc.wantShow {
				t.Fatalf("read result = (%q, %d), want (%q, %d)", got.WindowStyle, got.ShowCmd, tc.wantStyle, tc.wantShow)
			}
		})
	}
}

func TestShortcutOverwriteRefusalAndAllow(t *testing.T) {
	target, _, _ := makeShortcutFixtures(t)
	lnkPath := filepath.Join(t.TempDir(), "existing.lnk")

	if _, err := CreateShortcut(CreateShortcutRequest{
		Path:        lnkPath,
		TargetPath:  target,
		Description: "original",
	}); err != nil {
		t.Fatalf("initial create failed: %v", err)
	}

	if _, err := CreateShortcut(CreateShortcutRequest{
		Path:        lnkPath,
		TargetPath:  target,
		Description: "replacement",
		Overwrite:   false,
	}); !errors.Is(err, ErrRefused) {
		t.Fatalf("expected ErrRefused without overwrite, got: %v", err)
	}

	if _, err := CreateShortcut(CreateShortcutRequest{
		Path:        lnkPath,
		TargetPath:  target,
		Description: "replacement-dry",
		Overwrite:   false,
		DryRun:      true,
	}); !errors.Is(err, ErrRefused) {
		t.Fatalf("expected ErrRefused on dry-run without overwrite, got: %v", err)
	}

	stillOrig, err := ReadShortcut(lnkPath)
	if err != nil {
		t.Fatalf("ReadShortcut failed: %v", err)
	}
	if stillOrig.Description != "original" {
		t.Fatalf("original shortcut was modified: Description = %q", stillOrig.Description)
	}

	overRes, err := CreateShortcut(CreateShortcutRequest{
		Path:        lnkPath,
		TargetPath:  target,
		Description: "replaced",
		Overwrite:   true,
	})
	if err != nil {
		t.Fatalf("overwrite create failed: %v", err)
	}
	if !overRes.Written || !overRes.Overwrote {
		t.Fatalf("unexpected flags: written=%v overwrote=%v", overRes.Written, overRes.Overwrote)
	}
	after, err := ReadShortcut(lnkPath)
	if err != nil {
		t.Fatalf("ReadShortcut after overwrite failed: %v", err)
	}
	if after.Description != "replaced" {
		t.Fatalf("Description after overwrite = %q, want %q", after.Description, "replaced")
	}
}

func TestShortcutDryRunCreateAndUpdate(t *testing.T) {
	target, workDir, _ := makeShortcutFixtures(t)
	lnkPath := filepath.Join(t.TempDir(), "preview.lnk")

	dryCreate, err := CreateShortcut(CreateShortcutRequest{
		Path:        lnkPath,
		TargetPath:  target,
		WorkingDir:  workDir,
		Description: "dry create",
		DryRun:      true,
	})
	if err != nil {
		t.Fatalf("dry-run CreateShortcut failed: %v", err)
	}
	if !dryCreate.DryRun || dryCreate.Written {
		t.Fatalf("unexpected dry-run flags: dryRun=%v written=%v", dryCreate.DryRun, dryCreate.Written)
	}
	if !strings.HasPrefix(dryCreate.Summary, "dry run: ") {
		t.Errorf("Summary = %q, want prefix %q", dryCreate.Summary, "dry run: ")
	}
	if _, statErr := os.Stat(lnkPath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("dry-run CreateShortcut must not create file, stat err=%v", statErr)
	}

	if _, err := CreateShortcut(CreateShortcutRequest{
		Path:        lnkPath,
		TargetPath:  target,
		Description: "before",
		Arguments:   "--keep",
	}); err != nil {
		t.Fatalf("real CreateShortcut failed: %v", err)
	}

	dryUpdate, err := UpdateShortcut(UpdateShortcutRequest{
		Path:        lnkPath,
		Description: strPtr("after-dry"),
		WindowStyle: strPtr(WindowStyleHidden),
		DryRun:      true,
	})
	if err != nil {
		t.Fatalf("dry-run UpdateShortcut failed: %v", err)
	}
	if !dryUpdate.DryRun || dryUpdate.Written {
		t.Fatalf("unexpected dry-run update flags: dryRun=%v written=%v", dryUpdate.DryRun, dryUpdate.Written)
	}
	if !strings.HasPrefix(dryUpdate.Summary, "dry run: ") {
		t.Errorf("dryUpdate.Summary = %q, want prefix %q", dryUpdate.Summary, "dry run: ")
	}
	wantChanged := []string{"description", "windowStyle"}
	if !slices.Equal(dryUpdate.ChangedFields, wantChanged) {
		t.Errorf("ChangedFields = %v, want %v", dryUpdate.ChangedFields, wantChanged)
	}

	got, err := ReadShortcut(lnkPath)
	if err != nil {
		t.Fatalf("ReadShortcut after dry-run update failed: %v", err)
	}
	if got.Description != "before" || got.WindowStyle != WindowStyleNormal || got.Arguments != "--keep" {
		t.Fatalf("dry-run UpdateShortcut mutated disk state: %+v", got)
	}
}

func TestShortcutUpdatePartialAndClear(t *testing.T) {
	target, workDir, iconPath := makeShortcutFixtures(t)
	lnkPath := filepath.Join(t.TempDir(), "partial.lnk")

	if _, err := CreateShortcut(CreateShortcutRequest{
		Path:        lnkPath,
		TargetPath:  target,
		Arguments:   "--alpha",
		WorkingDir:  workDir,
		Description: "initial desc",
		IconPath:    iconPath,
		IconIndex:   1,
		WindowStyle: WindowStyleMinimized,
	}); err != nil {
		t.Fatalf("CreateShortcut failed: %v", err)
	}

	upd, err := UpdateShortcut(UpdateShortcutRequest{
		Path:        lnkPath,
		Arguments:   strPtr(""),
		Description: strPtr(""),
		IconIndex:   i32Ptr(4),
	})
	if err != nil {
		t.Fatalf("UpdateShortcut failed: %v", err)
	}
	if !upd.Written || upd.DryRun {
		t.Fatalf("unexpected flags: written=%v dryRun=%v", upd.Written, upd.DryRun)
	}
	wantChanged := []string{"arguments", "description", "iconIndex"}
	if !slices.Equal(upd.ChangedFields, wantChanged) {
		t.Errorf("ChangedFields = %v, want %v", upd.ChangedFields, wantChanged)
	}

	got, err := ReadShortcut(lnkPath)
	if err != nil {
		t.Fatalf("ReadShortcut failed: %v", err)
	}
	if !strings.EqualFold(got.TargetPath, target) {
		t.Errorf("TargetPath changed: got %q, want %q", got.TargetPath, target)
	}
	if !strings.EqualFold(got.WorkingDir, workDir) {
		t.Errorf("WorkingDir changed: got %q, want %q", got.WorkingDir, workDir)
	}
	if got.Arguments != "" {
		t.Errorf("Arguments = %q, want empty", got.Arguments)
	}
	if got.Description != "" {
		t.Errorf("Description = %q, want empty", got.Description)
	}
	if !strings.EqualFold(got.IconPath, iconPath) {
		t.Errorf("IconPath changed: got %q, want %q", got.IconPath, iconPath)
	}
	if got.IconIndex != 4 {
		t.Errorf("IconIndex = %d, want 4", got.IconIndex)
	}
	if got.WindowStyle != WindowStyleMinimized || got.ShowCmd != ShowCmdMinimized {
		t.Errorf("WindowStyle/ShowCmd changed: got (%q, %d)", got.WindowStyle, got.ShowCmd)
	}

	if _, err := UpdateShortcut(UpdateShortcutRequest{Path: lnkPath}); !errors.Is(err, ErrInvalidTarget) {
		t.Errorf("zero-override UpdateShortcut err = %v, want ErrInvalidTarget", err)
	}

	missing := filepath.Join(t.TempDir(), "missing.lnk")
	if _, err := UpdateShortcut(UpdateShortcutRequest{
		Path:        missing,
		Description: strPtr("nope"),
	}); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing UpdateShortcut err = %v, want ErrNotFound", err)
	}
}

func TestShortcutValidationAndRawDeviceRejection(t *testing.T) {
	target, _, _ := makeShortcutFixtures(t)
	dir := t.TempDir()
	validLnk := filepath.Join(dir, "valid.lnk")

	// Non-.lnk and bare .lnk
	for _, bad := range []string{
		"",
		"   ",
		filepath.Join(dir, "nope.txt"),
		filepath.Join(dir, ".lnk"),
		filepath.Join(dir, "bad\x00.lnk"),
	} {
		if _, err := ReadShortcut(bad); !errors.Is(err, ErrInvalidTarget) {
			t.Errorf("ReadShortcut(%q) err = %v, want ErrInvalidTarget", bad, err)
		}
		if _, err := CreateShortcut(CreateShortcutRequest{Path: bad, TargetPath: target}); !errors.Is(err, ErrInvalidTarget) {
			t.Errorf("CreateShortcut(%q) err = %v, want ErrInvalidTarget", bad, err)
		}
	}

	// Raw device paths rejected
	for _, raw := range []string{`\\.\PhysicalDrive0\a.lnk`, `\\?\Volume{01234567-89ab-cdef-0123-456789abcdef}\a.lnk`} {
		if _, err := ReadShortcut(raw); !errors.Is(err, ErrRefused) {
			t.Errorf("ReadShortcut(%q) err = %v, want ErrRefused", raw, err)
		}
		if _, err := CreateShortcut(CreateShortcutRequest{Path: raw, TargetPath: target}); !errors.Is(err, ErrRefused) {
			t.Errorf("CreateShortcut(path=%q) err = %v, want ErrRefused", raw, err)
		}
	}
	for _, raw := range []string{`\\.\PhysicalDrive0`, `\\?\GLOBALROOT\Device\HarddiskVolume1`} {
		if _, err := CreateShortcut(CreateShortcutRequest{Path: validLnk, TargetPath: raw}); !errors.Is(err, ErrRefused) {
			t.Errorf("CreateShortcut(target=%q) err = %v, want ErrRefused", raw, err)
		}
		if _, err := CreateShortcut(CreateShortcutRequest{Path: validLnk, TargetPath: target, WorkingDir: raw}); !errors.Is(err, ErrRefused) {
			t.Errorf("CreateShortcut(workingDir=%q) err = %v, want ErrRefused", raw, err)
		}
		if _, err := CreateShortcut(CreateShortcutRequest{Path: validLnk, TargetPath: target, IconPath: raw}); !errors.Is(err, ErrRefused) {
			t.Errorf("CreateShortcut(iconPath=%q) err = %v, want ErrRefused", raw, err)
		}
	}

	// Invalid window style and missing target / parent dir
	if _, err := CreateShortcut(CreateShortcutRequest{Path: validLnk, TargetPath: ""}); !errors.Is(err, ErrInvalidTarget) {
		t.Errorf("empty targetPath err = %v, want ErrInvalidTarget", err)
	}
	if _, err := CreateShortcut(CreateShortcutRequest{Path: validLnk, TargetPath: target, WindowStyle: "fullscreen"}); !errors.Is(err, ErrInvalidTarget) {
		t.Errorf("invalid windowStyle err = %v, want ErrInvalidTarget", err)
	}
	if _, err := CreateShortcut(CreateShortcutRequest{Path: validLnk, TargetPath: target, Arguments: "a\x00b"}); !errors.Is(err, ErrInvalidTarget) {
		t.Errorf("NUL arguments err = %v, want ErrInvalidTarget", err)
	}
	missingParent := filepath.Join(dir, "no-such-dir", "a.lnk")
	if _, err := CreateShortcut(CreateShortcutRequest{Path: missingParent, TargetPath: target}); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing parent err = %v, want ErrNotFound", err)
	}

	// Directory ending in .lnk
	dirLnk := filepath.Join(dir, "folder.lnk")
	if err := os.Mkdir(dirLnk, 0o700); err != nil {
		t.Fatalf("mkdir dirLnk: %v", err)
	}
	if _, err := ReadShortcut(dirLnk); !errors.Is(err, ErrInvalidTarget) {
		t.Errorf("ReadShortcut(dir) err = %v, want ErrInvalidTarget", err)
	}
	if _, err := CreateShortcut(CreateShortcutRequest{Path: dirLnk, TargetPath: target, Overwrite: true}); !errors.Is(err, ErrRefused) {
		t.Errorf("CreateShortcut(dir) err = %v, want ErrRefused", err)
	}
}

func TestShortcutCmdMaskRedaction(t *testing.T) {
	dir := t.TempDir()
	sevenZip := filepath.Join(dir, "7z.exe")
	if err := os.WriteFile(sevenZip, []byte("MZ"), 0o600); err != nil {
		t.Fatalf("write 7z fixture: %v", err)
	}
	lnkPath := filepath.Join(dir, "secret.lnk")
	secrets := []string{
		"SuperSecretPass42",
		"ghp_1234567890abcdefghij",
		"sk-abcdef1234567890xy",
		"SevenZipPw99",
		"UrlSecret77",
	}
	rawArgs := `--password ` + secrets[0] +
		` --token ` + secrets[1] +
		` --api-key=` + secrets[2] +
		` -p` + secrets[3] +
		` https://alice:` + secrets[4] + `@example.com/api`

	assertRedacted := func(label, summary string) {
		t.Helper()
		for _, sec := range secrets {
			if strings.Contains(summary, sec) {
				t.Errorf("%s summary leaked secret %q: %s", label, sec, summary)
			}
		}
		if !strings.Contains(summary, "***") {
			t.Errorf("%s summary missing redaction marker '***': %s", label, summary)
		}
	}

	dryCreate, err := CreateShortcut(CreateShortcutRequest{
		Path:       lnkPath,
		TargetPath: sevenZip,
		Arguments:  rawArgs,
		DryRun:     true,
	})
	if err != nil {
		t.Fatalf("dry create failed: %v", err)
	}
	assertRedacted("dry-create", dryCreate.Summary)

	created, err := CreateShortcut(CreateShortcutRequest{
		Path:       lnkPath,
		TargetPath: sevenZip,
		Arguments:  rawArgs,
	})
	if err != nil {
		t.Fatalf("create failed: %v", err)
	}
	assertRedacted("create", created.Summary)

	readInfo, err := ReadShortcut(lnkPath)
	if err != nil {
		t.Fatalf("read failed: %v", err)
	}
	assertRedacted("read", readInfo.Summary)
	if readInfo.Arguments != rawArgs {
		t.Errorf("ReadShortcut must preserve exact stored Arguments, got %q", readInfo.Arguments)
	}

	dryUpd, err := UpdateShortcut(UpdateShortcutRequest{
		Path:        lnkPath,
		Description: strPtr("updated note"),
		DryRun:      true,
	})
	if err != nil {
		t.Fatalf("dry update failed: %v", err)
	}
	assertRedacted("dry-update", dryUpd.Summary)

	upd, err := UpdateShortcut(UpdateShortcutRequest{
		Path:        lnkPath,
		Description: strPtr("updated note"),
	})
	if err != nil {
		t.Fatalf("update failed: %v", err)
	}
	assertRedacted("update", upd.Summary)
}

func TestShortcutRunsSafelyFromMTAThread(t *testing.T) {
	target, _, _ := makeShortcutFixtures(t)
	lnkPath := filepath.Join(t.TempDir(), "mta.lnk")

	errCh := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		uninit := false
		if err := ole.CoInitializeEx(0, ole.COINIT_MULTITHREADED); err == nil {
			uninit = true
		} else if oleErr, ok := err.(*ole.OleError); ok && uint32(oleErr.Code()) == comSFalse {
			uninit = true
		} else {
			errCh <- err
			return
		}
		if uninit {
			defer ole.CoUninitialize()
		}

		if _, err := CreateShortcut(CreateShortcutRequest{
			Path:        lnkPath,
			TargetPath:  target,
			Arguments:   "--from-mta",
			WindowStyle: WindowStyleHidden,
		}); err != nil {
			errCh <- err
			return
		}
		info, err := ReadShortcut(lnkPath)
		if err != nil {
			errCh <- err
			return
		}
		if info.Arguments != "--from-mta" || info.WindowStyle != WindowStyleHidden {
			errCh <- errors.New("unexpected MTA round-trip result: " + info.Summary)
			return
		}
		if _, err := UpdateShortcut(UpdateShortcutRequest{
			Path:        lnkPath,
			Description: strPtr("mta-ok"),
		}); err != nil {
			errCh <- err
			return
		}
		errCh <- nil
	}()

	if err := <-errCh; err != nil {
		t.Fatalf("MTA caller failed: %v", err)
	}
}
