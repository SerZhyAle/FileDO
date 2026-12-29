//go:build windows

package main

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"slices"
	"strings"
	"testing"
	"time"
)

const testADBSentinel = "__FILEDO_TEST_SENTINEL__"

func rawArgs(t *testing.T, v map[string]interface{}) map[string]json.RawMessage {
	t.Helper()
	out := make(map[string]json.RawMessage, len(v))
	for k, val := range v {
		b, err := json.Marshal(val)
		if err != nil {
			t.Fatalf("marshal arg %q: %v", k, err)
		}
		out[k] = b
	}
	return out
}

func makeTestADBHost() remoteHost {
	return remoteHost{Name: "pixel8", Kind: remoteHostKindAndroid, Serial: "EMULATOR-5554"}
}

func wrapSentinel(payload []byte, rc int) adbExecResult {
	out := append(append([]byte{}, payload...), []byte(fmt.Sprintf("%s:%d", testADBSentinel, rc))...)
	return adbExecResult{Stdout: out, ExitCode: 0}
}

func nulJoin(parts ...string) []byte {
	var b bytes.Buffer
	for _, p := range parts {
		b.WriteString(p)
		b.WriteByte(0)
	}
	return b.Bytes()
}

func unquotePosixTestArg(s string) string {
	if len(s) >= 2 && s[0] == '\'' && s[len(s)-1] == '\'' {
		return strings.ReplaceAll(s[1:len(s)-1], `'\''`, "'")
	}
	return s
}

// expandExecOutTestArgs validates that `adb exec-out` is invoked with one
// single command string (so modern adb never double-escapes arguments) and
// splits that string into raw POSIX tokens for fake-runner inspection.
func expandExecOutTestArgs(t *testing.T, args []string) []string {
	t.Helper()
	if len(args) < 3 || args[2] != "exec-out" {
		return args
	}
	if len(args) != 4 {
		t.Fatalf("adb exec-out must pass a single command string (got %d args: %q)", len(args), args)
	}
	out := []string{args[0], args[1], args[2]}
	s := args[3]
	var cur strings.Builder
	inSingle := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inSingle {
			cur.WriteByte(c)
			if c == '\'' {
				inSingle = false
			}
			continue
		}
		if c == '\'' {
			inSingle = true
			cur.WriteByte(c)
			continue
		}
		if c == '\\' && i+1 < len(s) {
			cur.WriteByte(c)
			i++
			cur.WriteByte(s[i])
			continue
		}
		if c == ' ' {
			if cur.Len() > 0 {
				out = append(out, cur.String())
				cur.Reset()
			}
			continue
		}
		cur.WriteByte(c)
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

func assertNoForbiddenADBSubcommand(t *testing.T, args []string) {
	t.Helper()
	if err := adbCheckAllowedArgs(args); err != nil {
		t.Fatalf("forbidden adb subcommand in %q: %v", args, err)
	}
}

func assertJSONEnvelopeHost(t *testing.T, ans machineAnswer, wantHost, wantCmd string) {
	t.Helper()
	raw, err := json.Marshal(ans)
	if err != nil {
		t.Fatalf("marshal machineAnswer: %v", err)
	}
	var doc map[string]interface{}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("unmarshal machineAnswer: %v", err)
	}
	if doc["host"] != wantHost {
		t.Fatalf("envelope host = %v, want %q (json=%s)", doc["host"], wantHost, raw)
	}
	if ans.Command != wantCmd {
		t.Fatalf("envelope command = %q, want %q", ans.Command, wantCmd)
	}
	if ans.SchemaVersion != SchemaVersion {
		t.Fatalf("schemaVersion = %d, want %d", ans.SchemaVersion, SchemaVersion)
	}
}

