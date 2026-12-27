package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"filedo/statedir"
)

// FILEDO-0413: many sources and a list file of items.

func manyIsolate(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv(statedir.EnvOverride, filepath.Join(dir, "state"))
	t.Chdir(dir)
	return dir
}

// manyDispatch runs one filedo command in-process with --json and returns its
// answer line and exit code.
func manyDispatch(t *testing.T, rawArgs ...string) (machineAnswer, int) {
	t.Helper()
	var buf bytes.Buffer
	savedMode, savedOut, savedNoHist := jsonOutputMode, jsonAnswerOut, noHistoryFlag
	savedInterrupt, savedCopy, savedDry := globalInterruptHandler, snapshotCopyFlags(), currentDryRun
	defer func() {
		jsonOutputMode, jsonAnswerOut, noHistoryFlag = savedMode, savedOut, savedNoHist
		globalInterruptHandler = savedInterrupt
		restoreCopyFlags(savedCopy)
		currentDryRun = savedDry
		resetRunOutcome()
	}()
	resetRunOutcome()
	globalInterruptHandler = NewInterruptHandler()
	noHistoryFlag = true
	restoreCopyFlags(copyFlagsSnapshot{})
	currentDryRun = DryRunOptions{}
	// --json goes before "--": what follows it belongs to the program `run` starts.
	at := slices.Index(rawArgs, "--")
	if at < 0 {
		at = len(rawArgs)
	}
	argv := append([]string{"filedo.exe"}, slices.Insert(slices.Clone(rawArgs), at, "--json")...)
	args, _, _, _, _, jsonMode, jsonErr := extractGlobalFlags(argv)
	if jsonErr != nil {
		t.Fatalf("flags: %v", jsonErr)
	}
	jsonOutputMode = jsonMode
	jsonAnswerOut = &buf
	hl := NewHistoryLogger(args)
	dispatchLine(args[1:], hl, false)
	finishRun()
	code := globalExitCode
	raw := strings.TrimSpace(buf.String())
	var ans machineAnswer
	if err := json.Unmarshal([]byte(raw), &ans); err != nil {
		t.Fatalf("args %v: answer %q: %v", rawArgs, raw, err)
	}
	if ans.ExitCode != code {
		t.Fatalf("args %v: json exitCode %d, process %d", rawArgs, ans.ExitCode, code)
	}
	return ans, code
}

func manyWrite(t *testing.T, p, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func manyRead(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read %s: %v", p, err)
	}
	return string(b)
}

func TestCopyManySourcesIntoOneFolder(t *testing.T) {
	wd := manyIsolate(t)
	a := filepath.Join(wd, "src", "a.txt")
	b := filepath.Join(wd, "src", "b.txt")
	tree := filepath.Join(wd, "src", "tree")
	manyWrite(t, a, "alpha")
	manyWrite(t, b, "bravo")
	manyWrite(t, filepath.Join(tree, "inner", "c.txt"), "charlie")
	dst := filepath.Join(wd, "dst")

	ans, code := manyDispatch(t, "copy", a, b, tree, dst)
	if code != 0 {
		t.Fatalf("exit %d: %+v", code, ans)
	}
	if got := manyRead(t, filepath.Join(dst, "a.txt")); got != "alpha" {
		t.Fatalf("a.txt = %q", got)
	}
	if got := manyRead(t, filepath.Join(dst, "b.txt")); got != "bravo" {
		t.Fatalf("b.txt = %q", got)
	}
	if got := manyRead(t, filepath.Join(dst, "tree", "inner", "c.txt")); got != "charlie" {
		t.Fatalf("tree/inner/c.txt = %q", got)
	}
	if fmt.Sprint(ans.Numbers["itemsCopied"]) != "3" {
		t.Fatalf("itemsCopied = %v", ans.Numbers["itemsCopied"])
	}
	// Two paths keep the classic meaning: the folder's content goes into dst.
	dst2 := filepath.Join(wd, "dst2")
	if _, code := manyDispatch(t, "copy", tree, dst2); code != 0 {
		t.Fatalf("classic copy exit %d", code)
	}
	if _, err := os.Stat(filepath.Join(dst2, "inner", "c.txt")); err != nil {
		t.Fatalf("classic two-path copy changed meaning: %v", err)
	}
}

// manyFiles writes n small files under wd\src and a list file naming them:
// half absolute with CRLF, half relative, quoted, padded and between blank
// lines, behind a UTF-8 BOM.
func manyFiles(t *testing.T, wd string, n int) (string, []string) {
	t.Helper()
	var list strings.Builder
	list.WriteString("\uFEFF")
	var paths []string
	for i := 0; i < n; i++ {
		p := filepath.Join(wd, "src", fmt.Sprintf("f%04d.txt", i))
		manyWrite(t, p, fmt.Sprintf("body %d", i))
		paths = append(paths, p)
		if i%2 == 0 {
			fmt.Fprintf(&list, "%s\r\n", p)
		} else {
			fmt.Fprintf(&list, "\n  \"src\\f%04d.txt\"  \n", i)
		}
	}
	lst := filepath.Join(wd, "items.txt")
	manyWrite(t, lst, list.String())
	return lst, paths
}

