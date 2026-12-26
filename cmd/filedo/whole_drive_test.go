//go:build windows

package main

import (
	"slices"
	"testing"
)

// A bare drive letter is the whole drive, not the folder that is current on it.
func TestWholeDrives(t *testing.T) {
	for _, c := range []struct {
		verb     string
		in, want []string
	}{
		{"copy", []string{"x:", "T:", "--json"}, []string{`X:\`, `T:\`, "--json"}},
		{"check", []string{"X:"}, []string{`X:\`}},
		{"device", []string{"X:", "test"}, []string{`X:\`, "test"}},
		{"compare", []string{"X:sub", `X:\`, "x"}, []string{"X:sub", `X:\`, "x"}},
		{"vd", []string{"mount", "a.fdd", "as", "X:"}, []string{"mount", "a.fdd", "as", "X:"}},
		{"write-text", []string{"a.txt", "--text", "X:"}, []string{"a.txt", "--text", "X:"}},
	} {
		in := slices.Clone(c.in)
		if got := wholeDrives(c.verb, in); !slices.Equal(got, c.want) {
			t.Errorf("%s %q: %q, want %q", c.verb, c.in, got, c.want)
		}
		if !slices.Equal(in, c.in) {
			t.Errorf("%s: the caller's arguments were changed", c.verb)
		}
	}
}
