package main

// `filedo can <command> [options]` (FILEDO-0950): the short question a script or
// an agent asks instead of reading the whole manifest - is this command, with
// these options, supported by this copy of FileDO? One line, exit 0 for yes and
// 1 for no. `filedo can <command> --help` is the short help of one command: its
// line of use and its options, nothing else.
//
// Like an app command it is not a run: no banner, no history line, no events
// file. It reads the embedded English command database (command-help.json) and,
// for the newer-copy note, the places copies.go looks at. It changes nothing.

import (
	"fmt"
	"io"
	"sort"
	"strings"
)

const (
	canWord        = "can"
	reasonNoOption = "unsupported"
)

// canGlobalFlags are taken by every console run before the verb reads its own
// arguments, so no command declares them.
var canGlobalFlags = []string{"--events", "--stop-file", "--no-ui", "--pause", "--run-id", "--origin"}

var canSynopsisFlag = newLazyRegexp(`(?:^|[^\w-])(--[a-z][a-z0-9-]*)`)

// canOption is one word a command takes.
type canOption struct {
	takesValue bool
	values     []string
}

type canMissing struct {
	Word    string   `json:"word"`
	Nearest string   `json:"nearest,omitempty"`
	Values  []string `json:"values,omitempty"`
}

type canResult struct {
	Supported bool
	Command   string
	Asked     []string
	Missing   []canMissing
	Message   string
}

// canCommandWords splits the question into the command and what follows it: the
// longest run of leading words that names a command or one of its aliases.
func canCommandWords(cat *helpCatalog, args []string) (*helpCommand, []string) {
	n := 0
	for n < len(args) && !strings.HasPrefix(args[n], "-") {
		n++
	}
	for ; n > 0; n-- {
		query := strings.ToLower(strings.Join(args[:n], " "))
		for i := range cat.Commands {
			if strings.ToLower(cat.Commands[i].Name) == query {
				return &cat.Commands[i], args[n:]
			}
		}
		for i := range cat.Commands {
			c := &cat.Commands[i]
			for _, al := range c.Aliases {
				al = strings.ToLower(al)
				if al == query || (c.Family == "vd" && "vd "+al == query) {
					return c, args[n:]
				}
			}
		}
	}
	return nil, args
}

// canSkipTarget drops a leading target of the target-first grammar (`D: speed`,
// `folder E:\data info`), so that line is judged by its command.
func canSkipTarget(cat *helpCatalog, args []string) []string {
	rest := args
	for len(rest) > 1 {
		if cmd, _ := canCommandWords(cat, rest); cmd != nil {
			return rest
		}
		switch first := strings.ToLower(rest[0]); {
		case first == "device", first == "folder", first == "file", first == "network", canLooksLikeValue(first):
			rest = rest[1:]
		default:
			return args
		}
	}
	return rest
}

// canOptionsOf collects every option and keyword a command takes, by lower-case
// spelling. Prefixes such as `pe:` are kept with their colon.
func canOptionsOf(cat *helpCatalog, cmd *helpCommand) (map[string]canOption, []string) {
	out := map[string]canOption{}
	var positionalValues []string
	add := func(word string, o canOption) {
		word = strings.ToLower(word)
		if word == "" || strings.ContainsAny(word, "<| ") {
			return
		}
		if _, ok := out[word]; !ok {
			out[word] = o
		}
	}
	for _, p := range cmd.Parameters {
		if p.Position == "positional" {
			positionalValues = append(positionalValues, p.Values...)
			// `<topic>` or `old|new` names the value's place, not a word to type.
			if strings.ContainsAny(p.Spelling, "<|") {
				continue
			}
		}
		o := canOption{takesValue: p.Kind != "bool", values: p.Values}
		// A keyword of two words (`from list`) is typed as two; the value follows the last.
		words := strings.Fields(p.Spelling)
		for i, word := range words {
			add(word, canOption{takesValue: o.takesValue && i == len(words)-1, values: o.values})
		}
		for _, a := range p.Aliases {
			add(a, o)
		}
	}
	for _, ref := range cmd.SharedOptionRefs {
		so := cat.sharedByID[ref]
		if so == nil {
			continue
		}
		o := canOption{takesValue: so.Kind != "bool", values: so.Values}
		add(so.Spelling, o)
		for _, a := range so.Aliases {
			add(a, o)
		}
	}
	for _, m := range canSynopsisFlag.FindAllStringSubmatch(cmd.Synopsis, -1) {
		add(m[1], canOption{})
	}
	return out, positionalValues
}

