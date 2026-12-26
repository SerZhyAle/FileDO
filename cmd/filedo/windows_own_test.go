//go:build windows

package main

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

type ownInfo struct {
	os.FileInfo
	dir bool
}

func (i ownInfo) IsDir() bool { return i.dir }

// What Windows keeps at a drive root is left out of a copy's walk, once in the
// answer; the same names deeper down, and every other error, stay the walk's.
func TestUserTreeLeavesOutWhatWindowsKeeps(t *testing.T) {
	saved := currentRun
	currentRun = &runOutcome{numbers: map[string]interface{}{}}
	t.Cleanup(func() { currentRun = saved })
	var seen []string
	fn := userTree(`S:\`, func(p string, _ os.FileInfo, err error) error { seen = append(seen, p); return err })
	denied := errors.New("access is denied")
	for _, c := range []struct {
		path string
		info os.FileInfo
		err  error
		want error
	}{
		{`S:\System Volume Information`, ownInfo{dir: true}, denied, filepath.SkipDir},
		{`S:\$RECYCLE.BIN`, ownInfo{dir: true}, nil, filepath.SkipDir},
		{`S:\pagefile.sys`, ownInfo{}, nil, nil},
		{`S:\hiberfil.sys`, nil, denied, filepath.SkipDir},
		{`S:\data\$RECYCLE.BIN`, ownInfo{dir: true}, nil, nil},
		{`S:\private`, ownInfo{dir: true}, denied, denied},
	} {
		if got := fn(c.path, c.info, c.err); got != c.want {
			t.Errorf("%s: %v, want %v", c.path, got, c.want)
		}
	}
	if want := []string{`S:\data\$RECYCLE.BIN`, `S:\private`}; !slices.Equal(seen, want) {
		t.Errorf("the copy saw %q, want %q", seen, want)
	}
	if len(currentRun.windowsOwn) != 4 || len(currentRun.items) != 4 {
		t.Errorf("answer names %q and %d items, want 4 each", currentRun.windowsOwn, len(currentRun.items))
	}
}

// The free space is known before the source file of a speed test is made.
func TestSpeedRefusesATooLargeFileAtOnce(t *testing.T) {
	work := t.TempDir()
	saved := diskSpaceQuery
	diskSpaceQuery = func(string) (uint64, uint64, error) { return 50 << 20, 100 << 20, nil }
	t.Cleanup(func() { diskSpaceQuery = saved })
	_, err := runSpeedTest("Folder", work, "100", false, true, nil)
	if err == nil {
		t.Fatal("a 100 MB test started with 50 MB free")
	}
	var ec *exitClassError
	if !errors.As(err, &ec) || ec.code != 13 {
		t.Errorf("want exit 13: %v", err)
	}
}
