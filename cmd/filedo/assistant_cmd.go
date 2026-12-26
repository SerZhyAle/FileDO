//go:build windows

package main

// `filedo assistant <folder> [--use <key>] [--list]` hands an existing folder
// to an installed AI assistant (FILEDO-0754). It consumes the SIBLING-INVOCATION
// 0.6 discovery and launch primitives (FILEDO-0753): folder validation stays an
// existing-absolute-directory probe with no content enumeration, zero installed
// assistants get a clear next step without elevation or service starts, an
// authoritative stale pin is reported without silent fallback, and a clipboard
// failure after a successful start reports that the assistant opened, the copy
// failed, and prints the normalized absolute folder path for manual paste.
// Every verdict goes through outcome.go; this file never terminates the process itself.

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/term"
)

// assistantOptions is the parsed `assistant` command line.
type assistantOptions struct {
	folder string
	useKey string
	useSet bool
	list   bool
}

// parseAssistantArgs parses `assistant <folder> [--use <key>] [--list]`.
// The folder stays required in both modes so a mistyped path always surfaces;
// --list then lists the installed assistants for that folder instead of
// launching one.
func parseAssistantArgs(args []string) (assistantOptions, error) {
	var opts assistantOptions
	endOpts := false
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if !endOpts && tok == "--" {
			endOpts = true
			continue
		}
		if !endOpts {
			low := strings.ToLower(tok)
			if low == "nohist" || low == "no_history" {
				continue
			}
			key, inlineVal, hasEq := splitFlagToken(tok)
			switch strings.ToLower(key) {
			case "--list", "-list":
				if hasEq && strings.TrimSpace(inlineVal) != "" {
					return opts, exitClassf(10, "--list takes no value")
				}
				opts.list = true
				continue
			case "--use", "-use":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return opts, err
				}
				if strings.TrimSpace(v) == "" {
					return opts, exitClassf(10, "--use needs an assistant key (run filedo assistant <folder> --list to see them)")
				}
				opts.useKey = strings.ToLower(strings.TrimSpace(v))
				opts.useSet = true
				continue
			}
			if strings.HasPrefix(tok, "-") {
				return opts, exitClassf(10, "unknown option %q for assistant (supported: --use <key>, --list, --json)", tok)
			}
		}
		if opts.folder != "" {
			return opts, exitClassf(10, "assistant takes one folder, got %q and %q", opts.folder, tok)
		}
		opts.folder = tok
	}
	if strings.TrimSpace(opts.folder) == "" {
		return opts, exitClassf(10, "assistant needs a folder: filedo assistant <folder> [--use <key>] [--list]")
	}
	if opts.list && opts.useSet {
		return opts, exitClassf(10, "--list and --use do not combine: listing shows every installed assistant")
	}
	return opts, nil
}

// Assistant seams: discovery, starter, clipboard writer, and stdin stay
// injectable so unit tests run without touching this PC. Production defaults
// are the live read-only discovery and the explicit-action launch seams.
var assistantDiscoverAssistants = func() ([]foundAssistant, map[string]string) {
	pins := readAssistantPinned()
	return findAssistants(knownAssistants(), liveAssistantSources(pins), siblingFileExists), pins
}

// assistantStartAssistant starts the resolved target without shell interpolation.
var assistantStartAssistant = liveAssistantStarter

// assistantWriteClipboard writes the folder path for clipboard handoff only.
var assistantWriteClipboard = liveAssistantClipboard

// assistantStdin is the prompt input; assistantStdinIsTerminal reports whether
// a prompt may wait on a person.
var assistantStdin io.Reader = os.Stdin

var assistantStdinIsTerminal = func() bool {
	return term.IsTerminal(int(os.Stdin.Fd()))
}

// assistantInstalled partitions discovery into installed assistants (a live
// callable copy selected) in catalog order, preserving the catalog order for
// stable prompts and listings.
func assistantInstalled(found []foundAssistant) []foundAssistant {
	out := make([]foundAssistant, 0, len(found))
	for _, f := range found {
		if f.installed() {
			out = append(out, f)
		}
	}
	return out
}

// assistantStale partitions discovery into authoritatively stale pins.
func assistantStale(found []foundAssistant) []foundAssistant {
	out := make([]foundAssistant, 0, len(found))
	for _, f := range found {
		if !f.installed() && f.stalePin {
			out = append(out, f)
		}
	}
	return out
}

// assistantZeroError guides a PC with no installed assistant to the next step
// without elevating or starting services.
func assistantZeroError() error {
	return exitClassf(11, "no AI assistants found on this PC; install one of Claude Code, Gemini CLI, Codex CLI, Cursor, or Visual Studio Code, then run the command again")
}

