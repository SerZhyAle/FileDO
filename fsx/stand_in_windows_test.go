package fsx

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func dacl(t *testing.T, path string) string {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	return sd.String()
}

// FILEDO-1400: an edited file keeps what belongs to it although the old one is
// moved out of the way first.
func TestStandInForKeepsWhatBelongsToTheFile(t *testing.T) {
	icacls := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("icacls", args...).CombinedOutput(); err != nil {
			t.Fatalf("icacls %v: %s", args, out)
		}
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	me := "*" + user.User.Sid.String() + ":F"
	for name, rights := range map[string][]string{
		"plain":     nil,
		"explicit":  {"/grant", "*S-1-5-19:R"},
		"protected": {"/inheritance:r", "/grant", me},
		"denied":    {"/deny", "*S-1-5-19:W"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "a.txt")
			for p, text := range map[string]string{path: "old", path + ":mark": "stream"} {
				if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if rights != nil {
				icacls(append([]string{path}, rights...)...)
			}
			made := windows.NsecToFiletime(time.Date(2001, 2, 3, 4, 5, 6, 0, time.UTC).UnixNano())
			ptr, _ := windows.UTF16PtrFromString(path)
			h, err := windows.CreateFile(ptr, windows.FILE_WRITE_ATTRIBUTES, 7, nil, windows.OPEN_EXISTING, 0, 0)
			if err != nil {
				t.Fatal(err)
			}
			if err := windows.SetFileTime(h, &made, nil, nil); err != nil {
				t.Fatal(err)
			}
			_ = windows.CloseHandle(h)
			_ = windows.SetFileAttributes(ptr, windows.FILE_ATTRIBUTE_HIDDEN|windows.FILE_ATTRIBUTE_READONLY)
			want := dacl(t, path)

			p, err := CreatePartial(path)
			if err != nil {
				t.Fatal(err)
			}
			defer p.Abort()
			if _, err := p.Write([]byte("new")); err != nil {
				t.Fatal(err)
			}
			if err := p.StandInFor(path); err != nil {
				t.Fatal(err)
			}
			old := filepath.Join(dir, "old")
			if err := os.Rename(path, old); err != nil {
				t.Fatal(err)
			}
			if err := p.Commit(time.Time{}, false); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(path, 0o644); _ = os.Chmod(old, 0o644) })
			if got := dacl(t, path); got != want {
				t.Errorf("rights\n got %s\nwant %s", got, want)
			}
			var info windows.ByHandleFileInformation
			h, err = windows.CreateFile(ptr, windows.FILE_READ_ATTRIBUTES, 7, nil, windows.OPEN_EXISTING, 0, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer windows.CloseHandle(h)
			_ = windows.GetFileInformationByHandle(h, &info)
			if info.CreationTime != made || info.FileAttributes&keptAttributes != windows.FILE_ATTRIBUTE_HIDDEN|windows.FILE_ATTRIBUTE_READONLY {
				t.Errorf("created %v, attributes %#x", time.Unix(0, info.CreationTime.Nanoseconds()), info.FileAttributes)
			}
			for p, text := range map[string]string{path: "new", path + ":mark": "stream"} {
				if got, _ := os.ReadFile(p); string(got) != text {
					t.Errorf("%s holds %q", p, got)
				}
			}
		})
	}
}
