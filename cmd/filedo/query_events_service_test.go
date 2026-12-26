//go:build windows

package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"filedo/servwire"
	"filedo/winevents"

	"golang.org/x/sys/windows"
)

func TestRefusedLogAskedOfService(t *testing.T) {
	o, err := parseQueryEventsArgs([]string{"--log", "X/Operational", "--level", "Error", "--id", "7"}, time.Now(), time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	for name, handle := range map[string]servwire.Handler{
		"answered": func(_ context.Context, req *servwire.Request, _ windows.Token) *servwire.Answer {
			if req.Channel != "X/Operational" || len(req.Levels) != 1 || len(req.EventIDs) != 1 {
				return servwire.Refuse(servwire.RefusalFailed)
			}
			return &servwire.Answer{OK: true, Events: &servwire.Events{Truncated: true,
				Events: []winevents.Event{{Log: req.Channel, Time: "2026-12-23T10:00:00Z"}}}}
		},
		"refused": func(context.Context, *servwire.Request, windows.Token) *servwire.Answer {
			return servwire.Refuse(servwire.RefusalNotAllowed)
		},
		"noService": nil,
	} {
		t.Run(name, func(t *testing.T) {
			pipeOfProcesses(t, handle)
			found, more, err := askEvents("X/Operational", o)
			if name == "answered" {
				if err != nil || !more || len(found) != 1 || found[0].At.IsZero() {
					t.Fatalf("%+v %v %v", found, more, err)
				}
			} else if !errors.Is(err, windows.ERROR_ACCESS_DENIED) || found != nil {
				t.Fatalf("%+v %v", found, err)
			}
		})
	}
}
