package fileduplicates

import (
	"fmt"
	"strconv"
	"strings"
)

// ShowProgress and ShowNotes are the program's output policy: whether a progress line, or a remark on
// how the scan is done, is wanted on stdout now. The command-line program sets both.
var (
	ShowProgress = func() bool { return true }
	ShowNotes    = func() bool { return true }
)

// ruleModes maps the rule words to the copy that is kept. Each word names
// what is removed: `old` removes the older copies (the newest is kept), `new`
// the newer ones, `abc` every name but the alphabetically last, `xyz` every
// name but the alphabetically first.
var ruleModes = map[string]DuplicateSelectionMode{
	"old": NewestAsOriginal,
	"new": OldestAsOriginal,
	"abc": LastAlphaAsOriginal,
	"xyz": FirstAlphaAsOriginal,
}

// isDupCredentialToken reports whether raw is a credential token for
// archive-del sec (p:<pw>, pf:<file>, pe:<VAR>, k:<keyfile>), while keeping
// drive-letter paths like p:\folder or k:\folder as ordinary paths.
func isDupCredentialToken(raw string) bool {
	switch {
	case strings.HasPrefix(raw, "p:"):
		v := raw[2:]
		return v == "" || (v[0] != '\\' && v[0] != '/')
	case strings.HasPrefix(raw, "pe:"):
		return len(raw) > 3
	case strings.HasPrefix(raw, "pf:"):
		return len(raw) > 3
	case strings.HasPrefix(raw, "k:"):
		v := raw[2:]
		return len(v) > 0 && v[0] != '\\' && v[0] != '/'
	}
	return false
}

// isReservedWord reports whether a word is one of the option words, so that
// `move -y` or `list del` is read as a missing operand rather than as a
// folder named "-y".
func isReservedWord(w string) bool {
	if isDupCredentialToken(w) {
		return true
	}
	low := strings.ToLower(w)
	for _, pfx := range []string{
		"--on-conflict=", "-on-conflict=",
		"--plan-out=",
		"--prefer-dir=", "-prefer-dir=",
		"--root=", "-root=", "--dir=", "-dir=",
		"archive-del=", "--archive-del=", "archive-delete=", "--archive-delete=",
		"--to=", "-to=",
		"--level=", "-level=",
	} {
		if strings.HasPrefix(low, pfx) {
			return true
		}
	}
	switch low {
	case "list", "--plan-out", "--dry-run", "-dry-run", "--on-conflict", "-on-conflict",
		"quiet", "q", "short", "s",
		"move", "del", "delete", "archive-del", "--archive-del", "archive-delete", "--archive-delete",
		"to", "--to", "sec", "--sec", "keep-zip", "--keep-zip", "level", "--level",
		"--prefer-dir", "-prefer-dir", "--prune-empty-dirs", "-prune-empty-dirs",
		"--root", "-root", "--dir", "-dir",
		"-y", "--yes", "--permanent", "--no-undo", "--require-unchanged",
		"--skip-online-only", "-skip-online-only",
		"old", "new", "abc", "xyz", "nohist", "no_history":
		return true
	}
	return false
}

func parseDuplicateConflictPolicy(raw string) (ConflictPolicy, bool) {
	v := ConflictPolicy(strings.ToLower(strings.TrimSpace(raw)))
	switch v {
	case ConflictKeep, ConflictReplace, ConflictNewer, ConflictRename, ConflictFail:
		return v, true
	}
	return ConflictDefault, false
}

