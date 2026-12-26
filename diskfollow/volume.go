// Package diskfollow keeps the index of one volume true: it fills it by a walk,
// follows the change journal, notices a gap, saves it and continues after a
// restart. It gives an answer only after it has read the journal to its present
// end; whatever it cannot account for leads to a new walk, never to an answer
// from the old index.
package diskfollow

import (
	"context"
	"errors"
	"fmt"

	"filedo/diskindex"
	"filedo/diskvolume"

	"golang.org/x/sys/windows"
)

// ErrGone is a file or folder that is no longer on the volume.
var ErrGone = errors.New("diskfollow: gone")

// Volume is what the follower needs of a disk. A missing file or folder is
// ErrGone.
type Volume interface {
	Serial() uint64
	Top() (diskindex.ID, error) // the folder whose subtree is indexed
	Journal() (diskvolume.Journal, error)
	Read(ctx context.Context, id uint64, from int64, fn func(diskvolume.Record)) (int64, error)
	Walk(ctx context.Context, start []diskindex.ID, table *diskvolume.Table, visit diskvolume.Visit) error
	List(dir diskindex.ID, table *diskvolume.Table) (diskvolume.Listing, error)
	File(id diskindex.ID) (diskvolume.FileInfo, error)
}

// Disk is a real volume.
type Disk struct {
	Root    string // "C:\"
	Number  uint32 // the volume's serial number
	Folder  string // the folder whose subtree is indexed; "" is Root
	Workers int    // parallel listers of a walk; 0 is 8
}

func gone(err error) error {
	for _, code := range []error{windows.ERROR_INVALID_PARAMETER, windows.ERROR_FILE_NOT_FOUND,
		windows.ERROR_PATH_NOT_FOUND, windows.ERROR_DELETE_PENDING, windows.ERROR_DIRECTORY} {
		if errors.Is(err, code) {
			return fmt.Errorf("%w: %w", ErrGone, err)
		}
	}
	return err
}

// Serial is the volume's serial number.
func (d *Disk) Serial() uint64 { return uint64(d.Number) }

// Top is the ID of the indexed folder.
func (d *Disk) Top() (diskindex.ID, error) {
	if d.Folder == "" {
		return diskvolume.FolderID(d.Root)
	}
	return diskvolume.FolderID(d.Folder)
}

// Journal is the state of the change journal.
func (d *Disk) Journal() (diskvolume.Journal, error) { return diskvolume.QueryJournal(d.Root) }

// Read reads the journal to its present end.
func (d *Disk) Read(ctx context.Context, id uint64, from int64, fn func(diskvolume.Record)) (int64, error) {
	return diskvolume.ReadJournal(ctx, d.Root, id, from, fn)
}

// Walk lists the folders in start and all below them.
func (d *Disk) Walk(ctx context.Context, start []diskindex.ID, table *diskvolume.Table, visit diskvolume.Visit) error {
	workers := d.Workers
	if workers == 0 {
		workers = 8
	}
	return diskvolume.Walk(ctx, d.Root, start, workers, table, nil,
		func(dir diskindex.ID, l diskvolume.Listing, err error) { visit(dir, l, gone(err)) })
}

// List lists one folder.
func (d *Disk) List(dir diskindex.ID, table *diskvolume.Table) (diskvolume.Listing, error) {
	l, err := diskvolume.List(d.Root, dir, table)
	return l, gone(err)
}

// fileReader reads many files with one handle of the volume.
func (d *Disk) fileReader() (*diskvolume.FileReader, error) { return diskvolume.OpenFileReader(d.Root) }

// File reads a file's or folder's own record.
func (d *Disk) File(id diskindex.ID) (diskvolume.FileInfo, error) {
	f, err := diskvolume.File(d.Root, id)
	return f, gone(err)
}
