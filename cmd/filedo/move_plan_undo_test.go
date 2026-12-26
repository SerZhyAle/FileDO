package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"filedo/fsx"
)

// A plan's move that replaced a file, or crossed volumes, promised an undo that
// did not bring everything back (FILEDO-1167).
func TestApplyMovePlan_UndoBringsBothFilesBack(t *testing.T) {
	saved := sameVolumePath
	defer func() { sameVolumePath = saved }()
	for _, same := range []bool{true, false} {
		sameVolumePath = func(a, b string) bool { return same }
		work, fb := setupUndoTestEnv(t)
		prev := undoRecycle
		undoRecycle = fb
		src, dst, plan := filepath.Join(work, "src"), filepath.Join(work, "dst"), filepath.Join(work, "plan.json")
		for p, body := range map[string]string{src + `\a`: "new a", src + `\b`: "new b", dst + `\a`: "old a"} {
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if _, raw, code := runJSONDispatch(t, "move", src+`\a`, src+`\b`, dst, "replace", "--dry-run", "--plan-out", plan, "--json"); code != 0 {
			t.Fatalf("plan: exit %d %s", code, raw)
		}
		ans, raw, code := runJSONDispatch(t, "apply", plan, "--yes", "--json")
		if code != 0 {
			t.Fatalf("apply (same=%v): exit %d %s", same, code, raw)
		}
		want := func(p, body string) {
			t.Helper()
			b, err := os.ReadFile(p)
			if body == "" && !os.IsNotExist(err) || body != "" && string(b) != body {
				t.Errorf("same=%v: %s holds %q (%v), want %q", same, p, b, err, body)
			}
		}
		want(dst+`\a`, "new a")
		want(dst+`\b`, "new b")
		want(src+`\a`, "")
		id, _ := ans.Numbers["runId"].(float64)
		if _, uraw, ucode := runJSONDispatch(t, "undo", fmt.Sprintf("%d", int64(id)), "--json"); ucode != 0 {
			t.Errorf("undo (same=%v): exit %d %s", same, ucode, uraw)
		}
		want(src+`\a`, "new a")
		want(src+`\b`, "new b")
		want(dst+`\a`, "old a")
		want(dst+`\b`, "")
		undoRecycle = prev
	}
}

// A mirror stopped when one source file was saved while it was read (FILEDO-1173).
func TestMirrorStage_ReadsAChangedFileAgain(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	write := func(s string) {
		if err := os.WriteFile(src, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("x")
	readings := 0
	mirrorStageHook = func(ctx context.Context, s string, info os.FileInfo, d string, buf []byte, verify bool) (*fsx.PartialFile, string, error) {
		if readings++; readings < 3 {
			write(fmt.Sprintf("version %d of the text%*s", readings, readings, ""))
		}
		return mirrorStageFileRaw(ctx, s, info, d, buf, verify)
	}
	defer func() { mirrorStageHook = nil }()
	pl := mirrorCopyPlan{srcAbs: src, dstAbs: dst, srcSize: 1, srcModTime: time.Now()}
	p, _, err := mirrorStageFile(context.Background(), &pl, 4096, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	p.Abort()
	now, _ := os.Stat(src)
	if readings != 3 || pl.srcSize != now.Size() || !pl.srcModTime.Equal(now.ModTime()) {
		t.Errorf("%d readings, size %d, want 3 and %d", readings, pl.srcSize, now.Size())
	}

	readings = -1000 // it never settles
	mirrorStageHook = func(ctx context.Context, s string, info os.FileInfo, d string, buf []byte, verify bool) (*fsx.PartialFile, string, error) {
		readings++
		write(fmt.Sprintf("%*s", 2000+readings, ""))
		return mirrorStageFileRaw(ctx, s, info, d, buf, verify)
	}
	if _, _, err := mirrorStageFile(context.Background(), &pl, 4096, false, nil); !errors.Is(err, errSourceChanged) {
		t.Errorf("a file that never settles: %v", err)
	}
}
