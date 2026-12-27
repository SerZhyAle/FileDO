package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// FILEDO-0442: `fdsec list` and `fdsec extract` on scratch containers made by
// the existing `secure`. The password is long enough for the fast derivation
// branch and only ever travels in a password file.

const entriesPw = "entries-password-0123456789-0123456789-0123456789-0123456789-0123456789"

var entriesFiles = map[string]string{
	"alpha-secret.txt":          "alpha",
	"inner-secret/beta.bin":     "beta beta",
	"inner-secret/deep/c.txt":   "gamma",
	"other-secret/zz-last.data": "the last stream of the container",
}

var entriesStamp = time.Date(2021, 3, 4, 5, 6, 7, 0, time.UTC)

// entriesFixture packs a folder and returns the work directory.
func entriesFixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range entriesFiles {
		p := filepath.Join(dir, "tree", filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, entriesStamp, entriesStamp); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "pw.txt"), []byte(entriesPw), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, code := run(t, dir, "tree", "secure", "pf:pw.txt"); code != 0 {
		t.Fatalf("secure: exit %d\n%s", code, out)
	}
	return dir
}

func mustNotExist(t *testing.T, p string) {
	t.Helper()
	if _, err := os.Lstat(p); !os.IsNotExist(err) {
		t.Fatalf("%s is there, want nothing (%v)", p, err)
	}
}

// filesUnder lists every file below root as slash paths.
func filesUnder(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	_ = filepath.Walk(root, func(p string, fi os.FileInfo, err error) error {
		if err == nil && !fi.IsDir() {
			rel, _ := filepath.Rel(root, p)
			out = append(out, filepath.ToSlash(rel))
		}
		return nil
	})
	slices.Sort(out)
	return out
}

func checkExtracted(t *testing.T, root string, names ...string) {
	t.Helper()
	slices.Sort(names)
	if got := filesUnder(t, root); !slices.Equal(got, names) {
		t.Fatalf("files under %s = %v, want %v", root, got, names)
	}
	for _, n := range names {
		b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(n)))
		if err != nil || string(b) != entriesFiles[n] {
			t.Fatalf("%s: %q, %v; want %q", n, b, err, entriesFiles[n])
		}
	}
}

