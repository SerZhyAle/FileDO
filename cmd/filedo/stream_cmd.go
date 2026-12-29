//go:build windows

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"filedo/dirwatch"
	"filedo/fsx"
	"filedo/logtail"
)

// The live console streams of scripts (FILEDO-1253) over dirwatch/ and logtail/:
//
//	filedo watch <folder> [--recursive] [--include <mask>].. [--exclude <mask>].. [--debounce <dur>] [--duration <dur>] [--jsonl|--json] [nohist]
//	filedo tail <file> [--contains <text>].. [--pattern <regex>].. [--from-start] [--duration <dur>] [--jsonl|--json] [nohist]
//
// Plain lines are for people. --jsonl writes one JSON object per event to the
// real standard output, unbuffered, and the ordinary --json answer follows as
// the last line. --json alone stays one object with the totals.

const (
	watchUsage = "filedo watch <folder> [--recursive] [--include <mask>].. [--exclude <mask>].. [--debounce <dur>] [--duration <dur>] [--jsonl]"
	tailUsage  = "filedo tail <file> [--contains <text>].. [--pattern <regex>].. [--from-start] [--duration <dur>] [--jsonl]"
)

// wantsStreamJSONL reports a command line that answers with a stream of JSON
// lines: watch or tail with --jsonl, read-text with --ranges-stdin
// (text_read_ranges.go). main turns machine mode on for it, so that standard
// output carries JSON only.
func wantsStreamJSONL(args []string) bool {
	flag := "" // the word that asks for the stream, once the verb is seen
	for _, a := range args {
		low := strings.ToLower(a)
		switch {
		case a == "--":
			return false
		case flag == "":
			if isNoHistToken(a) {
				continue
			}
			switch low {
			case "watch", "tail":
				flag = "--jsonl"
			case "read-text", "readtext", "rtext":
				flag = "--ranges-stdin"
			default:
				return false
			}
		case low == flag, flag == "--ranges-stdin" && low == "-ranges-stdin":
			return true
		}
	}
	return false
}

type streamOptions struct {
	path     string
	duration time.Duration
	jsonl    bool
	watch    dirwatch.Options
	tail     logtail.Options
}

// streamWords splits a watch or tail line into its one path and its options.
// option consumes one option; value reads the option's value.
func streamWords(verb, usage string, args []string, o *streamOptions, option func(name string, value func() (string, error)) (bool, error)) error {
	var pos []string
	endOpts := false
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if !endOpts {
			if tok == "--" {
				endOpts = true
				continue
			}
			if isNoHistToken(tok) {
				continue
			}
			if strings.HasPrefix(tok, "-") {
				name, inlineValue, inline := strings.Cut(tok, "=")
				name = strings.ToLower(name)
				value := func() (string, error) {
					if inline {
						return inlineValue, nil
					}
					if i+1 >= len(args) {
						return "", exitClassf(10, "%s: %s needs a value", verb, name)
					}
					i++
					return args[i], nil
				}
				switch name {
				case "--jsonl":
					if inline {
						return exitClassf(10, "%s: --jsonl takes no value", verb)
					}
					o.jsonl = true
				case "--duration":
					v, err := value()
					if err != nil {
						return err
					}
					if o.duration, err = parseGuardDuration(v); err != nil {
						return exitClassf(10, "%s: --duration: %v", verb, err)
					}
				default:
					known, err := option(name, value)
					if err != nil {
						return err
					}
					if !known {
						return exitClassf(10, "unknown option %q for %s", tok, verb)
					}
				}
				continue
			}
		}
		pos = append(pos, tok)
	}
	if len(pos) != 1 || strings.TrimSpace(pos[0]) == "" {
		return exitClassf(10, "%s takes one path: %s", verb, usage)
	}
	o.path = pos[0]
	return nil
}

