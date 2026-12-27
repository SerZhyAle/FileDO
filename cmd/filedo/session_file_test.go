//go:build windows

package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"golang.org/x/sys/windows"

	"filedo/statedir"
)

// sessionFileFixture is a folder with what the answers about one file can differ by.
func sessionFileFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for _, dir := range []string{"sub", "target"} {
		if err := os.Mkdir(filepath.Join(root, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for name, content := range map[string]string{
		"crlf.txt":     "one\r\ntwo\nthree\r\n",
		"bom.txt":      "\xef\xbb\xbf\xd0\xbf <&>\nlast",
		"empty.txt":    "",
		"one.byte":     "x",
		"image.png":    "\x89PNG\r\n\x1a\n\x00\x00\x00\x0dIHDR\x00\x00\x00\x05\x00\x00\x00\x07\x08\x06\x00\x00\x00",
		"binary.txt":   "a\x00b",
		"program.dat":  "MZ\x90\x00",
		"tool.exe":     "not a program",
		"box.fdd":      "not a disk",
		"large.txt":    strings.Repeat("0123456\n", int(sessionMaxFile/8)+1),
		`target\t.txt`: "t\n",
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "crlf.txt:Zone.Identifier"), []byte("[ZoneTransfer]\r\nZoneId=3\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	makeJunction(t, filepath.Join(root, "linked"), filepath.Join(root, "target"))
	return root
}

// The answer made without a child is the command's own, field by field.
func TestSessionFileParity(t *testing.T) {
	root := sessionFileFixture(t)
	state := t.TempDir()
	at := func(name string) string { return filepath.Join(root, name) }
	for _, argv := range [][]string{
		{"read-text", "crlf.txt"},
		{"read-text", "crlf.txt", "--keep-eol", "--only", "text"},
		{"read-text", at("bom.txt"), "--encoding", "utf-8", "--only=lines"},
		{"read-text", "crlf.txt", "--head", "2"},
		{"read-text", "crlf.txt", "--tail", "1", "--keep-eol"},
		{"read-text", "crlf.txt", "--lines", "2-"},
		{"read-text", "large.txt", "--offset", "-16", "--length", "8"},
		{"read-text", "large.txt", "--offset", "1048000"},
		{"read-text", "binary.txt", "--base64"},
		{"read-text", "crlf.txt", `sub\..\bom.txt`, "empty.txt"},
		{"info", at("crlf.txt")},
		{at("empty.txt"), "info"},
		{at("one.byte"), "info", "nohist"},
		{at("image.png"), "info"},
		{at("large.txt"), "info"},
		{"info", at("binary.txt"), "--text"},
		{"info", at("bom.txt"), "--hash=md5", "--text"},
		{"hash", "crlf.txt"},
		{"hash", at("empty.txt"), "--algo", "sha512"},
		{"hash", "bom.txt", "--crc32"},
	} {
		cli := exec.Command(filedoExe, append([]string{"--json", "--no-history"}, argv...)...)
		cli.Dir = root
		cli.Env = append(os.Environ(), statedir.EnvOverride+"="+state)
		want, err := cli.Output()
		if err != nil {
			t.Fatalf("cli %v: %v (%s)", argv, err, want)
		}
		ans, handled := tryInProcess(context.Background(), argv, root)
		if !handled {
			t.Errorf("%v: left to a child", argv)
			continue
		}
		got, _ := mcpAnswerResult(ans)["structuredContent"].(json.RawMessage)
		if !reflect.DeepEqual(steadyAnswer(t, got), steadyAnswer(t, want)) {
			t.Errorf("%v:\n got %s\nwant %s", argv, got, want)
		}
	}
}

// Every refusal, every error and every place where a read can hang belongs to a
// child, so the answer is the command's own by construction.
func TestSessionFileLeavesToChild(t *testing.T) {
	root := sessionFileFixture(t)
	at := func(name string) string { return filepath.Join(root, name) }

	denied := at("one.byte")
	if out, err := exec.Command("icacls", denied, "/deny", "*S-1-1-0:(RD)").CombinedOutput(); err != nil {
		t.Fatalf("icacls: %v (%s)", err, out)
	}
	t.Cleanup(func() { _ = exec.Command("icacls", denied, "/remove:d", "*S-1-1-0").Run() })
	name, err := windows.UTF16PtrFromString(at("image.png"))
	if err != nil {
		t.Fatal(err)
	}
	locked, err := windows.CreateFile(name, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(locked)

	for _, argv := range [][]string{
		{"read-text", "missing.txt"},
		{"read-text", "crlf.txt", "missing.txt"},
		{"read-text", "binary.txt"},
		{"read-text", "large.txt"},
		{"read-text", denied},
		{"read-text", at("image.png"), "--base64"},
		{"read-text", "sub"},
		{"read-text", `linked\t.txt`},
		{"read-text", "crlf.txt", "--max-bytes", "1"},
		{"read-text", "crlf.txt", "--no-such-option"},
		{"read-text", `\\no-such-server\share\a.txt`},
		{"info", at("missing.txt")},
		{"info", "crlf.txt"},
		{"info", root},
		{at("tool.exe"), "info"},
		{at("program.dat"), "info"},
		{at("box.fdd"), "info"},
		{at("image.png"), "info"},
		{denied, "info"},
		{at("large.txt"), "info", "--hash=sha256"},
		{at("crlf.txt"), "info", "--acl"},
		{at("crlf.txt"), "test"},
		{at(`linked\t.txt`), "info"},
		{"hash", "missing.txt"},
		{"hash", "large.txt"},
		{"hash", root},
		{"hash", denied},
		{"hash", at("image.png")},
		{"hash", "crlf.txt", "--expect", strings.Repeat("0", 64)},
		{"hash", "crlf.txt", "--write", at("list.txt")},
		{"hash", `linked\t.txt`},
		{"hash", "crlf.txt", "--dry-run"},
	} {
		if ans, handled := tryInProcess(context.Background(), argv, root); handled {
			t.Errorf("%v: answered without a child: %+v", argv, ans)
		}
	}
	if _, err := os.Stat(at("list.txt")); err == nil {
		t.Error("a checksum list was written inside the resident process")
	}
}

// A stop and a panic end one call only.
func TestSessionFileStopAndPanic(t *testing.T) {
	root := sessionFileFixture(t)
	calls := [][]string{
		{"read-text", "crlf.txt"},
		{"read-text", "crlf.txt", "--base64"},
		{"info", filepath.Join(root, "crlf.txt")},
		{"hash", "crlf.txt"},
	}
	stopped, stop := context.WithCancel(context.Background())
	stop()
	late, release := context.WithTimeout(context.Background(), 0)
	defer release()
	for _, argv := range calls {
		if ans, handled := tryInProcess(stopped, argv, root); !handled || ans.Status != "stopped" || ans.ExitCode != 16 {
			t.Errorf("%v, stopped: handled=%v %+v", argv, handled, ans)
		}
		if ans, handled := tryInProcess(late, argv, root); !handled || ans.Reason != reasonTimeout {
			t.Errorf("%v, timed out: handled=%v %+v", argv, handled, ans)
		}
	}

	saved := inspectOpen
	defer func() { inspectOpen = saved }()
	inspectOpen = func(string) (*os.File, error) { panic("test") }
	for _, argv := range calls {
		if _, handled := tryInProcess(context.Background(), argv, root); handled {
			t.Errorf("%v: a panic was answered in-process", argv)
		}
		run := map[string]sessionCall{"read-text": sessionReadText, "info": sessionInfo, "hash": sessionHash}[argv[0]]
		args := argv[1:]
		if argv[0] == "info" {
			args = argv
		}
		if _, answered, _ := run(args, root, func() bool { return false }); answered {
			t.Errorf("%v: a panic counted as an answer", argv)
		}
	}
	inspectOpen = saved
	if _, handled := tryInProcess(context.Background(), calls[0], root); !handled {
		t.Error("no answer after a panic")
	}
}
