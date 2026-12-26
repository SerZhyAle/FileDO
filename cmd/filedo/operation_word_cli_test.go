package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestUnknownOperationWordIsUsageError is AUD-29-F3: a misspelt operation word
// after a target is a usage error (Not proven, exit 2), never the target's
// info and a Done that a script reads as success. The words that do mean
// info, and the history switch, still run it.
func TestUnknownOperationWordIsUsageError(t *testing.T) {
	dir, _ := workdir(t)
	sub := filepath.Join(dir, "dir")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{sub, "tset"},
		{sub, "fil", "100"},
		{filepath.Join(dir, "plain.txt"), "secrue"},
	} {
		events := filepath.Join(dir, "ev.jsonl")
		os.Remove(events)
		out, code := run(t, dir, append([]string{"--events", events}, args...)...)
		if code != 10 {
			t.Fatalf("filedo %q exited %d, want 10\n%s", args, code, out)
		}
		if v := lastResult(t, events)["verdict"]; v != "Not proven" {
			t.Fatalf("filedo %q ended %v, want Not proven\n%s", args, v, out)
		}
		if !strings.Contains(out, `Unknown command "`+args[1]+`"`) {
			t.Fatalf("filedo %q does not name the unknown word\n%s", args, out)
		}
	}
	// FILEDO-1198: a reading verb may follow its target; one that writes names its order.
	if err := os.WriteFile(filepath.Join(sub, "a.txt"), []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, verb := range []string{"list", "sizes", "check", "hash"} {
		out, code := run(t, dir, sub, verb, "--json")
		if code != 0 || !strings.Contains(out, `"command":"`+verb+`"`) {
			t.Fatalf("filedo <folder> %s exited %d\n%s", verb, code, out)
		}
	}
	for _, word := range []string{"list", "fill"} { // FILEDO-1211
		if out, code := run(t, dir, "device", word, "--json"); code != 11 || !strings.Contains(out, "does not exist") {
			t.Fatalf("filedo device %s exited %d\n%s", word, code, out)
		}
	}
	if out, code := run(t, dir, "device", filepath.VolumeName(dir), "info", "--json"); code != 0 {
		t.Fatalf("filedo device <drive> exited %d\n%s", code, out)
	}
	if out, code := run(t, dir, sub, "delete", "--yes"); code != 10 || !strings.Contains(out, "delete goes before its target: filedo delete ") {
		t.Fatalf("filedo <folder> delete exited %d\n%s", code, out)
	}
	if _, err := os.Stat(sub); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{sub},
		{sub, "info"},
		{sub, "i"},
		{sub, "short"},
		{sub, "s"},
		{sub, "info", "short"},
		{sub, "i", "s"},
		{sub, "nohist"},
		{sub, "no_history"},
		{sub, "INFO"},
	} {
		if out, code := run(t, dir, args...); code != 0 {
			t.Fatalf("filedo %q exited %d, want 0\n%s", args, code, out)
		}
	}
}

// TestHistorySwitchAfterUnknownWord is FILEDO-0462: the history switch is not an
// operation, so a bare unknown word answers the same Unknown command (exit 10)
// with `nohist` after it as without, while a path-like target that does not
// exist keeps its target-missing answer (exit 11).
func TestHistorySwitchAfterUnknownWord(t *testing.T) {
	dir, _ := workdir(t)
	for _, args := range [][]string{
		{"zzqqnone"},
		{"zzqqnone", "nohist"},
		{"zzqqnone", "no_history"},
	} {
		out, code := run(t, dir, args...)
		if code != 10 {
			t.Fatalf("filedo %q exited %d, want 10\n%s", args, code, out)
		}
		if !strings.Contains(out, `Unknown command "zzqqnone"`) {
			t.Fatalf("filedo %q does not name the unknown command\n%s", args, out)
		}
	}
	missing := filepath.Join(dir, "missing")
	for _, args := range [][]string{
		{missing},
		{missing, "nohist"},
	} {
		if out, code := run(t, dir, args...); code != 11 {
			t.Fatalf("filedo %q exited %d, want 11\n%s", args, code, out)
		}
	}
}
