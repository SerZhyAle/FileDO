package main

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"time"
	"unicode"

	"filedo/fileduplicates"

	"golang.org/x/term"
)

// One policy for the text a run prints (FILEDO-1270). Results, warnings and errors are always printed.
// Progress lines and leading symbols are for a person at a console: a file or a pipe never gets them.
// `--quiet` also removes the banner, the narration, the hint, the result line and the finish line.
// Events, JSON answers, history and exit codes know nothing of it.

const quietFlag = "--quiet"

// quietMode is the global `--quiet`. `check` has an older switch of the same name, which keeps its
// own meaning and never sets this one (quietBelongsToRun).
var quietMode bool

func init() {
	fileduplicates.ShowProgress = progressShown
	fileduplicates.ShowNotes = func() bool { return !quietMode }
}

// stdoutIsConsole is asked on every use: JSON mode and the tests replace os.Stdout.
var stdoutIsConsole = func() bool { return term.IsTerminal(int(os.Stdout.Fd())) }

func progressShown() bool { return !quietMode && stdoutIsConsole() }

// progressf draws or redraws a progress line.
func progressf(format string, a ...any) {
	if progressShown() {
		fmt.Printf(format, a...)
	}
}

// notef tells how the run goes about its work; it is not part of the result.
func notef(format string, a ...any) {
	if !quietMode {
		decoratedf(format, a...)
	}
}

// decoratedf prints a line that begins with a symbol; the symbol stays on a console only.
func decoratedf(format string, a ...any) {
	if !stdoutIsConsole() {
		format = undecorated(format)
	}
	fmt.Printf(format, a...)
}

// stepEndText says how a step of a batch ended, in the words of the result line.
func stepEndText(exitCode int, reason string) string {
	if reason == "" {
		return fmt.Sprintf(" (exit %d)", exitCode)
	}
	return fmt.Sprintf(" (exit %d, reason: %s)", exitCode, reason)
}

// looksLikeOption tells a mistyped option from a value; "-5" is a number.
func looksLikeOption(word string) bool {
	return len(word) > 1 && word[0] == '-' && !strings.ContainsRune("0123456789.", rune(word[1]))
}

// refusedWord is the answer to a word the verb does not know, an option or not.
func refusedWord(verb, word, usage string) error {
	if looksLikeOption(word) {
		return exitClassf(10, "unknown option %q for %s - usage: %s", word, verb, usage)
	}
	return exitClassf(10, "unexpected argument %q - usage: %s", word, usage)
}

// resultTail ends the result line: how long the run took, and the names under which it can be found
// again - its undo run and, when it has a run card, its id in `job list`.
func resultTail(took time.Duration, undo *outcomeUndo) string {
	tail := " | " + formatDurationDetailed(took)
	if undo != nil && undo.Available && undo.RunID > 0 {
		tail += fmt.Sprintf(" | undo run %d", undo.RunID)
	}
	if runIdentity.card != nil {
		tail += " | job " + runIdentity.card.RunID
	}
	return tail
}

// undecorated removes the symbols a line begins with, after any line breaks.
func undecorated(line string) string {
	text := strings.TrimLeft(line, "\n")
	breaks := line[:len(line)-len(text)]
	bare := strings.TrimLeftFunc(text, func(r rune) bool { return unicode.Is(unicode.So, r) || r == '\uFE0F' })
	if bare == text {
		return line
	}
	return breaks + strings.TrimLeft(bare, " ")
}

// quietBelongsToRun reports whether the `--quiet` at args[i] is the global switch: it is not when the
// command is `check`, and not when it is the value of the option before it (`--pattern --quiet`).
func quietBelongsToRun(args []string, i int) bool {
	first := ""
	for n := 1; n < len(args); n++ {
		if strings.EqualFold(args[n], "--events") || strings.EqualFold(args[n], "--stop-file") {
			n++
			continue
		}
		if strings.HasPrefix(args[n], "-") || isNoHistToken(args[n]) {
			continue
		}
		isCheck := strings.EqualFold(args[n], "check")
		if first == "" {
			if isCheck {
				return false
			}
			first = args[n]
			continue
		}
		if isCheck && !isCatalogVerb(first) { // `filedo D: check`
			return false
		}
		break
	}
	return i < 2 || !optionTakesValue(args[i-1])
}

func isCatalogVerb(word string) bool {
	cat, err := loadHelpCatalog()
	if err != nil {
		return false
	}
	return slices.ContainsFunc(cat.Commands, func(c helpCommand) bool {
		name, _, _ := strings.Cut(c.Name, " ")
		return strings.EqualFold(name, word) || slices.ContainsFunc(c.Aliases, func(a string) bool { return strings.EqualFold(a, word) })
	})
}

// optionTakesValue reads the command catalogue; only a line that carries `--quiet` pays for it.
func optionTakesValue(option string) bool {
	if !strings.HasPrefix(option, "-") || strings.Contains(option, "=") {
		return false
	}
	cat, err := loadHelpCatalog()
	if err != nil {
		return false
	}
	for c := range cat.Commands {
		for _, p := range cat.Commands[c].Parameters {
			// `--hash[=<algo>]`: the value never stands alone.
			if p.Kind != "bool" && strings.EqualFold(p.Spelling, option) && !strings.Contains(cat.Commands[c].Synopsis, p.Spelling+"[=") {
				return true
			}
		}
	}
	for _, o := range cat.SharedOptions {
		if o.Kind != "bool" && strings.EqualFold(o.Spelling, option) {
			return true
		}
	}
	return false
}