func TestADBRead_ExistsBatchedPerScopeAndResolve(t *testing.T) {
	var calls [][]string
	r := &adbRunner{
		LookPath: func(string) (string, error) { return "adb.exe", nil },
		Sentinel: func() string { return testADBSentinel },
		Exec: func(_ context.Context, _ string, args []string) (adbExecResult, error) {
			assertNoForbiddenADBSubcommand(t, args)
			args = expandExecOutTestArgs(t, args)
			calls = append(calls, slices.Clone(args))
			if args[3] == "run-as" {
				pkg := args[4]
				if pkg == "com.example.app" {
					// One batched probe for files/a.json and missing.txt.
					return wrapSentinel(nulJoin(
						"R", "ok", "file", "42 1735300000 600", "/data/user/0/com.example.app/files/a.json", "",
						"R", "missing", "none", "0 0 0", "", "",
					), 0), nil
				}
				return adbExecResult{Stderr: []byte("run-as: package not debuggable: " + pkg), ExitCode: 1}, nil
			}
			// Device scope batched probe: file with spaces/quotes/unicode, dir, live symlink.
			return wrapSentinel(nulJoin(
				"R", "ok", "file", "123 1735300000 644", "/sdcard/dir with 'quotes' $(id)/файл.txt", "",
				"R", "ok", "dir", "4096 1735300001 755", "/storage/emulated/0/DCIM", "",
				"R", "ok", "symlink", "10 1735300002 777", "/storage/emulated/0", "",
			), 0), nil
		},
	}

	host := makeTestADBHost()
	ans, handled := dispatchADBReadTool(context.Background(), r, host, "exists", rawArgs(t, map[string]interface{}{
		"paths": []string{
			"/sdcard/dir with 'quotes' $(id)/файл.txt",
			"run-as:com.example.app/files/a.json",
			"/sdcard/DCIM",
			"run-as:com.example.app/missing.txt",
			"/sdcard",
		},
		"resolve": true,
	}))
	if !handled {
		t.Fatal("dispatchADBReadTool did not handle exists")
	}
	assertJSONEnvelopeHost(t, ans, "pixel8", "exists")
	if ans.ExitCode != 0 {
		t.Fatalf("exitCode = %d, msg = %q", ans.ExitCode, ans.Message)
	}
	if len(calls) != 2 {
		t.Fatalf("expected 2 batched probes (device + com.example.app), got %d: %q", len(calls), calls)
	}
	paths := ans.Data["paths"].([]existsAnswer)
	if len(paths) != 5 {
		t.Fatalf("got %d paths, want 5", len(paths))
	}
	if paths[0].Kind != "file" || paths[0].Size == nil || *paths[0].Size != 123 || paths[0].Final != "/sdcard/dir with 'quotes' $(id)/файл.txt" {
		t.Fatalf("unexpected paths[0]: %+v", paths[0])
	}
	if paths[1].Path != "run-as:com.example.app/files/a.json" || paths[1].Kind != "file" || paths[1].Final != "/data/user/0/com.example.app/files/a.json" {
		t.Fatalf("unexpected paths[1]: %+v", paths[1])
	}
	if paths[2].Kind != "dir" || paths[2].Final != "/storage/emulated/0/DCIM" {
		t.Fatalf("unexpected paths[2]: %+v", paths[2])
	}
	if paths[3].Exists == nil || *paths[3].Exists || paths[3].Kind != "none" {
		t.Fatalf("unexpected paths[3]: %+v", paths[3])
	}
	if paths[4].Kind != "symlink" || paths[4].Final != "/storage/emulated/0" {
		t.Fatalf("unexpected paths[4]: %+v", paths[4])
	}
	if ans.Numbers["existingPaths"] != 4 || ans.Numbers["missingPaths"] != 1 || ans.Numbers["unknownPaths"] != 0 {
		t.Fatalf("unexpected numbers: %+v", ans.Numbers)
	}
	if ans.Data["allExist"] != false {
		t.Fatalf("allExist = %v, want false", ans.Data["allExist"])
	}

	// Non-debuggable run-as package produces actionable error naming package and host.
	ansErr := r.exists(context.Background(), host, rawArgs(t, map[string]interface{}{
		"paths": []string{"run-as:com.locked.release/files/x.db"},
	}))
	assertJSONEnvelopeHost(t, ansErr, "pixel8", "exists")
	if ansErr.ExitCode != 12 {
		t.Fatalf("non-debuggable exitCode = %d, want 12 (msg=%q)", ansErr.ExitCode, ansErr.Message)
	}
	for _, want := range []string{"com.locked.release", "pixel8", "not debuggable"} {
		if !strings.Contains(ansErr.Message, want) {
			t.Fatalf("error %q missing %q", ansErr.Message, want)
		}
	}
}