func parseWatchArgs(args []string) (streamOptions, error) {
	o := streamOptions{watch: dirwatch.Options{Debounce: dirwatch.DefaultDebounce}}
	err := streamWords("watch", watchUsage, args, &o, func(name string, value func() (string, error)) (bool, error) {
		switch name {
		case "--recursive":
			o.watch.Recursive = true
		case "--include", "--exclude":
			v, err := value()
			if err != nil {
				return true, err
			}
			if v == "" {
				return true, exitClassf(10, "watch: %s needs a mask", name)
			}
			if name == "--include" {
				o.watch.Include = append(o.watch.Include, v)
			} else {
				o.watch.Exclude = append(o.watch.Exclude, v)
			}
		case "--debounce":
			v, err := value()
			if err != nil {
				return true, err
			}
			if v == "0" {
				o.watch.Debounce = 0
			} else if o.watch.Debounce, err = parseGuardDuration(v); err != nil {
				return true, exitClassf(10, "watch: --debounce: %v", err)
			}
		default:
			return false, nil
		}
		return true, nil
	})
	return o, err
}

func parseTailArgs(args []string) (streamOptions, error) {
	var o streamOptions
	err := streamWords("tail", tailUsage, args, &o, func(name string, value func() (string, error)) (bool, error) {
		switch name {
		case "--from-start":
			o.tail.FromStart = true
		case "--contains", "--pattern":
			v, err := value()
			if err != nil {
				return true, err
			}
			if v == "" {
				return true, exitClassf(10, "tail: %s needs a value", name)
			}
			if name == "--contains" {
				o.tail.Contains = append(o.tail.Contains, v)
				break
			}
			if _, err := regexp.Compile(v); err != nil {
				return true, exitClassf(10, "tail: --pattern %q: %v", v, err)
			}
			o.tail.Patterns = append(o.tail.Patterns, v)
		default:
			return false, nil
		}
		return true, nil
	})
	return o, err
}

