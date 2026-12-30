package main

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"filedo/cmdmask"
	"filedo/netdiag"
)

// Credential redaction for history, the batch-line console echo and any other
// surface that repeats the command line (spec section 12, safety invariant 8).
// This runs BEFORE the first verb that can receive a credential ships: a
// credential written to history.json is permanent on the user's disk, with no
// recall.

// fdsecFamilyToken lists the tokens (operations and the fdsec command, in any
// argument position) that mark a command line as belonging to the fdsec
// family. Everything credential-shaped after such a token gets redacted.
var fdsecFamilyToken = map[string]bool{
	"secure": true, "sec": true,
	"unsecure": true, "uns": true, "unsec": true,
	"reveal": true, "rev": true,
	"fdsec": true, "fds": true,
}

// fdsecSubVerb lists the sub-verbs of the verb-first form. Each takes a
// container path as its next token, and that path is not the secret.
func fdsecSubVerb(s string) bool {
	switch s {
	case "info", "verify", "list", "extract", "register", "unregister":
		return true
	}
	return false
}

// fdsecRedactKeeps reports whether an option word survives redaction. The
// vocabulary is the parser's own (fdsecOptionWords), so a word the parser
// would take as the password is never one kept here (FDSEC-18); -all-users
// belongs to register and unregister.
func fdsecRedactKeeps(s string) bool {
	return fdsecOptionWords[s] || s == "-all-users"
}

// fdsecCredentialToken reports whether t is the parser's inline password on
// its own: the `p:` prefix exactly as parseFdsecArgs reads it (case-sensitive,
// so `P:x` is never one) followed by a value that does not begin with `\` or
// `/`. `p:\dir\a.fd-sec` is a path on drive P: and stays one; `p:hunter2` is
// a password wherever it stands, because the prefix is credential syntax by
// itself (FDSEC-BEHAVIOUR 1.4 section 8.2; AUD-09-F3, AUD-29-F2).
func fdsecCredentialToken(t string) bool {
	if !strings.HasPrefix(t, "p:") {
		return false
	}
	v := t[2:]
	return v == "" || (v[0] != '\\' && v[0] != '/')
}

// redactCredentialTarget screens one recorded value - the target field of
// history.json and of the `run` and `step` events - by the same rule: a
// credential-shaped `p:` token is `p:***` there too.
func redactCredentialTarget(t string) string {
	if fdsecCredentialToken(t) {
		return "p:***"
	}
	return t
}

