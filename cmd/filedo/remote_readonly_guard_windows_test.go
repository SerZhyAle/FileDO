//go:build windows

package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"golang.org/x/sys/windows"

	"filedo/statedir"
)

// scriptedGuardConfig configures TestRemoteGuardHelperProcess when
// FILEDO_TEST_GUARD_MODE=scripted.
type scriptedGuardConfig struct {
	Tools          []string                     `json:"tools,omitempty"`
	EmptyTools     bool                         `json:"emptyTools,omitempty"`
	ExistsMap      map[string]remoteExistsEntry `json:"existsMap,omitempty"`
	ExistsExitCode int                          `json:"existsExitCode"`
	ExistsIsError  bool                         `json:"existsIsError"`
	ExistsMessage  string                       `json:"existsMessage"`
	ExistsRawJSON  string                       `json:"existsRawJSON"`
	ExistsContent  string                       `json:"existsContent"`
	UndoExitCode   int                          `json:"undoExitCode"`
	UndoIsError    bool                         `json:"undoIsError"`
	UndoMessage    string                       `json:"undoMessage"`
	UndoRawJSON    string                       `json:"undoRawJSON"`
	UndoData       map[string]interface{}       `json:"undoData"`
}

// TestRemoteGuardHelperProcess acts as a local stand-in for `ssh <alias> filedo mcp`
// when FILEDO_TEST_GUARD_MODE is set. It returns immediately in normal test runs.
func TestRemoteGuardHelperProcess(t *testing.T) {
	mode := os.Getenv("FILEDO_TEST_GUARD_MODE")
	if mode == "" {
		return
	}
	callLog := os.Getenv("FILEDO_TEST_GUARD_CALL_LOG")
	logCall := func(name string, args json.RawMessage) {
		if callLog == "" {
			return
		}
		f, err := os.OpenFile(callLog, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return
		}
		line := struct {
			Tool      string          `json:"tool"`
			Arguments json.RawMessage `json:"arguments"`
		}{Tool: name, Arguments: args}
		b, _ := json.Marshal(line)
		_, _ = f.Write(append(b, '\n'))
		_ = f.Close()
	}

	if chdir := os.Getenv("FILEDO_TEST_GUARD_CHDIR"); chdir != "" {
		if err := os.Chdir(chdir); err != nil {
			_, _ = os.Stderr.WriteString("chdir failed: " + err.Error() + "\n")
			os.Exit(3)
		}
	}
	var cfg scriptedGuardConfig
	if mode == "scripted" {
		raw, err := os.ReadFile(os.Getenv("FILEDO_TEST_GUARD_CFG"))
		if err != nil {
			_, _ = os.Stderr.WriteString("read scripted cfg: " + err.Error() + "\n")
			os.Exit(3)
		}
		if err := json.Unmarshal(raw, &cfg); err != nil {
			_, _ = os.Stderr.WriteString("parse scripted cfg: " + err.Error() + "\n")
			os.Exit(3)
		}
	}
	if len(cfg.Tools) == 0 && !cfg.EmptyTools {
		cfg.Tools = []string{"exists", "undo"}
	}
	toolList := make([]map[string]interface{}, 0, len(cfg.Tools))
	for _, name := range cfg.Tools {
		toolList = append(toolList, map[string]interface{}{"name": name})
	}
	lowerExists := make(map[string]remoteExistsEntry, len(cfg.ExistsMap))
	for k, v := range cfg.ExistsMap {
		lowerExists[strings.ToLower(k)] = v
	}
	noAnswerOnce := os.Getenv("FILEDO_TEST_GUARD_NO_ANSWER_ONCE") == "1"

	writeResp := func(obj interface{}) {
		b, _ := json.Marshal(obj)
		_, _ = os.Stdout.Write(append(b, '\n'))
	}
	dec := json.NewDecoder(os.Stdin)
	for {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := dec.Decode(&req); err != nil {
			os.Exit(0)
		}
		switch req.Method {
		case "initialize":
			caps := map[string]interface{}{"tools": map[string]interface{}{}}
			if !noAnswerOnce {
				caps["experimental"] = map[string]interface{}{mcpMetaAnswerOnce: map[string]interface{}{}}
			}
			writeResp(map[string]interface{}{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]interface{}{
					"protocolVersion": remoteMCPHandshakeVersion,
					"capabilities":    caps,
					"serverInfo":      map[string]interface{}{"name": "filedo", "version": "2612271500"},
				},
			})
		case "tools/list":
			writeResp(map[string]interface{}{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result":  map[string]interface{}{"tools": toolList},
			})
		case "tools/call":
			var p struct {
				Name      string          `json:"name"`
				Arguments json.RawMessage `json:"arguments"`
			}
			_ = json.Unmarshal(req.Params, &p)
			logCall(p.Name, p.Arguments)

			switch p.Name {
			case "exists":
				var args struct {
					Paths   []string `json:"paths"`
					Resolve bool     `json:"resolve"`
				}
				_ = json.Unmarshal(p.Arguments, &args)
				if mode == "real_exists" {
					ans, _ := existsMachineAnswer(args.Paths, args.Resolve, func() bool { return false })
					b, _ := json.Marshal(ans)
					writeResp(map[string]interface{}{
						"jsonrpc": "2.0",
						"id":      req.ID,
						"result": map[string]interface{}{
							"content":           []map[string]interface{}{{"type": "text", "text": "The answer is in structuredContent."}},
							"structuredContent": json.RawMessage(b),
							"isError":           ans.ExitCode == 2 || ans.ExitCode >= 10,
						},
					})
					continue
				}
				if cfg.ExistsContent != "" {
					writeResp(map[string]interface{}{
						"jsonrpc": "2.0",
						"id":      req.ID,
						"result": map[string]interface{}{
							"content": []map[string]interface{}{{"type": "text", "text": cfg.ExistsContent}},
							"isError": cfg.ExistsIsError,
						},
					})
					continue
				}
				if cfg.ExistsRawJSON != "" {
					writeResp(map[string]interface{}{
						"jsonrpc": "2.0",
						"id":      req.ID,
						"result": map[string]interface{}{
							"content":           []map[string]interface{}{{"type": "text", "text": "The answer is in structuredContent."}},
							"structuredContent": json.RawMessage(cfg.ExistsRawJSON),
							"isError":           cfg.ExistsIsError,
						},
					})
					continue
				}
				entries := make([]remoteExistsEntry, len(args.Paths))
				for i, q := range args.Paths {
					if e, ok := lowerExists[strings.ToLower(q)]; ok {
						entries[i] = e
						continue
					}
					no := false
					entries[i] = remoteExistsEntry{Path: q, Exists: &no, Kind: "none"}
				}
				env := map[string]interface{}{
					"schemaVersion": 1,
					"command":       "exists",
					"exitCode":      cfg.ExistsExitCode,
					"message":       cfg.ExistsMessage,
					"data":          map[string]interface{}{"paths": entries},
				}
				b, _ := json.Marshal(env)
				writeResp(map[string]interface{}{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]interface{}{
						"content":           []map[string]interface{}{{"type": "text", "text": "The answer is in structuredContent."}},
						"structuredContent": json.RawMessage(b),
						"isError":           cfg.ExistsIsError,
					},
				})
			case "undo":
				if cfg.UndoRawJSON != "" {
					writeResp(map[string]interface{}{
						"jsonrpc": "2.0",
						"id":      req.ID,
						"result": map[string]interface{}{
							"content":           []map[string]interface{}{{"type": "text", "text": "The answer is in structuredContent."}},
							"structuredContent": json.RawMessage(cfg.UndoRawJSON),
							"isError":           cfg.UndoIsError,
						},
					})
					continue
				}
				data := cfg.UndoData
				if data == nil {
					data = map[string]interface{}{}
				}
				env := map[string]interface{}{
					"schemaVersion": 1,
					"command":       "undo",
					"exitCode":      cfg.UndoExitCode,
					"message":       cfg.UndoMessage,
					"data":          data,
				}
				b, _ := json.Marshal(env)
				writeResp(map[string]interface{}{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]interface{}{
						"content":           []map[string]interface{}{{"type": "text", "text": "The answer is in structuredContent."}},
						"structuredContent": json.RawMessage(b),
						"isError":           cfg.UndoIsError,
					},
				})
			}
		}
	}
}

