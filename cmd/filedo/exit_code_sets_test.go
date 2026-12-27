package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// FILEDO-0968 C6: the exit codes a command lists are the codes it can return.
//
// Every failure takes its code from failureExitCode, by the kind of the error and not by the command. So a
// command that opens a path can end with each class a path can cause, whatever the command does with it.

// codesOf names the exit codes that the properties of a command make possible.
func codesOf(c *helpCommand) map[int]string {
	need := map[int]string{0: "every command can succeed", 10: "every command refuses a wrong argument"}
	path := false
	for _, target := range c.Targets {
		switch target.Kind {
		case "file", "folder", "mask", "network", "list-file", "fdsec-container", "fdd-container":
			path = true
		case "device":
			for _, code := range []int{2, 11, 12, 14} {
				need[code] = "it opens a drive"
			}
		}
	}
	if path {
		for _, code := range []int{2, 11, 12, 14, 15, 16} {
			need[code] = "it opens a path (failureExitCode)"
		}
		if c.Safety.Risk == "writes-user-data" {
			need[13] = "it writes where the disk can be full"
		}
	}
	for _, ref := range c.SharedOptionRefs {
		switch ref {
		case "verified":
			need[1] = "--verified finds a read-back difference"
		case "max-duration":
			need[2] = "--max-duration can end it"
		case "credential":
			for _, code := range []int{20, 21, 22} {
				need[code] = "it opens a container with a credential"
			}
		}
	}
	return need
}

func listedCodes(c *helpCommand) []int {
	var out []int
	for _, e := range c.ExitCodes {
		out = append(out, e.Code)
	}
	return out
}

func TestExitCodeSetsCoverWhatACommandCanReturn(t *testing.T) {
	cat, err := loadHelpCatalog()
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for i := range cat.Commands {
		c := &cat.Commands[i]
		if c.Family == "app" || c.Family == "developer" || c.Name == "mcp" || c.Name == "engine serve" {
			continue // the window program answers with its own closed list; mcp and engine serve speak a protocol
		}
		seen++
		listed := listedCodes(c)
		if !slices.IsSorted(listed) || len(slices.Compact(slices.Clone(listed))) != len(listed) {
			t.Errorf("%s: codes out of order or repeated: %v", c.Name, listed)
		}
		for code, why := range codesOf(c) {
			if !slices.Contains(listed, code) {
				t.Errorf("%s: code %d is not listed: %s", c.Name, code, why)
			}
		}
		for _, e := range c.ExitCodes {
			if e.Code != 1 {
				continue
			}
			// Code 1 is an answer about the target, so each command says which one.
			for _, ec := range cat.ExitCodes {
				if ec.Code == 1 && e.Meaning == ec.Label {
					t.Errorf("%s: code 1 has no meaning of its own in catalog/commands.json", c.Name)
				}
			}
			// A container command answers "no" with 20 or 21; only the read-back of --verified ends with 1.
			if (c.Family == "vd" || c.Family == "fdsec") && !slices.Contains(c.SharedOptionRefs, "verified") {
				t.Errorf("%s: code 1 is listed and cannot be returned", c.Name)
			}
		}
	}
	if seen < 100 {
		t.Fatalf("only %d console commands seen", seen)
	}
}

// refusedCallVerbs are the commands TestRefusedCallsAnswerWithAListedCode calls with an absent path. The list is
// written out on purpose: a command that would create the path, fill or erase a drive, change this computer or wait
// must never get in by itself. Each of these only reads its path, or takes it as the source of the work.
var refusedCallVerbs = map[string][]string{
	"info": nil, "list": nil, "sizes": nil, "hash": nil, "text-info": nil, "read-text": nil, "find-text": nil,
	"holders": nil, "exists": nil, "copy": nil, "fastcopy": nil, "synccopy": nil, "balanced": nil, "maxcopy": nil,
	"compare": nil, "check": nil, "check-duplicates": {"cd"}, "move": nil, "delete": nil, "rehash": nil,
	"split": nil, "combine": nil, "archive list": nil, "archive test": nil, "backup verify": nil,
	"receipt verify": nil, "from": nil, "apply": nil, "data validate": nil, "query git": nil, "lock status": nil,
}