// redactCredentialArgs returns a copy of args with credential material
// removed. A credential-shaped `p:` token (fdsecCredentialToken) is redacted
// on every command line, whatever the verb and whatever its position: a
// transposed verb (`a.txt secrue p:pw`) or a swapped order
// (`fdsec verify p:pw a.fd-sec`) must not turn a password into a logged word.
// The rest of the screening applies to fdsec-family command lines only; every
// other command line otherwise passes through unchanged. The shape stays
// legible: p:<password> becomes p:***, a
// bare password becomes ***. pf:, pe: and k: keep their path or variable
// name - the name is not the secret, and the value never enters a command
// line. Anything unrecognized after an fdsec token is redacted too: redacting
// garbage costs a history line, missing a password costs the user's disk.
//
// Two tokens are deliberately kept because they are paths, not secrets, and a
// history entry without them says nothing: the destination after `to`, and
// the container path after a sub-verb of the verb-first form
// (`filedo fdsec verify <container> <password>`). A sub-verb is one only
// right after `fdsec`: in the target-first form (`a.txt secure verify`) the
// parser takes `verify` as the password, so it is redacted like one. In the
// target-first form the target sits ahead of the verb and is left alone
// unless it is itself a credential-shaped `p:` token. The container slot of
// the verb-first form is the same: kept as a path, but a credential-shaped
// `p:` there is redacted (and the dispatch refuses the line, fdsec_cmd.go).
func redactCredentialArgs(args []string) []string {
	out := make([]string, len(args))
	copy(out, args)
	for i, t := range out {
		if fdsecCredentialToken(t) {
			out[i] = "p:***"
		}
	}
	redactQueryPastText(out)
	redactFetchHeaders(out)
	if redactShellArgs(out) {
		return out
	}
	// The backup pair names its verb first; `sec` after it is an option of
	// backup, not the fdsec verb, so the pair is screened by its own grammar.
	if at := backupVerbAt(out); at >= 0 {
		redactBackupArgs(out, at)
		return out
	}
	if at := archiveVerbAt(out); at >= 0 {
		redactArchiveArgs(out, at)
		return out
	}
	if at := chainVerbAt(out); at >= 0 {
		redactChainArgs(out, at)
		return out
	}
	if at := selectVerbAt(out); at >= 0 {
		redactSelectArgs(out, at)
		return out
	}
	if at := duplicatesVerbAt(out); at >= 0 {
		redactDuplicatesArgs(out, at)
		return out
	}
	// The scan starts at 0, not at 1: a batch line is echoed as its own
	// fields, so the family token can BE the first one (`fdsec verify c p:..`)
	// where an os.Args slice would carry the executable's path there instead.
	verbAt := -1
	for i := 0; i < len(out); i++ {
		if fdsecFamilyToken[strings.ToLower(out[i])] {
			verbAt = i
			break
		}
	}
	// The disk-container family: whichever family's verb stands first owns
	// the line.
	if vdVerb, vdTarget := vdLocate(out); vdVerb >= 0 && (verbAt < 0 || vdVerb <= verbAt) {
		redactVdArgs(out, vdVerb, vdTarget)
		return out
	}
	if verbAt < 0 {
		return out
	}
	start := verbAt + 1
	extract := false // fdsec extract: an --entry value is a sealed name
	redactNext := false
	fam := strings.ToLower(out[verbAt])
	if (fam == "fdsec" || fam == "fds") && start < len(out) && fdsecSubVerb(strings.ToLower(out[start])) {
		sub := strings.ToLower(out[start])
		start++
		// info, verify, list and extract name the container next; it is a path.
		extract = sub == "extract"
		if (sub == "info" || sub == "verify" || sub == "list" || extract) && start < len(out) {
			if !fdsecCredentialToken(out[start]) && fdsecContainerSlotUnrecognised(out[start], start+1 < len(out)) {
				out[start] = "***"
			}
			start++
		}
	}
	keepNext := false           // set after "to": a path follows
	keepConflictPolicy := false // set after "--on-conflict": keep only a valid policy name
	for i := start; i < len(out); i++ {
		t := out[i]
		lt := strings.ToLower(t)
		if redactNext {
			redactNext = false
			out[i] = "***"
			continue
		}
		if extract {
			if lt == "--entry" {
				redactNext = true
				continue
			}
			if strings.HasPrefix(lt, "--entry=") {
				out[i] = t[:len("--entry=")] + "***"
				continue
			}
			if lt == "--temp" || strings.HasPrefix(lt, "--entries-from=") {
				continue
			}
			if lt == "--entries-from" {
				keepNext = true
				continue
			}
		}
		if keepNext {
			keepNext = false
			continue
		}
		if keepConflictPolicy {
			keepConflictPolicy = false
			if !isValidConflictPolicyWord(t) {
				out[i] = "***"
			}
			continue
		}
		if isFlag, _, hasEq := isConflictFlagToken(t); isFlag {
			if hasEq {
				out[i] = redactConflictEqToken(t)
			} else {
				keepConflictPolicy = true
			}
			continue
		}
		switch {
		case lt == "to" || isPlanOutFlag(lt) || isLockRetryValueFlag(lt) || isReceiptValueFlag(lt):
			keepNext = true
		case isDryRunRedactionSafeFlag(lt) || isLockRetryRedactionSafeFlag(lt) || isAtomicRedactionSafeFlag(lt) || isResumeRedactionSafeFlag(lt) || isReceiptRedactionSafeFlag(lt):
			// dry-run, lock-retry, atomic, resume and receipt flags are non-secret
		case strings.HasPrefix(t, "p:"):
			out[i] = "p:***"
		case strings.HasPrefix(t, "pf:"), strings.HasPrefix(t, "pe:"), strings.HasPrefix(t, "k:"):
			// path or variable name: kept, it is not the secret
		case fdsecRedactKeeps(lt):
			// option word
		default:
			out[i] = "***"
		}
	}
	return out
}

// redactQueryPastText hides what `query past --text` looks for: a user who checks
// the history for a password must not leave it in history.json (FILEDO-1095).
// cmdmask holds the same rule for the lines filedoserv stores.
func redactQueryPastText(out []string) {
	var query, past bool
	for i := 0; i < len(out); i++ {
		lt := strings.ToLower(out[i])
		switch {
		case past && lt == "--text" && i+1 < len(out):
			i++
			out[i] = "***"
		case past && strings.HasPrefix(lt, "--text="):
			out[i] = out[i][:len("--text=")] + "***"
		case query && lt == "past":
			past = true
		case lt == "query":
			query = true
		}
	}
}

// redactFetchHeaders hides sensitive request header values (and malformed
// colon-less values) passed to `fetch --header` in history, event streams and
// run reports. Safe headers like User-Agent and Accept stay readable.
func redactFetchHeaders(out []string) {
	seenFetch := false
	for i := 0; i < len(out); i++ {
		t := out[i]
		lt := strings.ToLower(t)
		if !seenFetch {
			if lt == "fetch" {
				seenFetch = true
			}
			continue
		}
		if t == "--" {
			return
		}
		switch {
		case lt == "--header" && i+1 < len(out):
			i++
			out[i] = redactFetchHeaderValue(out[i])
		case strings.HasPrefix(lt, "--header="):
			out[i] = t[:len("--header=")] + redactFetchHeaderValue(t[len("--header="):])
		}
	}
}

func redactFetchHeaderValue(raw string) string {
	colon := strings.IndexByte(raw, ':')
	if colon <= 0 {
		return "***"
	}
	name := raw[:colon]
	val := raw[colon+1:]
	if netdiag.IsSensitiveHeader(name, val) {
		return strings.TrimRight(name, " \t") + ": ***"
	}
	return raw
}