// A 2,000-line list file is one run: the copy takes all 2,000 items through
// the many-source path (a dry run, nothing written), and every line - BOM,
// CRLF, relative, quoted, padded - reads back as the absolute path it names.
func TestItemsFromListOf2000Lines(t *testing.T) {
	wd := manyIsolate(t)
	lst, paths := manyFiles(t, wd, 2000)
	if lines := strings.Count(manyRead(t, lst), "\n"); lines < 2000 {
		t.Fatalf("the list has %d lines", lines)
	}
	dst := filepath.Join(wd, "dst")
	ans, code := manyDispatch(t, "copy", "--items-from", lst, dst, "--dry-run")
	if code != 0 {
		t.Fatalf("copy --dry-run exit %d: %+v", code, ans)
	}
	if fmt.Sprint(ans.Numbers["items"]) != "2000" || fmt.Sprint(ans.Numbers["itemsCopied"]) != "2000" {
		t.Fatalf("numbers = %v, want 2000 items", ans.Numbers)
	}
	if preview, ok := ans.Data["preview"].([]interface{}); !ok || len(preview) != maxDryRunPreviewItems {
		t.Fatalf("preview len = %d (ok=%v), want %d", len(preview), ok, maxDryRunPreviewItems)
	}
	if fmt.Sprint(ans.Data["previewTotal"]) != "2000" || ans.Data["previewTruncated"] != true {
		t.Fatalf("preview totals = total:%v truncated:%v, want 2000/true", ans.Data["previewTotal"], ans.Data["previewTruncated"])
	}
	if _, err := os.Stat(dst); !os.IsNotExist(err) {
		t.Fatalf("a dry run created the destination")
	}
	items, err := readItemsFile(lst)
	if err != nil || len(items) != len(paths) {
		t.Fatalf("readItemsFile: %d items, err %v; want %d", len(items), err, len(paths))
	}
	for i := range paths {
		if !strings.EqualFold(items[i], paths[i]) {
			t.Fatalf("item %d = %q, want %q", i, items[i], paths[i])
		}
	}
}

// Every item of a many-source copy lands in one undo run, and that one undo
// removes everything the copy created.
func TestCopyManyIsOneUndoRun(t *testing.T) {
	wd := manyIsolate(t)
	lst, _ := manyFiles(t, wd, 200)
	tree := filepath.Join(wd, "tree")
	manyWrite(t, filepath.Join(tree, "deep", "x.txt"), "x")
	dst := filepath.Join(wd, "dst")

	ans, code := manyDispatch(t, "copy", "--items-from", lst, dst)
	if code != 0 {
		t.Fatalf("exit %d: %+v", code, ans)
	}
	if got := manyRead(t, filepath.Join(dst, "f0199.txt")); got != "body 199" {
		t.Fatalf("f0199.txt = %q", got)
	}
	if ans.Undo == nil || ans.Undo.RunID <= 0 {
		t.Fatalf("no undo run in the answer: %+v", ans.Undo)
	}
	runs, _ := os.ReadDir(filepath.Join(wd, "state", "undo"))
	journals := 0
	for _, e := range runs {
		if strings.HasPrefix(e.Name(), "run-") {
			journals++
		}
	}
	if journals != 1 {
		t.Fatalf("200 items opened %d undo runs, want 1", journals)
	}
	if _, code := manyDispatch(t, "undo", fmt.Sprint(ans.Undo.RunID)); code != 0 {
		t.Fatalf("undo exit %d", code)
	}
	if left, _ := os.ReadDir(dst); len(left) != 0 {
		t.Fatalf("one undo left %d item(s) in the destination", len(left))
	}
}

func TestCopyManyStopAndResumeCopiesNothingTwice(t *testing.T) {
	defer func(was int64) { copyManySmall = was }(copyManySmall)
	copyManySmall = -1 // every file on its own, as a large one is
	wd := manyIsolate(t)
	var sources []string
	for i := 0; i < 5; i++ {
		p := filepath.Join(wd, "src", fmt.Sprintf("s%d.txt", i))
		manyWrite(t, p, fmt.Sprintf("s%d", i))
		sources = append(sources, p)
	}
	dst := filepath.Join(wd, "dst")
	realRun := func(s, d string, x []string) error {
		return runTwoPathCopy("copy", s, d, x, handleAutoCopyCommand)
	}
	pass := func(resume bool, stopAfter int) []string {
		var seen []string
		savedInterrupt, savedResume := globalInterruptHandler, activeResume()
		defer func() {
			globalInterruptHandler = savedInterrupt
			setActiveResume(savedResume)
			resetRunOutcome()
		}()
		resetRunOutcome()
		globalInterruptHandler = NewInterruptHandler()
		setActiveResume(ResumeOptions{Resume: resume, Explicit: resume})
		beginRun(runActs, "auto-copy", "", nil)
		_ = runCopyMany("copy", "auto-copy", func(s, d string, x []string) error {
			seen = append(seen, filepath.Base(s))
			err := realRun(s, d, x)
			if len(seen) == stopAfter {
				globalInterruptHandler.Interrupt()
			}
			return err
		}, sources, dst, nil)
		finishRun()
		return seen
	}
	first := pass(false, 2)
	if len(first) != 2 {
		t.Fatalf("first pass ran %v, want 2 items before the stop", first)
	}
	// The stop after item 2 lands before item 2 is marked done, so it is the
	// one item the resume repeats; the engine skips its identical file.
	second := pass(true, -1)
	if strings.Join(second, ",") != "s1.txt,s2.txt,s3.txt,s4.txt" {
		t.Fatalf("resume ran %v, want s1..s4 (s0 finished before the stop)", second)
	}
	for i := 0; i < 5; i++ {
		if got := manyRead(t, filepath.Join(dst, fmt.Sprintf("s%d.txt", i))); got != fmt.Sprintf("s%d", i) {
			t.Fatalf("s%d.txt = %q", i, got)
		}
	}
	third := pass(true, -1)
	if len(third) != 5 {
		t.Fatalf("after a finished run the checkpoint must be gone; a third run saw %v", third)
	}
}

