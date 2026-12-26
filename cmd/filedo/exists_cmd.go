//go:build windows

package main

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"filedo/fsx"
)

// Is it there, and what is it (FILEDO-1165):
//
//	filedo exists (<path>.. | --items-from <file>) [--resolve] [--json] [nohist]
//
// "No" is an answer, so a missing path ends with exit 0 too. Only a path
// Windows would not tell about makes the run incomplete. --resolve adds the real
// path: links and junctions followed, short names and letter case as on disk
// (FILEDO-1192).

type existsAnswer struct {
	Path    string `json:"path"`
	Exists  *bool  `json:"exists"` // null when Windows refused to say
	Kind    string `json:"kind"`   // "file", "folder", "link" (leads nowhere), "other", "none" or "unknown"
	Size    *int64 `json:"sizeBytes,omitempty"`
	ModTime string `json:"modTime,omitempty"`
	Final   string `json:"finalPath,omitempty"`
	Reason  string `json:"reason,omitempty"`

	err error
}

func parseExistsArgs(args []string) (paths []string, resolve bool, err error) {
	for i, tok := range args {
		if tok == "--" {
			paths = append(paths, args[i+1:]...)
			break
		}
		if low := strings.ToLower(tok); low == "nohist" || low == "no_history" {
			continue
		}
		if strings.EqualFold(tok, "--resolve") {
			resolve = true
			continue
		}
		if strings.HasPrefix(tok, "-") {
			return nil, false, exitClassf(10, "unknown option %q for exists", tok)
		}
		paths = append(paths, tok)
	}
	if len(paths) == 0 {
		return nil, false, exitClassf(10, "exists needs a path: filedo exists <path>.. or filedo exists %s <file>", itemsFromFlag)
	}
	return paths, resolve, nil
}

func askExists(path string, resolve bool) existsAnswer {
	yes, no := true, false
	a := existsAnswer{Path: path}
	path, err := normalizeInspectTarget(path)
	if err != nil {
		a.Kind, a.Reason, a.err = "unknown", err.Error(), err
		return a
	}
	a.Path = path
	info, err := inspectStat(path)
	if errors.Is(err, os.ErrNotExist) {
		if _, lerr := inspectLstat(path); lerr != nil {
			a.Exists, a.Kind = &no, "none"
			return a
		}
		a.Exists, a.Kind = &yes, "link"
		return a
	}
	if err != nil {
		a.Kind, a.Reason, a.err = "unknown", err.Error(), err
		return a
	}
	a.Exists, a.ModTime = &yes, info.ModTime().Format(time.RFC3339Nano)
	if resolve {
		id, ferr := fsx.IdentityOf(path)
		if ferr != nil {
			a.Reason, a.err = "the real path cannot be read: "+ferr.Error(), ferr
		}
		a.Final = id.Final
	}
	switch {
	case info.IsDir():
		a.Kind = "folder"
	case info.Mode().IsRegular():
		size := info.Size()
		a.Kind, a.Size = "file", &size
	default:
		a.Kind = "other"
	}
	return a
}

type existsOutcome struct {
	answers []existsAnswer
	there   int
	missing int
	unknown int
	items   []outcomeItem
	more    int
	summary string
	err     error
	stopped bool
}

func evalExists(paths []string, resolve bool, stopped func() bool, onItem func(*existsAnswer)) existsOutcome {
	answers := make([]existsAnswer, len(paths))
	parallelForEach(min(len(paths), 16), paths, stopped, func(i int, p string) { answers[i] = askExists(p, resolve) })

	var causes causeKeeper
	out := existsOutcome{answers: answers}
	for i := range answers {
		a := &answers[i]
		switch {
		case a.Kind == "":
			out.stopped = true
			return out
		case a.err != nil:
			out.unknown++
			if onItem == nil {
				mergeLockedOutcomeItem(&out.items, &out.more, outcomeItem{
					Kind:   "unreadable",
					Path:   redactCredentialText(a.Path),
					Reason: redactCredentialText(a.Reason),
				})
			}
			causes.keep(preRunError(a.err))
		case *a.Exists:
			out.there++
		default:
			out.missing++
		}
		if onItem != nil {
			onItem(a)
		}
	}
	out.summary = fmt.Sprintf("%d there, %d missing", out.there, out.missing)
	if out.unknown > 0 {
		out.err = causes.classify(fmt.Errorf("exists incomplete: Windows would not tell about %d path(s)", out.unknown))
	}
	return out
}

func existsMachineAnswer(paths []string, resolve bool, stopped func() bool) (machineAnswer, bool) {
	startedAt := time.Now()
	out := evalExists(paths, resolve, stopped, nil)
	if out.stopped {
		return machineAnswer{}, true
	}
	now := time.Now()
	elapsedMs := now.Sub(startedAt).Milliseconds()
	if elapsedMs < 0 {
		elapsedMs = 0
	}
	v := VerdictDone
	exitCode := 0
	failureReason := ""
	failureMessage := ""
	if out.err != nil {
		v = VerdictNotProven
		exitCode = failureExitCode(out.err)
		failureReason = jsonRefusalReason(out.err)
		failureMessage = strings.TrimSpace(eventSafeErrorMessage(out.err))
	}
	status, reason := machineStatusAndReason(v, exitCode, "", failureReason, len(out.items) > 0 || out.more > 0)
	return machineAnswer{
		SchemaVersion: SchemaVersion,
		Command:       "exists",
		Status:        status,
		Verdict:       string(v),
		ExitCode:      exitCode,
		Reason:        reason,
		Message:       failureMessage,
		ElapsedMs:     elapsedMs,
		StartedAt:     startedAt.UTC().Format(time.RFC3339Nano),
		FinishedAt:    now.UTC().Format(time.RFC3339Nano),
		Numbers: map[string]interface{}{
			"existingPaths": out.there,
			"missingPaths":  out.missing,
			"unknownPaths":  out.unknown,
		},
		Next:      deriveDefaultNext(v, exitCode, reason, failureMessage, nil),
		Items:     out.items,
		MoreItems: out.more,
		Data: map[string]interface{}{
			"paths":    out.answers,
			"allExist": out.there == len(paths),
		},
	}, false
}

func handleExistsCommand(args []string, hl *HistoryLogger) error {
	paths, resolve, err := parseExistsArgs(args)
	target := ""
	if len(paths) > 0 {
		target = paths[0]
	}
	if len(paths) > 1 {
		target = fmt.Sprintf("%s +%d", target, len(paths)-1)
	}
	hl.SetCommand("exists", target, "exists")
	beginRun(runActs, "exists", target, append([]string{"exists"}, args...))
	if isDryRun() {
		return refuseDryRunOnReadOnly("exists", "asking whether a path exists is read-only")
	}
	if perr := refusePlanOutUnsupported("exists"); perr != nil {
		return perr
	}
	if err != nil {
		return err
	}

	out := evalExists(paths, resolve, inspectStopped, func(a *existsAnswer) {
		if a.err != nil {
			runItem("unreadable", a.Path, a.Reason)
		}
		if !jsonOutputMode {
			fmt.Printf("  %-8s %s\n", a.Kind, cmp.Or(a.Final, a.Path))
		}
	})
	if out.stopped {
		fmt.Println("Stopped before completion.")
		return nil
	}
	runNumber("existingPaths", out.there)
	runNumber("missingPaths", out.missing)
	runNumber("unknownPaths", out.unknown)
	runSetData(map[string]interface{}{"paths": out.answers, "allExist": out.there == len(paths)})
	runSummary(out.summary)
	return out.err
}
