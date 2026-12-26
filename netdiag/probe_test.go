//go:build windows

package netdiag

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestParseHostPort(t *testing.T) {
	valid := []struct {
		raw  string
		host string
		port uint16
	}{
		{"80", "127.0.0.1", 80},
		{"65535", "127.0.0.1", 65535},
		{"localhost:8080", "localhost", 8080},
		{"127.0.0.1:443", "127.0.0.1", 443},
		{"[::1]:9000", "::1", 9000},
		{" 3000 ", "127.0.0.1", 3000},
	}
	for _, tc := range valid {
		got, err := ParseHostPort(tc.raw)
		if err != nil {
			t.Errorf("ParseHostPort(%q) unexpected error: %v", tc.raw, err)
			continue
		}
		if got.Host != tc.host || got.Port != tc.port {
			t.Errorf("ParseHostPort(%q) = (%s, %d), want (%s, %d)", tc.raw, got.Host, got.Port, tc.host, tc.port)
		}
	}

	invalid := []string{"", "   ", "0", "65536", ":80", "host:", "host:0", "host:65536", "host:abc", "[::1]:0", "example.com"}
	for _, raw := range invalid {
		if _, err := ParseHostPort(raw); err == nil {
			t.Errorf("ParseHostPort(%q) succeeded, want error", raw)
		}
	}
}

func TestProbePortsValidation(t *testing.T) {
	ctx := context.Background()
	if _, err := ProbePorts(ctx, nil, ProbeOptions{}); err == nil {
		t.Fatal("expected error for empty targets")
	}
	tooMany := make([]Target, MaxTargets+1)
	for i := range tooMany {
		tooMany[i] = Target{Host: "127.0.0.1", Port: 80}
	}
	if _, err := ProbePorts(ctx, tooMany, ProbeOptions{}); err == nil {
		t.Fatal("expected error for > MaxTargets")
	}
	if _, err := ProbePorts(ctx, []Target{{Host: "", Port: 80}}, ProbeOptions{}); err == nil {
		t.Fatal("expected error for empty host")
	}
	if _, err := ProbePorts(ctx, []Target{{Host: "127.0.0.1", Port: 0}}, ProbeOptions{}); err == nil {
		t.Fatal("expected error for port 0")
	}
}

func TestProbePortsOpenRefusedOrderAndImmediateClose(t *testing.T) {
	ln1, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen 1: %v", err)
	}
	defer ln1.Close()
	ln2, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen 2: %v", err)
	}
	defer ln2.Close()

	// Verify ProbePorts closes accepted sockets immediately.
	closedCh := make(chan error, 2)
	drainOne := func(ln net.Listener) {
		conn, acceptErr := ln.Accept()
		if acceptErr != nil {
			closedCh <- acceptErr
			return
		}
		defer conn.Close()
		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		buf := make([]byte, 1)
		_, readErr := conn.Read(buf)
		closedCh <- readErr
	}
	go drainOne(ln1)
	go drainOne(ln2)

	// Pick a local port with no listener.
	tmp, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen tmp: %v", err)
	}
	closedPort := uint16(tmp.Addr().(*net.TCPAddr).Port)
	_ = tmp.Close()

	p1 := uint16(ln1.Addr().(*net.TCPAddr).Port)
	p2 := uint16(ln2.Addr().(*net.TCPAddr).Port)

	targets := []Target{
		{Raw: fmt.Sprintf("127.0.0.1:%d", p1), Host: "127.0.0.1", Port: p1},
		{Raw: fmt.Sprintf("127.0.0.1:%d", closedPort), Host: "127.0.0.1", Port: closedPort},
		{Raw: fmt.Sprintf("127.0.0.1:%d", p2), Host: "127.0.0.1", Port: p2},
	}

	results, err := ProbePorts(context.Background(), targets, ProbeOptions{
		Timeout:     3 * time.Second,
		Concurrency: 3,
	})
	if err != nil {
		t.Fatalf("ProbePorts: %v", err)
	}
	if len(results) != 3 {
		t.Fatalf("got %d results, want 3", len(results))
	}
	for i, want := range []string{"open", "refused", "open"} {
		if results[i].Target != targets[i].Raw || results[i].Port != targets[i].Port {
			t.Errorf("result[%d] out of order: %+v vs %+v", i, results[i], targets[i])
		}
		if results[i].Verdict != want {
			t.Errorf("result[%d] verdict = %q (err=%q), want %q", i, results[i].Verdict, results[i].Error, want)
		}
		if results[i].ElapsedMs < 0 {
			t.Errorf("result[%d] negative ElapsedMs: %d", i, results[i].ElapsedMs)
		}
	}

	for i := range 2 {
		readErr := <-closedCh
		if !errors.Is(readErr, io.EOF) {
			t.Errorf("accepted probe socket %d was not cleanly closed immediately: %v", i, readErr)
		}
	}
}

type fakeTimeoutErr struct{}

func (fakeTimeoutErr) Error() string   { return "i/o timeout" }
func (fakeTimeoutErr) Timeout() bool   { return true }
func (fakeTimeoutErr) Temporary() bool { return true }

func TestClassifyProbeErr(t *testing.T) {
	if got := classifyProbeErr(nil, &net.DNSError{Err: "no such host"}); got != "dns-error" {
		t.Errorf("dns = %q, want dns-error", got)
	}
	if got := classifyProbeErr(nil, &net.OpError{Op: "dial", Err: windows.WSAECONNREFUSED}); got != "refused" {
		t.Errorf("refused = %q, want refused", got)
	}
	if got := classifyProbeErr(context.DeadlineExceeded, errors.New("canceled")); got != "timeout" {
		t.Errorf("deadline = %q, want timeout", got)
	}
	if got := classifyProbeErr(nil, fakeTimeoutErr{}); got != "timeout" {
		t.Errorf("net timeout = %q, want timeout", got)
	}
	if got := classifyProbeErr(nil, errors.New("boom")); got != "error" {
		t.Errorf("other = %q, want error", got)
	}
}

func TestProbePortsCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := ProbePorts(ctx, []Target{{Host: "127.0.0.1", Port: 80}}, ProbeOptions{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}
