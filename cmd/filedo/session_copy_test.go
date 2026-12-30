//go:build windows

package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"filedo/engineclient"
	"filedo/statedir"
)

// childFrameWithDir runs the compiled filedoExe with cmd.Dir = workDir and the
// active FILEDO_STATE_DIR, returning the NDJSON result frame bytes as a session
// hands them on when a child ran argv.
func childFrameWithDir(t *testing.T, argv []string, workDir string) ([]byte, int) {
	t.Helper()
	args := append(append([]string{}, argv...), "--json", "nohist")
	cmd := exec.Command(filedoExe, args...)
	if workDir != "" {
		cmd.Dir = workDir
	}
	cmd.Env = append(os.Environ(), statedir.EnvOverride+"="+os.Getenv(statedir.EnvOverride))
	out, err := cmd.Output()
	code := 0
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else {
			t.Fatalf("run %v (dir=%s): %v", args, workDir, err)
		}
	}
	answer := bytes.TrimSpace(out)
	if i := bytes.LastIndexByte(answer, '\n'); i >= 0 {
		answer = bytes.TrimSpace(answer[i+1:])
	}
	line, ok := childFrameBytes(answer, "r", argv[0], code)
	if !ok {
		t.Fatalf("child answer %s (exit %d)", answer, code)
	}
	return line, code
}

// comparableCopyAnswer extends comparableAnswer by also normalizing wall-clock
// shadowRead.files[*].takenAt timestamps that differ across two runs.
func comparableCopyAnswer(t *testing.T, line []byte) interface{} {
	t.Helper()
	v := comparableAnswer(t, line)
	var strip func(x interface{})
	strip = func(x interface{}) {
		switch m := x.(type) {
		case map[string]interface{}:
			delete(m, "takenAt")
			for _, val := range m {
				strip(val)
			}
		case []interface{}:
			for _, elem := range m {
				strip(elem)
			}
		}
	}
	strip(v)
	return v
}

func assertSessionCopyEqualsChildWithDir(t *testing.T, argv []string, workDir string, reset func()) {
	t.Helper()
	reset()
	undoJournals(t)
	want, _ := childFrameWithDir(t, argv, workDir)
	wantJournals := undoJournals(t)
	reset()
	got := inprocFrame(t, argv, workDir)
	gotJournals := undoJournals(t)
	if g, w := comparableAnswer(t, got), comparableAnswer(t, want); !reflect.DeepEqual(g, w) {
		t.Fatalf("%v (workDir=%s)\n got %s\nwant %s", argv, workDir, got, want)
	}
	if !reflect.DeepEqual(gotJournals, wantJournals) {
		t.Fatalf("%v (workDir=%s): undo records\n got %v\nwant %v", argv, workDir, gotJournals, wantJournals)
	}
}

