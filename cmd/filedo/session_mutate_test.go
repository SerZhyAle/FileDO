//go:build windows

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"golang.org/x/sys/windows"

	"filedo/servwire"
)

var sessionRunNumber = regexp.MustCompile(`(run |filedo undo )\d+`)

// comparableAnswer is a parsed answer without what two runs never share: the
// times, the run number and the session's own envelope.
func comparableAnswer(t *testing.T, line []byte) interface{} {
	t.Helper()
	var v interface{}
	if err := json.Unmarshal(line, &v); err != nil {
		t.Fatalf("answer %.300s: %v", line, err)
	}
	var clean func(x interface{}) interface{}
	clean = func(x interface{}) interface{} {
		switch m := x.(type) {
		case map[string]interface{}:
			for k, val := range m {
				switch k {
				case "elapsedMs", "startedAt", "finishedAt", "kind", "requestId":
					delete(m, k)
				case "runId", "undoRunId":
					m[k] = "n"
				default:
					m[k] = clean(val)
				}
			}
		case []interface{}:
			for i := range m {
				m[i] = clean(m[i])
			}
		case string:
			return sessionRunNumber.ReplaceAllString(m, "${1}n")
		}
		return x
	}
	return clean(v)
}

// childFrame is what a session hands on when a child ran argv.
func childFrame(t *testing.T, argv []string) ([]byte, int) {
	t.Helper()
	_, raw, code := runJSONDispatch(t, append(argv, "--json", "nohist")...)
	answer := []byte(strings.TrimSpace(raw))
	if i := bytes.LastIndexByte(answer, '\n'); i >= 0 {
		answer = bytes.TrimSpace(answer[i+1:])
	}
	line, ok := childFrameBytes(answer, "r", argv[0], code)
	if !ok {
		t.Fatalf("child answer %s", answer)
	}
	return line, code
}

func inprocFrame(t *testing.T, argv []string, workDir string) []byte {
	t.Helper()
	ans, handled := tryInProcess(context.Background(), append([]string{"--json"}, argv...), workDir)
	if !handled {
		t.Fatalf("%v was left to a child", argv)
	}
	var out bytes.Buffer
	s := &engineServer{out: &out}
	s.emitMachineAnswerResultFor(&engineActiveCall{req: engineCallRequest{RequestID: "r"}}, ans)
	return out.Bytes()
}

// asOrdinaryUser lets a test of the in-process path run in an elevated process
// (the GitHub runner is one), where every change is left to a child on purpose.
func asOrdinaryUser(t *testing.T) {
	t.Helper()
	saved := undoProcessElevated
	undoProcessElevated = func() bool { return false }
	t.Cleanup(func() { undoProcessElevated = saved })
}

