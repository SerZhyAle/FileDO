package diskfollow

import (
	"context"
	"testing"

	"filedo/diskindex"
	"filedo/diskvolume"
)

func TestAnswerReadsTheOpenFilesOfItsScope(t *testing.T) {
	v := &counting{fake: newFake()}
	s := sample(v.fake) // a/f, a/deep/g, b
	h := v.create(s.b, "h", 5)
	var bytes int64
	f := Open(context.Background(), v, Options{Log: t.Logf, Changes: func(c FolderChange) { bytes += c.Bytes }})
	must(t, f.Poll())
	size := int64(1000)
	grow := func() {
		size += 1000
		for _, n := range []*node{s.f, s.g, h} {
			v.grow(n, size)
		}
	}
	grow()
	must(t, f.Poll()) // the first write made a record, the later ones do not

	// ask grows the three open files and returns the sum below the folder.
	ask := func(name string, scope Scope, wantCalls int64) int64 {
		t.Helper()
		grow()
		v.calls.Store(0)
		var got int64
		ran := false
		must(t, f.AnswerIn(scope, func(s Snapshot) error {
			ran = true
			dir, err := s.Index.Resolve(scope.Folder)
			if err != nil {
				return nil
			}
			list, err := s.Index.List(dir, diskindex.ListQuery{Kind: "file", MaxDepth: scope.Depth}, nil)
			got = list.MatchedBytes
			return err
		}))
		if calls := v.calls.Load(); calls != wantCalls || !ran {
			t.Errorf("%s: %d files read, want %d (asked: %v)", name, calls, wantCalls, ran)
		}
		return got
	}
	want := func(name string, got, files int64) {
		t.Helper()
		if got != files*size {
			t.Errorf("%s: %d bytes, want %d", name, got, files*size)
		}
	}
	want("one folder", ask("one folder", Scope{Folder: "a", Depth: 1}, 1), 1)
	want("two levels", ask("two levels", Scope{Folder: "a", Depth: 2}, 2), 2)
	want("subtree", ask("subtree", Scope{Folder: "A"}, 2), 2)
	want("root alone", ask("root alone", Scope{Depth: 1}, 0), 0)
	want("volume", ask("volume", Scope{}, 3), 3)
	ask("no file", Scope{Folder: "a", NoFiles: true}, 0)
	ask("no such folder", Scope{Folder: "missing"}, 0)

	// The journal names a moved folder and a second name; the scope follows both.
	v.move(s.deep, s.b, "deep2")
	want("after a move", ask("after a move", Scope{Folder: "b"}, 2), 2)
	s.f.names = append(s.f.names, &name{parent: s.b, name: "second", size: s.f.size}) // v.link would close the file
	v.log(s.f, s.b, diskvolume.ReasonHardLinkChange)
	must(t, f.Poll())
	want("second name", ask("second name", Scope{Folder: "b", Depth: 1}, 2), 2)
	same(t, f, v.fake, "at the end")
	if total := 3*size - 125 + size; bytes != total {
		t.Errorf("the history counts %d bytes, want %d", bytes, total)
	}
}
