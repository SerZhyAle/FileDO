//go:build windows

package main

import (
	"errors"
	"testing"
	"time"
)

func TestHousekeepingTakesTurns(t *testing.T) {
	dir := t.TempDir()
	state := func() (string, error) { return dir, nil }
	now := time.Now()
	for _, c := range []struct {
		what string
		args []string
		at   time.Duration
		want bool
	}{
		{"the first start", []string{"list", "x"}, 0, true},
		{"a reading command soon after it", []string{"read-text", "x"}, 3 * time.Second, false},
		{"any other command always", []string{"undo"}, 4 * time.Second, true},
		{"a path as the first word", []string{`C:\x`, "info"}, 4 * time.Second, true},
		{"no word", nil, 4 * time.Second, true},
		{"its mark counts for reading commands", []string{"list"}, 13 * time.Second, false},
		{"ten seconds later", []string{"list"}, 15 * time.Second, true},
		{"a clock set back", []string{"list"}, -time.Hour, true},
		{"and again soon after", []string{"list"}, time.Second - time.Hour, false},
	} {
		if got := housekeepingDue(c.args, state, now.Add(c.at)); got != c.want {
			t.Errorf("%s: %v", c.what, got)
		}
	}
	if !housekeepingDue([]string{"list"}, func() (string, error) { return "", errors.New("no folder") }, now) {
		t.Error("without a state folder every start tidies up")
	}
}
