//go:build windows

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"filedo/servwire"
)

func listFilePathsFromAnswer(t *testing.T, ans machineAnswer) []string {
	t.Helper()
	rawFiles, ok := ans.Data["files"].([]interface{})
	if !ok {
		t.Fatalf("data[files] missing or wrong type: %#v", ans.Data["files"])
	}
	paths := make([]string, 0, len(rawFiles))
	for _, item := range rawFiles {
		m, ok := item.(map[string]interface{})
		if !ok {
			t.Fatalf("file entry wrong type: %#v", item)
		}
		p, _ := m["path"].(string)
		paths = append(paths, p)
	}
	slices.Sort(paths)
	return paths
}

func TestAliasListRecursiveAndFresh(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "root.txt"), []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "nested.txt"), []byte("b"), 0o644); err != nil {
		t.Fatal(err)
	}

	savedAsk := askIndexService
	askCalls := 0
	askIndexService = func(ctx context.Context, req servwire.Request) (*servwire.Answer, error) {
		askCalls++
		return servwire.Refuse(servwire.RefusalNotReady), nil
	}
	t.Cleanup(func() { askIndexService = savedAsk })

	// parseListArgs flags check.
	o, err := parseListArgs([]string{dir, "--fresh"}, time.Now())
	if err != nil || !o.fullWalk {
		t.Fatalf("parseListArgs(--fresh): o=%+v err=%v, want fullWalk=true", o, err)
	}
	o, err = parseListArgs([]string{dir, "-fresh"}, time.Now())
	if err != nil || !o.fullWalk {
		t.Fatalf("parseListArgs(-fresh): o=%+v err=%v, want fullWalk=true", o, err)
	}
	for _, flag := range []string{"--recursive", "-recursive", "-r", "-R"} {
		if _, err := parseListArgs([]string{dir, flag}, time.Now()); err != nil {
			t.Errorf("parseListArgs(%s): unexpected err=%v", flag, err)
		}
	}

	canon, rawCanon, code := runJSONDispatch(t, "list", dir, "--full-walk", "--json")
	if code != 0 || canon.Command != "list" {
		t.Fatalf("canonical list exit %d: %s", code, rawCanon)
	}
	wantPaths := listFilePathsFromAnswer(t, canon)

	for _, opt := range []string{"--recursive", "-r", "-R", "--fresh"} {
		before := askCalls
		ans, raw, code := runJSONDispatch(t, "list", dir, opt, "--json")
		if code != 0 || ans.Command != "list" {
			t.Fatalf("list %s exit %d: %s", opt, code, raw)
		}
		if got := listFilePathsFromAnswer(t, ans); !slices.Equal(got, wantPaths) {
			t.Errorf("list %s files=%v, want %v", opt, got, wantPaths)
		}
		if opt == "--fresh" {
			if askCalls != before {
				t.Errorf("list --fresh called index service (%d -> %d)", before, askCalls)
			}
			if ans.Data["answeredBy"] != "walk" {
				t.Errorf("list --fresh answeredBy=%v, want walk", ans.Data["answeredBy"])
			}
		}
	}

	// Refusals: values on bool flags, unknown flags, raw device path.
	for _, bad := range [][]string{
		{"list", dir, "--recursive=false", "--json"},
		{"list", dir, "--fresh=false", "--json"},
		{"list", dir, "-r=true", "--json"},
		{"list", dir, "--unknown", "--json"},
		{"list", `\\.\PhysicalDrive99`, "--json"},
	} {
		ans, raw, code := runJSONDispatch(t, bad...)
		if code != 10 || ans.Status == "done" {
			t.Errorf("%v: exit %d status=%s, want exit 10 refusal; raw=%s", bad, code, ans.Status, raw)
		}
	}
}

