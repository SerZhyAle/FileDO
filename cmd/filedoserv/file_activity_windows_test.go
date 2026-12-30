//go:build windows

package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"filedo/servwire"

	winio "github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

func TestFileActivityStoreSelfExclusionAndOrdering(t *testing.T) {
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	store := newFileActivityStore(func() time.Time { return now })

	if store.maxPaths != 4096 || store.maxSessions != 8 || store.ttl != 30*time.Minute {
		t.Fatalf("unexpected defaults: maxPaths=%d maxSessions=%d ttl=%v", store.maxPaths, store.maxSessions, store.ttl)
	}

	store.apply(&servwire.FileActivityRequest{
		Session: "s1",
		Program: "prog1",
		Record:  []servwire.FileActivityEvent{{Path: `C:\Work\a.go`, Action: servwire.FileActivityActionRead}},
	})
	now = now.Add(15 * time.Second)
	store.apply(&servwire.FileActivityRequest{
		Session: "s2",
		Program: "prog2",
		Record:  []servwire.FileActivityEvent{{Path: `C:\Work\a.go`, Action: servwire.FileActivityActionWrite, Version: "v2"}},
	})
	now = now.Add(25 * time.Second)
	store.apply(&servwire.FileActivityRequest{
		Session: "self",
		Record:  []servwire.FileActivityEvent{{Path: `C:\Work\a.go`, Action: servwire.FileActivityActionRead}},
	})

	// Querying returns only other sessions, newest-first, and omits untouched paths.
	ans := store.apply(&servwire.FileActivityRequest{
		Session: "self",
		Query:   []string{`C:\Work\a.go`, `C:\Work\never.go`},
	})
	if len(ans.Files) != 1 {
		t.Fatalf("got %d files, want 1: %+v", len(ans.Files), ans.Files)
	}
	others := ans.Files[0].Others
	if len(others) != 2 {
		t.Fatalf("got %d peers, want 2: %+v", len(others), others)
	}
	if others[0].Session != "s2" || others[0].Action != servwire.FileActivityActionWrite || others[0].Version != "v2" || others[0].AgoSeconds != 25 {
		t.Errorf("others[0] = %+v, want s2 write v2 ago=25", others[0])
	}
	if others[1].Session != "s1" || others[1].Action != servwire.FileActivityActionRead || others[1].AgoSeconds != 40 {
		t.Errorf("others[1] = %+v, want s1 read ago=40", others[1])
	}

	// Self-only path produces no snapshot.
	store.apply(&servwire.FileActivityRequest{
		Session: "self",
		Record:  []servwire.FileActivityEvent{{Path: `C:\Work\mine.go`, Action: servwire.FileActivityActionWrite}},
	})
	onlySelf := store.apply(&servwire.FileActivityRequest{
		Session: "self",
		Query:   []string{`C:\Work\mine.go`},
	})
	if len(onlySelf.Files) != 0 {
		t.Fatalf("expected self-only query to return empty, got %+v", onlySelf.Files)
	}

	// Backward clock skew clamps AgoSeconds to 0.
	now = now.Add(-10 * time.Second)
	skew := store.apply(&servwire.FileActivityRequest{
		Session: "other",
		Query:   []string{`C:\Work\mine.go`},
	})
	if len(skew.Files) != 1 || skew.Files[0].Others[0].AgoSeconds != 0 {
		t.Fatalf("expected AgoSeconds clamped to 0 on skew, got %+v", skew.Files)
	}
}

