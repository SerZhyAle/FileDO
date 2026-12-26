// Package cmdmask removes passwords, tokens and keys from the command line of any
// program before the line is kept anywhere (design of FILEDO-0984, section 4).
// The value goes, the name stays. It leans to hiding: a word too many is cheap,
// a password in a file is not.
//
// A short option such as `-p value` cannot be told from another program's `-p`,
// so it is masked only for the programs that use it for a password.
package cmdmask

import (
	"regexp"
	"sort"
	"strings"
	"sync"
)

// mark replaces every hidden value.
const mark = "***"

// Mask returns line with every recognised secret replaced by ***.
func Mask(line string) string {
	// Repeated until nothing moves, so that masking twice equals masking once.
	// The bound only matters for a line that no rule set would settle on.
	for i := 0; i < 8; i++ {
		next := maskOnce(line)
		if next == line {
			break
		}
		line = next
	}
	return line
}

type span struct{ from, to int }

type scan struct {
	s     string
	quote []byte // the quote that encloses byte i, 0 outside quotes
	open  bool   // a quote was never closed: the line is cut
	spans []span
}

func newScan(s string) *scan {
	c := &scan{s: s, quote: make([]byte, len(s))}
	var q byte
	for i := 0; i < len(s); i++ {
		b := s[i]
		if q == 0 {
			// An apostrophe inside a word does not open a quote.
			if b == '"' || b == '\'' && (i == 0 || strings.IndexByte(" \t\r\n=:(", s[i-1]) >= 0) {
				q = b
			}
			continue
		}
		c.quote[i] = q
		if q == '"' && b == '\\' && i+1 < len(s) && s[i+1] == '"' {
			i++
			c.quote[i] = q
			continue
		}
		if b == q {
			c.quote[i] = 0
			q = 0
		}
	}
	c.open = q != 0
	return c
}

func (c *scan) add(from, to int) {
	if from < to {
		c.spans = append(c.spans, span{from, to})
	}
}

// value masks what starts at pos: the inside of a quoted string, the rest of the
// enclosing quote, or one word. stops are the characters that also end it.
func (c *scan) value(pos int, stops string) {
	s := c.s
	if pos >= len(s) {
		return
	}
	if q := s[pos]; (q == '"' || q == '\'') && c.quote[pos] == 0 {
		end := pos + 1
		for end < len(s) && s[end] != q {
			if q == '"' && s[end] == '\\' && end+1 < len(s) {
				end++
			}
			end++
		}
		c.add(pos+1, min(end, len(s)))
		// `"ab"cd` is one word for the program that receives it.
		if end+1 < len(s) && !isSpace(s[end+1]) && strings.IndexByte(stops, s[end+1]) < 0 {
			c.value(end+1, stops)
		}
		return
	}
	if q := c.quote[pos]; q != 0 {
		end := pos
		for end < len(s) && c.quote[end] == q && strings.IndexByte(stops, s[end]) < 0 {
			end++
		}
		c.add(pos, end)
		return
	}
	end := pos
	for end < len(s) && !isSpace(s[end]) && strings.IndexByte(stops, s[end]) < 0 {
		if q := s[end]; q == '"' || q == '\'' {
			end++
			for end < len(s) && s[end] != q {
				end++
			}
		}
		end++
	}
	c.add(pos, min(end, len(s)))
}

func isSpace(b byte) bool { return b == ' ' || b == '\t' || b == '\r' || b == '\n' }

var nameParts = []string{
	"password", "passwd", "pwd", "passphrase", "token", "secret", "apikey",
	"api-key", "api_key", "credential", "auth", "private-key", "access-key",
}

// SensitiveName reports whether the name of a variable, an option or a stored value
// announces a secret: the judge Mask itself uses.
func SensitiveName(name string) bool { return sensitive(name) }

// sensitive reports whether an argument or variable name announces a secret.
func sensitive(name string) bool {
	n := strings.ToLower(strings.TrimLeft(name, "-/$"))
	n = strings.TrimPrefix(n, "env:")
	switch n {
	case "pass", "key", "pw":
		return true
	}
	// Ordinary words that hold one of the parts.
	if strings.HasSuffix(n, "-stdin") || strings.Contains(n, "tokeniz") {
		return false
	}
	if !strings.Contains(n, "authoriz") && !strings.Contains(n, "authoris") {
		n = strings.ReplaceAll(n, "author", "")
	}
	for _, p := range nameParts {
		if strings.Contains(n, p) {
			return true
		}
	}
	return false
}

