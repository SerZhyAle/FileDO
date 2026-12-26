//go:build windows

package main

import (
	"os"
	"path/filepath"
	"testing"
)

func parsed(t *testing.T, words ...string) command {
	t.Helper()
	c, err := parse(append([]string{"install"}, words...))
	if err != nil {
		t.Fatalf("%v: %v", words, err)
	}
	return c
}

func TestInstallSwitchWords(t *testing.T) {
	if c := parsed(t, "--history", "--admin-queries"); !c.history || !c.adminQueries || c.noHistory || c.noAdmin {
		t.Errorf("switch-on words: %+v", c)
	}
	for _, args := range [][]string{
		{"install", "--history", "--no-history"},
		{"install", "--no-history", "--history"},
		{"install", "--history", "--history"},
		{"install", "--admin-queries", "--no-admin-queries"},
		{"install", "--no-admin-queries", "--admin-queries"},
		{"install", "--admin-queries", "--admin-queries"},
	} {
		if _, err := parse(args); err == nil {
			t.Errorf("%v: accepted", args)
		}
	}
}

func TestInstallConfig(t *testing.T) {
	off := &config{Account: "S-1-5-21-1-2-3-1001", NoHistory: true, NoAdminQueries: true}
	for _, tc := range []struct {
		name      string
		saved     *config
		words     []string
		noHistory bool
		noAdmin   bool
	}{
		{"first install", nil, nil, false, false},
		{"first install, both off", nil, []string{"--no-history", "--no-admin-queries"}, true, true},
		{"update keeps both off", off, nil, true, true},
		{"update keeps both on", &config{}, nil, false, false},
		{"history on again", off, []string{"--history"}, false, true},
		{"admin queries on again", off, []string{"--admin-queries"}, true, false},
		{"update switches off", &config{}, []string{"--no-history"}, true, false},
	} {
		got := installConfig(tc.saved, parsed(t, tc.words...))
		if got.NoHistory != tc.noHistory || got.NoAdminQueries != tc.noAdmin {
			t.Errorf("%s: %+v", tc.name, got)
		}
	}
}

func TestSavedConfig(t *testing.T) {
	dir := t.TempDir()
	if saved, err := savedConfig(dir, parsed(t)); err != nil || saved != nil {
		t.Errorf("no file: %+v %v", saved, err)
	}
	path := filepath.Join(dir, configName)
	if err := os.WriteFile(path, []byte(`{"account":"S-1-5-21-1-2-3-1001","noHistory":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if saved, err := savedConfig(dir, parsed(t)); err != nil || saved == nil || !saved.NoHistory || saved.Account != "S-1-5-21-1-2-3-1001" {
		t.Errorf("saved file: %+v %v", saved, err)
	}
	if err := os.WriteFile(path, []byte(`{"account":`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, words := range [][]string{nil, {"--history", "--admin-queries"}, {"--account", "a", "--no-history"}} {
		if _, err := savedConfig(dir, parsed(t, words...)); err == nil {
			t.Errorf("broken file with %v: not refused", words)
		}
	}
	if saved, err := savedConfig(dir, parsed(t, "--account", "a", "--no-history", "--admin-queries")); err != nil || saved != nil {
		t.Errorf("broken file, everything said: %+v %v", saved, err)
	}
}

func TestInstallAccount(t *testing.T) {
	// An account nothing can look up is still the kept one.
	const kept = "S-1-5-21-1-2-3-1001"
	sid, err := installAccount("", &config{Account: kept})
	if err != nil || sid.String() != kept {
		t.Errorf("kept account: %v %v", sid, err)
	}
	if _, err := installAccount("", &config{Account: "nonsense"}); exitCode(err) != exitUsage {
		t.Errorf("unusable saved account: %v", err)
	}
	if _, err := installAccount("no-such-account-filedo-1079", &config{Account: kept}); exitCode(err) != exitUsage {
		t.Errorf("a named account replaces the saved one: %v", err)
	}
}