func TestFdsecEntriesListAndExtract(t *testing.T) {
	dir := entriesFixture(t)
	out, code := run(t, dir, "fdsec", "list", "tree.fd-sec", "pf:pw.txt", "--json")
	if code != 0 {
		t.Fatalf("list: exit %d\n%s", code, out)
	}
	var answer struct {
		Data struct {
			IsTree  bool            `json:"isTree"`
			Entries []fdsecEntryRow `json:"entries"`
		} `json:"data"`
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "{") {
			if err := json.Unmarshal([]byte(line), &answer); err != nil {
				t.Fatalf("answer: %v\n%s", err, line)
			}
		}
	}
	got := map[string]int64{}
	for _, r := range answer.Data.Entries {
		if r.Dir {
			got[r.Path+"/"] = 0
			continue
		}
		got[r.Path] = r.Size
		if r.Modified != fdsecEntryTime(entriesStamp) {
			t.Errorf("%s modified %q", r.Path, r.Modified)
		}
	}
	want := map[string]int64{"inner-secret/": 0, "inner-secret/deep/": 0, "other-secret/": 0}
	for n, body := range entriesFiles {
		want[n] = int64(len(body))
	}
	if len(got) != len(want) || !answer.Data.IsTree {
		t.Fatalf("list = %v, want %v", got, want)
	}
	for n, size := range want {
		if s, ok := got[n]; !ok || s != size {
			t.Errorf("%s: listed %v/%d, want %d", n, ok, s, size)
		}
	}

	// Two chosen files (one through a list file) and one sub-folder.
	if err := os.WriteFile(filepath.Join(dir, "sel.txt"), []byte("other-secret\\zz-last.data\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, code = run(t, dir, "fdsec", "extract", "tree.fd-sec", "to", "out", "--entry", "alpha-secret.txt",
		"--entry", "inner-secret/deep", "--entries-from", "sel.txt", "pf:pw.txt")
	if code != 0 {
		t.Fatalf("extract: exit %d\n%s", code, out)
	}
	dest := filepath.Join(dir, "out")
	checkExtracted(t, dest, "alpha-secret.txt", "inner-secret/deep/c.txt", "other-secret/zz-last.data")
	if fi, err := os.Stat(filepath.Join(dest, "alpha-secret.txt")); err != nil || !fi.ModTime().Equal(entriesStamp) {
		t.Errorf("modification time not restored: %v", err)
	}

	// Nothing is replaced without being asked for.
	mine := filepath.Join(dest, "alpha-secret.txt")
	if err := os.WriteFile(mine, []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	again := []string{"fdsec", "extract", "tree.fd-sec", "to", "out", "--entry", "alpha-secret.txt", "pf:pw.txt"}
	out, code = run(t, dir, again...)
	if code == 0 || strings.Contains(out, "alpha-secret") {
		t.Fatalf("clash without a policy: exit %d\n%s", code, out)
	}
	if out, code = run(t, dir, append(again, "--on-conflict", "keep")...); code != 0 {
		t.Fatalf("keep: exit %d\n%s", code, out)
	}
	if out, code = run(t, dir, append(again, "-y")...); code != 0 {
		t.Fatalf("suffix: exit %d\n%s", code, out)
	}
	if b, _ := os.ReadFile(mine); string(b) != "mine" {
		t.Fatalf("the existing file was changed: %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(dest, "alpha-secret-1.txt")); string(b) != "alpha" {
		if b, _ = os.ReadFile(filepath.Join(dest, "alpha-secret (2).txt")); string(b) != "alpha" {
			t.Fatalf("no suffixed copy: %v", filesUnder(t, dest))
		}
	}

	// Asked for, it is replaced (--permanent keeps the Recycle Bin out of a test).
	if out, code = run(t, dir, append(again, "--on-conflict", "replace", "--permanent")...); code != 0 {
		t.Fatalf("replace: exit %d\n%s", code, out)
	}
	if b, _ := os.ReadFile(mine); string(b) != "alpha" {
		t.Fatalf("not replaced: %q", b)
	}

	// An entry that is not there, and the password on the command line.
	if out, code = run(t, dir, "fdsec", "extract", "tree.fd-sec", "to", "none", "--entry", "no-such", "pf:pw.txt"); code != 11 {
		t.Fatalf("missing entry: exit %d\n%s", code, out)
	}
	mustNotExist(t, filepath.Join(dir, "none"))
	if out, code = run(t, dir, "fdsec", "list", "tree.fd-sec", "p:"+entriesPw); code != 10 || strings.Contains(out, entriesPw) {
		t.Fatalf("p: password: exit %d\n%s", code, out)
	}
}

func TestFdsecEntriesRefusalsLeaveNothing(t *testing.T) {
	dir := entriesFixture(t)
	whole, err := os.ReadFile(filepath.Join(dir, "tree.fd-sec"))
	if err != nil {
		t.Fatal(err)
	}
	write := func(name string, b []byte) {
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	flipped := func(at int) []byte {
		b := slices.Clone(whole)
		b[at] ^= 1
		return b
	}
	write("bad.txt", []byte(entriesPw+"x"))
	write("head.fd-sec", flipped(40))
	write("cut.fd-sec", whole[:len(whole)/2])

	for _, c := range []struct {
		container, pw string
		code          int
	}{
		{"tree.fd-sec", "pf:bad.txt", 20},
		{"head.fd-sec", "pf:pw.txt", 20},
		{"cut.fd-sec", "pf:pw.txt", 21},
	} {
		if out, code := run(t, dir, "fdsec", "extract", c.container, "to", "out", c.pw); code != c.code {
			t.Errorf("%s: extract exit %d, want %d\n%s", c.container, code, c.code, out)
		}
		mustNotExist(t, filepath.Join(dir, "out"))
		if out, code := run(t, dir, "fdsec", "list", c.container, c.pw); code != c.code {
			t.Errorf("%s: list exit %d, want %d\n%s", c.container, code, c.code, out)
		}
	}

	// One damaged entry stream: reported by entry, the others are written and
	// nothing of the damaged one stays.
	write("entry.fd-sec", flipped(len(whole)-4096+3))
	out, code := run(t, dir, "fdsec", "extract", "entry.fd-sec", "to", "partial", "pf:pw.txt")
	if code != 20 && code != 21 {
		t.Fatalf("damaged entry: exit %d\n%s", code, out)
	}
	if !strings.Contains(out, "damaged in the container: other-secret/zz-last.data") {
		t.Errorf("the damaged entry is not named:\n%s", out)
	}
	checkExtracted(t, filepath.Join(dir, "partial"), "alpha-secret.txt", "inner-secret/beta.bin", "inner-secret/deep/c.txt")
}

func TestFdsecEntriesFileContainer(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "pw.txt"), []byte(entriesPw), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "solo.txt"), []byte("solo body"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, code := run(t, dir, "solo.txt", "secure", "pf:pw.txt"); code != 0 {
		t.Fatalf("secure: exit %d\n%s", code, out)
	}
	found, _ := filepath.Glob(filepath.Join(dir, "*.fd-sec"))
	if len(found) != 1 {
		t.Fatalf("containers: %v", found)
	}
	out, code := run(t, dir, "fdsec", "list", found[0], "pf:pw.txt")
	if code != 0 || !strings.Contains(out, "solo.txt") {
		t.Fatalf("list: exit %d\n%s", code, out)
	}
	if out, code = run(t, dir, "fdsec", "extract", found[0], "to", "out", "--entry", "solo.txt", "pf:pw.txt"); code != 0 {
		t.Fatalf("extract: exit %d\n%s", code, out)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "out", "solo.txt")); string(b) != "solo body" {
		t.Fatalf("restored %q", b)
	}
}

// waitReady starts an extraction into a temporary folder and returns once the
// run says where it is.
func waitReady(t *testing.T, dir string, args ...string) (wait func() error, kill func(), folder string, output func() string) {
	t.Helper()
	cmd, output := startFiledo(t, dir, args...)
	kill = func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }
	for deadline := time.Now().Add(4 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		s := output()
		if i := strings.Index(s, fdsecExtractReadyNote); i >= 0 {
			if rest := s[i+len(fdsecExtractReadyNote):]; strings.Contains(rest, "\n") {
				return cmd.Wait, kill, strings.TrimSpace(rest[:strings.IndexByte(rest, '\n')]), output
			}
		}
	}
	kill()
	t.Fatalf("the temporary folder was never announced:\n%s", output())
	return nil, nil, "", nil
}

