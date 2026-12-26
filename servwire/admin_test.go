//go:build windows

package servwire

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestAdminOps(t *testing.T) {
	health := Request{Op: OpHealth, Drive: "C:"}
	if !IsAdminOp(OpHealth) || IsBaseOp(OpHealth) || !health.valid() {
		t.Error("health with a drive is a valid admin question")
	}
	for _, r := range []Request{{Op: OpHealth}, {Op: OpHealth, Drive: `C:\`}, {Op: OpHealth, Drive: "1:"},
		{Op: OpHealth, Drive: "C:", Path: `C:\`}, {Op: OpHealth, Drive: "C:", Limit: 1}, {Op: OpStatus, Drive: "C:"}} {
		if r.valid() {
			t.Errorf("accepted: %+v", r)
		}
	}
	refs := func(n int) []ProcessRef {
		r := make([]ProcessRef, n)
		for i := range r {
			r[i] = ProcessRef{PID: uint32(i + 1), Name: "a.exe"}
		}
		return r
	}
	if !IsAdminOp(OpProcesses) || !(&Request{Op: OpProcesses, Processes: refs(MaxProcesses)}).valid() {
		t.Error("processes with 1024 numbers is a valid admin question")
	}
	for _, r := range []Request{{Op: OpProcesses}, {Op: OpProcesses, Processes: refs(MaxProcesses + 1)},
		{Op: OpProcesses, Processes: []ProcessRef{{Name: "a.exe"}}}, {Op: OpProcesses, Processes: []ProcessRef{{PID: 4}}},
		{Op: OpStatus, Processes: refs(1)}} {
		if r.valid() {
			t.Errorf("accepted: %s with %d processes", r.Op, len(r.Processes))
		}
	}
	holders := Request{Op: OpHolders, Path: `C:\a.txt`}
	if !IsAdminOp(OpHolders) || IsBaseOp(OpHolders) || !holders.valid() {
		t.Error("holders with a path is a valid admin question")
	}
	for _, r := range []Request{{Op: OpHolders}, {Op: OpHolders, Path: `C:\a.txt`, MaxDepth: 1}, {Op: OpHolders, Path: `C:\a.txt`, Kind: "all"}} {
		if r.valid() {
			t.Errorf("accepted: %+v", r)
		}
	}
	at := time.Unix(60, 0)
	locked := Request{Op: OpLockedFile, Volume: 7, FileID: strings.Repeat("0a", 16), NotBefore: &at}
	if !IsAdminOp(OpLockedFile) || IsBaseOp(OpLockedFile) || !locked.valid() {
		t.Error("locked-file with a volume and an id is a valid admin question")
	}
	for name, change := range map[string]func(*Request){
		"no id":       func(r *Request) { r.FileID = "" },
		"a short id":  func(r *Request) { r.FileID = "0a" },
		"not hex":     func(r *Request) { r.FileID = strings.Repeat("zz", 16) },
		"no run time": func(r *Request) { r.NotBefore = nil },
		"a path":      func(r *Request) { r.Path = `C:\a.txt` },
		"a list part": func(r *Request) { r.Kind = "all" },
		"other op":    func(r *Request) { r.Op = OpStatus },
	} {
		r := locked
		if change(&r); r.valid() {
			t.Errorf("accepted: %s", name)
		}
	}
	from, to := time.Unix(0, 0), time.Unix(60, 0)
	events := Request{Op: OpEvents, Channel: "Microsoft-Windows-Storage-Storport/Operational", Source: "a", Levels: []string{"Error"},
		EventIDs: []uint16{1}, From: &from, To: &to, Limit: 1000}
	if !IsAdminOp(OpEvents) || IsBaseOp(OpEvents) || !events.valid() {
		t.Error("events with a channel is a valid admin question")
	}
	for name, change := range map[string]func(*Request){
		"no channel":    func(r *Request) { r.Channel = "" },
		"a file name":   func(r *Request) { r.Channel = `C:\logs\a.evtx` },
		"query text":    func(r *Request) { r.Source = "a' or '1" },
		"level":         func(r *Request) { r.Levels = []string{"*"} },
		"limit":         func(r *Request) { r.Limit = 1001 },
		"no period":     func(r *Request) { r.From = nil },
		"a path member": func(r *Request) { r.Path = `C:\a.evtx` },
		"other op":      func(r *Request) { r.Op = OpStatus },
	} {
		r := events
		if change(&r); r.valid() {
			t.Errorf("accepted: %s", name)
		}
	}
	for _, member := range []string{`"query":"*"`, `"filter":"*"`, `"file":"a.evtx"`} {
		if _, refusal := parseRequest([]byte(`{"protocol":1,"op":"events",` + member + `}`)); refusal != RefusalBadRequest {
			t.Errorf("%s: %q", member, refusal)
		}
	}
	for _, op := range []string{OpStatus, OpSizes, OpList, OpPastProcesses, OpPastLoad, OpPastFolders} {
		if IsAdminOp(op) || !IsBaseOp(op) {
			t.Errorf("%s", op)
		}
	}
}

func TestVMChangeRequest(t *testing.T) {
	good := Request{Op: OpVMChange, Guest: "STAGING", Change: "save", WaitSeconds: 120}
	if !IsAdminOp(OpVMChange) || IsBaseOp(OpVMChange) || !good.valid() {
		t.Error("vm-change with a guest, a change and a wait is a valid admin request")
	}
	for name, change := range map[string]func(*Request){
		"no guest":       func(r *Request) { r.Guest = "" },
		"long guest":     func(r *Request) { r.Guest = strings.Repeat("a", maxGuestName+1) },
		"no change":      func(r *Request) { r.Change = "" },
		"unknown change": func(r *Request) { r.Change = "remove" },
		"no wait":        func(r *Request) { r.WaitSeconds = 0 },
		"long wait":      func(r *Request) { r.WaitSeconds = MaxVMWaitSeconds + 1 },
		"a path":         func(r *Request) { r.Path = `C:\` },
		"a limit":        func(r *Request) { r.Limit = 1 },
		"other op":       func(r *Request) { r.Op = OpVMs },
	} {
		r := good
		change(&r)
		if r.valid() {
			t.Errorf("accepted: %s", name)
		}
	}
}

func TestRefusedHook(t *testing.T) {
	type told struct {
		op, refusal string
		pid         uint32
		sid         string
	}
	got := make(chan told, 8)
	s := status(t)
	s.Refused = func(ctx context.Context, op, refusal string, caller windows.Token) {
		sid := ""
		if u, err := caller.GetTokenUser(); err == nil {
			sid = u.User.Sid.String()
		}
		got <- told{op, refusal, ClientPID(ctx), sid}
	}
	name := serve(t, s)
	self, pid := selfSID(t), uint32(os.Getpid())
	for _, c := range []struct{ line, op, refusal string }{
		{`{"protocol":1,"op":"delete"}`, "delete", RefusalBadRequest},
		{`not JSON`, "", RefusalBadRequest},
		{`{"protocol":1,"op":"status","path":"C:\\"}`, OpStatus, RefusalBadRequest},
		{`{"protocol":2,"op":"health"}`, OpHealth, RefusalProtocol},
		{`{"protocol":1,"op":"status"}` + "\nmore", "", RefusalBadRequest},
	} {
		if a := send(t, name, c.line+"\n"); !strings.Contains(a, `"refusal":"`+c.refusal+`"`) {
			t.Fatalf("%s: %q", c.line, a)
		}
		if w, want := <-got, (told{c.op, c.refusal, pid, self}); w != want {
			t.Errorf("%s: %+v, want %+v", c.line, w, want)
		}
	}
	goesOn(t, name)
	if len(got) != 0 {
		t.Error("a handled request was reported as refused")
	}
}