// ParseArguments parses command line arguments for duplicate processing.
//
// Word order does not matter: every decision is taken after the whole list
// is read. Whether each file is asked about is decided by one explicit word,
// -y (or --yes), and never by the rule word or its position (DUP-03). Words
// that cannot be accepted are kept for Validate, which refuses the run.
func ParseArguments(args []string) DuplicateOptions {
	options := DefaultOptions()
	rule := ""
	action := ""

	for i := 0; i < len(args); i++ {
		raw := strings.TrimSpace(args[i])
		arg := strings.ToLower(raw)
		if arg == "" {
			continue
		}

		switch arg {
		case "list":
			if i+1 < len(args) && !isReservedWord(args[i+1]) {
				options.OutputPath = args[i+1]
				options.OutputFileSpecified = true
				i++ // Skip the next argument as it's the filename
			} else {
				options.problems = append(options.problems, "'list' needs a file name after it")
			}

		case "--plan-out":
			if i+1 < len(args) && !isReservedWord(args[i+1]) {
				options.PlanOutPath = args[i+1]
				i++ // Skip the next argument as it's the plan file path
			} else {
				options.problems = append(options.problems, "'--plan-out' needs a file name after it")
			}

		case "--dry-run", "-dry-run":
			options.DryRun = true

		case "quiet", "q", "short", "s":
			options.Verbose = false

		case "old", "new", "abc", "xyz":
			if rule != "" && rule != arg {
				options.problems = append(options.problems,
					fmt.Sprintf("two rules given (%s and %s); give one", rule, arg))
			}
			rule = arg
			options.SelectionMode = ruleModes[arg]
			options.SelectionModeSet = true

		case "move":
			if action != "" && action != "move" {
				if action == "del" {
					options.problems = append(options.problems, "both 'del' and 'move' given; give one")
				} else {
					options.problems = append(options.problems, fmt.Sprintf("both '%s' and 'move' given; give one", action))
				}
			}
			action = "move"
			if i+1 < len(args) && !isReservedWord(args[i+1]) {
				options.Action = MoveAction
				options.TargetDir = args[i+1]
				i++ // Skip the next argument as it's the target directory
			} else {
				options.problems = append(options.problems, "'move' needs a target folder after it")
			}

		case "delete", "del":
			if action != "" && action != "del" {
				if action == "move" {
					options.problems = append(options.problems, "both 'del' and 'move' given; give one")
				} else {
					options.problems = append(options.problems, fmt.Sprintf("both '%s' and 'del' given; give one", action))
				}
			}
			action = "del"
			options.Action = DeleteAction

		case "archive-del", "--archive-del", "archive-delete", "--archive-delete":
			if action != "" && action != "archive-del" {
				options.problems = append(options.problems, fmt.Sprintf("both '%s' and 'archive-del' given; give one", action))
			}
			action = "archive-del"
			options.Action = ArchiveDeleteAction
			if i+1 < len(args) && !isReservedWord(args[i+1]) && !strings.HasPrefix(strings.TrimSpace(args[i+1]), "-") {
				options.ArchivePath = strings.TrimSpace(args[i+1])
				i++
			}

		case "to", "--to":
			if i+1 < len(args) && !isReservedWord(args[i+1]) {
				options.ArchivePath = strings.TrimSpace(args[i+1])
				i++
			} else {
				options.problems = append(options.problems, "'to' needs a destination archive file or folder after it")
			}

		case "sec", "--sec":
			options.ArchiveSealed = true

		case "keep-zip", "--keep-zip":
			options.ArchiveKeepZip = true

		case "level", "--level":
			if i+1 < len(args) {
				n, err := strconv.Atoi(strings.TrimSpace(args[i+1]))
				if err != nil || n < 0 || n > 9 {
					options.problems = append(options.problems, "'level' takes a number from 0 to 9")
				} else {
					options.ArchiveLevel = n
				}
				i++
			} else {
				options.problems = append(options.problems, "'level' needs a number from 0 to 9")
			}

		case "--prefer-dir", "-prefer-dir":
			if i+1 < len(args) && !isReservedWord(args[i+1]) {
				val := strings.TrimSpace(args[i+1])
				if val == "" {
					options.problems = append(options.problems, "'--prefer-dir' needs a folder path after it")
				} else {
					options.PreferDirs = append(options.PreferDirs, val)
				}
				i++
			} else {
				options.problems = append(options.problems, "'--prefer-dir' needs a folder path after it")
			}

		case "--root", "-root", "--dir", "-dir":
			if i+1 < len(args) && !isReservedWord(args[i+1]) {
				val := strings.TrimSpace(args[i+1])
				if val == "" {
					options.problems = append(options.problems, fmt.Sprintf("'%s' needs a folder path after it", raw))
				} else {
					options.ExtraRoots = append(options.ExtraRoots, val)
				}
				i++
			} else {
				options.problems = append(options.problems, fmt.Sprintf("'%s' needs a folder path after it", raw))
			}

		case "--prune-empty-dirs", "-prune-empty-dirs":
			options.PruneEmptyDirs = true

		case "--skip-online-only", "-skip-online-only":
			options.SkipOnlineOnly = true

		case "--require-unchanged":
			options.RequireUnchanged = true

		case "-y", "--yes":
			options.BatchMode = true

		case "--permanent", "--no-undo":
			options.Permanent = true

		case "--on-conflict", "-on-conflict":
			if i+1 < len(args) {
				val := args[i+1]
				i++
				p, ok := parseDuplicateConflictPolicy(val)
				if !ok {
					options.problems = append(options.problems, fmt.Sprintf("invalid --on-conflict policy %q (supported: keep, replace, newer, rename, fail)", val))
				} else if options.ConflictPolicy != ConflictDefault && options.ConflictPolicy != p {
					options.problems = append(options.problems, fmt.Sprintf("conflicting --on-conflict policies (%s and %s)", options.ConflictPolicy, p))
				} else {
					options.ConflictPolicy = p
				}
			} else {
				options.problems = append(options.problems, "'--on-conflict' needs a policy (keep, replace, newer, rename, fail)")
			}

		case "nohist", "no_history":
			// Read by the history logger; nothing to do here.

		default:
			if strings.HasPrefix(arg, "--on-conflict=") || strings.HasPrefix(arg, "-on-conflict=") {
				eq := strings.IndexByte(raw, '=')
				val := strings.TrimSpace(raw[eq+1:])
				p, ok := parseDuplicateConflictPolicy(val)
				if !ok {
					options.problems = append(options.problems, fmt.Sprintf("invalid --on-conflict policy %q (supported: keep, replace, newer, rename, fail)", val))
				} else if options.ConflictPolicy != ConflictDefault && options.ConflictPolicy != p {
					options.problems = append(options.problems, fmt.Sprintf("conflicting --on-conflict policies (%s and %s)", options.ConflictPolicy, p))
				} else {
					options.ConflictPolicy = p
				}
				continue
			}
			if strings.HasPrefix(arg, "--plan-out=") {
				val := strings.TrimSpace(raw[len("--plan-out="):])
				if val == "" {
					options.problems = append(options.problems, "'--plan-out' needs a file name after it")
				} else {
					options.PlanOutPath = val
				}
				continue
			}
			if strings.HasPrefix(arg, "--prefer-dir=") || strings.HasPrefix(arg, "-prefer-dir=") {
				eq := strings.IndexByte(raw, '=')
				val := strings.TrimSpace(raw[eq+1:])
				if val == "" {
					options.problems = append(options.problems, "'--prefer-dir' needs a folder path after it")
				} else {
					options.PreferDirs = append(options.PreferDirs, val)
				}
				continue
			}
			if strings.HasPrefix(arg, "--root=") || strings.HasPrefix(arg, "-root=") ||
				strings.HasPrefix(arg, "--dir=") || strings.HasPrefix(arg, "-dir=") {
				eq := strings.IndexByte(raw, '=')
				val := strings.TrimSpace(raw[eq+1:])
				if val == "" {
					options.problems = append(options.problems, "'--root' needs a folder path after it")
				} else {
					options.ExtraRoots = append(options.ExtraRoots, val)
				}
				continue
			}
			if strings.HasPrefix(arg, "archive-del=") || strings.HasPrefix(arg, "--archive-del=") ||
				strings.HasPrefix(arg, "archive-delete=") || strings.HasPrefix(arg, "--archive-delete=") {
				if action != "" && action != "archive-del" {
					options.problems = append(options.problems, fmt.Sprintf("both '%s' and 'archive-del' given; give one", action))
				}
				action = "archive-del"
				options.Action = ArchiveDeleteAction
				eq := strings.IndexByte(raw, '=')
				val := strings.TrimSpace(raw[eq+1:])
				if val == "" {
					options.problems = append(options.problems, "'archive-del=' needs a destination archive file or folder")
				} else {
					options.ArchivePath = val
				}
				continue
			}
			if strings.HasPrefix(arg, "--to=") || strings.HasPrefix(arg, "-to=") {
				eq := strings.IndexByte(raw, '=')
				val := strings.TrimSpace(raw[eq+1:])
				if val == "" {
					options.problems = append(options.problems, "'--to' needs a destination archive file or folder")
				} else {
					options.ArchivePath = val
				}
				continue
			}
			if strings.HasPrefix(arg, "--level=") || strings.HasPrefix(arg, "-level=") {
				eq := strings.IndexByte(raw, '=')
				val := strings.TrimSpace(raw[eq+1:])
				n, err := strconv.Atoi(val)
				if err != nil || n < 0 || n > 9 {
					options.problems = append(options.problems, "'--level' takes a number from 0 to 9")
				} else {
					options.ArchiveLevel = n
				}
				continue
			}
			if isDupCredentialToken(raw) {
				if options.ArchiveCred != "" {
					options.problems = append(options.problems, "one password source only: p:, pf:, pe: or k:")
				} else {
					options.ArchiveCred = raw
				}
				continue
			}
			options.problems = append(options.problems, fmt.Sprintf("unknown word %q", raw))
		}
	}

	return options
}

