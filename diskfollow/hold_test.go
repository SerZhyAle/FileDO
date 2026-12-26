package diskfollow

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"filedo/diskindex"
	"filedo/diskvolume"
)

type reads struct {
	*fake
	n atomic.Int64
}

func (v *reads) Read(ctx context.Context, id uint64, from int64, fn func(diskvolume.Record)) (int64, error) {
	v.n.Add(1)
	return v.fake.Read(ctx, id, from, fn)
}

// Questions that come while another catch-up runs share the one after it, and each
// sees what was on the disk when it was asked.
func TestQuestionsShareTheCatchUp(t *testing.T) {
	v := &reads{fake: newFake()}
	s := sample(v.fake)
	f := Open(context.Background(), v, Options{Log: t.Logf})
	must(t, f.Poll())
	v.n.Store(0)
	v.create(s.b, "first", 1)
	v.slow = 50 * time.Millisecond
	var all sync.WaitGroup
	ask := func(name string) {
		all.Go(func() {
			err := f.AnswerIn(Scope{Folder: "b", Depth: 1}, func(s Snapshot) error {
				dir, err := s.Index.Resolve("b")
				if err != nil {
					return err
				}
				list, err := s.Index.List(dir, diskindex.ListQuery{Kind: "file", Names: []string{name}}, nil)
				if err == nil && list.MatchedCount != 1 {
					return errors.New("the new file is missing")
				}
				return err
			})
			if err != nil {
				t.Errorf("%s: %v", name, err)
			}
		})
	}
	ask("first")
	time.Sleep(20 * time.Millisecond) // the first read is under way
	v.fake.mu.Lock()
	v.create(s.b, "second", 1)
	v.fake.mu.Unlock()
	for range 20 {
		ask("second")
	}
	all.Wait()
	if got := v.n.Load(); got > 3 {
		t.Errorf("%d reads of the journal for 21 questions", got)
	}
}

// An answer that takes long holds up neither another answer nor the saving.
func TestAnswersRunBesideEachOther(t *testing.T) {
	v := newFake()
	s := sample(v)
	f := filled(t, v, Options{Path: t.TempDir() + "/index.bin", Lag: 5 * time.Second})
	inside, goOn := make(chan struct{}), make(chan struct{})
	var all sync.WaitGroup
	all.Go(func() {
		must(t, f.Answer(func(Snapshot) error {
			close(inside)
			<-goOn
			return nil
		}))
	})
	<-inside
	must(t, f.Answer(func(Snapshot) error { return nil }))

	// A change waits for it, and the question that needs the change as well.
	v.create(s.a, "new", 1)
	polled := make(chan error, 1)
	go func() { polled <- f.Poll() }()
	select {
	case <-polled:
		t.Error("the index changed while an answer read it")
	case <-time.After(50 * time.Millisecond):
	}
	close(goOn)
	must(t, <-polled)
	all.Wait()
	same(t, f, v, "after both")
	must(t, f.Save())
	g := Open(context.Background(), v, Options{Path: f.opt.Path, Log: t.Logf})
	same(t, g, v, "the saved index")
}

// A question that gives up leaves the index to the others.
func TestLeavingQuestions(t *testing.T) {
	v := newFake()
	s := sample(v)
	f := filled(t, v, Options{Lag: 10 * time.Millisecond})
	for i := range 30 {
		v.create(s.a, string(rune('a'+i))+"x", 1)
		v.slow = time.Duration(9+i%3) * time.Millisecond
		var all sync.WaitGroup
		for range 8 {
			all.Go(func() {
				if err := f.Answer(func(Snapshot) error { return nil }); err != nil && !errors.Is(err, ErrBehind) {
					t.Error(err)
				}
			})
		}
		all.Wait()
		// The replaced disk may change only when no catch-up is left.
		for quiet := 0; quiet < 3; time.Sleep(time.Millisecond) {
			f.mu.Lock()
			f.askMu.Lock()
			if quiet++; f.next != nil {
				quiet = 0
			}
			f.askMu.Unlock()
			f.mu.Unlock()
		}
	}
	v.slow = 0
	f.opt.Lag = time.Second
	same(t, f, v, "at the end")
}