// Small new files go together, before the folders of the list (FILEDO-1206); a
// stop in the folders must not copy the files again.
func TestCopyManyResumeKeepsFilesCopiedTogether(t *testing.T) {
	wd := manyIsolate(t)
	var sources []string
	for _, n := range []string{"s0.txt", "s1.txt", `f0\x`, `f1\x`} {
		manyWrite(t, filepath.Join(wd, "src", n), n)
		sources = append(sources, filepath.Join(wd, "src", strings.TrimSuffix(n, `\x`)))
	}
	dst := filepath.Join(wd, "dst")
	pass := func(resume bool, stopAfter int) (seen []string) {
		savedInterrupt, savedResume := globalInterruptHandler, activeResume()
		defer func() {
			globalInterruptHandler = savedInterrupt
			setActiveResume(savedResume)
			resetRunOutcome()
		}()
		resetRunOutcome()
		globalInterruptHandler = NewInterruptHandler()
		setActiveResume(ResumeOptions{Resume: resume, Explicit: resume})
		beginRun(runActs, "auto-copy", "", nil)
		_ = runCopyMany("copy", "auto-copy", func(s, d string, x []string) error {
			seen = append(seen, filepath.Base(s))
			err := runTwoPathCopy("copy", s, d, x, handleAutoCopyCommand)
			if len(seen) == stopAfter {
				globalInterruptHandler.Interrupt()
			}
			return err
		}, sources, dst, nil)
		finishRun()
		return seen
	}
	if got := strings.Join(pass(false, 1), ","); got != "f0" {
		t.Fatalf("first pass ran %s on their own, want f0", got)
	}
	if got := strings.Join(pass(true, -1), ","); got != "f0,f1" {
		t.Fatalf("resume ran %s, want f0,f1", got)
	}
	for _, n := range []string{"s0.txt", "s1.txt", `f0\x`, `f1\x`} {
		if got := manyRead(t, filepath.Join(dst, n)); got != n {
			t.Errorf("%s = %q", n, got)
		}
	}
}

func TestCopyManyRefusedAndMissingListedOthersCopied(t *testing.T) {
	wd := manyIsolate(t)
	a := filepath.Join(wd, "one", "same.txt")
	b := filepath.Join(wd, "two", "same.txt")
	c := filepath.Join(wd, "c.txt")
	manyWrite(t, a, "first")
	manyWrite(t, b, "second")
	manyWrite(t, c, "c")
	missing := filepath.Join(wd, "gone.txt")
	lst := filepath.Join(wd, "l.txt")
	manyWrite(t, lst, strings.Join([]string{a, missing, b, c}, "\n"))
	dst := filepath.Join(wd, "dst")

	ans, code := manyDispatch(t, "copy", "--items-from", lst, dst)
	if code == 0 {
		t.Fatalf("a refused and a missing item still exited 0: %+v", ans)
	}
	if got := manyRead(t, filepath.Join(dst, "same.txt")); got != "first" {
		t.Fatalf("same.txt = %q, want the first item's", got)
	}
	if got := manyRead(t, filepath.Join(dst, "c.txt")); got != "c" {
		t.Fatalf("c.txt = %q", got)
	}
	kinds := map[string]string{}
	for _, it := range ans.Items {
		kinds[it.Kind] = it.Path
	}
	if !strings.EqualFold(kinds["missing"], missing) || !strings.EqualFold(kinds["refused"], b) {
		t.Fatalf("items = %+v, want missing %s and refused %s", ans.Items, missing, b)
	}
}

func TestItemsFromRefusals(t *testing.T) {
	wd := manyIsolate(t)
	empty := filepath.Join(wd, "empty.txt")
	manyWrite(t, empty, "\r\n  \r\n")
	if _, code := manyDispatch(t, "copy", "--items-from", empty, filepath.Join(wd, "d")); code != 10 {
		t.Fatalf("empty list exit %d, want 10", code)
	}
	if _, code := manyDispatch(t, "delete", "--items-from", filepath.Join(wd, "nope.txt")); code != 11 {
		t.Fatalf("missing list exit %d, want 11", code)
	}
	one := filepath.Join(wd, "one.txt")
	manyWrite(t, one, one+"\n")
	if _, code := manyDispatch(t, "compare", "--items-from", one, wd); code != 10 {
		t.Fatalf("compare with a list exit %d, want 10", code)
	}
	if _, code := manyDispatch(t, "copy", "--items-from", one); code != 10 {
		t.Fatalf("copy with a list and no destination exit %d, want 10", code)
	}
}