// Validate refuses options ParseArguments could not make sense of. A typo in
// a rule word must not quietly fall back to the default rule and delete the
// other copy.
func (o DuplicateOptions) Validate() error {
	if len(o.problems) > 0 {
		return &UsageError{Msg: "check-duplicates: " + strings.Join(o.problems, "; ") +
			". Words: old|new|abc|xyz, del | move <folder> | archive-del [dest] [sec] [keep-zip] [level <0-9>], --prefer-dir <folder>, --root <folder>, --prune-empty-dirs, --on-conflict <keep|replace|newer|rename|fail>, list <file>, quiet, -y, --permanent, --dry-run, --plan-out <file>, --skip-online-only"}
	}
	if o.ConflictPolicy != ConflictDefault && o.Action != MoveAction {
		return &UsageError{Msg: "check-duplicates: '--on-conflict' applies only to 'move <folder>'"}
	}
	if o.Action != ArchiveDeleteAction {
		if o.ArchivePath != "" {
			return &UsageError{Msg: "check-duplicates: archive destination ('to' / archive path) applies only to 'archive-del'"}
		}
		if o.ArchiveSealed {
			return &UsageError{Msg: "check-duplicates: 'sec' applies only to 'archive-del'"}
		}
		if o.ArchiveKeepZip {
			return &UsageError{Msg: "check-duplicates: 'keep-zip' applies only to 'archive-del sec'"}
		}
		if o.ArchiveLevel >= 0 {
			return &UsageError{Msg: "check-duplicates: 'level' applies only to 'archive-del'"}
		}
		if o.ArchiveCred != "" {
			return &UsageError{Msg: "check-duplicates: a password seals the duplicate archive, which requires 'archive-del sec'"}
		}
	}
	if o.ArchiveKeepZip && !o.ArchiveSealed {
		return &UsageError{Msg: "check-duplicates: 'keep-zip' keeps the zip a sealed archive was made from; it requires 'sec'"}
	}
	if o.ArchiveCred != "" && !o.ArchiveSealed {
		return &UsageError{Msg: "check-duplicates: a password seals the duplicate archive, which requires 'sec'"}
	}
	if o.PruneEmptyDirs && o.Action == NoAction {
		return &UsageError{Msg: "check-duplicates: '--prune-empty-dirs' requires 'del', 'move <folder>', or 'archive-del'"}
	}
	if o.PlanOutPath != "" && o.Action != NoAction && !o.DryRun {
		return &UsageError{Msg: "check-duplicates: '--plan-out' is read-only and cannot be combined with 'del', 'move', or 'archive-del' unless --dry-run is set"}
	}
	if o.DryRun && o.Action == NoAction && o.PlanOutPath == "" {
		return &UsageError{Msg: "check-duplicates without del, move, or archive-del is already read-only; pass del, move, or archive-del with --dry-run to preview removal"}
	}
	return nil
}

