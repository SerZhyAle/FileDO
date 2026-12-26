package cmdmask

import (
	"regexp"
	"strings"
)

// word is one argument: [from,to) with its quotes, text without them.
type word struct {
	from, to int
	in       int // first byte of text
	text     string
}

func (c *scan) split(from, to int) []word {
	s := c.s
	var out []word
	for i := from; i < to; {
		if isSpace(s[i]) {
			i++
			continue
		}
		start := i
		var q byte
		for ; i < to && (q != 0 || !isSpace(s[i])); i++ {
			switch {
			case q == 0 && (s[i] == '"' || s[i] == '\'' && (i == start || s[i-1] == '=' || s[i-1] == ':')):
				q = s[i]
			case q == '"' && s[i] == '\\' && i+1 < to && s[i+1] == '"':
				i++
			case s[i] == q:
				q = 0
			}
		}
		w := word{from: start, to: i, in: start}
		end := i
		if f := s[start]; f == '"' || f == '\'' {
			w.in++
			if end-1 > start && s[end-1] == f {
				end--
			}
		}
		w.text = s[w.in:end]
		out = append(out, w)
	}
	return out
}

func program(text string) string {
	t := strings.ToLower(text)
	if i := strings.LastIndexAny(t, `\/`); i >= 0 {
		t = t[i+1:]
	}
	return strings.TrimSuffix(t, ".exe")
}

func (c *scan) whole(w word) { c.add(w.in, w.in+len(w.text)) }

var (
	optionRe   = regexp.MustCompile(`^(?:--?|/)[A-Za-z0-9_\-]+$`)
	shortRe    = regexp.MustCompile(`^-[A-Za-z]$`)
	shortPwFor = map[string]bool{"mysql": true, "mysqldump": true, "sshpass": true, "7z": true, "7za": true, "rar": true, "psexec": true, "psexec64": true}
)

// words applies the rules that read the line argument by argument, and reads a
// quoted argument with spaces in it as a line of its own (`cmd /c "..."`).
func (c *scan) words(from, to, depth int) {
	ws := c.split(from, to)
	var short, powershell, netUse, share bool
	for i := 0; i < len(ws); i++ {
		w := ws[i]
		lt := strings.ToLower(w.text)
		var next *word
		if i+1 < len(ws) {
			next = &ws[i+1]
		}
		switch p := program(w.text); {
		case shortPwFor[p]:
			short = true
		case p == "powershell" || p == "pwsh":
			powershell = true
		case (p == "net" || p == "net1") && next != nil && strings.EqualFold(next.text, "use"):
			netUse = true
		case p == "filedo":
			c.filedo(ws[i+1:])
		}
		if next != nil && optionRe.MatchString(w.text) && sensitive(w.text) &&
			!strings.HasPrefix(next.text, "--") && !shortRe.MatchString(next.text) {
			c.whole(*next)
		}
		if next != nil && len(w.text) > 1 && (w.text[0] == '-' || w.text[0] == '/') {
			name := strings.TrimLeft(lt, "-/")
			if name == "encodedcommand" || powershell && name != "" && (name == "ec" || strings.HasPrefix("encodedcommand", name)) {
				c.whole(*next)
			}
		}
		if short {
			for _, pre := range []string{"-p", "-hp"} {
				switch {
				case w.text == pre && next != nil:
					c.whole(*next)
				case strings.HasPrefix(w.text, pre) && len(w.text) > len(pre):
					c.value(w.in+len(pre), "")
				}
			}
		}
		if netUse {
			switch {
			case strings.HasPrefix(w.text, `\\`):
				share = true
			case share && !strings.HasPrefix(w.text, "/"):
				c.whole(w)
			}
		}
		if depth < 2 && w.in > w.from && strings.ContainsAny(w.text, " \t") {
			c.words(w.in, w.in+len(w.text), depth+1)
		}
	}
}

func set(words string) map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(words) {
		m[w] = true
	}
	return m
}

// FileDO's own words, as redactCredentialArgs of cmd/filedo knows them: the verbs
// after which a bare word can be a password, and the words that never are one.
var (
	filedoVerbs = set("secure sec unsecure uns unsec reveal rev fdsec fds vd vdisk backup -backup restore -restore " +
		"archive pack chain mount mnt attach new create export ext grow resize run")
	filedoKeeps = set("info verify list extract register unregister del delete wipe rename ren here suite2 start " +
		"-rw rw -keep keep y force to level gen keep-days stem keep-zip keep-monthly root skip-links suffix " +
		"into-existing nohist no_history")
)

// filedo hides, after a verb that takes a credential, every word that is not an
// option, a known word, a path right after the verb or a destination. It also
// hides what `query past --text` looks for: the search is a process of its own,
// so its line would put the value into the very history it searches.
func (c *scan) filedo(ws []word) {
	verbAt := -1
	var query, past bool
	for i, w := range ws {
		lt := strings.ToLower(w.text)
		// Before the end of the command is looked for: a value may begin with `>`.
		if past && strings.EqualFold(ws[i-1].text, "--text") {
			c.whole(w)
			continue
		}
		if past && strings.HasPrefix(lt, "--text=") {
			c.value(w.in+len("--text="), "")
			continue
		}
		past = past || query && lt == "past"
		query = query || lt == "query"
		// In quotes it is an argument, not the end of the command.
		if w.in == w.from && (lt == "&" || lt == "&&" || lt == "|" || lt == "||" || strings.HasPrefix(lt, ">")) {
			return
		}
		if verbAt < 0 {
			if filedoVerbs[lt] {
				verbAt = i
			}
			continue
		}
		prev := strings.ToLower(ws[i-1].text)
		key, _, hasEq := strings.Cut(lt, "=")
		switch {
		case prev == "--entry" || prev == "--step" || prev == "-step":
			c.whole(w)
		case hasEq && (key == "--entry" || key == "--step" || key == "-step"):
			c.value(w.in+len(key)+1, "")
		case strings.HasPrefix(lt, "-"), filedoVerbs[lt], filedoKeeps[lt]:
		case strings.HasPrefix(w.text, "pf:"), strings.HasPrefix(w.text, "pe:"), strings.HasPrefix(w.text, "k:"), strings.HasPrefix(w.text, "p:"):
			// a name or a path; p:<password> is hidden by its own rule
		case prev == "to" || prev == "--to" || prev == "stem" || prev == "--stem":
		case (prev == "level" || prev == "gen" || prev == "keep-days") && strings.Trim(lt, "0123456789") == "":
		case (filedoVerbs[prev] || prev == "info" || prev == "verify" || prev == "list" || prev == "extract") && strings.ContainsAny(lt, `\/`):
		default:
			c.whole(w)
		}
	}
}