func TestAliasReplaceRoutesToReplaceText(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "doc.txt")
	oldFile := filepath.Join(dir, "old.txt")
	newFile := filepath.Join(dir, "new.txt")
	if err := os.WriteFile(target, []byte("hello world hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(oldFile, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newFile, []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}

	// --expect guard still refuses mismatch and leaves file untouched.
	ans, raw, code := runJSONDispatch(t, "replace", target, "--old-file", oldFile, "--new-file", newFile, "--expect", "99", "--json")
	if code == 0 || ans.Command != "replace-text" {
		t.Fatalf("replace --expect 99: exit %d cmd=%q raw=%s", code, ans.Command, raw)
	}
	data, err := os.ReadFile(target)
	if err != nil || string(data) != "hello world hello\n" {
		t.Fatalf("target modified despite --expect mismatch: %q err=%v", string(data), err)
	}

	// Positive parity with replace-text.
	ans, raw, code = runJSONDispatch(t, "replace", target, "--old-file", oldFile, "--new-file", newFile, "--expect", "2", "--json")
	if code != 0 || ans.Command != "replace-text" {
		t.Fatalf("replace: exit %d cmd=%q raw=%s", code, ans.Command, raw)
	}
	data, err = os.ReadFile(target)
	if err != nil || string(data) != "hi world hi\n" {
		t.Fatalf("target after replace = %q err=%v", string(data), err)
	}

	// Invalid option still exits 10.
	ans, raw, code = runJSONDispatch(t, "replace", target, "--unknown", "--json")
	if code != 10 || ans.Command != "replace-text" {
		t.Errorf("replace --unknown: exit %d cmd=%q raw=%s", code, ans.Command, raw)
	}

	// `replace` keyword on copy keeps its overwrite meaning.
	src := filepath.Join(dir, "src.txt")
	dst := filepath.Join(dir, "dst.txt")
	if err := os.WriteFile(src, []byte("new-content"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, []byte("old-content"), 0o644); err != nil {
		t.Fatal(err)
	}
	ans, raw, code = runJSONDispatch(t, "copy", src, dst, "replace", "--dry-run", "--json")
	if code != 0 || ans.Command != "auto-copy" {
		t.Errorf("copy replace --dry-run: exit %d cmd=%q raw=%s", code, ans.Command, raw)
	}
}

func TestAliasFindAndSearchRouteToFindText(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("alpha needle beta\nneedle\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	canon, rawCanon, code := runJSONDispatch(t, "find-text", dir, "--pattern", "needle", "--json")
	if code != 0 || canon.Command != "find-text" {
		t.Fatalf("canonical find-text exit %d: %s", code, rawCanon)
	}
	wantCount := canon.Numbers["matchCount"]

	for _, alias := range []string{"find", "search"} {
		ans, raw, code := runJSONDispatch(t, alias, dir, "--pattern", "needle", "--json")
		if code != 0 || ans.Command != "find-text" {
			t.Fatalf("%s exit %d cmd=%q: %s", alias, code, ans.Command, raw)
		}
		if ans.Numbers["matchCount"] != wantCount {
			t.Errorf("%s matchCount=%v, want %v", alias, ans.Numbers["matchCount"], wantCount)
		}
		badAns, badRaw, badCode := runJSONDispatch(t, alias, dir, "--unknown", "--json")
		if badCode != 10 || badAns.Command != "find-text" {
			t.Errorf("%s --unknown: exit %d cmd=%q raw=%s", alias, badCode, badAns.Command, badRaw)
		}
	}
}

func TestAliasQueryLoadRoutesToQueryPastLoad(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	savedAsk, savedNow, savedLoc := askPastService, pastNow, pastLoc
	var seenOps []string
	askPastService = func(_ context.Context, req servwire.Request) (*servwire.Answer, error) {
		seenOps = append(seenOps, req.Op)
		head := servwire.PastHead{From: *req.From, To: *req.To, AsOf: now, Matched: 1}
		return &servwire.Answer{
			OK:   true,
			AsOf: now,
			PastLoad: &servwire.PastLoad{
				PastHead:    head,
				StepSeconds: 60,
				MemTotal:    16 << 30,
				CommitLimit: 24 << 30,
			},
		}, nil
	}
	pastNow = func() time.Time { return now }
	pastLoc = func() *time.Location { return time.UTC }
	t.Cleanup(func() {
		askPastService, pastNow, pastLoc = savedAsk, savedNow, savedLoc
	})

	canon, rawCanon, code := runJSONDispatch(t, "query", "past", "load", "--last", "30m", "--json")
	if code != 0 || canon.Command != "query past" || canon.Data["topic"] != "load" {
		t.Fatalf("canonical query past load exit %d: %s", code, rawCanon)
	}

	for _, args := range [][]string{
		{"query", "load", "--last", "30m", "--json"},
		{"query", "load", "--last", "30m", "nohist", "--json"},
	} {
		ans, raw, code := runJSONDispatch(t, args...)
		if code != 0 || ans.Command != "query past" || ans.Data["topic"] != "load" {
			t.Fatalf("%v exit %d cmd=%q: %s", args, code, ans.Command, raw)
		}
		if !reflect.DeepEqual(ans.Data, canon.Data) {
			t.Errorf("%v data=%v, want %v", args, ans.Data, canon.Data)
		}
	}
	for i, op := range seenOps {
		if op != servwire.OpPastLoad {
			t.Errorf("call %d sent op %q, want %q", i, op, servwire.OpPastLoad)
		}
	}

	// Unknown option still refused with exit 10.
	ans, raw, code := runJSONDispatch(t, "query", "load", "--bad", "--json")
	if code != 10 || ans.Command != "query past" {
		t.Errorf("query load --bad: exit %d cmd=%q raw=%s", code, ans.Command, raw)
	}
}

func TestAliasCommandsAndVersionIgnoreNoHist(t *testing.T) {
	savedOut, savedErr := appCmdOut, appCmdErr
	t.Cleanup(func() { appCmdOut, appCmdErr = savedOut, savedErr })

	runApp := func(raw ...string) (int, string, string) {
		var outBuf, errBuf bytes.Buffer
		appCmdOut, appCmdErr = &outBuf, &errBuf
		line := appCommandLine(raw)
		e, rest := appCommandOf(line)
		if e == nil {
			t.Fatalf("appCommandOf(%v -> %v) returned nil", raw, line)
		}
		code := appCommandMain(e, rest)
		return code, outBuf.String(), errBuf.String()
	}

	for _, tc := range []struct {
		args    []string
		wantCmd string
	}{
		{[]string{"commands", "--json", "nohist"}, ""},
		{[]string{"commands", "--compact", "--json", "nohist"}, ""},
		{[]string{"commands", "--json", "no_history"}, ""},
		{[]string{"version", "--json", "nohist"}, "version"},
		{[]string{"version", "--json", "NOHIST"}, "version"},
		{[]string{"--version", "--json", "nohist"}, "version"},
	} {
		code, out, errOut := runApp(tc.args...)
		if code != 0 {
			t.Fatalf("%v exit %d out=%q err=%q", tc.args, code, out, errOut)
		}
		var doc map[string]interface{}
		if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &doc); err != nil {
			t.Fatalf("%v invalid JSON %q: %v", tc.args, out, err)
		}
		if tc.wantCmd != "" && doc["command"] != tc.wantCmd {
			t.Errorf("%v command=%v, want %q", tc.args, doc["command"], tc.wantCmd)
		}
	}

	for _, bad := range [][]string{
		{"commands", "--json", "bogus"},
		{"version", "--json", "bogus"},
	} {
		code, out, errOut := runApp(bad...)
		if code != 10 {
			t.Errorf("%v exit %d, want 10 (out=%q err=%q)", bad, code, out, errOut)
		}
	}
}

func TestAliasProcessesRoutesToQueryProcesses(t *testing.T) {
	myPID := strconv.Itoa(os.Getpid())
	canon, rawCanon, code := runJSONDispatch(t, "query", "processes", "--pid", myPID, "--json")
	if code != 0 || canon.Command != "query processes" {
		t.Fatalf("canonical query processes exit %d: %s", code, rawCanon)
	}

	ans, raw, code := runJSONDispatch(t, "processes", "--pid", myPID, "--json")
	if code != 0 || ans.Command != "query processes" {
		t.Fatalf("processes exit %d cmd=%q: %s", code, ans.Command, raw)
	}
	procs, ok := ans.Data["processes"].([]interface{})
	if !ok || len(procs) != 1 {
		t.Fatalf("processes data=%v, want 1 process", ans.Data["processes"])
	}
	canonProcs, _ := canon.Data["processes"].([]interface{})
	if len(canonProcs) != 1 {
		t.Fatalf("canonical processes data=%v, want 1 process", canon.Data["processes"])
	}
	if p, _ := procs[0].(map[string]interface{}); p["pid"] != float64(os.Getpid()) {
		t.Errorf("got pid=%v, want %d", p["pid"], os.Getpid())
	}

	for _, bad := range [][]string{
		{"processes", "--bad", "--json"},
		{"processes", "--dry-run", "--json"},
	} {
		ans, raw, code := runJSONDispatch(t, bad...)
		if code != 10 || ans.Status == "done" {
			t.Errorf("%v: exit %d status=%s raw=%s", bad, code, ans.Status, raw)
		}
	}
}

func TestAliasInfoVerbFirst(t *testing.T) {
	wd := t.TempDir()
	t.Chdir(wd)

	f1 := filepath.Join(wd, "alpha.txt")
	f2 := filepath.Join(wd, "beta.txt")
	dashed := filepath.Join(wd, "-dashed.txt")
	if err := os.WriteFile(f1, []byte("twelve bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f2, []byte("four"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dashed, []byte("dash"), 0o644); err != nil {
		t.Fatal(err)
	}

	canon, rawCanon, code := runJSONDispatch(t, f1, "info", "--json")
	if code != 0 || canon.Command != "info" {
		t.Fatalf("canonical info exit %d: %s", code, rawCanon)
	}
	for _, args := range [][]string{
		{"info", f1, "--json"},
		{"info", "short", f1, "--json"},
		{"info", "--hash", f1, "--json"},
		{"info", "--acl", "--also", f2, f1, "--json"},
		{"info", "--json", "--", dashed},
	} {
		ans, raw, code := runJSONDispatch(t, args...)
		if code != 0 || ans.Command != "info" {
			t.Errorf("%v exit %d cmd=%q: %s", args, code, ans.Command, raw)
		}
		isDashed := slices.Contains(args, dashed)
		if !isDashed && ans.Numbers["sizeBytes"] != float64(12) {
			t.Errorf("%v sizeBytes=%v, want 12 (raw=%s)", args, ans.Numbers["sizeBytes"], raw)
		}
		if isDashed && ans.Numbers["sizeBytes"] != float64(4) {
			t.Errorf("%v sizeBytes=%v, want 4 (raw=%s)", args, ans.Numbers["sizeBytes"], raw)
		}
	}

	// Folder named `info` in CWD: bare `info` and `info short` inspect the folder,
	// while `info <file>` still inspects `<file>`.
	if err := os.Mkdir(filepath.Join(wd, "info"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"info", "--json"},
		{"info", "short", "--json"},
	} {
		ans, raw, code := runJSONDispatch(t, args...)
		if code != 0 || ans.Command != "info" {
			t.Errorf("folder named info %v: exit %d raw=%s", args, code, raw)
		}
	}
	ans, raw, code := runJSONDispatch(t, "info", f1, "--json")
	if code != 0 || ans.Command != "info" || ans.Numbers["sizeBytes"] != float64(12) {
		t.Errorf("info <file> with folder named info: exit %d sizeBytes=%v raw=%s", code, ans.Numbers["sizeBytes"], raw)
	}

	// Raw device still refused with exit 10.
	ans, raw, code = runJSONDispatch(t, "info", `\\.\PhysicalDrive99`, "--json")
	if code != 10 || !strings.Contains(raw, "names a raw device or a device object") {
		t.Errorf("info raw device: exit %d raw=%s", code, raw)
	}

	// driveInfoMachineOutput covers both word orders.
	for _, argv := range [][]string{
		{"filedo.exe", "C:", "info", "json"},
		{"filedo.exe", "info", "C:", "json"},
		{"filedo.exe", "i", "C:", "--json"},
	} {
		if !driveInfoMachineOutput(argv) {
			t.Errorf("driveInfoMachineOutput(%v) = false, want true", argv)
		}
	}
}

func TestAliasLsAndDirRouteToList(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "one.txt"), []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "two.log"), []byte("2"), 0o644); err != nil {
		t.Fatal(err)
	}

	canon, rawCanon, code := runJSONDispatch(t, "list", dir, "--full-walk", "--json")
	if code != 0 || canon.Command != "list" {
		t.Fatalf("canonical list exit %d: %s", code, rawCanon)
	}
	wantPaths := listFilePathsFromAnswer(t, canon)

	for _, args := range [][]string{
		{"ls", dir, "--json"},
		{"dir", dir, "--json"},
		{"dir", dir, "nohist", "--json"},
	} {
		ans, raw, code := runJSONDispatch(t, args...)
		if code != 0 || ans.Command != "list" {
			t.Fatalf("%v exit %d cmd=%q: %s", args, code, ans.Command, raw)
		}
		if got := listFilePathsFromAnswer(t, ans); !slices.Equal(got, wantPaths) {
			t.Errorf("%v files=%v, want %v", args, got, wantPaths)
		}
	}

	// Filtered dir with --recursive and --fresh.
	ans, raw, code := runJSONDispatch(t, "dir", dir, "--name", "*.txt", "--recursive", "--fresh", "--json")
	if code != 0 || ans.Command != "list" {
		t.Fatalf("dir filtered exit %d cmd=%q: %s", code, ans.Command, raw)
	}
	if got := listFilePathsFromAnswer(t, ans); !slices.Equal(got, []string{"one.txt"}) {
		t.Errorf("dir filtered files=%v, want [one.txt]", got)
	}

	// Legacy `dir <path> <folder-op>` stays backward compatible.
	ans, raw, code = runJSONDispatch(t, "dir", dir, "info", "--json")
	if code != 0 || ans.Command != "info" {
		t.Errorf("legacy dir <path> info: exit %d cmd=%q raw=%s", code, ans.Command, raw)
	}

	// Refusals: raw devices and unknown flags.
	for _, bad := range [][]string{
		{"dir", `\\.\PhysicalDrive99`, "--json"},
		{"ls", `\\.\PhysicalDrive99`, "--json"},
		{"dir", dir, "--bad", "--json"},
	} {
		ans, raw, code := runJSONDispatch(t, bad...)
		if code != 10 || ans.Status == "done" {
			t.Errorf("%v: exit %d status=%s raw=%s", bad, code, ans.Status, raw)
		}
	}
}