func TestDeleteItemsFromRemovesEveryItem(t *testing.T) {
	wd := manyIsolate(t)
	var lines []string
	for i := 0; i < 2000; i++ {
		p := filepath.Join(wd, fmt.Sprintf("d%d.txt", i))
		manyWrite(t, p, "x")
		lines = append(lines, p)
	}
	lst := filepath.Join(wd, "del.txt")
	manyWrite(t, lst, strings.Join(lines, "\n"))
	started := time.Now()
	ans, code := manyDispatch(t, "delete", "--items-from", lst, "--permanent", "--yes")
	elapsed := time.Since(started)
	if code != 0 {
		t.Fatalf("delete exit %d: %+v", code, ans)
	}
	for _, p := range lines {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("%s survived the delete", p)
		}
	}
	if elapsed >= 5*time.Second {
		t.Fatalf("deleting %d files took %s, want less than 5s", len(lines), elapsed)
	}
}

func TestDeleteProtectionRefreshesBetweenRuns(t *testing.T) {
	wd := manyIsolate(t)
	first := filepath.Join(wd, "first-temp")
	second := filepath.Join(wd, "second-temp")
	manyWrite(t, filepath.Join(first, "keep.txt"), "first")
	manyWrite(t, filepath.Join(second, "keep.txt"), "second")
	t.Setenv("TEMP", first)
	if _, code := manyDispatch(t, "delete", second, "--permanent", "--yes", "--dry-run"); code != 0 {
		t.Fatalf("ordinary folder refused: exit %d", code)
	}
	lst := filepath.Join(wd, "protected-list.txt")
	manyWrite(t, lst, second+"\n"+first+"\n")
	if ans, code := manyDispatch(t, "delete", "--items-from", lst, "--permanent", "--yes", "--dry-run"); code != 12 || !selectHasItem(selectItemKinds(ans), "refused", first) {
		t.Fatalf("TEMP after an ordinary item: exit %d, answer %+v", code, ans)
	}
	t.Setenv("TEMP", second)
	if _, code := manyDispatch(t, "delete", second, "--permanent", "--yes", "--dry-run"); code != 12 {
		t.Fatalf("new TEMP folder: exit %d, want 12", code)
	}
}

// FILEDO-0751: --keep-tree recreates each file's path relative to the base
// root under the destination, byte-exact, while the same selection without
// the flag copies exactly as today (flat, one name per file).
func TestCopyKeepTreeRecreatesStructure(t *testing.T) {
	wd := manyIsolate(t)
	x := filepath.Join(wd, "src", "a", "x.txt")
	y := filepath.Join(wd, "src", "a", "b", "y.txt")
	c := filepath.Join(wd, "src", "c.txt")
	manyWrite(t, x, "ex")
	manyWrite(t, y, "why")
	manyWrite(t, c, "see")
	lst := filepath.Join(wd, "l.txt")
	manyWrite(t, lst, strings.Join([]string{x, y, c}, "\n"))
	dst := filepath.Join(wd, "dst")

	ans, code := manyDispatch(t, "copy", "--items-from", lst, dst, "--keep-tree")
	if code != 0 {
		t.Fatalf("keep-tree exit %d: %+v", code, ans)
	}
	if got := manyRead(t, filepath.Join(dst, "a", "x.txt")); got != "ex" {
		t.Fatalf("a/x.txt = %q, want ex", got)
	}
	if got := manyRead(t, filepath.Join(dst, "a", "b", "y.txt")); got != "why" {
		t.Fatalf("a/b/y.txt = %q, want why", got)
	}
	if got := manyRead(t, filepath.Join(dst, "c.txt")); got != "see" {
		t.Fatalf("c.txt = %q, want see", got)
	}
	if fmt.Sprint(ans.Numbers["itemsCopied"]) != "3" {
		t.Fatalf("itemsCopied = %v, want 3", ans.Numbers)
	}

	flat := filepath.Join(wd, "flat")
	if _, code := manyDispatch(t, "copy", "--items-from", lst, flat); code != 0 {
		t.Fatalf("flat exit %d", code)
	}
	for _, want := range []string{"x.txt", "y.txt", "c.txt"} {
		if _, err := os.Stat(filepath.Join(flat, want)); err != nil {
			t.Fatalf("flat copy lacks %s: %v", want, err)
		}
	}
	if _, err := os.Stat(filepath.Join(flat, "a")); !os.IsNotExist(err) {
		t.Fatalf("flat copy recreated structure without --keep-tree")
	}
}

