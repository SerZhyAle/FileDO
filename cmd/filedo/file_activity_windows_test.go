//go:build windows

package main

import (
	"context"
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

	"filedo/servwire"
	"filedo/statedir"

	"golang.org/x/sys/windows"
)

type fakeFileActivityPeer struct {
	session string
	program string
	action  string
	version string
	at      time.Time
}

type fakeFileActivityServer struct {
	mu      sync.Mutex
	now     time.Time
	byPath  map[string][]fakeFileActivityPeer
	history []servwire.FileActivityRequest
}

func newFakeFileActivityServer(start time.Time) *fakeFileActivityServer {
	return &fakeFileActivityServer{
		now:    start,
		byPath: make(map[string][]fakeFileActivityPeer),
	}
}

func (s *fakeFileActivityServer) advance(d time.Duration) {
	s.mu.Lock()
	s.now = s.now.Add(d)
	s.mu.Unlock()
}

func (s *fakeFileActivityServer) resetHistory() {
	s.mu.Lock()
	s.history = nil
	s.mu.Unlock()
}

func (s *fakeFileActivityServer) requests() []servwire.FileActivityRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]servwire.FileActivityRequest, len(s.history))
	copy(out, s.history)
	return out
}

func (s *fakeFileActivityServer) handle(_ context.Context, req *servwire.Request, _ windows.Token) *servwire.Answer {
	if req == nil || req.Op != servwire.OpFileActivity || req.FileActivity == nil {
		return &servwire.Answer{OK: false, Refusal: servwire.RefusalBadRequest}
	}
	fa := req.FileActivity
	s.mu.Lock()
	defer s.mu.Unlock()

	s.history = append(s.history, *fa)
	now := s.now

	for _, ev := range fa.Record {
		norm, ok := fileActivityLocalPath(ev.Path)
		if !ok {
			continue
		}
		key := strings.ToLower(norm)
		recs := s.byPath[key]
		rec := fakeFileActivityPeer{
			session: fa.Session,
			program: fa.Program,
			action:  ev.Action,
			version: ev.Version,
			at:      now,
		}
		updated := false
		for i := range recs {
			if recs[i].session == fa.Session {
				recs[i] = rec
				updated = true
				break
			}
		}
		if !updated {
			recs = append(recs, rec)
		}
		s.byPath[key] = recs
	}

	var files []servwire.FileActivitySnapshot
	for _, rawPath := range fa.Query {
		norm, ok := fileActivityLocalPath(rawPath)
		if !ok {
			continue
		}
		recs := s.byPath[strings.ToLower(norm)]
		var others []servwire.FileActivityPeer
		for _, r := range recs {
			if r.session == fa.Session {
				continue
			}
			ago := int64(now.Sub(r.at) / time.Second)
			if ago < 0 {
				ago = 0
			}
			others = append(others, servwire.FileActivityPeer{
				Session:    r.session,
				Program:    r.program,
				Action:     r.action,
				Version:    r.version,
				At:         r.at,
				AgoSeconds: ago,
			})
		}
		if len(others) == 0 {
			continue
		}
		slices.SortFunc(others, func(a, b servwire.FileActivityPeer) int {
			if c := b.At.Compare(a.At); c != 0 {
				return c
			}
			return strings.Compare(a.Session, b.Session)
		})
		files = append(files, servwire.FileActivitySnapshot{Path: rawPath, Others: others})
	}

	return &servwire.Answer{
		OK:           true,
		AsOf:         now,
		FileActivity: &servwire.FileActivityAnswer{AsOf: now, Files: files},
	}
}

func useFakeFileActivityHook(t *testing.T, fn func(context.Context, servwire.Request) (*servwire.Answer, error), timeout time.Duration) {
	t.Helper()
	savedHook, savedTimeout := askFileActivityService, fileActivityTimeout
	resetFileActivityBackoff()
	t.Cleanup(func() {
		askFileActivityService = savedHook
		fileActivityTimeout = savedTimeout
		resetFileActivityBackoff()
	})
	askFileActivityService = fn
	if timeout > 0 {
		fileActivityTimeout = timeout
	}
}

func setSessionEnv(t *testing.T, hintID, clientName string) {
	t.Helper()
	t.Setenv(fileActivitySessionHintEnv, hintID)
	t.Setenv(agentMCPClientNameEnv, clientName)
	t.Setenv(agentMCPClientVersionEnv, "")
}

