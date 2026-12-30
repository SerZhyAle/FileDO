//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"filedo/gateway"
	"filedo/sessionhost"
)

// isSessionHostInternal matches the hidden resident session host entrypoint,
// "filedo session _host [internal flags]". It runs before banner, history, and
// the public command catalog, matching "run _supervise" and "vd _serve".
func isSessionHostInternal(args []string) bool {
	return len(args) >= 3 && strings.EqualFold(args[1], "session") && args[2] == sessionhost.InternalHostWord
}

// parseSessionHostArgs parses optional internal flags passed to "session _host".
func parseSessionHostArgs(args []string) (sessionhost.HostOptions, error) {
	var opts sessionhost.HostOptions
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch arg {
		case "--pipe":
			if i+1 >= len(args) || args[i+1] == "" {
				return opts, errors.New("--pipe requires a value")
			}
			opts.PipePath = args[i+1]
			i++
		case "--mutex":
			if i+1 >= len(args) || args[i+1] == "" {
				return opts, errors.New("--mutex requires a value")
			}
			opts.MutexName = args[i+1]
			i++
		case "--idle":
			if i+1 >= len(args) {
				return opts, errors.New("--idle requires seconds")
			}
			secs, err := strconv.Atoi(args[i+1])
			if err != nil || secs < 0 || secs > sessionhost.MaxAllowedIdleShutdownSeconds {
				return opts, fmt.Errorf("--idle must be between 0 and %d seconds", sessionhost.MaxAllowedIdleShutdownSeconds)
			}
			if secs == 0 {
				opts.IdleShutdown = -1
			} else {
				opts.IdleShutdown = time.Duration(secs) * time.Second
			}
			i++
		default:
			return opts, fmt.Errorf("unknown session host option %q", arg)
		}
	}
	return opts, nil
}

// sessionHostInternalMain runs the per-user resident session host process.
// If another instance already holds the per-user per-session mutex, it exits
// cleanly with code 0.
func sessionHostInternalMain(args []string) int {
	opts, err := parseSessionHostArgs(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, "session host:", err)
		return 2
	}
	// With the gateway switched on, this process is also the gateway: one resident
	// process per user (FILEDO-1993). An elevated caller never shares it.
	if !gateway.CurrentElevated() {
		if cfg, cerr := gateway.LoadConfig(); cerr == nil && cfg.Enabled {
			if code, served := serveUnifiedSessionHost(cfg, opts); served {
				return code
			}
		}
	}
	host, err := sessionhost.NewHost(opts)
	if err != nil {
		fmt.Fprintln(os.Stderr, "session host:", err)
		return 1
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := host.Run(ctx); err != nil {
		if errors.Is(err, sessionhost.ErrHostAlreadyRunning) {
			return 0
		}
		fmt.Fprintln(os.Stderr, "session host:", err)
		return 1
	}
	return 0
}
