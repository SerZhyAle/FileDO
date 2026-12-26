//go:build windows

package main

import (
	"crypto/sha256"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

// FILEDO-1048: unblock removes the download mark only; undo puts it back.

const unblockTestMark = "[ZoneTransfer]\r\nZoneId=3\r\nHostUrl=https://private.example/x\r\n"

func unblockTestFile(t *testing.T, path, mark string) {
	t.Helper()
	if err := os.WriteFile(path, []byte("payload"), 0o644); err != nil {
		t.Fatal(err)
	}
	if mark != "" {
		if err := os.WriteFile(path+downloadMarkStream, []byte(mark), 0o644); err != nil {
			t.Skipf("no alternate data streams here: %v", err)
		}
	}
}

func unblockTestFacts(t *testing.T, path string) (metaState, [32]byte) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	st, err := readMetaState(path)
	if err != nil {
		t.Fatal(err)
	}
	return st, sha256.Sum256(data)
}

func unblockTestSame(t *testing.T, path string, st metaState, sum [32]byte) {
	t.Helper()
	got, gotSum := unblockTestFacts(t, path)
	if gotSum != sum || got.attrs != st.attrs || !metaSameInstant(got.times.modified, st.times.modified) ||
		!metaSameInstant(got.times.created, st.times.created) {
		t.Fatalf("%s changed: %+v -> %+v", path, st, got)
	}
}

func TestUnblock_PreviewRemoveUndoReadOnly(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	marked, plain := filepath.Join(work, "m.txt"), filepath.Join(work, "p.txt")
	unblockTestFile(t, marked, unblockTestMark)
	unblockTestFile(t, plain, "")
	if err := writeMetaAttrs(marked, windows.FILE_ATTRIBUTE_READONLY|windows.FILE_ATTRIBUTE_ARCHIVE); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = writeMetaAttrs(marked, 0) })
	st, sum := unblockTestFacts(t, marked)
	mask := filepath.Join(work, "*.txt")

	ans, raw, code := runJSONDispatch(t, "unblock", mask, "--dry-run", "--json")
	if code != 0 || int(ans.Numbers["plannedItems"].(float64)) != 1 {
		t.Fatalf("dry run: code=%d raw=%s", code, raw)
	}
	if _, present, _ := readDownloadMarkBytes(marked); !present {
		t.Fatal("dry run removed the mark")
	}

	ans, raw, code = runJSONDispatch(t, "unblock", mask, "--json")
	if code != 0 || int(ans.Numbers["changedItems"].(float64)) != 1 {
		t.Fatalf("unblock: code=%d raw=%s", code, raw)
	}
	if strings.Contains(raw, "private.example") {
		t.Fatalf("the address of the mark leaked: %s", raw)
	}
	if _, present, _ := readDownloadMarkBytes(marked); present {
		t.Fatal("the mark is still there")
	}
	unblockTestSame(t, marked, st, sum)
	run := int64(ans.Numbers["runId"].(float64))

	_, raw, code = runJSONDispatch(t, "undo", strconv.FormatInt(run, 10), "--json")
	mark, present, _ := readDownloadMarkBytes(marked)
	if code != 0 || !present || string(mark) != unblockTestMark {
		t.Fatalf("undo: code=%d present=%v raw=%s", code, present, raw)
	}
	unblockTestSame(t, marked, st, sum)
}

func TestUnblock_UndoConflictNoMarkAndRefusals(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	marked := filepath.Join(work, "m.txt")
	unblockTestFile(t, marked, unblockTestMark)

	ans, raw, code := runJSONDispatch(t, "unblock", marked, "--json")
	if code != 0 {
		t.Fatalf("unblock: code=%d raw=%s", code, raw)
	}
	run := strconv.FormatInt(int64(ans.Numbers["runId"].(float64)), 10)

	ans, raw, code = runJSONDispatch(t, "unblock", marked, "--json")
	if code != 0 || int(ans.Numbers["changedItems"].(float64)) != 0 || !strings.Contains(raw, "nothing to do") {
		t.Fatalf("no mark: code=%d raw=%s", code, raw)
	}

	const other = "[ZoneTransfer]\r\nZoneId=4\r\n"
	if err := os.WriteFile(marked+downloadMarkStream, []byte(other), 0o644); err != nil {
		t.Fatal(err)
	}
	_, raw, code = runJSONDispatch(t, "undo", run, "--json")
	if mark, _, _ := readDownloadMarkBytes(marked); string(mark) != other || code == 0 {
		t.Fatalf("conflict: code=%d mark=%q raw=%s", code, mark, raw)
	}

	for _, args := range [][]string{{"unblock", `C:\`, "--json"}, {"unblock", work, "--json"}} {
		if _, raw, code := runJSONDispatch(t, args...); code == 0 {
			t.Fatalf("%v was not refused: %s", args, raw)
		}
	}
}
