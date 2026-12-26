package diskvolume

import (
	"testing"

	"filedo/diskindex"

	"golang.org/x/sys/windows"
)

func TestDropStaleReparse(t *testing.T) {
	const (
		dir  = windows.FILE_ATTRIBUTE_DIRECTORY
		link = windows.FILE_ATTRIBUTE_REPARSE_POINT
	)
	entries := []diskindex.Entry{
		{Name: "stale", ID: diskindex.ID{1}, Attributes: dir | link, ReparseTag: 0x12345678},
		{Name: "junction", ID: diskindex.ID{2}, Attributes: dir | link, ReparseTag: 0xA0000003},
		{Name: "unopened", ID: diskindex.ID{3}, Attributes: dir | link, ReparseTag: 0x12345678},
		{Name: "cloud", ID: diskindex.ID{4}, Attributes: dir | link, ReparseTag: 0x9000001A},
		{Name: "layer folder", ID: diskindex.ID{5}, Attributes: dir | link, ReparseTag: 0x90001018},
		{Name: "layer file", ID: diskindex.ID{6}, Attributes: link, ReparseTag: 0x80000018},
	}
	dropStaleReparse(entries, func(id diskindex.ID) (uint32, bool) {
		switch id {
		case diskindex.ID{1}:
			return dir, true
		case diskindex.ID{2}:
			return dir | link, true
		case diskindex.ID{4}:
			t.Error("a data tag must not be asked about")
		case diskindex.ID{5}, diskindex.ID{6}:
			t.Error("an item of a container layer must not be opened (FILEDO-1187)")
		}
		return 0, false
	})
	for i, want := range []uint32{dir, dir | link, dir | link, dir | link, dir, 0} {
		if got := entries[i].Attributes; got != want {
			t.Errorf("%s: attributes %#x, want %#x", entries[i].Name, got, want)
		}
	}
}
