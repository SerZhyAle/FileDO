//go:build windows

package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"filedo/diskindex"
	"filedo/servwire"

	winio "github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

// No test asks the service this computer may have installed: a test that wants
// an index points the client at a pipe of its own.
func init() {
	askIndexService = func(context.Context, servwire.Request) (*servwire.Answer, error) {
		return nil, fmt.Errorf("no index service in tests")
	}
}

var indexTestPipeSeq atomic.Int64

func indexTestPipe() string {
	return fmt.Sprintf(`\\.\pipe\filedo-index-test-%d-%d-%d`, os.Getpid(), time.Now().UnixNano(), indexTestPipeSeq.Add(1))
}

// useIndexPipe points the client at name; service is the process it expects there.
func useIndexPipe(t *testing.T, name string, service int) {
	t.Helper()
	saved, savedLimit, savedStopped := askIndexService, indexAskLimit, indexStopped
	resetFileActivityBackoff()
	t.Cleanup(func() {
		askIndexService, indexAskLimit, indexStopped = saved, savedLimit, savedStopped
		resetFileActivityBackoff()
	})
	c := servwire.NewClientAt(name, func() (uint32, error) { return uint32(service), nil })
	askIndexService = c.Call
}

func serveIndex(t *testing.T, handle servwire.Handler) string {
	t.Helper()
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	name := indexTestPipe()
	l, err := servwire.ListenForTest(name, u.User.Sid.String())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = (&servwire.Server{Handle: handle}).Serve(ctx, l)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(time.Second): // go-winio may lose a close that races an accept
		}
	})
	return name
}

// fillIndex lists dir into ix and gives every folder a descriptor number of its
// own; denied collects the number of the folder called locked.
func fillIndex(t *testing.T, ix *diskindex.Index, id diskindex.ID, dir string, next, denied *uint32) {
	t.Helper()
	des, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var entries []diskindex.Entry
	sub := map[diskindex.ID]string{}
	for _, de := range des {
		fi, err := de.Info()
		if err != nil {
			t.Fatal(err)
		}
		e := diskindex.Entry{Name: de.Name(), Attributes: 0x20, Size: fi.Size(), ModTime: fi.ModTime().UnixNano()}
		if isInspectReparseLink(filepath.Join(dir, de.Name()), fi) {
			e.Attributes, e.ReparseTag = 0x410, 0xA0000003
		} else if de.IsDir() {
			*next++
			e.Attributes = 0x10
			e.ID[0], e.ID[1] = byte(*next), byte(*next>>8)
			sub[e.ID] = de.Name()
		}
		entries = append(entries, e)
	}
	*next++
	desc := *next
	if filepath.Base(dir) == "locked" {
		*denied = desc
	}
	if _, err := ix.Replace(id, desc, entries); err != nil {
		t.Fatal(err)
	}
	for cid, name := range sub {
		fillIndex(t, ix, cid, filepath.Join(dir, name), next, denied)
	}
}