// CheckConsent refuses a deleting or moving run that would have to ask about
// every file while nobody can answer: no console, or a caller with a machine
// stop channel. -y is the only way to say yes in advance.
func (o DuplicateOptions) CheckConsent() error {
	if o.DryRun || o.Action == NoAction || o.BatchMode || o.Interactive {
		return nil
	}
	return &UsageError{Msg: fmt.Sprintf(
		"check-duplicates: '%s' asks before each file and nobody can answer here (no console); "+
			"add -y to confirm every %s in advance", o.actionWord(), o.actionNoun())}
}

func (o DuplicateOptions) actionWord() string {
	switch o.Action {
	case MoveAction:
		return "move"
	case ArchiveDeleteAction:
		return "archive-del"
	default:
		return "del"
	}
}

func (o DuplicateOptions) actionNoun() string {
	switch o.Action {
	case MoveAction:
		return "move"
	case ArchiveDeleteAction:
		return "archive-and-delete"
	default:
		return "deletion"
	}
}

// RuleToken returns the CLI rule word ("old", "new", "abc", "xyz"), or "" for the default rule.
func (o DuplicateOptions) RuleToken() string {
	if !o.SelectionModeSet {
		return ""
	}
	switch o.SelectionMode {
	case OldestAsOriginal:
		return "new"
	case FirstAlphaAsOriginal:
		return "xyz"
	case LastAlphaAsOriginal:
		return "abc"
	default:
		return "old"
	}
}

// RuleDescription says which copy the rule keeps, in the words printed before
// any deletion (DUP-09).
func (o DuplicateOptions) RuleDescription() string {
	var s string
	switch o.SelectionMode {
	case OldestAsOriginal:
		s = "keep the oldest copy (by creation time), remove the newer ones"
	case FirstAlphaAsOriginal:
		s = "keep the alphabetically first name, remove the others"
	case LastAlphaAsOriginal:
		s = "keep the alphabetically last name, remove the others"
	default:
		s = "keep the newest copy (by creation time), remove the older ones"
	}
	if !o.SelectionModeSet {
		s += " (the default rule)"
	}
	if len(o.PreferDirs) > 0 {
		s = fmt.Sprintf("prefer copies in %s; on ties, %s", strings.Join(o.PreferDirs, ", "), s)
	}
	return s
}