func TestADBRead_FileInfoSingleBatchOnlyHashTextAndRunAsErrors(t *testing.T) {
	textBytes := []byte("hello world\r\nsecond line\r\n")
	sumBytes := sha256.Sum256(textBytes)
	wantSHA := hex.EncodeToString(sumBytes[:])

	r := &adbRunner{
		LookPath: func(string) (string, error) { return "adb.exe", nil },
		Sentinel: func() string { return testADBSentinel },
		Exec: func(_ context.Context, _ string, args []string) (adbExecResult, error) {
			assertNoForbiddenADBSubcommand(t, args)
			args = expandExecOutTestArgs(t, args)
			if args[3] == "run-as" {
				pkg := args[4]
				if pkg == "com.missing.app" {
					return adbExecResult{Stderr: []byte("run-as: package 'com.missing.app' is unknown"), ExitCode: 1}, nil
				}
				return wrapSentinel(nulJoin("S", "ok", "file", fmt.Sprintf("%d 1735300010 644", len(textBytes)), "", "0"), 0), nil
			}
			// raw cat
			if args[3] == "cat" {
				return adbExecResult{Stdout: textBytes, ExitCode: 0}, nil
			}
			script := unquotePosixTestArg(args[5])
			if strings.Contains(script, "sha256sum") {
				return wrapSentinel(nulJoin("OK", fmt.Sprintf("%d", len(textBytes)), wantSHA+"  /sdcard/note.txt"), 0), nil
			}
			target := unquotePosixTestArg(args[7])
			if target == "/sdcard/missing.txt" {
				return wrapSentinel(nulJoin("S", "missing", "none", "0 0 0", "", "0"), 0), nil
			}
			return wrapSentinel(nulJoin("S", "ok", "file", fmt.Sprintf("%d 1735300010 755", len(textBytes)), "", "0"), 0), nil
		},
	}

	host := makeTestADBHost()
	// Single file with hash and text probe.
	ans := r.fileInfo(context.Background(), host, rawArgs(t, map[string]interface{}{
		"path": "/sdcard/note.txt",
		"hash": "sha256",
		"text": true,
	}))
	assertJSONEnvelopeHost(t, ans, "pixel8", "info")
	if ans.ExitCode != 0 {
		t.Fatalf("fileInfo exitCode = %d, msg = %q", ans.ExitCode, ans.Message)
	}
	if ans.Data["kind"] != "file" || ans.Data["type"] != "file" || ans.Data["sizeBytes"] != int64(len(textBytes)) {
		t.Fatalf("unexpected fileInfo data: %+v", ans.Data)
	}
	if ans.Data["isExecutable"] != true {
		t.Fatalf("expected isExecutable=true for mode 755, got %v", ans.Data["isExecutable"])
	}
	cs, ok := ans.Data["checksum"].(*FileChecksumInfo)
	if !ok || cs.Value != wantSHA || cs.Algorithm != "sha256" {
		t.Fatalf("unexpected checksum: %#v", ans.Data["checksum"])
	}
	ti, ok := ans.Data["text"].(*textFileAnalysis)
	if !ok || ti.LineEndings != "crlf" || ti.LineCount != 2 {
		t.Fatalf("unexpected text analysis: %#v", ans.Data["text"])
	}

	// Batch with only projection + allow-missing.
	batchAns := r.fileInfo(context.Background(), host, rawArgs(t, map[string]interface{}{
		"paths":         []string{"/sdcard/note.txt", "/sdcard/missing.txt"},
		"only":          "kind,size,modTime",
		"allow-missing": true,
	}))
	assertJSONEnvelopeHost(t, batchAns, "pixel8", "info")
	if batchAns.ExitCode != 0 {
		t.Fatalf("batch exitCode = %d, msg = %q", batchAns.ExitCode, batchAns.Message)
	}
	items := batchAns.Data["items"].([]map[string]interface{})
	if len(items) != 2 {
		t.Fatalf("got %d items, want 2", len(items))
	}
	if _, hasExt := items[0]["extension"]; hasExt {
		t.Fatalf("only projection leaked extension: %+v", items[0])
	}
	if items[0]["kind"] != "file" || items[0]["sizeBytes"] != int64(len(textBytes)) {
		t.Fatalf("unexpected items[0]: %+v", items[0])
	}
	if items[1]["exists"] != false || items[1]["status"] != "missing" {
		t.Fatalf("unexpected items[1]: %+v", items[1])
	}

	// Unknown package error.
	pkgErr := r.fileInfo(context.Background(), host, rawArgs(t, map[string]interface{}{
		"path": "run-as:com.missing.app/files/a.txt",
	}))
	assertJSONEnvelopeHost(t, pkgErr, "pixel8", "info")
	if pkgErr.ExitCode != 11 {
		t.Fatalf("unknown package exitCode = %d, want 11 (msg=%q)", pkgErr.ExitCode, pkgErr.Message)
	}
	if !strings.Contains(pkgErr.Message, "com.missing.app") || !strings.Contains(pkgErr.Message, "pixel8") {
		t.Fatalf("unexpected unknown package error: %q", pkgErr.Message)
	}
}