func TestFileActivityStorePathNormalizationAndADSSkip(t *testing.T) {
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	store := newFileActivityStore(func() time.Time { return now })

	if got, ok := canonicalActivityPath(`C:\`); !ok || got != `c:\` {
		t.Fatalf("drive root = (%q, %v), want (c:\\, true)", got, ok)
	}
	if got, ok := canonicalActivityPath(`\\?\C:\Work\dir\`); !ok || got != `c:\work\dir` {
		t.Fatalf("trailing slash = (%q, %v), want (c:\\work\\dir, true)", got, ok)
	}
	if got, ok := canonicalActivityPath(`\\?\UNC\Server\Share\Folder\`); !ok || got != `\\server\share\folder` {
		t.Fatalf("extended UNC = (%q, %v), want (\\\\server\\share\\folder, true)", got, ok)
	}
	for _, ads := range []string{
		`C:\Work\File.txt:Zone.Identifier`,
		`C:\Work\File.txt:$DATA`,
		`\\server\share\a:stream`,
		`rel:stream`,
	} {
		if got, ok := canonicalActivityPath(ads); ok {
			t.Errorf("ADS path %q normalized to %q, want skipped", ads, got)
		}
	}

	store.apply(&servwire.FileActivityRequest{
		Session: "s1",
		Record: []servwire.FileActivityEvent{
			{Path: `\\?\C:\Work\File.TXT`, Action: servwire.FileActivityActionWrite, Version: "v1"},
			{Path: `C:\Work\File.txt:Zone.Identifier`, Action: servwire.FileActivityActionWrite},
			{Path: `C:\Work\File.txt:$DATA`, Action: servwire.FileActivityActionRead},
		},
	})
	if len(store.entries) != 1 {
		t.Fatalf("expected 1 canonical entry (ADS skipped), got %d", len(store.entries))
	}

	ans := store.apply(&servwire.FileActivityRequest{
		Session: "s2",
		Query: []string{
			`c:/work/sub/../file.txt`,
			`C:\Work\File.txt:Zone.Identifier`,
		},
	})
	if len(ans.Files) != 1 || ans.Files[0].Path != `c:/work/sub/../file.txt` || len(ans.Files[0].Others) != 1 {
		t.Fatalf("unexpected normalized query answer: %+v", ans.Files)
	}
}

func TestFileActivityStoreTTLExpiry(t *testing.T) {
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	store := newFileActivityStore(func() time.Time { return now })

	store.apply(&servwire.FileActivityRequest{
		Session: "old",
		Record:  []servwire.FileActivityEvent{{Path: `C:\a.go`, Action: servwire.FileActivityActionWrite}},
	})
	now = now.Add(20 * time.Minute)
	store.apply(&servwire.FileActivityRequest{
		Session: "fresh",
		Record:  []servwire.FileActivityEvent{{Path: `C:\b.go`, Action: servwire.FileActivityActionWrite}},
	})
	// Advance to 30m after "old" (10m after "fresh").
	now = now.Add(10 * time.Minute)
	ans := store.apply(&servwire.FileActivityRequest{
		Session: "viewer",
		Query:   []string{`C:\a.go`, `C:\b.go`},
	})
	if len(ans.Files) != 1 || ans.Files[0].Others[0].Session != "fresh" {
		t.Fatalf("expected only fresh entry, got %+v", ans.Files)
	}
	if _, still := store.entries[`c:\a.go`]; still {
		t.Fatal("expired entry c:\\a.go was not pruned")
	}
}

func TestFileActivityStoreLRUPathCap(t *testing.T) {
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	store := newFileActivityStore(func() time.Time { return now })
	store.maxPaths = 3

	for _, p := range []string{`C:\1.go`, `C:\2.go`, `C:\3.go`} {
		now = now.Add(time.Second)
		store.apply(&servwire.FileActivityRequest{
			Session: "s1",
			Record:  []servwire.FileActivityEvent{{Path: p, Action: servwire.FileActivityActionRead}},
		})
	}
	// Touch C:\1.go so C:\2.go becomes the oldest-touched path.
	now = now.Add(time.Second)
	store.apply(&servwire.FileActivityRequest{
		Session: "s2",
		Query:   []string{`C:\1.go`},
	})
	// Insert 4th path -> C:\2.go evicted.
	now = now.Add(time.Second)
	store.apply(&servwire.FileActivityRequest{
		Session: "s1",
		Record:  []servwire.FileActivityEvent{{Path: `C:\4.go`, Action: servwire.FileActivityActionRead}},
	})

	if len(store.entries) != 3 {
		t.Fatalf("entries = %d, want 3", len(store.entries))
	}
	if _, ok := store.entries[`c:\2.go`]; ok {
		t.Fatal("expected oldest-touched c:\\2.go to be evicted")
	}
	for _, want := range []string{`c:\1.go`, `c:\3.go`, `c:\4.go`} {
		if _, ok := store.entries[want]; !ok {
			t.Errorf("expected %s to remain in store", want)
		}
	}
}

func TestFileActivityStorePerPathSessionCap(t *testing.T) {
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	store := newFileActivityStore(func() time.Time { return now })
	const path = `C:\shared.go`

	// Fill 8 distinct sessions (s1 oldest .. s8 newest).
	for i := 1; i <= 8; i++ {
		now = now.Add(time.Second)
		store.apply(&servwire.FileActivityRequest{
			Session: fmt.Sprintf("s%d", i),
			Record:  []servwire.FileActivityEvent{{Path: path, Action: servwire.FileActivityActionRead}},
		})
	}
	// Updating s1 refreshes it in-place without evicting anything; s2 becomes oldest.
	now = now.Add(time.Second)
	store.apply(&servwire.FileActivityRequest{
		Session: "s1",
		Record:  []servwire.FileActivityEvent{{Path: path, Action: servwire.FileActivityActionWrite, Version: "v-new"}},
	})
	// Inserting 9th session evicts s2.
	now = now.Add(time.Second)
	store.apply(&servwire.FileActivityRequest{
		Session: "s9",
		Record:  []servwire.FileActivityEvent{{Path: path, Action: servwire.FileActivityActionRead}},
	})

	ans := store.apply(&servwire.FileActivityRequest{Session: "observer", Query: []string{path}})
	if len(ans.Files) != 1 || len(ans.Files[0].Others) != 8 {
		t.Fatalf("expected 8 peers, got %+v", ans.Files)
	}
	seen := map[string]bool{}
	for _, peer := range ans.Files[0].Others {
		seen[peer.Session] = true
	}
	if seen["s2"] {
		t.Fatal("expected oldest session s2 to be evicted")
	}
	if !seen["s1"] || !seen["s9"] {
		t.Fatalf("expected s1 and s9 to remain, got %v", seen)
	}
	if ans.Files[0].Others[0].Session != "s9" || ans.Files[0].Others[1].Session != "s1" || ans.Files[0].Others[1].Version != "v-new" {
		t.Fatalf("unexpected ordering: %+v", ans.Files[0].Others[:2])
	}
}

func TestFileActivityVolumeSetNoDiskNoAdminUnindexed(t *testing.T) {
	at := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	dataDir := t.TempDir()
	qLog, err := openQuestionLog(filepath.Join(dataDir, questionsFolder), clock(&at))
	if err != nil {
		t.Fatal(err)
	}
	var logged int
	v := &volumeSet{
		data:      dataDir,
		noAdmin:   true,
		questions: qLog,
		logf:      func(string, ...any) { logged++ },
		byRoot:    map[byte]*followed{}, // unindexed drive Z:
		activity:  newFileActivityStore(clock(&at)),
	}
	stats := &callStats{data: dataDir}
	stats.on.Store(true)
	handle := stats.measured(v.handle)

	a := handle(context.Background(), &servwire.Request{
		Op: servwire.OpFileActivity,
		FileActivity: &servwire.FileActivityRequest{
			Session: "s1",
			Record:  []servwire.FileActivityEvent{{Path: `Z:\unindexed\doc.txt`, Action: servwire.FileActivityActionWrite}},
		},
	}, 0)
	if a == nil || !a.OK || a.FileActivity == nil {
		t.Fatalf("expected OK answer on unindexed drive with noAdmin=true, got %+v", a)
	}
	b := handle(context.Background(), &servwire.Request{
		Op: servwire.OpFileActivity,
		FileActivity: &servwire.FileActivityRequest{
			Session: "s2",
			Query:   []string{`Z:\unindexed\doc.txt`},
		},
	}, 0)
	if b == nil || !b.OK || b.FileActivity == nil || len(b.FileActivity.Files) != 1 {
		t.Fatalf("expected peer hint on unindexed drive, got %+v", b)
	}
	if logged != 0 {
		t.Errorf("service logger called %d times, want 0", logged)
	}
	if lines, _, err := readQuestions(qLog.dir); err != nil || len(lines) != 0 {
		t.Errorf("questions log wrote %d lines (err=%v), want 0", len(lines), err)
	}
	if _, err := os.Stat(filepath.Join(dataDir, callStatsFolder)); !os.IsNotExist(err) {
		t.Errorf("callstat folder should not exist, err=%v", err)
	}
}

func TestFileActivityPipeConcurrentRoundTrip(t *testing.T) {
	at := time.Now()
	dataDir := t.TempDir()
	qLog, err := openQuestionLog(filepath.Join(dataDir, questionsFolder), func() time.Time { return at })
	if err != nil {
		t.Fatal(err)
	}
	v := &volumeSet{
		data:      dataDir,
		noAdmin:   true,
		questions: qLog,
		byRoot:    map[byte]*followed{},
		activity:  newFileActivityStore(time.Now),
	}
	stats := &callStats{data: dataDir}
	stats.on.Store(true)

	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	pipe := fmt.Sprintf(`\\.\pipe\filedoserv-activity-test-%d-%d`, os.Getpid(), at.UnixNano())
	listener, err := servwire.ListenForTest(pipe, user.User.Sid.String())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	server := &servwire.Server{Handle: stats.measured(v.handle), Refused: v.refused}
	go func() { done <- server.Serve(ctx, listener) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("serve: %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Log("test pipe server did not stop within 2 s; left to process exit")
		}
	})

	cl := servwire.NewClientAt(pipe, func() (uint32, error) { return uint32(os.Getpid()), nil })
	var wg sync.WaitGroup
	errs := make(chan error, 32)
	for g := range 4 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			session := fmt.Sprintf("sess-%d", id)
			for i := range 8 {
				callCtx, cCancel := context.WithTimeout(context.Background(), 3*time.Second)
				p := fmt.Sprintf(`Z:\shared\file-%d.go`, i%2)
				ans, err := cl.Call(callCtx, servwire.Request{
					Op: servwire.OpFileActivity,
					FileActivity: &servwire.FileActivityRequest{
						Session: session,
						Program: "test-agent",
						Record:  []servwire.FileActivityEvent{{Path: p, Action: servwire.FileActivityActionWrite, Version: fmt.Sprintf("v%d-%d", id, i)}},
						Query:   []string{p},
					},
				})
				cCancel()
				if err != nil {
					errs <- err
					return
				}
				if ans.FileActivity == nil {
					errs <- fmt.Errorf("missing FileActivity answer")
					return
				}
				for _, snap := range ans.FileActivity.Files {
					for _, peer := range snap.Others {
						if peer.Session == session {
							errs <- fmt.Errorf("session %s saw itself in Others", session)
							return
						}
					}
				}
			}
		}(g)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent call failed: %v", err)
	}

	// Malformed OpFileActivity returns RefusalBadRequest without writing to questions/.
	dialCtx, dCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer dCancel()
	conn, err := winio.DialPipeAccessImpLevel(dialCtx, pipe, windows.GENERIC_READ|windows.GENERIC_WRITE, winio.PipeImpLevelIdentification)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := conn.Write([]byte(`{"protocol":1,"op":"file-activity","fileActivity":{"session":""}}` + "\n")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 256)
	n, err := conn.Read(buf)
	if err != nil || !strings.Contains(string(buf[:n]), `"refusal":"bad-request"`) {
		t.Fatalf("malformed reply = %q err=%v, want bad-request", buf[:n], err)
	}
	if lines, _, err := readQuestions(qLog.dir); err != nil || len(lines) != 0 {
		t.Errorf("questions log wrote %d lines (err=%v) for base op, want 0", len(lines), err)
	}
	if _, err := os.Stat(filepath.Join(dataDir, callStatsFolder)); !os.IsNotExist(err) {
		t.Errorf("callstat folder should not exist for OpFileActivity, err=%v", err)
	}
}
