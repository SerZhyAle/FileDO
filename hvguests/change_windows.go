package hvguests

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// SwitchOn reports whether the owner's switch is on under root and key: the
// DWORD SwitchValue equal to 1. It only reads; what cannot be read is off.
func SwitchOn(root registry.Key, key string) bool {
	k, err := registry.OpenKey(root, key, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	v, _, err := k.GetIntegerValue(SwitchValue)
	return err == nil && v == 1
}

// scriptRunner runs one script and returns its output; the error of a script
// that exits by itself is an *exec.ExitError.
type scriptRunner func(ctx context.Context, script string) (string, error)

// Apply changes the state of the one guest with that name with the rights of
// this process and waits up to wait for the new one. When the bound passes the
// request has already been made to the guest; the state seen then is read again
// and returned with TimedOut set. op must be one IsChange accepts.
func Apply(ctx context.Context, op, name string, wait time.Duration) Outcome {
	return apply(ctx, runScript, op, name, wait)
}

func apply(ctx context.Context, run scriptRunner, op, name string, wait time.Duration) Outcome {
	wctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	out, err := run(wctx, ChangeScript(op, name))
	if err != nil {
		if ctx.Err() == nil && errors.Is(wctx.Err(), context.DeadlineExceeded) {
			return seen(ctx, run, name)
		}
		return failed(err, out)
	}
	var o Outcome
	if json.Unmarshal([]byte(strings.TrimSpace(out)), &o.Change) != nil {
		return Outcome{Exit: 1, Text: "Hyper-V answered in a form FileDO cannot read"}
	}
	return o
}

// seen is the guest's state after the wait for a change ran out.
func seen(ctx context.Context, run scriptRunner, name string) Outcome {
	rctx, cancel := context.WithTimeout(ctx, readLimit)
	defer cancel()
	out, err := run(rctx, NameLine(name, true)+Prelude+ListBody)
	if err != nil {
		return failed(err, out)
	}
	guests, err := Parse(out)
	if err != nil {
		return Outcome{Exit: 1, Text: err.Error()}
	}
	if len(guests) != 1 {
		return Outcome{Exit: ExitAmbiguous}
	}
	g := guests[0]
	return Outcome{Change: Change{Name: g.Name, ID: g.ID, State: g.State, TimedOut: true}}
}

func failed(err error, out string) Outcome {
	o := Outcome{Exit: 1, Text: FirstLine(out)}
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() > 0 {
		o.Exit = exit.ExitCode()
	}
	if o.Text == "" {
		o.Text = err.Error()
	}
	return o
}

// runScript runs a script in Windows PowerShell, wrapped as the client wraps
// its own: any error ends the whole script, and its message is the output.
func runScript(ctx context.Context, script string) (string, error) {
	sys, err := windows.GetSystemDirectory()
	if err != nil {
		return "", err
	}
	wrapped := "$ErrorActionPreference = 'Stop'\n$ProgressPreference = 'SilentlyContinue'\n" +
		"[Console]::OutputEncoding = [System.Text.Encoding]::UTF8\n" +
		"try {\n" + script + "\n} catch {\n" +
		"[Console]::Error.WriteLine($_.Exception.Message)\nexit 1\n}\n"
	cmd := exec.CommandContext(ctx, filepath.Join(sys, `WindowsPowerShell\v1.0\powershell.exe`),
		"-NoProfile", "-NonInteractive", "-OutputFormat", "Text", "-Command", wrapped)
	cmd.WaitDelay = 5 * time.Second
	out, err := cmd.CombinedOutput()
	return strings.ReplaceAll(string(out), "\r", ""), err
}
