//go:build windows

package main

import (
	"context"
	"testing"
	"time"

	"filedo/drivehealth"
	"filedo/servwire"
)

func TestHealthIsAnsweredAndNoted(t *testing.T) {
	at := time.Date(2026, 12, 23, 12, 0, 0, 0, time.Local)
	v := &volumeSet{questions: testLog(t, &at)}
	var root string
	v.readHealth = func(_ context.Context, r string) *drivehealth.Counters {
		root = r
		return &drivehealth.Counters{Status: drivehealth.StatusOK}
	}
	a := v.handleQuestion(context.Background(), &servwire.Request{Op: servwire.OpHealth, Drive: "D:"})
	if !a.OK || a.Health == nil || root != `D:\` {
		t.Fatalf("answer %+v for %q", a, root)
	}
	lines, _, err := readQuestions(v.questions.dir)
	if err != nil || len(lines) != 1 || lines[0].Outcome != outcomeAnswered || lines[0].Kind != servwire.OpHealth {
		t.Fatalf("log %+v, %v", lines, err)
	}
}