func TestADBRead_ListFilterSortLimitHashAndFingerprint(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	oldSec := now.Add(-48 * time.Hour).Unix()
	newSec := now.Add(-1 * time.Hour).Unix()
	specialName := "it's $(id) `x` файл.txt"
	sumSpecial := sha256.Sum256([]byte("special"))
	hexSpecial := hex.EncodeToString(sumSpecial[:])

	r := &adbRunner{
		LookPath: func(string) (string, error) { return "adb.exe", nil },
		Sentinel: func() string { return testADBSentinel },
		Exec: func(_ context.Context, _ string, args []string) (adbExecResult, error) {
			assertNoForbiddenADBSubcommand(t, args)
			args = expandExecOutTestArgs(t, args)
			script := unquotePosixTestArg(args[5])
			if strings.Contains(script, "sha256sum") {
				return wrapSentinel(nulJoin("OK", "7", hexSpecial+"  file"), 0), nil
			}
			return wrapSentinel(nulJoin(
				"H", "dir", "4096 1735300000 755", "",
				"F", specialName, fmt.Sprintf("200 %d 644", newSec), "",
				"F", ".hidden.txt", fmt.Sprintf("500 %d 644", newSec), "",
				"F", "old.log", fmt.Sprintf("900 %d 644", oldSec), "",
				"F", "small.txt", fmt.Sprintf("10 %d 644", newSec), "",
				"D", "sub", fmt.Sprintf("4096 %d 755", newSec), "",
				"L", "link.txt", fmt.Sprintf("10 %d 777", newSec), "/sdcard/target.txt",
			), 0), nil
		},
	}

	host := makeTestADBHost()
	ans := r.list(context.Background(), host, rawArgs(t, map[string]interface{}{
		"path":           "/sdcard/docs",
		"name":           "*.txt",
		"newer":          "24h",
		"min-size":       "100",
		"exclude-hidden": true,
		"sort":           "size",
		"desc":           true,
		"hash":           "sha256",
		"fingerprint":    true,
	}))
	assertJSONEnvelopeHost(t, ans, "pixel8", "list")
	if ans.ExitCode != 0 {
		t.Fatalf("list exitCode = %d, msg = %q", ans.ExitCode, ans.Message)
	}
	files := ans.Data["files"].([]listFileEntry)
	if len(files) != 1 || files[0].Path != specialName || files[0].Hash != hexSpecial {
		t.Fatalf("unexpected files: %+v", files)
	}
	fp, _ := ans.Data["fingerprint"].(string)
	if !strings.HasPrefix(fp, "fp1:") {
		t.Fatalf("fingerprint = %q, want fp1: prefix", fp)
	}
	if ans.Numbers["matchedFiles"] != int64(1) || ans.Numbers["hashedFiles"] != int64(1) || ans.Numbers["skippedLinks"] != int64(1) {
		t.Fatalf("unexpected list numbers: %+v", ans.Numbers)
	}

	// Summary-only omits rows.
	sumAns := r.list(context.Background(), host, rawArgs(t, map[string]interface{}{
		"path":         "/sdcard/docs",
		"summary-only": true,
	}))
	if sumAns.ExitCode != 0 || sumAns.Data["summaryOnly"] != true {
		t.Fatalf("unexpected summary-only response: code=%d data=%+v", sumAns.ExitCode, sumAns.Data)
	}
	if _, hasFiles := sumAns.Data["files"]; hasFiles {
		t.Fatalf("summary-only must omit files array")
	}
}