// indexHandler answers as filedoserv does (cmd/filedoserv/volumes_windows.go),
// from an index of root.
func indexHandler(t *testing.T, root string, asked *int) servwire.Handler {
	t.Helper()
	ix := diskindex.New(diskindex.ID{0xff})
	var next, denied uint32
	fillIndex(t, ix, ix.Root(), root, &next, &denied)
	may := func(desc uint32) bool { return desc != denied }
	at := time.Now()
	return func(_ context.Context, req *servwire.Request, _ windows.Token) *servwire.Answer {
		rest, err := filepath.Rel(root, req.Path)
		if err != nil || strings.HasPrefix(rest, "..") {
			return servwire.Refuse(servwire.RefusalNotIndexed)
		}
		if rest == "." {
			rest = ""
		}
		dir, err := ix.Resolve(rest)
		if err != nil {
			return servwire.Refuse(servwire.RefusalNotFound)
		}
		*asked++
		a := &servwire.Answer{OK: true, AsOf: at, FilledAt: at}
		if req.Op == servwire.OpSizes {
			r, err := ix.Sizes(dir, req.MaxDepth, may)
			if err != nil {
				t.Error(err)
				return servwire.Refuse(servwire.RefusalNotReady)
			}
			a.Sizes = &servwire.Sizes{Folders: r.Folders, TotalBytes: r.Total.Bytes, TotalFiles: r.Total.Files,
				TotalFolders: r.Total.Folders, Incomplete: r.Incomplete, RootFiles: r.RootFiles, RootBytes: r.RootBytes,
				SkippedLinks: &r.SkippedLinks, Unreadable: r.Unreadable}
			return a
		}
		r, err := ix.List(dir, diskindex.ListQuery{Names: req.Names, Bounds: req.Bounds(), Kind: req.Kind,
			SortBy: req.SortBy, Desc: req.Desc, Limit: req.Limit, MaxDepth: req.MaxDepth}, may)
		if err != nil {
			t.Error(err)
			return servwire.Refuse(servwire.RefusalNotReady)
		}
		a.List = &servwire.List{MatchedCount: r.MatchedCount, MatchedBytes: r.MatchedBytes,
			ScannedFiles: r.ScannedFiles, ScannedFolders: r.ScannedFolders, SkippedLinks: &r.SkippedLinks, Unreadable: r.Unreadable}
		for _, e := range r.Shown {
			a.List.Shown = append(a.List.Shown, servwire.NewEntry(e))
		}
		return a
	}
}

// indexTestTree is a folder with one folder, "locked", that a walk may not list.
func indexTestTree(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for name, size := range map[string]int{"a.txt": 5, "B.log": 3000, `sub\c.txt`: 70, `sub\deep\d.bin`: 9000,
		`sub\deep\er\e.txt`: 1, `locked\secret.txt`: 11, `Zed\z.txt`: 70} {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, make([]byte, size), 0o644); err != nil {
			t.Fatal(err)
		}
		old := time.Date(2020, 1, 1+size%27, 12, 0, 0, 0, time.Local)
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(root, "empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "sub", "link") // counted by the walk and by the index, entered by neither
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, filepath.Join(root, "Zed")).CombinedOutput(); err != nil {
		t.Fatalf("mklink: %v %s", err, out)
	}
	// A parent's listing learns a folder's new time late, and the index is filled
	// before the walk reads it; a time that is set reaches both at once.
	for _, d := range []string{`sub\deep\er`, `sub\deep`, `sub`, `locked`, `Zed`, `empty`} {
		old := time.Date(2020, 1, 1, 12, 0, 0, 0, time.Local)
		if err := os.Chtimes(filepath.Join(root, d), old, old); err != nil {
			t.Fatal(err)
		}
	}
	savedReadDir := inspectReadDir
	inspectReadDir = func(name string) ([]fs.DirEntry, error) {
		if filepath.Base(name) == "locked" {
			return nil, &os.PathError{Op: "open", Path: name, Err: syscall.ERROR_ACCESS_DENIED}
		}
		return os.ReadDir(name)
	}
	t.Cleanup(func() { inspectReadDir = savedReadDir })
	return root
}

func runTextDispatch(t *testing.T, args ...string) (string, int) {
	t.Helper()
	savedNoHist, savedInterrupt := noHistoryFlag, globalInterruptHandler
	defer func() {
		noHistoryFlag, globalInterruptHandler = savedNoHist, savedInterrupt
		resetRunOutcome()
	}()
	resetRunOutcome()
	globalInterruptHandler = NewInterruptHandler()
	noHistoryFlag = true
	code := 0
	out := captureStdout(t, func() {
		dispatchLine(args, NewHistoryLogger(append([]string{"filedo.exe"}, args...)), false)
		finishRun()
		code = globalExitCode
	})
	return out, code
}

