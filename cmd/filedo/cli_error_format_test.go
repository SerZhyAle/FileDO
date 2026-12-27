package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestFormatCLIError_UnescapesQuotedWindowsPaths(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "drive path from %q",
			in:   fmt.Sprintf("list: %q cannot be opened", `C:\Users\sza\AppData\Local\Temp\FileDO_Scen_0771\does_not_exist_999`),
			want: `list: "C:\Users\sza\AppData\Local\Temp\FileDO_Scen_0771\does_not_exist_999" cannot be opened`,
		},
		{
			name: "UNC path from %q",
			in:   fmt.Sprintf("list: %q cannot be opened", `\\nas\share\folder`),
			want: `list: "\\nas\share\folder" cannot be opened`,
		},
		{
			name: "relative path from %q",
			in:   fmt.Sprintf("list: %q cannot be opened", `dir\sub\file.txt`),
			want: `list: "dir\sub\file.txt" cannot be opened`,
		},
		{
			name: "non-path quoted option untouched",
			in:   `unknown option "--not-a-real-flag" for list`,
			want: `unknown option "--not-a-real-flag" for list`,
		},
		{
			name: "already single-backslash path untouched",
			in:   `Info: File "C:\temp\new" does not exist.`,
			want: `Info: File "C:\temp\new" does not exist.`,
		},
		{
			name: "quoted control escape untouched",
			in:   `bad value "line1\nline2"`,
			want: `bad value "line1\nline2"`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := formatCLIError(errors.New(tc.in))
			if got != tc.want {
				t.Errorf("formatCLIError(%q)\n got: %q\nwant: %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestFormatCLIError_ReplacesRawSyscallWrappers(t *testing.T) {
	p := `C:\Users\sza\AppData\Local\Temp\FileDO_Scen_0771\does_not_exist_999`
	wrapped := preRunError(fmt.Errorf("list: %q cannot be opened: %w", p, &os.PathError{
		Op:   "GetFileAttributesEx",
		Path: p,
		Err:  errFileNotFound,
	}))
	got := formatCLIError(wrapped)
	want := `list: "C:\Users\sza\AppData\Local\Temp\FileDO_Scen_0771\does_not_exist_999" cannot be opened: path not found`
	if got != want {
		t.Errorf("wrapped PathError:\n got: %q\nwant: %q", got, want)
	}
	if strings.Contains(got, "GetFileAttributesEx") {
		t.Errorf("raw syscall name leaked: %q", got)
	}
	if strings.Contains(got, `\\`) {
		t.Errorf("double-escaped backslash leaked: %q", got)
	}

	// Bare PathError (no outer prefix naming the path) keeps the path once.
	bare := &os.PathError{Op: "CreateFile", Path: `C:\locked\a.txt`, Err: errAccessDenied}
	gotBare := formatCLIError(bare)
	wantBare := `"C:\locked\a.txt": access denied`
	if gotBare != wantBare {
		t.Errorf("bare PathError:\n got: %q\nwant: %q", gotBare, wantBare)
	}

	// Sharing violation becomes a plain human reason.
	busy := fmt.Errorf("open %q: %w", `C:\busy\a.txt`, &os.PathError{
		Op:   "CreateFile",
		Path: `C:\busy\a.txt`,
		Err:  errSharingViolation,
	})
	gotBusy := formatCLIError(busy)
	if !strings.Contains(gotBusy, "file is in use by another program") || strings.Contains(gotBusy, "CreateFile") {
		t.Errorf("sharing violation unexpected: %q", gotBusy)
	}

	// Unwrapped %v fallback string with raw GetFileAttributesEx still gets cleaned.
	flat := errors.New(`list: "C:\\tmp\\missing" cannot be opened: GetFileAttributesEx C:\tmp\missing: The system cannot find the file specified.`)
	gotFlat := formatCLIError(flat)
	wantFlat := `list: "C:\tmp\missing" cannot be opened: path not found`
	if gotFlat != wantFlat {
		t.Errorf("flat fallback:\n got: %q\nwant: %q", gotFlat, wantFlat)
	}

	// ERROR_INVALID_HANDLE on a UNC path reports network unreachability; local stays unchanged.
	netInvalid := &os.PathError{Op: "WriteFile", Path: `\\server\share\out.bin`, Err: errInvalidHandle}
	if got := humanizeOSError(netInvalid); got != "network path is not reachable" {
		t.Errorf("UNC invalid handle humanized = %q, want %q", got, "network path is not reachable")
	}
	localInvalid := &os.PathError{Op: "WriteFile", Path: `C:\local\out.bin`, Err: errInvalidHandle}
	if got := humanizeOSError(localInvalid); got == "network path is not reachable" {
		t.Errorf("local invalid handle must not humanize as network error: %q", got)
	}

	// ERROR_INVALID_NAME and ERROR_BAD_PATHNAME report invalid path syntax.
	for _, pe := range []*os.PathError{
		{Op: "CreateFile", Path: `C:\bad|name`, Err: errInvalidName},
		{Op: "CreateFile", Path: `\\bad`, Err: errBadPathname},
	} {
		if got := humanizeOSError(pe); got != "path syntax is not valid" {
			t.Errorf("humanizeOSError(%v) = %q, want %q", pe, got, "path syntax is not valid")
		}
	}
}

func TestPlainTextErrorHint(t *testing.T) {
	if got := plainTextErrorHint("list", 10, reasonBadArgument, `unknown option "--not-a-real-flag" for list`); got != `Run "filedo help list" to see supported options.` {
		t.Errorf("list bad-argument hint = %q", got)
	}
	if got := plainTextErrorHint("frobnicate", 10, reasonBadArgument, `Unknown command "frobnicate". Run 'filedo -?' or 'filedo commands' for help.`); got != "" {
		t.Errorf("already-hinted message must not duplicate hint, got %q", got)
	}
	if got := plainTextErrorHint("unknown", 10, reasonBadArgument, `Unknown command "xyz"`); got != `Run "filedo -?" or "filedo commands" to list supported commands.` {
		t.Errorf("unknown command hint = %q", got)
	}
	if got := plainTextErrorHint("list", 11, "target-missing", `list: "C:\missing" cannot be opened: path not found`); got != targetMissingHint {
		t.Errorf("target-missing hint = %q, want %q", got, targetMissingHint)
	}
	if got := plainTextErrorHint("process stop", 11, "target-missing", `procstop: process not found: PID 999999`); got != queryMissingHints["process stop"] {
		t.Errorf("process stop target-missing hint = %q, want %q", got, queryMissingHints["process stop"])
	}
	if got := plainTextErrorHint("query past", 11, reasonHistoryUnavailable, pastUnavailable); got != "" {
		t.Errorf("history-unavailable exit 11 must not emit target-missing hint, got %q", got)
	}
	if got := plainTextErrorHint("query past", 11, reasonHistoryNotReady, pastNotReady); got != "" {
		t.Errorf("not-ready exit 11 must not emit target-missing hint, got %q", got)
	}
	if got := plainTextErrorHint("list", 0, "", ""); got != "" {
		t.Errorf("zero exit code must produce no hint, got %q", got)
	}
}

func capturePlainDispatch(t *testing.T, args ...string) (stdout, stderr string, exitCode int) {
	t.Helper()
	savedMode, savedJSON, savedOut := machineOutputMode, jsonOutputMode, jsonAnswerOut
	savedStdout, savedStderr := os.Stdout, os.Stderr
	rOut, wOut, err := os.Pipe()
	if err != nil {
		t.Fatalf("stdout pipe: %v", err)
	}
	rErr, wErr, err := os.Pipe()
	if err != nil {
		t.Fatalf("stderr pipe: %v", err)
	}
	os.Stdout = wOut
	os.Stderr = wErr
	machineOutputMode = false
	jsonOutputMode = false
	resetRunOutcome()

	var outBuf, errBuf bytes.Buffer
	outDone := make(chan struct{})
	errDone := make(chan struct{})
	go func() { _, _ = io.Copy(&outBuf, rOut); close(outDone) }()
	go func() { _, _ = io.Copy(&errBuf, rErr); close(errDone) }()

	hl := NewHistoryLogger(append([]string{"filedo"}, args...))
	dispatchLine(args, hl, false)
	finishRun()
	code := globalExitCode

	_ = wOut.Close()
	_ = wErr.Close()
	<-outDone
	<-errDone
	_ = rOut.Close()
	_ = rErr.Close()

	os.Stdout = savedStdout
	os.Stderr = savedStderr
	machineOutputMode = savedMode
	jsonOutputMode = savedJSON
	jsonAnswerOut = savedOut
	resetRunOutcome()
	return outBuf.String(), errBuf.String(), code
}

func TestListErrors_PlainAndJSON_NoDoubleEscapeNoSyscallWithHints(t *testing.T) {
	t.Setenv("FILEDO_STATE_DIR", t.TempDir())
	tmp := t.TempDir()
	missing := filepath.Join(tmp, "does_not_exist_999")

	// 1. Missing target in --json mode.
	ans, raw, code := runJSONDispatch(t, "list", missing, "--json")
	if code != 11 || ans.Reason != "target-missing" {
		t.Fatalf("list missing --json: code=%d reason=%q raw=%s", code, ans.Reason, raw)
	}
	if !strings.Contains(ans.Message, missing) {
		t.Errorf("json message missing single-backslash path %q: %q", missing, ans.Message)
	}
	if strings.Contains(ans.Message, `\\`) {
		t.Errorf("json message has double-escaped backslash: %q", ans.Message)
	}
	if strings.Contains(ans.Message, "GetFileAttributesEx") {
		t.Errorf("json message leaks GetFileAttributesEx: %q", ans.Message)
	}
	if !strings.Contains(ans.Message, "path not found") {
		t.Errorf("json message missing plain human reason: %q", ans.Message)
	}
	if ans.Next == nil || ans.Next.Hint == "" {
		t.Errorf("json target-missing answer missing next.hint: %+v (%s)", ans.Next, raw)
	}

	// 2. Missing target in plain-text mode.
	outMiss, errMiss, codeMiss := capturePlainDispatch(t, "list", missing)
	if codeMiss != 11 {
		t.Fatalf("list missing plain: code=%d stdout=%q stderr=%q", codeMiss, outMiss, errMiss)
	}
	if !strings.Contains(errMiss, missing) || strings.Contains(errMiss, `\\`) {
		t.Errorf("plain stderr path formatting wrong: %q", errMiss)
	}
	if strings.Contains(errMiss, "GetFileAttributesEx") || !strings.Contains(errMiss, "path not found") {
		t.Errorf("plain stderr syscall/reason wrong: %q", errMiss)
	}
	if !strings.Contains(outMiss, "Hint: "+targetMissingHint) {
		t.Errorf("plain stdout missing target-missing hint: %q", outMiss)
	}
	if !strings.Contains(outMiss, "Result: list | Not proven (exit 11, reason: target-missing)") {
		t.Errorf("plain stdout missing Result line: %q", outMiss)
	}

	// 3. Unknown option in plain-text mode.
	outFlag, errFlag, codeFlag := capturePlainDispatch(t, "list", tmp, "--not-a-real-flag")
	if codeFlag != 10 {
		t.Fatalf("list unknown flag plain: code=%d stdout=%q stderr=%q", codeFlag, outFlag, errFlag)
	}
	if !strings.Contains(errFlag, `Error: unknown option "--not-a-real-flag" for list`) {
		t.Errorf("plain stderr missing unknown option message: %q", errFlag)
	}
	if !strings.Contains(outFlag, `Hint: Run "filedo help list" to see supported options.`) {
		t.Errorf("plain stdout missing help hint: %q", outFlag)
	}
	if !strings.Contains(outFlag, "Result: list | Not proven (exit 10, reason: bad-argument)") {
		t.Errorf("plain stdout missing Result line: %q", outFlag)
	}
}

// FILEDO-0968 C5: a hint never names a help topic that does not exist. The names come from the source,
// so a new verb is covered without a line here.
func TestEveryHintNamesAnExistingHelpTopic(t *testing.T) {
	cat, err := loadHelpCatalog()
	if err != nil {
		t.Fatal(err)
	}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	opened := regexp.MustCompile(`beginRun\([A-Za-z]+, "([^"]+)"|return "([a-z -]+)", run(?:Judges|Acts)`)
	names := map[string]bool{"auto-copy": true, "batch": true}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range opened.FindAllStringSubmatch(string(src), -1) {
			names[strings.TrimSpace(m[1]+m[2])] = true
		}
	}
	if len(names) < 30 {
		t.Fatalf("only %d command names found in the source", len(names))
	}
	typed := map[string][]string{"auto-copy": {"copy"}, "batch": {"from"}}
	topic := regexp.MustCompile(`^Run "filedo help (.+)" to see`)
	for name := range names {
		m := topic.FindStringSubmatch(plainTextErrorHint(typedCommand(name, typed[name]), 10, reasonBadArgument, "x"))
		if m == nil {
			continue
		}
		if _, _, _, ok := lookupHelpEntry(cat, strings.Fields(m[1])); !ok {
			t.Errorf("%q: the hint names the help topic %q, which does not exist", name, m[1])
		}
	}
}

func TestHintLeavesTheSwitchOutOfTheHelpTopic(t *testing.T) {
	if got := plainTextErrorHint("query --all", 10, reasonBadArgument, `unknown topic "--all"`); got != `Run "filedo help query" to see supported options.` {
		t.Fatalf("got %q", got)
	}
}

func TestArchiveCreateIsExplained(t *testing.T) {
	t.Chdir(t.TempDir())
	_, raw, code := runJSONDispatch(t, "archive", "create", "src", "a.zip", "--json")
	if code != 11 || !strings.Contains(raw, "to <file.zip>") && !strings.Contains(raw, `to \u003cfile.zip\u003e`) {
		t.Fatalf("code=%d raw=%s", code, raw)
	}
}