func TestADBRead_SizesDepthAndLimit(t *testing.T) {
	r := &adbRunner{
		LookPath: func(string) (string, error) { return "adb.exe", nil },
		Sentinel: func() string { return testADBSentinel },
		Exec: func(_ context.Context, _ string, args []string) (adbExecResult, error) {
			assertNoForbiddenADBSubcommand(t, args)
			args = expandExecOutTestArgs(t, args)
			if args[3] != "run-as" || args[4] != "com.example.app" {
				t.Fatalf("expected run-as com.example.app scope, got %q", args)
			}
			return wrapSentinel(nulJoin(
				"H", "dir", "4096 1735300000 700", "",
				"F", "root.bin", "50 1735300000 600", "",
				"D", "cache", "4096 1735300000 700", "",
				"F", "cache/a.dat", "300 1735300000 600", "",
				"D", "cache/deep", "4096 1735300000 700", "",
				"F", "cache/deep/b.dat", "700 1735300000 600", "",
				"D", "files", "4096 1735300000 700", "",
				"F", "files/c.json", "200 1735300000 600", "",
				"L", "link", "5 1735300000 777", "files/c.json",
			), 0), nil
		},
	}

	host := makeTestADBHost()
	ans := r.sizes(context.Background(), host, rawArgs(t, map[string]interface{}{
		"path":  "run-as:com.example.app",
		"depth": 1,
		"limit": 1,
	}))
	assertJSONEnvelopeHost(t, ans, "pixel8", "sizes")
	if ans.ExitCode != 0 {
		t.Fatalf("sizes exitCode = %d, msg = %q", ans.ExitCode, ans.Message)
	}
	folders := ans.Data["folders"].([]sizeFolderEntry)
	if len(folders) != 1 || folders[0].Path != "cache" || folders[0].SizeBytes != 1000 || folders[0].FileCount != 2 || folders[0].FolderCount != 1 {
		t.Fatalf("unexpected folders: %+v", folders)
	}
	if ans.Data["truncated"] != true {
		t.Fatalf("expected truncated=true, got %v", ans.Data["truncated"])
	}
	if ans.Numbers["totalBytes"] != int64(1250) || ans.Numbers["rootFilesCount"] != int64(1) || ans.Numbers["skippedLinks"] != int64(1) {
		t.Fatalf("unexpected sizes numbers: %+v", ans.Numbers)
	}
}

func TestADBRead_ReadTextRangesBase64IfExistsFromDirAndRawEOL(t *testing.T) {
	crlfPayload := []byte("L1 привет\r\nL2 $(id)\r\nL3 'q'\r\nL4 end\r\n")
	rawBin := []byte{0x00, 0x01, '\r', '\n', 0xFF, 0xFE}
	var catCalls [][]string

	r := &adbRunner{
		LookPath: func(string) (string, error) { return "adb.exe", nil },
		Sentinel: func() string { return testADBSentinel },
		Exec: func(_ context.Context, _ string, args []string) (adbExecResult, error) {
			assertNoForbiddenADBSubcommand(t, args)
			args = expandExecOutTestArgs(t, args)
			if len(args) >= 4 && (args[3] == "cat" || (args[3] == "run-as" && args[5] == "cat")) {
				catCalls = append(catCalls, slices.Clone(args))
				target := unquotePosixTestArg(args[len(args)-1])
				if strings.HasSuffix(target, "bin.dat") {
					return adbExecResult{Stdout: rawBin, ExitCode: 0}, nil
				}
				return adbExecResult{Stdout: crlfPayload, ExitCode: 0}, nil
			}
			// run-as vs device shell
			isApp := args[3] == "run-as"
			scriptIdx := 5
			argIdx := 7
			if isApp {
				scriptIdx = 7
				argIdx = 9
			}
			script := unquotePosixTestArg(args[scriptIdx])
			target := unquotePosixTestArg(args[argIdx])
			if strings.Contains(script, "__walk") {
				return wrapSentinel(nulJoin(
					"H", "dir", "4096 1735300000 700", "",
					"F", "a.txt", fmt.Sprintf("%d 1735300000 600", len(crlfPayload)), "",
					"F", "b.txt", fmt.Sprintf("%d 1735300000 600", len(crlfPayload)), "",
					"F", "skip.log", "10 1735300000 600", "",
					"D", "ignored", "4096 1735300000 700", "",
					"F", "ignored/c.txt", "10 1735300000 600", "",
				), 0), nil
			}
			switch {
			case strings.HasSuffix(target, "missing.txt"):
				return wrapSentinel(nulJoin("S", "missing", "none", "0 0 0", "", "0"), 0), nil
			case strings.HasSuffix(target, "bin.dat"):
				return wrapSentinel(nulJoin("S", "ok", "file", fmt.Sprintf("%d 1735300005 644", len(rawBin)), "", "0"), 0), nil
			default:
				return wrapSentinel(nulJoin("S", "ok", "file", fmt.Sprintf("%d 1735300005 600", len(crlfPayload)), "", "0"), 0), nil
			}
		},
	}

	host := makeTestADBHost()

	// 1. Line range + keep-eol + include-stat + run-as.
	ans := r.readText(context.Background(), host, rawArgs(t, map[string]interface{}{
		"files":        []map[string]string{{"path": "run-as:com.example.app/files/it's.txt", "lines": "2-3"}},
		"keep-eol":     true,
		"include-stat": true,
		"only":         "text",
	}))
	assertJSONEnvelopeHost(t, ans, "pixel8", "read-text")
	if ans.ExitCode != 0 {
		t.Fatalf("readText exitCode = %d, msg = %q", ans.ExitCode, ans.Message)
	}
	if ans.Data["text"] != "L2 $(id)\r\nL3 'q'\r\n" {
		t.Fatalf("keep-eol text = %q", ans.Data["text"])
	}
	if ans.Data["kind"] != "file" || ans.Data["modTime"] == "" {
		t.Fatalf("include-stat missing fields: %+v", ans.Data)
	}
	if _, hasLines := ans.Data["lines"]; hasLines {
		t.Fatalf("only=text should omit lines")
	}

	// 2. base64 window preserves exact binary bytes via exec-out cat --.
	b64Ans := r.readText(context.Background(), host, rawArgs(t, map[string]interface{}{
		"files":  []string{"/sdcard/bin.dat"},
		"base64": true,
		"offset": 1,
		"length": 4,
	}))
	assertJSONEnvelopeHost(t, b64Ans, "pixel8", "read-text")
	if b64Ans.ExitCode != 0 {
		t.Fatalf("base64 exitCode = %d, msg = %q", b64Ans.ExitCode, b64Ans.Message)
	}
	wantB64 := base64.StdEncoding.EncodeToString(rawBin[1:5])
	if b64Ans.Data["base64"] != wantB64 || b64Ans.Data["offset"] != int64(1) || b64Ans.Data["nextOffset"] != int64(5) {
		t.Fatalf("unexpected base64 data: %+v", b64Ans.Data)
	}

	// 3. if-exists returns missing row with exit 0.
	missAns := r.readText(context.Background(), host, rawArgs(t, map[string]interface{}{
		"files":     []string{"/sdcard/missing.txt"},
		"if-exists": true,
	}))
	assertJSONEnvelopeHost(t, missAns, "pixel8", "read-text")
	if missAns.ExitCode != 0 || missAns.Data["exists"] != false || missAns.Data["status"] != "missing" {
		t.Fatalf("unexpected if-exists data: code=%d data=%+v", missAns.ExitCode, missAns.Data)
	}

	// 4. from-dir with name, exclude-dir, max-files.
	dirAns := r.readText(context.Background(), host, rawArgs(t, map[string]interface{}{
		"from-dir":    []string{"run-as:com.example.app/files"},
		"name":        "*.txt",
		"exclude-dir": "ignored",
		"max-files":   1,
	}))
	assertJSONEnvelopeHost(t, dirAns, "pixel8", "read-text")
	if dirAns.ExitCode != 0 {
		t.Fatalf("from-dir exitCode = %d, msg = %q", dirAns.ExitCode, dirAns.Message)
	}
	parts := dirAns.Data["parts"].([]map[string]interface{})
	if len(parts) != 1 || parts[0]["path"] != "run-as:com.example.app/files/a.txt" {
		t.Fatalf("unexpected from-dir parts: %+v", parts)
	}
	if dirAns.Data["truncated"] != true || dirAns.Data["skipped"] != 1 {
		t.Fatalf("expected truncated=true skipped=1, got %+v", dirAns.Data)
	}

	if len(catCalls) == 0 {
		t.Fatal("expected binary-clean exec-out cat -- calls")
	}
	for _, c := range catCalls {
		if !slices.Contains(c, "exec-out") || !slices.Contains(c, "cat") || !slices.Contains(c, "--") {
			t.Fatalf("unexpected cat invocation: %q", c)
		}
	}
}

