//go:build windows

package main

// FILEDO-1706: find-text, text-info and hash walks read an online-only file by
// default and count it; --skip-online-only never opens it, lists it and ends
// the run incomplete. FILE_ATTRIBUTE_OFFLINE stands for the placeholder.

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestOnlineOnlyWalks(t *testing.T) {
	dir := t.TempDir()
	plain := filepath.Join(dir, "plain.txt")
	cloud := filepath.Join(dir, "cloud.txt")
	for _, p := range []string{plain, cloud} {
		if err := os.WriteFile(p, []byte("needle\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	list := filepath.Join(t.TempDir(), "list.sha256")

	var mu sync.Mutex
	opened := 0
	savedOpen, savedRun := inspectOpen, currentRun
	t.Cleanup(func() { inspectOpen, currentRun = savedOpen, savedRun })
	inspectOpen = func(p string) (*os.File, error) {
		if strings.EqualFold(filepath.Base(p), "cloud.txt") {
			mu.Lock()
			opened++
			mu.Unlock()
		}
		return savedOpen(p)
	}
	run := func(f func() error) (map[string]interface{}, int, error) {
		opened = 0
		currentRun = &runOutcome{numbers: make(map[string]interface{})}
		err := f()
		return currentRun.numbers, opened, err
	}
	hash := func(args ...string) func() error {
		return func() error {
			o, err := parseHashArgs(args)
			if err != nil {
				return err
			}
			return runHash(o, &HistoryLogger{})
		}
	}
	find := func(args ...string) func() error {
		return func() error {
			o, err := parseFindTextArgs(args, inspectNow())
			if err != nil {
				return err
			}
			return runFindText(o, &HistoryLogger{})
		}
	}
	textInfo := func(args ...string) func() error {
		return func() error {
			o, err := parseTextInfoArgs(args)
			if err != nil {
				return err
			}
			return runTextInfo(o, &HistoryLogger{})
		}
	}
	if _, _, err := run(hash(dir, "--write", list)); err != nil {
		t.Fatal(err)
	}
	markOffline(t, cloud)

	cases := []struct {
		name string
		args []string
		f    func(...string) func() error
	}{
		{"find-text", []string{dir, "--pattern", "needle"}, find},
		{"text-info", []string{dir}, textInfo},
		{"hash", []string{dir}, hash},
		{"hash --check", []string{dir, "--check", list}, hash},
	}
	for _, c := range cases {
		n, opens, err := run(c.f(c.args...))
		if err != nil || opens == 0 || n["onlineOnlyRead"] != int64(1) || n["onlineOnlyFiles"] != nil {
			t.Errorf("%s default: err=%v opens=%d numbers=%v", c.name, err, opens, n)
		}
		n, opens, err = run(c.f(append(c.args, "--skip-online-only")...))
		if err == nil || opens != 0 || n["onlineOnlyFiles"] != int64(1) || n["onlineOnlyRead"] != nil {
			t.Errorf("%s skip: err=%v opens=%d numbers=%v", c.name, err, opens, n)
		}
		found := false
		for _, it := range currentRun.items {
			found = found || (it.Reason == onlineOnlyReason && strings.HasSuffix(it.Path, "cloud.txt"))
		}
		if !found {
			t.Errorf("%s skip: no online-only item in %+v", c.name, currentRun.items)
		}
	}

	// A file named directly is read as before, with the switch too.
	for name, f := range map[string]func() error{
		"find-text": find(cloud, "--pattern", "needle", "--skip-online-only"),
		"text-info": textInfo(cloud, "--skip-online-only"),
		"hash":      hash(cloud, "--skip-online-only"),
	} {
		n, opens, err := run(f)
		if err != nil || opens == 0 || n["onlineOnlyFiles"] != nil {
			t.Errorf("%s direct: err=%v opens=%d numbers=%v", name, err, opens, n)
		}
	}
}
