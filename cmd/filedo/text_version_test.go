//go:build windows

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseExpectVersion(t *testing.T) {
	lowerHex := strings.Repeat("ab", 32)
	upperHex := strings.ToUpper(lowerHex)

	for _, tc := range []struct {
		raw  string
		want string
	}{
		{"missing", "missing"},
		{"  missing  ", "missing"},
		{"sha256:" + lowerHex, "sha256:" + lowerHex},
		{"sha256:" + upperHex, "sha256:" + lowerHex},
		{"  sha256:" + upperHex + "  ", "sha256:" + lowerHex},
	} {
		got, err := parseExpectVersion(tc.raw)
		if err != nil || got != tc.want {
			t.Errorf("parseExpectVersion(%q) = (%q, %v), want (%q, nil)", tc.raw, got, err, tc.want)
		}
	}

	for _, bad := range []string{
		"",
		"   ",
		"MISSING",
		"md5:" + lowerHex,
		"sha256:",
		"sha256:" + lowerHex[:63],
		"sha256:" + lowerHex + "0",
		"sha256:" + strings.Repeat("g", 64),
		lowerHex,
	} {
		got, err := parseExpectVersion(bad)
		if err == nil {
			t.Errorf("parseExpectVersion(%q) succeeded with %q, want exit 10 bad-argument", bad, got)
			continue
		}
		if failureExitCode(err) != 10 || jsonRefusalReason(err) != reasonBadArgument {
			t.Errorf("parseExpectVersion(%q) err = (%d, %q, %v), want (10, %q)", bad, failureExitCode(err), jsonRefusalReason(err), err, reasonBadArgument)
		}
	}
}

func TestReadTextVersionToken(t *testing.T) {
	dir := t.TempDir()
	content := []byte("alpha\nbeta\ngamma\n")
	file := filepath.Join(dir, "sample.txt")
	if err := os.WriteFile(file, content, 0o644); err != nil {
		t.Fatal(err)
	}
	empty := filepath.Join(dir, "empty.txt")
	if err := os.WriteFile(empty, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	second := filepath.Join(dir, "second.txt")
	secondContent := []byte("one\ntwo\n")
	if err := os.WriteFile(second, secondContent, 0o644); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(dir, "absent.txt")
	wantVer := fileVersionFromBytes(content)
	wantEmptyVer := fileVersionFromBytes(nil)
	wantSecondVer := fileVersionFromBytes(secondContent)

	read := func(args ...string) map[string]interface{} {
		t.Helper()
		ans, raw, code := runJSONDispatch(t, append(append([]string{"read-text"}, args...), "--json", "nohist")...)
		if code != 0 {
			t.Fatalf("read-text %v: exit %d: %s", args, code, raw)
		}
		return ans.Data
	}

	// Whole, sliced, compact, and --if-exists missing.
	for name, args := range map[string][]string{
		"whole":         {file},
		"lines":         {file, "--lines", "1-2"},
		"head":          {file, "--head", "1"},
		"tail":          {file, "--tail", "1"},
		"compact":       {file, "--compact"},
		"compact-slice": {file, "--lines", "2-3", "--compact", "--only", "lines"},
		"full-window":   {file, "--offset", "0"},
		"full-base64":   {file, "--base64"},
	} {
		if got := read(args...)["version"]; got != wantVer {
			t.Errorf("%s: version = %#v, want %q", name, got, wantVer)
		}
	}

	// Empty file window covers [0, 0] == size.
	if got := read(empty, "--offset", "0")["version"]; got != wantEmptyVer {
		t.Errorf("empty full window: version = %#v, want %q", got, wantEmptyVer)
	}

	// Missing file with --if-exists emits "missing".
	if got := read(missing, "--if-exists")["version"]; got != versionTokenMissing {
		t.Errorf("missing --if-exists: version = %#v, want %q", got, versionTokenMissing)
	}

	// Partial byte windows omit version.
	for name, args := range map[string][]string{
		"offset-nonzero": {file, "--offset", "6"},
		"length-short":   {file, "--offset", "0", "--length", "5"},
		"partial-base64": {file, "--offset", "0", "--length", "5", "--base64"},
	} {
		d := read(args...)
		if v, exists := d["version"]; exists {
			t.Errorf("%s: unexpected version %#v in partial window", name, v)
		}
	}

	// Multi-part read emits version per part, including missing.
	parts := read(file, second, missing, "--if-exists")["parts"].([]interface{})
	wantParts := []string{wantVer, wantSecondVer, versionTokenMissing}
	for i, want := range wantParts {
		if got := parts[i].(map[string]interface{})["version"]; got != want {
			t.Errorf("parts[%d].version = %#v, want %q", i, got, want)
		}
	}

	// In-process sessionReadText parity (whole, sliced, compact, partial window).
	for _, tc := range []struct {
		name string
		args []string
		want string
		has  bool
	}{
		{"whole", []string{file}, wantVer, true},
		{"sliced", []string{file, "--lines", "2-2"}, wantVer, true},
		{"compact", []string{file, "--compact"}, wantVer, true},
		{"full-window", []string{file, "--offset", "0"}, wantVer, true},
		{"partial-window", []string{file, "--offset", "0", "--length", "5"}, "", false},
	} {
		ans, answered, _ := sessionReadText(tc.args, "", func() bool { return false })
		if !answered {
			t.Skip("temp folder is not on a local fixed drive")
		}
		got, ok := ans.Data["version"]
		if ok != tc.has || (tc.has && got != tc.want) {
			t.Errorf("sessionReadText %s: version=(%#v, %v), want (%q, %v)", tc.name, got, ok, tc.want, tc.has)
		}
	}
}
