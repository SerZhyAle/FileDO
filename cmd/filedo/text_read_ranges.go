//go:build windows

package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
)

// Several byte ranges of one open file in one process (FILEDO-1860):
//
//	filedo read-text <file> --ranges-stdin [--max-bytes <size>]
//
// A script that walks a binary file chooses every next offset from the bytes it
// just got. It writes one request a line on standard input, `<offset>
// [<length>]` in the spelling of --offset and --length, and reads one JSON line
// for it: `range` (the fields of a --offset --base64 answer) or `error` with the
// request and its reason. An `open` line comes first, the ordinary --json answer
// last. The file is opened once and shared, as for --offset; the end of input
// ends the session.

// readRangesInput is where the requests come from; a test replaces it.
var readRangesInput io.Reader = os.Stdin

// parseRangeRequest reads `<offset> [<length>]` into the window options.
func parseRangeRequest(o *readTextOpts, request string) (*readTextOpts, error) {
	fields := strings.Fields(request)
	if len(fields) > 2 {
		return nil, exitClassf(10, "read-text: a request is `<offset> [<length>]`, not %q", request)
	}
	one := *o
	one.window, one.base64, one.length = true, true, 0
	var err error
	if one.offset, err = parseByteOffset("offset", fields[0]); err != nil {
		return nil, err
	}
	if len(fields) == 2 {
		if one.length, err = parseByteOffset("length", fields[1]); err != nil || one.length < 1 {
			return nil, exitClassf(10, "length expects a number of bytes or a size such as 64KB, not %q", fields[1])
		}
	}
	return &one, nil
}

// readRangesRefuse says why this call may not take over standard input.
func readRangesRefuse() error {
	currentRun.mu.Lock()
	inLine := currentRun.line != nil
	currentRun.mu.Unlock()
	if inLine || !jsonOutputMode {
		return exitClassf(10, "read-text: --ranges-stdin belongs to the command line, not to a batch line")
	}
	return nil
}

func runReadTextRanges(o *readTextOpts) error {
	if err := readRangesRefuse(); err != nil {
		return err
	}
	norm, err := normalizeInspectTarget(o.targets[0].path)
	if err != nil {
		return err
	}
	info, err := inspectStat(norm)
	if err != nil {
		return preRunError(fmt.Errorf("read-text: %q cannot be opened: %w", norm, err))
	}
	if info.IsDir() {
		return exitClassf(10, "read-text: %q is a folder; pass a single file path", norm)
	}
	in, err := openShared(norm)
	if err != nil {
		return preRunError(err)
	}
	defer in.Close()

	runStep("read", fmt.Sprintf("Reading ranges of %s", norm))
	out := json.NewEncoder(jsonAnswerOut) // one Write per line, no buffer
	out.SetEscapeHTML(false)
	emit := func(line map[string]interface{}) error {
		if err := out.Encode(line); err != nil {
			return fmt.Errorf("read-text: the output is gone: %w", err)
		}
		return nil
	}
	if err := emit(map[string]interface{}{"event": "open", "path": norm, "sizeBytes": info.Size()}); err != nil {
		return err
	}

	// The reader runs aside: a stop must not wait for the next request.
	ctx := inspectContext()
	lines := make(chan string)
	done := make(chan struct{})
	defer close(done)
	var scanErr error // read only after lines is closed
	input := readRangesInput
	go func() {
		defer close(lines)
		sc := bufio.NewScanner(input)
		for sc.Scan() {
			select {
			case lines <- sc.Text():
			case <-done:
				return
			}
		}
		scanErr = sc.Err()
	}()

	var requests, failed int
	var bytesRead int64
	var firstErr error
	record := func() {
		runNumber("sizeBytes", info.Size())
		runNumber("requests", requests)
		runNumber("requestsFailed", failed)
		runNumber("bytesRead", bytesRead)
		runData("path", norm)
	}
	defer record()

	for {
		var request string
		var more bool
		select {
		case request, more = <-lines:
		case <-ctx.Done():
			return errRunStopped
		}
		if !more {
			break
		}
		// Windows PowerShell starts a redirected input with a byte order mark.
		request = strings.TrimSpace(strings.TrimPrefix(request, "\ufeff"))
		if request == "" {
			continue
		}
		if inspectStopped() {
			return errRunStopped
		}
		requests++

		var answer map[string]interface{}
		var size int64
		one, err := parseRangeRequest(o, request)
		if err == nil {
			var f *readTextFile
			if f, err = readTextWindowOf(one, norm, in); err == nil {
				answer = readTextPartData(f, readTextPart{})
				delete(answer, "path")
				answer["event"] = "range"
				size = f.window.Next - f.window.Offset
			}
		}
		if err != nil {
			failed++
			if firstErr == nil {
				firstErr = err
			}
			answer = map[string]interface{}{
				"event": "error", "request": request,
				"error": formatCLIError(err), "exitCode": failureExitCode(err),
			}
			if details := failureDetails(err); details != nil {
				answer["reason"] = details["reason"]
			} else if reason := jsonRefusalReason(err); reason != "" {
				answer["reason"] = reason
			}
		}
		if err := emit(answer); err != nil {
			return err
		}
		bytesRead += size
	}
	if scanErr != nil {
		return fmt.Errorf("read-text: the requests cannot be read: %w", scanErr)
	}
	if firstErr != nil {
		return fmt.Errorf("read-text: %d of %d requests failed, the first: %w", failed, requests, firstErr)
	}
	return nil
}