var (
	assignRe   = onFirstUse(`[A-Za-z0-9_.\-]+=`)
	varRe      = onFirstUse(`\$(?:[Ee][Nn][Vv]:)?([A-Za-z0-9_]+)\s*=\s*`)
	colonRe    = onFirstUse(`(?:^|[\s"'])(?:--?|/)([A-Za-z0-9_\-]+):`)
	authRe     = onFirstUse(`(?i)authorization\s*:\s*`)
	schemeRe   = onFirstUse(`^(?i:bearer|basic|token|apikey)\s+`)
	bearerRe   = onFirstUse(`(?i)\b(bearer|basic)\s+([A-Za-z0-9+/=._~\-]+)`)
	addressRe  = onFirstUse(`://[^/\s"':@]*:([^/\s"']*)@`)
	shapeRe    = onFirstUse(`(?:^|[^A-Za-z0-9])((?:ghp_|gho_|github_pat_|sk-|xox[a-z]-|AKIA|AIza)[A-Za-z0-9_\-]{8,}|eyJ[A-Za-z0-9_\-]*\.[A-Za-z0-9_\-]+\.[A-Za-z0-9_\-]*)`)
	pemRe      = onFirstUse(`-----BEGIN [A-Z0-9 ]*(?:-----|$)`)
	filedoPwRe = onFirstUse(`(?:^|[\s"'=])p:`)
)

// patterns applies the rules that need no knowledge of words.
func (c *scan) patterns() {
	s := c.s
	for _, m := range assignRe().FindAllStringIndex(s, -1) {
		if !sensitive(s[m[0] : m[1]-1]) {
			continue
		}
		stops := ""
		before := strings.TrimRight(s[:m[0]], `"'`)
		switch {
		case strings.HasSuffix(before, "?") || strings.HasSuffix(before, "&"):
			stops = "&#"
		case c.quote[m[0]] != 0:
			stops = ";"
		case strings.HasSuffix(strings.ToLower(before), "set "):
			// cmd takes the whole rest of the command as the value.
			end := m[1]
			for end < len(s) && s[end] != '&' && s[end] != '|' {
				end++
			}
			c.add(m[1], len(strings.TrimRight(s[:end], " ")))
		}
		c.value(m[1], stops)
	}
	for _, m := range varRe().FindAllStringSubmatchIndex(s, -1) {
		if sensitive(s[m[2]:m[3]]) {
			c.value(m[1], ";")
		}
	}
	for _, m := range colonRe().FindAllStringSubmatchIndex(s, -1) {
		if sensitive(s[m[2]:m[3]]) {
			c.value(m[1], "")
		}
	}
	for _, m := range authRe().FindAllStringIndex(s, -1) {
		pos := m[1]
		if pos >= len(s) {
			continue
		}
		if c.quote[pos] == 0 {
			if w := schemeRe().FindString(s[pos:]); w != "" {
				pos += len(w)
			}
		}
		c.value(pos, "")
	}
	for _, m := range bearerRe().FindAllStringSubmatchIndex(s, -1) {
		v := s[m[4]:m[5]]
		// "Basic" is also an ordinary word; its value is base64.
		if strings.EqualFold(s[m[2]:m[3]], "basic") &&
			(len(v) < 8 || !strings.ContainsAny(v, "0123456789+=") && v[1:] == strings.ToLower(v[1:])) {
			continue
		}
		c.add(m[4], m[5])
	}
	for _, m := range addressRe().FindAllStringSubmatchIndex(s, -1) {
		c.add(m[2], m[3])
	}
	for _, m := range shapeRe().FindAllStringSubmatchIndex(s, -1) {
		c.add(m[2], m[3])
	}
	if m := pemRe().FindStringIndex(s); m != nil {
		c.add(m[0], len(s))
	}
	for _, m := range filedoPwRe().FindAllStringIndex(s, -1) {
		// `p:\dir` is a path on drive P:.
		if m[1] < len(s) && s[m[1]] != '\\' && s[m[1]] != '/' {
			c.value(m[1], "")
		}
	}
}

func maskOnce(line string) string {
	c := newScan(line)
	c.patterns()
	c.words(0, len(line), 0)
	if len(c.spans) == 0 {
		return line
	}
	sort.Slice(c.spans, func(i, j int) bool { return c.spans[i].from < c.spans[j].from })
	// In a cut line nothing after the first secret can be trusted to end.
	if c.open {
		c.spans = []span{{c.spans[0].from, len(line)}}
	}
	var out strings.Builder
	done := 0
	for i := 0; i < len(c.spans); {
		from, to := c.spans[i].from, c.spans[i].to
		for i++; i < len(c.spans) && c.spans[i].from <= to; i++ {
			to = max(to, c.spans[i].to)
		}
		out.WriteString(line[done:from])
		out.WriteString(mark)
		done = to
	}
	out.WriteString(line[done:])
	return out.String()
}

// onFirstUse compiles a pattern when it is first needed: most calls of a program
// that links this package mask nothing, and compiling all of them at the start
// costs about 0.5 ms (FILEDO-1182).
func onFirstUse(pattern string) func() *regexp.Regexp {
	return sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(pattern) })
}