// redactShellArgs masks secrets, shortcut arguments, drive credentials, and
// clipboard text payloads in `filedo shell` command lines before they are
// written to history.json, events, or run reports (FILEDO-2027). It returns
// true when `shell` owns the line so fdsec does not intercept `shell reveal`.
func redactShellArgs(out []string) bool {
	shellAt := -1
	start := 0
	if len(out) > 0 {
		low0 := strings.ToLower(filepath.Base(out[0]))
		if strings.Contains(low0, "filedo") {
			start = 1
		}
	}
	for i := start; i < len(out); i++ {
		t := out[i]
		if t == "--" {
			return false
		}
		lt := strings.ToLower(t)
		if strings.HasPrefix(lt, "-") {
			if (lt == "--events" || lt == "--stop-file" || lt == "--max-bytes" || lt == "--max-files" ||
				lt == "--max-duration" || lt == "--plan-out" || lt == "--receipt" || lt == "--retry-locked" ||
				lt == "--host" || lt == "--from-host" || lt == "--to-host") && i+1 < len(out) {
				i++
			}
			continue
		}
		if lt == "shell" {
			shellAt = i
			break
		}
		// Another top-level verb owns this line.
		return false
	}
	if shellAt < 0 {
		return false
	}
	if shellAt+1 >= len(out) {
		return true
	}

	sub1 := ""
	sub2 := ""
	subIdx := -1
	for i := shellAt + 1; i < len(out); i++ {
		t := out[i]
		if t == "--" {
			break
		}
		lt := strings.ToLower(t)
		if strings.HasPrefix(lt, "-") || isNoHistToken(lt) {
			continue
		}
		if sub1 == "" {
			sub1 = lt
			subIdx = i
			if sub1 == "shortcut" || sub1 == "recycle" || sub1 == "drive" || sub1 == "clipboard" {
				continue
			}
			break
		}
		sub2 = lt
		subIdx = i
		break
	}

	isDriveConnect := sub1 == "drive" && sub2 == "connect"
	isClipWrite := sub1 == "clipboard" && sub2 == "write"
	seenSharePos := false

	for i := shellAt + 1; i < len(out); i++ {
		t := out[i]
		if t == "--" {
			break
		}
		lt := strings.ToLower(t)
		key, val, hasEq := strings.Cut(lt, "=")
		origVal := ""
		if hasEq {
			_, origVal, _ = strings.Cut(t, "=")
		}

		switch key {
		case "--password", "-p", "--pass":
			if hasEq {
				out[i] = t[:len(key)+1] + "***"
			} else if i+1 < len(out) {
				i++
				out[i] = "***"
			}
			continue
		case "--text":
			if isClipWrite {
				if hasEq {
					out[i] = t[:len(key)+1] + "***"
				} else if i+1 < len(out) {
					i++
					out[i] = "***"
				}
				continue
			}
		case "--args", "--arguments", "--params", "--parameters":
			if hasEq {
				out[i] = t[:len(key)+1] + cmdmask.Mask(origVal)
			} else if i+1 < len(out) {
				i++
				out[i] = cmdmask.Mask(out[i])
			}
			continue
		case "--username", "--user":
			if isDriveConnect {
				maskUser := func(u string) string {
					if c := strings.IndexByte(u, ':'); c >= 0 {
						u = u[:c+1] + "***"
					}
					return cmdmask.Mask(u)
				}
				if hasEq {
					out[i] = t[:len(key)+1] + maskUser(origVal)
				} else if i+1 < len(out) {
					i++
					out[i] = maskUser(out[i])
				}
				continue
			}
		case "--password-env":
			if isDriveConnect {
				checkEnv := func(v string) string {
					if v == "" {
						return ""
					}
					for j := 0; j < len(v); j++ {
						c := v[j]
						isAlpha := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_'
						isDigit := c >= '0' && c <= '9'
						if !isAlpha && (j == 0 || !isDigit) {
							return "***"
						}
					}
					return v
				}
				if hasEq {
					_ = val
					out[i] = t[:len(key)+1] + checkEnv(origVal)
				} else if i+1 < len(out) {
					i++
					out[i] = checkEnv(out[i])
				}
				continue
			}
		}

		// Mask UNC share positional token for `shell drive connect`.
		if isDriveConnect && i > subIdx && !seenSharePos && !strings.HasPrefix(lt, "-") && !isNoHistToken(lt) {
			seenSharePos = true
			out[i] = cmdmask.Mask(t)
		}
	}
	return true
}

// ------------------------------------------------------------ the backup pair

// backupVerbAt is the index of a backup or restore verb that opens a line - the
// first field of a batch line, or the one after the executable's path - or -1.
func backupVerbAt(out []string) int {
	for i := 0; i < len(out) && i < 2; i++ {
		w := strings.ToLower(out[i])
		if contains(list_of_flags_for_backup, w) || contains(list_of_flags_for_restore, w) {
			return i
		}
	}
	return -1
}

