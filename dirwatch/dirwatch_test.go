//go:build windows

package dirwatch

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func start(t *testing.T, o Options) *Watcher {
	t.Helper()
	w, err := Start(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.Stop)
	return w
}

// until reads events up to the one asked for and returns all it read.
func until(t *testing.T, w *Watcher, kind Kind, path string) []Event {
	t.Helper()
	var seen []Event
	timeout := time.After(2 * time.Second)
	for {
		select {
		case e, ok := <-w.Events():
			if !ok {
				t.Fatalf("stream ended (%v) before %s %q; saw %v", w.Err(), kind, path, seen)
			}
			seen = append(seen, e)
			if e.Kind == kind && e.Path == path {
				return seen
			}
		case <-timeout:
			t.Fatalf("no %s %q; saw %v", kind, path, seen)
		}
	}
}

func write(t *testing.T, path, data string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func has(events []Event, path string) bool {
	return slices.ContainsFunc(events, func(e Event) bool { return e.Path == path || e.OldPath == path })
}

func TestChanges(t *testing.T) {
	for _, mode := range []Mode{ModeNotify, ModePoll} {
		t.Run(string(mode), func(t *testing.T) {
			dir := t.TempDir()
			w := start(t, Options{Root: dir, Poll: mode == ModePoll, PollInterval: 20 * time.Millisecond})
			if w.Mode() != mode {
				t.Fatalf("mode %s", w.Mode())
			}
			a, b := filepath.Join(dir, "a.txt"), filepath.Join(dir, "b.txt")
			write(t, a, "1")
			until(t, w, Created, "a.txt")
			write(t, a, "22")
			until(t, w, Modified, "a.txt")
			must(t, os.Rename(a, b))
			if mode == ModeNotify {
				seen := until(t, w, Renamed, "b.txt")
				if e := seen[len(seen)-1]; e.OldPath != "a.txt" {
					t.Fatalf("old name %q", e.OldPath)
				}
			} else if seen := until(t, w, Created, "b.txt"); !has(seen, "a.txt") {
				t.Fatalf("no deletion of the former name: %v", seen)
			}
			must(t, os.Remove(b))
			until(t, w, Deleted, "b.txt")
		})
	}
}

func TestSubfolders(t *testing.T) {
	for _, recursive := range []bool{true, false} {
		dir := t.TempDir()
		must(t, os.Mkdir(filepath.Join(dir, "sub"), 0o755))
		w := start(t, Options{Root: dir, Recursive: recursive})
		write(t, filepath.Join(dir, "sub", "in.txt"), "1")
		write(t, filepath.Join(dir, "last"), "1")
		seen := until(t, w, Created, "last")
		if has(seen, `sub\in.txt`) != recursive {
			t.Fatalf("recursive=%v: %v", recursive, seen)
		}
	}
}

func TestMasksAndExcludedFolder(t *testing.T) {
	for _, poll := range []bool{false, true} {
		dir := t.TempDir()
		must(t, os.Mkdir(filepath.Join(dir, "skip"), 0o755))
		w := start(t, Options{Root: dir, Recursive: true, Include: []string{"*.txt"}, Exclude: []string{"skip", "no*"},
			Poll: poll, PollInterval: 20 * time.Millisecond})
		write(t, filepath.Join(dir, "skip", "in.txt"), "1")
		write(t, filepath.Join(dir, "no.txt"), "1")
		write(t, filepath.Join(dir, "a.bin"), "1")
		write(t, filepath.Join(dir, "z.txt"), "1")
		for _, e := range until(t, w, Created, "z.txt") {
			if e.Path != "z.txt" {
				t.Fatalf("poll=%v: masked entry reported: %v", poll, e)
			}
		}
	}
	o := Options{Include: []string{"*.txt"}}
	if e, ok := o.filter(Event{Kind: Renamed, OldPath: "a.tmp", Path: "a.txt"}); !ok || e.Kind != Created {
		t.Fatalf("rename into the masks: %v %v", e, ok)
	}
	if e, ok := o.filter(Event{Kind: Renamed, OldPath: "a.txt", Path: "a.tmp"}); !ok || e.Kind != Deleted || e.Path != "a.txt" {
		t.Fatalf("rename out of the masks: %v %v", e, ok)
	}
}

func TestDebounce(t *testing.T) {
	const window = 100 * time.Millisecond
	t0 := time.Unix(1000, 0)
	ev := func(k Kind, p string) Event { return Event{Kind: k, Path: p} }
	ren := func(from, to string) Event { return Event{Kind: Renamed, OldPath: from, Path: to} }
	cases := []struct {
		name string
		in   []Event
		want []Event
	}{
		{"created+modified", []Event{ev(Created, "a"), ev(Modified, "a")}, []Event{ev(Created, "a")}},
		{"created+deleted", []Event{ev(Created, "a"), ev(Deleted, "a")}, nil},
		{"deleted+created", []Event{ev(Deleted, "a"), ev(Created, "a")}, []Event{ev(Modified, "a")}},
		{"modified+deleted", []Event{ev(Modified, "a"), ev(Deleted, "a")}, []Event{ev(Deleted, "a")}},
		{"rename+modified", []Event{ren("a", "b"), ev(Modified, "b")}, []Event{ren("a", "b")}},
		{"rename twice", []Event{ren("a", "b"), ren("b", "c")}, []Event{ren("a", "c")}},
		{"rename back", []Event{ren("a", "b"), ren("b", "a")}, []Event{ev(Modified, "a")}},
		{"rename+deleted", []Event{ren("a", "b"), ev(Deleted, "b")}, []Event{ev(Deleted, "a")}},
		{"created+rename", []Event{ev(Created, "a"), ren("a", "b")}, []Event{ev(Created, "b")}},
		{"rename over a rename", []Event{ren("x", "a"), ren("y", "a")}, []Event{ev(Deleted, "x"), ren("y", "a")}},
		{"atomic save", []Event{ev(Created, "t"), ev(Deleted, "a"), ren("t", "a")}, []Event{ev(Modified, "a")}},
	}
	for _, c := range cases {
		d := newDebouncer(window)
		for _, e := range c.in {
			if out := d.add(e, t0); out != nil {
				t.Fatalf("%s: sent at once: %v", c.name, out)
			}
		}
		if out := d.due(t0.Add(window - 1)); len(out) != 0 {
			t.Fatalf("%s: early: %v", c.name, out)
		}
		if out := d.due(t0.Add(window)); !slices.Equal(out, c.want) {
			t.Fatalf("%s: got %v want %v", c.name, out, c.want)
		}
	}

	// never quiet: still reported after 10 windows
	d := newDebouncer(window)
	now := t0
	for ; now.Before(t0.Add(maxWindows * window)); now = now.Add(window / 2) {
		d.add(ev(Modified, "a"), now)
		if out := d.due(now); len(out) != 0 {
			t.Fatalf("reported at %v", now.Sub(t0))
		}
	}
	if out := d.due(now); len(out) != 1 {
		t.Fatalf("a busy path was not reported: %v", out)
	}

	if out := newDebouncer(0).add(ev(Created, "a"), t0); len(out) != 1 {
		t.Fatalf("window 0: %v", out)
	}
}

func TestDebounceInAWatch(t *testing.T) {
	dir := t.TempDir()
	w := start(t, Options{Root: dir, Debounce: 100 * time.Millisecond})
	write(t, filepath.Join(dir, "gone"), "1")
	must(t, os.Remove(filepath.Join(dir, "gone")))
	write(t, filepath.Join(dir, "kept"), "1")
	if seen := until(t, w, Created, "kept"); len(seen) != 1 {
		t.Fatalf("not merged: %v", seen)
	}
}

func TestOverflow(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "old"), "1")
	w := start(t, Options{Root: dir, bufSize: 64})
	name := strings.Repeat("n", 100)
	write(t, filepath.Join(dir, name), "1")
	seen := until(t, w, Created, name)
	if !slices.ContainsFunc(seen, func(e Event) bool { return e.Kind == Overflow }) {
		t.Fatalf("no overflow before the difference: %v", seen)
	}
	if has(seen, "old") {
		t.Fatalf("an unchanged entry was reported: %v", seen)
	}
	long := strings.Repeat("o", 100)
	must(t, os.Rename(filepath.Join(dir, name), filepath.Join(dir, long)))
	until(t, w, Created, long)
}

