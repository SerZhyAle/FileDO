//go:build windows

package main

import (
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows/registry"
)

func TestTempdirGather(t *testing.T) {
	dir, other := t.TempDir(), t.TempDir()
	gone := filepath.Join(dir, "gone")

	oldReg, oldDrives := tempRegReadFn, tempDrivesFn
	t.Cleanup(func() { tempRegReadFn, tempDrivesFn = oldReg, oldDrives })
	tempDrivesFn = func() []tempDrive {
		return []tempDrive{
			{Root: `H:\`, Kind: "HDD"}, {Root: `U:\`, Kind: "Removable"},
			{Root: `S:\`, Kind: "SSD"}, {Root: `N:\`, Kind: "NVMe"},
		}
	}

	cases := []struct {
		name      string
		user      map[string]string
		exists    bool
		tmpPinned bool
	}{
		{"equal", map[string]string{"TEMP": dir, "TMP": dir}, true, true},
		{"differing", map[string]string{"TEMP": dir, "TMP": other}, true, false},
		{"missing user value", map[string]string{"TEMP": dir}, true, false},
		{"missing folder", map[string]string{"TEMP": gone, "TMP": gone}, false, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tempRegReadFn = func(machine bool, name string) (string, uint32, error) {
				if machine {
					return `%SystemRoot%\TEMP`, registry.EXPAND_SZ, nil
				}
				if v, ok := c.user[name]; ok {
					return v, registry.SZ, nil
				}
				return "", 0, registry.ErrNotExist
			}
			t.Setenv("TEMP", dir)
			t.Setenv("TMP", dir)

			a, err := gatherTempdir()
			if err != nil {
				t.Fatal(err)
			}
			u := a.User["TEMP"]
			if !u.Present || u.Type != "REG_SZ" || u.Folder.Exists != c.exists || u.Folder.Writable != c.exists {
				t.Errorf("user TEMP = %+v, folder %+v", u, u.Folder)
			}
			tmp := a.User["TMP"]
			if _, set := c.user["TMP"]; tmp.Present != set {
				t.Errorf("user TMP present = %v", tmp.Present)
			}
			match := a.Process["TMP"].MatchesUser
			if !tmp.Present && match != nil {
				t.Errorf("a missing value was compared: %v", *match)
			}
			if tmp.Present && (match == nil || *match != c.tmpPinned) {
				t.Errorf("TMP matchesUser = %v, want %v", match, c.tmpPinned)
			}
			m := a.Machine["TEMP"]
			if m.Type != "REG_EXPAND_SZ" || m.Raw == m.Expanded || m.Folder != nil {
				t.Errorf("machine TEMP = %+v", m)
			}
			got := ""
			for _, d := range a.Candidates {
				got += d.Root[:1]
			}
			if got != "NSH" {
				t.Errorf("candidates = %q, want NSH", got)
			}
		})
	}
}
