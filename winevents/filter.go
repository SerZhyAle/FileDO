// Package winevents reads the Windows event logs for "filedo query events" and
// for the filedoserv service.
package winevents

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// MaxLimit is the largest number of entries one question returns.
const MaxLimit = 1000

// Event is one entry of a log.
type Event struct {
	Log       string    `json:"log"`
	RecordID  uint64    `json:"recordId"`
	Time      string    `json:"time"`
	Level     string    `json:"level"`
	Source    string    `json:"source"`
	ID        uint32    `json:"id"`
	PID       uint32    `json:"pid,omitempty"`
	Message   string    `json:"message"`
	Truncated bool      `json:"messageTruncated,omitempty"`
	At        time.Time `json:"-"`
}

// levelNumbers names the levels; 0 is what classic programs write for information.
var levelNumbers = map[string][]int{
	"critical": {1}, "error": {2}, "warning": {3}, "information": {4, 0}, "verbose": {5},
}

// Levels returns the numbers of a level word, in any letter case.
func Levels(word string) ([]int, bool) {
	n, ok := levelNumbers[strings.ToLower(strings.TrimSpace(word))]
	return n, ok
}

// Filter says which entries are asked for. It holds values only, never query
// text: Query writes the text itself.
type Filter struct {
	Source   string
	Levels   []string
	IDs      []uint16
	From, To time.Time
}

// Query is the filter in Windows' own language.
func (f Filter) Query() (string, error) {
	var conds []string
	if f.Source != "" {
		if strings.ContainsAny(f.Source, `'"`) {
			return "", errors.New("a source cannot hold a quote mark")
		}
		conds = append(conds, "Provider[@Name='"+f.Source+"']")
	}
	var levels []string
	for _, word := range f.Levels {
		numbers, ok := Levels(word)
		if !ok {
			return "", fmt.Errorf("no level %q", word)
		}
		for _, n := range numbers {
			levels = append(levels, fmt.Sprintf("Level=%d", n))
		}
	}
	var ids []string
	for _, n := range f.IDs {
		ids = append(ids, fmt.Sprintf("EventID=%d", n))
	}
	for _, any := range [][]string{levels, ids} {
		if len(any) > 0 {
			conds = append(conds, "("+strings.Join(any, " or ")+")")
		}
	}
	const stamp = "2006-01-02T15:04:05.000Z"
	conds = append(conds, fmt.Sprintf("TimeCreated[@SystemTime>='%s' and @SystemTime<='%s']", f.From.UTC().Format(stamp), f.To.UTC().Format(stamp)))
	return "*[System[" + strings.Join(conds, " and ") + "]]", nil
}

// refusedRow is one rule; each sets one of the four ways of matching.
type refusedRow struct{ exact, prefix, suffix, part string }

// The logs the service never gives, whatever the letter case.
var refusedChannels = []refusedRow{
	{exact: "Security"},
	{exact: "ForwardedEvents"},
	{prefix: "Microsoft-Windows-Security-"},
	{suffix: "/Security"},
	{suffix: "/Audit"},
	{part: "-Crypto-"},
	{part: "-CAPI2"},
	{part: "-LiveId"},
	{part: "-SAMLIB"},
}

func (r refusedRow) matches(lower string) bool {
	switch {
	case r.exact != "":
		return lower == strings.ToLower(r.exact)
	case r.prefix != "":
		return strings.HasPrefix(lower, strings.ToLower(r.prefix))
	case r.suffix != "":
		return strings.HasSuffix(lower, strings.ToLower(r.suffix))
	}
	return strings.Contains(lower, strings.ToLower(r.part))
}

// Refused reports whether the service gives no entry of this log.
func Refused(channel string) bool {
	lower := strings.ToLower(channel)
	for _, r := range refusedChannels {
		if r.matches(lower) {
			return true
		}
	}
	return false
}
