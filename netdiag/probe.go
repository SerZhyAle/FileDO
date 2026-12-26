//go:build windows

package netdiag

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/windows"
)

const (
	// MaxTargets caps the number of endpoints probed in one call.
	MaxTargets = 64
	// DefaultProbeTimeout is the per-target TCP dial timeout.
	DefaultProbeTimeout = 3 * time.Second
	// DefaultProbeConcurrency is the default worker count for ProbePorts.
	DefaultProbeConcurrency = 16
	// MaxProbeConcurrency caps worker parallelism for ProbePorts.
	MaxProbeConcurrency = 32
)

// Target identifies a TCP endpoint to probe.
type Target struct {
	Raw  string `json:"raw"`
	Host string `json:"host"`
	Port uint16 `json:"port"`
}

// ProbeOptions configures ProbePorts.
type ProbeOptions struct {
	Timeout     time.Duration // per-target timeout (default DefaultProbeTimeout)
	Concurrency int           // clamped to [1, MaxProbeConcurrency] (default DefaultProbeConcurrency)
}

// ProbeResult reports the TCP reachability verdict for a single target.
type ProbeResult struct {
	Target    string `json:"target"`
	Host      string `json:"host"`
	Port      uint16 `json:"port"`
	Verdict   string `json:"verdict"` // open|refused|timeout|dns-error|error
	ElapsedMs int64  `json:"elapsedMs"`
	Error     string `json:"error,omitempty"`
}

// ParseHostPort parses host:port, [ipv6]:port, or a bare port (1..65535,
// defaulting Host to "127.0.0.1").
func ParseHostPort(raw string) (Target, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return Target{}, fmt.Errorf("target must not be empty")
	}
	if isAllDigits(s) {
		p, err := parsePortNumber(s)
		if err != nil {
			return Target{}, fmt.Errorf("invalid port %q: %w", s, err)
		}
		return Target{Raw: s, Host: "127.0.0.1", Port: p}, nil
	}
	host, portStr, err := net.SplitHostPort(s)
	if err != nil {
		return Target{}, fmt.Errorf("invalid target %q: %w", s, err)
	}
	host = strings.TrimSpace(host)
	if host == "" {
		return Target{}, fmt.Errorf("invalid target %q: host must not be empty", s)
	}
	p, err := parsePortNumber(portStr)
	if err != nil {
		return Target{}, fmt.Errorf("invalid target %q: %w", s, err)
	}
	return Target{Raw: s, Host: host, Port: p}, nil
}

// ProbePorts runs bounded parallel TCP dial checks across targets, preserves
// input order in the returned slice, and closes every connected socket
// immediately.
func ProbePorts(ctx context.Context, targets []Target, opts ProbeOptions) ([]ProbeResult, error) {
	if len(targets) == 0 {
		return nil, fmt.Errorf("at least one target is required")
	}
	if len(targets) > MaxTargets {
		return nil, fmt.Errorf("too many targets: %d (max %d)", len(targets), MaxTargets)
	}
	for i, t := range targets {
		if strings.TrimSpace(t.Host) == "" {
			return nil, fmt.Errorf("target %d has empty host", i)
		}
		if t.Port == 0 {
			return nil, fmt.Errorf("target %d (%s) has invalid port 0", i, t.Host)
		}
	}

	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = DefaultProbeTimeout
	}
	concurrency := opts.Concurrency
	if concurrency <= 0 {
		concurrency = DefaultProbeConcurrency
	}
	if concurrency > MaxProbeConcurrency {
		concurrency = MaxProbeConcurrency
	}
	if concurrency > len(targets) {
		concurrency = len(targets)
	}

	results := make([]ProbeResult, len(targets))
	jobs := make(chan int, len(targets))
	for i := range targets {
		jobs <- i
	}
	close(jobs)

	var dialer net.Dialer
	var wg sync.WaitGroup
	wg.Add(concurrency)
	for range concurrency {
		go func() {
			defer wg.Done()
			for idx := range jobs {
				if err := ctx.Err(); err != nil {
					t := targets[idx]
					results[idx] = ProbeResult{
						Target:  targetLabel(t),
						Host:    t.Host,
						Port:    t.Port,
						Verdict: classifyProbeErr(err, err),
						Error:   err.Error(),
					}
					continue
				}
				results[idx] = probeOneTCP(ctx, &dialer, targets[idx], timeout)
			}
		}()
	}
	wg.Wait()

	if err := ctx.Err(); err != nil {
		return results, err
	}
	return results, nil
}

func probeOneTCP(ctx context.Context, dialer *net.Dialer, t Target, timeout time.Duration) ProbeResult {
	start := time.Now()
	tctx, cancel := context.WithTimeout(ctx, timeout)
	conn, err := dialer.DialContext(tctx, "tcp", net.JoinHostPort(t.Host, strconv.Itoa(int(t.Port))))
	if err == nil {
		_ = conn.Close()
		cancel()
		return ProbeResult{
			Target:    targetLabel(t),
			Host:      t.Host,
			Port:      t.Port,
			Verdict:   "open",
			ElapsedMs: time.Since(start).Milliseconds(),
		}
	}
	tctxErr := tctx.Err()
	cancel()
	return ProbeResult{
		Target:    targetLabel(t),
		Host:      t.Host,
		Port:      t.Port,
		Verdict:   classifyProbeErr(tctxErr, err),
		ElapsedMs: time.Since(start).Milliseconds(),
		Error:     err.Error(),
	}
}

func classifyProbeErr(tctxErr, err error) string {
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return "dns-error"
	}
	if errors.Is(err, windows.WSAECONNREFUSED) {
		return "refused"
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(tctxErr, context.DeadlineExceeded) {
		return "timeout"
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return "timeout"
	}
	return "error"
}

func targetLabel(t Target) string {
	if t.Raw != "" {
		return t.Raw
	}
	return net.JoinHostPort(t.Host, strconv.Itoa(int(t.Port)))
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func parsePortNumber(s string) (uint16, error) {
	if !isAllDigits(s) {
		return 0, fmt.Errorf("port %q must be a number in 1..65535", s)
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 || n > 65535 {
		return 0, fmt.Errorf("port %q out of range (1..65535)", s)
	}
	return uint16(n), nil
}