func canContainsFold(list []string, word string) bool {
	for _, v := range list {
		if strings.EqualFold(v, word) {
			return true
		}
	}
	return false
}

// canLooksLikeValue is true for a word that is plainly a target or a number, so
// a caller may paste the whole command line it means to run.
func canLooksLikeValue(word string) bool {
	return word == "" || strings.ContainsAny(word, `\/:.*?<>`) || (word[0] >= '0' && word[0] <= '9')
}

// canAsk answers the question. args are the words after `can`.
func canAsk(cat *helpCatalog, args []string) canResult {
	args = canSkipTarget(cat, args)
	cmd, rest := canCommandWords(cat, args)
	if cmd == nil {
		return canUnknownCommand(cat, args)
	}
	res := canResult{Command: cmd.Name, Asked: []string{}, Missing: []canMissing{}}
	options, positional := canOptionsOf(cat, cmd)

	var pending *canOption
	pendingName := ""
	wrongValue := func(o *canOption, name, value string) {
		if len(o.values) > 0 && !canContainsFold(o.values, value) {
			res.Missing = append(res.Missing, canMissing{Word: name + " " + value, Values: o.values})
		}
	}
	for _, token := range rest {
		if token == "--" {
			break
		}
		word, value, hasValue := token, "", false
		if strings.HasPrefix(token, "-") {
			word, value, hasValue = strings.Cut(token, "=")
		}
		lower := strings.ToLower(word)
		option, known := options[lower]
		if !known {
			if i := strings.IndexByte(lower, ':'); i > 0 {
				if option, known = options[lower[:i+1]]; known {
					option = canOption{}
				}
			}
		}
		isFlag := strings.HasPrefix(word, "-")
		if pending != nil && !isFlag {
			wrongValue(pending, pendingName, token)
			pending = nil
			continue
		}
		pending = nil
		if !known && isFlag {
			if isCommandHelpFlag(lower) || canContainsFold(canGlobalFlags, lower) {
				res.Asked = append(res.Asked, word)
				pending = &canOption{}
				if lower == "--no-ui" || lower == "--pause" || isCommandHelpFlag(lower) {
					pending = nil
				}
				continue
			}
		}
		if !known {
			if !isFlag && (canContainsFold(positional, word) || canLooksLikeValue(word)) {
				continue
			}
			res.Asked = append(res.Asked, word)
			res.Missing = append(res.Missing, canMissing{Word: word, Nearest: canNearest(lower, canKeys(options))})
			continue
		}
		res.Asked = append(res.Asked, word)
		if hasValue {
			wrongValue(&option, word, value)
		} else if option.takesValue {
			o := option
			pending, pendingName = &o, word
		}
	}

	res.Supported = len(res.Missing) == 0
	res.Message = canMessage(res)
	return res
}

func canMessage(res canResult) string {
	if res.Supported {
		if len(res.Asked) == 0 {
			return fmt.Sprintf("yes - %s is a command of this FileDO", res.Command)
		}
		return fmt.Sprintf("yes - %s takes %s", res.Command, strings.Join(res.Asked, " "))
	}
	parts := make([]string, 0, len(res.Missing))
	for _, m := range res.Missing {
		switch {
		case len(m.Values) > 0:
			parts = append(parts, fmt.Sprintf("%s does not take %q (one of: %s)", res.Command, m.Word, strings.Join(m.Values, ", ")))
		case m.Nearest != "":
			parts = append(parts, fmt.Sprintf("%s has no %s (nearest: %s)", res.Command, m.Word, m.Nearest))
		default:
			parts = append(parts, fmt.Sprintf("%s has no %s and takes no options", res.Command, m.Word))
		}
	}
	return "no - " + strings.Join(parts, "; ")
}

