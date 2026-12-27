//go:build windows

package main

// FILEDO-1707: compare --by-hash and duplicates read an online-only file by
// default; --skip-online-only never opens it, gives no verdict on it and ends
// the run incomplete. FILE_ATTRIBUTE_OFFLINE stands for the placeholder.

import (
	"os"
	"path/filepath"
	"testing"

	"filedo/fileduplicates"
)

func TestOnlineOnlyPairs(t *testing.T) {
	write := func(p, s string) {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	exists := func(p string) bool { _, err := os.Stat(p); return err == nil }
	const body = "the same sixteen bytes and more\n"

	t.Run("compare", func(t *testing.T) {
		src, dst := t.TempDir(), t.TempDir()
		for _, dir := range []string{src, dst} {
			write(filepath.Join(dir, "plain.txt"), body)
			write(filepath.Join(dir, "cloud.txt"), body)
		}
		cloud := filepath.Join(src, "cloud.txt")
		markOffline(t, cloud)

		opened := 0
		saved, savedRun := compareHashFile, currentRun
		t.Cleanup(func() { compareHashFile, currentRun = saved, savedRun })
		compareHashFile = func(p string) ([]byte, error) {
			if filepath.Base(p) == "cloud.txt" {
				opened++
			}
			return saved(p)
		}
		run := func(extra ...string) (map[string]interface{}, error) {
			opened = 0
			currentRun = &runOutcome{numbers: make(map[string]interface{})}
			err := handleCompareCommand(src, dst, append([]string{"--by-hash", "--no-report"}, extra...)...)
			return currentRun.numbers, err
		}

		n, err := run()
		if err != nil || opened == 0 || n["sameFiles"] != int64(2) || n["onlineOnlyRead"] != int64(1) || n["onlineOnlyFiles"] != nil {
			t.Errorf("default: err=%v opened=%d numbers=%v", err, opened, n)
		}
		n, err = run("--skip-online-only", "del", "source", "--yes", "--permanent")
		if err == nil || opened != 0 || n["sameFiles"] != int64(1) || n["differentFiles"] != int64(0) || n["onlineOnlyFiles"] != int64(1) {
			t.Errorf("skip: err=%v opened=%d numbers=%v", err, opened, n)
		}
		if !exists(cloud) || exists(filepath.Join(src, "plain.txt")) {
			t.Error("skip: the pair not compared must stay and the compared one must be deleted")
		}
	})

	t.Run("duplicates", func(t *testing.T) {
		dir := t.TempDir()
		t.Setenv("FILEDO_STATE_DIR", t.TempDir())
		cloud := filepath.Join(dir, "cloud.txt")
		write(cloud, body)
		write(filepath.Join(dir, "a.txt"), body)
		write(filepath.Join(dir, "b.txt"), body)
		markOffline(t, cloud)

		run := func(words ...string) *fileduplicates.DuplicateResult {
			o := fileduplicates.ParseArguments(words)
			o.IsOnlineOnly = isOnlineOnly
			res, err := fileduplicates.FindDuplicates(dir, o)
			if err != nil {
				t.Fatal(err)
			}
			return res
		}
		res := run()
		if res.DuplicateFiles != 2 || res.OnlineOnlyRead != 1 || len(res.OnlineOnlySkipped) != 0 {
			t.Errorf("default: duplicates=%d read=%d skipped=%v", res.DuplicateFiles, res.OnlineOnlyRead, res.OnlineOnlySkipped)
		}
		res = run("--skip-online-only", "del", "-y", "--permanent")
		if res.DuplicateFiles != 1 || res.OnlineOnlyRead != 0 || len(res.OnlineOnlySkipped) != 1 {
			t.Errorf("skip: duplicates=%d read=%d skipped=%v", res.DuplicateFiles, res.OnlineOnlyRead, res.OnlineOnlySkipped)
		}
		for _, g := range res.OrderedGroups {
			for _, f := range g {
				if f.Path == cloud {
					t.Error("skip: a file that was not read is in a group")
				}
			}
		}
		if !exists(cloud) {
			t.Error("skip: a file that was not read was deleted")
		}
	})
}
