//go:build windows

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// FILEDO-1361: delete removes a junction or symbolic link itself, undo makes the
// same link again, and the target is never touched.

func deleteLinkRoundTrip(t *testing.T, link string, extra ...string) {
	t.Helper()
	before, err := readLinkFacts(link)
	if err != nil || before == nil {
		t.Fatalf("no link to start with: %v", err)
	}
	_, raw, code := runJSONDispatch(t, append([]string{"delete", link, "--yes", "--json"}, extra...)...)
	if code != 0 || !strings.Contains(raw, `"links"`) {
		t.Fatalf("delete: code=%d raw=%s", code, raw)
	}
	if fileExists(link) {
		t.Fatal("delete left the link")
	}
	runs, _, _, err := listUndoRuns(1, true)
	if err != nil || len(runs) == 0 || runs[0].Operation != "delete" || runs[0].Storage != "in-place" {
		t.Fatalf("no in-place undo run: %+v %v", runs, err)
	}
	if _, raw, code := runJSONDispatch(t, "undo", strconv.FormatInt(runs[0].RunID, 10), "--json"); code != 0 {
		t.Fatalf("undo: code=%d raw=%s", code, raw)
	}
	after, err := readLinkFacts(link)
	if err != nil || after == nil {
		t.Fatalf("undo made no link: %v", err)
	}
	if after.Kind != before.Kind || after.Target != before.Target || after.IsDir != before.IsDir {
		t.Fatalf("not the same link: %q != %q", after.describe(), before.describe())
	}
}

func TestDeleteJunction(t *testing.T) {
	root, target := linkTestDirs(t)
	link := filepath.Join(root, "j")
	if err := createJunction(link, target); err != nil {
		t.Fatal(err)
	}
	if _, raw, code := runJSONDispatch(t, "delete", link, "--dry-run", "--json"); code != 0 || !strings.Contains(raw, `"links"`) || !fileExists(link) {
		t.Fatalf("dry run: code=%d raw=%s", code, raw)
	}
	t.Run("a link that is the TEMP folder stays", func(t *testing.T) {
		t.Setenv("TEMP", link)
		if _, raw, code := runJSONDispatch(t, "delete", link, "--permanent", "--yes", "--json"); code != 12 || !fileExists(link) {
			t.Fatalf("code=%d raw=%s", code, raw)
		}
	})
	deleteLinkRoundTrip(t, link+`\`)
	linkTargetIntact(t, target)

	if _, raw, code := runJSONDispatch(t, "delete", link, "--permanent", "--yes", "--json"); code != 0 || fileExists(link) {
		t.Fatalf("permanent: code=%d raw=%s", code, raw)
	}
	linkTargetIntact(t, target)
}

func TestDeleteJunctionTargetGoneByMask(t *testing.T) {
	root, target := linkTestDirs(t)
	dir := filepath.Join(root, "links")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "j")
	if err := createJunction(link, target); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(target, target+".away"); err != nil {
		t.Fatal(err)
	}
	before, _ := readLinkFacts(link)
	if _, raw, code := runJSONDispatch(t, "delete", filepath.Join(dir, "*"), "--yes", "--json"); code != 0 || fileExists(link) {
		t.Fatalf("mask delete: code=%d raw=%s", code, raw)
	}
	runs, _, _, err := listUndoRuns(1, true)
	if err != nil || len(runs) == 0 {
		t.Fatalf("no undo run: %v", err)
	}
	if _, raw, code := runJSONDispatch(t, "undo", strconv.FormatInt(runs[0].RunID, 10), "--json"); code != 0 {
		t.Fatalf("undo: code=%d raw=%s", code, raw)
	}
	after, err := readLinkFacts(link)
	if err != nil || after == nil || !bytes.Equal(after.Data, before.Data) {
		t.Fatalf("not the same junction: %v", err)
	}
	linkTargetIntact(t, target+".away")
}

func TestDeleteSymlinks(t *testing.T) {
	root, target := linkTestDirs(t)
	file := filepath.Join(target, "a.txt")
	cases := []struct {
		name, target string
		isDir        bool
	}{
		{"file", file, false},
		{"folder", target, true},
		{"relative", `target\a.txt`, false},
		{"missing", filepath.Join(root, "gone"), false},
		{"otherdrive", `Q:\nowhere\at\all`, true},
	}
	for _, c := range cases {
		link := filepath.Join(root, c.name)
		if err := createSymlink(link, c.target, c.isDir); err != nil {
			t.Skipf("Windows refuses the symbolic link right on this account: %v", err)
		}
		deleteLinkRoundTrip(t, link)
		linkTargetIntact(t, target)
	}
}

func TestDeleteRefusesVolumeMountPointData(t *testing.T) {
	data, err := junctionReparseData(`Volume{00000000-0000-0000-0000-000000000000}\`)
	if err != nil {
		t.Fatal(err)
	}
	facts, err := parseReparseData(data)
	if err != nil || facts == nil || !facts.Volume {
		t.Fatalf("a volume mount point was not recognised: %+v %v", facts, err)
	}
}
