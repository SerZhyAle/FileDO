//go:build windows

package main

import (
	"context"
	"os"
	"strings"
	"testing"

	"filedo/fileholders"
	"filedo/servwire"

	"golang.org/x/sys/windows"
)

func TestHoldersPathRule(t *testing.T) {
	var touched []string
	found := 0
	facts := &holderFacts{
		driveType: func(root string) uint32 {
			if root == `R:\` {
				return windows.DRIVE_REMOTE
			}
			return windows.DRIVE_FIXED
		},
		attributes: func(path string) (uint32, error) {
			touched = append(touched, path)
			switch {
			case strings.HasSuffix(path, `junction`), strings.HasSuffix(path, `link.txt`):
				return windows.FILE_ATTRIBUTE_REPARSE_POINT, nil
			case strings.HasSuffix(path, `gone`):
				return 0, windows.ERROR_FILE_NOT_FOUND
			case strings.HasSuffix(path, `.txt`):
				return windows.FILE_ATTRIBUTE_NORMAL, nil
			}
			return windows.FILE_ATTRIBUTE_DIRECTORY, nil
		},
		find: func(string) ([]fileholders.Holder, []string, error) {
			found++
			return []fileholders.Holder{{PID: 7, Name: "held"}}, nil, nil
		},
	}
	v := &volumeSet{holderFacts: facts}
	for _, c := range []struct {
		path, refusal string
		touches       int
	}{
		{`\\server\share\a.txt`, servwire.RefusalNotAllowed, 0},
		{`\\.\PhysicalDrive0`, servwire.RefusalNotAllowed, 0},
		{`\\?\C:\a.txt`, servwire.RefusalNotAllowed, 0},
		{`C:a.txt`, servwire.RefusalNotAllowed, 0},
		{`C:\a.txt:stream`, servwire.RefusalNotAllowed, 0},
		{`C:\d\..\a.txt`, servwire.RefusalNotAllowed, 0},
		{`C:\d.\a.txt`, servwire.RefusalNotAllowed, 0},
		{`R:\a.txt`, servwire.RefusalNotAllowed, 0},
		{`C:\d\junction\a.txt`, servwire.RefusalNotAllowed, 2},
		{`C:\d\link.txt`, servwire.RefusalNotAllowed, 2},
		{`C:\d`, servwire.RefusalNotAllowed, 1},
		{`C:\d\gone`, servwire.RefusalNotFound, 2},
	} {
		touched = nil
		if a := v.holders(context.Background(), c.path); a.OK || a.Refusal != c.refusal || len(touched) != c.touches {
			t.Errorf("%s: %+v, touched %q", c.path, a, touched)
		}
	}
	if found != 0 {
		t.Fatal("a refused path was asked about")
	}
	if a := v.holders(context.Background(), `C:\d\a.txt`); !a.OK || len(a.Holders) != 1 || found != 1 {
		t.Fatalf("%+v", a)
	}
}

// Run by hand with administrator rights: the real facts of this computer, the
// file the Event Log service holds.
func TestHoldersLive(t *testing.T) {
	path := os.Getenv("FILEDO_HOLDERS_LIVE")
	if path == "" {
		t.Skip("set FILEDO_HOLDERS_LIVE to a file that refuses an ordinary caller")
	}
	a := (&volumeSet{}).holders(context.Background(), path)
	if !a.OK || len(a.Holders) == 0 {
		t.Fatalf("%+v", a)
	}
	for _, h := range a.Holders {
		t.Logf("%d %s service=%s", h.PID, h.Name, h.Service)
	}
}