func TestFileActivityResolveSession(t *testing.T) {
	hostAncestors := func() ([]agentAncestorProcess, error) {
		return []agentAncestorProcess{
			{PID: 100, Name: "pwsh.exe", StartTicks: 10},
			{PID: 200, Name: "Code.exe", StartTicks: 20},
		}, nil
	}
	emptyAncestors := func() ([]agentAncestorProcess, error) { return nil, nil }

	envOf := func(m map[string]string) func(string) string {
		return func(k string) string { return m[k] }
	}

	// 1. FILEDO_SESSION_HINT_ID wins over FILEDO_AGENT_ID, SZA_AGENT_ID, and host walk.
	sess := resolveFileActivitySessionWith(envOf(map[string]string{
		fileActivitySessionHintEnv: "mcp-session-alpha",
		defaultAgentIDEnv:          "agent-id",
		"SZA_AGENT_ID":             "sza-id",
		agentMCPClientNameEnv:      "claude-code",
	}), 777, hostAncestors)
	if sess.ID != "mcp-session-alpha" || sess.Program != "claude-code" {
		t.Fatalf("hint env priority: got %+v, want {ID:mcp-session-alpha Program:claude-code}", sess)
	}

	// 2. Control characters in FILEDO_SESSION_HINT_ID fall through to FILEDO_AGENT_ID.
	sess = resolveFileActivitySessionWith(envOf(map[string]string{
		fileActivitySessionHintEnv: "bad\nid",
		defaultAgentIDEnv:          "agent-fallback",
		"SZA_AGENT_ID":             "sza-id",
		agentMCPClientNameEnv:      "codex",
	}), 777, hostAncestors)
	if sess.ID != "agent-fallback" || sess.Program != "codex" {
		t.Fatalf("control-char hint fallback: got %+v, want {ID:agent-fallback Program:codex}", sess)
	}

	// 3. SZA_AGENT_ID is used when FILEDO_AGENT_ID is unset.
	sess = resolveFileActivitySessionWith(envOf(map[string]string{
		"SZA_AGENT_ID": "robot-42",
	}), 777, hostAncestors)
	if sess.ID != "robot-42" || sess.Program != "" {
		t.Fatalf("SZA_AGENT_ID fallback: got %+v, want {ID:robot-42 Program:}", sess)
	}

	// 4. Ancestor host walk provides stable ID and slug program.
	sess = resolveFileActivitySessionWith(envOf(map[string]string{}), 777, hostAncestors)
	if sess.ID != "host-code-200-20" || sess.Program != "code" {
		t.Fatalf("host walk: got %+v, want {ID:host-code-200-20 Program:code}", sess)
	}

	// 5. PID fallback when env and host walk yield nothing; "unknown" normalized to "".
	sess = resolveFileActivitySessionWith(envOf(map[string]string{
		agentMCPClientNameEnv: "unknown",
	}), 1234, emptyAncestors)
	if sess.ID != "pid-1234" || sess.Program != "" {
		t.Fatalf("pid fallback: got %+v, want {ID:pid-1234 Program:}", sess)
	}

	// 6. UTF-8 truncation respects servwire bounds.
	longID := strings.Repeat("а", servwire.MaxFileActivitySessionBytes) // 2-byte runes
	longProg := strings.Repeat("б", servwire.MaxFileActivityProgramBytes)
	sess = resolveFileActivitySessionWith(envOf(map[string]string{
		fileActivitySessionHintEnv: longID,
		agentMCPClientNameEnv:      longProg,
	}), 1, emptyAncestors)
	if len(sess.ID) > servwire.MaxFileActivitySessionBytes || len(sess.Program) > servwire.MaxFileActivityProgramBytes {
		t.Fatalf("truncation failed: idLen=%d progLen=%d", len(sess.ID), len(sess.Program))
	}
	if strings.ContainsRune(sess.ID, '\uFFFD') || strings.ContainsRune(sess.Program, '\uFFFD') {
		t.Fatalf("truncation split UTF-8 rune: %+v", sess)
	}
}