// streamEvent is one --jsonl line before the final answer.
type streamEvent struct {
	Event     string `json:"event"`
	Path      string `json:"path,omitempty"`
	OldPath   string `json:"oldPath,omitempty"`
	IsDir     bool   `json:"isDir,omitempty"`
	Mode      string `json:"mode,omitempty"`
	Text      string `json:"text,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
	Time      string `json:"time"`
}

// emitStream hands one event to the caller at once: a JSON line on the real
// standard output, or the plain line.
func emitStream(jsonl bool, e streamEvent, plain string) error {
	if !jsonl {
		_, err := fmt.Println(plain)
		return err
	}
	e.Time = time.Now().UTC().Format(time.RFC3339Nano)
	enc := json.NewEncoder(jsonAnswerOut) // one Write per event, no buffer
	enc.SetEscapeHTML(false)
	return enc.Encode(e)
}

// beginStream is what both verbs refuse before anything is opened.
func beginStream(verb string, args []string, o *streamOptions, parseErr error, hl *HistoryLogger) (context.Context, context.CancelFunc, string, error) {
	hl.SetCommand(verb, o.path, verb)
	beginRun(runActs, verb, o.path, append([]string{verb}, args...))
	if isDryRun() && !activeDryRun().InheritedFromBatch {
		return nil, nil, "", refuseDryRunOnReadOnly(verb, "watching changes nothing, so there is nothing to preview")
	}
	if err := refusePlanOutUnsupported(verb); err != nil {
		return nil, nil, "", err
	}
	if parseErr != nil {
		return nil, nil, "", parseErr
	}
	if o.jsonl && !jsonOutputMode {
		return nil, nil, "", exitClassf(10, "%s: --jsonl belongs to the command line, not to a batch line", verb)
	}
	if err := refuseRawDeviceOrAbs(o.path); err != nil {
		return nil, nil, "", err
	}
	path, err := filepath.Abs(fsx.Typed(o.path))
	if err != nil {
		return nil, nil, "", preRunError(fmt.Errorf("%s: %q is not a path: %w", verb, o.path, err))
	}
	if o.duration > 0 {
		ctx, cancel := context.WithTimeout(inspectContext(), o.duration)
		return ctx, cancel, path, nil
	}
	ctx, cancel := context.WithCancel(inspectContext())
	return ctx, cancel, path, nil
}

func handleWatchCommand(args []string, hl *HistoryLogger) error {
	o, perr := parseWatchArgs(args)
	ctx, cancel, path, err := beginStream("watch", args, &o, perr, hl)
	if err != nil {
		return err
	}
	defer cancel()

	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("watch: %w", err)
	}
	if !info.IsDir() {
		return exitClassf(10, "watch: %s is not a folder; follow a file with tail", path)
	}
	o.watch.Root = path
	w, err := dirwatch.Start(ctx, o.watch)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			err = nil // ended during the first snapshot
			runSummary("Ended before the watch began")
			return err
		}
		return fmt.Errorf("watch: %w", err)
	}
	defer w.Stop()

	counts := map[dirwatch.Kind]int{}
	total := 0
	err = emitStream(o.jsonl, streamEvent{Event: "start", Path: path, Mode: string(w.Mode())},
		fmt.Sprintf("Watching %s (%s)", path, w.Mode()))
	if err != nil {
		return fmt.Errorf("watch: the output is gone: %w", err)
	}
	for e := range w.Events() {
		counts[e.Kind]++
		if e.Kind != dirwatch.Overflow && e.Kind != dirwatch.RootGone {
			total++
		}
		plain := fmt.Sprintf("%-8s %s", e.Kind, e.Path)
		if e.Kind == dirwatch.Renamed {
			plain = fmt.Sprintf("%-8s %s -> %s", e.Kind, e.OldPath, e.Path)
		}
		if err := emitStream(o.jsonl, streamEvent{Event: string(e.Kind), Path: e.Path, OldPath: e.OldPath, IsDir: e.IsDir}, plain); err != nil {
			return fmt.Errorf("watch: the output is gone: %w", err)
		}
	}

	runSetData(map[string]interface{}{
		"path": path, "mode": string(w.Mode()), "events": total,
		"created": counts[dirwatch.Created], "modified": counts[dirwatch.Modified],
		"deleted": counts[dirwatch.Deleted], "renamed": counts[dirwatch.Renamed],
		"overflow": counts[dirwatch.Overflow],
	})
	summary := fmt.Sprintf("Watched %s: %d changes (%d created, %d modified, %d deleted, %d renamed)", path, total,
		counts[dirwatch.Created], counts[dirwatch.Modified], counts[dirwatch.Deleted], counts[dirwatch.Renamed])
	runSummary(summary)
	if werr := w.Err(); werr != nil {
		return &exitClassError{code: 2, err: fmt.Errorf("watch: %s: %w", path, werr)}
	}
	if !o.jsonl {
		fmt.Println(summary)
	}
	return nil
}

func handleTailCommand(args []string, hl *HistoryLogger) error {
	o, perr := parseTailArgs(args)
	ctx, cancel, path, err := beginStream("tail", args, &o, perr, hl)
	if err != nil {
		return err
	}
	defer cancel()

	o.tail.Path = path
	t, err := logtail.Open(o.tail)
	if err != nil {
		return fmt.Errorf("tail: %w", err)
	}
	defer t.Close()

	lines, cut := 0, 0
	// The start line is for programs only: a person's output is the log itself.
	if o.jsonl {
		if err := emitStream(true, streamEvent{Event: "start", Path: path}, ""); err != nil {
			return fmt.Errorf("tail: the output is gone: %w", err)
		}
	}
	err = t.Run(ctx, func(l logtail.Line) error {
		lines++
		if l.Truncated {
			cut++
		}
		if err := emitStream(o.jsonl, streamEvent{Event: "line", Text: l.Text, Truncated: l.Truncated}, l.Text); err != nil {
			return fmt.Errorf("the output is gone: %w", err)
		}
		return nil
	})
	runSetData(map[string]interface{}{"path": path, "lines": lines, "truncated": cut})
	runSummary(fmt.Sprintf("Followed %s: %d lines", path, lines))
	if err != nil {
		return fmt.Errorf("tail: %w", err)
	}
	return nil
}
