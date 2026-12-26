//go:build windows

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"filedo/servwire"

	"golang.org/x/sys/windows"
)

func status(asJSON bool, out io.Writer) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	a, err := servwire.NewClient().Call(ctx, servwire.Request{Op: servwire.OpStatus})
	switch {
	case errors.Is(err, windows.ERROR_ACCESS_DENIED):
		return failf(exitPermission, "this account may not ask the service: %w", err)
	case errors.Is(err, windows.ERROR_FILE_NOT_FOUND):
		return failf(exitNotReady, "the service is not installed or not running")
	case err != nil:
		return failf(exitNotReady, "%w", err)
	case a.Status == nil:
		return failf(exitFailed, "the answer holds no status")
	}
	return printStatus(a.Status, asJSON, out)
}

func printStatus(s *servwire.Status, asJSON bool, out io.Writer) error {
	if asJSON {
		e := json.NewEncoder(out)
		e.SetIndent("", "  ")
		return e.Encode(s)
	}
	at := func(t time.Time) string {
		if t.IsZero() {
			return "-"
		}
		return t.Local().Format("2006-01-02 15:04:05")
	}
	fmt.Fprintf(out, "Service memory: %d MB\n", s.MemoryBytes>>20)
	for _, v := range s.Volumes {
		fmt.Fprintf(out, "%s %s %s: %d file(s), %d folder(s); filled %s, as of %s, self-check %s\n",
			v.Root, v.FS, v.State, v.Files, v.Folders, at(v.FilledAt), at(v.AsOf), at(v.CheckedAt))
	}
	if len(s.Volumes) == 0 {
		fmt.Fprintln(out, "No volume is indexed.")
	}
	if s.AdminQueries != nil {
		fmt.Fprintf(out, "Administrator queries: %s\n", onOff(*s.AdminQueries))
	}
	if s.History != nil {
		if !s.History.Enabled {
			fmt.Fprintln(out, "History: off")
		} else {
			fmt.Fprintf(out, "History: kept from %s, size %s\n", at(s.History.KeptFrom), formatSize(s.History.SizeBytes))
		}
		if len(s.History.Collectors) > 0 {
			fmt.Fprint(out, "Collectors:")
			for i, c := range s.History.Collectors {
				if i > 0 {
					fmt.Fprint(out, ",")
				}
				fmt.Fprintf(out, " %s %s", c.Name, c.State)
			}
			fmt.Fprintln(out)
		}
	}
	return nil
}

func onOff(on bool) string {
	if on {
		return "on"
	}
	return "off"
}

func formatSize(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
}
