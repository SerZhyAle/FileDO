package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"filedo/inspectrule"
)

// layerItem is what Go makes of a folder-read record of a container layer.
type layerItem struct {
	mode fs.FileMode
	attr uint32
}

func (i layerItem) Name() string       { return "item" }
func (i layerItem) Size() int64        { return 7 }
func (i layerItem) Mode() fs.FileMode  { return i.mode }
func (i layerItem) ModTime() time.Time { return time.Time{} }
func (i layerItem) IsDir() bool        { return i.mode.IsDir() }
func (i layerItem) Sys() any {
	return &syscall.Win32FileAttributeData{FileAttributes: i.attr}
}

// An item of a container layer counts as the plain file or folder it is, and is
// not opened for that: the path does not exist, so any other question about it
// would call it no reparse point and an irregular file (FILEDO-1187).
func TestListedKindKnowsAContainerLayerByItsTag(t *testing.T) {
	old := inspectReparseTag
	defer func() { inspectReparseTag = old }()
	missing := filepath.Join(t.TempDir(), "not there")
	file := layerItem{fs.ModeIrregular, syscall.FILE_ATTRIBUTE_REPARSE_POINT}
	folder := layerItem{fs.ModeDir | fs.ModeIrregular, syscall.FILE_ATTRIBUTE_REPARSE_POINT | syscall.FILE_ATTRIBUTE_DIRECTORY}
	for _, tag := range []uint32{0x80000018, 0x90001018} {
		inspectReparseTag = func(string) (uint32, bool) { return tag, true }
		if got := listedKind(missing, file); got != inspectrule.File {
			t.Errorf("tag %#x: a file is %v", tag, got)
		}
		if got := listedKind(missing, folder); got != inspectrule.Folder {
			t.Errorf("tag %#x: a folder is %v", tag, got)
		}
	}
	inspectReparseTag = func(string) (uint32, bool) { return 0x12345678, true }
	if got := listedKind(missing, file); got == inspectrule.File {
		t.Error("an unknown tag counts as a file")
	}
}

// The tag is asked only about an entry its folder calls a reparse point.
func TestListedKindAsksNothingAboutPlainEntries(t *testing.T) {
	old := inspectReparseTag
	defer func() { inspectReparseTag = old }()
	inspectReparseTag = func(p string) (uint32, bool) { t.Errorf("asked about %s", p); return 0, false }
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	des, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]inspectrule.Kind{"a.txt": inspectrule.File, "sub": inspectrule.Folder}
	for _, de := range des {
		fi, err := de.Info()
		if err != nil {
			t.Fatal(err)
		}
		if got := listedKind(filepath.Join(dir, de.Name()), fi); got != want[de.Name()] {
			t.Errorf("%s is %v", de.Name(), got)
		}
	}
}
