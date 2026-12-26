package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// FILEDO-1145: without --strict, --by-hash counted a pair of equal size as the
// same file whatever its content was.
func TestCompareByHashCountsDifferentContent(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	stamp := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for dir, text := range map[string]string{src: "hello", dst: "HELLO"} {
		p := filepath.Join(dir, "one.txt")
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	srcScan, dstScan := scanFiles(src), scanFiles(dst)
	res := compareScans(src, dst, srcScan, dstScan)
	if problems := hashSameSizePairs(res, srcScan, dstScan); len(problems) != 0 {
		t.Fatalf("unexpected problems: %v", problems)
	}
	if res.DiffFiles != 1 || res.SameFiles != 0 || res.SameSize != 0 || len(res.Diffs) != 1 {
		t.Fatalf("diff=%d same=%d sameSize=%d diffs=%d", res.DiffFiles, res.SameFiles, res.SameSize, len(res.Diffs))
	}
	_, raw, code := runJSONDispatch(t, "compare", src, dst, "--by-hash", "--json")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, raw)
	}
	t.Log(raw)
}