// assistantStaleError reports an authoritative stale pin without falling back
// to another copy. The pin path comes from the live pin map because a stale
// copy is not retained in discovery.
func assistantStaleError(f foundAssistant, pins map[string]string) error {
	name := f.assistant.name
	if strings.TrimSpace(name) == "" {
		name = f.assistant.key
	}
	if pin := strings.TrimSpace(pins[strings.ToLower(f.assistant.key)]); pin != "" {
		return exitClassf(11, "assistant %q is pinned to %q, which is no longer available; reinstall it there, then run the command again", name, pin)
	}
	return exitClassf(11, "assistant %q is pinned to a path that is no longer available; reinstall it at the pinned path, then run the command again", name)
}

// assistantDisplayTarget renders one installed copy for lists and prompts.
func assistantDisplayTarget(f foundAssistant) string {
	if f.inUse == nil {
		return ""
	}
	if id := strings.TrimSpace(f.inUse.aumid); id != "" {
		return id
	}
	return f.inUse.path
}

// assistantPromptChoice asks which installed assistant opens the folder.
// It runs only at an interactive console; --json and redirected stdin get a
// refusal naming --use instead of a hanging read.
func assistantPromptChoice(installed []foundAssistant) (foundAssistant, error) {
	if jsonOutputMode || !assistantStdinIsTerminal() {
		return foundAssistant{}, refuseInteractivePrompt("choosing an assistant needs a person at the console", "--use <key>")
	}
	fmt.Println("Installed assistants:")
	for i, f := range installed {
		fmt.Printf("  %d) %s - %s\n", i+1, f.assistant.name, assistantDisplayTarget(f))
	}
	fmt.Printf("Choose an assistant [1-%d]: ", len(installed))
	line, rerr := bufio.NewReader(assistantStdin).ReadString('\n')
	if rerr != nil && len(strings.TrimSpace(line)) == 0 {
		return foundAssistant{}, exitClassf(10, "assistant selection needs a number from 1 to %d", len(installed))
	}
	n, perr := strconv.Atoi(strings.TrimSpace(line))
	if perr != nil || n < 1 || n > len(installed) {
		return foundAssistant{}, exitClassf(10, "assistant selection needs a number from 1 to %d, got %q", len(installed), strings.TrimSpace(line))
	}
	return installed[n-1], nil
}

// assistantListPrints prints the installed assistants for --list mode.
func assistantListPrints(installed []foundAssistant) {
	sorted := append([]foundAssistant(nil), installed...)
	sort.Slice(sorted, func(i, j int) bool {
		return strings.ToLower(sorted[i].assistant.key) < strings.ToLower(sorted[j].assistant.key)
	})
	fmt.Println("Installed assistants:")
	for _, f := range sorted {
		fmt.Printf("  %s - %s (%s)\n", f.assistant.key, f.assistant.name, assistantDisplayTarget(f))
	}
}

