//go:build windows

package servwire

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	winio "github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

func TestPastRequestValidation(t *testing.T) {
	t0 := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	t1 := t0.Add(time.Hour)
	f := t0.Format(time.RFC3339)
	to := t1.Format(time.RFC3339)

	valid := []struct {
		title string
		data  string
	}{
		{"past-processes minimal", `{"protocol":1,"op":"past-processes","from":"` + f + `","to":"` + to + `","limit":1}`},
		{"past-processes all", `{"protocol":1,"op":"past-processes","from":"` + f + `","to":"` + to + `","limit":1000,"program":"cmd.exe","text":"--flag"}`},
		{"past-processes zero span", `{"protocol":1,"op":"past-processes","from":"` + f + `","to":"` + f + `","limit":10}`},
		{"past-load minimal", `{"protocol":1,"op":"past-load","from":"` + f + `","to":"` + to + `","limit":50}`},
		{"past-load program", `{"protocol":1,"op":"past-load","from":"` + f + `","to":"` + to + `","limit":50,"program":"go.exe"}`},
		{"past-folders minimal", `{"protocol":1,"op":"past-folders","from":"` + f + `","to":"` + to + `","limit":100}`},
		{"past-folders path", `{"protocol":1,"op":"past-folders","from":"` + f + `","to":"` + to + `","limit":100,"path":"C:\\Work"}`},
		{"status unchanged", `{"protocol":1,"op":"status"}`},
		{"sizes unchanged", `{"protocol":1,"op":"sizes","path":"C:\\","maxDepth":2}`},
		{"list unchanged", `{"protocol":1,"op":"list","path":"C:\\","kind":"all","sortBy":"name","limit":5}`},
	}
	for _, c := range valid {
		t.Run("accept/"+c.title, func(t *testing.T) {
			if _, refusal := parseRequest([]byte(c.data)); refusal != "" {
				t.Fatalf("unexpected refusal %q for %s", refusal, c.data)
			}
		})
	}

	invalid := []struct {
		title string
		data  string
	}{
		{"missing from", `{"protocol":1,"op":"past-processes","to":"` + to + `","limit":10}`},
		{"missing to", `{"protocol":1,"op":"past-processes","from":"` + f + `","limit":10}`},
		{"zero from", `{"protocol":1,"op":"past-processes","from":"0001-01-01T00:00:00Z","to":"` + to + `","limit":10}`},
		{"to before from", `{"protocol":1,"op":"past-processes","from":"` + to + `","to":"` + f + `","limit":10}`},
		{"limit zero", `{"protocol":1,"op":"past-processes","from":"` + f + `","to":"` + to + `","limit":0}`},
		{"limit omitted", `{"protocol":1,"op":"past-load","from":"` + f + `","to":"` + to + `"}`},
		{"limit negative", `{"protocol":1,"op":"past-folders","from":"` + f + `","to":"` + to + `","limit":-1}`},
		{"limit over 1000", `{"protocol":1,"op":"past-processes","from":"` + f + `","to":"` + to + `","limit":1001}`},
		{"past-processes with path", `{"protocol":1,"op":"past-processes","from":"` + f + `","to":"` + to + `","limit":10,"path":"C:\\"}`},
		{"past-processes with maxDepth", `{"protocol":1,"op":"past-processes","from":"` + f + `","to":"` + to + `","limit":10,"maxDepth":1}`},
		{"past-processes with kind", `{"protocol":1,"op":"past-processes","from":"` + f + `","to":"` + to + `","limit":10,"kind":"file"}`},
		{"past-load with text", `{"protocol":1,"op":"past-load","from":"` + f + `","to":"` + to + `","limit":10,"text":"x"}`},
		{"past-load with path", `{"protocol":1,"op":"past-load","from":"` + f + `","to":"` + to + `","limit":10,"path":"C:\\"}`},
		{"past-folders with text", `{"protocol":1,"op":"past-folders","from":"` + f + `","to":"` + to + `","limit":10,"text":"x"}`},
		{"past-folders with program", `{"protocol":1,"op":"past-folders","from":"` + f + `","to":"` + to + `","limit":10,"program":"cmd.exe"}`},
		{"past-folders with sortBy", `{"protocol":1,"op":"past-folders","from":"` + f + `","to":"` + to + `","limit":10,"sortBy":"name"}`},
		{"status with from", `{"protocol":1,"op":"status","from":"` + f + `"}`},
		{"status with program", `{"protocol":1,"op":"status","program":"cmd.exe"}`},
		{"sizes with to", `{"protocol":1,"op":"sizes","path":"C:\\","to":"` + to + `"}`},
		{"sizes with text", `{"protocol":1,"op":"sizes","path":"C:\\","text":"x"}`},
		{"list with from", `{"protocol":1,"op":"list","path":"C:\\","kind":"all","sortBy":"name","from":"` + f + `"}`},
		{"list with program", `{"protocol":1,"op":"list","path":"C:\\","kind":"all","sortBy":"name","program":"a.exe"}`},
		{"unknown member on past", `{"protocol":1,"op":"past-processes","from":"` + f + `","to":"` + to + `","limit":10,"command":"whoami"}`},
	}
	for _, c := range invalid {
		t.Run("refuse/"+c.title, func(t *testing.T) {
			if _, refusal := parseRequest([]byte(c.data)); refusal != RefusalBadRequest {
				t.Fatalf("got refusal %q, want %q for %s", refusal, RefusalBadRequest, c.data)
			}
		})
	}
}

