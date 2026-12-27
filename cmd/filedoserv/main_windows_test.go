//go:build windows

package main

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"filedo/diskindex"
	"filedo/diskvolume"
	"filedo/servwire"

	"golang.org/x/sys/windows"
)

func TestArguments(t *testing.T) {
	for _, args := range [][]string{
		{"install"},
		{"install", "--account", "bob"},
		{"install", "--no-history"},
		{"install", "--account", "bob", "--no-history"},
		{"install", "--no-history", "--account", "bob"},
		{"uninstall"},
		{"erase-history"},
		{"status"},
		{"status", "--json"},
		{"version"},
	} {
		if _, err := parse(args); err != nil {
			t.Errorf("%v: %v", args, err)
		}
	}
	if c, err := parse([]string{"install", "--no-history"}); err != nil || !c.noHistory {
		t.Errorf("install --no-history: %+v %v", c, err)
	}
	if c, err := parse([]string{"install"}); err != nil || c.noHistory {
		t.Errorf("plain install: %+v %v", c, err)
	}
	for _, args := range [][]string{
		nil,
		{"run"},
		{"install", "--account"},
		{"install", "bob"},
		{"install", "--no-history", "--no-history"},
		{"install", "--account", "a", "--account", "b"},
		{"install", "--unknown"},
		{"uninstall", "--force"},
		{"erase-history", "--force"},
		{"status", "x"},
		{"version", "-v"},
		{"/?"},
	} {
		var out, errOut bytes.Buffer
		if code := run(args, &out, &errOut, true); code != exitUsage || !strings.Contains(errOut.String(), "filedoserv install") {
			t.Errorf("%v: exit %d, %q", args, code, errOut.String())
		}
	}
	for _, word := range []string{"install", "uninstall", "erase-history"} {
		var out, errOut bytes.Buffer
		if code := run([]string{word}, &out, &errOut, false); code != exitPermission || !strings.Contains(errOut.String(), "administrator") {
			t.Errorf("%s without rights: exit %d, %q", word, code, errOut.String())
		}
	}
}

func TestAccountRule(t *testing.T) {
	sid := func(k windows.WELL_KNOWN_SID_TYPE) *windows.SID {
		s, err := windows.CreateWellKnownSid(k)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	person, err := windows.StringToSid("S-1-5-21-1-2-3-1001")
	if err != nil {
		t.Fatal(err)
	}
	if err := accountRule(person, windows.SidTypeUser); err != nil {
		t.Errorf("a user: %v", err)
	}
	if accountRule(person, windows.SidTypeGroup) == nil {
		t.Error("a group was accepted")
	}
	if accountRule(sid(windows.WinBuiltinAdministratorsSid), windows.SidTypeAlias) == nil {
		t.Error("Administrators was accepted")
	}
	// SYSTEM is refused whatever type the lookup names.
	if accountRule(sid(windows.WinLocalSystemSid), windows.SidTypeUser) == nil {
		t.Error("SYSTEM was accepted")
	}
}

func TestFoldersAndDescriptors(t *testing.T) {
	dirs, err := fixedFolders()
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{dirs.program, dirs.data} {
		if filepath.Base(d) != folderName {
			t.Errorf("unexpected folder %s", d)
		}
	}
	sd, err := windows.SecurityDescriptorFromString(dataSDDL)
	if err != nil {
		t.Fatal(err)
	}
	owner, _, err := sd.Owner()
	if err != nil || !trustedOwner(owner) {
		t.Errorf("owner of the data folder: %v %v", owner, err)
	}
	if dacl, _, err := sd.DACL(); err != nil || dacl.AceCount != 2 {
		t.Errorf("the data folder is for SYSTEM and Administrators only: %v", err)
	}
}

func TestLinkRefusal(t *testing.T) {
	base := t.TempDir()
	plain, link, file := filepath.Join(base, "plain"), filepath.Join(base, "link"), filepath.Join(base, "file")
	if err := os.Mkdir(plain, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if ok, err := present(plain); !ok || err != nil {
		t.Errorf("plain folder: %v %v", ok, err)
	}
	if ok, err := present(filepath.Join(base, "none")); ok || err != nil {
		t.Errorf("missing folder: %v %v", ok, err)
	}
	if _, err := present(file); err == nil {
		t.Error("a file was accepted")
	}
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, plain).CombinedOutput(); err != nil {
		t.Fatalf("mklink: %v %s", err, out)
	}
	if _, err := present(link); err == nil {
		t.Error("a junction was accepted")
	}
}

func TestRouting(t *testing.T) {
	v := &volumeSet{byRoot: map[byte]*followed{'C': {vol: diskvolume.Volume{Root: `C:\`}}}}
	for path, rest := range map[string]string{`C:\`: "", `c:\Users\a`: `Users\a`, `\\?\C:\x`: "x", `C:/x/../y`: "y"} {
		if _, got, ok := v.route(path); !ok || got != rest {
			t.Errorf("%s: %q %v", path, got, ok)
		}
	}
	for _, path := range []string{`D:\x`, `C:x`, `\\server\share`, `\\?\UNC\s\sh`, ".", ""} {
		if _, _, ok := v.route(path); ok {
			t.Errorf("%s was routed", path)
		}
	}
	if a := v.handle(context.Background(), &servwire.Request{Op: servwire.OpSizes, Path: `D:\`}, 0); a.OK || a.Refusal != servwire.RefusalNotIndexed {
		t.Errorf("other volume: %+v", a)
	}
}

func TestAnswer(t *testing.T) {
	ix := diskindex.New(diskindex.ID{1})
	if _, err := ix.Replace(diskindex.ID{1}, 1, []diskindex.Entry{{Name: "a.txt", Size: 5}}); err != nil {
		t.Fatal(err)
	}
	a, err := answer(ix, "", &servwire.Request{Op: servwire.OpList, Kind: "all", SortBy: "name"}, nil)
	if err != nil || len(a.List.Shown) != 1 || a.List.MatchedBytes != 5 {
		t.Fatalf("list: %+v %v", a, err)
	}
	if _, err := answer(ix, "nowhere", &servwire.Request{Op: servwire.OpSizes}, nil); refusalOf(err) != servwire.RefusalNotFound {
		t.Errorf("missing path: %v", err)
	}
	if got := refusalOf(diskindex.ErrTooLarge); got != servwire.RefusalTooLarge {
		t.Errorf("ErrTooLarge refusal: got %q, want %q", got, servwire.RefusalTooLarge)
	}
	if _, err := ix.Replace(diskindex.ID{1}, 1, []diskindex.Entry{
		{Name: "a.txt", Size: 5},
		{Name: "Sub", ID: diskindex.ID{2}, Attributes: 0x10},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := ix.Replace(diskindex.ID{2}, 1, nil); err != nil {
		t.Fatal(err)
	}
	sa, err := answer(ix, "", &servwire.Request{Op: servwire.OpSizes, MaxDepth: 1}, nil)
	if err != nil {
		t.Fatalf("sizes: %v", err)
	}
	if len(sa.Sizes.Folders) != 1 || sa.Sizes.Folders[0].LowerPath != "" {
		t.Errorf("wire sizes folders: %+v", sa.Sizes.Folders)
	}
}

func TestLogLimit(t *testing.T) {
	l := &logger{path: filepath.Join(t.TempDir(), logName), limit: 200}
	for i := range 50 {
		l.Printf("line %d", i)
		l.Printf("line %d", i)
	}
	var total int64
	for _, p := range []string{l.path, l.path + ".old"} {
		st, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		total += st.Size()
	}
	if total > 400 {
		t.Errorf("log holds %d bytes", total)
	}
}