// redactBackupSetArgs screens a `backup set` line from its subcommand on:
// names, paths and patterns stay; where a password source is taken, a second
// bare word becomes *** - it may be a password typed without its p:.
func redactBackupSetArgs(out []string, at int) {
	sub := strings.ToLower(out[at])
	if sub != "run" && sub != "map" && sub != "restore" && sub != "plan" && sub != "delete" && sub != "show" {
		return
	}
	haveName := false
	for i := at + 1; i < len(out); i++ {
		t := out[i]
		lt := strings.ToLower(t)
		switch {
		case lt == "to" || lt == "stem" || lt == "--remap" || lt == "--remap-drive" || lt == "--only":
			i++
		case lt == "--remap-user":
			if i+1 < len(out) && haveName && backupSetUserValue(out[i+1]) {
				i++
			}
		case (lt == "level" || lt == "gen" || lt == "keep-days") && i+1 < len(out):
			i++
			if _, err := strconv.Atoi(out[i]); err != nil {
				out[i] = "***"
			}
		case lt == "--on-conflict" && i+1 < len(out):
			i++
			if !isValidConflictPolicyWord(out[i]) {
				out[i] = "***"
			}
		case strings.HasPrefix(t, "-") || backupOptionWords[lt]:
		case backupCredentialWord(t, !haveName):
			if strings.HasPrefix(t, "p:") {
				out[i] = "p:***"
			}
		case !haveName:
			haveName = true
		default:
			out[i] = "***"
		}
	}
}

// redactBackupArgs screens a backup, backup verify, or restore line by the
// parser's own grammar (parseBackupArgs / parseBackupVerifyArgs): the source or
// archive after the verb, the path after `to` and the number after `level` are
// kept, and so are the option words and the pf:, pe: and k: names; a p:
// password becomes p:*** and any other word *** - it may be a password typed
// without its p:.
func redactBackupArgs(out []string, at int) {
	isBackup := contains(list_of_flags_for_backup, strings.ToLower(out[at]))
	start := at + 1
	if isBackup && isBackupSetLine(out[start:]) {
		redactBackupSetArgs(out, start+1)
		return
	}
	verify := isBackup && start < len(out) && strings.EqualFold(out[start], "verify")
	if verify {
		start++
	}
	haveSource := false
	for i := start; i < len(out); i++ {
		t := out[i]
		lt := strings.ToLower(t)
		switch {
		case !verify && (lt == "to" || (lt == "stem" && isBackup)):
			// A path, or the stem of a set (backup only: restore has no such
			// word, so a word after it may be a password): a file-name part the
			// artifact carries in its own name, kept like the path after `to`.
			i++
		case !verify && isBackup && func() bool { f, _, _ := backupExcludeFlag(t); return f != "" }():
			// An exclusion pattern is a name or a glob the caller chose, kept like
			// the path after `to` (CLI-EVENT-STREAM 0.21 item O).
			if _, _, hasEq := backupExcludeFlag(t); !hasEq {
				i++
			}
		case !verify && (lt == "level" || lt == "gen" || (lt == "keep-days" && isBackup)):
			if i+1 < len(out) {
				if _, err := strconv.Atoi(out[i+1]); err != nil {
					out[i+1] = "***"
				}
			}
			i++
		case !verify && isConflictFlag(t):
			_, _, hasEq := isConflictFlagToken(t)
			if hasEq {
				out[i] = redactConflictEqToken(t)
			} else if i+1 < len(out) {
				if !isValidConflictPolicyWord(out[i+1]) {
					out[i+1] = "***"
				}
				i++
			}
		case verify && (lt == "nohist" || lt == "no_history"):
		case isDryRunRedactionSafeFlag(lt) || isLockRetryRedactionSafeFlag(lt) || isAtomicRedactionSafeFlag(lt) || isResumeRedactionSafeFlag(lt) || isReceiptRedactionSafeFlag(lt):
			if isPlanOutFlag(lt) || isLockRetryValueFlag(lt) || isReceiptValueFlag(lt) {
				i++
			}
		case !verify && backupOptionWords[lt]:
		case backupCredentialWord(t, !haveSource):
			if strings.HasPrefix(t, "p:") {
				out[i] = "p:***"
			}
		case !haveSource:
			haveSource = true
		default:
			out[i] = "***"
		}
	}
}

func redactChainStepString(raw string) string {
	toks := splitBatchLine(raw)
	if len(toks) == 0 {
		return raw
	}
	idx := 0
	for idx < len(toks) {
		lt := strings.ToLower(toks[idx])
		if strings.HasPrefix(lt, "as:") || strings.HasPrefix(lt, "name:") ||
			strings.HasPrefix(lt, "require:") || strings.HasPrefix(lt, "gate:") {
			idx++
			continue
		}
		break
	}
	if idx >= len(toks) {
		return raw
	}
	redacted := redactCredentialArgs(toks[idx:])
	out := make([]string, 0, len(toks))
	out = append(out, toks[:idx]...)
	out = append(out, redacted...)
	return strings.Join(out, " ")
}

