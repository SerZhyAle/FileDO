//go:build windows

package main

import (
	"context"
	"os"
	"testing"

	"filedo/servwire"

	"golang.org/x/sys/windows"
)

func TestDriveHealth_AsksTheServiceOnlyWhenRefused(t *testing.T) {
	hours := uint64(34302)
	asked, answer := 0, true
	pipe := serveIndex(t, func(_ context.Context, req *servwire.Request, _ windows.Token) *servwire.Answer {
		asked++
		if req.Op != servwire.OpHealth || req.Drive != "D:" {
			t.Errorf("asked %+v", req)
		}
		if !answer {
			return servwire.Refuse(servwire.RefusalSwitchedOff)
		}
		return &servwire.Answer{OK: true, Health: &DriveHealthCounters{Status: HealthStatusOK,
			Source: "windows-storage", PowerOnHours: &hours, Note: driveHealthNote}}
	})
	original := askIndexService
	t.Cleanup(func() { askIndexService = original })
	own := func() *DriveHealthCounters {
		return &DriveHealthCounters{Status: HealthStatusRequiresAdmin, Message: healthMsgRequiresAdmin, Note: driveHealthNote}
	}
	to := func(name string) {
		client := servwire.NewClientAt(name, func() (uint32, error) { return uint32(os.Getpid()), nil })
		askIndexService = func(ctx context.Context, req servwire.Request) (*servwire.Answer, error) {
			return client.Call(ctx, req)
		}
	}

	to(pipe)
	if got := askHealth(`D:\`, own()); got.PowerOnHours == nil || *got.PowerOnHours != hours {
		t.Fatalf("answered: %+v", got)
	}
	ok := &DriveHealthCounters{Status: HealthStatusOK}
	if askHealth(`D:\`, ok) != ok || asked != 1 {
		t.Fatalf("asked without a refusal (%d)", asked)
	}
	answer = false
	refused := own()
	if got := askHealth(`D:\`, refused); got != refused || got.DisplayMessage() != healthMsgRequiresAdmin || asked != 2 {
		t.Fatalf("refused: %+v (%d)", got, asked)
	}
	to(`\\.\pipe\filedo-test-nobody-serves`)
	silent := own()
	if got := askHealth(`D:\`, silent); got != silent || got.DisplayMessage() != healthMsgRequiresAdmin {
		t.Fatalf("no service: %+v", got)
	}
}
