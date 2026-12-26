//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"filedo/shadowcopy"
)

const testVolume = `\\?\Volume{00000000-0000-0000-0000-000000000001}\`

type fakeShadows struct {
	now    time.Time
	copies []shadowcopy.Copy
	space  shadowcopy.Space
	next   int
	during func() // runs while a copy is being made
}

func newFakeShadows() *fakeShadows {
	return &fakeShadows{
		now:   time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC),
		space: shadowcopy.Space{Free: 100 << 30, Max: 10 << 30},
	}
}

func (f *fakeShadows) add(id string, made time.Time) {
	f.copies = append(f.copies, shadowcopy.Copy{ID: id, Volume: testVolume, Made: made, Provider: shadowcopy.SystemProvider})
}

func (f *fakeShadows) ids() []string {
	var ids []string
	for _, c := range f.copies {
		ids = append(ids, c.ID)
	}
	return ids
}

func (f *fakeShadows) keeper(t *testing.T, dir string) *keeper {
	calls := shadowCalls{
		volume: func(string) (string, error) { return testVolume, nil },
		make: func(string) (shadowcopy.Copy, error) {
			f.next++
			f.add(fmt.Sprintf("made-%d", f.next), f.now)
			made := f.copies[len(f.copies)-1]
			if f.during != nil {
				f.during()
			}
			return made, nil
		},
		list: func(string) ([]shadowcopy.Copy, error) { return slices.Clone(f.copies), nil },
		remove: func(id string) error {
			f.copies = slices.DeleteFunc(f.copies, func(c shadowcopy.Copy) bool { return c.ID == id })
			return nil
		},
		space: func(string) (shadowcopy.Space, error) { return f.space, nil },
	}
	return newKeeper(dir, calls, func() time.Time { return f.now }, t.Logf)
}

func take(t *testing.T, k *keeper, notBefore time.Time) (string, func()) {
	t.Helper()
	c, release, err := k.acquire(context.Background(), `I:\`, notBefore)
	if err != nil {
		t.Fatal(err)
	}
	return c.ID, release
}

func wantCopies(t *testing.T, f *fakeShadows, ids ...string) {
	t.Helper()
	if !slices.Equal(f.ids(), ids) {
		t.Fatalf("copies %v, want %v", f.ids(), ids)
	}
}

func TestShadowReuse(t *testing.T) {
	f := newFakeShadows()
	k := f.keeper(t, t.TempDir())
	run := f.now
	a, releaseA := take(t, k, run)
	f.now = f.now.Add(time.Second)
	b, releaseB := take(t, k, run)
	if a != b {
		t.Fatalf("two requests of one run got %s and %s", a, b)
	}
	c, releaseC := take(t, k, f.now)
	if c == a {
		t.Fatal("a later run got the older copy")
	}
	releaseA()
	wantCopies(t, f, "made-1", "made-2") // still under the second reader
	releaseB()
	wantCopies(t, f, "made-2")
	releaseC()
}

func TestShadowRemoval(t *testing.T) {
	f := newFakeShadows()
	dir := t.TempDir()
	k := f.keeper(t, dir)
	_, release := take(t, k, f.now)
	f.now = f.now.Add(time.Hour)
	k.sweep()
	wantCopies(t, f, "made-1") // never under a reader
	release()
	f.now = f.now.Add(shadowIdle)
	k.sweep()
	wantCopies(t, f)

	_, release = take(t, k, f.now)
	release()
	f.now = f.now.Add(shadowIdle - time.Second)
	k.sweep()
	wantCopies(t, f, "made-2")
	f.now = f.now.Add(time.Second)
	k.sweep()
	wantCopies(t, f)
	if _, err := os.Stat(filepath.Join(dir, shadowFile)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("%s is left: %v", shadowFile, err)
	}

	take(t, k, f.now)
	k.close()
	wantCopies(t, f) // at stop
	if _, _, err := k.acquire(context.Background(), `I:\`, f.now); err == nil {
		t.Fatal("a copy was given after the stop")
	}
}

func TestShadowCallerLeft(t *testing.T) {
	f := newFakeShadows()
	k := f.keeper(t, t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	f.during = cancel
	if _, _, err := k.acquire(ctx, `I:\`, f.now); !errors.Is(err, context.Canceled) {
		t.Fatalf("err %v", err)
	}
	wantCopies(t, f)
}

func TestShadowFailedMake(t *testing.T) {
	f := newFakeShadows()
	dir := t.TempDir()
	k := f.keeper(t, dir)
	k.calls.make = func(string) (shadowcopy.Copy, error) {
		f.add("another-program", f.now)
		return shadowcopy.Copy{}, errors.New("another one is being made")
	}
	if _, _, err := k.acquire(context.Background(), `I:\`, f.now); err == nil {
		t.Fatal("no error")
	}
	k.sweep()
	f.keeper(t, dir).sweep()
	wantCopies(t, f, "another-program")
}

func TestShadowAfterCrash(t *testing.T) {
	f := newFakeShadows()
	dir := t.TempDir()
	f.add("earlier", f.now.Add(-time.Hour))
	f.add("listed", f.now)
	// The service dies while its copy is made: nothing after make is run.
	f.during = func() { panic("crash") }
	func() {
		defer func() { _ = recover() }()
		_, _, _ = f.keeper(t, dir).acquire(context.Background(), `I:\`, f.now)
	}()
	f.add("unlisted-earlier", f.now.Add(-time.Minute))
	wantCopies(t, f, "earlier", "listed", "made-1", "unlisted-earlier")
	f.during = nil
	f.keeper(t, dir).sweep()
	wantCopies(t, f, "earlier", "listed", "unlisted-earlier")

	// A crash with a finished copy: it is removed by its id.
	take(t, f.keeper(t, dir), f.now)
	f.keeper(t, dir).sweep()
	wantCopies(t, f, "earlier", "listed", "unlisted-earlier")
}

func TestShadowRoom(t *testing.T) {
	f := newFakeShadows()
	k := f.keeper(t, t.TempDir())
	f.space.Free = shadowMinFree - 1
	if _, _, err := k.acquire(context.Background(), `I:\`, f.now); !errors.Is(err, errShadowRoom) {
		t.Fatalf("little free space: %v", err)
	}
	f.space = shadowcopy.Space{Free: 100 << 30, Used: 81, Max: 100}
	f.add("restore-point", f.now)
	if _, _, err := k.acquire(context.Background(), `I:\`, f.now); !errors.Is(err, errShadowRoom) {
		t.Fatalf("full storage: %v", err)
	}
	wantCopies(t, f, "restore-point")
	f.space.Used = 80
	_, release := take(t, k, f.now)
	release()
}
