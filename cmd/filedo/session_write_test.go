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
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"filedo/statedir"
)

const sessionWriteOld = "old\r\ntext\r\n"

func sessionWriteFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for _, dir := range []string{"sub", "target"} {
		if err := os.Mkdir(filepath.Join(root, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for name, content := range map[string]string{
		"old.txt":  sessionWriteOld,
		"wide.txt": "\xff\xfea\x00",
		"ro.txt":   sessionWriteOld,
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(filepath.Join(root, "ro.txt"), 0o400); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(root, "ro.txt"), 0o600) })
	makeJunction(t, filepath.Join(root, "linked"), filepath.Join(root, "target"))
	return root
}

func sessionWriteBytes(path string) []byte {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	return data
}

func sessionWriteNoPartial(t *testing.T, root string) {
	t.Helper()
	if left, _ := filepath.Glob(filepath.Join(root, "*.filedo-partial")); len(left) > 0 {
		t.Errorf("partial files left: %v", left)
	}
}

// The answer made without a child, and the file it leaves, are the command's own.
func TestSessionWriteParity(t *testing.T) {
	state := t.TempDir()
	for _, c := range []struct {
		file string
		argv []string
	}{
		{"new.txt", []string{"write-text", "new.txt", "--text", "one\ntwo\n"}},
		{"new.txt", []string{"wtext", "new.txt", "--text=", "nohist"}},
		{"old.txt", []string{"write-text", "old.txt", "--text", "new", "--replace"}},
		{"old.txt", []string{"write-text", "old.txt", "--text", "more\r\n", "--append"}},
		{"new.txt", []string{"write-text", "new.txt", "--text", "first", "--append"}},
		{"new.txt", []string{"write-text", "new.txt", "--text", "п <&>", "--encoding", "utf-16le", "--bom"}},
		{"wide.txt", []string{"write-text", "wide.txt", "--text", "b", "--append", "--encoding", "utf-16le", "--bom"}},
		{`sub\new.txt`, []string{"write-text", `sub\new.txt`, "--text", "x", "--bom"}},
		{"new.txt", []string{"write-text", "new.txt", "--text", "AAEC/w==", "--base64"}},
	} {
		theirs, ours := sessionWriteFixture(t), sessionWriteFixture(t)
		cli := exec.Command(filedoExe, append([]string{"--json", "--no-history"}, c.argv...)...)
		cli.Dir = theirs
		cli.Env = append(os.Environ(), statedir.EnvOverride+"="+state)
		want, err := cli.Output()
		if err != nil {
			t.Fatalf("cli %v: %v (%s)", c.argv, err, want)
		}
		ans, handled := tryInProcess(context.Background(), c.argv, ours)
		if !handled {
			t.Errorf("%v: left to a child", c.argv)
			continue
		}
		got, _ := mcpAnswerResult(ans)["structuredContent"].(json.RawMessage)
		escaped := func(p string) []byte { return []byte(strings.ReplaceAll(p, `\`, `\\`)) }
		got = bytes.ReplaceAll(got, escaped(ours), escaped(theirs))
		if !reflect.DeepEqual(steadyAnswer(t, got), steadyAnswer(t, want)) {
			t.Errorf("%v:\n got %s\nwant %s", c.argv, got, want)
		}
		a, b := sessionWriteBytes(filepath.Join(theirs, c.file)), sessionWriteBytes(filepath.Join(ours, c.file))
		if !bytes.Equal(a, b) {
			t.Errorf("%v: content %q, the command wrote %q", c.argv, b, a)
		}
		sessionWriteNoPartial(t, filepath.Dir(filepath.Join(ours, c.file)))
	}
}

// Every refusal and every error belongs to a child, with nothing changed.
func TestSessionWriteLeavesToChild(t *testing.T) {
	root := sessionWriteFixture(t)
	at := func(name string) string { return filepath.Join(root, name) }

	locked := at("locked.txt")
	if err := os.WriteFile(locked, []byte(sessionWriteOld), 0o600); err != nil {
		t.Fatal(err)
	}
	name, err := windows.UTF16PtrFromString(locked)
	if err != nil {
		t.Fatal(err)
	}
	held, err := windows.CreateFile(name, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(held)
	denied := at("target")
	if out, err := exec.Command("icacls", denied, "/deny", "*S-1-1-0:(WD)").CombinedOutput(); err != nil {
		t.Fatalf("icacls: %v (%s)", err, out)
	}
	t.Cleanup(func() { _ = exec.Command("icacls", denied, "/remove:d", "*S-1-1-0").Run() })

	for _, argv := range [][]string{
		{"write-text", "old.txt", "--text", "x"},
		{"write-text", "ro.txt", "--text", "x", "--replace"},
		{"write-text", "ro.txt", "--text", "x", "--append"},
		{"write-text", "locked.txt", "--text", "x", "--replace"},
		{"write-text", "locked.txt", "--text", "x", "--append"},
		{"write-text", `target\new.txt`, "--text", "x"},
		{"write-text", `C:\Windows\filedo-session-write.txt`, "--text", "x"},
		{"write-text", `linked\new.txt`, "--text", "x"},
		{"write-text", `missing\new.txt`, "--text", "x"},
		{"write-text", "sub", "--text", "x", "--replace"},
		{"write-text", "new.txt", "--text", strings.Repeat("x", int(sessionMaxFile)+1)},
		{"write-text", "new.txt", "--stdin"},
		{"write-text", "old.txt", "--text", "x", "--at", "0", "--replace"},
		{"write-text", "old.txt:note", "--text", "x"},
		{"write-text", "--writes-from", "list.json"},
		{"write-text", "wide.txt", "--text", "x", "--append"},
		{"write-text", "new.txt", "--text", "nohist"},
		{"write-text", "new.txt", "--text", "--max-bytes=5"},
		{"write-text", "new.txt", "--text", "x", "--max-bytes", "1MB"},
		{"write-text", "new.txt", "--text", "x", "--retry-locked", "1s"},
		{"write-text", "new.txt", "--text", "x", "--dry-run"},
		{"write-text", `\\no-such-server\share\a.txt`, "--text", "x"},
	} {
		if ans, handled := tryInProcess(context.Background(), argv, root); handled {
			t.Errorf("%.80q: answered without a child: %+v", argv, ans)
		}
	}
	for _, kept := range []string{"old.txt", "ro.txt"} {
		if got := sessionWriteBytes(at(kept)); string(got) != sessionWriteOld {
			t.Errorf("%s changed to %q", kept, got)
		}
	}
	if _, err := os.Stat(at("new.txt")); err == nil {
		t.Error("new.txt was written by a refused call")
	}
	sessionWriteNoPartial(t, root)
}

// A stop, a time limit and a panic before the rename leave the old file whole.
func TestSessionWriteStopAndPanic(t *testing.T) {
	root := sessionWriteFixture(t)
	replace := []string{"write-text", "old.txt", "--text", "new", "--replace"}
	unchanged := func(when string) {
		t.Helper()
		if got := sessionWriteBytes(filepath.Join(root, "old.txt")); string(got) != sessionWriteOld {
			t.Errorf("%s: old.txt is %q", when, got)
		}
		sessionWriteNoPartial(t, root)
	}

	stopped, stop := context.WithCancel(context.Background())
	stop()
	late, release := context.WithTimeout(context.Background(), 0)
	defer release()
	for _, argv := range [][]string{replace, {"write-text", "old.txt", "--text", "x", "--append"}} {
		if ans, handled := tryInProcess(stopped, argv, root); !handled || ans.ExitCode != 16 {
			t.Errorf("stopped: handled=%v %+v", handled, ans)
		}
		if ans, handled := tryInProcess(late, argv, root); !handled || ans.Reason != reasonTimeout {
			t.Errorf("timed out: handled=%v %+v", handled, ans)
		}
		unchanged("stopped before staging")
	}

	saved := writeTextBeforeCommit
	defer func() { writeTextBeforeCommit = saved }()
	staged, cancel := context.WithCancel(context.Background())
	defer cancel()
	writeTextBeforeCommit = func(string) error { cancel(); return nil }
	if ans, handled := tryInProcess(staged, replace, root); !handled || ans.ExitCode != 16 {
		t.Errorf("stopped after staging: handled=%v %+v", handled, ans)
	}
	unchanged("stopped after staging")

	writeTextBeforeCommit = func(string) error { panic("test") }
	if ans, handled := tryInProcess(context.Background(), replace, root); handled {
		t.Errorf("a panic before the rename was answered in-process: %+v", ans)
	}
	unchanged("panic before the rename")
}

// Two writers of one file leave the whole content of one of them.
func TestSessionWriteTwoWriters(t *testing.T) {
	root := sessionWriteFixture(t)
	texts := []string{strings.Repeat("a", 300000), strings.Repeat("b", 500000)}
	for range 10 {
		done := make(chan struct{})
		for _, text := range texts {
			go func() {
				defer func() { done <- struct{}{} }()
				argv := []string{"write-text", "old.txt", "--replace", "--text", text}
				if ans, handled := tryInProcess(context.Background(), argv, root); handled && ans.ExitCode != 0 {
					t.Errorf("writer: %+v", ans)
				}
			}()
		}
		<-done
		<-done
		if got := string(sessionWriteBytes(filepath.Join(root, "old.txt"))); got != texts[0] && got != texts[1] {
			t.Fatalf("mixed content of %d bytes", len(got))
		}
		sessionWriteNoPartial(t, root)
	}
}

// Rule R9 (FILEDO-1659, FILEDO-1717): sessionWriteText reconciles dead active undo
// markers before staging or opening the target file, so later reconciliation sees
// the killed run's disk state instead of the file created or appended by write-text.
func TestSessionWriteReconcilesActiveUndo(t *testing.T) {
	cases := []struct {
		name      string
		op        string
		writeArgs []string
		wantPhase string
		recycle   bool
	}{
		{
			name:      "killed delete before create",
			op:        undoOpDelete,
			writeArgs: []string{"write-text", "item.txt", "--text", "after"},
			wantPhase: undoPhaseDone,
			recycle:   true,
		},
		{
			name:      "killed delete before append",
			op:        undoOpDelete,
			writeArgs: []string{"write-text", "item.txt", "--text", "after", "--append"},
			wantPhase: undoPhaseDone,
			recycle:   true,
		},
		{
			name:      "killed create before create",
			op:        undoOpCreate,
			writeArgs: []string{"write-text", "item.txt", "--text", "after"},
			wantPhase: undoPhaseAborted,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			workDir, fake := setupUndoTestEnv(t)
			undoDir, err := undoJournalDir()
			if err != nil {
				t.Fatal(err)
			}
			target := filepath.Join(workDir, "item.txt")
			var firstRec recycleRecord
			entry := undoJournalLine{Kind: undoJournalEntry, Seq: 1, Op: tc.op, Phase: undoPhaseIntent, Size: 5}
			headerOp := "delete"
			if tc.recycle {
				if err := os.WriteFile(target, []byte("first"), 0o600); err != nil {
					t.Fatal(err)
				}
				firstRec, err = fake.Recycle(target)
				if err != nil {
					t.Fatal(err)
				}
				entry.Src = target
			} else {
				headerOp = "write-text"
				entry.Dst = target
				entry.NewSha256 = strings.Repeat("0", 64)
			}

			const runID = 901
			logPath := undoRunLogPath(undoDir, runID)
			activePath := undoActivePath(undoDir, runID)
			header := undoJournalLine{
				Kind:      undoJournalHeader,
				RunID:     runID,
				CreatedAt: time.Now().Add(-time.Second),
				Operation: headerOp,
				Undoable:  true,
				Storage:   "recycle",
			}
			if err := appendUndoLinesToRun(logPath, []undoJournalLine{header, entry}); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(activePath, []byte("999999\n"), 0o600); err != nil {
				t.Fatal(err)
			}

			ans, handled := tryInProcess(context.Background(), tc.writeArgs, workDir)
			if !handled || ans.ExitCode != 0 {
				t.Fatalf("handled=%v exit=%d msg=%s", handled, ans.ExitCode, ans.Message)
			}
			if got := string(sessionWriteBytes(target)); got != "after" {
				t.Fatalf("target content = %q, want %q", got, "after")
			}
			if _, err := os.Stat(activePath); !os.IsNotExist(err) {
				t.Fatalf("active marker should be removed before write, stat err: %v", err)
			}
			st, err := loadUndoRunFromPath(logPath)
			if err != nil {
				t.Fatal(err)
			}
			if st.Finished == nil || st.Finished.Status != "interrupted" {
				t.Fatalf("expected interrupted finish line, got %+v", st.Finished)
			}
			if len(st.Entries) != 1 || st.Entries[0].Phase != tc.wantPhase {
				t.Fatalf("expected entry phase %q, got %+v", tc.wantPhase, st.Entries)
			}
			if tc.recycle && st.Entries[0].RecycleData != firstRec.DataPath {
				t.Fatalf("expected recycle record %q, got %q", firstRec.DataPath, st.Entries[0].RecycleData)
			}
			sessionWriteNoPartial(t, workDir)
		})
	}
}