// handleAssistantCommand runs `assistant <folder> [--use <key>] [--list]`.
func handleAssistantCommand(args []string, hl *HistoryLogger) error {
	opts, err := parseAssistantArgs(args)
	if err != nil {
		usageFailure("assistant", append([]string{"assistant"}, args...), "%v", err)
		return err
	}

	hl.SetCommand("assistant", opts.folder, "assistant")
	beginRun(runActs, "assistant", opts.folder, append([]string{"assistant"}, args...))
	if strings.TrimSpace(activeDryRun().PlanOut) != "" {
		return refusePlanOutUnsupported("assistant")
	}
	restoreModes, rmErr := applyPendingRunModes("assistant")
	if rmErr != nil {
		return rmErr
	}
	defer restoreModes()

	normal, nerr := normalizeAssistantFolder(opts.folder, assistantDirExists)
	if nerr != nil {
		if errors.Is(nerr, errAssistantLaunchRelative) {
			return exitClassf(10, "assistant needs an existing absolute folder, got %q", opts.folder)
		}
		return exitClassf(11, "the folder %q does not exist", opts.folder)
	}

	found, pins := assistantDiscoverAssistants()
	installed := assistantInstalled(found)

	if opts.list {
		if len(installed) == 0 {
			if stale := assistantStale(found); len(stale) > 0 {
				return assistantStaleError(stale[0], pins)
			}
			return assistantZeroError()
		}
		assistantListPrints(installed)
		summary := fmt.Sprintf("Listed %d installed assistant(s) for %s.", len(installed), normal)
		runSummary(summary)
		return nil
	}

	chosen, needPrompt, rerr := assistantResolveTarget(opts, found, pins, installed)
	if rerr != nil {
		return rerr
	}

	if isDryRun() {
		var summary string
		if needPrompt {
			var names []string
			for _, f := range installed {
				names = append(names, f.assistant.name)
			}
			summary = fmt.Sprintf("Dry run (assistant): would ask which of %s opens %s; nothing started.", strings.Join(names, ", "), normal)
		} else {
			summary = fmt.Sprintf("Dry run (assistant): would open %s with %s; nothing started, clipboard untouched.", normal, chosen.assistant.name)
		}
		runSummary(summary)
		fmt.Println(summary)
		return nil
	}
	if needPrompt {
		picked, perr := assistantPromptChoice(installed)
		if perr != nil {
			return perr
		}
		chosen = picked
	}

	outcome, lerr := launchAssistant(chosen.assistant.kind, *chosen.inUse, normal, assistantStartAssistant, assistantWriteClipboard, siblingFileExists, assistantDirExists)
	if lerr != nil {
		var clipErr *assistantClipboardError
		if errors.As(lerr, &clipErr) {
			folder := strings.TrimSpace(clipErr.Folder)
			if folder == "" {
				folder = normal
			}
			summary := fmt.Sprintf("Opened %s, but copying the folder path failed - paste it manually: %s.", chosen.assistant.name, folder)
			runSummary(summary)
			fmt.Println(summary)
			return exitClassf(2, "assistant %q opened, but copying the folder path failed: %v", chosen.assistant.name, lerr)
		}
		switch {
		case errors.Is(lerr, errAssistantLaunchStale):
			for _, f := range found {
				if strings.EqualFold(f.assistant.key, chosen.assistant.key) {
					return assistantStaleError(f, pins)
				}
			}
			return exitClassf(11, "assistant %q is no longer available; reinstall it, then run the command again", chosen.assistant.name)
		case errors.Is(lerr, errAssistantLaunchCarried):
			return exitClassf(11, "assistant %q at %q is a carried copy, not an installation", chosen.assistant.name, chosen.inUse.path)
		case errors.Is(lerr, errAssistantLaunchNoFolder):
			return exitClassf(11, "the folder %q does not exist", normal)
		case errors.Is(lerr, errAssistantLaunchRelative):
			return exitClassf(10, "assistant needs an existing absolute folder, got %q", opts.folder)
		case errors.Is(lerr, errAssistantLaunchUnknown):
			return exitClassf(10, "unknown assistant target for %q", chosen.assistant.name)
		default:
			return exitClassf(2, "could not start assistant %q: %v", chosen.assistant.name, lerr)
		}
	}

	var summary string
	if outcome == assistantLaunchClipboardCopied {
		summary = fmt.Sprintf("Opened %s with %s. The folder path is on the clipboard - paste it into the assistant to continue.", normal, chosen.assistant.name)
	} else {
		summary = fmt.Sprintf("Opened %s with %s.", normal, chosen.assistant.name)
	}
	runSummary(summary)
	fmt.Println(summary)
	return nil
}

// assistantResolveTarget picks the assistant that opens the folder: --use,
// the single installed one, or the single pinned one. Over several installed
// assistants with no single pin it reports needPrompt so the caller prompts on
// stdin (or prints the prompt plan under --dry-run). Stale pins are
// authoritative and never fall back to another copy.
func assistantResolveTarget(opts assistantOptions, found []foundAssistant, pins map[string]string, installed []foundAssistant) (foundAssistant, bool, error) {
	if opts.useSet {
		for _, f := range found {
			if strings.EqualFold(f.assistant.key, opts.useKey) {
				switch {
				case f.installed():
					return f, false, nil
				case f.stalePin:
					return foundAssistant{}, false, assistantStaleError(f, pins)
				default:
					name := f.assistant.name
					if strings.TrimSpace(name) == "" {
						name = f.assistant.key
					}
					return foundAssistant{}, false, exitClassf(11, "assistant %q is not installed", name)
				}
			}
		}
		return foundAssistant{}, false, exitClassf(10, "unknown assistant %q (run filedo assistant <folder> --list to see the installed keys)", opts.useKey)
	}
	switch {
	case len(installed) == 1:
		return installed[0], false, nil
	case len(installed) == 0:
		if stale := assistantStale(found); len(stale) > 0 {
			return foundAssistant{}, false, assistantStaleError(stale[0], pins)
		}
		return foundAssistant{}, false, assistantZeroError()
	}
	var pinned []foundAssistant
	for _, f := range installed {
		if f.inUse != nil && f.inUse.source == assistantSourcePinned {
			pinned = append(pinned, f)
		}
	}
	if len(pinned) == 1 {
		return pinned[0], false, nil
	}
	return foundAssistant{}, true, nil
}
