package diskvolume

import (
	"context"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"

	"filedo/diskindex"

	"golang.org/x/sys/windows"
)

// The tests work on a temporary folder only and never call RaiseJournal.

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func rootOf(path string) string { return filepath.VolumeName(path) + `\` }

func folderID(t *testing.T, path string) diskindex.ID {
	t.Helper()
	id, err := FolderID(path)
	must(t, err)
	return id
}

// tree makes a small folder tree with a hard link: a\f and b\g are one file.
func tree(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	must(t, os.MkdirAll(filepath.Join(dir, "a", "deep", "empty"), 0o755))
	must(t, os.Mkdir(filepath.Join(dir, "b"), 0o755))
	must(t, os.WriteFile(filepath.Join(dir, "a", "f"), make([]byte, 1234), 0o644))
	must(t, os.WriteFile(filepath.Join(dir, "a", "deep", "ünïcode name.txt"), []byte("x"), 0o644))
	return dir
}

func TestIndexable(t *testing.T) {
	const fixed, removableDrive, remote = windows.DRIVE_FIXED, windows.DRIVE_REMOVABLE, windows.DRIVE_REMOTE
	for _, c := range []struct {
		drive     uint32
		fs        string
		bus       uint32
		removable bool
		want      bool
	}{
		{fixed, "NTFS", busNVMe, false, true},
		{fixed, "ReFS", busSATA, false, true},
		{fixed, "exFAT", busNVMe, false, false},
		{fixed, "NTFS", 7, false, false},  // USB
		{fixed, "NTFS", 9, false, false},  // iSCSI
		{fixed, "NTFS", 14, false, false}, // virtual
		{fixed, "NTFS", 15, false, false}, // file-backed
		{fixed, "NTFS", busSATA, true, false},
		{removableDrive, "NTFS", busNVMe, false, false},
		{remote, "NTFS", busNVMe, false, false},
	} {
		if got := indexable(c.drive, c.fs, c.bus, c.removable); got != c.want {
			t.Errorf("indexable(%+v) = %v", c, got)
		}
	}
	if _, err := Volumes(); err != nil {
		t.Error(err)
	}
}

func TestListEqualsReadDir(t *testing.T) {
	dir := tree(t)
	table := NewTable(nil)
	seen := 0
	for _, sub := range []string{"", "a", `a\deep`, `a\deep\empty`, "b"} {
		path := filepath.Join(dir, sub)
		l, err := List(rootOf(dir), folderID(t, path), table)
		must(t, err)
		if _, ok := table.Get(l.Security); !ok {
			t.Errorf("%q: no descriptor", sub)
		}
		want, err := os.ReadDir(path)
		must(t, err)
		if len(l.Entries) != len(want) {
			t.Fatalf("%q: %d entries, os.ReadDir has %d", sub, len(l.Entries), len(want))
		}
		slices.SortFunc(l.Entries, func(a, b diskindex.Entry) int {
			if a.Name < b.Name {
				return -1
			}
			if a.Name > b.Name {
				return 1
			}
			return 0
		})
		for i, w := range want {
			e := l.Entries[i]
			info, err := os.Lstat(filepath.Join(path, w.Name()))
			must(t, err)
			attr := info.Sys().(*syscall.Win32FileAttributeData).FileAttributes
			// The time of a subfolder in its parent's listing may lag behind the
			// folder's own record; os.ReadDir, which a walk uses, reads the former.
			listed, err := w.Info()
			must(t, err)
			if e.Name != w.Name() || e.Attributes != attr || e.ModTime != listed.ModTime().UnixNano() {
				t.Errorf("%q: listing %+v, os.ReadDir %s attr=%#x time=%d", sub, e, w.Name(), attr, listed.ModTime().UnixNano())
			}
			if info.IsDir() {
				own, err := List(rootOf(dir), e.ID, table)
				must(t, err)
				if own.ModTime != info.ModTime().UnixNano() {
					t.Errorf("%q\\%s: own time %d, Lstat %d", sub, e.Name, own.ModTime, info.ModTime().UnixNano())
				}
			} else if e.ModTime != info.ModTime().UnixNano() {
				t.Errorf("%q\\%s: time %d, Lstat %d", sub, e.Name, e.ModTime, info.ModTime().UnixNano())
			}
			if !info.IsDir() && e.Size != info.Size() {
				t.Errorf("%q\\%s: size %d, Lstat %d", sub, e.Name, e.Size, info.Size())
			}
			if info.IsDir() && e.ID != folderID(t, filepath.Join(path, e.Name)) {
				t.Errorf("%q\\%s: another ID", sub, e.Name)
			}
			seen++
		}
	}
	if seen != 6 {
		t.Errorf("compared %d entries", seen)
	}
	if n := len(table.All()); n != 1 {
		t.Errorf("%d descriptors for folders with inherited rights", n)
	}
}

func TestWalk(t *testing.T) {
	dir := tree(t)
	start := []diskindex.ID{folderID(t, dir)}
	visited := map[diskindex.ID]bool{}
	visit := func(id diskindex.ID, _ Listing, err error) {
		if err != nil {
			t.Error(err)
		}
		visited[id] = true
	}
	must(t, Walk(context.Background(), rootOf(dir), start, 4, NewTable(nil), nil, visit))
	if len(visited) != 5 {
		t.Errorf("visited %d folders, want 5", len(visited))
	}

	clear(visited)
	a := folderID(t, filepath.Join(dir, "a"))
	must(t, Walk(context.Background(), rootOf(dir), start, 4, NewTable(nil), func(id diskindex.ID) bool { return id == a }, visit))
	if len(visited) != 2 {
		t.Errorf("visited %d folders with a skipped, want 2", len(visited))
	}

	ctx, cancel := context.WithCancel(context.Background())
	count := 0
	err := Walk(ctx, rootOf(dir), start, 4, NewTable(nil), nil, func(diskindex.ID, Listing, error) { count++; cancel() })
	if !errors.Is(err, context.Canceled) || count != 1 {
		t.Errorf("stopped walk: err=%v visits=%d", err, count)
	}
}

func TestHardLinkParents(t *testing.T) {
	dir := tree(t)
	must(t, os.Link(filepath.Join(dir, "a", "f"), filepath.Join(dir, "b", "g")))
	l, err := List(rootOf(dir), folderID(t, filepath.Join(dir, "a")), NewTable(nil))
	must(t, err)
	i := slices.IndexFunc(l.Entries, func(e diskindex.Entry) bool { return e.Name == "f" })
	if i < 0 {
		t.Fatal("f is not listed")
	}
	f, err := File(rootOf(dir), l.Entries[i].ID)
	must(t, err)
	want := []diskindex.ID{folderID(t, filepath.Join(dir, "a")), folderID(t, filepath.Join(dir, "b"))}
	if f.Links != 2 || f.Size != 1234 || len(f.Parents) != 2 || !slices.Contains(f.Parents, want[0]) || !slices.Contains(f.Parents, want[1]) {
		t.Errorf("file %+v, want 2 links, 1234 bytes, parents %x", f, want)
	}
}

func TestFileReader(t *testing.T) {
	dir := tree(t)
	root := rootOf(dir)
	parentA := folderID(t, filepath.Join(dir, "a"))
	parentB := folderID(t, filepath.Join(dir, "b"))
	parentDeep := folderID(t, filepath.Join(dir, "a", "deep"))
	must(t, os.Link(filepath.Join(dir, "a", "f"), filepath.Join(dir, "b", "g")))

	listA, err := List(root, parentA, NewTable(nil))
	must(t, err)
	listDeep, err := List(root, parentDeep, NewTable(nil))
	must(t, err)
	idxF := slices.IndexFunc(listA.Entries, func(e diskindex.Entry) bool { return e.Name == "f" })
	idxU := slices.IndexFunc(listDeep.Entries, func(e diskindex.Entry) bool { return e.Name == "ünïcode name.txt" })
	if idxF < 0 || idxU < 0 {
		t.Fatal("expected files not listed")
	}

	r, err := OpenFileReader(root)
	must(t, err)
	defer r.Close()

	// Exercise pooled buffer reuse across multi-link and single-link files.
	for range 2 {
		linked, err := r.File(listA.Entries[idxF].ID)
		must(t, err)
		if linked.Links != 2 || linked.Size != 1234 || len(linked.Parents) != 2 ||
			!slices.Contains(linked.Parents, parentA) || !slices.Contains(linked.Parents, parentB) {
			t.Errorf("linked %+v, want 2 links, 1234 bytes, parents %x %x", linked, parentA, parentB)
		}
		single, err := r.File(listDeep.Entries[idxU].ID)
		must(t, err)
		if single.Links != 1 || single.Size != 1 || !slices.Equal(single.Parents, []diskindex.ID{parentDeep}) {
			t.Errorf("single %+v, want 1 link, 1 byte, parent %x", single, parentDeep)
		}
	}
	must(t, r.Close())
	must(t, r.Close()) // idempotent close
}

func impersonationToken(t *testing.T) windows.Token {
	t.Helper()
	var process, token windows.Token
	must(t, windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_DUPLICATE|windows.TOKEN_QUERY, &process))
	defer process.Close()
	must(t, windows.DuplicateTokenEx(process, windows.TOKEN_QUERY, nil, windows.SecurityIdentification, windows.TokenImpersonation, &token))
	t.Cleanup(func() { token.Close() })
	return token
}

func TestMayRead(t *testing.T) {
	dir := tree(t)
	denied := filepath.Join(dir, "b")
	token := impersonationToken(t)
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	must(t, err)
	// Only FILE_READ_EA, a part of FILE_GENERIC_READ: the folder can still be
	// listed and removed by the test.
	sd, err := windows.GetNamedSecurityInfo(denied, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	must(t, err)
	old, _, err := sd.DACL()
	must(t, err)
	acl, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{{
		AccessPermissions: 0x8,
		AccessMode:        windows.DENY_ACCESS,
		Trustee:           windows.TRUSTEE{TrusteeForm: windows.TRUSTEE_IS_SID, TrusteeValue: windows.TrusteeValueFromSID(user.User.Sid)},
	}}, old)
	must(t, err)
	must(t, windows.SetNamedSecurityInfo(denied, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION, nil, nil, acl, nil))

	table := NewTable(nil)
	for path, want := range map[string]bool{filepath.Join(dir, "a"): true, denied: false} {
		l, err := List(rootOf(dir), folderID(t, path), table)
		must(t, err)
		descriptor, ok := table.Get(l.Security)
		if !ok {
			t.Fatalf("%s: no descriptor", path)
		}
		got, err := MayRead(token, descriptor)
		must(t, err)
		if got != want {
			t.Errorf("%s: MayRead = %v", path, got)
		}
	}
	saved := NewTable(table.All())
	for _, sd := range table.All() {
		if saved.Add(sd) != table.Add(sd) {
			t.Error("a saved table gives other numbers")
		}
	}
}

func TestParseRecords(t *testing.T) {
	le := binary.LittleEndian
	v2 := make([]byte, 64)
	le.PutUint32(v2, 64)
	le.PutUint16(v2[4:], 2)
	v2[8], v2[16] = 1, 2
	le.PutUint32(v2[40:], ReasonFileCreate)
	le.PutUint16(v2[56:], 2)
	le.PutUint16(v2[58:], 60)
	v2[60] = 'n'
	// 2026-12-23 12:00:00 UTC and one second later, as FILETIME.
	when := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	filetime := uint64(when.Unix()+11644473600) * 1e7
	le.PutUint64(v2[32:], filetime)
	v3 := make([]byte, 80)
	le.PutUint32(v3, 80)
	le.PutUint16(v3[4:], 3)
	v3[8], v3[39] = 3, 4
	le.PutUint32(v3[56:], ReasonClose)
	le.PutUint64(v3[48:], filetime+1e7)
	other := []byte{8, 0, 0, 0, 4, 0, 0, 0}
	var got []Record
	parseRecords(slices.Concat(v2, other, v3, []byte{200, 0, 0, 0, 2, 0, 0, 0}), func(r Record) { got = append(got, r) })
	want := []Record{
		{File: diskindex.ID{1}, Parent: diskindex.ID{2}, Reason: ReasonFileCreate, Name: "n", Time: time.Unix(when.Unix(), 0)},
		{File: diskindex.ID{3}, Parent: diskindex.ID{15: 4}, Reason: ReasonClose, Time: time.Unix(when.Unix()+1, 0)},
	}
	if !slices.Equal(got, want) {
		t.Errorf("records %+v", got)
	}
}

func TestReadJournal(t *testing.T) {
	dir := t.TempDir()
	root := rootOf(dir)
	j, err := QueryJournal(root)
	if errors.Is(err, ErrNoJournal) || errors.Is(err, windows.ERROR_INVALID_FUNCTION) {
		t.Skipf("no change journal: %v", err)
	}
	must(t, err)
	must(t, os.WriteFile(filepath.Join(dir, "new"), []byte("x"), 0o644))
	parent := folderID(t, dir)
	created := false
	next, err := ReadJournal(context.Background(), root, j.ID, j.Next, func(r Record) {
		if r.Parent == parent && r.Reason&ReasonFileCreate != 0 {
			created = true
		}
	})
	must(t, err)
	if !created || next <= j.Next {
		t.Errorf("created=%v next=%d from=%d", created, next, j.Next)
	}
}