func canUnknownCommand(cat *helpCatalog, args []string) canResult {
	n := 0
	for n < len(args) && !strings.HasPrefix(args[n], "-") {
		n++
	}
	word := strings.ToLower(strings.Join(args[:n], " "))
	res := canResult{Command: word, Asked: []string{}}
	var group, names []string
	for _, c := range cat.Commands {
		names = append(names, c.Name)
		if rest, ok := strings.CutPrefix(c.Name, word+" "); ok {
			group = append(group, rest)
		}
	}
	if len(group) > 0 {
		res.Missing = []canMissing{{Word: word, Values: group}}
		res.Message = fmt.Sprintf("no - %q needs a second word: %s", word, strings.Join(group, ", "))
		return res
	}
	// The first word alone is judged when the longer text names nothing close:
	// the words after it may be targets.
	first := strings.ToLower(args[0])
	if _, ok := cutNearest(word, names, 2); !ok {
		word = first
		res.Command = first
	}
	// A command's own name wins over an alias that is only as close.
	var aliases []string
	for _, c := range cat.Commands {
		aliases = append(aliases, c.Aliases...)
	}
	nearest := canNearest(word, names)
	if al := canNearest(word, aliases); al != "" && canDistance(word, strings.ToLower(al)) < canDistance(word, strings.ToLower(nearest)) {
		nearest = al
	}
	res.Missing = []canMissing{{Word: word, Nearest: nearest}}
	res.Message = fmt.Sprintf("no - FileDO has no command %q (nearest: %s)", word, nearest)
	return res
}

func canKeys(m map[string]canOption) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func cutNearest(word string, candidates []string, limit int) (string, bool) {
	best := canNearest(word, candidates)
	return best, best != "" && canDistance(strings.TrimLeft(word, "-"), strings.TrimLeft(strings.ToLower(best), "-")) <= limit
}

// canNearest picks the closest candidate: fewest edits, then the longest common
// beginning, then the first given. Leading dashes do not count.
func canNearest(word string, candidates []string) string {
	bare := strings.TrimLeft(strings.ToLower(word), "-")
	best, bestDistance, bestPrefix := "", 0, 0
	for _, c := range candidates {
		if strings.Contains(c, "{") {
			continue
		}
		other := strings.TrimLeft(strings.ToLower(c), "-")
		d := canDistance(bare, other)
		p := 0
		for p < len(bare) && p < len(other) && bare[p] == other[p] {
			p++
		}
		if best == "" || d < bestDistance || (d == bestDistance && p > bestPrefix) {
			best, bestDistance, bestPrefix = c, d, p
		}
	}
	return best
}

// canDistance is the Damerau-Levenshtein distance (adjacent swaps count once).
func canDistance(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	prev2 := make([]int, len(rb)+1)
	prev := make([]int, len(rb)+1)
	cur := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
			if i > 1 && j > 1 && ra[i-1] == rb[j-2] && ra[i-2] == rb[j-1] {
				cur[j] = min(cur[j], prev2[j-2]+1)
			}
		}
		prev2, prev, cur = prev, cur, prev2
	}
	return prev[len(rb)]
}

// canShortHelp is the line of use of one command and its options.
func canShortHelp(cat *helpCatalog, cmd *helpCommand) (string, []string) {
	var options []string
	add := func(spelling, kind string, values []string) {
		switch {
		case len(values) > 0:
			spelling += " <" + strings.Join(values, "|") + ">"
		case kind != "bool" && kind != "" && !strings.ContainsAny(spelling, "<:"):
			spelling += " <" + kind + ">"
		}
		options = append(options, spelling)
	}
	for _, p := range cmd.Parameters {
		if p.Position == "positional" {
			continue
		}
		add(p.Spelling, p.Kind, p.Values)
	}
	for _, ref := range cmd.SharedOptionRefs {
		if so := cat.sharedByID[ref]; so != nil {
			add(so.Spelling, so.Kind, so.Values)
		}
	}
	return cmd.Synopsis, options
}

