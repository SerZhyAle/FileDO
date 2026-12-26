//go:build windows

package callstat

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// known is the catalog of these tests.
func known(w string) bool {
	return slices.Contains([]string{"copy", "list", "secure", "undo", "query", "query processes", "--exclude-dir", "--json", "--name", "--stop-file"}, w)
}

func TestShapeHoldsNoNames(t *testing.T) {
	for _, c := range []struct {
		args    []string
		verb    string
		options []string
	}{
		{nil, "", nil},
		{[]string{`C:\Private Folder`, "info", "nohist"}, "(target)", []string{"info", "nohist"}},
		{[]string{"copy", `P:\a`, `T:\b`, "replace", "--exclude-dir", "customer", "--password=hunter2", "--json"}, "copy",
			[]string{"replace", "--exclude-dir", "--?", "--json"}},
		{[]string{"secure", "a.txt", "--hunter", "--events=x"}, "secure", []string{"--?", "--events"}},
		{[]string{"holidays", "info"}, "(target)", []string{"info"}},
		{[]string{"undo", "holidays"}, "undo", nil},
		{[]string{"query", "processes", "--name", "secret.exe"}, "query processes", []string{"--name"}},
		{[]string{"list", ".", "--Weird/Path=x"}, "list", nil},
		{[]string{"--json", "list", ".", "nohist"}, "list", []string{"nohist", "--json"}},
		{[]string{"--stop-file", "query", "nohist", "query", "processes"}, "query processes", []string{"--stop-file", "nohist"}},
		{[]string{"--json", `C:\Private Folder`, "info"}, "(target)", []string{"info", "--json"}},
		{[]string{"--json"}, "--json", nil},
	} {
		verb, options := shape(c.args, known)
		if verb != c.verb || !reflect.DeepEqual(options, c.options) {
			t.Errorf("shape(%q) = %q %q, want %q %q", c.args, verb, options, c.verb, c.options)
		}
	}
}

func slowPlace(d time.Duration) { time.Sleep(d) }

func TestLineOfASlowCall(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(EnvSwitch, "1")
	t.Setenv(EnvDir, dir)
	t.Cleanup(func() { current.Store(nil) })

	Begin("filedo", "test", []string{"copy", `C:\private\name.txt`, "--json"}, known)
	ended := Start("operation")
	slowPlace(150 * time.Millisecond)
	ended()
	Finish(11)
	Finish(0) // the second one writes nothing

	files, _ := filepath.Glob(filepath.Join(dir, "*.jsonl"))
	if len(files) != 1 {
		t.Fatalf("files: %v", files)
	}
	data, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(data), "\n") != 1 || strings.Contains(string(data), "private") {
		t.Fatalf("line: %s", data)
	}
	var l Line
	if err := json.Unmarshal(data, &l); err != nil {
		t.Fatal(err)
	}
	if l.Exit != 11 || l.Verb != "copy" || l.Stages["operation"].Ms < 140 || l.Samples == 0 {
		t.Errorf("line: %+v", l)
	}
	if l.Ms < l.Stages["operation"].Ms {
		t.Errorf("the call took %v ms, less than its stage", l.Ms)
	}
}

func TestOffWritesNothing(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "never")
	t.Setenv(EnvSwitch, "0")
	t.Setenv(EnvDir, dir)
	Begin("filedo", "test", []string{"list"}, known)
	Start("operation")()
	Finish(0)
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("the folder exists: %v", err)
	}
}

func TestAppendRemovesOldDays(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	old := filepath.Join(dir, "calls-"+now.AddDate(0, 0, -keepDays-1).Format("20060102")+".jsonl")
	kept := filepath.Join(dir, "calls-"+now.AddDate(0, 0, -keepDays).Format("20060102")+".jsonl")
	for _, f := range []string{old, kept} {
		if err := os.WriteFile(f, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := Append(dir, now, map[string]int{"v": 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Error("the old day is still there")
	}
	if _, err := os.Stat(kept); err != nil {
		t.Error("a kept day is gone")
	}
}

// A full day takes no more lines, and a new day makes room among the old ones.
func TestTheLimitsOfADayAndOfTheFolder(t *testing.T) {
	day, folder := dayLimit, folderLimit
	defer func() { dayLimit, folderLimit = day, folder }()
	dayLimit, folderLimit = 100, 250
	dir := t.TempDir()
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.Local)
	path := func(back int) string {
		return filepath.Join(dir, "calls-"+now.AddDate(0, 0, -back).Format("20060102")+".jsonl")
	}
	for back := 1; back <= 4; back++ {
		if err := os.WriteFile(path(back), make([]byte, 110), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 20; i++ {
		if err := Append(dir, now, "ten bytes."); err != nil {
			t.Fatal(err)
		}
	}
	st, err := os.Stat(path(0))
	if err != nil {
		t.Fatal(err)
	}
	if st.Size() <= 100 || st.Size() > 113 {
		t.Errorf("the full day holds %d bytes", st.Size())
	}
	for back, kept := range map[int]bool{1: true, 2: true, 3: false, 4: false} {
		if _, err := os.Stat(path(back)); (err == nil) != kept {
			t.Errorf("the file of %d days ago: %v, kept is %v", back, err, kept)
		}
	}
}

func TestParentIsTheParentProcess(t *testing.T) {
	if got, want := parent(), os.Getppid(); got != want {
		t.Errorf("parent() = %d, want %d", got, want)
	}
}