func chainVerbAt(out []string) int {
	for i := 0; i < len(out) && i < 2; i++ {
		if contains(list_of_flags_for_chain, strings.ToLower(out[i])) {
			return i
		}
	}
	return -1
}

// redactChainArgs redacts inline step strings passed to `filedo chain` while
// keeping chain flags, step names, gate expressions, and non-secret paths intact.
func redactChainArgs(out []string, at int) {
	endOpts := false
	for i := at + 1; i < len(out); i++ {
		t := out[i]
		if !endOpts && t == "--" {
			endOpts = true
			continue
		}
		if !endOpts {
			key, val, hasEq := splitFlagToken(t)
			lt := strings.ToLower(t)
			switch {
			case key == "--step" || key == "-step":
				if hasEq {
					out[i] = t[:len(key)+1] + redactChainStepString(val)
				} else if i+1 < len(out) {
					out[i+1] = redactChainStepString(out[i+1])
					i++
				}
				continue
			case key == "--as" || key == "-as" || key == "--name" || key == "-name" ||
				key == "--require" || key == "-require" || key == "--gate" || key == "-gate" ||
				key == "--file" || key == "-file" || key == "--detail-file" || key == "-detail-file":
				if !hasEq && i+1 < len(out) {
					i++
				}
				continue
			case key == "--overwrite" || key == "--force" || key == "--no-undo" || key == "--permanent" ||
				key == "--continue-on-error" || key == "-continue-on-error" ||
				key == "--stop-on-error" || key == "-stop-on-error" ||
				key == "--fail-fast" || key == "-fail-fast" ||
				key == "--stdin" || key == "-stdin" || key == "--with-data" || key == "-with-data" || t == "-" || lt == "nohist" || lt == "no_history":
				continue
			case isDryRunRedactionSafeFlag(lt) || isLockRetryRedactionSafeFlag(lt) || isAtomicRedactionSafeFlag(lt) || isResumeRedactionSafeFlag(lt) || isReceiptRedactionSafeFlag(lt):
				if isPlanOutFlag(lt) || isLockRetryValueFlag(lt) || isReceiptValueFlag(lt) {
					i++
				}
				continue
			case strings.HasPrefix(t, "-"):
				continue
			}
		}
		out[i] = redactChainStepString(t)
	}
}

func selectVerbAt(out []string) int {
	for i := 0; i < len(out) && i < 2; i++ {
		if contains(list_of_flags_for_select, strings.ToLower(out[i])) {
			return i
		}
	}
	return -1
}

// duplicatesVerbAt locates `check-duplicates`/`cd`/`duplicate` in verb-first
// (`cd <dirs>...`) or target-first (`<target> cd ...` / `folder <target> cd ...`)
// command lines so `archive-del sec` never triggers fdsec redaction over normal
// duplicate flags and paths (FILEDO-0332). Files literally named `cd` or
// `duplicate` passed to `fdsec` (`cd secure <pw>`, `fdsec verify duplicate <pw>`)
// are excluded so fdsec redaction still owns those lines.
func duplicatesVerbAt(out []string) int {
	maxIdx := 4
	if len(out) < maxIdx {
		maxIdx = len(out)
	}
	for i := 0; i < maxIdx; i++ {
		w := strings.ToLower(out[i])
		if w == "fdsec" || w == "fds" {
			return -1
		}
		if !contains(list_of_flags_for_duplicates, w) {
			continue
		}
		if i+1 < len(out) {
			next := strings.ToLower(out[i+1])
			if next == "secure" || next == "unsecure" || next == "uns" || next == "unsec" || next == "reveal" || next == "rev" {
				return -1
			}
		}
		return i
	}
	return -1
}

func redactDuplicatesArgs(out []string, at int) {
	for i := at + 1; i < len(out); i++ {
		if fdsecCredentialToken(out[i]) {
			out[i] = "p:***"
		}
	}
}

// redactSelectArgs preserves select filter arguments and delegates any
// `archive`/`pack` tail after `--then` to redactArchiveArgs while redacting any
// credential-shaped `p:` tokens.
func redactSelectArgs(out []string, at int) {
	skipNext := false
	for i := at + 1; i < len(out); i++ {
		t := out[i]
		if skipNext {
			skipNext = false
			continue
		}
		key, _, hasEq := splitFlagToken(t)
		if key == "--then" || key == "-then" {
			if i+1 < len(out) && contains(list_of_flags_for_archive, strings.ToLower(out[i+1])) {
				redactArchiveArgs(out, i+1)
			}
			return
		}
		if !hasEq && selectLeftFlagTakesValue(key) {
			skipNext = true
		}
	}
}

func archiveVerbAt(out []string) int {
	for i := 0; i < len(out) && i < 2; i++ {
		if contains(list_of_flags_for_archive, strings.ToLower(out[i])) {
			return i
		}
	}
	return -1
}