// A refused call: the path is absent, or the option does not exist. The code must be in the list of the command.
func TestRefusedCallsAnswerWithAListedCode(t *testing.T) {
	cat, err := loadHelpCatalog()
	if err != nil {
		t.Fatal(err)
	}
	dir := manyIsolate(t)
	parent := filepath.Join(dir, "absent")
	absent := filepath.Join(parent, "x.zip")
	ran := 0
	for i := range cat.Commands {
		c := &cat.Commands[i]
		verb, ok := refusedCallVerbs[c.Name]
		if !ok {
			continue
		}
		if verb == nil {
			verb = strings.Fields(c.Name)
		}
		for _, tail := range [][]string{{absent}, {absent, filepath.Join(parent, "out")}, {absent, "--no-such-option"}} {
			args := append(slices.Clone(verb), tail...)
			if c.Grammar == "target-first" {
				args = append(append([]string{tail[0]}, verb...), tail[1:]...)
			}
			ans, code := manyDispatch(t, args...)
			ran++
			if !slices.Contains(listedCodes(c), code) {
				t.Errorf("%v: exit %d (%s) is not in the list of %s %v", args, code, ans.Message, c.Name, listedCodes(c))
			}
			if _, err := os.Lstat(parent); err == nil {
				t.Fatalf("%v created the absent path, so the calls after it would not be refused", args)
			}
		}
	}
	if ran != 3*len(refusedCallVerbs) {
		t.Fatalf("%d calls made for %d commands", ran, len(refusedCallVerbs))
	}

	// The same for a file that is there and is not what the command reads.
	junk := filepath.Join(dir, "junk.zip")
	manyWrite(t, junk, "not an archive")
	for name, args := range map[string][]string{
		"archive list":    {"archive", "list", junk},
		"archive test":    {"archive", "test", junk},
		"archive extract": {"archive", "extract", junk, "to", filepath.Join(dir, "out")},
		"archive add":     {"archive", "add", junk, junk},
		"backup verify":   {"backup", "verify", junk},
		"restore":         {"restore", junk, "to", filepath.Join(dir, "out")},
		"receipt verify":  {"receipt", "verify", junk},
		"fdsec info":      {"fdsec", "info", junk},
		"vd info":         {"vd", "info", junk},
		"undo":            {"undo", "999999"},
	} {
		_, code := manyDispatch(t, args...)
		at := slices.IndexFunc(cat.Commands, func(c helpCommand) bool { return c.Name == name })
		if at < 0 || code == 0 || !slices.Contains(listedCodes(&cat.Commands[at]), code) {
			t.Errorf("%v: exit %d is not in the list of %s", args, code, name)
		}
	}
}

// FILEDO-0968 C4: a refusal before the command began its run still names the word the person typed.
func TestResultLineNamesTheTypedVerbOfAnEarlyRefusal(t *testing.T) {
	for want, args := range map[string][]string{
		"undo":    {"--quiet", "undo", "nope"},
		"unknown": {"no-such-verb", "undo"},
	} {
		if got := typedCommand("unknown", args); got != want {
			t.Errorf("%v: %q, want %q", args, got, want)
		}
	}
}

// FILEDO-0968 C4: an alias or a two-word command is named as it was typed; a word that is a path or an
// option value is not taken for one.
func TestResultLineNamesTheTypedSpelling(t *testing.T) {
	for _, c := range []struct {
		command, line, want string
	}{
		{"list", "ls src", "ls"},
		{"list", "--no-history LS src", "ls"},
		{"list", "D: ls", "ls"},
		{"list", "list ls", "list"},
		{"check-duplicates", "cd src", "cd"},
		{"archive", "archive list a.zip", "archive list"},
		{"archive", "archive list", "archive list"},
		{"archive", "archive src a.zip", "archive"},
		{"fdsec info", "fds info a.fds", "fds info"},
		{"vd mount", "vd attach a.fdd", "vd attach"},
		{"copy", "copy ls cd", "copy"},
		{"probe", "probe-port h 1", "probe-port"},
		{"info", "D: info short", "info"},
		{"unknown", "nope ls", "unknown"},
	} {
		if got := typedSpelling(c.command, strings.Fields(c.line)); got != c.want {
			t.Errorf("%s run as %q: %q, want %q", c.command, c.line, got, c.want)
		}
	}
}
