package main

import (
	"encoding/xml"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestTaskRegisterWeekly(t *testing.T) {
	p, err := parseTaskRegister([]string{"probe", "--daily", "06:00", "--days", "thu,Sunday", "--", "cmd.exe"})
	if err != nil {
		t.Fatalf("parseTaskRegister: %v", err)
	}
	out := p.xml("S-1-5-21-1-2-3-1001", time.Date(2026, 12, 27, 0, 0, 0, 0, time.UTC))
	if err := xml.Unmarshal([]byte(out), new(struct{})); err != nil {
		t.Fatalf("generated XML is invalid: %v\n%s", err, out)
	}
	if strings.Contains(out, "ScheduleByDay") || !strings.Contains(out, "<ScheduleByWeek>") ||
		!strings.Contains(out, "<Sunday />\n          <Thursday />") {
		t.Errorf("not a weekly schedule on Sunday and Thursday:\n%s", out)
	}
	if got := taskWeekdayNames(p.days); !slices.Equal(got, []string{"sunday", "thursday"}) {
		t.Errorf("days = %v", got)
	}
	for _, bad := range [][]string{
		{"--logon", "--days", "sunday"},
		{"--daily", "06:00", "--days", "funday"},
		{"--daily", "06:00", "--days", "sun,sunday"},
		{"--daily", "06:00", "--days", "sun,"},
		{"--daily", "06:00", "--days", "sun", "--days", "mon"},
	} {
		words := append(append([]string{"probe"}, bad...), "--", "cmd.exe")
		if _, err := parseTaskRegister(words); err == nil || failureExitCode(err) != 10 {
			t.Errorf("%v: want exit 10, got %v", bad, err)
		}
	}
}
