//go:build windows

package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"filedo/servwire"
	"filedo/winevents"
)

func eventsRequest(channel string) *servwire.Request {
	from, to := time.Now().Add(-time.Hour), time.Now()
	return &servwire.Request{Op: servwire.OpEvents, Channel: channel, From: &from, To: &to, Limit: winevents.MaxLimit}
}

// fakeLogs returns n entries of one log and spells its name as canon says.
func fakeLogs(canon string, n int, text string, read *int) eventLogs {
	return eventLogs{
		name: func(string) (string, error) { return canon, nil },
		read: func(context.Context, string, string, int) ([]winevents.Event, bool, error) {
			*read++
			out := make([]winevents.Event, n)
			for i := range out {
				out[i] = winevents.Event{Log: canon, Message: text}
			}
			return out, false, nil
		},
	}
}

func TestEventsRefusedChannels(t *testing.T) {
	// One name for every row of the table.
	for _, channel := range []string{"Security", "ForwardedEvents", "Microsoft-Windows-Security-Auditing", "X/Security", "X/Audit",
		"X-Crypto-DPAPI/Operational", "Microsoft-Windows-CAPI2/Operational", "Microsoft-Windows-LiveId/Operational", "Microsoft-Windows-SAMLIB/Operational"} {
		for _, name := range []string{channel, strings.ToUpper(channel), strings.ToLower(channel)} {
			read := 0
			v := &volumeSet{logs: fakeLogs(name, 1, "", &read)}
			if a := v.events(context.Background(), eventsRequest(name)); a.Refusal != servwire.RefusalNotAllowed || read != 0 {
				t.Errorf("%s: %+v, read %d", name, a, read)
			}
			// Judged by the name Windows returns, not only by the asked one.
			if a := v.events(context.Background(), eventsRequest("Other")); a.Refusal != servwire.RefusalNotAllowed || read != 0 {
				t.Errorf("returned %s: %+v, read %d", name, a, read)
			}
		}
	}
}

func TestEventsLimits(t *testing.T) {
	read := 0
	v := &volumeSet{logs: fakeLogs("System", winevents.MaxLimit+5, "x", &read)}
	a := v.events(context.Background(), eventsRequest("System"))
	if !a.OK || len(a.Events.Events) != winevents.MaxLimit || !a.Events.Truncated {
		t.Fatalf("count: %+v", a.Refusal)
	}
	v.logs = fakeLogs("System", 1000, strings.Repeat("y", 8000), &read)
	a = v.events(context.Background(), eventsRequest("System"))
	if n := len(a.Events.Events); !a.Events.Truncated || n == 0 || n*8000 > servwire.MaxEventBytes {
		t.Fatalf("bytes: %d entries", n)
	}
}

func TestEventsReadAndMask(t *testing.T) {
	// Windows' own logs: the spelling, a file name, and the rewrite of a real text.
	if name, err := winevents.ChannelName("sYsTeM"); err != nil || name != "System" {
		t.Fatalf("%q, %v", name, err)
	}
	v := &volumeSet{}
	if a := v.events(context.Background(), eventsRequest("nothing.evtx")); a.Refusal != servwire.RefusalNotFound {
		t.Errorf("file name: %+v", a)
	}
	filter, err := winevents.Filter{From: time.Now().AddDate(0, 0, -90), To: time.Now()}.Query()
	if err != nil {
		t.Fatal(err)
	}
	r := winevents.NewReader(func(string) string { return "masked" })
	defer r.Close()
	found, _, err := r.Read(context.Background(), "System", filter, 2)
	if err != nil || len(found) == 0 || found[0].Message != "masked" {
		t.Fatalf("%+v, %v", found, err)
	}
}
