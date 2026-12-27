//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"filedo/hvguests"
	"filedo/servwire"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// A state change is made only while the calling account's own switch is on and
// only when its line is written first; no line holds the guest's name
// (FILEDO-1440).
func TestGuestChange(t *testing.T) {
	at := time.Now()
	v := &volumeSet{questions: testLog(t, &at)}
	allowed, ran := false, 0
	v.ownerSwitch = func(windows.Token) bool { return allowed }
	v.applyGuest = func(_ context.Context, op, name string, wait time.Duration) hvguests.Outcome {
		ran++
		if op != hvguests.ChangeSave || name != "SECRETGUEST" || wait != 90*time.Second {
			t.Errorf("apply(%q, %q, %v)", op, name, wait)
		}
		return hvguests.Outcome{Change: hvguests.Change{Name: name, State: "Saved", Changed: true}}
	}
	req := &servwire.Request{Op: servwire.OpVMChange, Guest: "SECRETGUEST", Change: hvguests.ChangeSave, WaitSeconds: 90}

	if a := v.handle(context.Background(), req, 0); a.OK || a.Refusal != servwire.RefusalNotAllowed || ran != 0 {
		t.Fatalf("switch off: %+v ran=%d", a, ran)
	}
	allowed = true
	if a := v.handle(context.Background(), req, 0); !a.OK || a.VMChange == nil || a.VMChange.State != "Saved" || ran != 1 {
		t.Fatalf("switch on: %+v ran=%d", a, ran)
	}
	v.noAdmin = true
	if a := v.handle(context.Background(), req, 0); a.Refusal != servwire.RefusalSwitchedOff || ran != 1 {
		t.Errorf("admin queries off: %+v ran=%d", a, ran)
	}
	lines, _, err := readQuestions(v.questions.dir)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, l := range lines {
		got = append(got, l.Kind+" "+l.Outcome)
		if strings.Contains(l.Kind+l.Outcome+l.Program, "SECRETGUEST") {
			t.Errorf("the guest's name is in the log: %+v", l)
		}
	}
	want := []string{"vm-save not-allowed", "vm-save asked", "vm-save answered", "vm-change switched-off"}
	if !slices.Equal(got, want) {
		t.Errorf("log = %q, want %q", got, want)
	}

	v.noAdmin, v.questions = false, nil
	if a := v.handle(context.Background(), req, 0); a.OK || a.Refusal != servwire.RefusalFailed || ran != 1 {
		t.Errorf("no log, no change: %+v ran=%d", a, ran)
	}
}

// The switch is read in the hive of the account of the token; no token is off.
func TestCallerSwitchOn(t *testing.T) {
	old := switchKeyPath
	switchKeyPath = fmt.Sprintf(`Software\FileDO-test-serv-%d-%d`, os.Getpid(), time.Now().UnixNano())
	t.Cleanup(func() {
		_ = registry.DeleteKey(registry.CURRENT_USER, switchKeyPath)
		switchKeyPath = old
	})
	var token windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY, &token); err != nil {
		t.Fatal(err)
	}
	defer token.Close()
	if callerSwitchOn(token) {
		t.Fatal("on without the value")
	}
	k, _, err := registry.CreateKey(registry.CURRENT_USER, switchKeyPath, registry.SET_VALUE)
	if err != nil {
		t.Fatal(err)
	}
	defer k.Close()
	for value, want := range map[uint32]bool{0: false, 1: true} {
		if err := k.SetDWordValue(hvguests.SwitchValue, value); err != nil {
			t.Fatal(err)
		}
		if callerSwitchOn(token) != want {
			t.Errorf("value %d: on = %v, want %v", value, !want, want)
		}
	}
	if callerSwitchOn(0) {
		t.Error("no token is off")
	}
}

// The guest list is answered and noted like every administrator question, and a
// failed read is a refusal (FILEDO-1107).
func TestGuestsQuestion(t *testing.T) {
	at := time.Now()
	v := &volumeSet{questions: testLog(t, &at)}
	v.readGuests = func(context.Context) ([]hvguests.Guest, error) {
		return []hvguests.Guest{{Name: "STAGING", State: "Off"}}, nil
	}
	req := &servwire.Request{Op: servwire.OpVMs}
	a := v.handleQuestion(context.Background(), req)
	if !a.OK || a.VMs == nil || len(a.VMs.Guests) != 1 {
		t.Fatalf("answer = %+v", a)
	}
	v.readGuests = func(context.Context) ([]hvguests.Guest, error) { return nil, errors.New("no") }
	if a := v.handleQuestion(context.Background(), req); a.OK || a.Refusal != servwire.RefusalFailed {
		t.Errorf("failed read: %+v", a)
	}
	lines, _, err := readQuestions(v.questions.dir)
	if err != nil || len(lines) != 2 || lines[0].Kind != servwire.OpVMs || lines[0].Outcome != outcomeAnswered {
		t.Errorf("log = %+v, %v", lines, err)
	}
}

// Nothing keeps an earlier list: a question after a change gives the new state
// (FILEDO-1558).
func TestGuestsQuestionAfterChange(t *testing.T) {
	at := time.Now()
	v := &volumeSet{questions: testLog(t, &at)}
	state := "Running"
	v.readGuests = func(context.Context) ([]hvguests.Guest, error) {
		return []hvguests.Guest{{Name: "STAGING", State: state}}, nil
	}
	v.ownerSwitch = func(windows.Token) bool { return true }
	v.applyGuest = func(_ context.Context, _, name string, _ time.Duration) hvguests.Outcome {
		state = "Saved"
		return hvguests.Outcome{Change: hvguests.Change{Name: name, State: state, Changed: true}}
	}
	list := &servwire.Request{Op: servwire.OpVMs}
	change := &servwire.Request{Op: servwire.OpVMChange, Guest: "STAGING", Change: hvguests.ChangeSave, WaitSeconds: 90}
	for i, want := range []string{"Running", "Saved"} {
		a := v.handle(context.Background(), list, 0)
		if !a.OK || a.VMs == nil || len(a.VMs.Guests) != 1 || a.VMs.Guests[0].State != want {
			t.Fatalf("question %d: %+v, want %s", i+1, a, want)
		}
		if a := v.handle(context.Background(), change, 0); !a.OK {
			t.Fatalf("change: %+v", a)
		}
	}
}
