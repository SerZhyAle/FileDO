//go:build windows

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCollectFiledoCopies(t *testing.T) {
	versions := map[string]string{
		`C:\old\filedo.exe`:          "2612071149",
		`C:\new\filedo.exe`:          "2612231326",
		`C:\host\filedo\filedo.exe`:  "2612241000",
		`C:\plain\filedo\filedo.exe`: "",
	}
	probe := copyProbe{
		exists: func(p string) bool {
			if p == `C:\host\filedo\filedo.carried` {
				return true
			}
			_, ok := versions[p]
			return ok
		},
		version: func(p string) string { return versions[p] },
		same:    func(a, b string) bool { return strings.EqualFold(a, b) },
	}
	copies := collectFiledoCopies([]copyCandidate{
		{path: `C:\missing\filedo.exe`, onPath: true},
		{path: `C:\old\filedo.exe`, onPath: true},
		{path: `C:\new\filedo.exe`, onPath: true},
		{path: `C:\OLD\filedo.exe`, host: "FileDO"},
		{path: `C:\host\filedo\filedo.exe`, host: "Some.Host"},
		{path: `C:\plain\filedo\filedo.exe`},
	}, `C:\new\filedo.exe`, probe)

	if len(copies) != 4 {
		t.Fatalf("got %d copies: %+v", len(copies), copies)
	}
	if !copies[0].Default || copies[0].Host != "" || !copies[0].Older || copies[1].Default || !copies[1].Self || copies[1].Older {
		t.Errorf("default and self: %+v", copies[:2])
	}
	if !copies[2].Carried {
		t.Errorf("carried copy not marked: %+v", copies[2])
	}
	if newest := newestCopy(copies); newest == nil || newest.Path != `C:\new\filedo.exe` {
		t.Errorf("a carried copy must not be offered as the newest: %+v", newest)
	}
	text := copiesText(copies)
	for _, want := range []string{
		"* 2612071149  C:\\old\\filedo.exe  [starts by default, older]",
		"inside Some.Host",
		"unknown",
		"Warning: the copy started by default is older than C:\\new\\filedo.exe (2612231326).",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in:\n%s", want, text)
		}
	}
}

func TestStampFromVersionWords(t *testing.T) {
	if got := stampFromVersionWords(26<<16|12, 22<<16|631); got != "2612220631" {
		t.Errorf("got %q", got)
	}
	if got := stampFromVersionWords(0, 0); got != "" {
		t.Errorf("no resource gave %q", got)
	}
}

func TestFileStampVersionOfFileWithoutStamp(t *testing.T) {
	// Not the test binary: the release build gives that one a version resource.
	plain := filepath.Join(t.TempDir(), "plain.exe")
	if err := os.WriteFile(plain, []byte("MZ, and nothing else"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := fileStampVersion(plain); got != "" {
		t.Errorf("a file without a stamp gave %q", got)
	}
}
