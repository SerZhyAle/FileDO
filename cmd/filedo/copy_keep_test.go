//go:build windows

package main

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

// FILEDO-1225: every engine keeps the named streams and the attributes.
func TestCopiesKeepStreamsAndAttributes(t *testing.T) {
	was := sameVolumePath
	defer func() { sameVolumePath = was }()
	for name, args := range map[string][]string{
		"copy":         {"copy", "src", "dst"},
		"replace":      {"copy", "src", "dst", "replace"},
		"list":         {"copy", "--items-from", "l.txt", "dst"},
		"list replace": {"copy", "--items-from", "l.txt", "dst", "replace"},
		"mirror":       {"mirror", "src", "dst", "--yes"},
		"move":         {"move", `src\a.txt`, `src\b.txt`, "dst", "--yes"},
	} {
		t.Run(name, func(t *testing.T) {
			wd := manyIsolate(t)
			t.Chdir(wd)
			sameVolumePath = func(a, b string) bool { return false }
			manyWrite(t, `src\a.txt`, "body")
			manyWrite(t, `src\b.txt`, "plain")
			manyWrite(t, "l.txt", "src\\a.txt\nsrc\\b.txt\n")
			for stream, text := range map[string]string{"Zone.Identifier": "[ZoneTransfer]\r\nZoneId=3\r\n", "note": "", "more": "x"} {
				if err := os.WriteFile(`src\a.txt:`+stream, []byte(text), 0o644); err != nil {
					t.Skip("no named streams here:", err)
				}
			}
			const attrs = windows.FILE_ATTRIBUTE_HIDDEN | windows.FILE_ATTRIBUTE_READONLY | windows.FILE_ATTRIBUTE_ARCHIVE
			if err := writeMetaAttrs(`src\a.txt`, attrs); err != nil {
				t.Fatal(err)
			}
			info, err := os.Stat(`src\a.txt`)
			if err != nil {
				t.Fatal(err)
			}
			if ans, code := manyDispatch(t, args...); code != 0 {
				t.Fatalf("exit %d: %+v", code, ans)
			}
			for stream, want := range map[string]string{"": "body", ":Zone.Identifier": "[ZoneTransfer]\r\nZoneId=3\r\n", ":note": "", ":more": "x"} {
				if got, err := os.ReadFile(`dst\a.txt` + stream); err != nil || string(got) != want {
					t.Errorf("stream %q: %q, %v", stream, got, err)
				}
			}
			p, _ := windows.UTF16PtrFromString(filepath.Join(wd, `dst\a.txt`))
			// A temp folder marked "not content indexed" hands that bit to every file made in it.
			if got, _ := windows.GetFileAttributes(p); got&^windows.FILE_ATTRIBUTE_NOT_CONTENT_INDEXED != attrs {
				t.Errorf("attributes %#x, want %#x", got, attrs)
			}
			if after, err := os.Stat(`dst\a.txt`); err != nil || !after.ModTime().Equal(info.ModTime()) {
				t.Errorf("time %v, want %v (%v)", after.ModTime(), info.ModTime(), err)
			}
			_ = os.Chmod(`dst\a.txt`, 0o666)
			_ = os.Chmod(`src\a.txt`, 0o666)
		})
	}
}