// canMain answers `filedo can` and returns its exit code. args are the words
// after `can`; --json asks for the answer as one line of JSON and is also one of
// the options asked about.
func canMain(args []string, jsonOut bool) int {
	reply := func(status string, code int, reason, message string, data map[string]interface{}) int {
		return printAppCmdResponse(appCmdResponse{SchemaVersion: appCmdSchemaVersion, RequestID: newRequestID(), Command: canWord,
			Status: status, Verdict: appCmdVerdict(status, code), ExitCode: code, Reason: reason, Message: message, Data: data}, jsonOut)
	}
	cat, err := loadHelpCatalog()
	if err != nil {
		return reply("failed", 2, "timeout", "The command list built into filedo.exe could not be read.", nil)
	}

	// A --json before the command only picks the form of the answer.
	for len(args) > 0 && strings.EqualFold(args[0], "--json") {
		args = args[1:]
	}

	words := make([]string, 0, len(args))
	help := false
	for _, a := range args {
		if isCommandHelpFlag(a) {
			help = true
			continue
		}
		words = append(words, a)
	}
	if help {
		// The help flag asks about the command itself; --json only picks the form.
		kept := words[:0]
		for _, a := range words {
			if !strings.EqualFold(a, "--json") {
				kept = append(kept, a)
			}
		}
		words = kept
		if len(words) == 0 {
			text, _ := renderHelpForQuery([]string{canWord})
			fmt.Fprintln(appCmdOut, text)
			return 0
		}
	}
	if len(words) == 0 || strings.HasPrefix(words[0], "-") {
		return reply("refused", 10, "bad-argument", "can needs a command: filedo can <command> [options]", nil)
	}

	if help {
		words = canSkipTarget(cat, words)
		cmd, _ := canCommandWords(cat, words)
		if cmd == nil {
			res := canUnknownCommand(cat, words)
			return canPrintNo(res, jsonOut, nil)
		}
		usage, options := canShortHelp(cat, cmd)
		if jsonOut {
			return reply("done", 0, "", usage, map[string]interface{}{"command": cmd.Name, "usage": usage, "options": options})
		}
		canPrintShortHelp(appCmdOut, usage, options)
		return 0
	}

	res := canAsk(cat, words)
	newer := newerFiledoCopy()
	if newer != nil {
		res.Message += fmt.Sprintf("; a newer FileDO %s is at %s", newer.Version, newer.Path)
	}
	if !res.Supported {
		return canPrintNo(res, jsonOut, newer)
	}
	if jsonOut {
		return reply("done", 0, "", res.Message, canData(res, newer))
	}
	fmt.Fprintln(appCmdOut, res.Message)
	return 0
}

func canData(res canResult, newer *filedoCopy) map[string]interface{} {
	data := map[string]interface{}{"supported": res.Supported, "command": res.Command, "asked": res.Asked, "missing": res.Missing}
	if newer != nil {
		data["newerCopy"] = map[string]interface{}{"path": newer.Path, "version": newer.Version}
	}
	return data
}

// canPrintNo prints a "no". It is an answer, not a refusal, so it goes to
// standard output like a "yes".
func canPrintNo(res canResult, jsonOut bool, newer *filedoCopy) int {
	if !jsonOut {
		fmt.Fprintln(appCmdOut, res.Message)
		return 1
	}
	return printAppCmdResponse(appCmdResponse{SchemaVersion: appCmdSchemaVersion, RequestID: newRequestID(), Command: canWord,
		Status: "failed", Verdict: appCmdVerdict("failed", 1), ExitCode: 1, Reason: reasonNoOption, Message: res.Message, Data: canData(res, newer)}, true)
}

func canPrintShortHelp(w io.Writer, usage string, options []string) {
	fmt.Fprintln(w, usage)
	for _, o := range options {
		fmt.Fprintln(w, "  "+o)
	}
}

// leadingSharedOpts holds the shared switches recognised ahead of `can`,
// `copies` and `mcp` (and after `mcp` when bare).
type leadingSharedOpts struct {
	noHistory   bool
	quiet       bool
	jsonSeen    bool
	jsonEnabled bool
	jsonBad     string
	eventsSeen  bool
	eventsPath  string
}