func TestADBRead_ChecksumToyboxFallbackAndExpectMismatch(t *testing.T) {
	payload := []byte("checksum test payload\n")
	sha := sha256.Sum256(payload)
	wantSHA256 := hex.EncodeToString(sha[:])
	md5Sum := md5.Sum(payload)
	wantMD5 := hex.EncodeToString(md5Sum[:])
	sha1Sum := sha1.Sum(payload)
	wantSHA1 := hex.EncodeToString(sha1Sum[:])
	crc := crc32.NewIEEE()
	_, _ = crc.Write(payload)
	wantCRC32 := strings.ToUpper(hex.EncodeToString(crc.Sum(nil)))

	r := &adbRunner{
		LookPath: func(string) (string, error) { return "adb.exe", nil },
		Sentinel: func() string { return testADBSentinel },
		Exec: func(_ context.Context, _ string, args []string) (adbExecResult, error) {
			assertNoForbiddenADBSubcommand(t, args)
			args = expandExecOutTestArgs(t, args)
			if len(args) >= 4 && (args[3] == "cat" || (args[3] == "run-as" && args[5] == "cat")) {
				return adbExecResult{Stdout: payload, ExitCode: 0}, nil
			}
			script := unquotePosixTestArg(args[5])
			if strings.Contains(script, "__walk") {
				return wrapSentinel(nulJoin("H", "file", fmt.Sprintf("%d 1735300000 644", len(payload)), ""), 0), nil
			}
			if strings.Contains(script, "sha256sum") {
				return wrapSentinel(nulJoin("OK", fmt.Sprintf("%d", len(payload)), wantSHA256+"  /sdcard/f.bin"), 0), nil
			}
			if strings.Contains(script, "md5sum") {
				// Simulate missing device applet -> triggers Go streaming fallback.
				return wrapSentinel(nulJoin("NOAPPLET"), 0), nil
			}
			if strings.Contains(script, "sha1sum") {
				return wrapSentinel(nulJoin("OK", fmt.Sprintf("%d", len(payload)), wantSHA1+"  /sdcard/f.bin"), 0), nil
			}
			return adbExecResult{ExitCode: 1, Stderr: []byte("unexpected call")}, nil
		},
	}

	host := makeTestADBHost()

	// Toybox sha256 match.
	okAns := r.checksum(context.Background(), host, rawArgs(t, map[string]interface{}{
		"path":   "/sdcard/f.bin",
		"algo":   "sha256",
		"expect": wantSHA256,
	}))
	assertJSONEnvelopeHost(t, okAns, "pixel8", "hash")
	if okAns.ExitCode != 0 || okAns.Verdict != string(VerdictPassed) || okAns.Data["match"] != true {
		t.Fatalf("expected match pass, got code=%d verdict=%s data=%+v", okAns.ExitCode, okAns.Verdict, okAns.Data)
	}

	// Toybox sha256 expect mismatch -> exit code 1.
	badExp := strings.Repeat("0", 64)
	badAns := r.checksum(context.Background(), host, rawArgs(t, map[string]interface{}{
		"path":   "/sdcard/f.bin",
		"algo":   "sha256",
		"expect": badExp,
	}))
	assertJSONEnvelopeHost(t, badAns, "pixel8", "hash")
	if badAns.ExitCode != 1 || badAns.Verdict != string(VerdictFailed) || badAns.Status != "defect" || badAns.Reason != "checksum-mismatch" || badAns.Data["match"] != false {
		t.Fatalf("expected exit 1 defect mismatch, got %+v", badAns)
	}

	// Missing device applet (md5sum) falls back transparently to Go streaming.
	md5Ans := r.checksum(context.Background(), host, rawArgs(t, map[string]interface{}{
		"path": "/sdcard/f.bin",
		"algo": "md5",
	}))
	assertJSONEnvelopeHost(t, md5Ans, "pixel8", "hash")
	if md5Ans.ExitCode != 0 || md5Ans.Data["hash"] != wantMD5 {
		t.Fatalf("md5 fallback got code=%d hash=%v, want %s", md5Ans.ExitCode, md5Ans.Data["hash"], wantMD5)
	}

	// crc32 always uses Go streaming fallback (uppercase hex).
	crcAns := r.checksum(context.Background(), host, rawArgs(t, map[string]interface{}{
		"path": "/sdcard/f.bin",
		"algo": "crc32",
	}))
	assertJSONEnvelopeHost(t, crcAns, "pixel8", "hash")
	if crcAns.ExitCode != 0 || crcAns.Data["hash"] != wantCRC32 {
		t.Fatalf("crc32 fallback got code=%d hash=%v, want %s", crcAns.ExitCode, crcAns.Data["hash"], wantCRC32)
	}

	// sha1 via toybox.
	sha1Ans := r.checksum(context.Background(), host, rawArgs(t, map[string]interface{}{
		"path": "/sdcard/f.bin",
		"algo": "sha1",
	}))
	assertJSONEnvelopeHost(t, sha1Ans, "pixel8", "hash")
	if sha1Ans.ExitCode != 0 || sha1Ans.Data["hash"] != wantSHA1 {
		t.Fatalf("sha1 got code=%d hash=%v, want %s", sha1Ans.ExitCode, sha1Ans.Data["hash"], wantSHA1)
	}
}

