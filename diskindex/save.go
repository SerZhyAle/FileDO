package diskindex

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"hash"
	"hash/crc32"
	"io"
	"os"
)

// The saved file: the header (magic, layout version, volume serial, journal ID,
// position, folder count), then every folder with its parent before it, then the
// caller's own block (length, bytes), then the CRC-32C of all that. All numbers
// are little endian.
const (
	magic = "FDOINDEX"
	// 3: a saved 2 lacks what a walk had wrongly skipped (FILEDO-1021), so it is
	// refused and the volume walked again. 4: a saved 3 can hold old sizes of
	// files that were open when it was filled (FILEDO-1092). 5: a saved 4 can hold
	// the items of a container layer as links, so it lacks them (FILEDO-1210). A
	// change of what counts always raises this number: the journal does not report
	// an entry that only counts differently now.
	layoutVersion = 5
)

// ErrNoIndex is a saved file that must not be used.
var ErrNoIndex = errors.New("diskindex: no usable saved index")

var castagnoli = crc32.MakeTable(crc32.Castagnoli)

// Mark says which volume an index belongs to and how far in its journal it is.
type Mark struct {
	VolumeSerial uint64
	JournalID    uint64
	Position     int64
}

// Image returns the index as a file holds it. extra is kept with it and returned
// by Load: what the caller needs to use the index again, such as the descriptors
// its numbers stand for.
func (ix *Index) Image(mark Mark, extra []byte) []byte {
	const perFolder, perFile = 16 + 4 + 4 + 1 + 8 + 2 + 4, 2 + 8 + 8
	size := len(magic) + 4 + 3*8 + 4 + 4 + len(extra) + 4
	for i := range ix.recs {
		f := &ix.recs[i]
		size += perFolder + len(f.name) + perFile*len(f.files) + len(f.names)
	}
	le := binary.LittleEndian
	out := append(make([]byte, 0, size), magic...)
	out = le.AppendUint32(out, layoutVersion)
	out = le.AppendUint64(out, mark.VolumeSerial)
	out = le.AppendUint64(out, mark.JournalID)
	out = le.AppendUint64(out, uint64(mark.Position))
	out = le.AppendUint32(out, uint32(len(ix.byID)))

	// The queue holds record numbers; a parent is named by its place in the queue.
	queue, parents := make([]int32, 1, len(ix.byID)), make([]int32, 1, len(ix.byID))
	queue[0], parents[0] = root, none
	for i := 0; i < len(queue); i++ {
		f := &ix.recs[queue[i]]
		out = append(out, f.id[:]...)
		out = le.AppendUint32(out, uint32(parents[i]))
		out = le.AppendUint32(out, f.desc)
		out = append(out, f.flags)
		out = le.AppendUint64(out, uint64(f.mtime))
		out = le.AppendUint16(out, uint16(len(f.name)))
		out = append(out, f.name...)
		out = le.AppendUint32(out, uint32(len(f.files)))
		for j := range f.files {
			out = le.AppendUint16(out, f.files[j].len)
			out = append(out, f.fileName(j)...)
			out = le.AppendUint64(out, uint64(f.files[j].size))
			out = le.AppendUint64(out, uint64(f.files[j].mtime))
		}
		for c := f.firstChild; c != none; c = ix.recs[c].nextSibling {
			queue = append(queue, c)
			parents = append(parents, int32(i))
		}
	}
	out = le.AppendUint32(out, uint32(len(extra)))
	out = append(out, extra...)
	return le.AppendUint32(out, crc32.Checksum(out, castagnoli))
}

// WriteImage writes an image to a temporary name beside path, then renames it.
func WriteImage(path string, image []byte) (err error) {
	temp := path + ".tmp"
	out, err := os.Create(temp)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			out.Close()
			os.Remove(temp)
		}
	}()
	if _, err = out.Write(image); err != nil {
		return err
	}
	if err = out.Sync(); err != nil {
		return err
	}
	if err = out.Close(); err != nil {
		return err
	}
	return os.Rename(temp, path)
}

// Save writes the image of the index to path.
func (ix *Index) Save(path string, mark Mark, extra []byte) error {
	return WriteImage(path, ix.Image(mark, extra))
}

type decoder struct {
	r   *bufio.Reader
	crc hash.Hash32
	// left bounds what a damaged length can make Load allocate.
	left int64
	err  error
	buf  [maxName]byte
}

// raw returns the next n bytes, valid until the next call; after an error it
// returns zeroes.
func (d *decoder) raw(n int) []byte {
	b := d.buf[:n]
	if d.err == nil {
		if _, err := io.ReadFull(d.r, b); err != nil {
			d.err = fmt.Errorf("%w: cut short", ErrNoIndex)
		}
		d.left -= int64(n)
	}
	if d.err != nil {
		clear(b)
		return b
	}
	d.crc.Write(b)
	return b
}

