package sizehist

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

const gib = int64(1) << 30

func look(total int64, folders map[string]int64, unread ...string) *Look {
	l := &Look{TakenAt: time.Unix(1, 0), Depth: Depth, Total: total}
	for p, s := range folders {
		l.Folders = append(l.Folders, Folder{Path: p, Size: s})
	}
	for _, p := range unread {
		l.Blind = append(l.Blind, NewBlind(p, Depth))
	}
	return l
}

func TestTheFolderThatGotTheBytesIsNamedFirst(t *testing.T) {
	prev := look(100, map[string]int64{"a": 60, "a/b": 50, "c": 40})
	cur := look(100+gib+5, map[string]int64{"a": 65 + gib, "a/b": 50 + gib, "c": 40, "n": 7})
	grew := Compare(prev, cur).Grew()
	if len(grew) != 2 || grew[0].Path != "a/b" || grew[0].Delta() != gib || grew[1].Path != "n" || grew[1].Kind != New {
		t.Fatalf("grew = %+v", grew)
	}
}

func TestAFolderThatCouldNotBeReadIsNotShrunk(t *testing.T) {
	prev := look(100, map[string]int64{"a": 60, "a/b": 50, "c": 40})
	// "a" cannot be opened now: it measures 0 and what was inside is not there.
	cur := look(30, map[string]int64{"a": 0, "c": 30}, "a")
	d := Compare(prev, cur)
	shrank := d.Shrank()
	if len(shrank) != 1 || shrank[0].Path != "c" {
		t.Fatalf("shrank = %+v", shrank)
	}
	if d.Folders["a"].Kind != Unreadable || d.Folders["a/b"].Kind != Unreadable || d.Total.Kind != Unreadable {
		t.Fatalf("a = %v, a/b = %v, total = %v", d.Folders["a"], d.Folders["a/b"], d.Total)
	}
	// Read again: what comes back is not growth either.
	back := Compare(cur, prev)
	if len(back.Grew()) != 1 || back.Grew()[0].Path != "c" {
		t.Fatalf("grew = %+v", back.Grew())
	}
}

func TestWhatWasNeverReadableDoesNotHideAChange(t *testing.T) {
	prev := look(100, map[string]int64{"a": 100}, "a/locked")
	cur := look(40, map[string]int64{"a": 40}, "a/locked")
	d := Compare(prev, cur)
	if len(d.Shrank()) != 1 || d.Total.Kind != Shrunk || len(d.NotCompared()) != 0 {
		t.Fatalf("shrank = %+v, total = %+v", d.Shrank(), d.Total)
	}
}

func TestOnlyFoldersBothLooksHoldAreCompared(t *testing.T) {
	prev := look(10, map[string]int64{"a": 10})
	prev.Depth = 1
	d := Compare(prev, look(10, map[string]int64{"a": 10, "a/b": 10}))
	if len(d.Folders) != 1 || len(d.Grew()) != 0 {
		t.Fatalf("folders = %+v", d.Folders)
	}
}

func TestNoFileNameIsKept(t *testing.T) {
	if b := NewBlind("a/secret.txt", Depth); b.At != "a" {
		t.Fatalf("at = %q", b.At)
	}
}

func TestKeepsTheLastTenAndOneForEachMonth(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "looks")
	if l, err := Latest(dir); l != nil || err != nil {
		t.Fatalf("first look: %v, %v", l, err)
	}
	at := func(month time.Month, day int) time.Time { return time.Date(2026, month, day, 12, 0, 0, 0, time.Local) }
	var times []time.Time
	times = append(times, at(1, 3), at(1, 20), at(2, 5))
	for day := 1; day <= 12; day++ {
		times = append(times, at(3, day))
	}
	for i, when := range times {
		if err := Save(dir, &Look{Root: `D:\x`, TakenAt: when, Depth: Depth, Total: int64(i)}); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 12 { // ten of March, one of January, one of February
		t.Fatalf("%d looks kept", len(entries))
	}
	l, err := Latest(dir)
	if err != nil || l == nil || l.Total != int64(len(times)-1) {
		t.Fatalf("latest = %+v, %v", l, err)
	}
}

func TestTheLookBeforeAMoment(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "looks")
	first := time.Date(2026, 1, 1, 12, 0, 0, 0, time.Local)
	for i, when := range []time.Time{first, first.Add(time.Hour)} {
		if err := Save(dir, &Look{Root: `D:\x`, TakenAt: when, Depth: Depth, Total: int64(i)}); err != nil {
			t.Fatal(err)
		}
	}
	l, err := LatestBefore(dir, first.Add(time.Minute))
	if err != nil || l == nil || l.Total != 0 {
		t.Fatalf("look before the second = %+v, %v", l, err)
	}
	if l, err = LatestBefore(dir, first); l != nil || err != nil {
		t.Fatalf("look before the first = %+v, %v", l, err)
	}
}

func TestAnotherVolumeHasItsOwnLooks(t *testing.T) {
	if Dir("s", `E:\`, "1") == Dir("s", `E:\`, "2") || Dir("s", `E:\A`, "1") != Dir("s", `e:\a`, "1") {
		t.Fatal("key")
	}
}
