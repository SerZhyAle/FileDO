//go:build windows

package shellops

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unsafe"
)

func saveOpenRevealSeams(t *testing.T) {
	t.Helper()
	origOpenStat := openStatFn
	origOpenAbs := openAbsFn
	origOpenExec := openShellExecuteFn
	origOpenSess := openSessionInfoFn

	origRevStat := revealStatFn
	origRevAbs := revealAbsFn
	origRevExe := revealExecutablePathFn
	origRevEval := revealEvalSymlinksFn
	origRevReg := revealRegistryCommanderDirFn
	origRevFind := revealFindCommanderFn
	origRevExp := revealExplorerPathFn
	origRevLaunch := revealLaunchFn
	origRevSess := revealSessionInfoFn

	t.Cleanup(func() {
		openStatFn = origOpenStat
		openAbsFn = origOpenAbs
		openShellExecuteFn = origOpenExec
		openSessionInfoFn = origOpenSess

		revealStatFn = origRevStat
		revealAbsFn = origRevAbs
		revealExecutablePathFn = origRevExe
		revealEvalSymlinksFn = origRevEval
		revealRegistryCommanderDirFn = origRevReg
		revealFindCommanderFn = origRevFind
		revealExplorerPathFn = origRevExp
		revealLaunchFn = origRevLaunch
		revealSessionInfoFn = origRevSess
	})
}

func TestShellExecuteInfoWSize(t *testing.T) {
	// Win64 SHELLEXECUTEINFOW must be exactly 112 bytes on amd64.
	if unsafe.Sizeof(uintptr(0)) == 8 {
		if got := unsafe.Sizeof(shellExecuteInfoW{}); got != 112 {
			t.Fatalf("sizeof(shellExecuteInfoW) = %d, want 112", got)
		}
	}
}

func TestOpenFileDirAndURL(t *testing.T) {
	saveOpenRevealSeams(t)
	tmp := t.TempDir()
	filePath := filepath.Join(tmp, "report.txt")
	if err := os.WriteFile(filePath, []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}

	var calls int
	var lastTarget, lastVerb, lastParams, lastWorkDir string
	var lastShow int32
	openShellExecuteFn = func(target, verb, params, workDir string, showCmd int32) error {
		calls++
		lastTarget, lastVerb, lastParams, lastWorkDir, lastShow = target, verb, params, workDir, showCmd
		return nil
	}
	openSessionInfoFn = func() SessionStatus {
		return SessionStatus{SessionID: 1, ActiveConsoleSessionID: 1, InteractiveDesktop: true}
	}

	res, err := Open(OpenRequest{Target: filePath, Verb: "edit", Parameters: "-n", WorkingDir: tmp})
	if err != nil {
		t.Fatalf("Open file failed: %v", err)
	}
	if !res.Launched || res.DryRun || res.TargetKind != TargetKindFile || calls != 1 {
		t.Fatalf("unexpected file open result: %+v (calls=%d)", res, calls)
	}
	if lastTarget != filePath || lastVerb != "edit" || lastParams != "-n" || lastWorkDir != tmp || lastShow != swShowNormal {
		t.Fatalf("unexpected launcher args: target=%q verb=%q params=%q dir=%q show=%d", lastTarget, lastVerb, lastParams, lastWorkDir, lastShow)
	}

	resDir, err := Open(OpenRequest{Target: tmp})
	if err != nil {
		t.Fatalf("Open dir failed: %v", err)
	}
	if resDir.TargetKind != TargetKindDir || !resDir.Launched {
		t.Fatalf("unexpected dir open result: %+v", resDir)
	}

	resURL, err := Open(OpenRequest{Target: "https://example.com/docs", Verb: "open"})
	if err != nil {
		t.Fatalf("Open URL failed: %v", err)
	}
	if resURL.TargetKind != TargetKindURL || !resURL.Launched || lastTarget != "https://example.com/docs" {
		t.Fatalf("unexpected URL open result: %+v", resURL)
	}
}

func TestOpenDryRunAndHeadlessSession(t *testing.T) {
	saveOpenRevealSeams(t)
	tmp := t.TempDir()
	called := false
	openShellExecuteFn = func(string, string, string, string, int32) error {
		called = true
		return nil
	}
	openSessionInfoFn = func() SessionStatus {
		return SessionStatus{SessionID: 0, ActiveConsoleSessionID: 1, InteractiveDesktop: false, HeadlessWarning: "Session 0"}
	}

	res, err := Open(OpenRequest{Target: tmp, DryRun: true})
	if err != nil {
		t.Fatalf("Open dry-run failed: %v", err)
	}
	if called || res.Launched || !res.DryRun {
		t.Fatalf("dry-run must not invoke launcher: called=%v res=%+v", called, res)
	}
	if res.Session.InteractiveDesktop || res.Session.HeadlessWarning != "Session 0" {
		t.Fatalf("expected headless session warning propagated: %+v", res.Session)
	}
}