func TestRootGone(t *testing.T) {
	for _, poll := range []bool{false, true} {
		dir := filepath.Join(t.TempDir(), "root")
		must(t, os.Mkdir(dir, 0o755))
		w := start(t, Options{Root: dir, Poll: poll, PollInterval: 20 * time.Millisecond})
		must(t, os.Remove(dir))
		until(t, w, RootGone, "")
		if _, open := <-w.Events(); open {
			t.Fatal("events after rootGone")
		}
		if !errors.Is(w.Err(), ErrRootGone) {
			t.Fatalf("poll=%v: %v", poll, w.Err())
		}
	}
}

func TestStopLeavesNoHandle(t *testing.T) {
	for _, poll := range []bool{false, true} {
		dir := filepath.Join(t.TempDir(), "root")
		must(t, os.Mkdir(dir, 0o755))
		ctx, cancel := context.WithCancel(context.Background())
		w, err := Start(ctx, Options{Root: dir, Recursive: true, Poll: poll, Debounce: DefaultDebounce})
		must(t, err)
		began := time.Now()
		cancel()
		for range w.Events() {
		}
		if took := time.Since(began); took > 500*time.Millisecond {
			t.Fatalf("poll=%v: stop took %v", poll, took)
		}
		if w.Err() != nil {
			t.Fatal(w.Err())
		}
		// A folder with an open handle would linger in "delete pending".
		must(t, os.Remove(dir))
		must(t, os.Mkdir(dir, 0o755))
	}
}

func TestStartRefusesAMissingFolder(t *testing.T) {
	if _, err := Start(context.Background(), Options{Root: filepath.Join(t.TempDir(), "none")}); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
}
