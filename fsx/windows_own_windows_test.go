//go:build windows

package fsx

import "testing"

func TestWindowsOwn(t *testing.T) {
	for _, c := range []struct {
		root, path string
		want       bool
	}{
		{`S:\`, `S:\System Volume Information`, true},
		{`S:\`, `S:\system volume information\x\y`, true},
		{`S:\`, `S:\$RECYCLE.BIN\S-1-5-18`, true},
		{`S:\`, `S:\pagefile.sys`, true},
		{`\\srv\share\`, `\\srv\share\$RECYCLE.BIN`, true},
		{`\\srv\share`, `\\srv\share\$RECYCLE.BIN`, true},
		{`S:\`, `S:\`, false},
		{`S:\`, `S:\data\System Volume Information`, false},
		{`S:\`, `S:\System Volume Information 2`, false},
		{`S:\data`, `S:\data\$RECYCLE.BIN`, false},
		{`S:\$RECYCLE.BIN`, `S:\$RECYCLE.BIN\S-1-5-18`, false},
		{`S:`, `S:pagefile.sys`, true},
		{`S:`, `S:\pagefile.sys`, true},
		{`S:`, `S:\data\pagefile.sys`, false},
	} {
		if got := WindowsOwn(c.root, c.path); got != c.want {
			t.Errorf("WindowsOwn(%q, %q) = %v, want %v", c.root, c.path, got, c.want)
		}
	}
}
