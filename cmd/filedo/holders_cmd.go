//go:build windows

package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"

	"filedo/fileholders"
	"filedo/fsx"
	"filedo/servwire"
)

// Who holds a file or the files of a folder (FILEDO-1045):
//
//	filedo holders <file|folder> [--max-files <N>] [--json] [nohist]

const (
	holdersDefaultMaxFiles = 5000
	holdersFolderLimit     = "Windows does not report a program whose current folder is here, or one holding only a folder."
)

var errHoldersLimit = errors.New("file limit reached")

func parseHoldersArgs(args []string) (string, error) {
	var pos []string
	endOpts := false
	for _, tok := range args {
		if !endOpts {
			if tok == "--" {
				endOpts = true
				continue
			}
			if low := strings.ToLower(tok); low == "nohist" || low == "no_history" {
				continue
			}
			if strings.HasPrefix(tok, "-") {
				return "", exitClassf(10, "unknown option %q for holders", tok)
			}
		}
		pos = append(pos, tok)
	}
	if len(pos) != 1 {
		return "", exitClassf(10, "holders takes one path: filedo holders <file|folder> [--max-files <N>] [--json]")
	}
	return pos[0], nil
}

func handleHoldersCommand(args []string, hl *HistoryLogger) error {
	target, err := parseHoldersArgs(args)
	hl.SetCommand("holders", target, "holders")
	beginRun(runActs, "holders", target, append([]string{"holders"}, args...))
	if isDryRun() {
		return refuseDryRunOnReadOnly("holders", "looking up who holds a file is read-only")
	}
	if perr := refusePlanOutUnsupported("holders"); perr != nil {
		return perr
	}
	if err != nil {
		return err
	}
	limit := int64(holdersDefaultMaxFiles)
	if caps := activeGuardrails(); caps.MaxFiles > 0 {
		limit = caps.MaxFiles
	}
	return runHolders(target, limit)
}

// holdersFiles lists the files below root, up to limit of them. Links are not
// followed; an entry that cannot be read is returned in unreadable.
func holdersFiles(root string, limit int64) (files, unreadable []string, truncated bool, err error) {
	// The trailing separator makes a root that is itself a junction be entered.
	walkRoot := strings.TrimRight(root, `\`) + `\`
	werr := fsx.WalkDir(walkRoot, func(path string, d fs.DirEntry, rerr error) error {
		if inspectStopped() {
			return errRunStopped
		}
		if rerr != nil {
			unreadable = append(unreadable, path)
			return nil
		}
		if d.IsDir() || d.Type()&(fs.ModeSymlink|fs.ModeIrregular) != 0 {
			return nil
		}
		if int64(len(files)) >= limit {
			truncated = true
			return errHoldersLimit
		}
		files = append(files, path)
		return nil
	})
	if werr != nil && !errors.Is(werr, errHoldersLimit) {
		return nil, nil, false, werr
	}
	return files, unreadable, truncated, nil
}

// askHolders asks the service about the files Windows refused to this caller,
// one by one, and returns the holders with what is still unanswered. A program
// already known is not named twice.
func askHolders(holders []fileholders.Holder, refused []string) ([]fileholders.Holder, []string) {
	seen := map[uint32]bool{}
	for _, h := range holders {
		seen[h.PID] = true
	}
	var left []string
	for i, file := range refused {
		a, err := askService(servwire.Request{Op: servwire.OpHolders, Path: file})
		if err != nil {
			// No service, a stop or a switched-off service answers no other file either.
			if a == nil || a.Refusal == servwire.RefusalSwitchedOff || a.Refusal == servwire.RefusalBadRequest {
				return holders, append(left, refused[i:]...)
			}
			left = append(left, file)
			continue
		}
		for _, h := range a.Holders {
			if !seen[h.PID] {
				seen[h.PID] = true
				holders = append(holders, h)
			}
		}
	}
	return holders, left
}

func runHolders(target string, limit int64) error {
	abs, err := normalizeInspectTarget(target)
	if err != nil {
		return err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return preRunError(fmt.Errorf("holders: %q cannot be opened: %w", abs, err))
	}

	files := []string{abs}
	var unreadable []string
	truncated := false
	if info.IsDir() {
		files, unreadable, truncated, err = holdersFiles(abs, limit)
		if errors.Is(err, errRunStopped) {
			fmt.Println("Stopped before completion.")
			return nil
		}
		if err != nil {
			return fmt.Errorf("holders: could not verify, %q was not read: %w", abs, err)
		}
	}

	holders, refused, err := fileholders.FindAll(files)
	if err != nil {
		return fmt.Errorf("holders: could not verify who holds %q: %v", abs, err)
	}
	if len(refused) > 0 {
		holders, refused = askHolders(holders, refused)
	}
	if holders == nil {
		holders = []fileholders.Holder{}
	}
	incomplete := truncated || len(refused) > 0 || len(unreadable) > 0

	data := map[string]interface{}{
		"target":     abs,
		"holders":    holders,
		"files":      len(files),
		"truncated":  truncated,
		"incomplete": incomplete,
		"refused":    append([]string{}, refused...),
		"unreadable": append([]string{}, unreadable...),
	}
	if info.IsDir() {
		data["limitation"] = holdersFolderLimit
	}
	runNumber("holderCount", len(holders))
	runNumber("checkedFiles", len(files)-len(refused))
	runSetData(data)

	for _, h := range holders {
		line := fmt.Sprintf("  %s (PID %d", h.Name, h.PID)
		if h.Session != nil {
			line += fmt.Sprintf(", session %d", *h.Session)
		}
		if h.Service != "" {
			line += ", service " + h.Service
		}
		line += ")"
		if h.Path != "" {
			line += "  " + h.Path
		}
		fmt.Println(line)
	}

	var gaps []string
	if truncated {
		gaps = append(gaps, fmt.Sprintf("only the first %d file(s) were checked (--max-files)", limit))
	}
	if len(refused) > 0 {
		gaps = append(gaps, fmt.Sprintf("Windows refused the lookup for %d file(s), administrator rights needed, first: %s", len(refused), refused[0]))
	}
	if len(unreadable) > 0 {
		gaps = append(gaps, fmt.Sprintf("%d entry(ies) could not be read, first: %s", len(unreadable), unreadable[0]))
	}
	note := strings.Join(gaps, "; ")

	var summary string
	switch {
	case len(holders) > 0:
		summary = fmt.Sprintf("%d program(s) hold %s", len(holders), abs)
	case incomplete:
		summary = "Could not verify who holds " + abs
	default:
		summary = "Nothing holds " + abs
	}
	if note != "" {
		summary += " - " + note
	}
	runSummary(summary)
	fmt.Println(summary)
	if info.IsDir() {
		fmt.Println(holdersFolderLimit)
	}
	if len(holders) == 0 && incomplete {
		return fmt.Errorf("holders: could not verify who holds %q: %s", abs, note)
	}
	return nil
}