func TestFdsecEntriesTemporaryFolder(t *testing.T) {
	dir := entriesFixture(t)
	stop := filepath.Join(dir, "s.stop")
	events := filepath.Join(dir, "e.jsonl")
	extract := []string{"fdsec", "extract", "tree.fd-sec", "--temp", "--entry", "inner-secret", "pf:pw.txt"}

	// The run ends on a stop: the folder and everything under it goes.
	wait, _, folder, output := waitReady(t, dir, append([]string{"--stop-file", stop, "--events", events}, extract...)...)
	checkExtracted(t, folder, "inner-secret/beta.bin", "inner-secret/deep/c.txt")
	if err := os.WriteFile(stop, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := wait(); err != nil {
		t.Fatalf("a stop closes cleanly: %v\n%s", err, output())
	}
	mustNotExist(t, folder)
	if left := filesUnder(t, revealRoot(dir)); len(left) != 0 {
		t.Fatalf("left in the sandbox root: %v", left)
	}
	// No entry name in the event file or the history.
	for _, f := range []string{events, filepath.Join(dir, "history.json"), filepath.Join(dir, historyPendingName)} {
		if b, err := os.ReadFile(f); err == nil && (strings.Contains(string(b), "inner-secret") || strings.Contains(string(b), entriesPw)) {
			t.Errorf("%s carries a sealed name or the password:\n%s", f, b)
		}
	}

	// A crash leaves it; the next start sweeps it.
	_ = os.Remove(stop)
	_, kill, folder, _ := waitReady(t, dir, append([]string{"--stop-file", stop}, extract...)...)
	kill()
	if _, err := os.Stat(folder); err != nil {
		t.Fatalf("the killed run's folder should still be there: %v", err)
	}
	if out, code := run(t, dir, "fdsec", "list", "tree.fd-sec", "pf:pw.txt"); code != 0 {
		t.Fatalf("next start: exit %d\n%s", code, out)
	}
	mustNotExist(t, folder)

	// Without a console or a stop file nobody could say when it ends.
	if out, code := run(t, dir, extract...); code == 0 {
		t.Fatalf("--temp with nobody to end it: exit 0\n%s", out)
	}
	if left := filesUnder(t, revealRoot(dir)); len(left) != 0 {
		t.Fatalf("left in the sandbox root: %v", left)
	}
}

func TestFdsecEntriesRedaction(t *testing.T) {
	got := redactCredentialArgs([]string{"fdsec", "extract", "c.fd-sec", "--temp", "--entry", "here", "--entry=deep/x",
		"--entries-from", "sel.txt", "to", "out", "stray", "p:pw"})
	want := []string{"fdsec", "extract", "c.fd-sec", "--temp", "--entry", "***", "--entry=***",
		"--entries-from", "sel.txt", "to", "out", "***", "p:***"}
	if !slices.Equal(got, want) {
		t.Fatalf("redacted = %q, want %q", got, want)
	}
}