type guardTestCall struct {
	Tool      string          `json:"tool"`
	Arguments json.RawMessage `json:"arguments"`
}

func newGuardTestPool(t *testing.T, host remoteHost, mode, workDir string, cfg *scriptedGuardConfig, noAnswerOnce bool) (*remoteMCPPool, *atomic.Int32, string) {
	t.Helper()
	callLog := filepath.Join(t.TempDir(), "calls.jsonl")
	cfgPath := ""
	if cfg != nil {
		cfgPath = filepath.Join(t.TempDir(), "cfg.json")
		b, err := json.Marshal(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(cfgPath, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var launches atomic.Int32
	pool := newRemoteMCPPool(remoteMCPPoolOptions{
		IdleTimeout: -1,
		Lookup: func(name string) (remoteHost, error) {
			if strings.EqualFold(name, host.Name) {
				return host, nil
			}
			return remoteHost{}, errors.New("unknown host")
		},
		Launch: func(_ context.Context, _ remoteHost) (*remoteMCPProcess, error) {
			launches.Add(1)
			cmd := exec.Command(os.Args[0], "-test.run=^TestRemoteGuardHelperProcess$")
			env := append(os.Environ(),
				"FILEDO_TEST_GUARD_MODE="+mode,
				"FILEDO_TEST_GUARD_CALL_LOG="+callLog,
			)
			if workDir != "" {
				env = append(env, "FILEDO_TEST_GUARD_CHDIR="+workDir)
			}
			if cfgPath != "" {
				env = append(env, "FILEDO_TEST_GUARD_CFG="+cfgPath)
			}
			if noAnswerOnce {
				env = append(env, "FILEDO_TEST_GUARD_NO_ANSWER_ONCE=1")
			}
			cmd.Env = env
			return startRemoteMCPCmd(cmd, nil, false)
		},
	})
	t.Cleanup(func() { _ = pool.Close() })
	return pool, &launches, callLog
}

func readGuardCalls(t *testing.T, path string) []guardTestCall {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatal(err)
	}
	var out []guardTestCall
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if line == "" {
			continue
		}
		var c guardTestCall
		if err := json.Unmarshal([]byte(line), &c); err != nil {
			t.Fatalf("bad call log line %q: %v", line, err)
		}
		out = append(out, c)
	}
	return out
}

func guardExistsEntry(path, kind, final string, exists bool) remoteExistsEntry {
	e := exists
	return remoteExistsEntry{Path: path, Exists: &e, Kind: kind, Final: final}
}

func assertReadOnlyRefused(t *testing.T, err error, wantFolder, wantHost string) {
	t.Helper()
	if err == nil {
		t.Fatalf("got nil, want read-only refusal naming %q and %q", wantFolder, wantHost)
	}
	if got := failureExitCode(err); got != 10 {
		t.Fatalf("exit code = %d, want 10 (err=%v)", got, err)
	}
	if got := jsonRefusalReason(err); got != "read-only" {
		t.Fatalf("reason = %q, want %q (err=%v)", got, "read-only", err)
	}
	var re *remoteReadOnlyRefusalError
	if !errors.As(err, &re) {
		t.Fatalf("expected *remoteReadOnlyRefusalError inside error, got %T: %v", err, err)
	}
	msg := strings.ToLower(err.Error())
	if !strings.Contains(msg, strings.ToLower(wantFolder)) {
		t.Fatalf("error %q does not name read-only folder %q", err.Error(), wantFolder)
	}
	if !strings.Contains(msg, strings.ToLower(wantHost)) {
		t.Fatalf("error %q does not name remote computer %q", err.Error(), wantHost)
	}
}

func assertFailClosed(t *testing.T, err error, wantHost string) {
	t.Helper()
	if err == nil {
		t.Fatalf("got nil, want fail-closed refusal for %q", wantHost)
	}
	if !strings.Contains(strings.ToLower(err.Error()), strings.ToLower(wantHost)) {
		t.Fatalf("fail-closed error %q does not name host %q", err.Error(), wantHost)
	}
	if got := failureExitCode(err); got == 0 {
		t.Fatalf("fail-closed exit code = 0, want non-zero (err=%v)", err)
	}
}

func TestRemoteGuard_EmptyReadOnlyZeroRemoteCalls(t *testing.T) {
	host := remoteHost{Name: "BoxEmpty", SSH: "box-empty"}
	pool, launches, callLog := newGuardTestPool(t, host, "scripted", "", &scriptedGuardConfig{}, false)

	if err := guardRemoteWriteTargets(context.Background(), host, pool, "write_text", `D:\Backups\a.txt`); err != nil {
		t.Fatalf("guardRemoteWriteTargets error = %v", err)
	}
	if err := guardRemoteCopyMove(context.Background(), host, pool, "move", []string{`D:\`}, `C:\out`, "", true); err != nil {
		t.Fatalf("guardRemoteCopyMove error = %v", err)
	}
	if err := guardRemoteWildcardTargets(context.Background(), host, pool, "delete", true, `D:\*`); err != nil {
		t.Fatalf("guardRemoteWildcardTargets error = %v", err)
	}
	if err := guardRemoteUndoRestore(context.Background(), host, pool, 42); err != nil {
		t.Fatalf("guardRemoteUndoRestore error = %v", err)
	}
	if launches.Load() != 0 || len(readGuardCalls(t, callLog)) != 0 {
		t.Fatalf("expected 0 launches and 0 calls, got launches=%d calls=%d", launches.Load(), len(readGuardCalls(t, callLog)))
	}
}

func TestRemoteGuard_DirectParentAndSpellingBypasses(t *testing.T) {
	host := remoteHost{
		Name:     "MediaPC",
		SSH:      "media-pc",
		ReadOnly: []string{`D:\Backups`, `\\server\share\Archive`},
	}
	cfg := &scriptedGuardConfig{
		ExistsMap: map[string]remoteExistsEntry{
			`D:\Backups`:             guardExistsEntry(`D:\Backups`, "folder", `D:\Backups`, true),
			`\\server\share\Archive`: guardExistsEntry(`\\server\share\Archive`, "folder", `\\server\share\Archive`, true),
			`D:\`:                    guardExistsEntry(`D:\`, "folder", `D:\`, true),
			`D:\Work`:                guardExistsEntry(`D:\Work`, "folder", `D:\Work`, true),
			`D:\Backups2`:            guardExistsEntry(`D:\Backups2`, "folder", `D:\Backups2`, true),
			`D:\Backups2\ok.txt`:     guardExistsEntry(`D:\Backups2\ok.txt`, "file", `D:\Backups2\ok.txt`, true),
			`D:\link`:                guardExistsEntry(`D:\link`, "folder", `D:\Backups`, true),
			`D:\link\a.txt`:          guardExistsEntry(`D:\link\a.txt`, "file", `D:\Backups\a.txt`, true),
			`D:\parent-link`:         guardExistsEntry(`D:\parent-link`, "folder", `D:\`, true),
			`D:\BACKU~1`:             guardExistsEntry(`D:\BACKU~1`, "folder", `D:\Backups`, true),
		},
	}
	pool, _, _ := newGuardTestPool(t, host, "scripted", "", cfg, false)
	ctx := context.Background()

	refusedCases := []struct {
		name   string
		run    func() error
		folder string
	}{
		{"write direct", func() error { return guardRemoteWriteTargets(ctx, host, pool, "write_text", `D:\Backups\a.txt`) }, `D:\Backups`},
		{"replace case", func() error {
			return guardRemoteWildcardTargets(ctx, host, pool, "replace_text", false, `d:\BACKUPS\sub\f.txt`)
		}, `D:\Backups`},
		{"forward slashes", func() error { return guardRemoteWriteTargets(ctx, host, pool, "write_text", `d:/backups/a.txt`) }, `D:\Backups`},
		{"dot-dot traversal", func() error {
			return guardRemoteWriteTargets(ctx, host, pool, "write_text", `D:\work\..\backups\a.txt`)
		}, `D:\Backups`},
		{"extended drive prefix", func() error {
			return guardRemoteWriteTargets(ctx, host, pool, "write_text", `\\?\D:\Backups\a.txt`)
		}, `D:\Backups`},
		{"device drive prefix", func() error {
			return guardRemoteWriteTargets(ctx, host, pool, "write_text", `\\.\d:\backups\a.txt`)
		}, `D:\Backups`},
		{"extended UNC prefix", func() error {
			return guardRemoteWriteTargets(ctx, host, pool, "write_text", `\\?\UNC\server\share\Archive\2026\p.jpg`)
		}, `\\server\share\Archive`},
		{"trailing dot and ADS", func() error {
			return guardRemoteWriteTargets(ctx, host, pool, "write_text", `D:\Backups.\a.txt:stream`)
		}, `D:\Backups`},
		{"8.3 short name", func() error { return guardRemoteWriteTargets(ctx, host, pool, "write_text", `D:\BACKU~1\a.txt`) }, `D:\Backups`},
		{"existing file via link", func() error { return guardRemoteWriteTargets(ctx, host, pool, "write_text", `D:\link\a.txt`) }, `D:\Backups`},
		{"missing leaf under link", func() error {
			return guardRemoteWriteTargets(ctx, host, pool, "write_text", `D:\link\missing\new.txt`)
		}, `D:\Backups`},
		{"delete parent directory", func() error { return guardRemoteWildcardTargets(ctx, host, pool, "delete", true, `D:\`) }, `D:\Backups`},
		{"move parent directory", func() error {
			return guardRemoteCopyMove(ctx, host, pool, "move", []string{`D:\`}, `C:\Tmp`, "", true)
		}, `D:\Backups`},
		{"delete link-as-parent", func() error { return guardRemoteWildcardTargets(ctx, host, pool, "delete", true, `D:\parent-link`) }, `D:\Backups`},
		{"copy folder basename collides with readOnly", func() error {
			return guardRemoteCopyMove(ctx, host, pool, "copy", []string{`C:\Src\Backups\`}, `D:\`, "", false)
		}, `D:\Backups`},
		{"move source inside readOnly", func() error {
			return guardRemoteCopyMove(ctx, host, pool, "move", []string{`D:\Backups\a.txt`}, `D:\Work`, "", true)
		}, `D:\Backups`},
		{"move wildcard source matching readOnly", func() error {
			return guardRemoteCopyMove(ctx, host, pool, "move", []string{`D:\*`}, `D:\Work`, "", true)
		}, `D:\Backups`},
		{"move wildcard prefix matching readOnly", func() error {
			return guardRemoteCopyMove(ctx, host, pool, "move", []string{`D:\Back*`}, `D:\Work`, "", true)
		}, `D:\Backups`},
		{"copy wildcard source matching readOnly under destination", func() error {
			return guardRemoteCopyMove(ctx, host, pool, "copy", []string{`C:\Src\*`}, `D:\`, "", false)
		}, `D:\Backups`},
		{"wildcard root star delete", func() error { return guardRemoteWildcardTargets(ctx, host, pool, "delete", true, `D:\*`) }, `D:\Backups`},
		{"wildcard prefix delete", func() error { return guardRemoteWildcardTargets(ctx, host, pool, "delete", true, `D:\Back*`) }, `D:\Backups`},
		{"wildcard link parent", func() error {
			return guardRemoteWildcardTargets(ctx, host, pool, "replace_text", false, `D:\link\*.txt`)
		}, `D:\Backups`},
		{"wildcard dot-dot tail", func() error {
			return guardRemoteWildcardTargets(ctx, host, pool, "delete", true, `D:\Work\*\..\Backups\a.txt`)
		}, ""},
	}
	for _, tc := range refusedCases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.run()
			if tc.folder == "" {
				assertFailClosed(t, err, host.Name)
				return
			}
			assertReadOnlyRefused(t, err, tc.folder, host.Name)
		})
	}

	// Copy source inside readOnly is allowed when destination is outside readOnly.
	if err := guardRemoteCopyMove(ctx, host, pool, "copy", []string{`D:\Backups\a.txt`}, `D:\Work`, "", false); err != nil {
		t.Fatalf("copy from readOnly to safe dest refused: %v", err)
	}
	// Prefix-lookalike sibling folder is allowed.
	if err := guardRemoteWriteTargets(ctx, host, pool, "write_text", `D:\Backups2\ok.txt`); err != nil {
		t.Fatalf("sibling folder D:\\Backups2 refused: %v", err)
	}
	// Non-matching wildcard is allowed.
	if err := guardRemoteWildcardTargets(ctx, host, pool, "delete", true, `D:\*.txt`); err != nil {
		t.Fatalf("non-matching wildcard D:\\*.txt refused: %v", err)
	}
}

func TestRemoteGuard_ReadOnlySettingLinkAndRelativeAndWildcardParent(t *testing.T) {
	host := remoteHost{
		Name:     "Desk2",
		SSH:      "desk2",
		ReadOnly: []string{`D:\ProtectedLink`, `E:\Keep\Deep`},
	}
	cfg := &scriptedGuardConfig{
		ExistsMap: map[string]remoteExistsEntry{
			`D:\ProtectedLink`: guardExistsEntry(`D:\ProtectedLink`, "folder", `F:\RealSafe`, true),
			`F:\RealSafe`:      guardExistsEntry(`F:\RealSafe`, "folder", `F:\RealSafe`, true),
			`F:\`:              guardExistsEntry(`F:\`, "folder", `F:\`, true),
			`E:\Keep\Deep`:     guardExistsEntry(`E:\Keep\Deep`, "folder", `E:\Keep\Deep`, true),
			`E:\Keep`:          guardExistsEntry(`E:\Keep`, "folder", `E:\Keep`, true),
			`E:\`:              guardExistsEntry(`E:\`, "folder", `E:\`, true),
			`.`:                guardExistsEntry(`.`, "folder", `F:\RealSafe`, true),
			`sub`:              guardExistsEntry(`sub`, "folder", `F:\RealSafe\sub`, true),
		},
	}
	pool, _, callLog := newGuardTestPool(t, host, "scripted", "", cfg, false)
	ctx := context.Background()

	// Target hits real destination behind symlinked readOnly setting.
	err := guardRemoteWriteTargets(ctx, host, pool, "write_text", `F:\RealSafe\new.txt`)
	assertReadOnlyRefused(t, err, `D:\ProtectedLink`, host.Name)

	// Deleting F:\ contains real destination of D:\ProtectedLink.
	err = guardRemoteWildcardTargets(ctx, host, pool, "delete", true, `F:\`)
	assertReadOnlyRefused(t, err, `D:\ProtectedLink`, host.Name)

	// Relative path resolves via remote CWD ancestor (.).
	err = guardRemoteWriteTargets(ctx, host, pool, "write_text", `sub\new.txt`)
	assertReadOnlyRefused(t, err, `D:\ProtectedLink`, host.Name)

	// Delete wildcard matching ancestor E:\Keep refuses; replace_text wildcard on E:\K* does not target E:\Keep\Deep itself.
	if err := guardRemoteWildcardTargets(ctx, host, pool, "delete", true, `E:\K*`); err == nil {
		t.Fatal("expected delete E:\\K* to refuse ancestor of E:\\Keep\\Deep")
	} else {
		assertReadOnlyRefused(t, err, `E:\Keep\Deep`, host.Name)
	}
	if err := guardRemoteWildcardTargets(ctx, host, pool, "replace_text", false, `E:\K*`); err != nil {
		t.Fatalf("expected replace_text E:\\K* not to hit E:\\Keep\\Deep directly, got %v", err)
	}

	// Verify each guard call issued at most one batched exists call
	// (delete E:\K* refused lexically before any remote call).
	calls := readGuardCalls(t, callLog)
	if len(calls) != 4 {
		t.Fatalf("expected 4 batched exists calls (delete E:\\K* refused lexically), got %d", len(calls))
	}
	for i, c := range calls {
		if c.Tool != "exists" {
			t.Fatalf("call[%d].Tool = %q, want exists", i, c.Tool)
		}
		var args struct {
			Resolve bool `json:"resolve"`
		}
		if err := json.Unmarshal(c.Arguments, &args); err != nil || !args.Resolve {
			t.Fatalf("call[%d] did not set resolve=true: %s", i, string(c.Arguments))
		}
	}
}

func TestRemoteGuard_FailClosedCases(t *testing.T) {
	host := remoteHost{Name: "StrictHost", SSH: "strict", ReadOnly: []string{`D:\Backups`}}
	ctx := context.Background()

	t.Run("missing_exists_tool", func(t *testing.T) {
		pool, _, _ := newGuardTestPool(t, host, "scripted", "", &scriptedGuardConfig{EmptyTools: true}, false)
		err := guardRemoteWriteTargets(ctx, host, pool, "write_text", `C:\tmp\a.txt`)
		assertFailClosed(t, err, host.Name)
	})
	t.Run("exists_returns_error", func(t *testing.T) {
		pool, _, _ := newGuardTestPool(t, host, "scripted", "", &scriptedGuardConfig{ExistsExitCode: 2, ExistsIsError: true, ExistsMessage: "boom"}, false)
		err := guardRemoteWriteTargets(ctx, host, pool, "write_text", `C:\tmp\a.txt`)
		assertFailClosed(t, err, host.Name)
	})
	t.Run("exists_returns_unknown", func(t *testing.T) {
		cfg := &scriptedGuardConfig{
			ExistsMap: map[string]remoteExistsEntry{
				`C:\tmp\a.txt`: {Path: `C:\tmp\a.txt`, Exists: nil, Kind: "unknown", Reason: "access denied"},
			},
		}
		pool, _, _ := newGuardTestPool(t, host, "scripted", "", cfg, false)
		err := guardRemoteWriteTargets(ctx, host, pool, "write_text", `C:\tmp\a.txt`)
		assertFailClosed(t, err, host.Name)
	})
	t.Run("dangling_link_target", func(t *testing.T) {
		cfg := &scriptedGuardConfig{
			ExistsMap: map[string]remoteExistsEntry{
				`C:\dangling`: guardExistsEntry(`C:\dangling`, "link", "", true),
			},
		}
		pool, _, _ := newGuardTestPool(t, host, "scripted", "", cfg, false)
		err := guardRemoteWriteTargets(ctx, host, pool, "write_text", `C:\dangling\sub\file.txt`)
		assertFailClosed(t, err, host.Name)
	})
	t.Run("missing_final_path", func(t *testing.T) {
		cfg := &scriptedGuardConfig{
			ExistsMap: map[string]remoteExistsEntry{
				`C:\tmp\a.txt`: guardExistsEntry(`C:\tmp\a.txt`, "file", "", true),
			},
		}
		pool, _, _ := newGuardTestPool(t, host, "scripted", "", cfg, false)
		err := guardRemoteWriteTargets(ctx, host, pool, "write_text", `C:\tmp\a.txt`)
		assertFailClosed(t, err, host.Name)
	})
	t.Run("nil_pool", func(t *testing.T) {
		err := guardRemoteWriteTargets(ctx, host, nil, "write_text", `C:\tmp\a.txt`)
		assertFailClosed(t, err, host.Name)
	})
	t.Run("content_fallback_without_answer_once", func(t *testing.T) {
		no := false
		yes := true
		body, _ := json.Marshal(map[string]interface{}{
			"exitCode": 0,
			"data": map[string]interface{}{
				"paths": []remoteExistsEntry{
					{Path: `D:\Backups`, Exists: &yes, Kind: "folder", Final: `D:\Backups`},
					{Path: `D:\`, Exists: &yes, Kind: "folder", Final: `D:\`},
					{Path: `C:\tmp\a.txt`, Exists: &no, Kind: "none"},
					{Path: `C:\tmp`, Exists: &yes, Kind: "folder", Final: `C:\tmp`},
					{Path: `C:\`, Exists: &yes, Kind: "folder", Final: `C:\`},
				},
			},
		})
		cfg := &scriptedGuardConfig{ExistsContent: string(body)}
		pool, _, _ := newGuardTestPool(t, host, "scripted", "", cfg, true)
		if err := guardRemoteWriteTargets(ctx, host, pool, "write_text", `C:\tmp\a.txt`); err != nil {
			t.Fatalf("expected content fallback to allow safe write, got %v", err)
		}
	})
}

func TestRemoteGuard_RealLocalPathsJunctionSymlinkAndShortName(t *testing.T) {
	base := t.TempDir()
	roDir := filepath.Join(base, "BackupsFolderLongName")
	safeDir := filepath.Join(base, "SafeWork")
	if err := os.MkdirAll(roDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(safeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	existing := filepath.Join(roDir, "keep.txt")
	if err := os.WriteFile(existing, []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}

	host := remoteHost{Name: "LocalReal", SSH: "local-real", ReadOnly: []string{roDir}}
	pool, _, _ := newGuardTestPool(t, host, "real_exists", roDir, nil, false)
	ctx := context.Background()

	// Real junction pointing to readOnly folder.
	junc := filepath.Join(base, "ro-junction")
	cmd := exec.Command("cmd", "/c", "mklink", "/J", junc, roDir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("mklink /J failed: %v (%s)", err, string(out))
	}
	t.Cleanup(func() { _ = os.Remove(junc) })

	// Existing file through junction, missing leaf under junction, wildcard under junction.
	assertReadOnlyRefused(t, guardRemoteWriteTargets(ctx, host, pool, "write_text", filepath.Join(junc, "keep.txt")), roDir, host.Name)
	assertReadOnlyRefused(t, guardRemoteWriteTargets(ctx, host, pool, "write_text", filepath.Join(junc, "nested", "new.txt")), roDir, host.Name)
	assertReadOnlyRefused(t, guardRemoteWildcardTargets(ctx, host, pool, "replace_text", false, filepath.Join(junc, "*.txt")), roDir, host.Name)

	// Junction pointing to parent of readOnly (placed in safeDir so it is not inside itself).
	parentJunc := filepath.Join(safeDir, "parent-junction")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", parentJunc, base).CombinedOutput(); err != nil {
		t.Fatalf("mklink /J parent failed: %v (%s)", err, string(out))
	}
	t.Cleanup(func() { _ = os.Remove(parentJunc) })
	assertReadOnlyRefused(t, guardRemoteWildcardTargets(ctx, host, pool, "delete", true, parentJunc), roDir, host.Name)

	// Relative path inside child CWD (= roDir).
	assertReadOnlyRefused(t, guardRemoteWriteTargets(ctx, host, pool, "write_text", `new-relative.txt`), roDir, host.Name)

	// Safe target outside readOnly passes.
	safeFile := filepath.Join(safeDir, "allowed.txt")
	if err := guardRemoteWriteTargets(ctx, host, pool, "write_text", safeFile); err != nil {
		t.Fatalf("safe write refused: %v", err)
	}

	// Real copy source inside readOnly -> safe dest passes; move source inside readOnly refuses.
	if err := guardRemoteCopyMove(ctx, host, pool, "copy", []string{existing}, safeDir, "", false); err != nil {
		t.Fatalf("real copy from readOnly refused: %v", err)
	}
	assertReadOnlyRefused(t, guardRemoteCopyMove(ctx, host, pool, "move", []string{existing}, safeDir, "", true), roDir, host.Name)

	// Real symlink (skipped when unprivileged).
	sym := filepath.Join(safeDir, "ro-symlink")
	t.Run("symlink", func(t *testing.T) {
		if err := os.Symlink(roDir, sym); err != nil {
			t.Skipf("symlink creation unavailable: %v", err)
		}
		t.Cleanup(func() { _ = os.Remove(sym) })
		assertReadOnlyRefused(t, guardRemoteWriteTargets(ctx, host, pool, "write_text", filepath.Join(sym, "missing.txt")), roDir, host.Name)
	})

	// Real 8.3 short name (skipped when 8.3 generation is disabled on the volume).
	t.Run("short_83_name", func(t *testing.T) {
		ptr, err := windows.UTF16PtrFromString(roDir)
		if err != nil {
			t.Fatal(err)
		}
		buf := make([]uint16, windows.MAX_PATH)
		n, err := windows.GetShortPathName(ptr, &buf[0], uint32(len(buf)))
		if err != nil || n == 0 || int(n) >= len(buf) {
			t.Skipf("8.3 short name unavailable: %v", err)
		}
		shortPath := windows.UTF16ToString(buf[:n])
		if strings.EqualFold(shortPath, roDir) {
			t.Skip("volume has 8.3 short names disabled")
		}
		assertReadOnlyRefused(t, guardRemoteWriteTargets(ctx, host, pool, "write_text", filepath.Join(shortPath, "keep.txt")), roDir, host.Name)
		assertReadOnlyRefused(t, guardRemoteWriteTargets(ctx, host, pool, "write_text", filepath.Join(shortPath, "sub", "new.txt")), roDir, host.Name)
	})
}

func TestRemoteGuard_RunUndoDryRunAffectedPaths(t *testing.T) {
	// Isolate state dir so loadUndoRun for child runs resolves under t.TempDir().
	stateDir := t.TempDir()
	t.Setenv(statedir.EnvOverride, stateDir)

	// Save and restore currentRun.
	currentRun.mu.Lock()
	savedNumbers := currentRun.numbers
	savedData := currentRun.data
	currentRun.numbers = make(map[string]interface{})
	currentRun.data = make(map[string]interface{})
	currentRun.mu.Unlock()
	t.Cleanup(func() {
		currentRun.mu.Lock()
		currentRun.numbers = savedNumbers
		currentRun.data = savedData
		currentRun.mu.Unlock()
	})

	childDir := filepath.Join(stateDir, "undo")
	if err := os.MkdirAll(childDir, 0o700); err != nil {
		t.Fatal(err)
	}
	childPath := undoRunLogPath(childDir, 77)
	childLines := []undoJournalLine{
		{Kind: undoJournalHeader, RunID: 77, Operation: "delete", Undoable: true, Storage: "recycle-bin"},
		{Kind: undoJournalEntry, Seq: 1, Op: undoOpDelete, Phase: undoPhaseDone, Src: `D:\Child\restored.txt`},
		// Cycle back to parent run 99 must not loop.
		{Kind: undoJournalEntry, Seq: 2, Op: undoOpChildRun, Phase: undoPhaseDone, ChildRunID: 99},
	}
	var raw strings.Builder
	for _, ln := range childLines {
		b, _ := json.Marshal(ln)
		raw.Write(b)
		raw.WriteByte('\n')
	}
	if err := os.WriteFile(childPath, []byte(raw.String()), 0o600); err != nil {
		t.Fatal(err)
	}

	st := &undoRunState{
		Header: undoRunHeader{RunID: 99, Operation: "batch", Undoable: true},
		Entries: []*undoEntryState{
			{Seq: 1, Op: undoOpDelete, Phase: undoPhaseDone, Src: `D:\A\one.txt`},
			{Seq: 2, Op: undoOpMove, Phase: undoPhaseDone, Src: `D:\A\one.txt`, Dst: `D:\B\two.txt`},
			{Seq: 3, Op: undoOpCreate, Phase: undoPhaseDone, Dst: `D:\C\three.txt`, PartialPath: `D:\C\three.txt.part`},
			{Seq: 4, Op: undoOpDelete, Phase: undoPhaseAborted, Src: `D:\Skip\aborted.txt`},
			{Seq: 5, Op: undoOpDelete, Phase: undoPhaseIntent, Src: `D:\Skip\intent.txt`},
			{Seq: 6, Op: undoOpDelete, Phase: undoPhaseDone, UndoStatus: "restored", Src: `D:\Skip\done.txt`},
			{Seq: 7, Op: undoOpDeleteTask, Phase: undoPhaseDone, Src: `\AdminJob`},
			{Seq: 8, Op: undoOpChildRun, Phase: undoPhaseDone, ChildRunID: 77},
			{Seq: 9, Op: undoOpRemoveDir, Phase: undoPhaseDone, Src: `D:\RemovedDir`},
			{Seq: 10, Op: undoOpSetMeta, Phase: undoPhaseDone, Dst: `D:\Meta\file.txt`},
			{Seq: 11, Op: undoOpUnblock, Phase: undoPhaseDone, Dst: `D:\Unblock\file.txt`},
			{Seq: 12, Op: undoOpCreateDir, Phase: undoPhaseDone, Dst: `D:\NewDir`},
			{Seq: 13, Op: undoOpCreateLink, Phase: undoPhaseDone, Dst: `D:\NewLink`, Src: `D:\LinkTarget`},
			{Seq: 14, Op: undoOpDeleteLink, Phase: undoPhaseDone, Src: `D:\OldLink`, Dst: `D:\OldTarget`},
			{Seq: 15, Op: undoOpMoveCross, Phase: undoPhaseDone, Src: `D:\CrossSrc`, Dst: `D:\CrossDst`, PartialPath: `D:\CrossDst.part`},
			{Seq: 16, Op: undoOpDeleteDir, Phase: undoPhaseDone, Src: `D:\DeletedDir`},
		},
	}
	if err := runUndoDryRun(99, st); err != nil {
		t.Fatalf("runUndoDryRun error = %v", err)
	}
	got, ok := currentRun.data["affectedPaths"].([]string)
	if !ok {
		t.Fatalf("data.affectedPaths missing or wrong type: %T", currentRun.data["affectedPaths"])
	}
	want := []string{
		`D:\DeletedDir`,
		`D:\CrossSrc`,
		`D:\CrossDst`,
		`D:\CrossDst.part`,
		`D:\OldLink`,
		`D:\NewLink`,
		`D:\NewDir`,
		`D:\Unblock\file.txt`,
		`D:\Meta\file.txt`,
		`D:\RemovedDir`,
		`D:\Child\restored.txt`,
		`D:\C\three.txt`,
		`D:\C\three.txt.part`,
		`D:\A\one.txt`,
		`D:\B\two.txt`,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("affectedPaths = %#v, want %#v", got, want)
	}

	// Empty run emits non-nil []string{} so JSON encodes [] rather than null.
	empty := collectUndoAffectedPaths(&undoRunState{Header: undoRunHeader{RunID: 1}}, map[int64]bool{})
	b, _ := json.Marshal(empty)
	if string(b) != "[]" {
		t.Fatalf("empty affectedPaths encoded as %s, want []", string(b))
	}
}

func TestRemoteGuard_UndoRestore(t *testing.T) {
	host := remoteHost{Name: "UndoBox", SSH: "undo-box", ReadOnly: []string{`D:\Backups`}}
	ctx := context.Background()

	t.Run("omitted_affected_paths_fails_closed", func(t *testing.T) {
		pool, _, _ := newGuardTestPool(t, host, "scripted", "", &scriptedGuardConfig{
			UndoData: map[string]interface{}{"dryRun": true, "runId": 5},
		}, false)
		err := guardRemoteUndoRestore(ctx, host, pool, 5)
		assertFailClosed(t, err, host.Name)
	})
	t.Run("null_affected_paths_fails_closed", func(t *testing.T) {
		pool, _, _ := newGuardTestPool(t, host, "scripted", "", &scriptedGuardConfig{
			UndoData: map[string]interface{}{"dryRun": true, "affectedPaths": nil},
		}, false)
		err := guardRemoteUndoRestore(ctx, host, pool, 5)
		assertFailClosed(t, err, host.Name)
	})
	t.Run("empty_affected_paths_allowed", func(t *testing.T) {
		pool, _, _ := newGuardTestPool(t, host, "scripted", "", &scriptedGuardConfig{
			UndoData: map[string]interface{}{"dryRun": true, "affectedPaths": []string{}},
		}, false)
		if err := guardRemoteUndoRestore(ctx, host, pool, 5); err != nil {
			t.Fatalf("empty affectedPaths refused: %v", err)
		}
	})
	t.Run("touching_readonly_refused", func(t *testing.T) {
		pool, _, _ := newGuardTestPool(t, host, "scripted", "", &scriptedGuardConfig{
			UndoData: map[string]interface{}{"dryRun": true, "affectedPaths": []string{`D:\Safe\a.txt`, `D:\Backups\b.txt`}},
		}, false)
		err := guardRemoteUndoRestore(ctx, host, pool, 5)
		assertReadOnlyRefused(t, err, `D:\Backups`, host.Name)
	})
	t.Run("containing_readonly_refused", func(t *testing.T) {
		pool, _, _ := newGuardTestPool(t, host, "scripted", "", &scriptedGuardConfig{
			UndoData: map[string]interface{}{"dryRun": true, "affectedPaths": []string{`D:\`}},
		}, false)
		err := guardRemoteUndoRestore(ctx, host, pool, 5)
		assertReadOnlyRefused(t, err, `D:\Backups`, host.Name)
	})
	t.Run("safe_affected_paths_allowed", func(t *testing.T) {
		pool, _, callLog := newGuardTestPool(t, host, "scripted", "", &scriptedGuardConfig{
			UndoData: map[string]interface{}{"dryRun": true, "affectedPaths": []string{`D:\Safe\a.txt`}},
			ExistsMap: map[string]remoteExistsEntry{
				`D:\Backups`:    guardExistsEntry(`D:\Backups`, "folder", `D:\Backups`, true),
				`D:\`:           guardExistsEntry(`D:\`, "folder", `D:\`, true),
				`D:\Safe\a.txt`: guardExistsEntry(`D:\Safe\a.txt`, "file", `D:\Safe\a.txt`, true),
				`D:\Safe`:       guardExistsEntry(`D:\Safe`, "folder", `D:\Safe`, true),
			},
		}, false)
		if err := guardRemoteUndoRestore(ctx, host, pool, 5); err != nil {
			t.Fatalf("safe undo restore refused: %v", err)
		}
		calls := readGuardCalls(t, callLog)
		if len(calls) != 2 || calls[0].Tool != "undo" || calls[1].Tool != "exists" {
			t.Fatalf("unexpected calls: %+v", calls)
		}
		if !strings.Contains(string(calls[0].Arguments), `"dry-run":true`) || !strings.Contains(string(calls[0].Arguments), `"run-id":5`) {
			t.Fatalf("undo call args = %s, want run-id:5 and dry-run:true", string(calls[0].Arguments))
		}
	})
}

func TestRemoteGuard_LexicalCanonicalization(t *testing.T) {
	cases := []struct {
		in   string
		wild bool
		want string
	}{
		{`d:/work/../backups/`, false, `D:\backups`},
		{`\\?\D:\Backups\a.txt`, false, `D:\Backups\a.txt`},
		{`\\.\D:\Backups\`, false, `D:\Backups`},
		{`\\?\UNC\srv\share\sub\..\Backups\`, false, `\\srv\share\Backups`},
		{`//srv//share///Backups//`, false, `\\srv\share\Backups`},
		{`D:\`, false, `D:\`},
		{`D:\Backups.\a.txt:stream`, false, `D:\Backups\a.txt`},
		{`D:\a\..\*`, true, `D:\*`},
	}
	for _, tc := range cases {
		p := parseRemoteLexicalPath(tc.in, tc.wild)
		if p.kind == remotePathInvalid {
			t.Fatalf("parseRemoteLexicalPath(%q) invalid: %v", tc.in, p.err)
		}
		if got := p.canonicalWithWild(); got != tc.want {
			t.Fatalf("parseRemoteLexicalPath(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	// Wildcard segment matching: case-insensitive, literal '[', and 8.3 tilde aliases.
	if !matchRemoteWildcardSegment("BACK*", "Backups") {
		t.Fatal("BACK* should match Backups")
	}
	if !matchRemoteWildcardSegment("BACKU~1*", "BackupsFolderLongName") {
		t.Fatal("BACKU~1* should conservatively match BackupsFolderLongName")
	}
	if matchRemoteWildcardSegment("TMP~1*", "BackupsFolderLongName") {
		t.Fatal("TMP~1* should not match BackupsFolderLongName")
	}
	if !matchRemoteWildcardSegment("[a]*.txt", "[a]b.txt") {
		t.Fatal("literal '[' wildcard should match '[a]b.txt'")
	}
	if got := remoteWindowsBase(`C:\Src\Backups\`); got != "Backups" {
		t.Fatalf("remoteWindowsBase trailing slash = %q, want Backups", got)
	}
}

func TestRemoteGuard_CopyMoveFolderMergeIntoNestedReadOnly(t *testing.T) {
	host := remoteHost{
		Name:     "MergeBox",
		SSH:      "merge-box",
		ReadOnly: []string{`D:\Target\Sub\Vault`},
	}
	cfg := &scriptedGuardConfig{
		ExistsMap: map[string]remoteExistsEntry{
			`D:\Target\Sub\Vault`: guardExistsEntry(`D:\Target\Sub\Vault`, "folder", `D:\Target\Sub\Vault`, true),
			`D:\Target\Sub`:       guardExistsEntry(`D:\Target\Sub`, "folder", `D:\Target\Sub`, true),
			`D:\Target`:           guardExistsEntry(`D:\Target`, "folder", `D:\Target`, true),
			`D:\`:                 guardExistsEntry(`D:\`, "folder", `D:\`, true),
			`C:\Src\ok.txt`:       guardExistsEntry(`C:\Src\ok.txt`, "file", `C:\Src\ok.txt`, true),
			`C:\Src`:              guardExistsEntry(`C:\Src`, "folder", `C:\Src`, true),
			`C:\`:                 guardExistsEntry(`C:\`, "folder", `C:\`, true),
		},
	}
	pool, _, _ := newGuardTestPool(t, host, "scripted", "", cfg, false)
	ctx := context.Background()

	// Folder-merge copy/move where destination + basename(src) is a strict ancestor of readOnly must refuse.
	assertReadOnlyRefused(t, guardRemoteCopyMove(ctx, host, pool, "copy", []string{`C:\Src\Sub`}, `D:\Target`, "", false), `D:\Target\Sub\Vault`, host.Name)
	assertReadOnlyRefused(t, guardRemoteCopyMove(ctx, host, pool, "move", []string{`C:\Src\Sub`}, `D:\Target`, "", true), `D:\Target\Sub\Vault`, host.Name)
	assertReadOnlyRefused(t, guardRemoteCopyMove(ctx, host, pool, "copy", []string{`C:\Src\Sub`}, "", `D:\Target\Sub`, false), `D:\Target\Sub\Vault`, host.Name)

	// Copying a plain file into a parent folder of readOnly (non-colliding basename) and non-matching wildcard remain allowed.
	if err := guardRemoteCopyMove(ctx, host, pool, "copy", []string{`C:\Src\ok.txt`}, `D:\Target\Sub`, "", false); err != nil {
		t.Fatalf("safe copy into parent of nested readOnly refused: %v", err)
	}
	if err := guardRemoteCopyMove(ctx, host, pool, "copy", []string{`C:\Src\*.txt`}, `D:\Target`, "", false); err != nil {
		t.Fatalf("safe wildcard copy *.txt into D:\\Target refused: %v", err)
	}
}

func TestRemoteGuard_BareDriveAndNotReadyDriveRoot(t *testing.T) {
	ctx := context.Background()

	t.Run("bare_drive_parse_unchanged_for_targets", func(t *testing.T) {
		if p := parseRemoteLexicalPath("D:", false); p.kind != remotePathDriveRel {
			t.Fatalf("parseRemoteLexicalPath(\"D:\") kind = %v, want remotePathDriveRel", p.kind)
		}
		if got := normalizeRemoteReadOnlyEntry("D:"); got != `D:\` {
			t.Fatalf("normalizeRemoteReadOnlyEntry(\"D:\") = %q, want D:\\", got)
		}
		if got := normalizeRemoteReadOnlyEntry(" e: "); got != `e:\` {
			t.Fatalf("normalizeRemoteReadOnlyEntry(\" e: \") = %q, want e:\\", got)
		}
		if got := normalizeRemoteReadOnlyEntry("D:sub"); got != "D:sub" {
			t.Fatalf("normalizeRemoteReadOnlyEntry(\"D:sub\") = %q, want unchanged", got)
		}
	})

	t.Run("absent_bare_drive_allows_other_drive_and_refuses_self", func(t *testing.T) {
		host := remoteHost{
			Name:     "HW11",
			SSH:      "hw11",
			ReadOnly: []string{"D:", " e: "},
		}
		cfg := &scriptedGuardConfig{
			ExistsMap: map[string]remoteExistsEntry{
				`C:\`:                           guardExistsEntry(`C:\`, "folder", `C:\`, true),
				`C:\SzaStage`:                   guardExistsEntry(`C:\SzaStage`, "folder", `C:\SzaStage`, true),
				`C:\SzaStage\canonr-1343-proof`: guardExistsEntry(`C:\SzaStage\canonr-1343-proof`, "folder", `C:\SzaStage\canonr-1343-proof`, true),
				`C:\link-to-d\proof.txt`:        guardExistsEntry(`C:\link-to-d\proof.txt`, "file", `D:\proof.txt`, true),
				`C:\link-to-d`:                  guardExistsEntry(`C:\link-to-d`, "folder", `D:\`, true),
			},
		}
		pool, _, callLog := newGuardTestPool(t, host, "scripted", "", cfg, false)

		if err := guardRemoteWriteTargets(ctx, host, pool, "write-text", `C:\SzaStage\canonr-1343-proof\a.txt`); err != nil {
			t.Fatalf("absent bare readOnly drives blocked writable C: drive: %v", err)
		}
		calls := readGuardCalls(t, callLog)
		if len(calls) != 1 {
			t.Fatalf("expected 1 batched exists call, got %d", len(calls))
		}
		var args struct {
			Paths []string `json:"paths"`
		}
		if err := json.Unmarshal(calls[0].Arguments, &args); err != nil {
			t.Fatalf("bad exists args: %v", err)
		}
		hasD, hasE := false, false
		for _, p := range args.Paths {
			if p == "D:" || strings.EqualFold(p, "e:") {
				t.Fatalf("exists probe sent bare drive-relative %q instead of drive root: %v", p, args.Paths)
			}
			if p == `D:\` {
				hasD = true
			}
			if p == `E:\` {
				hasE = true
			}
		}
		if !hasD || !hasE {
			t.Fatalf("exists probe missing normalized drive roots D:\\ or E:\\: %v", args.Paths)
		}

		assertReadOnlyRefused(t, guardRemoteWriteTargets(ctx, host, pool, "write-text", `D:\file.txt`), "D:", host.Name)
		assertReadOnlyRefused(t, guardRemoteWriteTargets(ctx, host, pool, "write-text", `d:/sub/file.txt`), "D:", host.Name)
		assertReadOnlyRefused(t, guardRemoteWildcardTargets(ctx, host, pool, "delete", true, `E:\`), " e: ", host.Name)
		assertReadOnlyRefused(t, guardRemoteWildcardTargets(ctx, host, pool, "delete", true, `E:\*`), " e: ", host.Name)
		assertReadOnlyRefused(t, guardRemoteWriteTargets(ctx, host, pool, "write-text", `C:\link-to-d\proof.txt`), "D:", host.Name)
	})

	t.Run("not_ready_readonly_drive_root_allows_other_drive_and_refuses_self", func(t *testing.T) {
		host := remoteHost{
			Name:     "SZAMEDIA",
			SSH:      "szamedia",
			ReadOnly: []string{"G:", "I:", "J:"},
		}
		cfg := &scriptedGuardConfig{
			ExistsExitCode: 11,
			ExistsIsError:  true,
			ExistsMessage:  "exists incomplete: Windows would not tell about 1 path(s)",
			ExistsMap: map[string]remoteExistsEntry{
				`G:\`:                      guardExistsEntry(`G:\`, "folder", `G:\`, true),
				`I:\`:                      {Path: `I:\`, Exists: nil, Kind: "unknown", Reason: `CreateFile I:\: The device is not ready.`},
				`J:\`:                      guardExistsEntry(`J:\`, "folder", `J:\`, true),
				`D:\`:                      guardExistsEntry(`D:\`, "folder", `D:\`, true),
				`D:\ExchangeLab`:           guardExistsEntry(`D:\ExchangeLab`, "folder", `D:\ExchangeLab`, true),
				`D:\ExchangeLab\proof.txt`: guardExistsEntry(`D:\ExchangeLab\proof.txt`, "file", `D:\ExchangeLab\proof.txt`, true),
				`D:\link-to-i\proof.txt`:   guardExistsEntry(`D:\link-to-i\proof.txt`, "file", `I:\proof.txt`, true),
			},
		}
		pool, _, _ := newGuardTestPool(t, host, "scripted", "", cfg, false)

		if err := guardRemoteWriteTargets(ctx, host, pool, "write-text", `D:\ExchangeLab\proof.txt`); err != nil {
			t.Fatalf("not-ready readOnly drive root I: blocked unrelated D: write: %v", err)
		}
		assertReadOnlyRefused(t, guardRemoteWriteTargets(ctx, host, pool, "write-text", `I:\foo.txt`), "I:", host.Name)
		assertReadOnlyRefused(t, guardRemoteWildcardTargets(ctx, host, pool, "delete", true, `I:\`), "I:", host.Name)
		assertReadOnlyRefused(t, guardRemoteWildcardTargets(ctx, host, pool, "delete", true, `I:\*`), "I:", host.Name)
		assertReadOnlyRefused(t, guardRemoteWriteTargets(ctx, host, pool, "write-text", `D:\link-to-i\proof.txt`), "I:", host.Name)
	})

	t.Run("not_ready_drive_root_fail_closed_regressions", func(t *testing.T) {
		yes := true
		cases := []struct {
			name     string
			readOnly []string
			target   string
			cfg      scriptedGuardConfig
		}{
			{
				name:     "unreadable_target_still_fails_closed",
				readOnly: []string{"I:"},
				target:   `D:\ExchangeLab\proof.txt`,
				cfg: scriptedGuardConfig{
					ExistsExitCode: 11,
					ExistsIsError:  true,
					ExistsMessage:  "exists incomplete: Windows would not tell about 2 path(s)",
					ExistsMap: map[string]remoteExistsEntry{
						`I:\`:                      {Path: `I:\`, Exists: nil, Kind: "unknown", Reason: `CreateFile I:\: The device is not ready.`},
						`D:\ExchangeLab\proof.txt`: {Path: `D:\ExchangeLab\proof.txt`, Exists: nil, Kind: "unknown", Reason: `CreateFile D:\ExchangeLab\proof.txt: The device is not ready.`},
					},
				},
			},
			{
				name:     "access_denied_drive_root_in_mixed_exit11_fails_closed",
				readOnly: []string{"I:", "K:"},
				target:   `D:\ExchangeLab\proof.txt`,
				cfg: scriptedGuardConfig{
					ExistsExitCode: 11,
					ExistsIsError:  true,
					ExistsMessage:  "exists incomplete: Windows would not tell about 2 path(s)",
					ExistsMap: map[string]remoteExistsEntry{
						`I:\`:                      {Path: `I:\`, Exists: nil, Kind: "unknown", Reason: `CreateFile I:\: The device is not ready.`},
						`K:\`:                      {Path: `K:\`, Exists: nil, Kind: "unknown", Reason: `CreateFile K:\: Access is denied.`},
						`D:\`:                      guardExistsEntry(`D:\`, "folder", `D:\`, true),
						`D:\ExchangeLab`:           guardExistsEntry(`D:\ExchangeLab`, "folder", `D:\ExchangeLab`, true),
						`D:\ExchangeLab\proof.txt`: guardExistsEntry(`D:\ExchangeLab\proof.txt`, "file", `D:\ExchangeLab\proof.txt`, true),
					},
				},
			},
			{
				name:     "non_root_readonly_unknown_fails_closed",
				readOnly: []string{`I:\Backups`},
				target:   `D:\ExchangeLab\proof.txt`,
				cfg: scriptedGuardConfig{
					ExistsExitCode: 11,
					ExistsIsError:  true,
					ExistsMessage:  "exists incomplete: Windows would not tell about 2 path(s)",
					ExistsMap: map[string]remoteExistsEntry{
						`I:\Backups`:               {Path: `I:\Backups`, Exists: nil, Kind: "unknown", Reason: `CreateFile I:\Backups: The device is not ready.`},
						`I:\`:                      {Path: `I:\`, Exists: nil, Kind: "unknown", Reason: `CreateFile I:\: The device is not ready.`},
						`D:\`:                      guardExistsEntry(`D:\`, "folder", `D:\`, true),
						`D:\ExchangeLab`:           guardExistsEntry(`D:\ExchangeLab`, "folder", `D:\ExchangeLab`, true),
						`D:\ExchangeLab\proof.txt`: guardExistsEntry(`D:\ExchangeLab\proof.txt`, "file", `D:\ExchangeLab\proof.txt`, true),
					},
				},
			},
			{
				name:     "existing_drive_root_without_finalpath_fails_closed",
				readOnly: []string{"I:"},
				target:   `D:\ExchangeLab\proof.txt`,
				cfg: scriptedGuardConfig{
					ExistsExitCode: 11,
					ExistsIsError:  true,
					ExistsMessage:  "exists incomplete: Windows would not tell about 1 path(s)",
					ExistsMap: map[string]remoteExistsEntry{
						`I:\`:                      {Path: `I:\`, Exists: &yes, Kind: "folder", Final: "", Reason: "the real path cannot be read: failed"},
						`D:\`:                      guardExistsEntry(`D:\`, "folder", `D:\`, true),
						`D:\ExchangeLab`:           guardExistsEntry(`D:\ExchangeLab`, "folder", `D:\ExchangeLab`, true),
						`D:\ExchangeLab\proof.txt`: guardExistsEntry(`D:\ExchangeLab\proof.txt`, "file", `D:\ExchangeLab\proof.txt`, true),
					},
				},
			},
			{
				name:     "exit11_without_incomplete_prefix_fails_closed",
				readOnly: []string{"I:"},
				target:   `D:\ExchangeLab\proof.txt`,
				cfg: scriptedGuardConfig{
					ExistsExitCode: 11,
					ExistsIsError:  true,
					ExistsMessage:  "target missing",
					ExistsMap: map[string]remoteExistsEntry{
						`I:\`: {Path: `I:\`, Exists: nil, Kind: "unknown", Reason: `CreateFile I:\: The device is not ready.`},
					},
				},
			},
			{
				name:     "exit12_fails_closed",
				readOnly: []string{"I:"},
				target:   `D:\ExchangeLab\proof.txt`,
				cfg: scriptedGuardConfig{
					ExistsExitCode: 12,
					ExistsIsError:  true,
					ExistsMessage:  "exists incomplete: Windows would not tell about 1 path(s)",
					ExistsMap: map[string]remoteExistsEntry{
						`I:\`: {Path: `I:\`, Exists: nil, Kind: "unknown", Reason: `CreateFile I:\: Access is denied.`},
					},
				},
			},
			{
				name:     "is_error_with_exit0_fails_closed",
				readOnly: []string{"I:"},
				target:   `D:\ExchangeLab\proof.txt`,
				cfg: scriptedGuardConfig{
					ExistsExitCode: 0,
					ExistsIsError:  true,
					ExistsMessage:  "unexpected error",
				},
			},
			{
				name:     "wrong_paths_length_fails_closed",
				readOnly: []string{"I:"},
				target:   `D:\ExchangeLab\proof.txt`,
				cfg: scriptedGuardConfig{
					ExistsExitCode: 11,
					ExistsIsError:  true,
					ExistsRawJSON:  `{"schemaVersion":1,"command":"exists","exitCode":11,"message":"exists incomplete: Windows would not tell about 1 path(s)","data":{"paths":[]}}`,
				},
			},
			{
				name:     "blank_unknown_reason_fails_closed",
				readOnly: []string{"I:"},
				target:   `D:\ExchangeLab\proof.txt`,
				cfg: scriptedGuardConfig{
					ExistsExitCode: 11,
					ExistsIsError:  true,
					ExistsMessage:  "exists incomplete: Windows would not tell about 1 path(s)",
					ExistsMap: map[string]remoteExistsEntry{
						`I:\`:                      {Path: `I:\`, Exists: nil, Kind: "unknown", Reason: ""},
						`D:\`:                      guardExistsEntry(`D:\`, "folder", `D:\`, true),
						`D:\ExchangeLab`:           guardExistsEntry(`D:\ExchangeLab`, "folder", `D:\ExchangeLab`, true),
						`D:\ExchangeLab\proof.txt`: guardExistsEntry(`D:\ExchangeLab\proof.txt`, "file", `D:\ExchangeLab\proof.txt`, true),
					},
				},
			},
			{
				name:     "drive_relative_readonly_subpath_still_fails_closed",
				readOnly: []string{"D:sub"},
				target:   `C:\SzaStage\proof.txt`,
				cfg: scriptedGuardConfig{
					ExistsMap: map[string]remoteExistsEntry{
						`C:\`:                   guardExistsEntry(`C:\`, "folder", `C:\`, true),
						`C:\SzaStage`:           guardExistsEntry(`C:\SzaStage`, "folder", `C:\SzaStage`, true),
						`C:\SzaStage\proof.txt`: guardExistsEntry(`C:\SzaStage\proof.txt`, "file", `C:\SzaStage\proof.txt`, true),
					},
				},
			},
			{
				name:     "bare_drive_relative_target_still_fails_closed",
				readOnly: []string{`C:\Windows`},
				target:   "D:",
				cfg: scriptedGuardConfig{
					ExistsMap: map[string]remoteExistsEntry{
						`C:\`:        guardExistsEntry(`C:\`, "folder", `C:\`, true),
						`C:\Windows`: guardExistsEntry(`C:\Windows`, "folder", `C:\Windows`, true),
					},
				},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				host := remoteHost{Name: "SZAMEDIA", SSH: "szamedia", ReadOnly: tc.readOnly}
				pool, _, _ := newGuardTestPool(t, host, "scripted", "", &tc.cfg, false)
				assertFailClosed(t, guardRemoteWriteTargets(ctx, host, pool, "write-text", tc.target), host.Name)
			})
		}
	})
}
