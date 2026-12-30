//go:build windows

package main

import (
	"archive/zip"
	"bytes"
	"context"
	"debug/pe"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"filedo/gateway"
	"filedo/statedir"
)

var (
	thinBuildOnce sync.Once
	thinBuiltPath string
	thinBuildErr  error
)

func thinRepoRoot(tb testing.TB) string {
	tb.Helper()
	dir, err := os.Getwd()
	if err != nil {
		tb.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			if _, err := os.Stat(filepath.Join(dir, "catalog", "commands.json")); err == nil {
				return dir
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			tb.Fatal("could not locate repository root")
		}
		dir = parent
	}
}

// resolveSourceThinExe reuses thinclient/out/filedo_thin.exe when it is newer
// than its sources and embedded with the matching version string; otherwise it
// builds once into a temp directory via thinclient/build-thinclient.ps1.
func resolveSourceThinExe(tb testing.TB) string {
	tb.Helper()
	root := thinRepoRoot(tb)
	thinBuildOnce.Do(func() {
		outDir := filepath.Join(root, "thinclient", "out")
		candidate := filepath.Join(outDir, "filedo_thin.exe")
		verHeader := filepath.Join(outDir, "obj", "thin_version_gen.h")
		if isFreshThinExe(candidate, verHeader, root, version) {
			thinBuiltPath = candidate
			return
		}
		tmpDir, err := os.MkdirTemp("", "filedo_thin_build_*")
		if err != nil {
			thinBuildErr = err
			return
		}
		script := filepath.Join(root, "thinclient", "build-thinclient.ps1")
		cmd := exec.Command("pwsh", "-NoProfile", "-File", script,
			"-OutDir", tmpDir,
			"-FileVersion", "0.0.0.0",
			"-FileDoVersion", version)
		out, err := cmd.CombinedOutput()
		if err != nil {
			thinBuildErr = fmt.Errorf("build-thinclient.ps1 failed: %w\n%s", err, string(out))
			return
		}
		thinBuiltPath = filepath.Join(tmpDir, "filedo_thin.exe")
	})
	if thinBuildErr != nil {
		tb.Fatal(thinBuildErr)
	}
	return thinBuiltPath
}

func isFreshThinExe(exePath, verHeaderPath, root, wantVersion string) bool {
	exeInfo, err := os.Stat(exePath)
	if err != nil || exeInfo.IsDir() {
		return false
	}
	vhBytes, err := os.ReadFile(verHeaderPath)
	if err != nil {
		return false
	}
	wantLine := fmt.Sprintf(`#define FILEDO_VERSION "%s"`, wantVersion)
	if !strings.Contains(string(vhBytes), wantLine) {
		return false
	}
	sources := []string{
		filepath.Join(root, "thinclient", "filedo_thin.cpp"),
		filepath.Join(root, "thinclient", "thin_codec.h"),
		filepath.Join(root, "thinclient", "thin_verbs_gen.h"),
	}
	for _, src := range sources {
		si, err := os.Stat(src)
		if err != nil {
			return false
		}
		if exeInfo.ModTime().Before(si.ModTime()) {
			return false
		}
	}
	return true
}

func copyBinaryFile(tb testing.TB, src, dst string) {
	tb.Helper()
	in, err := os.Open(src)
	if err != nil {
		tb.Fatalf("open %s: %v", src, err)
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		tb.Fatalf("create %s: %v", dst, err)
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		tb.Fatalf("copy %s -> %s: %v", src, dst, err)
	}
	if err := out.Close(); err != nil {
		tb.Fatalf("close %s: %v", dst, err)
	}
}

// thinClientTestBins stages filedo_thin.exe and filedo.exe side by side inside
// tb.TempDir() so filedo_thin.exe's sibling fallback always finds the exact
// test-built filedo.exe matching version.
func thinClientTestBins(tb testing.TB) (thinExe, cliExe string) {
	tb.Helper()
	if filedoExe == "" {
		tb.Fatal("filedoExe is not built")
	}
	srcThin := resolveSourceThinExe(tb)
	binDir := tb.TempDir()
	thinExe = filepath.Join(binDir, "filedo_thin.exe")
	cliExe = filepath.Join(binDir, "filedo.exe")
	copyBinaryFile(tb, srcThin, thinExe)
	copyBinaryFile(tb, filedoExe, cliExe)
	return thinExe, cliExe
}

func thinEnvWithState(stateDir string, extra ...string) []string {
	items := append([]string{
		statedir.EnvOverride + "=" + stateDir,
		"FILEDO_FDSEC_NO_LAUNCH=1",
	}, extra...)
	return mergeChildEnv(os.Environ(), items)
}

