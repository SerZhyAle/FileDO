//go:build windows

package main

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestQueryEventsFutureToClock(t *testing.T) {
	loc := time.FixedZone("UTC+2", 2*3600)
	now := time.Date(2026, 12, 28, 10, 11, 0, 0, loc)

	// Bare HH:mm --to still ahead today clamps to now when --from is earlier today.
	for _, tc := range []struct {
		name     string
		now      time.Time
		args     []string
		wantFrom time.Time
		wantTo   time.Time
	}{
		{
			name:     "far future HH:mm",
			now:      now,
			args:     []string{"--from", "10:00", "--to", "23:00"},
			wantFrom: time.Date(2026, 12, 28, 10, 0, 0, 0, loc),
			wantTo:   now,
		},
		{
			name:     "near future HH:mm",
			now:      time.Date(2026, 12, 28, 10, 10, 0, 0, loc),
			args:     []string{"--from", "09:55", "--to", "10:12"},
			wantFrom: time.Date(2026, 12, 28, 9, 55, 0, 0, loc),
			wantTo:   time.Date(2026, 12, 28, 10, 10, 0, 0, loc),
		},
		{
			name:     "next minute with seconds",
			now:      time.Date(2026, 12, 28, 10, 10, 30, 0, loc),
			args:     []string{"--from", "10:10", "--to", "10:11"},
			wantFrom: time.Date(2026, 12, 28, 10, 10, 0, 0, loc),
			wantTo:   time.Date(2026, 12, 28, 10, 10, 30, 0, loc),
		},
		{
			name:     "trimmed whitespace",
			now:      now,
			args:     []string{"--from", " 10:00 ", "--to", " 23:00 "},
			wantFrom: time.Date(2026, 12, 28, 10, 0, 0, 0, loc),
			wantTo:   now,
		},
		{
			name:     "full-date from today with future HH:mm to",
			now:      now,
			args:     []string{"--from", "2026-12-28 10:00", "--to", "23:00"},
			wantFrom: time.Date(2026, 12, 28, 10, 0, 0, 0, loc),
			wantTo:   now,
		},
		{
			name:     "now in UTC across midnight in loc",
			now:      time.Date(2026, 12, 27, 22, 15, 0, 0, time.UTC),
			args:     []string{"--from", "00:05", "--to", "23:00"},
			wantFrom: time.Date(2026, 12, 28, 0, 5, 0, 0, loc),
			wantTo:   time.Date(2026, 12, 28, 0, 15, 0, 0, loc),
		},
		{
			name:     "both HH:mm in yesterday stay yesterday",
			now:      now,
			args:     []string{"--from", "22:00", "--to", "23:00"},
			wantFrom: time.Date(2026, 12, 27, 22, 0, 0, 0, loc),
			wantTo:   time.Date(2026, 12, 27, 23, 0, 0, 0, loc),
		},
		{
			name:     "only --to in future stays yesterday",
			now:      now,
			args:     []string{"--to", "23:00"},
			wantFrom: time.Date(2026, 12, 26, 23, 0, 0, 0, loc),
			wantTo:   time.Date(2026, 12, 27, 23, 0, 0, 0, loc),
		},
		{
			name:     "overnight range stays unchanged",
			now:      now,
			args:     []string{"--from", "23:00", "--to", "01:00"},
			wantFrom: time.Date(2026, 12, 27, 23, 0, 0, 0, loc),
			wantTo:   time.Date(2026, 12, 28, 1, 0, 0, 0, loc),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseQueryEventsArgs(tc.args, tc.now, loc)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !got.match.From.Equal(tc.wantFrom) || !got.match.To.Equal(tc.wantTo) {
				t.Fatalf("got %v..%v, want %v..%v", got.match.From, got.match.To, tc.wantFrom, tc.wantTo)
			}
		})
	}

	// Refused pairs still exit 10 and include the resolved local date and time for both bounds.
	for _, tc := range []struct {
		name     string
		args     []string
		wantFrom string
		wantTo   string
	}{
		{
			name:     "same day reversed past times",
			args:     []string{"--from", "10:00", "--to", "09:00"},
			wantFrom: "2026-12-28 10:00:00",
			wantTo:   "2026-12-28 09:00:00",
		},
		{
			name:     "both wrapped to yesterday reversed",
			args:     []string{"--from", "23:00", "--to", "22:00"},
			wantFrom: "2026-12-27 23:00:00",
			wantTo:   "2026-12-27 22:00:00",
		},
		{
			name:     "future full-date from with future HH:mm to",
			args:     []string{"--from", "2026-12-28 10:15", "--to", "23:00"},
			wantFrom: "2026-12-28 10:15:00",
			wantTo:   "2026-12-27 23:00:00",
		},
		{
			name:     "full-date reversed",
			args:     []string{"--from", "2026-12-23 10:00", "--to", "2026-12-23 09:00"},
			wantFrom: "2026-12-23 10:00:00",
			wantTo:   "2026-12-23 09:00:00",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseQueryEventsArgs(tc.args, now, loc)
			if code := failureExitCode(err); code != 10 {
				t.Fatalf("exit %d, want 10 (err=%v)", code, err)
			}
			msg := err.Error()
			want := fmt.Sprintf("query events: --from must not be after --to (resolved --from %s, --to %s)", tc.wantFrom, tc.wantTo)
			if !strings.Contains(msg, want) {
				t.Fatalf("error %q does not contain %q", msg, want)
			}
		})
	}
}