func TestFileActivityFormatOtherSessionHint(t *testing.T) {
	base := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	v1 := fileVersionFromBytes([]byte("v1"))
	v2 := fileVersionFromBytes([]byte("v2"))

	if got := formatOtherSessionHint(nil, v1); got != "" {
		t.Fatalf("empty peers: got %q, want empty", got)
	}

	cases := []struct {
		name   string
		peers  []servwire.FileActivityPeer
		actual string
		want   string
	}{
		{
			name: "version-matched write with program",
			peers: []servwire.FileActivityPeer{
				{Session: "a", Program: "codex", Action: servwire.FileActivityActionRead, At: base, AgoSeconds: 5},
				{Session: "b", Program: "claude-code", Action: servwire.FileActivityActionWrite, Version: v2, At: base.Add(-35 * time.Second), AgoSeconds: 40},
			},
			actual: v2,
			want:   "another session (claude-code) wrote this version 40 seconds ago",
		},
		{
			name: "version-matched replace without program",
			peers: []servwire.FileActivityPeer{
				{Session: "b", Program: "unknown", Action: servwire.FileActivityActionReplace, Version: strings.ToUpper(v2), At: base, AgoSeconds: 1},
			},
			actual: v2,
			want:   "another session edited this version 1 second ago",
		},
		{
			name: "delete on missing file",
			peers: []servwire.FileActivityPeer{
				{Session: "b", Program: "codex", Action: servwire.FileActivityActionDelete, At: base, AgoSeconds: 0},
			},
			actual: versionTokenMissing,
			want:   "another session (codex) deleted this file just now",
		},
		{
			name: "move on missing file",
			peers: []servwire.FileActivityPeer{
				{Session: "b", Program: "", Action: servwire.FileActivityActionMove, At: base, AgoSeconds: 180},
			},
			actual: versionTokenMissing,
			want:   "another session moved this file 3 minutes ago",
		},
		{
			name: "external edit avoids false attribution",
			peers: []servwire.FileActivityPeer{
				{Session: "b", Program: "claude-code", Action: servwire.FileActivityActionWrite, Version: v1, At: base, AgoSeconds: 60},
			},
			actual: v2,
			want:   "another session (claude-code) wrote an earlier version 1 minute ago",
		},
		{
			name: "replace mismatch avoids false attribution",
			peers: []servwire.FileActivityPeer{
				{Session: "b", Program: "codex", Action: servwire.FileActivityActionReplace, Version: v1, At: base, AgoSeconds: 3600},
			},
			actual: v2,
			want:   "another session (codex) edited an earlier version 1 hour ago",
		},
		{
			name: "general read fallback",
			peers: []servwire.FileActivityPeer{
				{Session: "b", Program: "codex", Action: servwire.FileActivityActionRead, At: base, AgoSeconds: 12},
			},
			actual: "",
			want:   "another session (codex) read this file 12 seconds ago",
		},
	}

	for _, tc := range cases {
		if got := formatOtherSessionHint(tc.peers, tc.actual); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestFileActivityServiceUnavailableAndOlderBuild(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	setSessionEnv(t, "sess-resilient", "claude-code")

	dir := t.TempDir()
	target := filepath.Join(dir, "doc.txt")
	if err := os.WriteFile(target, []byte("hello world\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(dir, "missing.txt")
	manifest := filepath.Join(dir, "batch.jsonl")
	if err := os.WriteFile(manifest, []byte(fmt.Sprintf(`{"path":%q,"text":"batch v2\n","mode":"replace"}`+"\n", target)), 0o644); err != nil {
		t.Fatal(err)
	}

	modes := []struct {
		name string
		fn   func(context.Context, servwire.Request) (*servwire.Answer, error)
	}{
		{
			name: "service-stopped",
			fn: func(context.Context, servwire.Request) (*servwire.Answer, error) {
				return nil, errors.New("pipe not found")
			},
		},
		{
			name: "older-service-bad-request",
			fn: func(context.Context, servwire.Request) (*servwire.Answer, error) {
				return &servwire.Answer{OK: false, Refusal: servwire.RefusalBadRequest}, errors.New("bad request")
			},
		},
		{
			name: "untrusted-server",
			fn: func(context.Context, servwire.Request) (*servwire.Answer, error) {
				return nil, servwire.ErrUntrustedServer
			},
		},
		{
			name: "timeout",
			fn: func(ctx context.Context, _ servwire.Request) (*servwire.Answer, error) {
				<-ctx.Done()
				return nil, ctx.Err()
			},
		},
	}

	assertNoHints := func(t *testing.T, label string, data map[string]interface{}) {
		t.Helper()
		if _, has := data["otherSessions"]; has {
			t.Errorf("%s unexpectedly contained otherSessions: %+v", label, data)
		}
		if _, has := data["otherSessionHint"]; has {
			t.Errorf("%s unexpectedly contained otherSessionHint: %+v", label, data)
		}
	}

	for _, mode := range modes {
		t.Run(mode.name, func(t *testing.T) {
			useFakeFileActivityHook(t, mode.fn, 20*time.Millisecond)

			if err := os.WriteFile(target, []byte("hello world\n"), 0o644); err != nil {
				t.Fatal(err)
			}

			// read-text regular, compact, missing
			for _, tc := range []struct {
				label string
				args  []string
			}{
				{"read-regular", []string{"read-text", target, "--json", "nohist"}},
				{"read-compact", []string{"read-text", target, "--compact", "--json", "nohist"}},
				{"read-missing", []string{"read-text", missing, "--if-exists", "--json", "nohist"}},
			} {
				ans, raw, code := runJSONDispatch(t, tc.args...)
				if code != 0 || ans.Status != "done" {
					t.Fatalf("%s failed: code=%d raw=%s", tc.label, code, raw)
				}
				assertNoHints(t, tc.label, ans.Data)
			}

			// in-process sessionReadText
			srAns, answered, _ := sessionReadText([]string{target}, "", func() bool { return false })
			if !answered || srAns.ExitCode != 0 {
				t.Fatalf("sessionReadText failed: answered=%v ans=%+v", answered, srAns)
			}
			assertNoHints(t, "sessionReadText", srAns.Data)

			// write-text single
			ans, raw, code := runJSONDispatch(t, "write-text", target, "--text", "v2\n", "--replace", "--json", "nohist")
			if code != 0 || ans.Status != "done" {
				t.Fatalf("write-text failed: code=%d raw=%s", code, raw)
			}
			assertNoHints(t, "write-text", ans.Data)

			// write-text batch
			ans, raw, code = runJSONDispatch(t, "write-text", "--writes-from", manifest, "--json", "nohist")
			if code != 0 || ans.Status != "done" {
				t.Fatalf("write-text batch failed: code=%d raw=%s", code, raw)
			}
			assertNoHints(t, "write-text-batch", ans.Data)

			// write-text stale refusal still refuses on disk with no hints
			staleVer := fileVersionFromBytes([]byte("stale\n"))
			ans, raw, code = runJSONDispatch(t, "write-text", target, "--text", "overwrite\n", "--replace", "--expect-version", staleVer, "--json", "nohist")
			if code != 12 || ans.Reason != reasonSourceChanged {
				t.Fatalf("stale write-text: code=%d reason=%q raw=%s", code, ans.Reason, raw)
			}
			assertNoHints(t, "write-text-stale", ans.Data)

			// replace-text CLI
			ans, raw, code = runJSONDispatch(t, "replace-text", target, "--old", "batch v2", "--new", "replaced v3", "--no-undo", "--json", "nohist")
			if code != 0 || ans.Status != "done" {
				t.Fatalf("replace-text failed: code=%d raw=%s", code, raw)
			}
			assertNoHints(t, "replace-text", ans.Data)

			// in-process sessionReplaceText
			repAns, answered, _ := sessionReplaceText([]string{target, "--old", "replaced v3", "--new", "replaced v4", "--no-undo"}, "", func() bool { return false })
			if !answered || repAns.ExitCode != 0 {
				t.Fatalf("sessionReplaceText failed: answered=%v ans=%+v", answered, repAns)
			}
			assertNoHints(t, "sessionReplaceText", repAns.Data)
		})
	}
}

func TestFileActivityCrossSessionReadWriteReplace(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	start := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	srv := newFakeFileActivityServer(start)
	pipe := serveIndex(t, srv.handle)
	useIndexPipe(t, pipe, os.Getpid())

	dir := t.TempDir()
	target := filepath.Join(dir, "shared.txt")
	other := filepath.Join(dir, "other.txt")
	missing := filepath.Join(dir, "absent.txt")
	if err := os.WriteFile(other, []byte("other\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Session A writes target.
	setSessionEnv(t, "session-a", "claude-code")
	ans, raw, code := runJSONDispatch(t, "write-text", target, "--text", "alpha\n", "--json", "nohist")
	if code != 0 {
		t.Fatalf("session A write-text: code=%d raw=%s", code, raw)
	}
	vAlpha := fileVersionFromBytes([]byte("alpha\n"))
	if ans.Data["version"] != vAlpha {
		t.Fatalf("write-text version = %#v, want %q", ans.Data["version"], vAlpha)
	}

	srv.advance(40 * time.Second)

	// Session B reads target (JSON, compact, plain CLI, and sessionReadText).
	setSessionEnv(t, "session-b", "codex")
	ans, raw, code = runJSONDispatch(t, "read-text", target, "--json", "nohist")
	if code != 0 {
		t.Fatalf("session B read-text: code=%d raw=%s", code, raw)
	}
	wantHint := "another session (claude-code) wrote this version 40 seconds ago"
	if ans.Data["otherSessionHint"] != wantHint {
		t.Fatalf("read-text otherSessionHint = %#v, want %q", ans.Data["otherSessionHint"], wantHint)
	}
	peers, ok := ans.Data["otherSessions"].([]interface{})
	if !ok || len(peers) != 1 {
		t.Fatalf("read-text otherSessions = %#v, want 1 peer", ans.Data["otherSessions"])
	}

	// --compact retains both hint fields.
	ans, raw, code = runJSONDispatch(t, "read-text", target, "--compact", "--json", "nohist")
	if code != 0 || ans.Data["otherSessionHint"] != wantHint {
		t.Fatalf("compact read-text hint = %#v (code=%d raw=%s), want %q", ans.Data["otherSessionHint"], code, raw, wantHint)
	}

	// Plain CLI prints one hint line.
	resetRunOutcome()
	globalInterruptHandler = NewInterruptHandler()
	savedNoHist, savedMode := noHistoryFlag, jsonOutputMode
	noHistoryFlag, jsonOutputMode = true, false
	plainOut := captureStdout(t, func() {
		if err := dispatchLine([]string{"read-text", target}, NewHistoryLogger(nil), false); err != nil {
			t.Errorf("plain read-text failed: %v", err)
		}
	})
	noHistoryFlag, jsonOutputMode = savedNoHist, savedMode
	resetRunOutcome()
	if !strings.Contains(plainOut, "Other session: "+wantHint) {
		t.Fatalf("plain CLI missing hint %q:\n%s", wantHint, plainOut)
	}

	// In-process sessionReadText also returns hint.
	srAns, answered, _ := sessionReadText([]string{target}, "", func() bool { return false })
	if !answered || srAns.Data["otherSessionHint"] != wantHint {
		t.Fatalf("sessionReadText hint = %#v (answered=%v), want %q", srAns.Data["otherSessionHint"], answered, wantHint)
	}

	// Multi-part read attaches hints to parts matching peers (including --if-exists missing).
	setSessionEnv(t, "session-a", "claude-code")
	srv.handle(context.Background(), &servwire.Request{
		Op: servwire.OpFileActivity,
		FileActivity: &servwire.FileActivityRequest{
			Session: "session-a",
			Program: "claude-code",
			Record:  []servwire.FileActivityEvent{{Path: missing, Action: servwire.FileActivityActionDelete}},
		},
	}, 0)
	setSessionEnv(t, "session-b", "codex")
	ans, raw, code = runJSONDispatch(t, "read-text", target, other, missing, "--if-exists", "--json", "nohist")
	if code != 0 {
		t.Fatalf("multi-part read-text: code=%d raw=%s", code, raw)
	}
	parts := ans.Data["parts"].([]interface{})
	p0 := parts[0].(map[string]interface{})
	p1 := parts[1].(map[string]interface{})
	p2 := parts[2].(map[string]interface{})
	if p0["otherSessionHint"] != wantHint {
		t.Fatalf("parts[0] hint = %#v, want %q", p0["otherSessionHint"], wantHint)
	}
	if _, has := p1["otherSessions"]; has {
		t.Fatalf("parts[1] unexpectedly has otherSessions: %+v", p1)
	}
	if got, _ := p2["otherSessionHint"].(string); !strings.Contains(got, "deleted this file") {
		t.Fatalf("parts[2] missing hint = %q, want deleted this file", got)
	}

	// --if-changed unchanged records "write" touch.
	setSessionEnv(t, "session-a", "claude-code")
	srv.resetHistory()
	ans, raw, code = runJSONDispatch(t, "write-text", target, "--text", "alpha\n", "--if-changed", "--json", "nohist")
	if code != 0 || ans.Data["status"] != writeSkippedUnchanged {
		t.Fatalf("if-changed write-text: code=%d data=%+v raw=%s", code, ans.Data, raw)
	}
	reqs := srv.requests()
	if len(reqs) != 1 || len(reqs[0].Record) != 1 || reqs[0].Record[0].Action != servwire.FileActivityActionWrite || reqs[0].Record[0].Version != vAlpha {
		t.Fatalf("if-changed requests = %+v, want 1 write event", reqs)
	}

	// replace-text --dry-run records nothing.
	srv.resetHistory()
	ans, raw, code = runJSONDispatch(t, "replace-text", target, "--old", "alpha", "--new", "beta", "--dry-run", "--json", "nohist")
	if code != 0 {
		t.Fatalf("dry-run replace-text: code=%d raw=%s", code, raw)
	}
	if len(srv.requests()) != 0 {
		t.Fatalf("dry-run replace-text sent unexpected activity requests: %+v", srv.requests())
	}

	// ADS stream write sends zero activity requests.
	srv.resetHistory()
	_, raw, code = runJSONDispatch(t, "write-text", target+":stream", "--text", "ads", "--replace", "--json", "nohist")
	if code != 0 {
		t.Fatalf("ADS write-text: code=%d raw=%s", code, raw)
	}
	if len(srv.requests()) != 0 {
		t.Fatalf("ADS write-text sent unexpected activity requests: %+v", srv.requests())
	}

	// Real replace-text records "replace" with new version -> Session B sees "edited this version".
	ans, raw, code = runJSONDispatch(t, "replace-text", target, "--old", "alpha", "--new", "beta", "--no-undo", "--json", "nohist")
	if code != 0 {
		t.Fatalf("replace-text: code=%d raw=%s", code, raw)
	}
	srv.advance(10 * time.Second)
	setSessionEnv(t, "session-b", "codex")
	ans, raw, code = runJSONDispatch(t, "read-text", target, "--json", "nohist")
	if code != 0 {
		t.Fatalf("read after replace: code=%d raw=%s", code, raw)
	}
	if got, _ := ans.Data["otherSessionHint"].(string); got != "another session (claude-code) edited this version 10 seconds ago" {
		t.Fatalf("read after replace hint = %q", got)
	}

	// In-process sessionReplaceText records "replace" with new version.
	setSessionEnv(t, "session-a", "claude-code")
	repAns, answered, _ := sessionReplaceText([]string{target, "--old", "beta", "--new", "gamma", "--no-undo"}, "", func() bool { return false })
	if !answered || repAns.ExitCode != 0 {
		t.Fatalf("sessionReplaceText failed: answered=%v ans=%+v", answered, repAns)
	}
	srv.advance(5 * time.Second)
	setSessionEnv(t, "session-b", "codex")
	ans, raw, code = runJSONDispatch(t, "read-text", target, "--json", "nohist")
	if code != 0 {
		t.Fatalf("read after sessionReplaceText: code=%d raw=%s", code, raw)
	}
	if got, _ := ans.Data["otherSessionHint"].(string); got != "another session (claude-code) edited this version 5 seconds ago" {
		t.Fatalf("read after sessionReplaceText hint = %q", got)
	}
}

func TestFileActivityStaleWriteMismatchAndExternalEdit(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	start := time.Date(2026, 12, 29, 11, 0, 0, 0, time.UTC)
	srv := newFakeFileActivityServer(start)
	pipe := serveIndex(t, srv.handle)
	useIndexPipe(t, pipe, os.Getpid())

	dir := t.TempDir()
	target := filepath.Join(dir, "guarded.txt")
	if err := os.WriteFile(target, []byte("v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	v1 := fileVersionFromBytes([]byte("v1\n"))
	v2 := fileVersionFromBytes([]byte("v2\n"))

	// Session B reads v1.
	setSessionEnv(t, "session-b", "codex")
	if _, raw, code := runJSONDispatch(t, "read-text", target, "--json", "nohist"); code != 0 {
		t.Fatalf("session B read v1: code=%d raw=%s", code, raw)
	}

	// Session A writes v2.
	setSessionEnv(t, "session-a", "claude-code")
	if _, raw, code := runJSONDispatch(t, "write-text", target, "--text", "v2\n", "--replace", "--json", "nohist"); code != 0 {
		t.Fatalf("session A write v2: code=%d raw=%s", code, raw)
	}
	srv.advance(40 * time.Second)

	// Session B stale single-file write-text is refused on disk with query-only hint enrichment.
	setSessionEnv(t, "session-b", "codex")
	srv.resetHistory()
	ans, raw, code := runJSONDispatch(t, "write-text", target, "--text", "stale\n", "--replace", "--expect-version", v1, "--json", "nohist")
	if code != 12 || ans.Reason != reasonSourceChanged {
		t.Fatalf("stale single write: code=%d reason=%q raw=%s", code, ans.Reason, raw)
	}
	reqs := srv.requests()
	if len(reqs) != 1 || len(reqs[0].Record) != 0 || len(reqs[0].Query) != 1 {
		t.Fatalf("stale single write requests = %+v, want query-only", reqs)
	}
	wantHint := "another session (claude-code) wrote this version 40 seconds ago"
	if ans.Data["otherSessionHint"] != wantHint {
		t.Fatalf("stale single write otherSessionHint = %#v, want %q", ans.Data["otherSessionHint"], wantHint)
	}
	if !strings.Contains(ans.Message, wantHint) {
		t.Fatalf("stale single write message missing hint %q: %q", wantHint, ans.Message)
	}
	if ans.Next == nil || !strings.Contains(ans.Next.Hint, wantHint) {
		t.Fatalf("stale single write next.hint missing %q: %+v", wantHint, ans.Next)
	}
	if _, ok := ans.Data["otherSessions"].([]interface{}); !ok {
		t.Fatalf("stale single write missing data.otherSessions: %+v", ans.Data)
	}
	if got, _ := os.ReadFile(target); string(got) != "v2\n" {
		t.Fatalf("target overwritten on stale single write: %q", got)
	}

	// Session B stale batch write-text --writes-from is also refused with hint enrichment.
	manifest := filepath.Join(dir, "stale.jsonl")
	row, _ := json.Marshal(map[string]string{
		"path":          target,
		"text":          "stale-batch\n",
		"mode":          "replace",
		"expectVersion": v1,
	})
	if err := os.WriteFile(manifest, append(row, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	ans, raw, code = runJSONDispatch(t, "write-text", "--writes-from", manifest, "--json", "nohist")
	if code != 12 || ans.Reason != reasonSourceChanged {
		t.Fatalf("stale batch write: code=%d reason=%q raw=%s", code, ans.Reason, raw)
	}
	if ans.Data["otherSessionHint"] != wantHint || !strings.Contains(ans.Message, wantHint) {
		t.Fatalf("stale batch write missing hint %q: msg=%q data=%+v", wantHint, ans.Message, ans.Data)
	}

	// External disk write past FileDO: Session A wrote v2, external process writes v3.
	if err := os.WriteFile(target, []byte("external-v3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	v3 := fileVersionFromBytes([]byte("external-v3\n"))
	ans, raw, code = runJSONDispatch(t, "write-text", target, "--text", "stale\n", "--replace", "--expect-version", v2, "--json", "nohist")
	if code != 12 || ans.Reason != reasonSourceChanged || ans.Data["actualVersion"] != v3 {
		t.Fatalf("external edit mismatch: code=%d reason=%q data=%+v raw=%s", code, ans.Reason, ans.Data, raw)
	}
	if strings.Contains(ans.Message, "wrote this version") {
		t.Fatalf("external edit falsely attributed newer version: %q", ans.Message)
	}
	if hint, _ := ans.Data["otherSessionHint"].(string); !strings.Contains(hint, "wrote an earlier version") {
		t.Fatalf("external edit hint = %q, want wrote an earlier version", hint)
	}
	if got, _ := os.ReadFile(target); string(got) != "external-v3\n" {
		t.Fatalf("external file overwritten: %q", got)
	}

	// External file with no prior FileDO session activity: refused with no hints.
	untouched := filepath.Join(dir, "untouched.txt")
	if err := os.WriteFile(untouched, []byte("ext\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ans, raw, code = runJSONDispatch(t, "write-text", untouched, "--text", "stale\n", "--replace", "--expect-version", v1, "--json", "nohist")
	if code != 12 || ans.Reason != reasonSourceChanged {
		t.Fatalf("untouched external mismatch: code=%d reason=%q raw=%s", code, ans.Reason, raw)
	}
	if _, has := ans.Data["otherSessions"]; has {
		t.Fatalf("untouched external mismatch unexpectedly had otherSessions: %+v", ans.Data)
	}
}

func TestFileActivitySameSessionSelfExclusion(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	start := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	srv := newFakeFileActivityServer(start)
	pipe := serveIndex(t, srv.handle)
	useIndexPipe(t, pipe, os.Getpid())

	dir := t.TempDir()
	target := filepath.Join(dir, "solo.txt")
	setSessionEnv(t, "same-session", "claude-code")

	if _, raw, code := runJSONDispatch(t, "write-text", target, "--text", "one\n", "--json", "nohist"); code != 0 {
		t.Fatalf("write-text: code=%d raw=%s", code, raw)
	}
	srv.advance(10 * time.Second)
	ans, raw, code := runJSONDispatch(t, "read-text", target, "--json", "nohist")
	if code != 0 {
		t.Fatalf("read-text after own write: code=%d raw=%s", code, raw)
	}
	if _, has := ans.Data["otherSessions"]; has {
		t.Fatalf("same session saw itself in otherSessions: %+v", ans.Data)
	}
	if _, has := ans.Data["otherSessionHint"]; has {
		t.Fatalf("same session saw itself in otherSessionHint: %+v", ans.Data)
	}

	if _, raw, code := runJSONDispatch(t, "replace-text", target, "--old", "one", "--new", "two", "--no-undo", "--json", "nohist"); code != 0 {
		t.Fatalf("replace-text: code=%d raw=%s", code, raw)
	}
	srv.advance(10 * time.Second)
	ans, raw, code = runJSONDispatch(t, "read-text", target, "--json", "nohist")
	if code != 0 {
		t.Fatalf("read-text after own replace: code=%d raw=%s", code, raw)
	}
	if _, has := ans.Data["otherSessions"]; has {
		t.Fatalf("same session saw itself after replace: %+v", ans.Data)
	}
}

func TestFileActivityNegativeBackoff(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "backoff.txt")
	sess := fileActivitySession{ID: "sess-backoff", Program: "codex"}

	savedNow, savedDur := fileActivityNow, fileActivityBackoffDuration
	t.Cleanup(func() {
		fileActivityNow = savedNow
		fileActivityBackoffDuration = savedDur
		resetFileActivityBackoff()
	})
	now := time.Date(2026, 12, 29, 13, 0, 0, 0, time.UTC)
	fileActivityNow = func() time.Time { return now }
	fileActivityBackoffDuration = 10 * time.Second

	// 1. ERROR_FILE_NOT_FOUND triggers 10 s cooldown; advancing past cooldown retries and succeeds.
	var calls int
	useFakeFileActivityHook(t, func(context.Context, servwire.Request) (*servwire.Answer, error) {
		calls++
		if calls == 1 {
			return nil, fmt.Errorf("servwire: dial: open pipe: %w", windows.ERROR_FILE_NOT_FOUND)
		}
		return &servwire.Answer{OK: true, AsOf: now, FileActivity: &servwire.FileActivityAnswer{AsOf: now}}, nil
	}, 200*time.Millisecond)

	for i := 0; i < 3; i++ {
		if _, ok := exchangeFileActivityWithSession(sess, []servwire.FileActivityEvent{{Path: target, Action: servwire.FileActivityActionRead}}, nil); ok {
			t.Fatalf("call %d unexpectedly succeeded during pipe-not-found backoff", i)
		}
	}
	if calls != 1 {
		t.Fatalf("pipe-not-found calls = %d, want 1", calls)
	}
	now = now.Add(10*time.Second + time.Millisecond)
	if _, ok := exchangeFileActivityWithSession(sess, []servwire.FileActivityEvent{{Path: target, Action: servwire.FileActivityActionRead}}, nil); !ok {
		t.Fatalf("call after backoff expiry did not succeed")
	}
	if calls != 2 {
		t.Fatalf("calls after backoff expiry = %d, want 2", calls)
	}

	// 2. RefusalBadRequest triggers cooldown; resetFileActivityBackoff allows immediate retry.
	calls = 0
	useFakeFileActivityHook(t, func(context.Context, servwire.Request) (*servwire.Answer, error) {
		calls++
		return &servwire.Answer{OK: false, Refusal: servwire.RefusalBadRequest}, servwire.ErrRefused
	}, 200*time.Millisecond)
	exchangeFileActivityWithSession(sess, nil, []string{target})
	exchangeFileActivityWithSession(sess, nil, []string{target})
	if calls != 1 {
		t.Fatalf("RefusalBadRequest calls = %d, want 1", calls)
	}
	resetFileActivityBackoff()
	exchangeFileActivityWithSession(sess, nil, []string{target})
	if calls != 2 {
		t.Fatalf("RefusalBadRequest calls after reset = %d, want 2", calls)
	}

	// 3. RefusalProtocol and ErrUntrustedServer trigger cooldown.
	for _, tc := range []struct {
		name string
		ans  *servwire.Answer
		err  error
	}{
		{"RefusalProtocol", &servwire.Answer{OK: false, Refusal: servwire.RefusalProtocol}, servwire.ErrRefused},
		{"ErrUntrustedServer", nil, servwire.ErrUntrustedServer},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls = 0
			useFakeFileActivityHook(t, func(context.Context, servwire.Request) (*servwire.Answer, error) {
				calls++
				return tc.ans, tc.err
			}, 200*time.Millisecond)
			exchangeFileActivityWithSession(sess, nil, []string{target})
			exchangeFileActivityWithSession(sess, nil, []string{target})
			if calls != 1 {
				t.Fatalf("%s calls = %d, want 1", tc.name, calls)
			}
		})
	}

	// 4. Transient context.DeadlineExceeded does NOT trigger cooldown.
	calls = 0
	useFakeFileActivityHook(t, func(context.Context, servwire.Request) (*servwire.Answer, error) {
		calls++
		return nil, context.DeadlineExceeded
	}, 200*time.Millisecond)
	exchangeFileActivityWithSession(sess, nil, []string{target})
	exchangeFileActivityWithSession(sess, nil, []string{target})
	if calls != 2 {
		t.Fatalf("DeadlineExceeded calls = %d, want 2 (must not trigger backoff)", calls)
	}
}
