//go:build windows

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filedo/servwire"

	winio "github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

func clock(at *time.Time) func() time.Time { return func() time.Time { return *at } }

func testLog(t *testing.T, at *time.Time) *questionLog {
	t.Helper()
	l, err := openQuestionLog(filepath.Join(t.TempDir(), questionsFolder), clock(at))
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestQuestionLine(t *testing.T) {
	at := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	v := &volumeSet{questions: testLog(t, &at)}
	for _, op := range []string{servwire.OpHealth, servwire.OpHolders} {
		if a := v.handleQuestion(context.Background(), &servwire.Request{Op: op}); a.OK || a.Refusal != servwire.RefusalBadRequest {
			t.Fatalf("%s: %+v", op, a)
		}
	}
	v.noAdmin = true
	for _, op := range []string{servwire.OpHealth, servwire.OpProcesses, servwire.OpHolders, servwire.OpEvents, servwire.OpLockedFile, servwire.OpVMs} {
		if a := v.handle(context.Background(), &servwire.Request{Op: op}, 0); a.Refusal != servwire.RefusalSwitchedOff {
			t.Fatalf("%s: %+v", op, a)
		}
	}
	v.refused(context.Background(), `C:\private\name.txt`, servwire.RefusalBadRequest, 0)
	v.refused(context.Background(), "", servwire.RefusalBadRequest, 0)
	v.refused(context.Background(), servwire.OpSizes, servwire.RefusalBadRequest, 0)
	data, err := os.ReadFile(filepath.Join(v.questions.dir, "20261223.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	rows := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(rows) != 10 || strings.ContainsAny(string(data), `\/`) {
		t.Fatalf("%d lines:\n%s", len(rows), data)
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(rows[0]), &m); err != nil || len(m) != 4 ||
		m["t"] != "2026-12-23T10:00:00Z" || m["kind"] != "health" || m["outcome"] != "bad-request" || m["program"] != "unknown (0)" {
		t.Fatalf("%v %s", err, rows[0])
	}
	if !strings.Contains(rows[8], `"kind":"unknown"`) || !strings.Contains(rows[9], `"kind":"bad-request"`) {
		t.Fatalf("%s", data)
	}
	var out bytes.Buffer
	if err := printQuestions(v.questions.dir, true, &out); err != nil {
		t.Fatal(err)
	}
	var back []questionLine
	if err := json.Unmarshal(out.Bytes(), &back); err != nil || len(back) != 10 {
		t.Fatalf("%v: %s", err, out.String())
	}
}

func TestQuestionsKeptDays(t *testing.T) {
	at := time.Date(2026, 12, 23, 23, 59, 0, 0, time.UTC)
	dir := t.TempDir()
	for _, name := range []string{"20261208.jsonl", "20261209.jsonl", "20261201.over", "other.txt"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	has := func(name string) bool {
		_, err := os.Stat(filepath.Join(dir, name))
		return err == nil
	}
	l, err := openQuestionLog(dir, clock(&at))
	if err != nil {
		t.Fatal(err)
	}
	if has("20261208.jsonl") || has("20261201.over") || !has("20261209.jsonl") || !has("other.txt") {
		t.Fatal("wrong files at the start")
	}
	at = at.Add(2 * time.Minute)
	if err := l.add("health", "p (1)", "answered"); err != nil {
		t.Fatal(err)
	}
	if has("20261209.jsonl") || !has("20261224.jsonl") {
		t.Fatal("wrong files at the change of the day")
	}
}

func TestQuestionsLimit(t *testing.T) {
	if questionLimit != 5*1024*1024 {
		t.Fatal(questionLimit)
	}
	at := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	l := testLog(t, &at)
	l.limit = 600
	written, lost := 0, 0
	for i := range 12 {
		if err := l.add("health", fmt.Sprintf("p (%d)", i), "answered"); err == nil {
			written++
		} else {
			lost++
		}
	}
	data, err := os.ReadFile(filepath.Join(l.dir, "20261223.jsonl"))
	if err != nil || written == 0 || lost < 2 || len(data) > 600 || strings.Count(string(data), outcomeFull) != 1 {
		t.Fatalf("%v, %d written, %d lost:\n%s", err, written, lost, data)
	}
	at = at.AddDate(0, 0, 1)
	if err := l.add("health", "p (1)", "answered"); err != nil {
		t.Fatal(err)
	}
	next, err := os.ReadFile(filepath.Join(l.dir, "20261224.jsonl"))
	if err != nil || !strings.Contains(string(next), fmt.Sprintf(`"skipped":%d`, lost)) {
		t.Fatalf("%v: %s", err, next)
	}
}

func TestQuestionWithoutLogIsRefused(t *testing.T) {
	at := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	v := &volumeSet{questions: testLog(t, &at), noAdmin: true}
	// A folder in the place of the day's file cannot be written.
	if err := os.Mkdir(filepath.Join(v.questions.dir, "20261223.jsonl"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, set := range []*volumeSet{v, {}} {
		if a := set.handleQuestion(context.Background(), &servwire.Request{Op: servwire.OpEvents}); a.Refusal != servwire.RefusalFailed {
			t.Errorf("%+v", a)
		}
	}
}

func TestOutsideTheListThroughAPipe(t *testing.T) {
	at := time.Now()
	v := &volumeSet{questions: testLog(t, &at)}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	name := fmt.Sprintf(`\\.\pipe\filedoserv-test-%d-%d`, os.Getpid(), at.UnixNano())
	listener, err := servwire.ListenForTest(name, user.User.Sid.String())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	server := &servwire.Server{Handle: v.handle, Refused: v.refused}
	go server.Serve(ctx, listener)
	cases := []struct{ line, kind string }{
		{`{"protocol":1,"op":"delete","path":"C:\\x"}`, "unknown"},
		{`not JSON`, "bad-request"},
		{`{"protocol":1,"op":"health","path":"C:\\x"}`, "health"},
		{`{"protocol":1,"op":"holders"}`, "holders"},
	}
	for i, c := range cases {
		conn, err := winio.DialPipeAccessImpLevel(ctx, name, windows.GENERIC_READ|windows.GENERIC_WRITE, winio.PipeImpLevelIdentification)
		if err != nil {
			t.Fatal(err)
		}
		conn.SetDeadline(time.Now().Add(2 * time.Second))
		if _, err := conn.Write([]byte(c.line + "\n")); err != nil {
			t.Fatal(err)
		}
		buf := make([]byte, 256)
		n, err := conn.Read(buf)
		conn.Close()
		if err != nil || !strings.Contains(string(buf[:n]), `"refusal":"bad-request"`) {
			t.Fatalf("%s: %q %v", c.line, buf[:n], err)
		}
		lines, _, err := readQuestions(v.questions.dir)
		if err != nil || len(lines) != i+1 || lines[i].Kind != c.kind ||
			!strings.HasSuffix(lines[i].Program, fmt.Sprintf(" (%d)", os.Getpid())) || strings.HasPrefix(lines[i].Program, "unknown") {
			t.Fatalf("%s: %+v %v", c.line, lines, err)
		}
	}
}

func TestQuestionsSwitchAndWords(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run([]string{"questions"}, &out, &errOut, false); code != exitPermission {
		t.Errorf("without rights: %d", code)
	}
	for _, args := range [][]string{{"questions", "x"}, {"questions", "--json", "x"}, {"install", "--no-admin-queries", "--no-admin-queries"}} {
		if code := run(args, &out, &errOut, true); code != exitUsage {
			t.Errorf("%v: %d", args, code)
		}
	}
	if c, err := parse([]string{"install", "--no-admin-queries"}); err != nil || !c.noAdmin {
		t.Errorf("%+v %v", c, err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, configName), []byte(`{"account":"S-1-5-21-1"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if c, err := readConfig(dir); err != nil || c.NoAdminQueries {
		t.Errorf("older config: %+v %v", c, err)
	}
	if err := writeConfig(dir, config{Account: "S", NoAdminQueries: true}); err != nil {
		t.Fatal(err)
	}
	if c, err := readConfig(dir); err != nil || !c.NoAdminQueries {
		t.Errorf("stored switch: %+v %v", c, err)
	}
	for _, off := range []bool{false, true} {
		s := (&volumeSet{noAdmin: off}).status()
		var text, js bytes.Buffer
		if err := printStatus(s, false, &text); err != nil {
			t.Fatal(err)
		}
		if err := printStatus(s, true, &js); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(text.String(), "Administrator queries: "+onOff(!off)) ||
			!strings.Contains(js.String(), fmt.Sprintf(`"adminQueries": %v`, !off)) {
			t.Errorf("status: %s %s", text.String(), js.String())
		}
	}
}
