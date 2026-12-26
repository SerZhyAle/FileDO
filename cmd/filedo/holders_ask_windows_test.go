//go:build windows

package main

import (
	"context"
	"os"
	"slices"
	"testing"

	"filedo/fileholders"
	"filedo/servwire"

	"golang.org/x/sys/windows"
)

func TestHolders_AsksTheServiceForTheRefused(t *testing.T) {
	pipe := serveIndex(t, func(_ context.Context, req *servwire.Request, _ windows.Token) *servwire.Answer {
		if req.Op != servwire.OpHolders {
			t.Errorf("asked %+v", req)
		}
		if req.Path == `C:\no` {
			return servwire.Refuse(servwire.RefusalNotAllowed)
		}
		return &servwire.Answer{OK: true, Holders: []fileholders.Holder{{PID: 1, Name: "known"}, {PID: 2, Name: "new"}}}
	})
	original := askIndexService
	t.Cleanup(func() { askIndexService = original })
	to := func(name string) {
		client := servwire.NewClientAt(name, func() (uint32, error) { return uint32(os.Getpid()), nil })
		askIndexService = func(ctx context.Context, req servwire.Request) (*servwire.Answer, error) {
			return client.Call(ctx, req)
		}
	}
	known := []fileholders.Holder{{PID: 1, Name: "known"}}

	to(pipe)
	got, left := askHolders(known, []string{`C:\no`, `C:\yes`})
	if len(got) != 2 || got[1].PID != 2 || !slices.Equal(left, []string{`C:\no`}) {
		t.Fatalf("%+v, left %q", got, left)
	}
	to(`\\.\pipe\filedo-test-nobody-serves`)
	got, left = askHolders(known, []string{`C:\a`, `C:\b`})
	if len(got) != 1 || !slices.Equal(left, []string{`C:\a`, `C:\b`}) {
		t.Fatalf("no service: %+v, left %q", got, left)
	}
}
