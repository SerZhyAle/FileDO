//go:build windows

package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"filedo/fsx"
)

// FILEDO-1144: what one small call pays for besides its own work - journal
// flushes, run cards read again, protected folders opened again, the shell.

func countJournalFlushes(t *testing.T) *int {
	t.Helper()
	n, prev := 0, flushUndoJournal
	flushUndoJournal = func(f *os.File) error { n++; return prev(f) }
	t.Cleanup(func() { flushUndoJournal = prev })
	return &n
}

// hookedRecycle runs before just ahead of the move to the bin.
type hookedRecycle struct {
	*fakeRecycleBackend
	before func()
}

func (h hookedRecycle) Recycle(p string) (recycleRecord, error) {
	h.before()
	return h.fakeRecycleBackend.Recycle(p)
}

func TestSingleCall_MkdirMakesNoJournalFlush(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	flushes := countJournalFlushes(t)
	target := filepath.Join(work, "made")
	ans, raw, code := runJSONDispatch(t, "mkdir", target, "--json")
	if code != 0 || ans.Undo == nil || !ans.Undo.Available {
		t.Fatalf("mkdir: code=%d raw=%s", code, raw)
	}
	if *flushes != 0 {
		t.Fatalf("mkdir flushed its journal %d times, want 0", *flushes)
	}
	if _, raw, code := runJSONDispatch(t, "undo", fmt.Sprint(ans.Undo.RunID), "--json"); code != 0 || fileExists(target) {
		t.Fatalf("undo of mkdir: code=%d raw=%s", code, raw)
	}
}

