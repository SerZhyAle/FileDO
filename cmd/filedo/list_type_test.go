//go:build windows

package main

import (
	"testing"
	"time"
)

func TestParseListArgsEntryType(t *testing.T) {
	now := time.Now()
	cases := []struct {
		args []string
		want string
		bad  bool
	}{
		{[]string{`C:\x`}, "file", false},
		{[]string{`C:\x`, "--dirs"}, "dir", false},
		{[]string{`C:\x`, "--type", "dir"}, "dir", false},
		{[]string{`C:\x`, "--type=all"}, "all", false},
		{[]string{`C:\x`, "--type", "file"}, "file", false},
		{[]string{`C:\x`, "--type", "bogus"}, "", true},
	}
	for _, c := range cases {
		o, err := parseListArgs(c.args, now)
		if c.bad {
			if err == nil {
				t.Fatalf("%v: expected error", c.args)
			}
			continue
		}
		if err != nil || o.kind != c.want {
			t.Fatalf("%v: kind=%v err=%v, want %s", c.args, o, err, c.want)
		}
	}
}