func TestAliasProcessStopPositionalPID(t *testing.T) {
	p, err := parseProcessStopArgs([]string{"12345", "--name", "notepad.exe"})
	if err != nil || !p.hasPID || p.pid != 12345 || p.name != "notepad.exe" {
		t.Fatalf("positional before flags: %+v err=%v", p, err)
	}
	p, err = parseProcessStopArgs([]string{"--name", "notepad.exe", "12345", "--tree", "--force"})
	if err != nil || !p.hasPID || p.pid != 12345 || !p.tree || !p.force {
		t.Fatalf("positional after flags: %+v err=%v", p, err)
	}

	for _, bad := range [][]string{
		{"0", "--name", "notepad.exe"},
		{"12345", "--pid", "12345"},
		{"--pid", "12345", "67890"},
		{"12345", "67890"},
		{"-123", "--name", "notepad.exe"},
		{"abc", "--name", "notepad.exe"},
	} {
		if _, err := parseProcessStopArgs(bad); err == nil || failureExitCode(err) != 10 {
			t.Errorf("parseProcessStopArgs(%v) err=%v, want exit 10", bad, err)
		}
	}

	myPID := strconv.Itoa(os.Getpid())
	exeName := filepath.Base(os.Args[0])

	// Self PID is refused (exit 12).
	ans, raw, code := runJSONDispatch(t, "process", "stop", myPID, "--name", exeName, "--force", "--json")
	if code != 12 || ans.Command != "process stop" {
		t.Errorf("self PID stop: exit %d cmd=%q raw=%s", code, ans.Command, raw)
	}

	// Positional PID without identity guard is refused (exit 10).
	ans, raw, code = runJSONDispatch(t, "process", "stop", myPID, "--json")
	if code != 10 || ans.Command != "process stop" {
		t.Errorf("positional PID without guard: exit %d cmd=%q raw=%s", code, ans.Command, raw)
	}

	// Missing PID exits 11.
	ans, raw, code = runJSONDispatch(t, "process", "stop", "4194300", "--name", "absent.exe", "--json")
	if code != 11 || ans.Command != "process stop" {
		t.Errorf("missing PID stop: exit %d cmd=%q raw=%s", code, ans.Command, raw)
	}
}

