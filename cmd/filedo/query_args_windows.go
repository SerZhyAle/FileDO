package main

import (
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"filedo/cmdmask"

	"golang.org/x/sys/windows"
)

// The one convention of the Windows state queries (FILEDO-0959):
//   - --match <text> is a part of a name, in any letter case;
//   - nothing found is exit 0 with an empty list, "could not look" is an error
//     class (11 not there, 12 needs more rights), never an empty list;
//   - a value that looks like a secret is masked unless --reveal is given.

const queryMasked = "***"

// queryMissingHints replaces the hint about a file path where nothing on a disk
// was looked for.
var queryMissingHints = map[string]string{
	"undo":           `Run "filedo undo" to see the runs that can be undone.`,
	"query certificates": "Check the store name: My, Root, CA, TrustedPeople or TrustedPublisher.",
	"query registry": "Check the spelling, or query the parent key to see what it holds.",
	"query events":   "Use --log application, system or device, or a full log name as Event Viewer shows it.",
	"process stop":   `Run "filedo query processes --json" to see running processes.`,
}

// queryArgSet is what a query was asked for, after the option words are checked.
type queryArgSet struct {
	values map[string]string
	flags  map[string]bool
	rest   []string
}

func (a queryArgSet) match(fields ...string) bool {
	want := a.values["--match"]
	return want == "" || queryContains(want, fields...)
}

// queryContains reports whether any field holds want as a part, in any letter case.
func queryContains(want string, fields ...string) bool {
	want = strings.ToLower(want)
	return slices.ContainsFunc(fields, func(f string) bool {
		return strings.Contains(strings.ToLower(f), want)
	})
}

// parseQueryArgs reads "--name value", "--name=value", bare flags and at most
// maxRest other words. Each option is accepted once.
func parseQueryArgs(topic string, args, valueOpts, flagOpts []string, maxRest int) (queryArgSet, error) {
	set := queryArgSet{values: map[string]string{}, flags: map[string]bool{}}
	bad := func(format string, a ...any) (queryArgSet, error) {
		return queryArgSet{}, exitClassf(10, "query "+topic+": "+format+". Run filedo help query "+topic, a...)
	}
	endOpts := false
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if !endOpts && tok == "--" {
			endOpts = true
			continue
		}
		if endOpts || !strings.HasPrefix(tok, "-") {
			if strings.TrimSpace(tok) == "" || len(set.rest) == maxRest {
				return bad("unexpected argument %q", tok)
			}
			set.rest = append(set.rest, tok)
			continue
		}
		key, inline, hasEq := splitFlagToken(tok)
		_, seen := set.values[key]
		if seen || set.flags[key] {
			return bad("%s is given twice", key)
		}
		switch {
		case slices.Contains(valueOpts, key):
			v, err := consumeFlagValue(args, &i, key, inline, hasEq)
			if err != nil || strings.TrimSpace(v) == "" {
				return bad("%s needs a value", key)
			}
			set.values[key] = v
		case slices.Contains(flagOpts, key) && !hasEq:
			set.flags[key] = true
		default:
			return queryArgSet{}, exitClassf(10, "unknown option %q for query %s. Run filedo help query %s", tok, topic, topic)
		}
	}
	return set, nil
}

// oneOf returns the option's value in lower case, or def when it was not given.
func (a queryArgSet) oneOf(topic, opt, def string, allowed ...string) (string, error) {
	v, ok := a.values[opt]
	if !ok {
		return def, nil
	}
	v = strings.ToLower(strings.TrimSpace(v))
	if !slices.Contains(allowed, v) {
		return "", exitClassf(10, "query %s: %s takes %s, not %q", topic, opt, strings.Join(allowed, ", "), v)
	}
	return v, nil
}

func (a queryArgSet) limit(topic string, def, most int) (int, error) {
	v, ok := a.values["--limit"]
	if !ok {
		return def, nil
	}
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil || n < 1 || n > most {
		return 0, exitClassf(10, "query %s: --limit takes 1..%d, not %q", topic, most, v)
	}
	return n, nil
}

// querySecretName reports whether a variable or registry value name announces a
// password, a token or a key. The shared judge of command lines comes first; a
// "key" that stands as its own word (STRIPE_KEY, ProductKey) is added here.
func querySecretName(name string) bool {
	if cmdmask.SensitiveName(name) || strings.HasPrefix(strings.ToLower(name), "digitalproductid") {
		return true
	}
	return slices.ContainsFunc(queryNameWords(name), func(w string) bool {
		switch w {
		case "key", "keys", "pass", "pin", "pat", "cookie":
			return true
		}
		return false
	})
}

// queryNameWords splits SOME_NAME, some-name and SomeName into lower-case words.
func queryNameWords(name string) []string {
	var words []string
	var cur []rune
	flush := func() {
		if len(cur) > 0 {
			words = append(words, strings.ToLower(string(cur)))
			cur = nil
		}
	}
	runes := []rune(name)
	for i, r := range runes {
		if !unicode.IsLetter(r) {
			flush()
			continue
		}
		if unicode.IsUpper(r) && i > 0 && unicode.IsLower(runes[i-1]) {
			flush()
		}
		cur = append(cur, r)
	}
	flush()
	return words
}

// queryMaskText hides a whole value whose name announces a secret, and the secret
// part of any other value (a password in an address, a token by its shape).
func queryMaskText(name, value string, reveal bool) (shown string, masked bool) {
	if reveal || value == "" {
		return value, false
	}
	if querySecretName(name) {
		return queryMasked, true
	}
	shown = cmdmask.Mask(value)
	return shown, shown != value
}

func queryTime(t time.Time) string { return t.UTC().Format(time.RFC3339) }

func queryElevated() bool { return windows.GetCurrentProcessToken().IsElevated() }
