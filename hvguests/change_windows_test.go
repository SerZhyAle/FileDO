package hvguests

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestApply(t *testing.T) {
	ctx := context.Background()
	answers := func(out string, err error) scriptRunner {
		return func(context.Context, string) (string, error) { return out, err }
	}

	o := apply(ctx, answers(`{"name":"A","id":"1","was":"Running","state":"Saved","changed":true}`, nil), ChangeSave, "A", time.Minute)
	if o.Exit != 0 || o.Was != "Running" || o.State != "Saved" || !o.Changed || o.TimedOut {
		t.Errorf("save: %+v", o)
	}
	if o = apply(ctx, answers("not json", nil), ChangeSave, "A", time.Minute); o.Exit == 0 {
		t.Errorf("an unreadable answer must fail: %+v", o)
	}
	if o = apply(ctx, answers("boom\nat line 4", errors.New("x")), ChangeSave, "A", time.Minute); o.Exit != 1 || o.Text != "boom" {
		t.Errorf("failure: %+v", o)
	}

	// The wait runs out: the state is read again.
	calls := 0
	late := func(c context.Context, script string) (string, error) {
		calls++
		if calls == 1 {
			<-c.Done()
			return "", c.Err()
		}
		if strings.Contains(script, "Save-VM") {
			t.Error("the second script changes the guest again")
		}
		return `[{"name":"A","id":"1","state":"Saving"}]`, nil
	}
	o = apply(ctx, late, ChangeSave, "A", 20*time.Millisecond)
	if o.Exit != 0 || !o.TimedOut || o.State != "Saving" || calls != 2 {
		t.Errorf("timeout: %+v calls=%d", o, calls)
	}
}

// The wrapper keeps a script's own exit code and gives a thrown message.
func TestRunScriptExits(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	_, err := runScript(ctx, "exit 83")
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != ExitNoGuest {
		t.Errorf("exit 83: %v", err)
	}
	out, err := runScript(ctx, "throw 'the guest is Off'")
	if o := failed(err, out); err == nil || o.Exit != 1 || o.Text != "the guest is Off" {
		t.Errorf("throw: %+v %v", failed(err, out), err)
	}
}