func TestAliasCopyItemsFromToKeyword(t *testing.T) {
	wd := t.TempDir()
	t.Chdir(wd)

	srcA := filepath.Join(wd, "a.txt")
	srcB := filepath.Join(wd, "b.txt")
	listFile := filepath.Join(wd, "items.txt")
	dst := filepath.Join(wd, "dst")
	if err := os.WriteFile(srcA, []byte("alpha"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(srcB, []byte("beta"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(listFile, []byte(srcA+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Single-list + `to` + dst and list + extra source + `to` + dst.
	ans, raw, code := runJSONDispatch(t, "copy", "--items-from", listFile, srcB, "to", dst, "--json")
	if code != 0 || ans.Command != "auto-copy" {
		t.Fatalf("copy --items-from extra to dst: exit %d raw=%s", code, raw)
	}
	for _, name := range []string{"a.txt", "b.txt"} {
		if _, err := os.Stat(filepath.Join(dst, name)); err != nil {
			t.Errorf("missing copied file %s: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dst, "to")); err == nil {
		t.Error("keyword `to` was copied into dst")
	}

	// Overwrite guard intact: copy without `replace` keeps existing destination content.
	if err := os.WriteFile(filepath.Join(dst, "a.txt"), []byte("keep-me"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _, _ = runJSONDispatch(t, "copy", "--items-from", listFile, "to", dst, "--json")
	got, err := os.ReadFile(filepath.Join(dst, "a.txt"))
	if err != nil || string(got) != "keep-me" {
		t.Errorf("copy without replace overwrote dst/a.txt: %q err=%v", string(got), err)
	}

	// Raw device destination still refused with exit 10.
	ans, raw, code = runJSONDispatch(t, "copy", "--items-from", listFile, "to", `\\.\PhysicalDrive99`, "--dry-run", "--json")
	if code != 10 || !strings.Contains(raw, "names a raw device or a device object") {
		t.Errorf("copy to raw device: exit %d raw=%s", code, raw)
	}

	// Real file named `to` in CWD stays a copied source item.
	dst2 := filepath.Join(wd, "dst2")
	if err := os.WriteFile(filepath.Join(wd, "to"), []byte("real-to"), 0o644); err != nil {
		t.Fatal(err)
	}
	ans, raw, code = runJSONDispatch(t, "copy", "--items-from", listFile, "to", dst2, "--json")
	if code != 0 {
		t.Fatalf("copy with real file named to: exit %d raw=%s", code, raw)
	}
	if _, err := os.Stat(filepath.Join(dst2, "to")); err != nil {
		t.Errorf("real file named `to` was not copied: %v", err)
	}
}

func TestAliasHelpAndCatalogClean(t *testing.T) {
	for _, tc := range []struct {
		query []string
		want  string
	}{
		{[]string{"replace"}, "FileDO - replace-text"},
		{[]string{"find"}, "FileDO - find-text"},
		{[]string{"search"}, "FileDO - find-text"},
		{[]string{"processes"}, "FileDO - query processes"},
		{[]string{"dir"}, "FileDO - list"},
		{[]string{"query", "load"}, "FileDO - query past"},
	} {
		card, ok := renderHelpForQuery(tc.query)
		if !ok || !strings.Contains(card, tc.want) {
			t.Errorf("renderHelpForQuery(%v) ok=%v missing %q", tc.query, ok, tc.want)
		}
	}

	for alias, want := range map[string]string{
		"replace": "replace-text",
		"find":    "find-text",
		"search":  "find-text",
	} {
		if got := verbOf(alias); got != want {
			t.Errorf("verbOf(%q) = %q, want %q", alias, got, want)
		}
		if got := verbOf(strings.ToUpper(alias)); got != want {
			t.Errorf("verbOf(%q) = %q, want %q", strings.ToUpper(alias), got, want)
		}
	}
	for _, a := range list_of_flags_for_all {
		v := verbOf(a)
		if contains(list_of_flags_for_wipe, a) {
			if v != "" {
				t.Errorf("%q must not be a verb-first word, got %q", a, v)
			}
			continue
		}
		if v == "" {
			t.Errorf("alias %q reaches no verb", a)
		}
	}
}
