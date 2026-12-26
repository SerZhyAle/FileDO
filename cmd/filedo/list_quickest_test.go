//go:build windows

package main

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"filedo/servwire"
)

// `list` takes the walk or the index, whichever is there first (FILEDO-1175).
func TestListTakesTheQuickerSource(t *testing.T) {
	savedStart, savedAsk, savedDir := listHeadStart, askIndexService, inspectReadDir
	t.Cleanup(func() { listHeadStart, askIndexService, inspectReadDir = savedStart, savedAsk, savedDir })
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "real.txt"), []byte("12345"), 0o644); err != nil {
		t.Fatal(err)
	}
	fromIndex := &servwire.Answer{OK: true, List: &servwire.List{MatchedCount: 7, Shown: []servwire.Entry{{Path: "indexed.txt"}}}}

	for _, c := range []struct {
		name      string
		headStart time.Duration
		slowWalk  bool
		index     func(context.Context) (*servwire.Answer, error)
		want      string
		askIndex  bool
	}{
		{"a quick walk never asks", time.Minute, false, nil, "real.txt", false},
		{"a slow walk loses to the index", time.Millisecond, true,
			func(context.Context) (*servwire.Answer, error) { return fromIndex, nil }, "indexed.txt", true},
		{"no index: the slow walk answers", time.Millisecond, true,
			func(context.Context) (*servwire.Answer, error) { return nil, servwire.ErrRefused }, "real.txt", true},
		{"a silent index is not waited for", time.Millisecond, true,
			func(ctx context.Context) (*servwire.Answer, error) { <-ctx.Done(); return nil, ctx.Err() }, "real.txt", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			listHeadStart = c.headStart
			asked, answered := make(chan struct{}, 1), make(chan struct{})
			reading, walked := make(chan struct{}), make(chan struct{})
			askIndexService = func(ctx context.Context, _ servwire.Request) (*servwire.Answer, error) {
				asked <- struct{}{}
				if c.want == "indexed.txt" {
					<-reading // a walk stopped before its first read would never end the wait for walked
				}
				return c.index(ctx)
			}
			inspectReadDir = func(dir string) ([]os.DirEntry, error) {
				close(reading)
				defer close(walked)
				if c.want == "indexed.txt" {
					<-answered
				} else if c.slowWalk {
					<-asked
					time.Sleep(20 * time.Millisecond)
				}
				return os.ReadDir(dir)
			}
			ctxStart := time.Now()
			res, err := gatherListQuickest(&listOpts{target: root, kind: "file", sortBy: "name"}, root)
			close(answered)
			if err != nil || len(res.shown) != 1 || res.shown[0].Path != c.want || (res.index != nil) != (c.want == "indexed.txt") {
				t.Fatalf("%+v, %v; want %s", res, err, c.want)
			}
			if d := time.Since(ctxStart); d > 5*time.Second {
				t.Errorf("took %v", d)
			}
			if !c.askIndex && len(asked) != 0 {
				t.Error("the index was asked although the walk was ready")
			}
			<-walked // the abandoned walk uses the seams until here
		})
	}
}

// Only the files the answer names are asked for their size: a folder of a
// thousand files with one match cost a thousand opened files.
func TestListAsksOnlyMatchingFiles(t *testing.T) {
	saved := inspectLstat
	t.Cleanup(func() { inspectLstat = saved })
	root := t.TempDir()
	for _, name := range []string{"a.txt", "b.txt", "c.txt", "wanted.log", "excluded.log"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("12345"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	var asked atomic.Int32
	inspectLstat = func(path string) (os.FileInfo, error) {
		asked.Add(1)
		return saved(path)
	}
	o := &listOpts{target: root, kind: "file", sortBy: "name", names: []string{"*.log"}}
	o.excludes = newCopyExcludeFilter()
	if err := o.excludes.addFile("--exclude-file", "excluded*"); err != nil {
		t.Fatal(err)
	}
	walk := &listWalk{}
	walk.exact.Store(true)
	res, err := walk.gather(o, root)
	if err != nil || len(res.shown) != 1 || res.shown[0].Path != "wanted.log" || res.shown[0].SizeBytes != 5 || res.scannedFiles != 4 || res.scannedFolders != 1 {
		t.Fatalf("%+v, %v", res, err)
	}
	if n := asked.Load(); n != 1 {
		t.Errorf("%d files were asked", n)
	}
}
