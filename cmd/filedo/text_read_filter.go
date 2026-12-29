//go:build windows

package main

import (
	"fmt"
	"strings"

	"github.com/dlclark/regexp2"
)

// Line shaping of read-text (FILEDO-1882): after the line range is cut,
// --include-line and --exclude-line filter the lines and --max-line-chars cuts
// each one that is left. --max-bytes then applies to what remains.

type readTextFilter struct {
	maxLineChars int // 0: lines are not cut
	include      []string
	exclude      []string
	regex        bool
	ignoreCase   bool
	includeRes   []*regexp2.Regexp // with regex
	excludeRes   []*regexp2.Regexp
}

func (f *readTextFilter) filtering() bool { return len(f.include) > 0 || len(f.exclude) > 0 }

// shaped says the answer's lines are not the file's lines as they are.
func (f *readTextFilter) shaped() bool { return f.filtering() || f.maxLineChars > 0 }

// prepare checks the filter options against the other ones and compiles the
// patterns.
func (f *readTextFilter) prepare(base64, keepEOL bool) error {
	if (f.regex || f.ignoreCase) && !f.filtering() {
		return exitClassf(10, "read-text: --regex and --ignore-case go only with --include-line or --exclude-line")
	}
	if f.shaped() && (base64 || keepEOL) {
		return exitClassf(10, "read-text: --include-line, --exclude-line and --max-line-chars cannot be combined with --base64 or --keep-eol")
	}
	compile := func(patterns []string) ([]*regexp2.Regexp, error) {
		var out []*regexp2.Regexp
		for _, p := range patterns {
			if p == "" {
				return nil, exitClassf(10, "read-text: a line filter pattern cannot be empty")
			}
			if !f.regex {
				continue
			}
			var extra regexp2.RegexOptions
			if f.ignoreCase {
				extra = regexp2.IgnoreCase
			}
			re, err := compileDotNetRegexWithOptions(p, extra)
			if err != nil {
				return nil, err
			}
			out = append(out, re)
		}
		return out, nil
	}
	var err error
	if f.includeRes, err = compile(f.include); err != nil {
		return err
	}
	f.excludeRes, err = compile(f.exclude)
	return err
}

// matchesAny says whether the line matches one of the patterns.
func (f *readTextFilter) matchesAny(line string, patterns []string, res []*regexp2.Regexp) (bool, error) {
	if f.regex {
		for _, re := range res {
			ok, err := re.MatchString(line)
			if err != nil {
				return false, exitClassf(10, "read-text: line filter regex failed: %v", err)
			}
			if ok {
				return true, nil
			}
		}
		return false, nil
	}
	if f.ignoreCase {
		line = strings.ToLower(line)
	}
	for _, p := range patterns {
		if f.ignoreCase {
			p = strings.ToLower(p)
		}
		if strings.Contains(line, p) {
			return true, nil
		}
	}
	return false, nil
}

// apply filters and cuts lines in place; filtered and cut count the lines
// dropped and shortened.
func (f *readTextFilter) apply(lines []string) (out []string, filtered, cut int, err error) {
	out = lines[:0]
	for _, line := range lines {
		if f.filtering() {
			keep := len(f.include) == 0
			if !keep {
				if keep, err = f.matchesAny(line, f.include, f.includeRes); err != nil {
					return nil, 0, 0, fmt.Errorf("--include-line: %w", err)
				}
			}
			if keep && len(f.exclude) > 0 {
				drop, derr := f.matchesAny(line, f.exclude, f.excludeRes)
				if derr != nil {
					return nil, 0, 0, fmt.Errorf("--exclude-line: %w", derr)
				}
				keep = !drop
			}
			if !keep {
				filtered++
				continue
			}
		}
		if f.maxLineChars > 0 && len(line) > f.maxLineChars {
			n := 0
			for i := range line {
				if n == f.maxLineChars {
					line = line[:i]
					cut++
					break
				}
				n++
			}
		}
		out = append(out, line)
	}
	return out, filtered, cut, nil
}