// FILEDO-0751: an explicit base root scopes the tree; a source outside it is
// refused with the cause named while the rest is copied.
func TestCopyKeepTreeRefusesOutsideBase(t *testing.T) {
	wd := manyIsolate(t)
	in1 := filepath.Join(wd, "base", "in1.txt")
	in2 := filepath.Join(wd, "base", "sub", "in2.txt")
	out := filepath.Join(wd, "other.txt")
	manyWrite(t, in1, "one")
	manyWrite(t, in2, "two")
	manyWrite(t, out, "out")
	lst := filepath.Join(wd, "l.txt")
	manyWrite(t, lst, strings.Join([]string{in1, in2, out}, "\n"))
	dst := filepath.Join(wd, "dst")

	ans, code := manyDispatch(t, "copy", "--items-from", lst, dst, "--keep-tree", "--base-root", filepath.Join(wd, "base"))
	if code == 0 {
		t.Fatalf("an outside-base source still exited 0: %+v", ans)
	}
	if got := manyRead(t, filepath.Join(dst, "in1.txt")); got != "one" {
		t.Fatalf("in1.txt = %q, want one", got)
	}
	if got := manyRead(t, filepath.Join(dst, "sub", "in2.txt")); got != "two" {
		t.Fatalf("sub/in2.txt = %q, want two", got)
	}
	found := false
	for _, it := range ans.Items {
		if it.Kind == "refused" && strings.EqualFold(it.Path, out) {
			found = true
		}
	}
	if !found {
		t.Fatalf("no refused item for %s: %+v", out, ans.Items)
	}
}

// FILEDO-0751: a junction source is refused with the cause named (links are
// never followed), and two list lines landing on one target collide with the
// existing collision wording.
func TestCopyKeepTreeRefusesLinkAndCollision(t *testing.T) {
	wd := manyIsolate(t)
	real := filepath.Join(wd, "real")
	manyWrite(t, filepath.Join(real, "a.txt"), "a")
	link := filepath.Join(wd, "ext")
	makeJunction(t, link, real)
	viaLink := filepath.Join(link, "a.txt")
	dup := filepath.Join(real, "a.txt")
	lst := filepath.Join(wd, "l.txt")
	manyWrite(t, lst, strings.Join([]string{filepath.Join(real, "a.txt"), link, viaLink, dup}, "\n"))
	dst := filepath.Join(wd, "dst")

	ans, code := manyDispatch(t, "copy", "--items-from", lst, dst, "--keep-tree", "--base-root", wd)
	if code == 0 {
		t.Fatalf("a link and a collision still exited 0: %+v", ans)
	}
	if got := manyRead(t, filepath.Join(dst, "real", "a.txt")); got != "a" {
		t.Fatalf("real/a.txt = %q, want a", got)
	}
	refused := map[string]bool{}
	for _, it := range ans.Items {
		if it.Kind == "refused" {
			refused[strings.ToLower(it.Path)] = true
		}
	}
	if !refused[strings.ToLower(link)] {
		t.Fatalf("no refused item for the junction %s: %+v", link, ans.Items)
	}
	if !refused[strings.ToLower(viaLink)] {
		t.Fatalf("no refused item for the file behind junction %s: %+v", viaLink, ans.Items)
	}
	if !refused[strings.ToLower(dup)] {
		t.Fatalf("no refused item for the colliding duplicate %s: %+v", dup, ans.Items)
	}
}

// FILEDO-0751: the flag pair is a many-source mode with a folder base - a
// single source, a lone --base-root, and a non-folder base are usage errors.
func TestCopyKeepTreeUsage(t *testing.T) {
	wd := manyIsolate(t)
	src := filepath.Join(wd, "a.txt")
	manyWrite(t, src, "a")
	dst := filepath.Join(wd, "dst")
	if _, code := manyDispatch(t, "copy", src, dst, "--keep-tree"); code != 10 {
		t.Fatalf("single-source --keep-tree exit %d, want 10", code)
	}
	lst := filepath.Join(wd, "l.txt")
	manyWrite(t, lst, src+"\n")
	if _, code := manyDispatch(t, "copy", "--items-from", lst, dst, "--base-root", wd); code != 10 {
		t.Fatalf("lone --base-root exit %d, want 10", code)
	}
	if _, code := manyDispatch(t, "copy", "--items-from", lst, dst, "--keep-tree", "--base-root", src); code != 10 {
		t.Fatalf("file --base-root exit %d, want 10", code)
	}
}

