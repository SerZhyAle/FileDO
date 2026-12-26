package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// CLI-EVENT-STREAM 0.25 item Z (FILEDO-1018): the same-minute suffix.

func TestBackupDatedParse_Suffix(t *testing.T) {
	for name, want := range map[string]int{
		"X-2611171300.zip": 1, "x-2611171300-2.ZIP": 2, "X-2611171300-10.zip": 10, "X-2611171300-999.zip": 999,
		"X-2611171300-0.zip": 0, "X-2611171300-1.zip": 0, "X-2611171300-02.zip": 0, "X-2611171300-1000.zip": 0,
		"X-2611171300-2-3.zip": 0, "X-2611171300-2a.zip": 0, "X-2611171300-.zip": 0,
		"X-2611171300-2611171400.zip": 0, "X-2602291300-2.zip": 0, "XY-2611171300-2.zip": 0,
	} {
		_, seq, ok := backupDatedParse(name, "X", ".zip")
		if ok != (want > 0) || seq != want {
			t.Errorf("%s = (%d, %v), want %d", name, seq, ok, want)
		}
	}
}

func TestBackupKeepSelect_SameMinute(t *testing.T) {
	now := time.Date(2026, 11, 17, 13, 0, 0, 0, time.Local)
	names := []string{"X-2610011200-10.zip", "X-2610011200-2.zip", "X-2610011200.zip", "X-2611171300.zip", "X-2611171300-2.zip"}
	sel := backupKeepSelect(names, "X", ".zip", 7, true, now, "X-2611171300-2.zip")
	want := []string{"X-2610011200-2.zip", "X-2610011200-10.zip"}
	if !reflect.DeepEqual(sel.retire, want) || sel.keptCount != 3 || sel.monthlyKept != 1 {
		t.Errorf("selection = %+v, want retire %q, 3 kept, 1 monthly", sel, want)
	}
}

func TestBackupDatedSlot(t *testing.T) {
	dir := t.TempDir()
	at := time.Date(2026, 11, 17, 13, 0, 0, 0, time.Local)
	d := &backupDated{dir: dir, stem: "X", now: at, seq: 1, exts: []string{".zip"}}
	put := func(name string) {
		t.Helper()
		writeSetFiles(t, dir, name)
	}
	free := func(want string) {
		t.Helper()
		seq, err := d.free(1)
		if err != nil || filepath.Base(d.path(seq, ".zip")) != want {
			t.Fatalf("free = (%d, %v), want %s", seq, err, want)
		}
		d.seq = seq
	}
	free("X-2611171300.zip")
	put("X-2611171300.zip")
	free("X-2611171300-2.zip")
	put("X-2611171300-2.zip")
	put("X-2611171300-4.zip")
	free("X-2611171300-3.zip")

	// The chosen name is taken before the commit: never replaced.
	partial := d.path(d.seq, ".zip") + ".filedo-partial"
	if err := os.WriteFile(partial, []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	put("X-2611171300-3.zip")
	if err := d.publish(backupDatedMove{partial, ".zip"}); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "X-2611171300-5.zip")); d.seq != 5 || err != nil || string(b) != "mine" {
		t.Fatalf("publish won %d: %q %v", d.seq, b, err)
	}

	// A sealed pair shares one number.
	pair := &backupDated{dir: dir, stem: "X", now: at, exts: []string{".zip", fdsecExtension}}
	if seq, err := pair.free(1); err != nil || seq != 6 {
		t.Fatalf("pair free = (%d, %v), want 6", seq, err)
	}

	for seq := 1; seq <= backupDatedMaxSeq; seq++ {
		if _, err := os.Lstat(d.path(seq, ".zip")); err != nil {
			put(filepath.Base(d.path(seq, ".zip")))
		}
	}
	if _, err := d.free(1); err == nil || failureExitCode(err) != 10 || reasonOf(err) != reasonBackupDestinationRefused {
		t.Fatalf("exhausted minute = %v, want class 10 refusal", err)
	}
}

func TestBackupKeepStemLimit_Suffix(t *testing.T) {
	if why := backupKeepStemProblem(strings.Repeat("a", 233)); why != "" {
		t.Errorf("233 units refused: %s", why)
	}
	if backupKeepStemProblem(strings.Repeat("a", 234)) == "" {
		t.Error("234 units accepted")
	}
}

// Three runs within one minute, set and non-set, plain and sealed, end in three
// copies; a legacy name stays a member.
func TestBackupDated_ThreeRunsOneMinute(t *testing.T) {
	cases := map[string][]string{
		"set plain":       {"stem", "X", "keep-days", "7"},
		"set sealed":      {"stem", "X", "keep-days", "7", "sec", "p:pw"},
		"auto plain":      nil,
		"auto sealed":     {"sec", "p:pw"},
		"auto sealed zip": {"sec", "keep-zip", "p:pw"},
	}
	for label, words := range cases {
		t.Run(label, func(t *testing.T) {
			e := newGenEnv(t)
			writeSetFiles(t, e.src, "a.txt")
			// Start early in a minute so the three runs share it.
			if s := time.Now().Second(); s > 50 {
				t.Skip("too close to the end of the minute")
			}
			for i := 0; i < 3; i++ {
				args := append([]string{e.src, "to", e.dest, "level", "1"}, words...)
				o, err := parseBackupArgs("backup", args)
				if err != nil {
					t.Fatal(err)
				}
				currentRun = &runOutcome{numbers: make(map[string]interface{})}
				if err := runBackup(o, &HistoryLogger{}); err != nil {
					t.Fatalf("run %d: %v", i+1, err)
				}
			}
			entries, err := os.ReadDir(e.dest)
			if err != nil {
				t.Fatal(err)
			}
			perExt, suffixed := map[string]int{}, map[string]int{}
			for _, en := range entries {
				ext := filepath.Ext(en.Name())
				perExt[ext]++
				body := strings.TrimSuffix(en.Name(), ext)
				if _, seq := backupDatedSuffix(body); seq > 1 {
					suffixed[ext]++
				}
			}
			want := 1
			if label == "auto sealed zip" {
				want = 2
			}
			if len(perExt) != want {
				t.Fatalf("extensions %v", perExt)
			}
			for ext, n := range perExt {
				if n != 3 || suffixed[ext] != 2 {
					t.Errorf("%s: %d files, %d suffixed, want 3 and 2", ext, n, suffixed[ext])
				}
			}
		})
	}
}
