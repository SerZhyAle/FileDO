//go:build windows

package main

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"filedo/statedir"
)

type testPlanEdit struct {
	Old string `json:"old"`
	New string `json:"new"`
}

type testPlanFile struct {
	Path  string         `json:"path"`
	Edits []testPlanEdit `json:"edits"`
}

func setPlanStdin(t *testing.T, files []testPlanFile) {
	t.Helper()
	body, err := json.Marshal(map[string]any{"files": files})
	if err != nil {
		t.Fatal(err)
	}
	prev := editPlanStdin
	editPlanStdin = strings.NewReader(string(body))
	t.Cleanup(func() { editPlanStdin = prev })
}

// planFixture writes three files with CRLF, LF and UTF-8 BOM and returns a plan
// of five edits for them, with the contents before and after.
func planFixture(t *testing.T) (plan []testPlanFile, before, after []string) {
	t.Helper()
	dir := t.TempDir()
	before = []string{
		"alpha\r\nbeta\r\ngamma\r\n",
		"one\ntwo\nthree\n",
		"\uFEFFred\r\ngreen\r\n",
	}
	after = []string{
		"ALPHA\r\nbeta\r\nGAMMA\r\n",
		"one\nTWO\n2b\nthree\n",
		"\uFEFFRED\r\nGREEN\r\n",
	}
	edits := [][]testPlanEdit{
		{{Old: "alpha", New: "ALPHA"}, {Old: "gamma", New: "GAMMA"}},
		{{Old: "two\nthree", New: "TWO\n2b\nthree"}},
		{{Old: "red", New: "RED"}, {Old: "green\n", New: "GREEN\n"}},
	}
	for i, text := range before {
		p := filepath.Join(dir, "f"+strconv.Itoa(i)+".txt")
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, testPlanFile{Path: p, Edits: edits[i]})
	}
	return plan, before, after
}

func checkPlanFiles(t *testing.T, plan []testPlanFile, want []string) {
	t.Helper()
	for i, f := range plan {
		got, err := os.ReadFile(f.Path)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != want[i] {
			t.Fatalf("file %d = %q, want %q", i, got, want[i])
		}
	}
}

func TestEditPlanWritesAllAndOneUndoReturnsThem(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	newFakeRecycleBackend(t)
	plan, before, after := planFixture(t)

	setPlanStdin(t, plan)
	ans, raw, code := runJSONDispatch(t, "replace-text", "--plan", "-", "--dry-run", "--json")
	if code != 0 || ans.Numbers["replacements"] != float64(5) || strings.Contains(raw, "beforeLines") {
		t.Fatalf("dry run code=%d raw=%s", code, raw)
	}
	checkPlanFiles(t, plan, before)

	setPlanStdin(t, plan)
	ans, raw, code = runJSONDispatch(t, "replace-text", "--plan", "-", "--json")
	if code != 0 || ans.Numbers["filesChanged"] != float64(3) || ans.Numbers["replacements"] != float64(5) {
		t.Fatalf("code=%d raw=%s", code, raw)
	}
	checkPlanFiles(t, plan, after)
	run, _ := ans.Numbers["runId"].(float64)

	setPlanStdin(t, plan)
	ans, raw, code = runJSONDispatch(t, "replace-text", "--plan", "-", "--json")
	if code != 0 || ans.Numbers["alreadyThere"] != float64(5) || ans.Numbers["filesChanged"] != float64(0) {
		t.Fatalf("second run code=%d raw=%s", code, raw)
	}
	checkPlanFiles(t, plan, after)

	if _, raw, code := runJSONDispatch(t, "undo", strconv.Itoa(int(run)), "--json"); code != 0 {
		t.Fatalf("undo code=%d raw=%s", code, raw)
	}
	checkPlanFiles(t, plan, before)
}

func TestEditPlanOneWrongEditChangesNothing(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	newFakeRecycleBackend(t)
	plan, before, _ := planFixture(t)
	plan[1].Edits[0].Old = "two\nthre3"

	setPlanStdin(t, plan)
	ans, raw, code := runJSONDispatch(t, "replace-text", "--plan", "-", "--json")
	if code != 10 || ans.Reason != reasonCountMismatch {
		t.Fatalf("code=%d raw=%s", code, raw)
	}
	for _, want := range []string{`(edit 1)`, `"closest"`, `"line":2`, `"differsAtLine":3`, `closest place: line 2`} {
		if !strings.Contains(strings.ReplaceAll(raw, `": `, `":`), want) {
			t.Fatalf("answer lacks %s: %s", want, raw)
		}
	}
	checkPlanFiles(t, plan, before)
}

func TestEditPlanAlreadyThere(t *testing.T) {
	once := textExpectRule{Count: 1}
	for _, c := range []struct {
		name, text, old, new string
		want                 bool
	}{
		{"replaced", "x\nbar\n", "foo", "bar", true},
		{"new holds old", "foo bar\n", "foo", "foo bar", true},
		{"not yet", "foo\n", "foo", "foo bar", false},
		{"old left outside", "foo bar\nfoo\n", "foo", "foo bar", false},
		{"removal is not proven", "a\n", "a\nb", "a", false},
		{"deletion", "a\n", "b", "", false},
		{"neither", "zzz\n", "foo", "bar", false},
	} {
		pair := textPairSpec{Old: c.old, New: c.new, Expect: once}
		if got := editAlreadyThere(c.text, pair, findExactMatches(c.text, c.old)); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

func TestEditPlanRefusals(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(f, []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	q := strconv.Quote(f)
	edit := `"edits":[{"old":"a","new":"b"}]`
	file := `{"path":` + q + `,` + edit + `}`
	for name, body := range map[string]string{
		"empty":         ``,
		"no files":      `{"files":[]}`,
		"unknown field": `{"files":[{"path":` + q + `,"edits":[{"old":"a","new":"b","expcet":2}]}]}`,
		"trailing data": `{"files":[` + file + `]} {}`,
		"listed twice":  `{"files":[` + file + `,` + file + `]}`,
		"no new":        `{"files":[{"path":` + q + `,"edits":[{"old":"a"}]}]}`,
		"missing file":  `{"files":[{"path":` + strconv.Quote(f+".none") + `,` + edit + `}]}`,
		"wildcard":      `{"files":[{"path":"*.txt",` + edit + `}]}`,
	} {
		prev := editPlanStdin
		editPlanStdin = io.Reader(strings.NewReader(body))
		_, _, err := loadEditPlan(&replaceTextOpts{planSource: "-", expect: textExpectRule{Count: 1}})
		editPlanStdin = prev
		if err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	for _, args := range [][]string{{"--plan", "-", f}, {"--plan", "-", "--regex"}, {"--plan", "-", "--append"}} {
		if _, err := parseReplaceTextArgs(args); err == nil {
			t.Errorf("args %v: accepted", args)
		}
	}
}