// FILEDO-0809: a many-source copy answers with the whole call's counters, not
// the last item's, and the classic single-source answer keeps its shape.
func TestCopyManyNumbersSumAcrossItems(t *testing.T) {
	wd := manyIsolate(t)
	a := filepath.Join(wd, "a.txt")
	b := filepath.Join(wd, "b.txt")
	c := filepath.Join(wd, "c.txt")
	manyWrite(t, a, "alpha")
	manyWrite(t, b, "bravo")
	manyWrite(t, c, "charlie")
	dst := filepath.Join(wd, "dst")
	want := func(ans machineAnswer, key, want string) {
		t.Helper()
		if got := fmt.Sprint(ans.Numbers[key]); got != want {
			t.Fatalf("%s = %v, want %s", key, ans.Numbers[key], want)
		}
	}

	// Three items in one call: the answer carries the sum of their counters.
	ans, code := manyDispatch(t, "copy", a, b, c, dst)
	if code != 0 {
		t.Fatalf("exit %d: %+v", code, ans)
	}
	want(ans, "copiedFiles", "3")
	want(ans, "copiedBytes", "17")
	want(ans, "itemsCopied", "3")

	// A missing item leaves the others' aggregate and the item counts intact.
	missing := filepath.Join(wd, "gone.txt")
	dstMiss := filepath.Join(wd, "dst-miss")
	ans, code = manyDispatch(t, "copy", a, missing, c, dstMiss)
	if code != 11 {
		t.Fatalf("missing-item exit %d, want 11: %+v", code, ans)
	}
	want(ans, "copiedFiles", "2")
	want(ans, "copiedBytes", "12")
	want(ans, "itemsCopied", "2")
	want(ans, "itemsMissing", "1")

	// A repeat copies nothing and the skip counter is the sum too.
	ans, code = manyDispatch(t, "copy", a, b, c, dst)
	if code != 0 {
		t.Fatalf("repeat exit %d: %+v", code, ans)
	}
	want(ans, "copiedFiles", "0")
	want(ans, "copiedBytes", "0")
	want(ans, "alreadyThereFiles", "3")

	// The classic two-path copy keeps its own answer: one file, its bytes.
	dst2 := filepath.Join(wd, "dst2")
	ans, code = manyDispatch(t, "copy", a, dst2)
	if code != 0 {
		t.Fatalf("classic copy exit %d: %+v", code, ans)
	}
	want(ans, "copiedFiles", "1")
	want(ans, "copiedBytes", "5")
}

// A * or ? in a source means what it means to move and delete (FILEDO-1205).
func TestCopyTakesWildcardSources(t *testing.T) {
	wd := manyIsolate(t)
	src, dst := filepath.Join(wd, "src"), filepath.Join(wd, "dst")
	for _, n := range []string{"a.png", "b.png", "c.txt", filepath.Join("deep.png", "in.txt"), filepath.Join("sub", "d.png")} {
		manyWrite(t, filepath.Join(src, n), n)
	}
	want := func(step string, names ...string) {
		t.Helper()
		var got []string
		_ = filepath.Walk(dst, func(p string, info os.FileInfo, err error) error {
			if err == nil && !info.IsDir() {
				rel, _ := filepath.Rel(dst, p)
				got = append(got, filepath.ToSlash(rel))
			}
			return nil
		})
		if strings.Join(got, " ") != strings.Join(names, " ") {
			t.Errorf("%s: %q, want %q", step, got, names)
		}
		_ = os.RemoveAll(dst)
	}
	for _, verb := range []string{"copy", "fastcopy"} {
		if ans, code := manyDispatch(t, verb, filepath.Join(src, "*.png"), dst); code != 0 {
			t.Fatalf("%s exit %d: %+v", verb, code, ans)
		}
		want(verb, "a.png", "b.png", "deep.png/in.txt")
	}
	if ans, code := manyDispatch(t, "copy", filepath.Join(src, "?.txt"), filepath.Join(src, "a.png"), dst, "replace"); code != 0 {
		t.Fatalf("a mask and a path: exit %d: %+v", code, ans)
	}
	want("a mask and a path", "a.png", "c.txt")
	if ans, code := manyDispatch(t, "copy", filepath.Join(src, "c*"), dst); code != 0 {
		t.Fatalf("one match: exit %d: %+v", code, ans)
	}
	want("one match goes into the folder", "c.txt")
	if ans, code := manyDispatch(t, "copy", filepath.Join(src, "*.zz"), dst); code != 11 || ans.Reason != "target-missing" {
		t.Errorf("no match: exit %d, %+v", code, ans)
	}
	if ans, code := manyDispatch(t, "copy", filepath.Join(src, "*.png"), filepath.Join(wd, "d*")); code != 10 {
		t.Errorf("a mask in the destination: exit %d, %+v", code, ans)
	}
	want("refused calls write nothing")
}

// FILEDO-1207: the pattern under x[1] took the files of x1.
func TestBracketsInAPatternAreLetters(t *testing.T) {
	for verb, args := range map[string][]string{"delete": {"--yes"}, "move": {"dst", "--yes"}, "copy": {"dst"},
		"touch": {"--date", "2001-02-03 04:05:06"}} {
		t.Run(verb, func(t *testing.T) {
			wd := manyIsolate(t)
			right, wrong := filepath.Join(wd, "x[1]", "a.txt"), filepath.Join(wd, "x1", "b.txt")
			manyWrite(t, right, "body")
			manyWrite(t, wrong, "body")
			before, err := os.Stat(wrong)
			if err != nil {
				t.Fatal(err)
			}
			ans, code := manyDispatch(t, append([]string{verb, filepath.Join(wd, "x[1]", "*.txt")}, args...)...)
			if code != 0 {
				t.Fatalf("exit %d: %+v", code, ans)
			}
			after, err := os.Stat(wrong)
			if err != nil || manyRead(t, wrong) != "body" || !after.ModTime().Equal(before.ModTime()) {
				t.Errorf("the file of x1 was touched: %v", err)
			}
			if _, err := os.Stat(filepath.Join(wd, "dst", "b.txt")); err == nil {
				t.Error("the file of x1 was taken")
			}
			if _, err := os.Stat(right); (err != nil) != (verb == "delete" || verb == "move") {
				t.Errorf("the file of x[1]: %v", err)
			}
		})
	}
}