func TestOpenRefusalsAndNotFound(t *testing.T) {
	saveOpenRevealSeams(t)
	tmp := t.TempDir()
	missing := filepath.Join(tmp, "missing.txt")
	openShellExecuteFn = func(string, string, string, string, int32) error {
		t.Fatal("launcher must not be called on refused/invalid input")
		return nil
	}

	cases := []struct {
		name string
		req  OpenRequest
		want error
	}{
		{"empty target", OpenRequest{Target: "  "}, ErrInvalidTarget},
		{"nul target", OpenRequest{Target: "a\x00b"}, ErrInvalidTarget},
		{"raw device", OpenRequest{Target: `\\.\PhysicalDrive0`}, ErrRefused},
		{"non-drive extended", OpenRequest{Target: `\\?\Volume{1234}\`}, ErrRefused},
		{"bad verb", OpenRequest{Target: tmp, Verb: "open bad"}, ErrInvalidTarget},
		{"nul params", OpenRequest{Target: tmp, Parameters: "x\x00y"}, ErrInvalidTarget},
		{"raw working dir", OpenRequest{Target: tmp, WorkingDir: `\\.\C:`}, ErrRefused},
		{"missing working dir", OpenRequest{Target: tmp, WorkingDir: missing}, ErrNotFound},
		{"missing file", OpenRequest{Target: missing}, ErrNotFound},
		{"javascript scheme", OpenRequest{Target: "javascript:alert(1)"}, ErrRefused},
		{"vbscript scheme", OpenRequest{Target: "vbscript:msgbox(1)"}, ErrRefused},
		{"data scheme", OpenRequest{Target: "data:text/plain,hi"}, ErrRefused},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Open(tc.req)
			if !errors.Is(err, tc.want) {
				t.Fatalf("got err %v, want %v", err, tc.want)
			}
		})
	}
}

func TestRevealAutoCommanderPresentAndDiscovery(t *testing.T) {
	saveOpenRevealSeams(t)
	tmp := t.TempDir()
	exeDir := filepath.Join(tmp, "bin")
	cmdExe := filepath.Join(exeDir, commanderExeName)
	targetDir := filepath.Join(tmp, "my folder")
	targetFile := filepath.Join(targetDir, "my file.txt")
	if err := os.MkdirAll(exeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(targetDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cmdExe, []byte("exe"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(targetFile, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. Discovery beside filedo.exe
	revealExecutablePathFn = func() (string, error) { return filepath.Join(exeDir, "filedo.exe"), nil }
	revealEvalSymlinksFn = func(p string) (string, error) { return p, nil }
	revealRegistryCommanderDirFn = func() string { return "" }
	if got := defaultFindCommander(); got != cmdExe {
		t.Fatalf("sibling discovery = %q, want %q", got, cmdExe)
	}

	// 2. Discovery via registry folder value
	revealExecutablePathFn = func() (string, error) { return filepath.Join(tmp, "other", "filedo.exe"), nil }
	revealRegistryCommanderDirFn = func() string { return exeDir }
	if got := defaultFindCommander(); got != cmdExe {
		t.Fatalf("registry dir discovery = %q, want %q", got, cmdExe)
	}

	// 3. Discovery via registry exe path value
	revealRegistryCommanderDirFn = func() string { return cmdExe }
	if got := defaultFindCommander(); got != cmdExe {
		t.Fatalf("registry exe discovery = %q, want %q", got, cmdExe)
	}

	// Test Reveal auto with Commander present (file -> parentDir, dir -> dir)
	var launchedExe string
	var launchedArgs []string
	var launchedRaw string
	revealFindCommanderFn = func() string { return cmdExe }
	revealExplorerPathFn = func() string { return `C:\Windows\explorer.exe` }
	revealLaunchFn = func(exe string, args []string, raw string) error {
		launchedExe, launchedArgs, launchedRaw = exe, args, raw
		return nil
	}
	revealSessionInfoFn = func() SessionStatus {
		return SessionStatus{SessionID: 1, ActiveConsoleSessionID: 1, InteractiveDesktop: true}
	}

	resFile, err := Reveal(RevealRequest{Path: targetFile})
	if err != nil {
		t.Fatalf("Reveal auto file failed: %v", err)
	}
	if resFile.UsedApp != RevealAppCommander || resFile.RequestedApp != RevealAppAuto || !resFile.Launched {
		t.Fatalf("unexpected Reveal auto file result: %+v", resFile)
	}
	if launchedExe != cmdExe || len(launchedArgs) != 1 || launchedArgs[0] != targetDir || launchedRaw != "" {
		t.Fatalf("unexpected Commander file args: exe=%q args=%v raw=%q", launchedExe, launchedArgs, launchedRaw)
	}

	resDir, err := Reveal(RevealRequest{Path: targetDir, App: "commander"})
	if err != nil {
		t.Fatalf("Reveal commander dir failed: %v", err)
	}
	if resDir.UsedApp != RevealAppCommander || !resDir.IsDir || launchedArgs[0] != targetDir {
		t.Fatalf("unexpected Commander dir result: %+v args=%v", resDir, launchedArgs)
	}
}

func TestRevealExplorerFallbackAndExplicit(t *testing.T) {
	saveOpenRevealSeams(t)
	tmp := t.TempDir()
	targetDir := filepath.Join(tmp, "dir with spaces")
	targetFile := filepath.Join(targetDir, "doc with spaces.txt")
	if err := os.MkdirAll(targetDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(targetFile, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}

	revealFindCommanderFn = func() string { return "" }
	revealExplorerPathFn = func() string { return `C:\Windows\explorer.exe` }
	var gotExe, gotRaw string
	var gotArgs []string
	revealLaunchFn = func(exe string, args []string, raw string) error {
		gotExe, gotArgs, gotRaw = exe, args, raw
		return nil
	}

	// auto falls back to Explorer when Commander absent
	resFile, err := Reveal(RevealRequest{Path: targetFile})
	if err != nil {
		t.Fatalf("Reveal fallback file failed: %v", err)
	}
	if resFile.UsedApp != RevealAppExplorer || !resFile.Launched {
		t.Fatalf("expected Explorer fallback: %+v", resFile)
	}
	wantRawFile := `"C:\Windows\explorer.exe" /select,"` + targetFile + `"`
	if gotExe != `C:\Windows\explorer.exe` || gotRaw != wantRawFile || len(gotArgs) != 1 || !strings.HasPrefix(gotArgs[0], "/select,") {
		t.Fatalf("unexpected Explorer file launch: exe=%q args=%v raw=%q wantRaw=%q", gotExe, gotArgs, gotRaw, wantRawFile)
	}

	// explicit explorer on directory
	resDir, err := Reveal(RevealRequest{Path: targetDir, App: "explorer"})
	if err != nil {
		t.Fatalf("Reveal explorer dir failed: %v", err)
	}
	wantRawDir := `"C:\Windows\explorer.exe" "` + targetDir + `"`
	if resDir.UsedApp != RevealAppExplorer || gotRaw != wantRawDir {
		t.Fatalf("unexpected Explorer dir launch: res=%+v raw=%q wantRaw=%q", resDir, gotRaw, wantRawDir)
	}

	// explicit commander when absent returns ErrNotFound
	if _, err := Reveal(RevealRequest{Path: targetFile, App: "commander"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("explicit commander absent: got %v, want ErrNotFound", err)
	}
}

func TestRevealDryRunAndRefusals(t *testing.T) {
	saveOpenRevealSeams(t)
	tmp := t.TempDir()
	called := false
	revealFindCommanderFn = func() string { return "" }
	revealLaunchFn = func(string, []string, string) error {
		called = true
		return nil
	}

	res, err := Reveal(RevealRequest{Path: tmp, DryRun: true})
	if err != nil {
		t.Fatalf("Reveal dry-run failed: %v", err)
	}
	if called || res.Launched || !res.DryRun {
		t.Fatalf("dry-run must not launch: called=%v res=%+v", called, res)
	}

	cases := []struct {
		name string
		req  RevealRequest
		want error
	}{
		{"empty path", RevealRequest{Path: ""}, ErrInvalidTarget},
		{"quoted path", RevealRequest{Path: `C:\bad"path`}, ErrInvalidTarget},
		{"raw device", RevealRequest{Path: `\\.\PhysicalDrive0`}, ErrRefused},
		{"invalid app", RevealRequest{Path: tmp, App: "finder"}, ErrInvalidTarget},
		{"missing path", RevealRequest{Path: filepath.Join(tmp, "nope")}, ErrNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Reveal(tc.req)
			if !errors.Is(err, tc.want) {
				t.Fatalf("got err %v, want %v", err, tc.want)
			}
		})
	}
}