// sameAsWalk runs one command both ways and requires the same text, data,
// numbers and exit code.
func sameAsWalk(t *testing.T, asked *int, args ...string) {
	t.Helper()
	plain := append([]string{}, args...)
	full := append(append([]string{}, args...), "--full-walk")
	before := *asked
	walk, _, walkCode := runJSONDispatch(t, append(append([]string{}, full...), "--json")...)
	walkText, walkTextCode := runTextDispatch(t, full...)
	if *asked != before {
		t.Fatalf("%v: --full-walk asked the index", args)
	}
	got, raw, code := runJSONDispatch(t, append(append([]string{}, plain...), "--json")...)
	text, textCode := runTextDispatch(t, plain...)
	if *asked != before+2 || got.Data["answeredBy"] != "index" || got.Data["index"] == nil {
		t.Fatalf("%v: not answered from the index: %s", args, raw)
	}
	if walk.Data["answeredBy"] != "walk" || walk.Data["index"] != nil {
		t.Fatalf("%v: walk says %v", args, walk.Data["answeredBy"])
	}
	for _, m := range []map[string]interface{}{walk.Data, got.Data} {
		delete(m, "answeredBy")
		delete(m, "index")
	}
	if !reflect.DeepEqual(walk.Data, got.Data) || !reflect.DeepEqual(walk.Numbers, got.Numbers) ||
		walkCode != code || walk.Status != got.Status {
		w, _ := json.Marshal(walk)
		t.Errorf("%v: JSON differs\nwalk  %s\nindex %s", args, w, raw)
	}
	i := strings.Index(text, "Answered from the index, as of ")
	if i < 0 {
		t.Fatalf("%v: no last line: %q", args, text)
	}
	rest := text[i:]
	without := text[:i] + rest[strings.Index(rest, "\n")+1:]
	if without != walkText || textCode != walkTextCode {
		t.Errorf("%v: text differs (%d, %d)\nwalk  %q\nindex %q", args, walkTextCode, textCode, walkText, without)
	}
}

func TestIndexClient_SameAnswerAsWalk(t *testing.T) {
	root := indexTestTree(t)
	asked := 0
	useIndexPipe(t, serveIndex(t, indexHandler(t, root, &asked)), os.Getpid())
	// nohist: a kept look would make each answer differ from the one before it.
	sameAsWalk(t, &asked, "sizes", root, "nohist")
	sameAsWalk(t, &asked, "sizes", root, "--depth", "3", "--limit", "2", "nohist")
	sameAsWalk(t, &asked, "sizes", filepath.Join(root, "empty"), "nohist")
	sameAsWalk(t, &asked, "sizes", filepath.Join(root, "locked"), "nohist")
	if ans, raw, _ := runJSONDispatch(t, "sizes", root, "nohist", "--json"); ans.Numbers["skippedLinks"] != float64(1) {
		t.Errorf("sizes index skippedLinks = %v, want 1 (%s)", ans.Numbers["skippedLinks"], raw)
	}
	for _, extra := range [][]string{
		nil, {"--depth", "1"}, {"--limit", "3"}, {"--sort", "size"}, {"--sort", "size", "--asc", "--limit", "2"},
		{"--sort", "mtime"}, {"--sort", "name", "--desc"}, {"--name", "*.TXT"}, {"--name", "sub/*"},
		{"--name", "**/*.txt"}, {"--glob", "sub/**/*.{txt,bin}"}, {"--glob", "**/deep/**/{d,e}.*"}, {"--type", "all", "--name", "{sub/**,B.log}"},
		{"--min-size", "10", "--max-size", "1k"}, {"--newer", "2020-01-05"}, {"--older", "2020-01-05"},
		{"--dirs"}, {"--type", "all"},
	} {
		sameAsWalk(t, &asked, append([]string{"list", root}, extra...)...)
	}
	sameAsWalk(t, &asked, "list", filepath.Join(root, "empty"))
	sameAsWalk(t, &asked, "list", filepath.Join(root, "locked"))
	if ans, raw, _ := runJSONDispatch(t, "list", root, "--json"); ans.Data["incomplete"] != true || ans.Data["rootUnreadable"] != false {
		t.Errorf("list index child unreadable: incomplete=%v rootUnreadable=%v (%s)", ans.Data["incomplete"], ans.Data["rootUnreadable"], raw)
	}
	if ans, raw, _ := runJSONDispatch(t, "list", filepath.Join(root, "locked"), "--json"); ans.Data["incomplete"] != true || ans.Data["rootUnreadable"] != true {
		t.Errorf("list index root unreadable: incomplete=%v rootUnreadable=%v (%s)", ans.Data["incomplete"], ans.Data["rootUnreadable"], raw)
	}

	before := asked
	got, raw, _ := runJSONDispatch(t, "list", root, "--exclude-dir", "sub", "--json")
	if asked != before || got.Data["answeredBy"] != "walk" {
		t.Errorf("--exclude-dir asked the index: %s", raw)
	}
}