// *.jpg took a.jpg and left IMG.JPG, with the verdict Done.
func TestPatternsIgnoreCase(t *testing.T) {
	for _, args := range [][]string{{"delete", "*.jpg", "--yes"}, {"move", "*.jpg", "dst", "--yes"}, {"copy", "*.jpg", "dst"}} {
		t.Run(args[0], func(t *testing.T) {
			wd := manyIsolate(t)
			t.Chdir(wd)
			manyWrite(t, filepath.Join(wd, "a.jpg"), "1")
			manyWrite(t, filepath.Join(wd, "IMG.JPG"), "2")
			if ans, code := manyDispatch(t, args...); code != 0 {
				t.Fatalf("exit %d: %+v", code, ans)
			}
			for _, n := range []string{"a.jpg", "IMG.JPG"} {
				if _, err := os.Stat(filepath.Join(wd, n)); (err == nil) != (args[0] == "copy") {
					t.Errorf("%s was not taken: %v", n, err)
				}
				if _, err := os.Stat(filepath.Join(wd, "dst", n)); (err == nil) != (args[0] != "delete") {
					t.Errorf("dst\\%s: %v", n, err)
				}
			}
		})
	}
}

// FILEDO-1223: archive asks for `to`, so callers write it for copy too.
func TestCopyListTakesTheWordTo(t *testing.T) {
	wd := manyIsolate(t)
	t.Chdir(wd)
	manyWrite(t, "a.txt", "1")
	manyWrite(t, "l.txt", "a.txt\n")
	if ans, code := manyDispatch(t, "copy", "--items-from", "l.txt", "to", "dst", "--keep-tree"); code != 0 {
		t.Fatalf("exit %d: %+v", code, ans)
	}
	manyWrite(t, "to", "2")
	if ans, code := manyDispatch(t, "copy", "--items-from", "l.txt", "to", "dst2"); code != 0 {
		t.Fatalf("exit %d: %+v", code, ans)
	}
	for _, p := range []string{`dst\a.txt`, `dst2\a.txt`, `dst2\to`} {
		if _, err := os.Stat(p); err != nil {
			t.Error(err)
		}
	}
	if _, err := os.Stat(`dst\to`); err == nil {
		t.Error("the word to was copied")
	}
}

// FILEDO-1436: many-source copy --dry-run aggregates preview paths and planned totals.
func TestCopyManyDryRunPreview(t *testing.T) {
	wd := manyIsolate(t)
	a := filepath.Join(wd, "a.txt")
	b := filepath.Join(wd, "b.txt")
	dst := filepath.Join(wd, "dst")
	manyWrite(t, a, "alpha")
	manyWrite(t, b, "bravo!")
	ans, code := manyDispatch(t, "copy", a, b, dst, "--dry-run")
	if code != 0 {
		t.Fatalf("copy many dry-run exit %d: %+v", code, ans)
	}
	if ans.Data["dryRun"] != true || !strings.EqualFold(fmt.Sprint(ans.Data["destination"]), dst) {
		t.Fatalf("data = %+v, want dryRun=true destination=%s", ans.Data, dst)
	}
	if fmt.Sprint(ans.Numbers["plannedFiles"]) != "2" || fmt.Sprint(ans.Numbers["plannedBytes"]) != "11" {
		t.Fatalf("numbers = %+v, want plannedFiles=2 plannedBytes=11", ans.Numbers)
	}
	preview, ok := ans.Data["preview"].([]interface{})
	if !ok || len(preview) != 2 || fmt.Sprint(ans.Data["previewTotal"]) != "2" || ans.Data["previewTruncated"] != false {
		t.Fatalf("preview = %+v (total=%v trunc=%v)", ans.Data["preview"], ans.Data["previewTotal"], ans.Data["previewTruncated"])
	}
	wantDsts := []string{filepath.Join(dst, "a.txt"), filepath.Join(dst, "b.txt")}
	for i, want := range wantDsts {
		got := fmt.Sprint(preview[i].(map[string]interface{})["destination"])
		if !strings.EqualFold(got, want) {
			t.Errorf("preview[%d].destination = %q, want %q", i, got, want)
		}
	}
	if _, err := os.Stat(dst); !os.IsNotExist(err) {
		t.Fatalf("dry-run created %s", dst)
	}
}