// redactArchiveArgs screens an archive/pack line by parseArchiveArgs's grammar:
// sources, destinations, option words, and non-secret pf:/pe:/k: tokens are
// kept while p:<password> becomes p:*** and sec never triggers fdsec redaction.
func redactArchiveArgs(out []string, at int) {
	sealed := false
	for i := at + 1; i < len(out); i++ {
		if out[i] == "--" {
			break
		}
		if strings.EqualFold(out[i], "sec") || strings.EqualFold(out[i], "--sec") {
			sealed = true
			break
		}
	}
	haveSource := false
	endOpts := false
	for i := at + 1; i < len(out); i++ {
		t := out[i]
		if !endOpts && t == "--" {
			endOpts = true
			continue
		}
		if endOpts {
			if fdsecCredentialToken(t) {
				out[i] = "p:***"
			}
			haveSource = true
			continue
		}
		lt := strings.ToLower(t)
		switch {
		case lt == "to" || lt == "--to" || lt == "stem" || lt == "--stem" || lt == "mtime" || lt == "--mtime":
			i++
		case lt == "level" || lt == "--level" || lt == "gen" || lt == "--gen" || lt == "keep-days" || lt == "--keep-days":
			if i+1 < len(out) {
				if _, err := strconv.Atoi(out[i+1]); err != nil {
					out[i+1] = "***"
				}
			}
			i++
		case isDryRunRedactionSafeFlag(lt) || isLockRetryRedactionSafeFlag(lt) || isAtomicRedactionSafeFlag(lt) || isResumeRedactionSafeFlag(lt) || isReceiptRedactionSafeFlag(lt):
			if isPlanOutFlag(lt) || isLockRetryValueFlag(lt) || isReceiptValueFlag(lt) {
				i++
			}
		case lt == "--max-files" || lt == "-max-files" || lt == "--max-bytes" || lt == "-max-bytes" || lt == "--max-duration" || lt == "-max-duration":
			i++
		case strings.HasPrefix(lt, "--max-files=") || strings.HasPrefix(lt, "-max-files=") ||
			strings.HasPrefix(lt, "--max-bytes=") || strings.HasPrefix(lt, "-max-bytes=") ||
			strings.HasPrefix(lt, "--max-duration=") || strings.HasPrefix(lt, "-max-duration="):
		case lt == "--turbo" || lt == "--fastest" || lt == "--background" || lt == "--bg" || lt == "--verified" || lt == "--verify-write" ||
			lt == "--json" || strings.HasPrefix(lt, "--json="):
		case archiveOptionWords[lt]:
		case archiveCredentialWord(t, !haveSource, sealed):
			if strings.HasPrefix(t, "p:") {
				out[i] = "p:***"
			}
		default:
			haveSource = true
		}
	}
}

// ---------------------------------------------------------------- the vd family

// The disk-container family joins the same redaction (SP-0004 P5 T5.3,
// FDD-BEHAVIOUR 7 rule 2) before any vd verb takes a credential. Its lines
// are recognised in both forms - `vd <verb> <target> ..` and
// `<file.fdd> <verb> ..` - and screened by the same principle as fdsec's:
// what is known to be safe is kept, and anything unrecognised after the verb
// is redacted.

// vdRedactVerbs are the verbs whose line is screened. Every vd verb is here,
// credential-taking or not, so a verb that learns to take one later is
// already covered.
var vdRedactVerbs = map[string]bool{
	"new": true, "create": true, "mount": true, "mnt": true, "attach": true,
	"unmount": true, "umount": true, "detach": true, "save": true, "seal": true,
	"info": true, "i": true, "pass": true, "export": true, "extract": true, "ext": true,
	"verify": true, "vfy": true, "compact": true, "shrink": true, "grow": true, "resize": true,
	"format": true, "chkdsk": true, "destroy": true, "erase": true, "clone": true, "add": true, "forget": true,
	"list": true, "ls": true, "auto": true, "guard": true, "status": true, "stop": true,
	"register": true, "unregister": true, "share": true, "autostart": true,
	"open": true, "close": true, "disks": true, "image": true, "adopt": true,
	"run": true, "autorepair": true,
}

// vdRedactKeeps are the option words of the vd verbs. None of them is ever
// taken as a credential by a vd parser, except by mount's bare trailing token,
// which redactVdArgs screens by mount's own rule first. `new` is pass's word
// before the new credential, which is itself prefixed.
var vdRedactKeeps = map[string]bool{
	"plain": true, "fast": true, "ram": true, "vault": true, "sealed": true,
	"ro": true, "readonly": true, "noscan": true, "force": true, "-y": true, "y": true,
	"nosave": true, "off": true, "on": true, "logon": true, "short": true, "health": true, "-all-users": true,
	"nopass": true, "new": true, "raw": true, "vhd": true, "wipe": true,
	"fs": true, "ntfs": true, "exfat": true, "run": true,
	"noletter": true, "worker": true, "keep": true, "stdin": true, "consent": true,
	"part": true, "max": true, "fix": true, "nohist": true, "no_history": true,
	"norepair": true,
}

// vdRedactValueWords take a value that is not a secret: a drive letter, a
// label, a registry name, a destination.
var vdRedactValueWords = map[string]bool{"as": true, "label": true, "to": true, "wait": true, "size": true, "at": true}

