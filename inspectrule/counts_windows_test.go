//go:build windows

package inspectrule

import (
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"unsafe"
)

// asSeenByGo returns the FileInfo Go builds for these attributes and this tag:
// a real one from Lstat with the two fields replaced, so that Mode and IsDir are
// the pinned toolchain's own mapping. Most of these tags cannot be created on a
// test volume.
func asSeenByGo(t *testing.T, path string, attributes, tag uint32) fs.FileInfo {
	t.Helper()
	fi, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	v := reflect.ValueOf(fi).Elem()
	for name, value := range map[string]uint32{"FileAttributes": attributes, "ReparseTag": tag} {
		f := v.FieldByName(name)
		if !f.IsValid() || f.Kind() != reflect.Uint32 {
			t.Fatalf("os.fileStat has no uint32 field %s; read os/types_windows.go again", name)
		}
		*(*uint32)(unsafe.Pointer(f.UnsafeAddr())) = value
	}
	return fi
}

// walkKind is the rule of the walk in cmd/filedo: a symlink by Go's mode or a
// reparse point without a data tag is skipped, then a folder is walked into and
// a regular file or a data-storage reparse file is counted.
func walkKind(fi fs.FileInfo, attributes, tag uint32) Kind {
	switch {
	case fi.Mode()&fs.ModeSymlink != 0, attributes&attrReparsePoint != 0 && !DataReparseTag(tag):
		return Skipped
	case fi.IsDir():
		return Folder
	case fi.Mode().IsRegular(), fi.Mode()&fs.ModeType == fs.ModeIrregular && attributes&attrReparsePoint != 0 && DataReparseTag(tag):
		return File
	}
	return Other
}

func TestClassifyEqualsTheWalk(t *testing.T) {
	plain := filepath.Join(t.TempDir(), "plain")
	if err := os.WriteFile(plain, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	const (
		archive = 0x20
		dir     = attrDirectory
		link    = attrReparsePoint
	)
	for _, c := range []struct {
		name      string
		attrs     uint32
		tag       uint32
		want      Kind
		dataOfOwn bool
	}{
		{"plain file", archive, 0, File, false},
		{"folder", dir, 0, Folder, false},
		{"file symlink", archive | link, 0xA000000C, Skipped, false},
		{"folder symlink", dir | link, 0xA000000C, Skipped, false},
		{"junction", dir | link, 0xA0000003, Skipped, false},
		{"mount point", dir | link, 0xA0000003, Skipped, false},
		{"app execution link", archive | link, 0x8000001B, Skipped, false},
		{"cloud file", archive | link, 0x9000001A, File, true},
		{"cloud file, other provider", archive | link, 0x9000701A, File, true},
		{"cloud folder", dir | link, 0x9000001A, Folder, true},
		{"OneDrive file", archive | link, 0x80000021, File, true},
		{"deduplicated file", archive | link, 0x80000013, File, true},
		{"WOF file", archive | link, 0x80000017, File, true},
		{"socket", archive | link, 0x80000023, Skipped, false},
		{"unknown tag", archive | link, 0x12345678, Skipped, false},
		{"unknown tag folder", dir | link, 0x12345678, Skipped, false},
	} {
		if ContainerLayerTag(c.tag) {
			t.Errorf("%s: taken for a container layer", c.name)
		}
		if got := DataReparseTag(c.tag); got != c.dataOfOwn {
			t.Errorf("%s: DataReparseTag = %v, want %v", c.name, got, c.dataOfOwn)
		}
		if got := Classify(c.attrs, c.tag); got != c.want {
			t.Errorf("%s: Classify = %d, want %d", c.name, got, c.want)
		}
		if got := walkKind(asSeenByGo(t, plain, c.attrs, c.tag), c.attrs, c.tag); got != c.want {
			t.Errorf("%s: the walk gives %d, want %d", c.name, got, c.want)
		}
	}
}