func startThinTestGateway(tb testing.TB, stateDir string, edit func(*gatewayHostOptions)) (*gatewayHost, *atomic.Int64) {
	tb.Helper()
	tb.Setenv(statedir.EnvOverride, stateDir)
	tb.Setenv("FILEDO_FDSEC_NO_LAUNCH", "1")
	cfg := gateway.DefaultConfig("")
	cfg.Enabled = true
	cfg.MaxIdleSpares = 0
	ready := make(chan struct{})
	var hits atomic.Int64
	opts := gatewayHostOptions{
		Config:  cfg,
		Version: version,
		Exe:     filedoExe,
		Idle:    -1,
		OnReady: func() { close(ready) },
		OnWorker: func(argv []string, p *os.Process) {
			tb.Errorf("thin mode unexpectedly spawned worker for %v", argv)
		},
		ThinRunner: func(ctx context.Context, argv []string, dir string) (machineAnswer, bool) {
			hits.Add(1)
			return tryInProcess(ctx, argv, dir)
		},
	}
	if edit != nil {
		edit(&opts)
	}
	h, err := newGatewayHost(opts)
	if err != nil {
		tb.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	finished := make(chan struct{})
	go func() {
		done <- h.Run(ctx)
		close(finished)
	}()
	tb.Cleanup(func() {
		cancel()
		select {
		case <-finished:
		case <-time.After(20 * time.Second):
			tb.Error("thin test gateway host did not stop")
		}
	})
	select {
	case <-ready:
	case err := <-done:
		tb.Fatalf("thin test gateway host ended at start: %v", err)
	case <-time.After(10 * time.Second):
		tb.Fatal("thin test gateway host did not start")
	}
	return h, &hits
}

// runThinExec runs exe with stdin left nil (NUL / FILE_TYPE_CHAR) unless
// withStdinPipe is true, so eligible thin-client calls do not falsely fall back
// due to an inherited pipe handle.
func runThinExec(exe, dir string, env []string, stdin string, withStdinPipe bool, args ...string) (stdout, stderr string, exitCode int, dur time.Duration, err error) {
	cmd := exec.Command(exe, args...)
	cmd.Dir = dir
	cmd.Env = env
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	if withStdinPipe {
		cmd.Stdin = strings.NewReader(stdin)
	}
	started := time.Now()
	runErr := cmd.Run()
	dur = time.Since(started)
	if runErr != nil {
		if ee, ok := runErr.(*exec.ExitError); ok {
			return outBuf.String(), errBuf.String(), ee.ExitCode(), dur, nil
		}
		return outBuf.String(), errBuf.String(), -1, dur, runErr
	}
	return outBuf.String(), errBuf.String(), 0, dur, nil
}

var (
	reThinRFC3339     = regexp.MustCompile(`\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})`)
	reThinDateTime    = regexp.MustCompile(`\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}`)
	reThinElapsed     = regexp.MustCompile(`(?i)\b\d+(?:\.\d+)?\s*(?:ms|ns|µs|us)\b`)
	reThinSeconds     = regexp.MustCompile(`(?i)\bin \d+(?:\.\d+)?s\b`)
	reThinReportTS    = regexp.MustCompile(`(?i)(compare|delete)_report_\d{8}_\d{6}\.log`)
	reThinDurationSec = regexp.MustCompile(`(?i)Duration:\s*\d+(?:\.\d+)?s\b`)
	reThinResultSec   = regexp.MustCompile(`(?i)(\|\s*)\d+(?:\.\d+)?s\b`)
	reThinRate        = regexp.MustCompile(`(?i)\b\d+(?:\.\d+)?\s*(?:B|KB|MB|GB)/s\b`)
	reThinUndoCmd     = regexp.MustCompile(`(?i)\bfiledo undo \d+\b`)
	reThinUndoRun     = regexp.MustCompile(`(?i)\bundo run \d+\b`)
	reThinRunPrefix   = regexp.MustCompile(`(?im)^run \d+:`)
	reThinParenRun    = regexp.MustCompile(`(?i)\(run \d+, undo with:`)
	reThinRunID       = regexp.MustCompile(`(?i)\bj\d{14}-[0-9a-f]{8}\b`)
	reCaseFoldRepl    = sync.Map{}
)

var volatileJSONKeys = map[string]bool{
	"elapsedMs":       true,
	"startedAt":       true,
	"finishedAt":      true,
	"asOf":            true,
	"filledAt":        true,
	// Whether the index service or a walk answered depends on when it saw the new folder.
	"answeredBy":      true,
	"index":           true,
	"requestId":       true,
	"runId":           true,
	"timestamp":       true,
	"durationMs":      true,
	"startMs":         true,
	"uptimeMs":        true,
	"pid":             true,
	"ppid":            true,
	"rssBytes":        true,
	"workingSetBytes": true,
	"privateBytes":    true,
	"cpuSeconds":      true,
	"cpuPercent":      true,
	"handles":         true,
	"threads":         true,
	"kernelMs":        true,
	"userMs":          true,
	"ioReadBytes":     true,
	"ioWriteBytes":    true,
	"ioOtherBytes":    true,
	"readBytes":       true,
	"writeBytes":      true,
	"memoryMB":        true,
	"memoryBytes":     true,
	"workingSetMB":    true,
	"privateMB":       true,
	"virtualBytes":    true,
	"pageFaults":      true,
	"allocMB":         true,
	"createdAt":       true,
	"creationTime":    true,
	"freeBytes":       true,
	"heapAllocMB":     true,
	"modTime":         true,
	"rssMB":           true,
	"sysMB":           true,
	"accessTime":      true,
	"createTime":      true,
	"mtime":           true,
}

func replacePathInsensitive(s, needle, repl string) string {
	if needle == "" {
		return s
	}
	variants := []string{
		needle,
		strings.ReplaceAll(needle, `\`, `/`),
		strings.ReplaceAll(needle, `\`, `\\`),
	}
	for _, v := range variants {
		if v == "" {
			continue
		}
		key := strings.ToLower(v)
		var re *regexp.Regexp
		if cached, ok := reCaseFoldRepl.Load(key); ok {
			re = cached.(*regexp.Regexp)
		} else {
			re = regexp.MustCompile(`(?i)` + regexp.QuoteMeta(v))
			reCaseFoldRepl.Store(key, re)
		}
		s = re.ReplaceAllString(s, repl)
	}
	return s
}

func stripVolatileJSON(v interface{}) {
	switch node := v.(type) {
	case map[string]interface{}:
		if cmdName, ok := node["command"].(string); ok && cmdName == "query processes" {
			if nums, ok := node["numbers"].(map[string]interface{}); ok {
				delete(nums, "total")
			}
		}
		for k, val := range node {
			if volatileJSONKeys[k] {
				delete(node, k)
				continue
			}
			stripVolatileJSON(val)
		}
	case []interface{}:
		for _, item := range node {
			stripVolatileJSON(item)
		}
	}
}

func normalizeThinOutput(raw, workDir, stateDir string) string {
	s := strings.ReplaceAll(raw, "\r\n", "\n")
	s = replacePathInsensitive(s, workDir, "<WD>")
	s = replacePathInsensitive(s, stateDir, "<STATE>")
	s = reThinUndoCmd.ReplaceAllString(s, "filedo undo <N>")
	s = reThinUndoRun.ReplaceAllString(s, "undo run <N>")
	s = reThinRunPrefix.ReplaceAllString(s, "run <N>:")
	s = reThinParenRun.ReplaceAllString(s, "(run <N>, undo with:")
	s = reThinRunID.ReplaceAllString(s, "<RUNID>")

	trimmed := strings.TrimSpace(s)
	if strings.HasPrefix(trimmed, "{") {
		var obj map[string]interface{}
		dec := json.NewDecoder(strings.NewReader(trimmed))
		dec.UseNumber()
		if err := dec.Decode(&obj); err == nil {
			var extra interface{}
			if err := dec.Decode(&extra); err == io.EOF {
				stripVolatileJSON(obj)
				var buf bytes.Buffer
				enc := json.NewEncoder(&buf)
				enc.SetEscapeHTML(false)
				if enc.Encode(obj) == nil {
					return buf.String()
				}
			}
		}
	}
	s = reThinRFC3339.ReplaceAllString(s, "<TIME>")
	s = reThinDateTime.ReplaceAllString(s, "<DATETIME>")
	s = reThinElapsed.ReplaceAllString(s, "<DUR>")
	s = reThinSeconds.ReplaceAllString(s, "in <DUR>")
	s = reThinReportTS.ReplaceAllString(s, "${1}_report_<TS>.log")
	s = reThinDurationSec.ReplaceAllString(s, "Duration: <DUR>")
	s = reThinResultSec.ReplaceAllString(s, "${1}<DUR>")
	s = reThinRate.ReplaceAllString(s, "<RATE>")
	return s
}

func assertThinMatchesCLI(t *testing.T, label, thinExe, cliExe, wdThin, wdCli, stateDir string, env []string, stdin string, withStdinPipe bool, args ...string) {
	t.Helper()
	thinOut, thinErr, thinCode, _, err := runThinExec(thinExe, wdThin, env, stdin, withStdinPipe, args...)
	if err != nil {
		t.Fatalf("%s: thin exec failed: %v", label, err)
	}
	cliOut, cliErr, cliCode, _, err := runThinExec(cliExe, wdCli, env, stdin, withStdinPipe, args...)
	if err != nil {
		t.Fatalf("%s: cli exec failed: %v", label, err)
	}
	if thinCode != cliCode {
		t.Fatalf("%s: exitCode thin=%d cli=%d\nargs=%v\nthinOut=%s\ncliOut=%s\nthinErr=%s\ncliErr=%s",
			label, thinCode, cliCode, args, thinOut, cliOut, thinErr, cliErr)
	}
	gotOut := normalizeThinOutput(thinOut, wdThin, stateDir)
	wantOut := normalizeThinOutput(cliOut, wdCli, stateDir)
	if gotOut != wantOut {
		t.Fatalf("%s: stdout mismatch\nargs=%v\n got=%s\nwant=%s", label, args, gotOut, wantOut)
	}
	gotErr := normalizeThinOutput(thinErr, wdThin, stateDir)
	wantErr := normalizeThinOutput(cliErr, wdCli, stateDir)
	if gotErr != wantErr {
		t.Fatalf("%s: stderr mismatch\nargs=%v\n got=%s\nwant=%s", label, args, gotErr, wantErr)
	}
}

func createSampleZip(t *testing.T, path string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	fixedTime := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, entry := range []struct {
		name string
		body string
	}{
		{"a.txt", "alpha content\n"},
		{"dir/b.txt", "beta content\n"},
	} {
		w, err := zw.CreateHeader(&zip.FileHeader{
			Name:     entry.name,
			Method:   zip.Deflate,
			Modified: fixedTime,
		})
		if err != nil {
			_ = zw.Close()
			_ = f.Close()
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(entry.body)); err != nil {
			_ = zw.Close()
			_ = f.Close()
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func seedCatalogFixtureDir(t *testing.T, wd string) {
	t.Helper()
	dirs := []string{
		"src/sub", "dst", "Source", "Target", "Data", "Photos", "Docs", "docs",
		"Work", "Logs", "Logs/sub", "Out", "Builds", "Backups", "Archives",
		"Restored", "Cache", "Scratch", "Temp", "tools", "Config", "App", "Project", "Stage",
		"Mirror", "Inbox", "Archive", "Video", "temp", "Build/pkg/bin", "Comics",
	}
	for _, d := range dirs {
		if err := os.MkdirAll(filepath.Join(wd, filepath.FromSlash(d)), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	files := map[string]string{
		"sample.txt":        "<tag>&\"quoted\"</tag>\nhello thin client\n",
		"notes.txt":         "line 1\nline 2\nline 3\nTODO: check parity\n",
		"cfg.ini":           "host=old\nport=80\npat\npat\npat\n",
		"old.txt":           "old",
		"new.txt":           "new",
		"pat.txt":           "pat",
		"rep.txt":           "rep",
		"items.txt":         filepath.Join(wd, "sample.txt") + "\n",
		"names.txt":         filepath.Join(wd, "sample.txt") + "\n",
		"pages.jsonl":       `{"path":"p1.txt","text":"one"}` + "\n",
		"events.jsonl":      `{"level":"error","ts":"2026-12-29T00:00:00Z","msg":"boom"}` + "\n",
		"items.csv":         "name,qty\nalpha,2\nbeta,1\n",
		"config.json":       `{"app":{"ports":[8080,8443]}}` + "\n",
		"app.json":          `{"server":{"port":80}}` + "\n",
		"batch.txt":         `{"event":"batch"}` + "\n",
		"report.pdf":        "fake pdf bytes\n",
		"src/a.txt":         "alpha\n",
		"src/sub/b.txt":     "beta\n",
		"Source/file1.txt":  "source1\n",
		"Target/file1.txt":  "source1\n",
		"Data/report.xlsx":  "data\n",
		"Data/a.txt":        "data a\n",
		"Photos/p1.jpg":     "jpg1\n",
		"Docs/readme.md":    "# docs\n",
		"docs/a.txt":        "doc a\n",
		"Work/cfg.ini":      "host=old\npat\npat\npat\n",
		"Work/main.go":      "package x // TODO: fix\n",
		"Work/old.txt":      "old",
		"Work/new.txt":      "new",
		"Work/pat.txt":      "pat",
		"Work/rep.txt":      "rep",
		"Logs/app.log":      "started\nerror line\n",
		"Logs/events.jsonl": `{"level":"error","ts":"2026-12-29T00:00:00Z","msg":"boom"}` + "\n",
		"Logs/batch.txt":    `{"event":"batch"}` + "\n",
		"Logs/old.log":      "old log\n",
		"Out/files.txt":     filepath.Join(wd, "sample.txt") + "\n",
		"Out/names.txt":     filepath.Join(wd, "sample.txt") + "\n",
		"Temp/old.log":      "temp old log\n",
		"tools/tool.exe":    "stub\n",
		"Config/app.json":   `{"server":{"port":80}}` + "\n",
		"App/config.json":   `{"app":{"ports":[8080,8443]}}` + "\n",
		"Project/readme.md": "# project\n",
		"Cache/c1.tmp":      "cache\n",
		"Build/pkg/run.sh":  "echo ok\n",
		"commands.lst":      "# empty\n",
		"plan.json":         `{"schemaVersion":1,"actions":[]}` + "\n",
		"temp/plan.json":    `{"schemaVersion":1,"actions":[]}` + "\n",
		"proof.json":        `{"schemaVersion":1,"files":[]}` + "\n",
		"Video/movie.mkv":   strings.Repeat("M", 4096),
		"Archive.zip":       "",
		"extra.txt":         "extra\n",
	}
	for rel, body := range files {
		full := filepath.Join(wd, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	createSampleZip(t, filepath.Join(wd, "Builds", "app.zip"))
	createSampleZip(t, filepath.Join(wd, "Builds", "app.apks"))
	createSampleZip(t, filepath.Join(wd, "Archive.zip"))
	createSampleZip(t, filepath.Join(wd, "Backups", "Photos.zip"))
}

// parseCatalogExampleLine extracts argv (without leading "filedo") and optional
// piped stdin text from a catalog/commands.json example line.
func parseCatalogExampleLine(line string) (argv []string, stdin string, hasStdin bool, ok bool) {
	s := strings.TrimSpace(line)
	if s == "" {
		return nil, "", false, false
	}
	if i := strings.Index(s, ";"); i >= 0 {
		s = strings.TrimSpace(s[:i])
	}
	// Strip PowerShell wrapper: (filedo ... | ConvertFrom-Json).data...
	if strings.HasPrefix(s, "(") {
		if closeIdx := strings.LastIndex(s, ")"); closeIdx > 0 {
			inner := strings.TrimSpace(s[1:closeIdx])
			if p := strings.Index(inner, "| ConvertFrom-Json"); p >= 0 {
				inner = strings.TrimSpace(inner[:p])
			}
			s = inner
		}
	} else if p := strings.Index(s, "| ConvertFrom-Json"); p >= 0 {
		s = strings.TrimSpace(s[:p])
	}
	// Handle simple piped stdin: echo hello | filedo ... or 'Line 1' | filedo ...
	if p := strings.Index(s, " | filedo "); p >= 0 {
		prefix := strings.TrimSpace(s[:p])
		s = strings.TrimSpace(s[p+3:])
		hasStdin = true
		if strings.HasPrefix(strings.ToLower(prefix), "echo ") {
			stdin = strings.TrimSpace(prefix[5:]) + "\n"
		} else if len(prefix) >= 2 && prefix[0] == '\'' && prefix[len(prefix)-1] == '\'' {
			stdin = prefix[1:len(prefix)-1] + "\n"
		} else {
			stdin = prefix + "\n"
		}
	}
	if !strings.HasPrefix(s, "filedo ") {
		return nil, "", false, false
	}
	s = strings.TrimSpace(s[len("filedo "):])
	toks := splitShellTokens(s)
	if len(toks) == 0 {
		return nil, "", false, false
	}
	return toks, stdin, hasStdin, true
}

func splitShellTokens(s string) []string {
	var out []string
	var cur strings.Builder
	inQuote := byte(0)
	escaped := false
	hasTok := false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if escaped {
			cur.WriteByte(ch)
			escaped = false
			hasTok = true
			continue
		}
		if inQuote == '"' && ch == '\\' && i+1 < len(s) && s[i+1] == '"' {
			escaped = true
			continue
		}
		if inQuote != 0 {
			if ch == inQuote {
				inQuote = 0
			} else {
				cur.WriteByte(ch)
			}
			hasTok = true
			continue
		}
		if ch == '"' || ch == '\'' {
			inQuote = ch
			hasTok = true
			continue
		}
		if ch == ' ' || ch == '\t' {
			if hasTok {
				out = append(out, cur.String())
				cur.Reset()
				hasTok = false
			}
			continue
		}
		cur.WriteByte(ch)
		hasTok = true
	}
	if hasTok {
		out = append(out, cur.String())
	}
	return out
}

func rewritePlaceholderPath(tok, wd string) string {
	switch {
	case tok == `C:\Windows`:
		return tok
	case tok == `D:`, tok == `E:`, tok == `F:`:
		return filepath.Join(wd, "sample.txt")
	case strings.HasPrefix(tok, `D:\`), strings.HasPrefix(tok, `E:\`), strings.HasPrefix(tok, `F:\`):
		return filepath.Join(wd, filepath.FromSlash(strings.ReplaceAll(tok[3:], `\`, `/`)))
	case strings.HasPrefix(strings.ToLower(tok), `c:\logs\`):
		return filepath.Join(wd, "Logs", filepath.FromSlash(strings.ReplaceAll(tok[8:], `\`, `/`)))
	case strings.HasPrefix(strings.ToLower(tok), `c:\work\`):
		return filepath.Join(wd, "Work", filepath.FromSlash(strings.ReplaceAll(tok[8:], `\`, `/`)))
	case strings.HasPrefix(strings.ToLower(tok), `c:\temp\`):
		return filepath.Join(wd, "temp", filepath.FromSlash(strings.ReplaceAll(tok[8:], `\`, `/`)))
	case strings.EqualFold(tok, `C:\Photos`):
		return filepath.Join(wd, "Photos")
	case strings.EqualFold(tok, `C:\Docs`):
		return filepath.Join(wd, "Docs")
	case strings.HasPrefix(tok, `.\`):
		return filepath.Join(wd, filepath.FromSlash(strings.ReplaceAll(tok[2:], `\`, `/`)))
	}
	return tok
}

var liveCatalogCommands = map[string]bool{
	"info":             true,
	"copy":             true,
	"fastcopy":         true,
	"synccopy":         true,
	"balanced":         true,
	"maxcopy":          true,
	"smartcopy":        true,
	"safecopy":         true,
	"compare":          true,
	"check":            true,
	"check-duplicates": true,
	"archive list":     true,
	"archive extract":  true,
	"archive test":     true,
	"archive add":      true,
	"backup verify":    true,
	"restore":          true,
	"delete":           true,
	"prune":            true,
	"mkdir":            true,
	"attrib":           true,
	"touch":            true,
	"unblock":          true,
	"move":             true,
	"undo":             true,
	"list":             true,
	"select":           true,
	"sizes":            true,
	"exists":           true,
	"tempdir":          true,
	"tempdir set":      true,
	"tempdir restore":  true,
	"holders":          true,
	"hash":             true,
	"replace-text":     true,
	"text-info":        true,
	"read-text":        true,
	"write-text":       true,
	"find-text":        true,
	"from":             true,
	"chain":            true,
	"apply":            true,
	"receipt verify":   true,
	"hist":             true,
	"data validate":    true,
	"data get":         true,
	"data query":       true,
	"data append":      true,
	"data patch":       true,
	"query processes":  true,
	"query env":        true,
	"query path":       true,
	"power":            true,
	"antivirus status": true,
	"task register":    true,
	"task remove":      true,
	"wipe":             true,
	"wait":             true,
	"can":              true,
	"copies":           true,
	"commands":         true,
	"version":          true,
	"gateway status":   true,
}

func prepareCatalogArgs(cmdName string, rawArgv []string, wd string) (argv []string, isLive bool) {
	verbToks := strings.Fields(cmdName)
	helpFallback := func() ([]string, bool) {
		out := append([]string{}, verbToks...)
		return append(out, "--help"), false
	}
	if !liveCatalogCommands[cmdName] {
		return helpFallback()
	}
	// Restrict conditionally-safe commands to their safe forms only.
	hasFlag := func(flag string) bool {
		for _, tok := range rawArgv {
			if strings.EqualFold(tok, flag) {
				return true
			}
		}
		return false
	}
	switch cmdName {
	case "wipe", "task register", "task remove":
		if !hasFlag("--dry-run") {
			return helpFallback()
		}
	case "wait":
		if !hasFlag("--for") {
			return helpFallback()
		}
	case "power":
		if len(rawArgv) < 2 || !strings.EqualFold(rawArgv[1], "status") {
			return helpFallback()
		}
	case "archive extract":
		// Skip formats requiring external 7z/unrar fixtures or directory extraction noise.
		joined := strings.ToLower(strings.Join(rawArgv, " "))
		if strings.Contains(joined, ".7z") || strings.Contains(joined, ".rar") {
			return helpFallback()
		}
	case "archive list", "archive test":
		joined := strings.ToLower(strings.Join(rawArgv, " "))
		if strings.Contains(joined, ".7z") || strings.Contains(joined, ".cbr") {
			return helpFallback()
		}
	case "write-text":
		// Rewritten below so size stays tiny.
	}

	out := make([]string, 0, len(rawArgv)+4)
	for i := 0; i < len(rawArgv); i++ {
		tok := rawArgv[i]
		if cmdName == "write-text" && (strings.EqualFold(tok, "--fill") || strings.EqualFold(tok, "--set-length")) && i+1 < len(rawArgv) {
			out = append(out, tok, "1KB")
			i++
			continue
		}
		if cmdName == "wait" && strings.EqualFold(tok, "--for") && i+1 < len(rawArgv) {
			out = append(out, tok, "10ms")
			i++
			continue
		}
		out = append(out, rewritePlaceholderPath(tok, wd))
	}
	switch cmdName {
	case "delete":
		// Never touch the owner's Recycle Bin in automated tests.
		if !hasFlag("--permanent") {
			out = append(out, "--permanent")
		}
		if !hasFlag("--yes") {
			out = append(out, "--yes")
		}
	case "query processes":
		out = append(out, "--pid", fmt.Sprintf("%d", os.Getpid()))
	}
	// Keep repeated catalog runs isolated from persistent history unless testing nohist/help.
	if cmdName != "hist" && cmdName != "undo" && !hasFlag("--no-history") && !hasFlag("nohist") && !hasFlag("--help") {
		out = append(out, "--no-history")
	}
	return out, true
}

func TestThinClientCatalogParity(t *testing.T) {
	thinExe, cliExe := thinClientTestBins(t)
	stateDir := t.TempDir()
	h, hits := startThinTestGateway(t, stateDir, nil)
	env := thinEnvWithState(stateDir)
	_ = h

	rawCat, err := os.ReadFile(filepath.Join(repoRoot(t), "catalog", "commands.json"))
	if err != nil {
		t.Fatalf("read catalog/commands.json: %v", err)
	}
	var cat struct {
		Commands []struct {
			Name     string `json:"name"`
			Exe      string `json:"exe"`
			Examples []struct {
				Line string `json:"line"`
			} `json:"examples"`
		} `json:"commands"`
	}
	if err := json.Unmarshal(rawCat, &cat); err != nil {
		t.Fatalf("parse catalog/commands.json: %v", err)
	}
	if len(cat.Commands) < 150 {
		t.Fatalf("expected >= 150 catalog commands, got %d", len(cat.Commands))
	}

	type catJob struct {
		idx      int
		cmdName  string
		rawArgv  []string
		stdin    string
		hasStdin bool
	}
	var jobs []catJob
	totalExamples := 0
	guiSkipped := 0
	for _, cmd := range cat.Commands {
		totalExamples += len(cmd.Examples)
		if cmd.Exe != "" && !strings.EqualFold(cmd.Exe, "filedo.exe") {
			guiSkipped += len(cmd.Examples)
			continue
		}
		for i, ex := range cmd.Examples {
			argv, stdin, hasStdin, ok := parseCatalogExampleLine(ex.Line)
			if !ok {
				t.Errorf("could not parse catalog example %s[%d]: %q", cmd.Name, i, ex.Line)
				continue
			}
			jobs = append(jobs, catJob{
				idx:      i,
				cmdName:  cmd.Name,
				rawArgv:  argv,
				stdin:    stdin,
				hasStdin: hasStdin,
			})
		}
	}
	if totalExamples < 200 {
		t.Fatalf("expected >= 200 catalog examples, got %d", totalExamples)
	}

	var liveCount, helpCount atomic.Int64
	// Run live fixture examples sequentially for determinism, and read-only
	// --help fallback comparisons with 4 workers for speed.
	var helpJobs []catJob
	for _, j := range jobs {
		probeWd := filepath.Join(t.TempDir(), "probe")
		_, isLive := prepareCatalogArgs(j.cmdName, j.rawArgv, probeWd)
		if !isLive {
			helpJobs = append(helpJobs, j)
			continue
		}
		liveCount.Add(1)
		wdThin := t.TempDir()
		wdCli := t.TempDir()
		seedCatalogFixtureDir(t, wdThin)
		seedCatalogFixtureDir(t, wdCli)
		argsThin, _ := prepareCatalogArgs(j.cmdName, j.rawArgv, wdThin)
		argsCli, _ := prepareCatalogArgs(j.cmdName, j.rawArgv, wdCli)

		thinOut, thinErr, thinCode, _, err := runThinExec(thinExe, wdThin, env, j.stdin, j.hasStdin, argsThin...)
		if err != nil {
			t.Fatalf("%s[%d] thin exec: %v", j.cmdName, j.idx, err)
		}
		cliOut, cliErr, cliCode, _, err := runThinExec(cliExe, wdCli, env, j.stdin, j.hasStdin, argsCli...)
		if err != nil {
			t.Fatalf("%s[%d] cli exec: %v", j.cmdName, j.idx, err)
		}
		if thinCode != cliCode {
			t.Errorf("%s[%d] exitCode thin=%d cli=%d\nargsThin=%v\nthinOut=%s\ncliOut=%s\nthinErr=%s\ncliErr=%s",
				j.cmdName, j.idx, thinCode, cliCode, argsThin, thinOut, cliOut, thinErr, cliErr)
			continue
		}
		gotOut := normalizeThinOutput(thinOut, wdThin, stateDir)
		wantOut := normalizeThinOutput(cliOut, wdCli, stateDir)
		if gotOut != wantOut {
			t.Errorf("%s[%d] stdout mismatch\nargsThin=%v\n got=%s\nwant=%s", j.cmdName, j.idx, argsThin, gotOut, wantOut)
		}
		gotErr := normalizeThinOutput(thinErr, wdThin, stateDir)
		wantErr := normalizeThinOutput(cliErr, wdCli, stateDir)
		if gotErr != wantErr {
			t.Errorf("%s[%d] stderr mismatch\nargsThin=%v\n got=%s\nwant=%s", j.cmdName, j.idx, argsThin, gotErr, wantErr)
		}
	}

	helpWd := t.TempDir()
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	errCh := make(chan string, len(helpJobs))
	for _, j := range helpJobs {
		helpCount.Add(1)
		args, _ := prepareCatalogArgs(j.cmdName, j.rawArgv, helpWd)
		wg.Add(1)
		go func(j catJob, args []string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			thinOut, thinErr, thinCode, _, err := runThinExec(thinExe, helpWd, env, "", false, args...)
			if err != nil {
				errCh <- fmt.Sprintf("%s[%d] thin exec: %v", j.cmdName, j.idx, err)
				return
			}
			cliOut, cliErr, cliCode, _, err := runThinExec(cliExe, helpWd, env, "", false, args...)
			if err != nil {
				errCh <- fmt.Sprintf("%s[%d] cli exec: %v", j.cmdName, j.idx, err)
				return
			}
			if thinCode != cliCode ||
				normalizeThinOutput(thinOut, helpWd, stateDir) != normalizeThinOutput(cliOut, helpWd, stateDir) ||
				normalizeThinOutput(thinErr, helpWd, stateDir) != normalizeThinOutput(cliErr, helpWd, stateDir) {
				errCh <- fmt.Sprintf("%s[%d] help parity mismatch (exit %d vs %d) args=%v", j.cmdName, j.idx, thinCode, cliCode, args)
			}
		}(j, args)
	}
	wg.Wait()
	close(errCh)
	for msg := range errCh {
		t.Error(msg)
	}
	t.Logf("catalog parity: commands=%d examples=%d live=%d helpFallback=%d guiSkipped=%d gatewayHits=%d",
		len(cat.Commands), totalExamples, liveCount.Load(), helpCount.Load(), guiSkipped, hits.Load())

	t.Run("all_eligible_verbs_in_process", func(t *testing.T) {
		elevated := gateway.CurrentElevated()
		selfPid := fmt.Sprintf("%d", os.Getpid())
		cases := []struct {
			name      string
			expectHit bool
			args      func(wd string) []string
		}{
			{"exists", true, func(wd string) []string { return []string{"exists", "sample.txt", "--json", "--no-history"} }},
			{"read-text", true, func(wd string) []string { return []string{"read-text", "sample.txt", "--json", "--no-history"} }},
			{"write-text", true, func(wd string) []string {
				return []string{"write-text", "written.txt", "--text", "thin write ok", "--json", "--no-history"}
			}},
			{"find-text", true, func(wd string) []string {
				return []string{"find-text", wd, "--pattern", "TODO", "--files-only", "--json", "--no-history"}
			}},
			{"replace-text", true, func(wd string) []string {
				return []string{"replace-text", "cfg.ini", "--old", "old", "--new", "new", "--json", "--no-history"}
			}},
			{"list", true, func(wd string) []string { return []string{"list", ".", "--type", "file", "--json", "--no-history"} }},
			{"sizes", true, func(wd string) []string { return []string{"sizes", ".", "--depth", "1", "--json", "--no-history"} }},
			{"hash", true, func(wd string) []string {
				return []string{"hash", "sample.txt", "--algo", "sha256", "--json", "--no-history"}
			}},
			{"info", true, func(wd string) []string { return []string{"info", "sample.txt", "--json", "--no-history"} }},
			{"mkdir", true, func(wd string) []string { return []string{"mkdir", "newdir", "--json", "--no-history"} }},
			{"copy", true, func(wd string) []string {
				return []string{"copy", "sample.txt", "copied.txt", "--json", "--no-history"}
			}},
			{"move", true, func(wd string) []string { return []string{"move", "extra.txt", "moved.txt", "--json", "--no-history"} }},
			{"delete", !elevated, func(wd string) []string {
				return []string{"delete", "extra.txt", "--permanent", "--yes", "--json", "--no-history"}
			}},
			{"archive extract", true, func(wd string) []string {
				return []string{"archive", "extract", filepath.Join("Builds", "app.zip"), "--entry", "a.txt", "--text", "--json", "--no-history"}
			}},
			{"query processes", true, func(wd string) []string {
				return []string{"query", "processes", "--pid", selfPid, "--json", "--no-history"}
			}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				wdThin := t.TempDir()
				wdCli := t.TempDir()
				seedCatalogFixtureDir(t, wdThin)
				seedCatalogFixtureDir(t, wdCli)
				before := hits.Load()
				argsThin := tc.args(wdThin)
				argsCli := tc.args(wdCli)

				thinOut, thinErr, thinCode, _, err := runThinExec(thinExe, wdThin, env, "", false, argsThin...)
				if err != nil {
					t.Fatalf("thin exec: %v", err)
				}
				after := hits.Load()
				cliOut, cliErr, cliCode, _, err := runThinExec(cliExe, wdCli, env, "", false, argsCli...)
				if err != nil {
					t.Fatalf("cli exec: %v", err)
				}
				if tc.expectHit && after <= before {
					t.Fatalf("%s did not hit resident gateway (hits %d -> %d); thinOut=%s thinErr=%s", tc.name, before, after, thinOut, thinErr)
				}
				if thinCode != cliCode {
					t.Fatalf("%s exitCode thin=%d cli=%d\nthinOut=%s\ncliOut=%s", tc.name, thinCode, cliCode, thinOut, cliOut)
				}
				if got, want := normalizeThinOutput(thinOut, wdThin, stateDir), normalizeThinOutput(cliOut, wdCli, stateDir); got != want {
					t.Fatalf("%s stdout mismatch\n got=%s\nwant=%s", tc.name, got, want)
				}
				if got, want := normalizeThinOutput(thinErr, wdThin, stateDir), normalizeThinOutput(cliErr, wdCli, stateDir); got != want {
					t.Fatalf("%s stderr mismatch\n got=%s\nwant=%s", tc.name, got, want)
				}
			})
		}

		t.Run("read_text_over_1mib_bypasses_gateway", func(t *testing.T) {
			wd := t.TempDir()
			bigPath := filepath.Join(wd, "big.txt")
			if err := os.WriteFile(bigPath, bytes.Repeat([]byte("A"), (1<<20)+1024), 0o600); err != nil {
				t.Fatal(err)
			}
			before := hits.Load()
			assertThinMatchesCLI(t, "read-text >1MiB", thinExe, cliExe, wd, wd, stateDir, env, "", false,
				"read-text", bigPath, "--head", "5", "--json", "--no-history")
			if after := hits.Load(); after != before {
				t.Fatalf("read-text >1MiB should bypass gateway, but hits changed %d -> %d", before, after)
			}
		})
	})

	t.Run("state_dir_scope_suffix_parity", func(t *testing.T) {
		id, err := gateway.CurrentIdentity()
		if err != nil {
			t.Fatal(err)
		}
		customState := t.TempDir()
		pipePath := gateway.PipePathFor(id.UserSID, id.SessionID, id.Elevated, customState)
		ln, err := gateway.ListenPipe(pipePath, id.UserSID)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = ln.Close() }()

		sawHello := make(chan bool, 1)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		go func() {
			conn, err := gateway.AcceptWithContext(ctx, ln)
			if err != nil {
				sawHello <- false
				return
			}
			defer func() { _ = conn.Close() }()
			f, err := gateway.NewFrameReader(conn, gateway.ControlMaxFrameBytes).ReadFrame()
			sawHello <- (err == nil && f.Type == gateway.TypeHello)
		}()

		wd := t.TempDir()
		mixedCaseState := strings.ToUpper(customState) + `\`
		mixedEnv := thinEnvWithState(mixedCaseState)
		assertThinMatchesCLI(t, "state_dir_mixed_case", thinExe, cliExe, wd, wd, customState, mixedEnv, "", false,
			"exists", wd, "--json", "--no-history")
		select {
		case ok := <-sawHello:
			if !ok {
				t.Fatal("mock pipe accepted connection but did not receive valid hello frame")
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("filedo_thin.exe did not connect to %s for mixed-case FILEDO_STATE_DIR=%q", pipePath, mixedCaseState)
		}
	})
}

func TestThinClientFallbackAndAbsentOverhead(t *testing.T) {
	thinExe, cliExe := thinClientTestBins(t)
	id, err := gateway.CurrentIdentity()
	if err != nil {
		t.Fatal(err)
	}
	wd := t.TempDir()
	sample := filepath.Join(wd, "sample.txt")
	if err := os.WriteFile(sample, []byte("fallback test\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Run("absent_engine", func(t *testing.T) {
		stateDir := t.TempDir()
		env := thinEnvWithState(stateDir)
		assertThinMatchesCLI(t, "absent exists", thinExe, cliExe, wd, wd, stateDir, env, "", false,
			"exists", sample, "--json", "--no-history")
		assertThinMatchesCLI(t, "absent read-text missing", thinExe, cliExe, wd, wd, stateDir, env, "", false,
			"read-text", filepath.Join(wd, "missing.txt"), "--json", "--no-history")
		assertThinMatchesCLI(t, "absent version", thinExe, cliExe, wd, wd, stateDir, env, "", false,
			"version")
	})

	t.Run("busy_pipe", func(t *testing.T) {
		stateDir := t.TempDir()
		pipePath := gateway.PipePathFor(id.UserSID, id.SessionID, id.Elevated, stateDir)
		namePtr, err := windows.UTF16PtrFromString(pipePath)
		if err != nil {
			t.Fatal(err)
		}
		hSrv, err := windows.CreateNamedPipe(
			namePtr,
			windows.PIPE_ACCESS_DUPLEX,
			windows.PIPE_TYPE_BYTE|windows.PIPE_WAIT,
			1,
			4096, 4096, 0, nil)
		if err != nil {
			t.Fatalf("CreateNamedPipe: %v", err)
		}
		t.Cleanup(func() { _ = windows.CloseHandle(hSrv) })

		hCli, err := windows.CreateFile(
			namePtr,
			windows.GENERIC_READ|windows.GENERIC_WRITE,
			0, nil, windows.OPEN_EXISTING, 0, 0)
		if err != nil {
			t.Fatalf("occupy pipe instance: %v", err)
		}
		t.Cleanup(func() { _ = windows.CloseHandle(hCli) })

		env := thinEnvWithState(stateDir)
		assertThinMatchesCLI(t, "busy_pipe exists", thinExe, cliExe, wd, wd, stateDir, env, "", false,
			"exists", sample, "--json", "--no-history")
	})

	t.Run("mismatched_server_version", func(t *testing.T) {
		stateDir := t.TempDir()
		var ran atomic.Bool
		startThinTestGateway(t, stateDir, func(o *gatewayHostOptions) {
			o.Version = "9999999999"
			o.ThinRunner = func(ctx context.Context, argv []string, dir string) (machineAnswer, bool) {
				ran.Store(true)
				return tryInProcess(ctx, argv, dir)
			}
		})
		env := thinEnvWithState(stateDir)
		assertThinMatchesCLI(t, "version_mismatch", thinExe, cliExe, wd, wd, stateDir, env, "", false,
			"exists", sample, "--json", "--no-history")
		if ran.Load() {
			t.Fatal("mismatched-version gateway must not execute thin command")
		}
	})

	t.Run("server_closes_without_reply", func(t *testing.T) {
		for _, tc := range []struct {
			name        string
			sendHelloOK bool
		}{
			{"close_before_hello_ok", false},
			{"close_after_hello_ok_before_result", true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				stateDir := t.TempDir()
				pipePath := gateway.PipePathFor(id.UserSID, id.SessionID, id.Elevated, stateDir)
				ln, err := gateway.ListenPipe(pipePath, id.UserSID)
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = ln.Close() }()

				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				handled := make(chan struct{}, 1)
				go func() {
					conn, err := gateway.AcceptWithContext(ctx, ln)
					if err != nil {
						return
					}
					defer func() {
						_ = conn.Close()
						handled <- struct{}{}
					}()
					if !tc.sendHelloOK {
						return
					}
					fr := gateway.NewFrameReader(conn, gateway.ControlMaxFrameBytes)
					fw := gateway.NewFrameWriter(conn, gateway.ControlMaxFrameBytes)
					hello, err := fr.ReadFrame()
					if err != nil {
						return
					}
					_ = fw.WriteFrame(gateway.Frame{
						Protocol: gateway.ProtocolVersion,
						Type:     gateway.TypeHelloOK,
						ID:       hello.ID,
						OK:       gateway.BoolPtr(true),
						HelloOK: &gateway.HelloOKPayload{
							Version:   version,
							ServerPID: uint32(os.Getpid()),
							Elevated:  id.Elevated,
						},
					})
					_, _ = fr.ReadFrame() // read engine_call, then close with no reply
				}()

				env := thinEnvWithState(stateDir)
				assertThinMatchesCLI(t, tc.name, thinExe, cliExe, wd, wd, stateDir, env, "", false,
					"exists", sample, "--json", "--no-history")
				select {
				case <-handled:
				case <-time.After(3 * time.Second):
					t.Fatalf("%s: mock server never received connection", tc.name)
				}
			})
		}
	})
}

func TestThinClientCtrlCHelper(t *testing.T) {
	if os.Getenv("THIN_CTRLC_HELPER") == "" {
		return
	}
	thinExe := os.Getenv("THIN_CTRLC_EXE")
	workDir := os.Getenv("THIN_CTRLC_DIR")
	readyFile := os.Getenv("THIN_CTRLC_READY")

	// Clear any inherited IGNORE_CTRL_C flag before starting filedo_thin.exe so the
	// child actually receives CTRL_C_EVENT; we re-ignore it in the helper right
	// before calling GenerateConsoleCtrlEvent.
	setCtrlHandler := windows.NewLazySystemDLL("kernel32.dll").NewProc("SetConsoleCtrlHandler")
	_, _, _ = setCtrlHandler.Call(0, 0)

	var outBuf, errBuf bytes.Buffer
	cmd := exec.Command(thinExe, "exists", ".", "--json", "--no-history")
	cmd.Dir = workDir
	cmd.Env = os.Environ()
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	if err := cmd.Start(); err != nil {
		fmt.Fprintf(os.Stderr, "start thinExe: %v\n", err)
		os.Exit(32)
	}

	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(readyFile); err == nil {
			break
		}
		if time.Now().After(deadline) {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			fmt.Fprintln(os.Stderr, "timed out waiting for gateway ready marker")
			os.Exit(33)
		}
		time.Sleep(15 * time.Millisecond)
	}

	if r, _, err := setCtrlHandler.Call(0, 1); r == 0 {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		fmt.Fprintf(os.Stderr, "SetConsoleCtrlHandler failed: %v\n", err)
		os.Exit(31)
	}

	if err := windows.GenerateConsoleCtrlEvent(windows.CTRL_C_EVENT, 0); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		fmt.Fprintf(os.Stderr, "GenerateConsoleCtrlEvent: %v\n", err)
		os.Exit(34)
	}

	waitDone := make(chan error, 1)
	go func() { waitDone <- cmd.Wait() }()
	var waitErr error
	select {
	case waitErr = <-waitDone:
	case <-time.After(5 * time.Second):
		_ = cmd.Process.Kill()
		<-waitDone
		fmt.Fprintf(os.Stderr, "timed out waiting for filedo_thin.exe to exit after Ctrl+C; stdout=%q stderr=%q\n", outBuf.String(), errBuf.String())
		os.Exit(38)
	}
	code := 0
	if waitErr != nil {
		if ee, ok := waitErr.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else {
			fmt.Fprintf(os.Stderr, "wait thinExe: %v\n", waitErr)
			os.Exit(35)
		}
	}
	if code != 16 {
		fmt.Fprintf(os.Stderr, "expected exit code 16 on Ctrl+C, got %d; stdout=%q stderr=%q\n", code, outBuf.String(), errBuf.String())
		os.Exit(36)
	}
	if out := outBuf.String(); out != "" && !strings.Contains(out, `"status":"stopped"`) {
		fmt.Fprintf(os.Stderr, "unexpected stdout on Ctrl+C: %q\n", out)
		os.Exit(37)
	}
	os.Exit(0)
}

func TestThinClientIOAndProcessEdgeCases(t *testing.T) {
	thinExe, cliExe := thinClientTestBins(t)

	t.Run("piped_stdin", func(t *testing.T) {
		stateDir := t.TempDir()
		_, hits := startThinTestGateway(t, stateDir, nil)
		env := thinEnvWithState(stateDir)
		wdThin := t.TempDir()
		wdCli := t.TempDir()
		sample := filepath.Join(wdThin, "s.txt")
		_ = os.WriteFile(sample, []byte("x"), 0o600)
		_ = os.WriteFile(filepath.Join(wdCli, "s.txt"), []byte("x"), 0o600)

		assertThinMatchesCLI(t, "piped_stdin write-text", thinExe, cliExe, wdThin, wdCli, stateDir, env, "piped line\n", true,
			"write-text", "out.txt", "--stdin", "--replace", "--json", "--no-history")
		assertThinMatchesCLI(t, "piped_stdin exists", thinExe, cliExe, wdThin, wdCli, stateDir, env, "ignored", true,
			"exists", "s.txt", "--json", "--no-history")
		if hits.Load() != 0 {
			t.Fatalf("piped stdin must bypass thin gateway, got hits=%d", hits.Load())
		}
		bThin, err := os.ReadFile(filepath.Join(wdThin, "out.txt"))
		if err != nil {
			t.Fatal(err)
		}
		bCli, err := os.ReadFile(filepath.Join(wdCli, "out.txt"))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(bThin, bCli) {
			t.Fatalf("piped write-text content mismatch: thin=%q cli=%q", string(bThin), string(bCli))
		}
	})

	t.Run("redirected_stdout_stderr", func(t *testing.T) {
		stateDir := t.TempDir()
		_, hits := startThinTestGateway(t, stateDir, nil)
		env := thinEnvWithState(stateDir)
		wd := t.TempDir()
		sample := filepath.Join(wd, "utf8.txt")
		if err := os.WriteFile(sample, []byte("<tag>&\"quoted\" Привет</tag>\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		runToFiles := func(exe string, args ...string) (string, string, int) {
			outFile, err := os.CreateTemp(t.TempDir(), "out_*.txt")
			if err != nil {
				t.Fatal(err)
			}
			errFile, err := os.CreateTemp(t.TempDir(), "err_*.txt")
			if err != nil {
				_ = outFile.Close()
				t.Fatal(err)
			}
			cmd := exec.Command(exe, args...)
			cmd.Dir = wd
			cmd.Env = env
			cmd.Stdout = outFile
			cmd.Stderr = errFile
			runErr := cmd.Run()
			code := 0
			if runErr != nil {
				if ee, ok := runErr.(*exec.ExitError); ok {
					code = ee.ExitCode()
				} else {
					_ = outFile.Close()
					_ = errFile.Close()
					t.Fatal(runErr)
				}
			}
			_ = outFile.Close()
			_ = errFile.Close()
			ob, _ := os.ReadFile(outFile.Name())
			eb, _ := os.ReadFile(errFile.Name())
			return string(ob), string(eb), code
		}

		tOut, tErr, tCode := runToFiles(thinExe, "read-text", sample, "--json", "--no-history")
		cOut, cErr, cCode := runToFiles(cliExe, "read-text", sample, "--json", "--no-history")
		if hits.Load() != 1 {
			t.Fatalf("expected 1 gateway hit for redirected read-text, got %d", hits.Load())
		}
		if tCode != cCode || normalizeThinOutput(tOut, wd, stateDir) != normalizeThinOutput(cOut, wd, stateDir) || tErr != cErr {
			t.Fatalf("redirected parity mismatch: code %d/%d\ntOut=%s\ncOut=%s\ntErr=%q cErr=%q", tCode, cCode, tOut, cOut, tErr, cErr)
		}

		// Also verify non-empty stdout + stderr + non-zero exit from a mock gateway.
		mockState := t.TempDir()
		id, err := gateway.CurrentIdentity()
		if err != nil {
			t.Fatal(err)
		}
		pipePath := gateway.PipePathFor(id.UserSID, id.SessionID, id.Elevated, mockState)
		ln, err := gateway.ListenPipe(pipePath, id.UserSID)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = ln.Close() }()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		go func() {
			conn, err := gateway.AcceptWithContext(ctx, ln)
			if err != nil {
				return
			}
			defer func() { _ = conn.Close() }()
			fr := gateway.NewFrameReader(conn, gateway.ControlMaxFrameBytes)
			fw := gateway.NewFrameWriter(conn, gateway.ControlMaxFrameBytes)
			hello, err := fr.ReadFrame()
			if err != nil {
				return
			}
			_ = fw.WriteFrame(gateway.Frame{
				Protocol: gateway.ProtocolVersion,
				Type:     gateway.TypeHelloOK,
				ID:       hello.ID,
				OK:       gateway.BoolPtr(true),
				HelloOK: &gateway.HelloOKPayload{
					Version:   version,
					ServerPID: uint32(os.Getpid()),
					Elevated:  id.Elevated,
				},
			})
			call, err := fr.ReadFrame()
			if err != nil {
				return
			}
			_ = fw.WriteFrame(gateway.Frame{
				Protocol: gateway.ProtocolVersion,
				Type:     gateway.TypeEngineResult,
				ID:       call.ID,
				OK:       gateway.BoolPtr(true),
				EngineResult: &gateway.EngineResultPayload{
					ExitCode:  12,
					Stdout:    "mock stdout line\n",
					Stderr:    "mock stderr line\n",
					InProcess: true,
				},
			})
		}()

		outF, _ := os.CreateTemp(t.TempDir(), "mout_*.txt")
		errF, _ := os.CreateTemp(t.TempDir(), "merr_*.txt")
		cmd := exec.Command(thinExe, "exists", sample, "--json", "--no-history")
		cmd.Dir = wd
		cmd.Env = thinEnvWithState(mockState)
		cmd.Stdout = outF
		cmd.Stderr = errF
		runErr := cmd.Run()
		_ = outF.Close()
		_ = errF.Close()
		var ee *exec.ExitError
		if runErr == nil || !slices.Contains([]int{12}, func() int {
			if e, ok := runErr.(*exec.ExitError); ok {
				ee = e
				return e.ExitCode()
			}
			return -1
		}()) {
			t.Fatalf("expected mock exit 12, got err=%v ee=%v", runErr, ee)
		}
		ob, _ := os.ReadFile(outF.Name())
		eb, _ := os.ReadFile(errF.Name())
		if string(ob) != "mock stdout line\n" || string(eb) != "mock stderr line\n" {
			t.Fatalf("mock redirected mismatch: stdout=%q stderr=%q", string(ob), string(eb))
		}
	})

	t.Run("ctrl_c_cancellation", func(t *testing.T) {
		stateDir := t.TempDir()
		wd := t.TempDir()
		readyFile := filepath.Join(t.TempDir(), "ctrlc.ready")
		cancelled := make(chan struct{}, 1)
		h, _ := startThinTestGateway(t, stateDir, func(o *gatewayHostOptions) {
			o.ThinRunner = func(ctx context.Context, argv []string, dir string) (machineAnswer, bool) {
				_ = os.WriteFile(readyFile, []byte("ready"), 0o600)
				<-ctx.Done()
				cancelled <- struct{}{}
				return engineStoppedAnswer("exists", time.Now()), true
			}
		})

		selfExe, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		ctxHelper, cancelHelper := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancelHelper()
		cmd := exec.CommandContext(ctxHelper, selfExe, "-test.run=^TestThinClientCtrlCHelper$")
		cmd.Dir = wd
		cmd.SysProcAttr = &windows.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
		cmd.Env = mergeChildEnv(thinEnvWithState(stateDir), []string{
			"THIN_CTRLC_HELPER=1",
			"THIN_CTRLC_EXE=" + thinExe,
			"THIN_CTRLC_DIR=" + wd,
			"THIN_CTRLC_READY=" + readyFile,
		})
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("Ctrl+C helper failed: %v\n%s", err, string(out))
		}
		select {
		case <-cancelled:
		case <-time.After(3 * time.Second):
			t.Fatal("gateway call was not cancelled after Ctrl+C")
		}
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if h.status().ActiveOperations == 0 {
				return
			}
			time.Sleep(15 * time.Millisecond)
		}
		t.Fatalf("ActiveOperations = %d after Ctrl+C, want 0", h.status().ActiveOperations)
	})

	t.Run("closed_output_pipe", func(t *testing.T) {
		stateDir := t.TempDir()
		h, hits := startThinTestGateway(t, stateDir, nil)
		env := thinEnvWithState(stateDir)
		wd := t.TempDir()
		bigText := filepath.Join(wd, "medium.txt")
		if err := os.WriteFile(bigText, bytes.Repeat([]byte("line of data for broken pipe\n"), 4600), 0o600); err != nil {
			t.Fatal(err)
		}

		runBrokenPipe := func(exe string) {
			pr, pw, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(exe, "read-text", bigText, "--json", "--no-history")
			cmd.Dir = wd
			cmd.Env = env
			cmd.Stdout = pw
			if err := cmd.Start(); err != nil {
				_ = pr.Close()
				_ = pw.Close()
				t.Fatal(err)
			}
			_ = pw.Close()
			buf := make([]byte, 16)
			_, _ = pr.Read(buf)
			_ = pr.Close()

			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				_ = cmd.Process.Kill()
				t.Fatalf("%s hung on closed output pipe", filepath.Base(exe))
			}
		}

		runBrokenPipe(thinExe)
		if hits.Load() < 1 {
			t.Fatalf("closed_output_pipe did not route through gateway (hits=%d)", hits.Load())
		}
		runBrokenPipe(cliExe)

		deadline := time.Now().Add(2 * time.Second)
		for h.status().ActiveOperations != 0 && time.Now().Before(deadline) {
			time.Sleep(15 * time.Millisecond)
		}
		if ops := h.status().ActiveOperations; ops != 0 {
			t.Fatalf("ActiveOperations = %d after closed output pipe, want 0", ops)
		}
		_, _, code, _, err := runThinExec(thinExe, wd, env, "", false, "exists", bigText, "--json", "--no-history")
		if err != nil || code != 0 {
			t.Fatalf("follow-up exists failed: code=%d err=%v", code, err)
		}
	})

	t.Run("killed_caller", func(t *testing.T) {
		stateDir := t.TempDir()
		wd := t.TempDir()
		sample := filepath.Join(wd, "ok.txt")
		_ = os.WriteFile(sample, []byte("ok"), 0o600)
		entered := make(chan struct{}, 1)
		cancelled := make(chan struct{}, 1)
		h, _ := startThinTestGateway(t, stateDir, func(o *gatewayHostOptions) {
			o.ThinRunner = func(ctx context.Context, argv []string, dir string) (machineAnswer, bool) {
				if slices.Contains(argv, "block-until-kill") {
					entered <- struct{}{}
					<-ctx.Done()
					cancelled <- struct{}{}
					return machineAnswer{}, false
				}
				return tryInProcess(ctx, argv, dir)
			}
		})
		env := thinEnvWithState(stateDir)
		cmd := exec.Command(thinExe, "exists", "block-until-kill", "--json", "--no-history")
		cmd.Dir = wd
		cmd.Env = env
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		select {
		case <-entered:
		case <-time.After(3 * time.Second):
			_ = cmd.Process.Kill()
			t.Fatal("thin call did not enter gateway runner")
		}
		if err := cmd.Process.Kill(); err != nil {
			t.Fatal(err)
		}
		_ = cmd.Wait()
		select {
		case <-cancelled:
		case <-time.After(2 * time.Second):
			t.Fatal("killing caller did not cancel in-flight gateway call")
		}
		deadline := time.Now().Add(2 * time.Second)
		for h.status().ActiveOperations != 0 && time.Now().Before(deadline) {
			time.Sleep(15 * time.Millisecond)
		}
		if ops := h.status().ActiveOperations; ops != 0 {
			t.Fatalf("ActiveOperations = %d after killed caller, want 0", ops)
		}
		_, _, code, _, err := runThinExec(thinExe, wd, env, "", false, "exists", sample, "--json", "--no-history")
		if err != nil || code != 0 {
			t.Fatalf("follow-up exists after killed caller failed: code=%d err=%v", code, err)
		}
	})
}

func TestThinClientSecurity(t *testing.T) {
	thinExe, cliExe := thinClientTestBins(t)
	id, err := gateway.CurrentIdentity()
	if err != nil {
		t.Fatal(err)
	}
	wd := t.TempDir()
	sample := filepath.Join(wd, "sec.txt")
	if err := os.WriteFile(sample, []byte("security"), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Run("rogue_scope_pipes_untouched", func(t *testing.T) {
		stateDir := t.TempDir()
		roguePaths := []string{
			gateway.PipePathFor(id.UserSID, id.SessionID, !id.Elevated, stateDir),
			gateway.PipePathFor(id.UserSID, id.SessionID+1, id.Elevated, stateDir),
			gateway.PipePathFor("S-1-5-21-1-2-3-4", id.SessionID, id.Elevated, stateDir),
		}
		var touched atomic.Int64
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		for _, p := range roguePaths {
			ln, err := gateway.ListenPipe(p, id.UserSID)
			if err != nil {
				t.Fatalf("listen rogue pipe %s: %v", p, err)
			}
			defer func() { _ = ln.Close() }()
			go func(l net.Listener) {
				conn, err := gateway.AcceptWithContext(ctx, l)
				if err == nil {
					touched.Add(1)
					_ = conn.Close()
				}
			}(ln)
		}
		env := thinEnvWithState(stateDir)
		assertThinMatchesCLI(t, "rogue_scope_pipes", thinExe, cliExe, wd, wd, stateDir, env, "", false,
			"exists", sample, "--json", "--no-history")
		if touched.Load() != 0 {
			t.Fatalf("filedo_thin.exe connected to %d rogue-scope pipe(s)", touched.Load())
		}
	})

	t.Run("rogue_handshake_refused_before_args", func(t *testing.T) {
		cases := []struct {
			name  string
			reply func(idStr string) gateway.Frame
		}{
			{
				name: "wrong_version",
				reply: func(idStr string) gateway.Frame {
					return gateway.Frame{
						Protocol: gateway.ProtocolVersion,
						Type:     gateway.TypeHelloOK,
						ID:       idStr,
						OK:       gateway.BoolPtr(true),
						HelloOK: &gateway.HelloOKPayload{
							Version:   "0000000000",
							ServerPID: uint32(os.Getpid()),
							Elevated:  id.Elevated,
						},
					}
				},
			},
			{
				name: "wrong_elevation",
				reply: func(idStr string) gateway.Frame {
					return gateway.Frame{
						Protocol: gateway.ProtocolVersion,
						Type:     gateway.TypeHelloOK,
						ID:       idStr,
						OK:       gateway.BoolPtr(true),
						HelloOK: &gateway.HelloOKPayload{
							Version:   version,
							ServerPID: uint32(os.Getpid()),
							Elevated:  !id.Elevated,
						},
					}
				},
			},
			{
				name: "spoofed_server_pid",
				reply: func(idStr string) gateway.Frame {
					return gateway.Frame{
						Protocol: gateway.ProtocolVersion,
						Type:     gateway.TypeHelloOK,
						ID:       idStr,
						OK:       gateway.BoolPtr(true),
						HelloOK: &gateway.HelloOKPayload{
							Version:   version,
							ServerPID: uint32(os.Getpid()) + 9999,
							Elevated:  id.Elevated,
						},
					}
				},
			},
			{
				name: "refused_handshake",
				reply: func(idStr string) gateway.Frame {
					return gateway.Frame{
						Protocol:  gateway.ProtocolVersion,
						Type:      gateway.TypeHelloOK,
						ID:        idStr,
						OK:        gateway.BoolPtr(false),
						ErrorCode: "unauthorized",
						Error:     "denied",
					}
				},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				stateDir := t.TempDir()
				pipePath := gateway.PipePathFor(id.UserSID, id.SessionID, id.Elevated, stateDir)
				ln, err := gateway.ListenPipe(pipePath, id.UserSID)
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = ln.Close() }()

				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				argsLeaked := make(chan string, 1)
				go func() {
					conn, err := gateway.AcceptWithContext(ctx, ln)
					if err != nil {
						return
					}
					defer func() { _ = conn.Close() }()
					fr := gateway.NewFrameReader(conn, gateway.ControlMaxFrameBytes)
					fw := gateway.NewFrameWriter(conn, gateway.ControlMaxFrameBytes)
					hello, err := fr.ReadFrame()
					if err != nil {
						return
					}
					_ = fw.WriteFrame(tc.reply(hello.ID))
					_ = conn.SetReadDeadline(time.Now().Add(250 * time.Millisecond))
					if f, err := fr.ReadFrame(); err == nil {
						argsLeaked <- fmt.Sprintf("received frame %s after rogue hello_ok: %+v", f.Type, f)
					}
				}()

				env := thinEnvWithState(stateDir)
				assertThinMatchesCLI(t, tc.name, thinExe, cliExe, wd, wd, stateDir, env, "", false,
					"exists", sample, "--json", "--no-history")
				select {
				case msg := <-argsLeaked:
					t.Fatal(msg)
				default:
				}
			})
		}
	})

	t.Run("r1_r7_source_contract", func(t *testing.T) {
		srcBytes, err := os.ReadFile(filepath.Join(repoRoot(t), "thinclient", "filedo_thin.cpp"))
		if err != nil {
			t.Fatal(err)
		}
		src := string(srcBytes)
		required := []string{
			"SetDefaultDllDirectories(LOAD_LIBRARY_SEARCH_SYSTEM32)",
			"GetKernelObjectSecurity",
			"GetSecurityDescriptorOwner",
			"EqualSid",
			"GetNamedPipeServerProcessId",
			"ProcessIdToSessionId",
			"OpenProcessToken",
			"queryTokenUserSid",
			"queryTokenElevated",
			"SECURITY_SQOS_PRESENT | SECURITY_IDENTIFICATION",
			`targetExe.append(L"filedo.exe")`,
			"CreateProcessW",
		}
		for _, tok := range required {
			if !strings.Contains(src, tok) {
				t.Errorf("thinclient/filedo_thin.cpp missing R1/R7 requirement %q", tok)
			}
		}
		verifyIdx := strings.Index(src, "if (!verifyPipeServer(")
		helloIdx := strings.Index(src, `"type\":\"hello\"`)
		callIdx := strings.Index(src, `"type\":\"engine_call\"`)
		if verifyIdx < 0 || helloIdx < 0 || callIdx < 0 || !(verifyIdx < helloIdx && helloIdx < callIdx) {
			t.Fatalf("verifyPipeServer must execute before hello and engine_call (verify=%d hello=%d call=%d)", verifyIdx, helloIdx, callIdx)
		}
	})

	t.Run("pe_imports_and_load_config", func(t *testing.T) {
		f, err := pe.Open(thinExe)
		if err != nil {
			t.Fatalf("pe.Open(%s): %v", thinExe, err)
		}
		defer f.Close()
		if f.Machine != pe.IMAGE_FILE_MACHINE_AMD64 {
			t.Fatalf("Machine = 0x%x, want IMAGE_FILE_MACHINE_AMD64", f.Machine)
		}
		oh64, ok := f.OptionalHeader.(*pe.OptionalHeader64)
		if !ok {
			t.Fatalf("expected PE32+ OptionalHeader64, got %T", f.OptionalHeader)
		}

		rawBytes, err := os.ReadFile(thinExe)
		if err != nil {
			t.Fatal(err)
		}
		rvaToOffset := func(rva uint32) (uint32, bool) {
			for _, sec := range f.Sections {
				span := sec.VirtualSize
				if sec.Size > span {
					span = sec.Size
				}
				if rva >= sec.VirtualAddress && rva < sec.VirtualAddress+span {
					return sec.Offset + (rva - sec.VirtualAddress), true
				}
			}
			return 0, false
		}

		// Parse IMAGE_IMPORT_DESCRIPTOR entries directly from raw PE bytes because
		// Go debug/pe ImportedLibraries() returns empty on MSVC /MT PE32+ images.
		impDir := oh64.DataDirectory[pe.IMAGE_DIRECTORY_ENTRY_IMPORT]
		if impDir.Size == 0 || impDir.VirtualAddress == 0 {
			t.Fatal("missing import directory")
		}
		impOff, ok := rvaToOffset(impDir.VirtualAddress)
		if !ok {
			t.Fatalf("import directory RVA 0x%x not readable in PE sections", impDir.VirtualAddress)
		}
		var libs []string
		for p := int(impOff); p+20 <= len(rawBytes); p += 20 {
			origFirstThunk := binary.LittleEndian.Uint32(rawBytes[p : p+4])
			nameRva := binary.LittleEndian.Uint32(rawBytes[p+12 : p+16])
			firstThunk := binary.LittleEndian.Uint32(rawBytes[p+16 : p+20])
			if origFirstThunk == 0 && nameRva == 0 && firstThunk == 0 {
				break
			}
			if nameRva == 0 {
				continue
			}
			strOff, ok := rvaToOffset(nameRva)
			if !ok || int(strOff) >= len(rawBytes) {
				t.Fatalf("import name RVA 0x%x out of range", nameRva)
			}
			end := int(strOff)
			for end < len(rawBytes) && rawBytes[end] != 0 {
				end++
			}
			libs = append(libs, string(rawBytes[strOff:end]))
		}
		if len(libs) == 0 {
			t.Fatal("import table is empty")
		}
		forbidden := []string{"shell32.dll", "bcrypt.dll", "user32.dll", "ws2_32.dll", "ucrtbase.dll"}
		for _, lib := range libs {
			low := strings.ToLower(lib)
			if slices.Contains(forbidden, low) {
				t.Errorf("disallowed DLL imported: %s", lib)
			}
			if low != "kernel32.dll" && low != "advapi32.dll" && !strings.HasPrefix(low, "api-ms-win-") {
				t.Errorf("non-system DLL imported: %s (only kernel32.dll, advapi32.dll, api-ms-win-* allowed)", lib)
			}
		}

		if oh64.DataDirectory[pe.IMAGE_DIRECTORY_ENTRY_DELAY_IMPORT].Size != 0 {
			t.Fatalf("delay-load import directory must be empty, got size %d",
				oh64.DataDirectory[pe.IMAGE_DIRECTORY_ENTRY_DELAY_IMPORT].Size)
		}

		lcDir := oh64.DataDirectory[pe.IMAGE_DIRECTORY_ENTRY_LOAD_CONFIG]
		if lcDir.Size < 0x50 || lcDir.VirtualAddress == 0 {
			t.Fatalf("missing or undersized load config directory (va=0x%x size=%d)", lcDir.VirtualAddress, lcDir.Size)
		}
		lcOff, found := rvaToOffset(lcDir.VirtualAddress)
		if !found || int(lcOff)+0x50 > len(rawBytes) {
			t.Fatalf("load config RVA 0x%x not readable in PE sections", lcDir.VirtualAddress)
		}
		structSize := binary.LittleEndian.Uint32(rawBytes[lcOff : lcOff+4])
		if structSize < 0x50 {
			t.Fatalf("load config struct size = %d, want >= 80", structSize)
		}
		depLoadFlags := binary.LittleEndian.Uint16(rawBytes[lcOff+0x4E : lcOff+0x50])
		if depLoadFlags&0x0800 != 0x0800 {
			t.Fatalf("DependentLoadFlags = 0x%04x, want LOAD_LIBRARY_SEARCH_SYSTEM32 (0x0800)", depLoadFlags)
		}
		_ = unsafe.Sizeof(depLoadFlags)
		t.Logf("PE verified: imports=%v DependentLoadFlags=0x%04x", libs, depLoadFlags)
	})
}

func BenchmarkThinClientLatency(b *testing.B) {
	runThinClientLatencyBench(b)
}

func runThinClientLatencyBench(b *testing.B) {
	for iter := 0; iter < b.N; iter++ {
		t := b
		thinExe, cliExe := thinClientTestBins(t)
		wd := t.TempDir()
		sample := filepath.Join(wd, "small.txt")
		if err := os.WriteFile(sample, bytes.Repeat([]byte("hello world line\n"), 120), 0o600); err != nil {
			t.Fatal(err)
		}
		smallDir := filepath.Join(wd, "dir")
		if err := os.MkdirAll(smallDir, 0o700); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 5; i++ {
			if err := os.WriteFile(filepath.Join(smallDir, fmt.Sprintf("f%d.txt", i)), []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
		}

		const runs = 100
		const warmup = 5
		stateDir := t.TempDir()
		_, hits := startThinTestGateway(t, stateDir, nil)
		env := thinEnvWithState(stateDir)

		pctile := func(samples []time.Duration, idx int) time.Duration {
			cp := slices.Clone(samples)
			slices.Sort(cp)
			return cp[idx]
		}

		verbs := []struct {
			name string
			args []string
		}{
			{"exists", []string{"exists", sample, "--json", "--no-history"}},
			{"read-text", []string{"read-text", sample, "--json", "--no-history"}},
			{"list", []string{"list", smallDir, "--json", "--no-history"}},
		}

		for _, v := range verbs {
			for w := 0; w < warmup; w++ {
				if _, _, code, _, err := runThinExec(cliExe, wd, env, "", false, v.args...); err != nil || code != 0 {
					t.Fatalf("warmup cli %s: code=%d err=%v", v.name, code, err)
				}
				if _, _, code, _, err := runThinExec(thinExe, wd, env, "", false, v.args...); err != nil || code != 0 {
					t.Fatalf("warmup thin %s: code=%d err=%v", v.name, code, err)
				}
			}

			hitsBefore := hits.Load()
			cliDur := make([]time.Duration, 0, runs)
			thinDur := make([]time.Duration, 0, runs)
			for i := 0; i < runs; i++ {
				if i%2 == 0 {
					_, _, code, d, err := runThinExec(cliExe, wd, env, "", false, v.args...)
					if err != nil || code != 0 {
						t.Fatalf("cli %s[%d]: code=%d err=%v", v.name, i, code, err)
					}
					cliDur = append(cliDur, d)
					_, _, code, d, err = runThinExec(thinExe, wd, env, "", false, v.args...)
					if err != nil || code != 0 {
						t.Fatalf("thin %s[%d]: code=%d err=%v", v.name, i, code, err)
					}
					thinDur = append(thinDur, d)
				} else {
					_, _, code, d, err := runThinExec(thinExe, wd, env, "", false, v.args...)
					if err != nil || code != 0 {
						t.Fatalf("thin %s[%d]: code=%d err=%v", v.name, i, code, err)
					}
					thinDur = append(thinDur, d)
					_, _, code, d, err = runThinExec(cliExe, wd, env, "", false, v.args...)
					if err != nil || code != 0 {
						t.Fatalf("cli %s[%d]: code=%d err=%v", v.name, i, code, err)
					}
					cliDur = append(cliDur, d)
				}
			}
			gotHits := hits.Load() - hitsBefore
			if gotHits != runs {
				t.Fatalf("resident %s gateway hits = %d, want %d", v.name, gotHits, runs)
			}
			cliMed := pctile(cliDur, runs/2)
			thinMed := pctile(thinDur, runs/2)
			ratio := float64(thinMed) / float64(cliMed)
			t.Logf("RESIDENT %-10s cli(min/med/p90)=%.2f/%.2f/%.2fms  thin(min/med/p90)=%.2f/%.2f/%.2fms  ratio=%.1f%%  hits=%d",
				v.name,
				float64(pctile(cliDur, 0))/1e6, float64(cliMed)/1e6, float64(pctile(cliDur, 90))/1e6,
				float64(pctile(thinDur, 0))/1e6, float64(thinMed)/1e6, float64(pctile(thinDur, 90))/1e6,
				ratio*100, gotHits)
			if float64(thinMed) > float64(cliMed)*0.55 {
				t.Errorf("resident %s median %.2fms exceeds 55%% of filedo.exe median %.2fms (%.1f%%)",
					v.name, float64(thinMed)/1e6, float64(cliMed)/1e6, ratio*100)
			}
		}

		// Absent-engine overhead (isolated stateDir with no gateway).
		absentState := t.TempDir()
		absentEnv := thinEnvWithState(absentState)
		existsArgs := []string{"exists", sample, "--json", "--no-history"}
		for w := 0; w < warmup; w++ {
			_, _, _, _, _ = runThinExec(cliExe, wd, absentEnv, "", false, existsArgs...)
			_, _, _, _, _ = runThinExec(thinExe, wd, absentEnv, "", false, existsArgs...)
		}
		cliAbs := make([]time.Duration, 0, runs)
		thinAbs := make([]time.Duration, 0, runs)
		for i := 0; i < runs; i++ {
			if i%2 == 0 {
				_, _, code, d, err := runThinExec(cliExe, wd, absentEnv, "", false, existsArgs...)
				if err != nil || code != 0 {
					t.Fatalf("absent cli[%d]: code=%d err=%v", i, code, err)
				}
				cliAbs = append(cliAbs, d)
				_, _, code, d, err = runThinExec(thinExe, wd, absentEnv, "", false, existsArgs...)
				if err != nil || code != 0 {
					t.Fatalf("absent thin[%d]: code=%d err=%v", i, code, err)
				}
				thinAbs = append(thinAbs, d)
			} else {
				_, _, code, d, err := runThinExec(thinExe, wd, absentEnv, "", false, existsArgs...)
				if err != nil || code != 0 {
					t.Fatalf("absent thin[%d]: code=%d err=%v", i, code, err)
				}
				thinAbs = append(thinAbs, d)
				_, _, code, d, err = runThinExec(cliExe, wd, absentEnv, "", false, existsArgs...)
				if err != nil || code != 0 {
					t.Fatalf("absent cli[%d]: code=%d err=%v", i, code, err)
				}
				cliAbs = append(cliAbs, d)
			}
		}
		cliAbsMed := pctile(cliAbs, runs/2)
		thinAbsMed := pctile(thinAbs, runs/2)
		delta := thinAbsMed - cliAbsMed
		t.Logf("ABSENT   exists     cli(min/med/p90)=%.2f/%.2f/%.2fms  thin(min/med/p90)=%.2f/%.2f/%.2fms  delta=%.2fms",
			float64(pctile(cliAbs, 0))/1e6, float64(cliAbsMed)/1e6, float64(pctile(cliAbs, 90))/1e6,
			float64(pctile(thinAbs, 0))/1e6, float64(thinAbsMed)/1e6, float64(pctile(thinAbs, 90))/1e6,
			float64(delta)/1e6)
		if delta > 5*time.Millisecond {
			t.Errorf("absent-engine median overhead %.2fms exceeds 5.00ms limit (cli=%.2fms thin=%.2fms)",
				float64(delta)/1e6, float64(cliAbsMed)/1e6, float64(thinAbsMed)/1e6)
		}
	}
}