// vdSubjectless are the vd verbs that take no container or name: their
// line has no subject slot to keep.
var vdSubjectless = map[string]bool{
	"list": true, "ls": true, "status": true, "stop": true,
	"register": true, "unregister": true, "disks": true, "autorepair": true,
}

func vdContainerLike(t string) bool {
	switch strings.ToLower(filepath.Ext(t)) {
	case ".fdd", ".vhd", ".vhdx", ".iso":
		return true
	}
	return false
}

// vdDriveSpelling is X:, X:\ or X:/ - the spelling of a drive, never a
// credential to any vd parser.
func vdDriveSpelling(t string) bool {
	if len(t) < 2 || len(t) > 3 || t[1] != ':' {
		return false
	}
	c := t[0] | 0x20
	return c >= 'a' && c <= 'z' && (len(t) == 2 || t[2] == '\\' || t[2] == '/')
}

// vdMountWordList is the option words of mount's bare trailing token: a word here is never a password.
// The window's Runner.VdMountWords is held equal to it by TestShell_VdRedactionWordSetsMatchTheCLI.
var vdMountWordList = []string{"ro", "readonly", "noscan", "as", "noletter", "worker", "keep", "stdin", "nohist", "no_history", "norepair"}

// vdMountWordSet mirrors vdMountOptionWord for the bare-token rule.
func vdMountWordSet(t string) bool {
	if contains(vdMountWordList, strings.ToLower(t)) {
		return true
	}
	return vdDriveSpelling(t)
}

// vdLocate finds a vd line's verb: the word after vd or vdisk, or a vd verb
// right after a container path. target is the index kept as the line's
// subject: the path or name after a namespace verb, or the container ahead of
// a target-first verb. verbAt is -1 on a line of another family.
func vdLocate(out []string) (verbAt, target int) {
	for i := 0; i+1 < len(out); i++ {
		lt := strings.ToLower(out[i])
		// Any word after vd is its verb, known or not: a mistyped verb
		// must not turn the password after it into a logged word.
		if lt == "vd" || lt == "vdisk" {
			return i + 1, i + 2
		}
		if vdContainerLike(out[i]) && vdRedactVerbs[strings.ToLower(out[i+1])] {
			return i + 1, i
		}
	}
	return -1, -1
}

// redactVdArgs screens a vd line in place, from its verb on.
func redactVdArgs(out []string, verbAt, target int) {
	verb := strings.ToLower(out[verbAt])
	if verb == "run" {
		redactVdRunArgs(out, verbAt, target)
		return
	}
	start := verbAt + 1
	if !vdRedactVerbs[verb] {
		// An unknown verb keeps nothing after it but option words.
		target = -1
	}
	if vdSubjectless[verb] {
		// A verb that takes no subject keeps no word as one: the word after
		// it is screened like any other (vd list <password> is refused, and
		// its line still reaches history.json).
		target = -1
	}
	if target > verbAt && target < len(out) {
		if fdsecCredentialToken(out[target]) {
			target = verbAt // the subject slot holds a credential: screened below
		} else {
			start = target + 1
		}
	}
	// new: the path and the size are positional.
	if (verb == "new" || verb == "create") && target > verbAt {
		start = target + 2
		// The size slot is kept only when it reads as a size, which is all
		// vd new ever takes it for.
		if s := target + 1; s < len(out) && !vdSizeShaped(out[s]) {
			out[s] = "***"
		}
	}
	// mount's bare trailing token (vdParseMountOpts): the one word after the
	// container, when it is neither an option nor a prefixed credential, is
	// the password.
	switch verb {
	case "mount", "mnt", "attach":
		if start == len(out)-1 {
			t := out[start]
			if !isCredentialToken(t) && !vdMountWordSet(t) {
				out[start] = "***"
				return
			}
		}
	}
	// One positional word is kept by what the verb's parser takes it for:
	// export's destination (the first word that is no option, unless `to`
	// named it) and grow's size, when it reads as one.
	destFree := verb == "export" || verb == "extract" || verb == "ext"
	sizeFree := verb == "grow" || verb == "resize"
	keepNext := false
	for i := start; i < len(out); i++ {
		t := out[i]
		lt := strings.ToLower(t)
		if keepNext {
			keepNext = false
			continue
		}
		switch {
		case destFree && !isCredentialToken(t) && !vdRedactKeeps[lt] && !vdRedactValueWords[lt]:
			// export's destination: a path, which the parser never takes as a credential
			destFree = false
		case strings.HasPrefix(t, "p:"):
			out[i] = "p:***"
		case strings.HasPrefix(t, "pf:"), strings.HasPrefix(t, "pe:"), strings.HasPrefix(t, "k:"):
			// a path or a variable name: kept, it is not the secret
		case vdRedactValueWords[lt]:
			keepNext = true
			if lt == "to" {
				destFree = false
			}
		case isDryRunRedactionSafeFlag(lt) || isLockRetryRedactionSafeFlag(lt) || isAtomicRedactionSafeFlag(lt) || isResumeRedactionSafeFlag(lt) || isReceiptRedactionSafeFlag(lt):
			if isPlanOutFlag(lt) || isLockRetryValueFlag(lt) || isReceiptValueFlag(lt) {
				keepNext = true
			}
		case vdRedactKeeps[lt], vdContainerLike(t), vdDriveSpelling(t):
			// an option word, a container path, a drive
		case sizeFree && vdSizeShaped(t):
			sizeFree = false
		case verb == "autorepair" && (lt == "mount" || lt == "sight" || lt == "status"):
			// the words of `vd autorepair`, and only there
		case verb == "status" && lt == "json":
			// the bare word of `vd status json` (SP-0063 8.1), and only there
		default:
			out[i] = "***"
		}
	}
}