// walksSilently requires that both commands walk and print nothing of the index.
func walksSilently(t *testing.T, root, why string) {
	t.Helper()
	for _, verb := range []string{"sizes", "list"} {
		got, raw, _ := runJSONDispatch(t, verb, root, "--json")
		if got.Data["answeredBy"] != "walk" || got.Data["index"] != nil {
			t.Errorf("%s, %s: did not walk: %s", why, verb, raw)
		}
		text, _ := runTextDispatch(t, verb, root)
		if strings.Contains(text, "Answered") || strings.Contains(text, "servwire") || !strings.Contains(text, "Total:") {
			t.Errorf("%s, %s: console %q", why, verb, text)
		}
	}
}

func TestIndexClient_FallsBackToWalk(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	refusal := ""
	refusing := serveIndex(t, func(context.Context, *servwire.Request, windows.Token) *servwire.Answer {
		return servwire.Refuse(refusal)
	})

	useIndexPipe(t, indexTestPipe(), os.Getpid())
	walksSilently(t, root, "no pipe")

	useIndexPipe(t, refusing, os.Getpid()+1)
	walksSilently(t, root, "failed server check")

	useIndexPipe(t, refusing, os.Getpid())
	for _, refusal = range []string{servwire.RefusalNotIndexed, servwire.RefusalNotReady, servwire.RefusalBehind,
		servwire.RefusalNotFound, servwire.RefusalTooLarge, servwire.RefusalUnreadableToService,
		servwire.RefusalBadRequest, servwire.RefusalProtocol} {
		walksSilently(t, root, refusal)
	}

	cut := indexTestPipe()
	l, err := winio.ListenPipe(cut, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { go l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			_, _ = bufio.NewReader(c).ReadString('\n')
			_, _ = c.Write([]byte(`{"protocol":1,"ok":true,"sizes":{"fold`))
			_ = c.Close()
		}
	}()
	useIndexPipe(t, cut, os.Getpid())
	walksSilently(t, root, "cut answer")

	release := make(chan struct{})
	silent := serveIndex(t, func(context.Context, *servwire.Request, windows.Token) *servwire.Answer {
		<-release
		return nil
	})
	t.Cleanup(func() { close(release) })
	useIndexPipe(t, silent, os.Getpid())
	indexAskLimit = 100 * time.Millisecond
	walksSilently(t, root, "silence until the limit")

	// A stop while waiting ends the wait long before the limit.
	indexAskLimit = time.Minute
	from := time.Now()
	indexStopped = func() bool { return time.Since(from) > 100*time.Millisecond }
	if a := askIndex(servwire.Request{Op: servwire.OpSizes, Path: root, MaxDepth: 1}); a != nil || time.Since(from) > 2*time.Second {
		t.Errorf("a stop did not end the wait: %v after %s", a, time.Since(from))
	}
}

func TestIndexClient_SizesOmitsNilSkippedLinks(t *testing.T) {
	root := t.TempDir()
	at := time.Now().UTC()
	useIndexPipe(t, serveIndex(t, func(context.Context, *servwire.Request, windows.Token) *servwire.Answer {
		return &servwire.Answer{
			OK: true, AsOf: at, FilledAt: at,
			Sizes: &servwire.Sizes{Folders: nil},
		}
	}), os.Getpid())
	ans, raw, code := runJSONDispatch(t, "sizes", root, "nohist", "--json")
	if code != 0 || ans.Data["answeredBy"] != "index" {
		t.Fatalf("sizes index nil skippedLinks: code=%d raw=%s", code, raw)
	}
	if _, present := ans.Numbers["skippedLinks"]; present {
		t.Errorf("sizes index with nil SkippedLinks should omit numbers.skippedLinks: %s", raw)
	}
}