func TestADBRead_AdditionalBoundariesAndNoPrintfOctalZeroBug(t *testing.T) {
	// Guard against POSIX printf "\00" octal escape regressions in all probe scripts.
	for name, script := range map[string]string{
		"exists":   adbExistsProbeScript,
		"walk":     adbWalkProbeScript,
		"statOne":  adbStatOneScript,
		"checksum": adbChecksumBatchScript("sha256sum"),
	} {
		for i := 0; i+2 < len(script); i++ {
			if script[i] == '\\' && script[i+1] == '0' && script[i+2] >= '0' && script[i+2] <= '7' {
				t.Fatalf("script %s contains ambiguous octal escape %q", name, script[i:i+3])
			}
		}
	}

	// Folder tree checksum over run-as + paths[] fullPath attribution.
	payloadA := []byte("alpha")
	payloadB := []byte("bravo")
	sumA := sha256.Sum256(payloadA)
	sumB := sha256.Sum256(payloadB)
	hexA := hex.EncodeToString(sumA[:])
	hexB := hex.EncodeToString(sumB[:])

	var sawDevices bool
	r := &adbRunner{
		LookPath: func(string) (string, error) { return "adb.exe", nil },
		Sentinel: func() string { return testADBSentinel },
		Exec: func(_ context.Context, _ string, args []string) (adbExecResult, error) {
			assertNoForbiddenADBSubcommand(t, args)
			args = expandExecOutTestArgs(t, args)
			if len(args) == 1 && args[0] == "devices" {
				sawDevices = true
				return adbExecResult{Stdout: []byte("List of devices attached\nSER-99\tdevice\n")}, nil
			}
			if args[3] == "run-as" && args[4] == "com.bad.app" {
				return adbExecResult{Stderr: []byte("run-as: Permission denied"), ExitCode: 1}, nil
			}
			isApp := args[3] == "run-as"
			scriptIdx := 5
			if isApp {
				scriptIdx = 7
			}
			script := unquotePosixTestArg(args[scriptIdx])
			if strings.Contains(script, "sha256sum") {
				return wrapSentinel(nulJoin(
					"OK", fmt.Sprintf("%d", len(payloadB)), hexB+"  files/b.txt",
					"OK", fmt.Sprintf("%d", len(payloadA)), hexA+"  files/a.txt",
				), 0), nil
			}
			if strings.Contains(script, "__walk") {
				return wrapSentinel(nulJoin(
					"H", "dir", "4096 1735300000 700", "",
					"F", "b.txt", fmt.Sprintf("%d 1735300000 600", len(payloadB)), "",
					"F", "a.txt", fmt.Sprintf("%d 1735300000 600", len(payloadA)), "",
				), 0), nil
			}
			return wrapSentinel(nulJoin("S", "ok", "dir", "4096 1735300000 700", "", "0"), 0), nil
		},
	}

	// Bare "adb" host resolves serial via `adb devices`.
	bareHost := remoteHost{Name: "adb", Kind: remoteHostKindAndroid}
	csAns := r.checksum(context.Background(), bareHost, rawArgs(t, map[string]interface{}{
		"paths": []string{"run-as:com.example.app/files"},
		"algo":  "sha256",
	}))
	if !sawDevices {
		t.Fatal("expected bare adb host to invoke adb devices")
	}
	assertJSONEnvelopeHost(t, csAns, "adb", "hash")
	if csAns.ExitCode != 0 {
		t.Fatalf("folder checksum exitCode = %d, msg = %q", csAns.ExitCode, csAns.Message)
	}
	files := csAns.Data["files"].([]hashFileEntry)
	if len(files) != 2 || files[0].Path != "a.txt" || files[0].FullPath != "run-as:com.example.app/files/a.txt" || files[1].Path != "b.txt" {
		t.Fatalf("unexpected folder checksum files: %+v", files)
	}

	// Permission denied on run-as names package and host.
	permAns := r.list(context.Background(), makeTestADBHost(), rawArgs(t, map[string]interface{}{
		"path": "run-as:com.bad.app/files",
	}))
	assertJSONEnvelopeHost(t, permAns, "pixel8", "list")
	if permAns.ExitCode != 12 {
		t.Fatalf("permission denied exitCode = %d, want 12 (msg=%q)", permAns.ExitCode, permAns.Message)
	}
	for _, want := range []string{"com.bad.app", "pixel8"} {
		if !strings.Contains(permAns.Message, want) {
			t.Fatalf("error %q missing %q", permAns.Message, want)
		}
	}

	// file_info on directory reports folder metrics.
	dirInfo := r.fileInfo(context.Background(), makeTestADBHost(), rawArgs(t, map[string]interface{}{
		"path": "run-as:com.example.app/files",
	}))
	assertJSONEnvelopeHost(t, dirInfo, "pixel8", "info")
	if dirInfo.ExitCode != 0 || dirInfo.Data["kind"] != "dir" || dirInfo.Data["fileCount"] != int64(2) || dirInfo.Data["sizeBytes"] != int64(10) {
		t.Fatalf("unexpected dir fileInfo: code=%d data=%+v", dirInfo.ExitCode, dirInfo.Data)
	}
}