func scanLeadingSharedOptions(args []string) (leadingSharedOpts, []string) {
	var opts leadingSharedOpts
	i := 0
	for i < len(args) {
		a := args[i]
		if a == "--" {
			break
		}
		lower := strings.ToLower(a)
		switch {
		case isNoHistSwitch(a):
			opts.noHistory = true
		case lower == quietFlag:
			opts.quiet = true
		case lower == "--events":
			if i+1 >= len(args) {
				return opts, args[i:]
			}
			opts.eventsSeen = true
			opts.eventsPath = args[i+1]
			i++
		case strings.HasPrefix(lower, "--events="):
			opts.eventsSeen = true
			opts.eventsPath = a[len("--events="):]
		default:
			if isFlag, enabled, invalid, badVal := parseOptionalJSONFlag(a); isFlag {
				opts.jsonSeen = true
				opts.jsonEnabled = enabled
				if invalid && opts.jsonBad == "" {
					opts.jsonBad = badVal
				}
			} else {
				return opts, args[i:]
			}
		}
		i++
	}
	return opts, args[i:]
}

func mergeLeadingSharedOpts(a, b leadingSharedOpts) leadingSharedOpts {
	out := a
	if b.noHistory {
		out.noHistory = true
	}
	if b.quiet {
		out.quiet = true
	}
	if b.jsonSeen {
		out.jsonSeen = true
		out.jsonEnabled = b.jsonEnabled
	}
	if out.jsonBad == "" && b.jsonBad != "" {
		out.jsonBad = b.jsonBad
	}
	if b.eventsSeen {
		out.eventsSeen = true
		out.eventsPath = b.eventsPath
	}
	return out
}

// probeVerbMain runs `can` or `copies` when the command line asks for one of
// them, before anything else loads. Leading shared options are accepted when
// they apply and refused clearly when they do not.
func probeVerbMain(args []string) (int, bool) {
	opts, rest := scanLeadingSharedOptions(args)
	if len(rest) == 0 || !isProbeWord(rest[0]) {
		return 0, false
	}
	cmdWord := strings.ToLower(rest[0])
	tail := rest[1:]
	jsonOut := opts.jsonEnabled
	if cmdWord == canWord {
		if wantsJSON(tail) {
			jsonOut = true
		}
	} else {
		for _, a := range tail {
			if a == "--" {
				break
			}
			if isFlag, enabled, invalid, badVal := parseOptionalJSONFlag(a); isFlag {
				jsonOut = enabled
				if invalid && opts.jsonBad == "" {
					opts.jsonBad = badVal
				}
			}
		}
	}
	if opts.jsonBad != "" {
		return printAppCmdResponse(appCmdResponse{
			SchemaVersion: appCmdSchemaVersion,
			RequestID:     newRequestID(),
			Command:       cmdWord,
			Status:        "refused",
			Verdict:       appCmdVerdict("refused", 10),
			ExitCode:      10,
			Reason:        reasonBadArgument,
			Message:       fmt.Sprintf("--json takes true or false, not %q", opts.jsonBad),
		}, true), true
	}
	if opts.eventsSeen {
		return printAppCmdResponse(appCmdResponse{
			SchemaVersion: appCmdSchemaVersion,
			RequestID:     newRequestID(),
			Command:       cmdWord,
			Status:        "refused",
			Verdict:       appCmdVerdict("refused", 10),
			ExitCode:      10,
			Reason:        reasonBadArgument,
			Message:       fmt.Sprintf("%s does not write an event stream; remove --events", cmdWord),
		}, jsonOut), true
	}
	if cmdWord == canWord {
		return canMain(tail, jsonOut), true
	}
	return copiesMain(tail, jsonOut), true
}

// isProbeWord reports whether a first word is `can` or `copies`. A folder of
// that name is reached as `.\can`.
func isProbeWord(word string) bool {
	return strings.EqualFold(word, canWord) || strings.EqualFold(word, copiesWord)
}