func (d *decoder) u16() uint16 { return binary.LittleEndian.Uint16(d.raw(2)) }
func (d *decoder) u32() uint32 { return binary.LittleEndian.Uint32(d.raw(4)) }
func (d *decoder) u64() uint64 { return binary.LittleEndian.Uint64(d.raw(8)) }

// Load reads a saved index of the volume with this serial. Every mismatch is
// ErrNoIndex; a missing or unreadable file is the error of the operating system.
func Load(path string, volumeSerial uint64) (*Index, Mark, []byte, error) {
	in, err := os.Open(path)
	if err != nil {
		return nil, Mark{}, nil, err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return nil, Mark{}, nil, err
	}
	d := &decoder{r: bufio.NewReaderSize(in, 1<<20), crc: crc32.New(castagnoli), left: info.Size()}
	ix, mark, extra, err := d.index(volumeSerial)
	if err != nil {
		return nil, Mark{}, nil, err
	}
	return ix, mark, extra, nil
}

func (d *decoder) index(volumeSerial uint64) (*Index, Mark, []byte, error) {
	refuse := func(why string) (*Index, Mark, []byte, error) {
		if d.err != nil {
			return nil, Mark{}, nil, d.err
		}
		return nil, Mark{}, nil, fmt.Errorf("%w: %s", ErrNoIndex, why)
	}
	if string(d.raw(len(magic))) != magic {
		return refuse("wrong magic")
	}
	if d.u32() != layoutVersion {
		return refuse("another layout version")
	}
	var mark Mark
	mark.VolumeSerial = d.u64()
	mark.JournalID = d.u64()
	mark.Position = int64(d.u64())
	if mark.VolumeSerial != volumeSerial {
		return refuse("another volume")
	}
	const minFolder, minFile = 39, 18
	count := int64(d.u32())
	if count < 1 || count > d.left/minFolder {
		return refuse("impossible folder count")
	}
	ix := &Index{recs: make([]folder, 0, count), byID: make(map[ID]int32, count)}
	for i := int32(0); int64(i) < count && d.err == nil; i++ {
		f := folder{parent: none, firstChild: none, nextSibling: none}
		copy(f.id[:], d.raw(len(f.id)))
		parent := int32(d.u32())
		f.desc = d.u32()
		f.flags = d.raw(1)[0]
		f.mtime = int64(d.u64())
		f.name = string(d.raw(int(d.u16())))
		files := int64(d.u32())
		if files > d.left/minFile {
			return refuse("impossible file count")
		}
		if files > 0 {
			f.files = make([]file, 0, files)
		}
		var names []byte
		for range files {
			name := d.raw(int(d.u16()))
			entry := file{off: uint32(len(names)), len: uint16(len(name))}
			names = append(names, name...)
			entry.size = int64(d.u64())
			entry.mtime = int64(d.u64())
			f.files = append(f.files, entry)
			f.ownBytes += entry.size
		}
		if len(names) > 0 {
			f.names = append(make([]byte, 0, len(names)), names...)
		}
		f.totalBytes, f.totalFiles = f.ownBytes, int64(len(f.files))
		if _, twice := ix.byID[f.id]; twice {
			return refuse("a folder twice")
		}
		if (i == root) != (parent == none) || parent >= i || parent < none {
			return refuse("broken tree")
		}
		ix.byID[f.id] = i
		ix.recs = append(ix.recs, f)
		if parent != none {
			p := &ix.recs[parent]
			ix.recs[i].parent = parent
			ix.recs[i].nextSibling = p.firstChild
			p.firstChild = i
		}
	}
	size := int64(d.u32())
	if d.err != nil {
		return nil, Mark{}, nil, d.err
	}
	if size > d.left {
		return refuse("impossible block length")
	}
	extra := make([]byte, size)
	if _, err := io.ReadFull(d.r, extra); err != nil {
		return refuse("cut short")
	}
	d.crc.Write(extra)
	sum := d.crc.Sum32()
	if d.u32() != sum {
		return refuse("wrong checksum")
	}
	if _, err := d.r.ReadByte(); err != io.EOF {
		return refuse("data after the checksum")
	}
	// Children come after their parents, so one pass from the end sums the tree.
	for i := len(ix.recs) - 1; i > 0; i-- {
		f := &ix.recs[i]
		p := &ix.recs[f.parent]
		p.totalBytes += f.totalBytes
		p.totalFiles += f.totalFiles
		p.totalFolders += f.totalFolders + 1
	}
	return ix, mark, extra, nil
}
