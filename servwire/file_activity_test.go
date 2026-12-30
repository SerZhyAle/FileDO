//go:build windows

package servwire

import (
	"context"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestFileActivityBaseOpAndProtocol(t *testing.T) {
	if Protocol != 1 {
		t.Fatalf("Protocol = %d, want 1", Protocol)
	}
	if !IsBaseOp(OpFileActivity) {
		t.Fatal("IsBaseOp(OpFileActivity) = false, want true")
	}
	if IsAdminOp(OpFileActivity) {
		t.Fatal("IsAdminOp(OpFileActivity) = true, want false")
	}
}

func TestFileActivityRequestValidation(t *testing.T) {
	base := func() Request {
		return Request{
			Op: OpFileActivity,
			FileActivity: &FileActivityRequest{
				Session: "session-a",
				Program: "claude-code",
				Record: []FileActivityEvent{
					{Path: `C:\work\a.go`, Action: FileActivityActionWrite, Version: "v1"},
				},
				Query: []string{`C:\work\a.go`},
			},
		}
	}

	// Valid variants including all 5 actions and max boundary lengths.
	for _, action := range []string{
		FileActivityActionRead,
		FileActivityActionWrite,
		FileActivityActionReplace,
		FileActivityActionDelete,
		FileActivityActionMove,
	} {
		r := base()
		r.FileActivity.Record[0].Action = action
		if !r.valid() {
			t.Errorf("rejected valid action %q", action)
		}
	}

	recordOnly := Request{
		Op: OpFileActivity,
		FileActivity: &FileActivityRequest{
			Session: strings.Repeat("s", MaxFileActivitySessionBytes),
			Program: strings.Repeat("p", MaxFileActivityProgramBytes),
			Record:  make([]FileActivityEvent, MaxFileActivityBatch),
		},
	}
	for i := range recordOnly.FileActivity.Record {
		recordOnly.FileActivity.Record[i] = FileActivityEvent{
			Path:    strings.Repeat("a", MaxFileActivityPathBytes),
			Action:  FileActivityActionRead,
			Version: strings.Repeat("v", MaxFileActivityVersionBytes),
		}
	}
	if !recordOnly.valid() {
		t.Error("rejected valid max-boundary record-only request")
	}

	queryOnly := Request{
		Op: OpFileActivity,
		FileActivity: &FileActivityRequest{
			Session: "s1",
			Query:   make([]string, MaxFileActivityBatch),
		},
	}
	for i := range queryOnly.FileActivity.Query {
		queryOnly.FileActivity.Query[i] = strings.Repeat("q", MaxFileActivityPathBytes)
	}
	if !queryOnly.valid() {
		t.Error("rejected valid max-boundary query-only request")
	}

	optionalOmitted := Request{
		Op: OpFileActivity,
		FileActivity: &FileActivityRequest{
			Session: "s1",
			Record:  []FileActivityEvent{{Path: `C:\a.txt`, Action: FileActivityActionRead}},
		},
	}
	if !optionalOmitted.valid() {
		t.Error("rejected valid request with optional fields omitted")
	}

	// Invalid FileActivity payloads.
	invalid := map[string]func(*Request){
		"nil payload":          func(r *Request) { r.FileActivity = nil },
		"empty session":        func(r *Request) { r.FileActivity.Session = "" },
		"blank session":        func(r *Request) { r.FileActivity.Session = "   " },
		"session too long":     func(r *Request) { r.FileActivity.Session = strings.Repeat("s", MaxFileActivitySessionBytes+1) },
		"session newline":      func(r *Request) { r.FileActivity.Session = "a\nb" },
		"session nul":          func(r *Request) { r.FileActivity.Session = "a\x00b" },
		"session del":          func(r *Request) { r.FileActivity.Session = "a\x7fb" },
		"program too long":     func(r *Request) { r.FileActivity.Program = strings.Repeat("p", MaxFileActivityProgramBytes+1) },
		"program control":      func(r *Request) { r.FileActivity.Program = "cli\t1" },
		"both empty":           func(r *Request) { r.FileActivity.Record = nil; r.FileActivity.Query = nil },
		"record over batch":    func(r *Request) { r.FileActivity.Record = make([]FileActivityEvent, MaxFileActivityBatch+1) },
		"query over batch":     func(r *Request) { r.FileActivity.Query = make([]string, MaxFileActivityBatch+1) },
		"invalid action":       func(r *Request) { r.FileActivity.Record[0].Action = "chmod" },
		"empty record path":    func(r *Request) { r.FileActivity.Record[0].Path = "" },
		"blank record path":    func(r *Request) { r.FileActivity.Record[0].Path = "  " },
		"record path too long": func(r *Request) { r.FileActivity.Record[0].Path = strings.Repeat("a", MaxFileActivityPathBytes+1) },
		"record path control":  func(r *Request) { r.FileActivity.Record[0].Path = `C:\a` + "\n" + `b.txt` },
		"version too long": func(r *Request) {
			r.FileActivity.Record[0].Version = strings.Repeat("v", MaxFileActivityVersionBytes+1)
		},
		"version control":        func(r *Request) { r.FileActivity.Record[0].Version = "v1\r\n" },
		"empty query path":       func(r *Request) { r.FileActivity.Query[0] = "" },
		"blank query path":       func(r *Request) { r.FileActivity.Query[0] = "\t" },
		"query path too long":    func(r *Request) { r.FileActivity.Query[0] = strings.Repeat("q", MaxFileActivityPathBytes+1) },
		"query path control":     func(r *Request) { r.FileActivity.Query[0] = `C:\x` + "\x00" + `y` },
		"unrelated path":         func(r *Request) { r.Path = `C:\a.txt` },
		"unrelated maxDepth":     func(r *Request) { r.MaxDepth = 1 },
		"unrelated kind":         func(r *Request) { r.Kind = "file" },
		"unrelated limit":        func(r *Request) { r.Limit = 5 },
		"unrelated desc":         func(r *Request) { r.Desc = true },
		"unrelated names":        func(r *Request) { r.Names = []string{"a"} },
		"unrelated program":      func(r *Request) { r.Program = "cmd.exe" },
		"unrelated text":         func(r *Request) { r.Text = "abc" },
		"unrelated drive":        func(r *Request) { r.Drive = "C:" },
		"unrelated guest":        func(r *Request) { r.Guest = "VM1" },
		"unrelated channel":      func(r *Request) { r.Channel = "System" },
		"unrelated volume":       func(r *Request) { r.Volume = 1 },
		"unrelated fileId":       func(r *Request) { r.FileID = strings.Repeat("0a", 16) },
		"unrelated processes":    func(r *Request) { r.Processes = []ProcessRef{{PID: 1, Name: "a.exe"}} },
		"unrelated list minSize": func(r *Request) { v := int64(1); r.MinSize = &v },
		"unrelated past from":    func(r *Request) { t := time.Now(); r.From = &t },
	}
	for name, mutate := range invalid {
		r := base()
		mutate(&r)
		if r.valid() {
			t.Errorf("accepted invalid case %q", name)
		}
	}

	// FileActivity != nil rejected on every other op.
	for _, op := range []string{OpStatus, OpSizes, OpList, OpHealth, OpPastProcesses, OpVMChange} {
		r := base()
		r.Op = op
		if op == OpSizes {
			r.Path = `C:\`
		}
		if op == OpList {
			r.Path = `C:\`
			r.Kind = "all"
			r.SortBy = "name"
		}
		if op == OpHealth {
			r.Drive = "C:"
		}
		if op == OpPastProcesses {
			from, to := time.Unix(1, 0), time.Unix(2, 0)
			r.From, r.To, r.Limit = &from, &to, 10
		}
		if op == OpVMChange {
			r.Guest, r.Change, r.WaitSeconds = "VM1", "save", 10
		}
		if r.valid() {
			t.Errorf("accepted FileActivity payload on op %q", op)
		}
	}

	// Unknown JSON fields inside fileActivity are rejected on wire parsing.
	if _, refusal := parseRequest([]byte(`{"protocol":1,"op":"file-activity","fileActivity":{"session":"s1","query":["C:\\a.txt"],"extra":1}}`)); refusal != RefusalBadRequest {
		t.Errorf("unknown field inside fileActivity: refusal = %q, want %q", refusal, RefusalBadRequest)
	}
}

func TestFileActivityPipeRoundTrip(t *testing.T) {
	now := time.Date(2026, 12, 29, 9, 0, 0, 0, time.UTC)
	s := &Server{Handle: func(_ context.Context, req *Request, _ windows.Token) *Answer {
		if req.Op != OpFileActivity || req.FileActivity == nil {
			t.Errorf("unexpected request: %+v", req)
			return Refuse(RefusalBadRequest)
		}
		return &Answer{
			OK: true,
			FileActivity: &FileActivityAnswer{
				AsOf: now,
				Files: []FileActivitySnapshot{{
					Path: req.FileActivity.Query[0],
					Others: []FileActivityPeer{{
						Session:    "peer-1",
						Program:    "codex",
						Action:     FileActivityActionWrite,
						Version:    "sha256:abc",
						At:         now,
						AgoSeconds: 0,
					}},
				}},
			},
		}
	}}
	name := serve(t, s)

	// Confirm raw wire JSON includes "agoSeconds":0 (no omitempty).
	raw := send(t, name, `{"protocol":1,"op":"file-activity","fileActivity":{"session":"self","query":["C:\\work\\a.go"]}}`+"\n")
	if !strings.Contains(raw, `"agoSeconds":0`) {
		t.Fatalf("wire answer omitted agoSeconds:0: %s", raw)
	}

	ans, err := client(name).Call(ctx(t), Request{
		Op: OpFileActivity,
		FileActivity: &FileActivityRequest{
			Session: "self",
			Program: "claude-code",
			Record:  []FileActivityEvent{{Path: `C:\work\a.go`, Action: FileActivityActionRead}},
			Query:   []string{`C:\work\a.go`},
		},
	})
	if err != nil {
		t.Fatalf("Call failed: %v", err)
	}
	if ans.Protocol != 1 || ans.FileActivity == nil || len(ans.FileActivity.Files) != 1 {
		t.Fatalf("unexpected answer: %+v", ans)
	}
	got := ans.FileActivity.Files[0].Others[0]
	if got.Session != "peer-1" || got.Program != "codex" || got.Action != FileActivityActionWrite ||
		got.Version != "sha256:abc" || !got.At.Equal(now) || got.AgoSeconds != 0 {
		t.Fatalf("unexpected peer: %+v", got)
	}
}