func TestSessionCopy_BasicSuccess(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	asOrdinaryUser(t)
	root := filepath.Join(work, "c")
	src := filepath.Join(root, "src.txt")
	payload := bytes.Repeat([]byte("FILEDO-2004-COPY-"), 128)
	srcTime := time.Date(2025, 7, 1, 10, 15, 0, 0, time.UTC)

	reset := func() {
		if err := os.RemoveAll(root); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(root, "existing"), 0o755); err != nil {
			t.Fatal(err)
		}
		writeCopyHostTestFile(t, src, payload, srcTime, false)
	}

	// Exact target (default undoable), cp alias + --permanent/--no-undo + nohist,
	// existing folder, and non-existent trailing-separator folder.
	for _, argv := range [][]string{
		{"copy", src, filepath.Join(root, "out.txt")},
		{"cp", src, filepath.Join(root, "out-perm.txt"), "--permanent"},
		{"copy", src, filepath.Join(root, "out-noundo.txt"), "--no-undo", "nohist"},
		{"copy", src, filepath.Join(root, "existing")},
		{"copy", src, filepath.Join(root, "newdir") + `\`},
	} {
		assertSessionEqualsChild(t, argv, "", reset)
	}

	// Read-only source file.
	resetRO := func() {
		reset()
		if err := os.Chmod(src, 0o444); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { _ = os.Chmod(src, 0o644) })
	assertSessionEqualsChild(t, []string{"copy", src, filepath.Join(root, "ro-out.txt")}, "", resetRO)
	if info, err := os.Lstat(filepath.Join(root, "ro-out.txt")); err != nil || info.Mode().Perm()&0o200 != 0 {
		t.Fatalf("read-only bit not preserved: info=%v err=%v", info, err)
	}

	// Already-copied file.
	resetAlready := func() {
		reset()
		writeCopyHostTestFile(t, filepath.Join(root, "same.txt"), payload, srcTime, false)
	}
	assertSessionEqualsChild(t, []string{"copy", src, filepath.Join(root, "same.txt")}, "", resetAlready)

	// Empty target replacement.
	resetEmpty := func() {
		reset()
		writeCopyHostTestFile(t, filepath.Join(root, "empty.txt"), nil, srcTime.Add(-time.Minute), false)
	}
	assertSessionEqualsChild(t, []string{"copy", src, filepath.Join(root, "empty.txt")}, "", resetEmpty)

	// Relative paths resolved against workDir (child runs with cmd.Dir = root).
	t.Run("relative_paths_via_workDir", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			argv []string
			dst  string
		}{
			{"rel_nested", []string{"copy", "src.txt", `rel\dest.txt`}, filepath.Join(root, "rel", "dest.txt")},
			{"rel_existing", []string{"copy", "src.txt", "existing"}, filepath.Join(root, "existing", "src.txt")},
			{"rel_newdir", []string{"copy", "src.txt", `newdir\`}, filepath.Join(root, "newdir", "src.txt")},
			{"rel_permanent", []string{"copy", "src.txt", `perm\dest.txt`, "--permanent"}, filepath.Join(root, "perm", "dest.txt")},
		} {
			t.Run(tc.name, func(t *testing.T) {
				assertSessionCopyEqualsChildWithDir(t, tc.argv, root, reset)
				gotBytes, err := os.ReadFile(tc.dst)
				if err != nil || !bytes.Equal(gotBytes, payload) {
					t.Fatalf("%s bytes mismatch: err=%v len=%d", tc.dst, err, len(gotBytes))
				}
				info, err := os.Lstat(tc.dst)
				if err != nil || !sameModTime(info.ModTime(), srcTime) {
					t.Fatalf("%s modtime mismatch: info=%v err=%v", tc.dst, info, err)
				}
			})
		}

		// Relative multi-file copy via workDir.
		resetRelMulti := func() {
			reset()
			for i := 0; i < 3; i++ {
				writeCopyHostTestFile(t, filepath.Join(root, fmt.Sprintf("rm%d.txt", i)), bytes.Repeat([]byte{byte('x' + i)}, 32+i), srcTime, false)
			}
		}
		assertSessionCopyEqualsChildWithDir(t, []string{"copy", "rm0.txt", "rm1.txt", "rm2.txt", "multi-rel"}, root, resetRelMulti)
		for i := 0; i < 3; i++ {
			want := bytes.Repeat([]byte{byte('x' + i)}, 32+i)
			dst := filepath.Join(root, "multi-rel", fmt.Sprintf("rm%d.txt", i))
			got, err := os.ReadFile(dst)
			if err != nil || !bytes.Equal(got, want) {
				t.Fatalf("%s bytes mismatch: err=%v len=%d", dst, err, len(got))
			}
		}
	})

	// Multi-source copy parity (3 files, 16 files, and mixed new+already+empty).
	for _, tc := range []struct {
		name  string
		count int
		extra []string
	}{
		{name: "multi_3_undoable", count: 3, extra: nil},
		{name: "multi_3_permanent", count: 3, extra: []string{"--permanent"}},
		{name: "multi_3_noundo", count: 3, extra: []string{"--no-undo"}},
		{name: "multi_16_undoable", count: copyCallMaxItems, extra: nil},
		{name: "multi_16_permanent", count: copyCallMaxItems, extra: []string{"--permanent"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dstDir := filepath.Join(root, tc.name)
			var srcs []string
			for i := 0; i < tc.count; i++ {
				srcs = append(srcs, filepath.Join(root, fmt.Sprintf("m%02d.txt", i)))
			}
			resetMulti := func() {
				reset()
				for i, p := range srcs {
					writeCopyHostTestFile(t, p, bytes.Repeat([]byte{byte('a' + (i % 26))}, 64+i), srcTime, false)
				}
			}
			argv := append([]string{"copy"}, srcs...)
			argv = append(argv, dstDir)
			argv = append(argv, tc.extra...)
			assertSessionEqualsChild(t, argv, "", resetMulti)
			for i := 0; i < tc.count; i++ {
				want := bytes.Repeat([]byte{byte('a' + (i % 26))}, 64+i)
				dst := filepath.Join(dstDir, fmt.Sprintf("m%02d.txt", i))
				got, err := os.ReadFile(dst)
				if err != nil || !bytes.Equal(got, want) {
					t.Fatalf("%s bytes mismatch: err=%v len=%d", dst, err, len(got))
				}
				info, err := os.Lstat(dst)
				if err != nil || !sameModTime(info.ModTime(), srcTime) {
					t.Fatalf("%s modtime mismatch: info=%v err=%v", dst, info, err)
				}
			}
		})
	}

	t.Run("multi_mixed_new_already_empty", func(t *testing.T) {
		dstDir := filepath.Join(root, "multi-mixed")
		sNew := filepath.Join(root, "new.txt")
		sAlready := filepath.Join(root, "already.txt")
		sEmpty := filepath.Join(root, "empty.txt")
		resetMixed := func() {
			reset()
			if err := os.MkdirAll(dstDir, 0o755); err != nil {
				t.Fatal(err)
			}
			writeCopyHostTestFile(t, sNew, []byte("brand-new"), srcTime, false)
			writeCopyHostTestFile(t, sAlready, []byte("same-data"), srcTime, false)
			writeCopyHostTestFile(t, filepath.Join(dstDir, "already.txt"), []byte("same-data"), srcTime, false)
			writeCopyHostTestFile(t, sEmpty, []byte("fills-empty"), srcTime, false)
			writeCopyHostTestFile(t, filepath.Join(dstDir, "empty.txt"), nil, srcTime.Add(-time.Minute), false)
		}
		assertSessionEqualsChild(t, []string{"copy", sNew, sAlready, sEmpty, dstDir}, "", resetMixed)
	})
}

func TestSessionCopy_LinkSwapRefusal(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	asOrdinaryUser(t)

	t.Run("parent_swapped_to_junction", func(t *testing.T) {
		root := filepath.Join(work, "parent_swap")
		dir := filepath.Join(root, "dir")
		other := filepath.Join(root, "other")
		src := filepath.Join(root, "src.txt")
		for _, d := range []string{dir, other} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		writeCopyHostTestFile(t, src, []byte("secret-payload"), time.Now(), false)

		saved := sessionCopyBeforeCommit
		sessionCopyBeforeCommit = func(string) error {
			if err := os.Rename(dir, dir+".gone"); err != nil {
				return err
			}
			junction(t, dir, other)
			return nil
		}
		t.Cleanup(func() { sessionCopyBeforeCommit = saved })

		ans, handled := tryInProcess(context.Background(), []string{"copy", src, filepath.Join(dir, "out.txt")}, "")
		if !handled || ans.ExitCode != 12 || ans.Reason != reasonProtectedTarget {
			t.Fatalf("want exit 12 protected-target, got handled=%v ans=%+v", handled, ans)
		}
		if _, err := os.Lstat(filepath.Join(other, "out.txt")); !os.IsNotExist(err) {
			t.Fatalf("wrote file behind junction: %v", err)
		}
	})

	t.Run("target_replaced_by_junction", func(t *testing.T) {
		root := filepath.Join(work, "target_swap")
		dir := filepath.Join(root, "dir")
		other := filepath.Join(root, "other")
		src := filepath.Join(root, "src.txt")
		for _, d := range []string{dir, other} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		writeCopyHostTestFile(t, src, []byte("secret-payload"), time.Now(), false)
		dst := filepath.Join(dir, "out.txt")

		saved := sessionCopyBeforeCommit
		sessionCopyBeforeCommit = func(target string) error {
			junction(t, target, other)
			return nil
		}
		t.Cleanup(func() { sessionCopyBeforeCommit = saved })

		ans, handled := tryInProcess(context.Background(), []string{"copy", src, dst}, "")
		if !handled || ans.ExitCode != 12 || ans.Reason != reasonProtectedTarget {
			t.Fatalf("want exit 12 protected-target, got handled=%v ans=%+v", handled, ans)
		}
		entries, err := os.ReadDir(other)
		if err != nil || len(entries) != 0 {
			t.Fatalf("expected nothing written inside junction target, got entries=%v err=%v", entries, err)
		}
	})

	t.Run("empty_target_replaced_by_junction", func(t *testing.T) {
		root := filepath.Join(work, "empty_target_swap")
		dir := filepath.Join(root, "dir")
		other := filepath.Join(root, "other")
		src := filepath.Join(root, "src.txt")
		for _, d := range []string{dir, other} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		now := time.Now().Truncate(time.Second)
		writeCopyHostTestFile(t, src, []byte("secret-payload"), now, false)
		dst := filepath.Join(dir, "empty.txt")
		writeCopyHostTestFile(t, dst, nil, now.Add(-time.Minute), false)

		saved := sessionCopyBeforeCommit
		sessionCopyBeforeCommit = func(target string) error {
			if err := os.Remove(target); err != nil {
				return err
			}
			junction(t, target, other)
			return nil
		}
		t.Cleanup(func() { sessionCopyBeforeCommit = saved })

		ans, handled := tryInProcess(context.Background(), []string{"copy", src, dst}, "")
		if !handled || ans.ExitCode != 12 || ans.Reason != reasonProtectedTarget {
			t.Fatalf("want exit 12 protected-target, got handled=%v ans=%+v", handled, ans)
		}
		entries, err := os.ReadDir(other)
		if err != nil || len(entries) != 0 {
			t.Fatalf("expected nothing written inside junction target, got entries=%v err=%v", entries, err)
		}
	})
}

func TestSessionCopy_LeavesTheRestToTheChild(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	asOrdinaryUser(t)
	srcDir := filepath.Join(work, "src")
	dstDir := filepath.Join(work, "dst")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		t.Fatal(err)
	}

	now := time.Now().Truncate(time.Second)
	src := filepath.Join(srcDir, "a.txt")
	writeCopyHostTestFile(t, src, []byte("hello"), now, false)

	diffDst := filepath.Join(dstDir, "diff.txt")
	writeCopyHostTestFile(t, diffDst, []byte("different-content"), now.Add(-time.Hour), false)

	roEmptyDst := filepath.Join(dstDir, "ro-empty.txt")
	writeCopyHostTestFile(t, roEmptyDst, nil, now.Add(-time.Hour), true)

	lockedSrc := filepath.Join(srcDir, "locked.txt")
	writeCopyHostTestFile(t, lockedSrc, []byte("locked"), now, false)
	lockName, _ := windows.UTF16PtrFromString(lockedSrc)
	lh, err := windows.CreateFile(lockName, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(lh)

	lockedEmptyDst := filepath.Join(dstDir, "locked-empty.txt")
	writeCopyHostTestFile(t, lockedEmptyDst, nil, now.Add(-time.Hour), false)
	lockDstName, _ := windows.UTF16PtrFromString(lockedEmptyDst)
	ldh, err := windows.CreateFile(lockDstName, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(ldh)

	juncReal := filepath.Join(work, "junc-real")
	juncLink := filepath.Join(work, "junc-link")
	if err := os.MkdirAll(juncReal, 0o755); err != nil {
		t.Fatal(err)
	}
	junction(t, juncLink, juncReal)

	// 17 source files (> copyCallMaxItems).
	var seventeen []string
	for i := 0; i < copyCallMaxItems+1; i++ {
		p := filepath.Join(srcDir, fmt.Sprintf("f%02d.txt", i))
		writeCopyHostTestFile(t, p, []byte("x"), now, false)
		seventeen = append(seventeen, p)
	}

	// Lower copyCallMaxBytes temporarily to test > limit without allocating 65 MiB.
	savedMaxBytes := copyCallMaxBytes
	t.Cleanup(func() { copyCallMaxBytes = savedMaxBytes })
	bigSrc := filepath.Join(srcDir, "big.bin")
	writeCopyHostTestFile(t, bigSrc, bytes.Repeat([]byte("B"), 2048), now, false)

	system := os.Getenv("SystemRoot")
	exe, _ := os.Executable()

	cases := [][]string{
		{"copy", filepath.Join(srcDir, "missing.txt"), filepath.Join(dstDir, "m.txt")},
		{"copy", srcDir, filepath.Join(dstDir, "sub")},
		{"copy", filepath.Join(srcDir, "*.txt"), dstDir},
		append(append([]string{"copy"}, seventeen...), dstDir),
		{"copy", src, diffDst},
		{"copy", src, roEmptyDst},
		{"copy", src, lockedEmptyDst},
		{"copy", src, filepath.Join(system, "filedo-2004-no.txt")},
		{"copy", src, exe},
		{"copy", lockedSrc, filepath.Join(dstDir, "locked-out.txt")},
		{"copy", src, `\\server\share\out.txt`},
		{"copy", src, filepath.Join(juncLink, "out.txt")},
		{"copy", src, filepath.Join(dstDir, "r1.txt"), "--replace"},
		{"copy", src, filepath.Join(dstDir, "r2.txt"), "replace"},
		{"copy", src, filepath.Join(dstDir, "r3.txt"), "--rename"},
		{"copy", src, filepath.Join(dstDir, "r4.txt"), "--on-conflict=replace"},
		{"copy", src, filepath.Join(dstDir, "r5.txt"), "--dry-run"},
		{"copy", src, filepath.Join(dstDir, "r6.txt"), "--atomic"},
		{"copy", src, filepath.Join(dstDir, "r7.txt"), "--verified"},
		{"copy", src, filepath.Join(dstDir, "r8.txt"), "--resume"},
		{"copy", src, filepath.Join(dstDir, "r9.txt"), "--keep-tree"},
		{"copy", src, filepath.Join(dstDir, "r10.txt"), "--exclude-file", "*.tmp"},
		{"copy", "--items-from", filepath.Join(srcDir, "list.txt"), dstDir},
		{"copy", src, filepath.Join(dstDir, "r11.txt"), "--unknown-flag"},
		{"copy", "help", filepath.Join(dstDir, "r12.txt")},
		{"copy", src, src},
	}

	for _, argv := range cases {
		if ans, handled := tryInProcess(context.Background(), argv, work); handled {
			t.Errorf("%v unexpectedly answered in process: %+v", argv, ans)
		}
	}

	// Oversized total check.
	copyCallMaxBytes = 1024
	if ans, handled := tryInProcess(context.Background(), []string{"copy", bigSrc, filepath.Join(dstDir, "big-out.bin")}, work); handled {
		t.Errorf("oversized copy unexpectedly answered in process: %+v", ans)
	}
	copyCallMaxBytes = savedMaxBytes

	// Verify none of the rejected destinations were created.
	for _, untouched := range []string{"m.txt", "r1.txt", "r2.txt", "r3.txt", "r4.txt", "r5.txt", "r6.txt", "r7.txt", "r8.txt", "r9.txt", "r10.txt", "r11.txt", "r12.txt", "locked-out.txt", "big-out.bin"} {
		if _, err := os.Lstat(filepath.Join(dstDir, untouched)); !os.IsNotExist(err) {
			t.Fatalf("%s was modified by a fallback case: %v", untouched, err)
		}
	}

	// Field-by-field answer parity when engineServer delegates fallback cases to filedoExe.
	t.Run("child_fallback_answer_parity", func(t *testing.T) {
		inR, inW := io.Pipe()
		outR, outW := io.Pipe()
		srv := &engineServer{
			exe:         filedoExe,
			idleTimeout: 30 * time.Second,
			out:         outW,
		}
		done := make(chan int, 1)
		go func() {
			code := srv.serve(inR, outW)
			_ = outW.Close()
			done <- code
		}()
		sc := bufio.NewScanner(outR)
		sc.Buffer(make([]byte, 64*1024), 4*1024*1024)

		sendCall := func(id string, argv []string) []byte {
			t.Helper()
			req := map[string]interface{}{
				"schemaVersion": 1,
				"kind":          "call",
				"requestId":     id,
				"argv":          argv,
				"workingDir":    work,
			}
			rawReq, err := json.Marshal(req)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := outWriteLine(inW, rawReq); err != nil {
				t.Fatal(err)
			}
			if !sc.Scan() {
				t.Fatalf("engineServer closed early for %v: %v", argv, sc.Err())
			}
			return append([]byte(nil), sc.Bytes()...)
		}

		fallbackCases := []struct {
			name      string
			argv      []string
			oversized bool
		}{
			{"refusal_same_path", []string{"copy", src, src}, false},
			{"refusal_unknown_flag", []string{"copy", src, filepath.Join(dstDir, "unk.txt"), "--unknown-flag"}, false},
			{"missing_source", []string{"copy", filepath.Join(srcDir, "missing.txt"), filepath.Join(dstDir, "miss-out.txt")}, false},
			{"protected_systemroot", []string{"copy", src, filepath.Join(system, "filedo-2005-no.txt")}, false},
			{"protected_exe", []string{"copy", src, filedoExe}, false},
			{"locked_source", []string{"copy", lockedSrc, filepath.Join(dstDir, "ls-out.txt")}, false},
			{"locked_empty_target", []string{"copy", src, lockedEmptyDst}, false},
			{"differing_target", []string{"copy", src, diffDst}, false},
			{"directory", []string{"copy", srcDir, filepath.Join(dstDir, "dir-out")}, false},
			{"mask", []string{"copy", filepath.Join(srcDir, "f0*.txt"), filepath.Join(dstDir, "mask-out")}, false},
			{"over_16_items", append(append([]string{"copy"}, seventeen...), filepath.Join(dstDir, "many-out")), false},
			{"over_max_bytes", []string{"copy", bigSrc, filepath.Join(dstDir, "big-parity.bin")}, true},
			{"dry_run", []string{"copy", src, filepath.Join(dstDir, "dry-out.txt"), "--dry-run"}, false},
			{"replace_flag", []string{"copy", src, filepath.Join(dstDir, "rep-out.txt"), "--replace"}, false},
		}

		for i, tc := range fallbackCases {
			t.Run(tc.name, func(t *testing.T) {
				if tc.name == "protected_systemroot" && windows.GetCurrentProcessToken().IsElevated() {
					t.Skip("an administrator may write there, so the copy would succeed")
				}
				// Use isolated copy destinations per run for cases that succeed in the child (mask, directory, >16, >maxBytes, replace).
				argvForChild := append([]string{}, tc.argv...)
				argvForSess := append([]string{}, tc.argv...)
				cleanPath := ""
				switch tc.name {
				case "locked_source", "directory", "mask", "over_16_items", "over_max_bytes", "replace_flag":
					cleanPath = argvForChild[len(argvForChild)-1]
					if tc.name == "replace_flag" {
						cleanPath = argvForChild[len(argvForChild)-2]
					}
					_ = os.RemoveAll(cleanPath)
				}
				if tc.oversized {
					copyCallMaxBytes = 1024
					defer func() { copyCallMaxBytes = savedMaxBytes }()
				}
				undoJournals(t)
				want, _ := childFrameWithDir(t, argvForChild, work)
				undoJournals(t)
				if cleanPath != "" {
					_ = os.RemoveAll(cleanPath)
				}
				got := sendCall(fmt.Sprintf("fb-%d", i), argvForSess)
				undoJournals(t)
				if g, w := comparableCopyAnswer(t, got), comparableCopyAnswer(t, want); !reflect.DeepEqual(g, w) {
					t.Fatalf("%s (%v)\n got %s\nwant %s", tc.name, tc.argv, got, want)
				}
			})
		}

		_ = inW.Close()
		if code := <-done; code != 0 {
			t.Fatalf("engineServer exit %d, want 0", code)
		}
	})
}

func outWriteLine(w io.Writer, b []byte) (int, error) {
	return w.Write(append(append([]byte{}, b...), '\n'))
}

func TestSessionCopy_EngineServeAndMCPWiring(t *testing.T) {
	if !changesDisk("auto-copy") || !changesDisk("copy") {
		t.Fatalf("expected changesDisk to return true for copy and auto-copy")
	}

	work, _ := setupUndoTestEnv(t)
	asOrdinaryUser(t)
	src := filepath.Join(work, "mcp-src.txt")
	dstNoHist := filepath.Join(work, "mcp-dst-nohist.txt")
	dstHistInproc := filepath.Join(work, "mcp-dst-hist-inproc.txt")
	dstHistChild := filepath.Join(work, "mcp-dst-hist-child.txt")
	dstReplace := filepath.Join(work, "mcp-dst-replace.txt")
	writeCopyHostTestFile(t, src, []byte("mcp-copy-data"), time.Now(), false)

	// 1) Live `filedo engine serve` subprocess writes no history by default (`nohist`)
	//    and returns an answer equal to the one-shot command.
	t.Run("engine_serve_live_nohist", func(t *testing.T) {
		stateDir := t.TempDir()
		dstSess := filepath.Join(work, "es-sess.txt")
		dstChild := filepath.Join(work, "es-child.txt")

		cmd := exec.Command(filedoExe, "engine", "serve", "--idle-timeout", "30s")
		cmd.Env = append(os.Environ(), statedir.EnvOverride+"="+stateDir)
		in, err := cmd.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		out, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		sc := bufio.NewScanner(out)
		sc.Buffer(make([]byte, 64*1024), 4*1024*1024)

		req, _ := json.Marshal(map[string]interface{}{
			"schemaVersion": 1,
			"kind":          "call",
			"requestId":     "r",
			"argv":          []string{"copy", src, dstSess},
		})
		if _, err := outWriteLine(in, req); err != nil {
			t.Fatal(err)
		}
		if !sc.Scan() {
			t.Fatalf("engine serve closed unexpectedly: %v", sc.Err())
		}
		got := append([]byte(nil), sc.Bytes()...)
		_ = in.Close()
		if err := cmd.Wait(); err != nil {
			t.Fatalf("engine serve wait: %v", err)
		}

		for _, hf := range []string{"history.json", historyPendingName} {
			if _, err := os.Stat(filepath.Join(stateDir, hf)); !os.IsNotExist(err) {
				t.Fatalf("engine serve unexpectedly wrote %s (err=%v)", hf, err)
			}
		}

		t.Setenv(statedir.EnvOverride, t.TempDir())
		want, _ := childFrameWithDir(t, []string{"copy", src, dstChild}, "")
		// Normalize distinct destination file names before comparing fields.
		gotNorm := bytes.ReplaceAll(got, []byte(strings.ReplaceAll(dstSess, `\`, `\\`)), []byte("<DST>"))
		wantNorm := bytes.ReplaceAll(want, []byte(strings.ReplaceAll(dstChild, `\`, `\\`)), []byte("<DST>"))
		if g, w := comparableAnswer(t, gotNorm), comparableAnswer(t, wantNorm); !reflect.DeepEqual(g, w) {
			t.Fatalf("engine serve copy parity mismatch\n got %s\nwant %s", got, want)
		}
	})

	tools, err := mcpToolList()
	if err != nil {
		t.Fatal(err)
	}
	var copyTool, batchTool mcpTool
	for _, tl := range tools {
		if tl.name == "copy" {
			copyTool = tl
		} else if tl.name == "copy_batch" {
			batchTool = tl
		}
	}
	if copyTool.name == "" || batchTool.name == "" {
		t.Fatalf("copy/copy_batch tools missing from mcpToolList")
	}

	newServer := func(exe string, noHist bool) *mcpServer {
		return &mcpServer{
			exe:        exe,
			stopDir:    t.TempDir(),
			out:        &bytes.Buffer{},
			slots:      make(chan struct{}, 4),
			running:    map[*mcpCall]bool{},
			noHistory:  noHist,
			remoteDone: make(chan struct{}),
		}
	}

	// 2) s.noHistory = true -> handled in-process with 0 history entries.
	stateNoHist := t.TempDir()
	t.Setenv(statedir.EnvOverride, stateNoHist)
	sNoHist := newServer("", true)
	c1 := sNoHist.register(json.RawMessage("1"), nil)
	args1, err := copyTool.arguments(mustMarshalJSON(t, map[string]interface{}{"source": src, "to": dstNoHist}))
	if err != nil {
		t.Fatal(err)
	}
	res1, err := sNoHist.callWithAnswerOnce(c1, copyTool, args1, false)
	if err != nil || res1 == nil || res1["isError"] != false {
		t.Fatalf("mcp copy (noHistory=true) failed: res=%+v err=%v", res1, err)
	}
	histNoHist, err := historyFilePath()
	if err != nil {
		t.Fatal(err)
	}
	entries, err := readMergedHistory(histNoHist)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected 0 history entries with noHistory=true, got %d", len(entries))
	}

	// 3) s.noHistory = false -> in-process HistoryEntry matches child HistoryEntry field-by-field.
	t.Run("mcp_history_parity_with_child", func(t *testing.T) {
		stateInproc := t.TempDir()
		stateChild := t.TempDir()
		sharedStopFile := filepath.Join(work, "shared.stop")

		t.Setenv(statedir.EnvOverride, stateInproc)
		sHist := newServer(filedoExe, false)
		c2 := sHist.register(json.RawMessage("2"), nil)
		c2.stopFile = sharedStopFile
		args2, err := copyTool.arguments(mustMarshalJSON(t, map[string]interface{}{"source": src, "to": dstHistInproc}))
		if err != nil {
			t.Fatal(err)
		}
		res2, err := sHist.callWithAnswerOnce(c2, copyTool, args2, false)
		if err != nil || res2 == nil || res2["isError"] != false {
			t.Fatalf("mcp copy (noHistory=false) failed: res=%+v err=%v", res2, err)
		}
		histInprocPath, err := historyFilePath()
		if err != nil {
			t.Fatal(err)
		}
		gotEntries, err := readMergedHistory(histInprocPath)
		if err != nil || len(gotEntries) != 1 {
			t.Fatalf("expected 1 in-process history entry, got len=%d err=%v", len(gotEntries), err)
		}

		// Run equivalent child command into stateChild (MCP copy always passes --permanent).
		t.Setenv(statedir.EnvOverride, stateChild)
		childCmd := exec.Command(filedoExe, "--json", "--stop-file", sharedStopFile, "copy", src, dstHistChild, "--permanent")
		childCmd.Env = append(os.Environ(), statedir.EnvOverride+"="+stateChild)
		if out, err := childCmd.CombinedOutput(); err != nil {
			t.Fatalf("child copy failed: %v\n%s", err, out)
		}
		histChildPath, err := historyFilePath()
		if err != nil {
			t.Fatal(err)
		}
		wantEntries, err := readMergedHistory(histChildPath)
		if err != nil || len(wantEntries) != 1 {
			t.Fatalf("expected 1 child history entry, got len=%d err=%v", len(wantEntries), err)
		}

		got := normalizeHistoryEntryForParity(gotEntries[0], dstHistInproc)
		want := normalizeHistoryEntryForParity(wantEntries[0], dstHistChild)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("MCP in-process history entry != child history entry\n got %+v\nwant %+v", got, want)
		}
	})

	// 4) replace: true falls back to child (fails with empty exe).
	c3 := sNoHist.register(json.RawMessage("3"), nil)
	args3, err := copyTool.arguments(mustMarshalJSON(t, map[string]interface{}{"source": src, "to": dstReplace, "replace": true}))
	if err != nil {
		t.Fatal(err)
	}
	res3, err := sNoHist.callWithAnswerOnce(c3, copyTool, args3, false)
	if err != nil || res3 == nil || res3["isError"] != true {
		t.Fatalf("expected replace:true to fall back to child (fail with empty exe), got res=%+v err=%v", res3, err)
	}

	// 5) copy_batch falls back to child (fails with empty exe).
	c4 := sNoHist.register(json.RawMessage("4"), nil)
	args4, err := batchTool.arguments(mustMarshalJSON(t, map[string]interface{}{
		"items": []map[string]string{{"src": src, "dst": filepath.Join(work, "batch-dst.txt")}},
	}))
	if err != nil {
		t.Fatal(err)
	}
	res4, err := sNoHist.callWithAnswerOnce(c4, batchTool, args4, false)
	if err != nil || res4 == nil || res4["isError"] != true {
		t.Fatalf("expected copy_batch to fall back to child (fail with empty exe), got res=%+v err=%v", res4, err)
	}
}

func normalizeHistoryEntryForParity(e HistoryEntry, dst string) HistoryEntry {
	e.Timestamp = time.Time{}
	e.Duration = ""
	e.ElapsedMs = 0
	e.RunID = ""
	e.Link = ""
	if dst != "" {
		e.FullCommand = strings.ReplaceAll(e.FullCommand, dst, "<DST>")
		e.Target = strings.ReplaceAll(e.Target, dst, "<DST>")
		if e.Artifacts != nil {
			cp := make(map[string]string, len(e.Artifacts))
			for k, v := range e.Artifacts {
				cp[k] = strings.ReplaceAll(v, dst, "<DST>")
			}
			e.Artifacts = cp
		}
	}
	if e.Results != nil {
		cp := make(map[string]interface{}, len(e.Results))
		for k, v := range e.Results {
			if k == "runId" {
				cp[k] = "n"
			} else {
				cp[k] = v
			}
		}
		e.Results = cp
	}
	if e.Undo != nil {
		u := *e.Undo
		if u.RunID > 0 {
			u.RunID = 1
		}
		u.Command = sessionRunNumber.ReplaceAllString(u.Command, "${1}n")
		e.Undo = &u
	}
	return e
}

func TestSessionCopy_ConcurrentCallerIsolation(t *testing.T) {
	setupUndoTestEnv(t)
	asOrdinaryUser(t)
	savedPerm := copyAllowPermanent
	savedPolicy := copyConflictPolicy
	copyAllowPermanent = false
	copyConflictPolicy = ConflictDefault
	t.Cleanup(func() {
		copyAllowPermanent = savedPerm
		copyConflictPolicy = savedPolicy
	})

	workA := t.TempDir()
	workB := t.TempDir()
	workC := t.TempDir()
	payloadA := bytes.Repeat([]byte("CALLER-A-PERM-"), 64)
	payloadB := bytes.Repeat([]byte("CALLER-B-UNDO-"), 64)
	payloadC := bytes.Repeat([]byte("CALLER-C-CNCL-"), 64)
	now := time.Now().Truncate(time.Second)

	writeCopyHostTestFile(t, filepath.Join(workA, "input.txt"), payloadA, now, false)
	writeCopyHostTestFile(t, filepath.Join(workB, "input.txt"), payloadB, now, false)
	writeCopyHostTestFile(t, filepath.Join(workC, "input.txt"), payloadC, now, false)

	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()

	start := make(chan struct{})
	var (
		wg                     sync.WaitGroup
		ansA, ansB, ansC       machineAnswer
		handledA, hB, handledC bool
	)
	wg.Add(3)
	go func() {
		defer wg.Done()
		<-start
		ansA, handledA = tryInProcess(context.Background(), []string{"copy", "input.txt", `sub\out.txt`, "--permanent"}, workA)
	}()
	go func() {
		defer wg.Done()
		<-start
		ansB, hB = tryInProcess(context.Background(), []string{"copy", "input.txt", `sub\out.txt`}, workB)
	}()
	go func() {
		defer wg.Done()
		<-start
		ansC, handledC = tryInProcess(cancelCtx, []string{"copy", "input.txt", `sub\out.txt`}, workC)
	}()
	close(start)
	wg.Wait()

	if !handledA || ansA.ExitCode != 0 || ansA.Undo == nil || ansA.Undo.Available || ansA.Undo.Storage != "none" {
		t.Fatalf("caller A unexpected: handled=%v ans=%+v", handledA, ansA)
	}
	if !hB || ansB.ExitCode != 0 || ansB.Undo == nil || !ansB.Undo.Available || ansB.Undo.Storage != "in-place" {
		t.Fatalf("caller B unexpected: handled=%v ans=%+v", hB, ansB)
	}
	if !handledC || ansC.ExitCode != 16 {
		t.Fatalf("caller C unexpected (want exit 16 stopped): handled=%v ans=%+v", handledC, ansC)
	}

	gotA, err := os.ReadFile(filepath.Join(workA, "sub", "out.txt"))
	if err != nil || !bytes.Equal(gotA, payloadA) {
		t.Fatalf("caller A output mismatch: err=%v len=%d", err, len(gotA))
	}
	gotB, err := os.ReadFile(filepath.Join(workB, "sub", "out.txt"))
	if err != nil || !bytes.Equal(gotB, payloadB) {
		t.Fatalf("caller B output mismatch: err=%v len=%d", err, len(gotB))
	}
	if _, err := os.Lstat(filepath.Join(workC, "sub", "out.txt")); !os.IsNotExist(err) {
		t.Fatalf("cancelled caller C unexpectedly wrote output: %v", err)
	}

	// Only caller B should have produced an undo journal, referencing only workB.
	journals := undoJournals(t)
	if len(journals) != 1 {
		t.Fatalf("expected exactly 1 undo journal (from caller B), got %d: %v", len(journals), journals)
	}
	if strings.Contains(strings.ToLower(journals[0]), strings.ToLower(workA)) ||
		strings.Contains(strings.ToLower(journals[0]), strings.ToLower(workC)) {
		t.Fatalf("undo journal leaked caller A or C path: %s", journals[0])
	}
	if !strings.Contains(strings.ToLower(journals[0]), strings.ToLower(filepath.Base(workB))) {
		t.Fatalf("undo journal did not reference caller B path: %s", journals[0])
	}

	// Package-level copy flags must remain untouched.
	if copyAllowPermanent != false || copyConflictPolicy != ConflictDefault {
		t.Fatalf("package globals mutated: copyAllowPermanent=%v copyConflictPolicy=%v", copyAllowPermanent, copyConflictPolicy)
	}
}

func TestSessionCopy_InterleavedLatencyProof(t *testing.T) {
	if filedoExe == "" {
		t.Fatal("filedoExe is not built")
	}
	if undoProcessElevated() {
		t.Skip("an elevated session leaves every copy to a child, so there is no gain to measure")
	}
	stateDir := t.TempDir()
	work := t.TempDir()
	src := filepath.Join(work, "src-10k.bin")
	payload := bytes.Repeat([]byte("SPEED10KB-"), 1024) // 10,240 bytes
	if len(payload) != 10*1024 {
		t.Fatalf("unexpected payload size %d", len(payload))
	}
	if err := os.WriteFile(src, payload, 0o644); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(filedoExe, "engine", "serve", "--idle-timeout", "60s")
	cmd.Env = append(os.Environ(), statedir.EnvOverride+"="+stateDir)
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var errBuf bytes.Buffer
	cmd.Stderr = &errBuf
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	sc := bufio.NewScanner(out)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)

	runOneShot := func(dst string) time.Duration {
		t.Helper()
		c := exec.Command(filedoExe, "copy", src, dst, "--json", "nohist")
		c.Env = append(os.Environ(), statedir.EnvOverride+"="+stateDir)
		start := time.Now()
		res, err := c.Output()
		dur := time.Since(start)
		if err != nil {
			t.Fatalf("one-shot copy failed: %v (out=%s)", err, res)
		}
		var ans struct {
			ExitCode int `json:"exitCode"`
		}
		trimmed := bytes.TrimSpace(res)
		if i := bytes.LastIndexByte(trimmed, '\n'); i >= 0 {
			trimmed = bytes.TrimSpace(trimmed[i+1:])
		}
		if err := json.Unmarshal(trimmed, &ans); err != nil || ans.ExitCode != 0 {
			t.Fatalf("one-shot bad answer: err=%v ans=%+v raw=%s", err, ans, res)
		}
		return dur
	}

	runSession := func(id, dst string) time.Duration {
		t.Helper()
		req, err := json.Marshal(map[string]interface{}{
			"schemaVersion": 1,
			"kind":          "call",
			"requestId":     id,
			"argv":          []string{"copy", src, dst, "--json", "nohist"},
		})
		if err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		if _, err := outWriteLine(in, req); err != nil {
			t.Fatal(err)
		}
		if !sc.Scan() {
			t.Fatalf("session closed early on %s: err=%v stderr=%s", id, sc.Err(), errBuf.String())
		}
		dur := time.Since(start)
		fr, err := engineclient.ParseNDJSONFrame(sc.Bytes())
		if err != nil || fr.RequestID != id || fr.Result == nil || fr.Result.ExitCode != 0 {
			t.Fatalf("session bad frame on %s: err=%v frame=%+v raw=%s", id, err, fr, sc.Text())
		}
		return dur
	}

	verifyAndRemove := func(dst string) {
		t.Helper()
		info, err := os.Stat(dst)
		if err != nil || info.Size() != int64(len(payload)) {
			t.Fatalf("copied %s mismatch: info=%v err=%v", dst, info, err)
		}
		if err := os.Remove(dst); err != nil {
			t.Fatal(err)
		}
	}

	dstOne := filepath.Join(work, "dst-one.bin")
	dstSes := filepath.Join(work, "dst-ses.bin")

	// Warmup pairs.
	for i := 0; i < 3; i++ {
		_ = runOneShot(dstOne)
		verifyAndRemove(dstOne)
		_ = runSession(fmt.Sprintf("w-%d", i), dstSes)
		verifyAndRemove(dstSes)
	}

	const runs = 100
	oneShot := make([]time.Duration, runs)
	session := make([]time.Duration, runs)
	for i := 0; i < runs; i++ {
		if i%2 == 0 {
			oneShot[i] = runOneShot(dstOne)
			verifyAndRemove(dstOne)
			session[i] = runSession(fmt.Sprintf("r-%d", i), dstSes)
			verifyAndRemove(dstSes)
		} else {
			session[i] = runSession(fmt.Sprintf("r-%d", i), dstSes)
			verifyAndRemove(dstSes)
			oneShot[i] = runOneShot(dstOne)
			verifyAndRemove(dstOne)
		}
	}

	_ = in.Close()
	if err := cmd.Wait(); err != nil {
		t.Fatalf("engine serve exit err: %v (stderr=%s)", err, errBuf.String())
	}

	for _, hf := range []string{"history.json", historyPendingName} {
		if _, err := os.Stat(filepath.Join(stateDir, hf)); !os.IsNotExist(err) {
			t.Fatalf("latency run unexpectedly wrote %s (err=%v)", hf, err)
		}
	}

	sort.Slice(oneShot, func(i, j int) bool { return oneShot[i] < oneShot[j] })
	sort.Slice(session, func(i, j int) bool { return session[i] < session[j] })
	medianOne := (oneShot[runs/2-1] + oneShot[runs/2]) / 2
	medianSes := (session[runs/2-1] + session[runs/2]) / 2
	pct := float64(medianSes) * 100 / float64(medianOne)
	t.Logf("100 interleaved 10 KB copy runs: one-shot median=%v, session median=%v (%.1f%% of one-shot)", medianOne, medianSes, pct)

	if medianSes > medianOne*40/100 {
		t.Fatalf("session copy median (%v) exceeded 40%% of one-shot median (%v): %.1f%%", medianSes, medianOne, pct)
	}
}

func mustMarshalJSON(t *testing.T, v interface{}) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
