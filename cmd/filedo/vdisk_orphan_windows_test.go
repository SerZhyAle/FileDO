package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// The block server ends with a mounting command that died before it recorded
// the mount, and records the mount itself when the disk came up all the same.
func TestVdStarterWatch(t *testing.T) {
	const step = "vd-77-1"
	ok, _ := json.Marshal(vdResult{OK: true, Session: "s", Letter: "Q:"})
	failed, _ := json.Marshal(vdResult{Error: "stopped"})
	cases := []struct {
		name         string
		files        map[string]string
		recorded     bool
		active       bool
		elevated     bool
		goneFor      time.Duration
		recordFails  bool
		done, giveUp bool
		records      int
		left         []string
	}{
		{name: "recorded", recorded: true, active: true, done: true},
		{name: "no step was started", done: true, giveUp: true},
		{name: "the step works", files: map[string]string{vdStepRunning: ""}, active: true, left: []string{vdStepRunning, ".result.json.cancel"}},
		{name: "the step works, asked before", files: map[string]string{vdStepRunning: ""}, goneFor: time.Minute, left: []string{vdStepRunning}},
		{name: "the step died with an elevated command", files: map[string]string{vdStepRunning: ""}, elevated: true, active: true, done: true, giveUp: true},
		{name: "the step never read its request", files: map[string]string{vdStepRunning: "", ".request.json": "{}"}, goneFor: 10 * time.Second, done: true, giveUp: true},
		{name: "the step gave no answer", files: map[string]string{vdStepRunning: ""}, goneFor: 4 * time.Minute, done: true, giveUp: true},
		{name: "the step rolled back", files: map[string]string{vdStepRunning: "", ".result.json": string(failed)}, done: true, giveUp: true},
		{name: "the disk is up", files: map[string]string{vdStepRunning: "", ".result.json": string(ok)}, active: true, done: true, records: 1},
		{name: "the disk went away again", files: map[string]string{vdStepRunning: "", ".result.json": string(ok)}, done: true, giveUp: true},
		{name: "the answer is half written", files: map[string]string{vdStepRunning: "", ".result.json": `{"ok":`}, active: true, left: []string{vdStepRunning, ".result.json", ".result.json.cancel"}},
		{name: "the state is locked", files: map[string]string{vdStepRunning: "", ".result.json": string(ok)}, active: true, recordFails: true, records: 1, left: []string{vdStepRunning, ".result.json", ".result.json.cancel"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			other := filepath.Join(dir, "vd-771-1"+vdStepRunning)
			if err := os.WriteFile(other, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			for ext, text := range c.files {
				if err := os.WriteFile(filepath.Join(dir, step+ext), []byte(text), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			ended, err := windows.CreateEvent(nil, 1, 1, nil) // signalled, as an ended process is
			if err != nil {
				t.Fatal(err)
			}
			records := 0
			w := &vdStarterWatch{handle: ended, pid: 77, dir: dir, elevated: c.elevated, logf: t.Logf,
				recorded: func() bool { return c.recorded },
				record: func(vdResult) error {
					records++
					if c.recordFails {
						return errors.New("locked")
					}
					return nil
				}}
			if c.goneFor > 0 {
				w.goneAt = time.Now().Add(-c.goneFor)
			}
			if done, giveUp := w.check(c.active); done != c.done || giveUp != c.giveUp || records != c.records {
				t.Errorf("done %v giveUp %v records %d", done, giveUp, records)
			}
			entries, _ := os.ReadDir(dir)
			want := map[string]bool{filepath.Base(other): true}
			for _, ext := range c.left {
				want[step+ext] = true
			}
			if c.name == "the step gave no answer" { // it may still come to read the cancel
				want[step+".result.json.cancel"] = false
			}
			for _, e := range entries {
				if !want[e.Name()] {
					t.Errorf("left behind: %s", e.Name())
				}
				delete(want, e.Name())
			}
			for n, must := range want {
				if must {
					t.Errorf("gone: %s", n)
				}
			}
		})
	}
	running, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(running)
	w := &vdStarterWatch{handle: running, pid: 77, dir: t.TempDir(), recorded: func() bool { t.Error("asked while the command runs"); return false }}
	if done, giveUp := w.check(true); done || giveUp {
		t.Error("the watch ended while the command runs")
	}
}