// vdSizeShaped is a size as vd new reads one (parseSize): a decimal number,
// then at most one unit - k, m, g, t, with or without a b (20G, 1.5T, 2048).
func vdSizeShaped(t string) bool {
	i, dots := 0, 0
	for i < len(t) && (t[i] >= '0' && t[i] <= '9' || t[i] == '.') {
		if t[i] == '.' {
			dots++
		}
		i++
	}
	if i == 0 || dots > 1 || i == dots {
		return false
	}
	switch strings.ToLower(t[i:]) {
	case "", "k", "m", "g", "t", "kb", "mb", "gb", "tb":
		return true
	}
	return false
}

// redactCredentialText screens a recorded message - an error's text for the
// finding event and history.json - by the same rule as the arguments: every
// word that is a credential-shaped `p:` token becomes `p:***`. An error
// quotes the word it failed on, and a password typed into a path or
// operation slot is that word (`Unknown command "p:.."`, `GetFileAttributesEx
// p:..: ..`); the arguments were redacted and the error was not (SP-0064
// T1-F2). A word starts after a space, a quote or an opening bracket and runs
// to the next space or quote; a `p:\..` or `p:/..` path is not a credential.
func redactCredentialText(s string) string {
	s = redactRememberedCredentials(s)
	if !strings.Contains(s, "p:") {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); {
		if strings.HasPrefix(s[i:], "p:") && (i == 0 || strings.ContainsRune(" \t\r\n\"'`([{=", rune(s[i-1]))) {
			end := i + 2
			for end < len(s) && !strings.ContainsRune(" \t\r\n\"'`", rune(s[end])) {
				end++
			}
			if fdsecCredentialToken(s[i:end]) {
				b.WriteString("p:***")
				i = end
				continue
			}
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

// fdsecContainerSlotUnrecognised reports whether the container slot of the
// verb-first form (`fdsec info|verify <container> [password]`) holds a word
// that is not a container: nothing by that name exists, it is not written like
// a path (no separator, no .fd-sec name), and another token follows it. That is
// the bare form of the slip `fdsec verify <password> <container>`: the word may
// be the password, so it is refused like a `p:` token there and recorded as
// `***` - anything unrecognised is redacted (FDSEC-BEHAVIOUR section 8.2,
// SP-0064 AUD-52-F1). A slot with nothing after it is a path the user meant,
// however it is spelled, and a missing file there stays an I/O error.
func fdsecContainerSlotUnrecognised(slot string, followed bool) bool {
	if !followed || slot == "" || strings.ContainsAny(slot, `\/`) || strings.HasSuffix(strings.ToLower(slot), ".fd-sec") {
		return false
	}
	_, err := os.Stat(slot)
	return err != nil
}

// credentialValues are the values of the `p:` tokens this process was given,
// on its command line and on every batch line it began. redactCredentialText
// removes each one whole before its word rule runs: a password that holds a
// space is one argument, and the word rule alone kept everything after the
// first space (SP-0064 R-F1). A value shorter than three bytes is left to the
// word rule - replacing it everywhere would garble every message.
var credentialValues struct {
	sync.Mutex
	v []string
}

func rememberCredentialValues(args []string) {
	var flat []string
	flat = append(flat, args...)
	if at := chainVerbAt(args); at >= 0 {
		for _, a := range args[at+1:] {
			key, val, hasEq := splitFlagToken(a)
			if (key == "--step" || key == "-step") && hasEq {
				flat = append(flat, splitBatchLine(val)...)
			} else if !strings.HasPrefix(a, "-") && a != "" {
				flat = append(flat, splitBatchLine(a)...)
			}
		}
	}
	flat = append(flat, vdRunRememberCredentials(args)...)
	credentialValues.Lock()
	defer credentialValues.Unlock()
	for _, a := range flat {
		if !fdsecCredentialToken(a) || len(a) < 5 {
			continue
		}
		v := a[2:]
		known := false
		for _, k := range credentialValues.v {
			if k == v {
				known = true
				break
			}
		}
		if !known {
			credentialValues.v = append(credentialValues.v, v)
		}
	}
}

func redactRememberedCredentials(s string) string {
	credentialValues.Lock()
	defer credentialValues.Unlock()
	for _, v := range credentialValues.v {
		s = strings.ReplaceAll(s, v, "***")
		if q := strconv.Quote(v); q[1:len(q)-1] != v {
			s = strings.ReplaceAll(s, q[1:len(q)-1], "***")
		}
	}
	return s
}