// FILEDO-1736: single-file copy --verified emits data.sha256, data.algorithm
// and data.sizeBytes matching filedo hash; without --verified, for folders, and
// for many-item copies those fields are omitted.
func TestCopyVerifiedAnswerHash(t *testing.T) {
	wd := manyIsolate(t)
	src := filepath.Join(wd, "one.txt")
	body := "hello verified copy"
	manyWrite(t, src, body)

	hashAns, hashCode := manyDispatch(t, "hash", src)
	if hashCode != 0 {
		t.Fatalf("hash exit %d: %+v", hashCode, hashAns)
	}
	wantSHA, _ := hashAns.Data["hash"].(string)
	if wantSHA == "" {
		t.Fatalf("hash returned empty hash: %+v", hashAns.Data)
	}
	wantSize := float64(len(body))

	checkHashFields := func(label string, ans machineAnswer, code int) {
		t.Helper()
		if code != 0 {
			t.Fatalf("%s exit %d: %+v", label, code, ans)
		}
		if ans.Data["sha256"] != wantSHA || ans.Data["algorithm"] != "sha256" || ans.Data["sizeBytes"] != wantSize {
			t.Fatalf("%s data=%+v, want sha256=%q algorithm=sha256 sizeBytes=%v", label, ans.Data, wantSHA, wantSize)
		}
	}
	checkNoHashFields := func(label string, ans machineAnswer, code int) {
		t.Helper()
		if code != 0 {
			t.Fatalf("%s exit %d: %+v", label, code, ans)
		}
		for _, k := range []string{"sha256", "algorithm", "sizeBytes"} {
			if _, ok := ans.Data[k]; ok {
				t.Fatalf("%s unexpectedly reported data.%s=%v (data=%+v)", label, k, ans.Data[k], ans.Data)
			}
		}
	}

	// Helper matching main(): strip --verified via extractRunModeFlags before dispatch.
	runWithModes := func(rawArgs ...string) (machineAnswer, int) {
		filtered, modes, ferr := extractRunModeFlags(rawArgs)
		if ferr != nil {
			t.Fatalf("extractRunModeFlags(%v): %v", rawArgs, ferr)
		}
		savedPending := pendingRunModes
		pendingRunModes = modes
		defer func() {
			pendingRunModes = savedPending
			setActiveRunModes(RunModes{})
		}()
		return manyDispatch(t, filtered...)
	}

	// Single file copy --verified (auto copy engine).
	dst1 := filepath.Join(wd, "dst1.txt")
	ans, code := runWithModes("copy", src, dst1, "--verified")
	checkHashFields("single copy --verified", ans, code)

	// Single file copy --verified via conflict policy (replace).
	manyWrite(t, dst1, "old content to replace")
	ans, code = runWithModes("copy", src, dst1, "replace", "--verified")
	checkHashFields("single copy replace --verified", ans, code)

	// Single file copy without --verified omits the fields.
	dstNoVfy := filepath.Join(wd, "dst-plain.txt")
	ans, code = runWithModes("copy", src, dstNoVfy)
	checkNoHashFields("single copy plain", ans, code)

	// Direct plain copyFile path with --verified emits the fields; without omits.
	oldMode, oldOut, oldIH := jsonOutputMode, jsonAnswerOut, globalInterruptHandler
	oldNoHist := noHistoryFlag
	runDirectCopyFile := func(dst string, verified bool) (machineAnswer, int) {
		var buf bytes.Buffer
		resetRunOutcome()
		globalInterruptHandler = NewInterruptHandler()
		noHistoryFlag = true
		jsonOutputMode = true
		jsonAnswerOut = &buf
		setActiveRunModes(RunModes{Verified: verified})
		defer func() {
			setActiveRunModes(RunModes{})
			jsonOutputMode, jsonAnswerOut, globalInterruptHandler, noHistoryFlag = oldMode, oldOut, oldIH, oldNoHist
			resetRunOutcome()
		}()
		beginRun(runActs, "copy", src, nil)
		if err := copyFile("copy", src, dst, nil); err != nil {
			reportRunError(err, nil)
		}
		finishRun()
		var out machineAnswer
		if err := json.Unmarshal(bytes.TrimSpace(buf.Bytes()), &out); err != nil {
			t.Fatalf("invalid JSON %q: %v", buf.String(), err)
		}
		return out, globalExitCode
	}
	ans, code = runDirectCopyFile(filepath.Join(wd, "direct-vfy.txt"), true)
	checkHashFields("copyFile --verified", ans, code)
	ans, code = runDirectCopyFile(filepath.Join(wd, "direct-plain.txt"), false)
	checkNoHashFields("copyFile plain", ans, code)

	// Identical repeat with --verified (skipped, nothing written) omits the fields.
	ans, code = runWithModes("copy", src, dst1, "--verified")
	checkNoHashFields("identical repeat --verified", ans, code)

	// Folder copy --verified never reports one hash for the whole tree.
	dirSrc := filepath.Join(wd, "tree-src")
	manyWrite(t, filepath.Join(dirSrc, "a.txt"), "alpha")
	manyWrite(t, filepath.Join(dirSrc, "b.txt"), "bravo")
	ans, code = runWithModes("copy", dirSrc, filepath.Join(wd, "tree-dst"), "--verified")
	checkNoHashFields("folder copy --verified", ans, code)

	// Many-item copy --verified never reports one hash for the set.
	b := filepath.Join(wd, "two.txt")
	manyWrite(t, b, "second file")
	ans, code = runWithModes("copy", src, b, filepath.Join(wd, "many-dst"), "--verified")
	checkNoHashFields("many copy --verified", ans, code)
}