func TestPastNoHistoryRefusal(t *testing.T) {
	t0 := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	t1 := t0.Add(time.Hour)
	name := serve(t, &Server{Handle: func(_ context.Context, req *Request, _ windows.Token) *Answer {
		if IsPastOp(req.Op) {
			return Refuse(RefusalNoHistory)
		}
		return &Answer{OK: true, Status: &Status{}}
	}})
	a, err := client(name).Call(ctx(t), Request{Op: OpPastProcesses, From: &t0, To: &t1, Limit: 10})
	if !errors.Is(err, ErrRefused) || a == nil || a.Refusal != RefusalNoHistory {
		t.Fatalf("got %+v, %v", a, err)
	}
	// Existing status continues to work with unchanged JSON.
	a, err = client(name).Call(ctx(t), Request{Op: OpStatus})
	if err != nil || a == nil || !a.OK {
		t.Fatalf("status failed: %+v, %v", a, err)
	}
	raw, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "pastProcesses") || strings.Contains(string(raw), "pastLoad") || strings.Contains(string(raw), "pastFolders") {
		t.Fatalf("status leaked past fields: %s", raw)
	}
}

func TestPastCallerDisconnectCancelsHandler(t *testing.T) {
	t0 := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	t1 := t0.Add(time.Hour)
	started := make(chan struct{})
	canceled := make(chan struct{})
	sid := selfSID(t)
	name := serve(t, &Server{Handle: func(hCtx context.Context, req *Request, _ windows.Token) *Answer {
		if req.Op == OpPastLoad {
			close(started)
			<-hCtx.Done()
			close(canceled)
			return nil
		}
		return &Answer{OK: true, Status: &Status{Volumes: []Volume{{Root: sid, State: OpStatus}}}}
	}})

	conn, err := winio.DialPipeAccessImpLevel(ctx(t), name, windows.GENERIC_READ|windows.GENERIC_WRITE, winio.PipeImpLevelIdentification)
	if err != nil {
		t.Fatal(err)
	}
	reqBytes, err := json.Marshal(Request{Protocol: Protocol, Op: OpPastLoad, From: &t0, To: &t1, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Write(append(reqBytes, '\n')); err != nil {
		conn.Close()
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		conn.Close()
		t.Fatal("handler did not start")
	}
	conn.Close()
	select {
	case <-canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("disconnecting caller did not cancel handler context")
	}
	goesOn(t, name)
}

func TestPastAnswerRoundTripAfterDisconnectWatcher(t *testing.T) {
	t0 := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	t1 := t0.Add(time.Hour)
	code := uint32(0)
	name := serve(t, &Server{Handle: func(_ context.Context, req *Request, _ windows.Token) *Answer {
		return &Answer{OK: true, AsOf: t1, PastProcesses: &PastProcesses{
			PastHead: PastHead{From: t0, To: t1, AsOf: t1, Gaps: []PastGap{}, Matched: 1},
			Rows:     []PastProcess{{PID: 7, Start: t0, End: t1, Name: "app.exe", Code: &code, State: ProcessEnded}},
		}}
	}})
	a, err := client(name).Call(ctx(t), Request{Op: OpPastProcesses, From: &t0, To: &t1, Limit: 10})
	if err != nil || a == nil || a.PastProcesses == nil || len(a.PastProcesses.Rows) != 1 {
		t.Fatalf("answer %+v, %v", a, err)
	}
	got := a.PastProcesses.Rows[0]
	if got.Code == nil || *got.Code != 0 || got.State != ProcessEnded {
		t.Fatalf("unexpected row: %+v", got)
	}
}