// undoJournals is every undo journal of the state folder without ids and times.
func undoJournals(t *testing.T) []string {
	t.Helper()
	dir, err := undoJournalDir()
	if err != nil {
		t.Fatal(err)
	}
	files, err := filepath.Glob(filepath.Join(dir, "run-*.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	stamps := regexp.MustCompile(`"(runId|createdAt|finishedAt|at|time)":("[^"]*"|\d+),?`)
	var out []string
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, stamps.ReplaceAllString(string(raw), ""))
		if err := os.Remove(f); err != nil {
			t.Fatal(err)
		}
	}
	return out
}

func assertSessionEqualsChild(t *testing.T, argv []string, workDir string, reset func()) {
	t.Helper()
	reset()
	undoJournals(t)
	want, _ := childFrame(t, argv)
	wantJournals := undoJournals(t)
	reset()
	got := inprocFrame(t, argv, workDir)
	gotJournals := undoJournals(t)
	if g, w := comparableAnswer(t, got), comparableAnswer(t, want); !reflect.DeepEqual(g, w) {
		t.Fatalf("%v\n got %s\nwant %s", argv, got, want)
	}
	if !reflect.DeepEqual(gotJournals, wantJournals) {
		t.Fatalf("%v: undo records\n got %v\nwant %v", argv, gotJournals, wantJournals)
	}
}

func TestSessionMkdir_EqualsTheCommand(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	asOrdinaryUser(t)
	root := filepath.Join(work, "m")
	reset := func() {
		if err := os.RemoveAll(root); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(root, "there"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, argv := range [][]string{
		{"mkdir", filepath.Join(root, "a", "b")},
		{"mkdir", filepath.Join(root, "there")},
		{"md", filepath.Join(root, "a"), filepath.Join(root, "there")},
		{"mkdir", filepath.Join(root, "p", "q"), "--permanent"},
		{"mkdir", os.TempDir()},
	} {
		assertSessionEqualsChild(t, argv, "", reset)
	}
	reset()
	inprocFrame(t, []string{"mkdir", `rel\x`}, root)
	if _, err := os.Stat(filepath.Join(root, "rel", "x")); err != nil {
		t.Fatalf("relative to the call's folder: %v", err)
	}
}

func TestSessionDelete_EqualsTheCommand(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	asOrdinaryUser(t)
	file := filepath.Join(work, "d.txt")
	reset := func() {
		if err := os.WriteFile(file, []byte("0123456789"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	assertSessionEqualsChild(t, []string{"delete", file, "--yes", "--permanent"}, "", reset)
	if _, err := os.Lstat(file); !os.IsNotExist(err) {
		t.Fatalf("the file is still there: %v", err)
	}
}

// Every case the session must not answer itself, so that the child's answer is
// the answer: refusals, a missing or protected target, a target in use.
func TestSessionMkdirAndDelete_LeaveTheRestToTheChild(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	asOrdinaryUser(t)
	file := filepath.Join(work, "keep.txt")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	readOnly := filepath.Join(work, "ro.txt")
	if err := os.WriteFile(readOnly, []byte("x"), 0o400); err != nil {
		t.Fatal(err)
	}
	busy := filepath.Join(work, "busy.txt")
	if err := os.WriteFile(busy, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	name, _ := windows.UTF16PtrFromString(busy)
	h, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)

	system := os.Getenv("SystemRoot")
	exe, _ := os.Executable()
	for _, argv := range [][]string{
		{"mkdir", file},
		{"mkdir", filepath.Join(file, "sub")},
		{"mkdir", filepath.Join(system, "filedo-1981-no")},
		{"mkdir", `\\server\share\x`},
		{"mkdir", filepath.Join(work, "x"), "--atomic"},
		{"mkdir", "help"},
		{"mkdir", `\\?\` + filepath.Join(work, "dot.")},
		{"delete", file, "--permanent"},
		{"delete", file, "--yes"},
		{"delete", file, "--yes", "--permanent", "--dry-run"},
		{"delete", file, readOnly, "--yes", "--permanent"},
		{"delete", work, "--yes", "--permanent"},
		{"delete", filepath.Join(work, "missing"), "--yes", "--permanent"},
		{"delete", filepath.Join(work, "*.txt"), "--yes", "--permanent"},
		{"delete", readOnly, "--yes", "--permanent"},
		{"delete", busy, "--yes", "--permanent"},
		{"delete", filepath.Join(system, "win.ini"), "--yes", "--permanent"},
		{"delete", exe, "--yes", "--permanent"},
	} {
		if ans, handled := tryInProcess(context.Background(), argv, work); handled {
			t.Errorf("%v answered in process: %+v", argv, ans)
		}
	}
	for _, p := range []string{file, readOnly, busy} {
		if _, err := os.Lstat(p); err != nil {
			t.Fatalf("%s: %v", p, err)
		}
	}
}

func junction(t *testing.T, link, target string) {
	t.Helper()
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
		t.Skipf("mklink /J unavailable: %v (%s)", err, out)
	}
	t.Cleanup(func() { _ = os.Remove(link) })
}

// A folder replaced by a link between the check and the change is refused.
func TestSessionMkdirAndDelete_RefuseATargetReplacedByALink(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	asOrdinaryUser(t)
	for name, argv := range map[string]func(dir string) []string{
		"mkdir": func(dir string) []string { return []string{"mkdir", filepath.Join(dir, "new")} },
		"delete": func(dir string) []string {
			return []string{"delete", filepath.Join(dir, "f.txt"), "--yes", "--permanent"}
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(work, name, "dir")
			other := filepath.Join(work, name, "other")
			for _, d := range []string{dir, other} {
				if err := os.MkdirAll(d, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(d, "f.txt"), []byte("x"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			swap := func() {
				if err := os.Rename(dir, dir+".gone"); err != nil {
					t.Fatal(err)
				}
				junction(t, dir, other)
			}
			savedMkdir, savedDelete := sessionMkdirBeforeCreate, sessionDeleteBeforeOpen
			sessionMkdirBeforeCreate, sessionDeleteBeforeOpen = swap, swap
			t.Cleanup(func() { sessionMkdirBeforeCreate, sessionDeleteBeforeOpen = savedMkdir, savedDelete })

			ans, handled := tryInProcess(context.Background(), argv(dir), "")
			if !handled || ans.ExitCode != 12 || ans.Reason != reasonProtectedTarget {
				t.Fatalf("want a refusal, got handled=%v %+v", handled, ans)
			}
			if _, err := os.Lstat(filepath.Join(other, "new")); !os.IsNotExist(err) {
				t.Fatalf("made a folder behind the link: %v", err)
			}
			if _, err := os.Stat(filepath.Join(other, "f.txt")); err != nil {
				t.Fatalf("removed a file behind the link: %v", err)
			}
		})
	}
}

func TestSessionSizes_EqualsTheCommand(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	asOrdinaryUser(t)
	root := filepath.Join(work, "s")
	if err := os.MkdirAll(filepath.Join(root, "a", "b"), 0o755); err != nil {
		t.Fatal(err)
	}
	links := int64(0)
	saved := askIndexService
	t.Cleanup(func() { askIndexService = saved })
	askIndexService = func(_ context.Context, req servwire.Request) (*servwire.Answer, error) {
		var answer servwire.Answer
		raw := `{"ok":true,"sizes":{}}`
		if err := json.Unmarshal([]byte(raw), &answer); err != nil {
			return nil, err
		}
		answer.Sizes.TotalBytes, answer.Sizes.TotalFiles, answer.Sizes.TotalFolders = 30, 3, int64(req.MaxDepth)
		answer.Sizes.RootFiles, answer.Sizes.RootBytes, answer.Sizes.SkippedLinks = 1, 10, &links
		return &answer, nil
	}
	for _, argv := range [][]string{
		{"sizes", root},
		{"sizes", root, "--depth", "3", "--limit", "1"},
	} {
		assertSessionEqualsChild(t, argv, "", func() {})
	}
	for _, argv := range [][]string{
		{"sizes", root, "--full-walk"},
		{"sizes", filepath.Join(root, "missing")},
		{"sizes", `\\server\share`},
	} {
		if _, handled := tryInProcess(context.Background(), argv, ""); handled {
			t.Errorf("%v answered in process", argv)
		}
	}
}
