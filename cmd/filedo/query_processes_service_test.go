//go:build windows

package main

import (
	"context"
	"reflect"
	"testing"

	"filedo/servwire"

	"golang.org/x/sys/windows"
)

// pipeOfProcesses serves handle on a pipe of the test's own and points the
// client at it; a nil handle is a computer without the service.
func pipeOfProcesses(t *testing.T, handle servwire.Handler) {
	t.Helper()
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	name := `\\.\pipe\FileDOServTest-` + t.Name()
	pid := windows.GetCurrentProcessId()
	if handle != nil {
		l, err := servwire.ListenForTest(name, user.User.Sid.String())
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			defer close(done)
			_ = (&servwire.Server{Handle: handle}).Serve(ctx, l)
		}()
		t.Cleanup(func() { cancel(); <-done })
	}
	old := askIndexService
	t.Cleanup(func() { askIndexService = old })
	askIndexService = func(ctx context.Context, req servwire.Request) (*servwire.Answer, error) {
		return servwire.NewClientAt(name, func() (uint32, error) { return pid, nil }).Call(ctx, req)
	}
}

func unreadProcesses() []queryProcess {
	return []queryProcess{{PID: 0, Name: "[System Process]"},
		{PID: 8, Name: "a.exe", Path: `C:\own.exe`}, {PID: 12, Name: "b.exe"},
		{PID: 16, Name: "c.exe", Path: `C:\c.exe`, StartedAt: "x", CommandLine: "c"}}
}

func TestProcessDetailsFilledByService(t *testing.T) {
	var asked []servwire.ProcessRef
	pipeOfProcesses(t, func(_ context.Context, req *servwire.Request, _ windows.Token) *servwire.Answer {
		asked = req.Processes
		return &servwire.Answer{OK: true, Processes: []servwire.Process{
			{PID: 8, Path: `C:\theirs.exe`, CommandLine: "a -p ***"}, {PID: 12, Refused: true}}}
	})
	items := unreadProcesses()
	askProcessDetails(items)
	if len(asked) != 2 || asked[0].PID != 8 || asked[1].Name != "b.exe" {
		t.Fatalf("asked %+v", asked)
	}
	if items[1].Path != `C:\own.exe` || items[1].CommandLine != "a -p ***" || items[1].DetailsRefused {
		t.Errorf("filled: %+v", items[1])
	}
	if !items[2].DetailsRefused || items[3].DetailsRefused || items[0].DetailsRefused {
		t.Errorf("refused: %+v", items)
	}
}

func TestProcessDetailsStayWithoutAnswer(t *testing.T) {
	for name, handle := range map[string]servwire.Handler{
		"refused": func(context.Context, *servwire.Request, windows.Token) *servwire.Answer {
			return servwire.Refuse(servwire.RefusalSwitchedOff)
		},
		"noService": nil,
	} {
		t.Run(name, func(t *testing.T) {
			pipeOfProcesses(t, handle)
			items, want := unreadProcesses(), unreadProcesses()
			left := askProcessDetails(items)
			if left != 2 || processDetailsNote(left, len(items), false) == "" || processDetailsNote(left, len(items), true) != "" {
				t.Errorf("note: %d left", left)
			}
			for i := range items {
				if !reflect.DeepEqual(items[i], want[i]) {
					t.Errorf("changed: %+v", items[i])
				}
			}
		})
	}
}