func TestSingleCall_DeleteFlushesIntentBeforeTheFileMoves(t *testing.T) {
	work, fb := setupUndoTestEnv(t)
	flushes := countJournalFlushes(t)
	target := filepath.Join(work, "one.txt")
	if err := os.WriteFile(target, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	calls := 0
	undoRecycle = hookedRecycle{fb, func() {
		calls++
		if *flushes != 1 {
			t.Errorf("%d flushes before the file moved, want 1", *flushes)
		}
		dir, _ := undoJournalDir()
		markers, _ := filepath.Glob(filepath.Join(dir, "active-*"))
		runs, _ := filepath.Glob(filepath.Join(dir, "run-*.jsonl"))
		if len(markers) != 1 || len(runs) != 1 {
			t.Fatalf("before the move: markers %v, journals %v", markers, runs)
		}
		if data, _ := os.ReadFile(runs[0]); !bytes.Contains(data, []byte(`"phase":"intent"`)) {
			t.Errorf("the intent is not in the journal before the move: %s", data)
		}
	}}
	ans, raw, code := runJSONDispatch(t, "delete", target, "--yes", "--json")
	if code != 0 || calls != 1 || fileExists(target) {
		t.Fatalf("delete: code=%d calls=%d raw=%s", code, calls, raw)
	}
	if *flushes > 2 {
		t.Fatalf("delete flushed its journal %d times, want at most 2", *flushes)
	}
	st, err := loadUndoRun(ans.Undo.RunID)
	if err != nil || st.Finished == nil || len(st.Entries) != 1 || st.Entries[0].Phase != undoPhaseDone {
		t.Fatalf("journal after delete: %+v err=%v", st, err)
	}
}

// After a power cut the marker's name can be there without its content, and the
// completion line can be missing. The intent alone must be enough.
func TestSingleCall_EmptyMarkerStillRecoversTheRun(t *testing.T) {
	work, fb := setupUndoTestEnv(t)
	target := filepath.Join(work, "cut.txt")
	if err := os.WriteFile(target, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	j, err := openUndoJournal(undoRunHeader{Operation: "delete", Undoable: true, Storage: "recycle-bin"})
	if err != nil {
		t.Fatal(err)
	}
	if err := j.recordEntry(undoJournalLine{Seq: 1, Op: undoOpDelete, Phase: undoPhaseIntent, Src: target, FileCount: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := fb.Recycle(target); err != nil {
		t.Fatal(err)
	}
	_ = j.file.Close()
	if err := os.WriteFile(j.activePath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	reconcileInterruptedUndoRuns()
	st, err := loadUndoRun(j.runID)
	if err != nil || st.Finished == nil || st.Finished.Status != "interrupted" {
		t.Fatalf("run not recovered: %+v err=%v", st, err)
	}
	if e := st.Entries[0]; e.Phase != undoPhaseDone || e.RecycleData == "" {
		t.Fatalf("entry not recovered: %+v", e)
	}
	if fileExists(j.activePath) {
		t.Fatal("the marker is still there")
	}
}

func writeDoneTestCard(t *testing.T, id string, finished time.Time) string {
	t.Helper()
	dir, err := runCardsDir()
	if err != nil {
		t.Fatal(err)
	}
	code := 0
	p := filepath.Join(dir, id+".json")
	if err := writeRunCard(p, &runCard{SchemaVersion: runCardSchemaVersion, RunID: id, Verb: "copy", State: runCardStateDone,
		StartedAt: finished.Format(time.RFC3339), FinishedAt: finished.Format(time.RFC3339), Verdict: "Done", ExitCode: &code,
		Args: []string{}}); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestSingleCall_FinishedRunCardsAreNotReadAgain(t *testing.T) {
	isolateRunCards(t)
	fresh, expired := time.Now().Add(-time.Hour).UTC(), time.Now().Add(-8*24*time.Hour).UTC()
	kept := writeDoneTestCard(t, "kept", fresh)
	reconcileInterruptedRunCards()
	if len(loadSeenRunCards()) != 1 {
		t.Fatalf("remembered cards: %v", loadSeenRunCards())
	}

	// The same size and time with an expired date inside: a start that opened
	// the card would remove it.
	info, err := os.Stat(kept)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(kept)
	changed := bytes.ReplaceAll(data, []byte(fresh.Format(time.RFC3339)), []byte(expired.Format(time.RFC3339)))
	if err := os.WriteFile(kept, changed, 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(kept, info.ModTime(), info.ModTime())
	reconcileInterruptedRunCards()
	if !fileExists(kept) {
		t.Fatal("an unchanged finished card was read again")
	}

	// A changed card is read, and its date counts.
	_ = os.Chtimes(kept, time.Now(), time.Now())
	reconcileInterruptedRunCards()
	if fileExists(kept) {
		t.Fatal("a changed card was taken from memory")
	}
}

func TestSingleCall_RememberedCardsStillExpireAndDeadRunsAreMarked(t *testing.T) {
	isolateRunCards(t)
	old := writeDoneTestCard(t, "old", time.Now().Add(-8*24*time.Hour))
	info, err := os.Stat(old)
	if err != nil {
		t.Fatal(err)
	}
	saveSeenRunCards(map[string]seenRunCard{"old.json": newSeenRunCard(info, time.Now().Add(-8*24*time.Hour))})
	dead := writeTestCard(t, "dead", 0x7FFFFFF0, 12345)
	reconcileInterruptedRunCards()
	if fileExists(old) {
		t.Fatal("an expired remembered card was kept")
	}
	if c, ok := readRunCard(dead); !ok || c.State != runCardStateDone {
		t.Fatalf("dead run's card: %+v", c)
	}
}

func TestSingleCall_ProtectedFoldersKeepTheirIdentity(t *testing.T) {
	var protection wipeProtection
	protection.loadAncestors()
	if len(protection.paths) != len(wipeProtectedPaths()) {
		t.Fatalf("%d protected folders loaded, want %d", len(protection.paths), len(wipeProtectedPaths()))
	}
	for _, pp := range protection.paths {
		want, found, err := fsx.ResolveIdentity(pp.path)
		if pp.resolved != want || pp.found != found || (pp.resolveErr == nil) != (err == nil) {
			t.Errorf("%s: %+v found=%v, want %+v found=%v err=%v", pp.path, pp.resolved, pp.found, want, found, err)
		}
		// A folder that does not exist yet (a new account) has no identity of its own.
		_, missing := os.Stat(pp.path)
		if missing == nil && found && err == nil && want.Abs == want.Final && (len(pp.ancestors) == 0 || !pp.ancestors[0].first) {
			t.Errorf("%s: its own identity is not the first of %d", pp.path, len(pp.ancestors))
		}
	}
	for _, p := range []string{os.Getenv("SystemRoot"), filepath.Dir(os.Getenv("USERPROFILE")), os.TempDir()} {
		if dangerous, _ := protection.classify(p, false); !dangerous {
			t.Errorf("%s is no longer refused", p)
		}
	}
}

func TestSingleCall_ProtectedFolderOpensDeduplicatedAndTimed(t *testing.T) {
	t.Setenv("FILEDO_STATE_DIR", t.TempDir())
	t.Setenv("FILEDO_CALL_STATISTICS_DIR", t.TempDir())

	list := wipeProtectedPaths()
	seen := make(map[string]string, len(list))
	for _, pp := range list {
		key := strings.ToLower(filepath.Clean(pp.path))
		if prev, dup := seen[key]; dup {
			t.Errorf("wipeProtectedPaths returned duplicate path %q and %q", prev, pp.path)
		}
		seen[key] = pp.path
	}

	plain := filepath.Join(t.TempDir(), "plain")
	if err := os.MkdirAll(plain, 0o755); err != nil {
		t.Fatal(err)
	}
	var protection wipeProtection
	start := time.Now()
	if dangerous, reason := protection.classify(plain, false); dangerous {
		t.Fatalf("ordinary folder refused: %s", reason)
	}
	firstElapsed := time.Since(start)
	protection.loadAncestors()

	seenIDs := make(map[string]struct{}, len(protection.identities))
	for k := range protection.identities {
		lower := strings.ToLower(filepath.Clean(k))
		if _, dup := seenIDs[lower]; dup {
			t.Errorf("protection.identities contains case-duplicate key %q", k)
		}
		seenIDs[lower] = struct{}{}
	}
	t.Logf("protected count=%d unique identities=%d first classify=%s", len(protection.paths), len(protection.identities), firstElapsed)
}

func directRecycleTestDir(t *testing.T) (string, recycleVolumeInfo) {
	t.Helper()
	// Without a short 8.3 name in it, which this path leaves to the shell.
	root, err := fsx.Resolve(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(root, "bin")
	if err := os.Mkdir(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	return root, recycleVolumeInfo{Supported: true, VolumeRoot: root, RecycleBinDir: bin, MaxCapacityBytes: 1 << 30}
}

func TestSingleCall_DirectRecycleWritesTheRecordWindowsReads(t *testing.T) {
	root, vol := directRecycleTestDir(t)
	target := filepath.Join(root, "Отчёт.TXT")
	if err := os.WriteFile(target, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if recycleBinOffByPolicy() {
		t.Skip("the Recycle Bin is switched off by policy here")
	}
	rec, ok := recycleFileDirect(vol, filepath.Join(root, "отчёт.txt"), false, "")
	if !ok || fileExists(target) {
		t.Fatalf("declined an ordinary file (ok=%v)", ok)
	}
	orig, size, at, ok := parseRecycleInfoFile(rec.InfoPath)
	if !ok || orig != target || size != 5 || time.Since(at) > time.Minute || time.Since(at) < -time.Second {
		t.Fatalf("record: ok=%v path=%q size=%d at=%v", ok, orig, size, at)
	}
	if filepath.Base(rec.DataPath)[2:] != filepath.Base(rec.InfoPath)[2:] || filepath.Ext(rec.DataPath) != ".TXT" {
		t.Fatalf("names do not pair: %s and %s", rec.InfoPath, rec.DataPath)
	}
	if data, err := os.ReadFile(rec.DataPath); err != nil || string(data) != "hello" {
		t.Fatalf("content in the bin: %q err=%v", data, err)
	}
	if found, ok := findRecycleMatch(vol.RecycleBinDir, vol.VolumeRoot, target, nil, at.Add(-time.Second)); !ok || found.DataPath != rec.DataPath {
		t.Fatalf("crash recovery does not find it: %+v", found)
	}
}

// An ordinary folder goes into the bin whole, recorded as the shell records it.
func TestSingleCall_DirectRecycleTakesAnOrdinaryFolder(t *testing.T) {
	if recycleBinOffByPolicy() {
		t.Skip("the Recycle Bin is switched off by policy here")
	}
	root, vol := directRecycleTestDir(t)
	dir := filepath.Join(root, "Отчёты.V1.Dir")
	if err := os.MkdirAll(filepath.Join(dir, "in", "deep"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, size := range map[string]int{"a.bin": 1000, `in\deep\b.bin`: 234, "ro.txt": 10} {
		if err := os.WriteFile(filepath.Join(dir, name), make([]byte, size), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.Chmod(filepath.Join(dir, "ro.txt"), 0o444)
	// A file manager that shows the folder.
	name, _ := windows.UTF16PtrFromString(dir)
	shown, err := windows.CreateFile(name, windows.FILE_LIST_DIRECTORY, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		t.Fatal(err)
	}
	rec, ok := recycleFileDirect(vol, strings.ToLower(dir[:1])+dir[1:], false, "")
	_ = windows.CloseHandle(shown)
	if !ok || fileExists(dir) {
		t.Fatalf("declined an ordinary folder (ok=%v)", ok)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(rec.DataPath, "ro.txt"), 0o644) })
	orig, size, _, ok := parseRecycleInfoFile(rec.InfoPath)
	if !ok || orig != dir || size != 1244 || filepath.Ext(rec.DataPath) != ".Dir" {
		t.Fatalf("record: ok=%v path=%q size=%d data=%s", ok, orig, size, rec.DataPath)
	}
	if fi, err := os.Stat(filepath.Join(rec.DataPath, "in", "deep", "b.bin")); err != nil || fi.Size() != 234 {
		t.Fatalf("not whole in the bin: %v", err)
	}
}

// A batch takes its ordinary files and folders past the shell and leaves the rest to it, in order.
func TestBatchRecycleTakesOrdinaryFilesPastTheShell(t *testing.T) {
	if recycleBinOffByPolicy() {
		t.Skip("the Recycle Bin is switched off by policy here")
	}
	root, vol := directRecycleTestDir(t)
	var chunk []recycleBatchItem
	for i, name := range []string{"a.txt", "ro.txt", "b.txt", "folder"} {
		p := filepath.Join(root, name)
		err := os.WriteFile(p, []byte(name), 0o644)
		if name == "folder" {
			_ = os.Remove(p)
			err = os.Mkdir(p, 0o755)
		}
		if err != nil {
			t.Fatal(err)
		}
		chunk = append(chunk, recycleBatchItem{idx: i, winPath: p})
	}
	_ = os.Chmod(chunk[1].winPath, 0o444)
	t.Cleanup(func() { _ = os.Chmod(chunk[1].winPath, 0o644) })
	recs := make([]recycleRecord, len(chunk))
	left := windowsRecycleBackend{}.recycleChunkDirect(vol, chunk, recs)
	if len(left) != 1 || left[0].idx != 1 {
		t.Fatalf("left to the shell: %+v", left)
	}
	for i, c := range chunk {
		taken := i != 1
		if fileExists(c.winPath) == taken || (recs[i].DataPath != "") != taken {
			t.Errorf("%s: record %+v", c.winPath, recs[i])
		}
	}
}

// Only the shell trims a bin that is too full, so what goes past it is limited.
func TestRecyclePastTheShellIsLimited(t *testing.T) {
	const mb = int64(1) << 20
	vol := recycleVolumeInfo{VolumeRoot: t.Name(), MaxCapacityBytes: 1000 * mb}
	may := func(size int64, batch, want bool) {
		t.Helper()
		if got := recycleMayPassShell(vol, size, batch); got != want {
			t.Errorf("%d MB, batch %v: %v", size/mb, batch, got)
		}
	}
	may(10*mb, true, true)
	may(20*mb, true, false) // the shell has not trimmed this bin yet
	recycleShellTrimmed(vol.VolumeRoot)
	may(20*mb, true, true)
	may(101*mb, true, false) // over a tenth of the bin
	recycleWentPastShell(vol.VolumeRoot, 95*mb)
	may(10*mb, true, false)
	may(10*mb, false, true) // one file on its own, as before
	may(20*mb, false, false)
	recycleShellTrimmed(vol.VolumeRoot)
	may(20*mb, true, true)
}

func TestSingleCall_DirectRecycleDeclinesWithoutTouchingAnything(t *testing.T) {
	root, vol := directRecycleTestDir(t)
	file := func(name string) string {
		p := filepath.Join(root, name)
		if err := os.WriteFile(p, []byte("hello"), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	readOnly := file("ro.txt")
	_ = os.Chmod(readOnly, 0o444)
	t.Cleanup(func() { _ = os.Chmod(readOnly, 0o644) })
	open := file("open.txt")
	held, err := os.Open(open)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	folder := func(name string) string {
		if err := os.Mkdir(filepath.Join(root, name), 0o755); err != nil {
			t.Fatal(err)
		}
		return filepath.Join(root, name)
	}
	attributes := func(p string, a uint32) string {
		name, _ := windows.UTF16PtrFromString(p)
		if err := windows.SetFileAttributes(name, a); err != nil {
			t.Fatal(err)
		}
		return p
	}
	heldFolder, systemFolder, literalFolder, bigFolder := folder("held"), folder("system"), folder("literal"), folder("big")
	heldInside, err := os.Create(filepath.Join(heldFolder, "a.txt"))
	if err != nil {
		t.Fatal(err)
	}
	defer heldInside.Close()
	attributes(file(`system\desktop.ini`), windows.FILE_ATTRIBUTE_SYSTEM)
	if err := os.WriteFile(`\\?\`+literalFolder+`\dot.`, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	file(`big\five.txt`)
	small, noBin := vol, vol
	small.MaxCapacityBytes = 4
	noBin.RecycleBinDir = filepath.Join(root, "missing")

	for _, c := range []struct {
		name string
		vol  recycleVolumeInfo
		path string
	}{
		{"read-only file", vol, readOnly},
		{"file open elsewhere", vol, open},
		{"folder with a file open in it", vol, heldFolder},
		{"folder with a system file", vol, systemFolder},
		{"folder with a name only the literal spelling reaches", vol, literalFolder},
		{"folder over the bin's limit", small, bigFolder},
		{"read-only folder", vol, attributes(folder("special"), windows.FILE_ATTRIBUTE_READONLY)},
		{"file over the bin's limit", small, file("big.txt")},
		{"no bin folder yet", noBin, file("nobin.txt")},
		{"short 8.3 spelling", vol, file("SHORT~1.TXT")},
		{"space in the extension", vol, file("a.b c")},
	} {
		if rec, ok := recycleFileDirect(c.vol, c.path, true, ""); ok {
			t.Errorf("%s: taken to %s", c.name, rec.DataPath)
		}
		if !fileExists(c.path) {
			t.Errorf("%s: gone from its place", c.name)
		}
	}
	if left, _ := os.ReadDir(vol.RecycleBinDir); len(left) != 0 {
		t.Errorf("%d items left in the bin after declining", len(left))
	}
	for _, p := range []string{`\\server\share\a.txt`, `C:\dir\a.txt:stream`, `C:\dir\name.`, `C:\`, `relative.txt`} {
		if recycleDirectName(p) {
			t.Errorf("%q accepted", p)
		}
	}
}
