package fdsec

import (
	"bytes"
	"fmt"
	"io"
)

// Listing and partial reading of a container (FILEDO-0442). Nothing here
// changes the format: the manifest and the per-entry streams of FDSEC-FORMAT.md
// section 17 are read as they are.

// TreeIndex is a suite-3 container's authenticated manifest together with the
// offset of every file entry's stream.
type TreeIndex struct {
	Meta    TreeMetadata
	Entries []TreeEntry
	offs    []int64
}

// ReadTreeIndex reads the directory block and the whole manifest, verifies both
// and the file-length arithmetic (sections 17.6, 17.8) and reads no entry
// stream. A cut or padded container is refused here. The returned index is
// never nil; on an error it carries what had authenticated.
func (c *Container) ReadTreeIndex(opts ...StreamOption) (*TreeIndex, error) {
	so := newStreamOpts(opts)
	tm, mlen, mdigest, err := c.readDirBlock()
	ix := &TreeIndex{Meta: tm}
	if err != nil {
		return ix, err
	}
	h := c.h
	total, err := c.src.Seek(0, io.SeekEnd)
	if err != nil {
		return ix, fmt.Errorf("fdsec: size container: %w", err)
	}

	// The manifest stream must fit in the file before a byte of it is read,
	// which also bounds the memory the manifest can claim.
	end, ok := h.streamEnd(h.preLen(), mlen)
	if !ok || end > total {
		return ix, fmt.Errorf("%w: file length %d cannot hold a %d-byte manifest", ErrDamaged, total, mlen)
	}
	var mbuf bytes.Buffer
	got, err := c.openStream(&mbuf, streamID{manifest: true}, h.preLen(), mlen, so, 0, 0)
	if err != nil {
		return ix, err
	}
	if got != mdigest {
		return ix, fmt.Errorf("%w: the manifest does not hash to its sealed digest", ErrDamaged)
	}
	entries, err := parseManifest(mbuf.Bytes(), tm.Entries, tm.TotalSize)
	if err != nil {
		return ix, err
	}

	// Stream offsets are derived, never stored; the file length must equal
	// the end of the last stream rounded to a cluster (section 17.6).
	offs := make([]int64, len(entries))
	for i, e := range entries {
		if e.Kind != KindFile {
			continue
		}
		offs[i] = end
		if end, ok = h.streamEnd(end, e.Size); !ok {
			return ix, fmt.Errorf("%w: sealed sizes cause length overflow", ErrDamaged)
		}
	}
	if total != end {
		return ix, fmt.Errorf("%w: file length %d is impossible for this tree (want %d)", ErrDamaged, total, end)
	}
	ix.Entries, ix.offs = entries, offs
	return ix, nil
}

// UnpackEntry writes the bytes of the file entry at manifest position i to dst
// and checks them against the entry's sealed digest. done and total place the
// entry inside the caller's progress. When it fails, what dst received is the
// caller's to discard.
func (c *Container) UnpackEntry(ix *TreeIndex, i int, dst io.Writer, done, total int64, opts ...StreamOption) error {
	if i < 0 || i >= len(ix.Entries) || ix.Entries[i].Kind != KindFile {
		return fmt.Errorf("fdsec: entry %d is not a file", i)
	}
	e := ix.Entries[i]
	sum, err := c.openStream(dst, streamID{entry: int64(i)}, ix.offs[i], e.Size, newStreamOpts(opts), done, total)
	if err != nil {
		return err
	}
	if sum != e.digest {
		return fmt.Errorf("%w: entry %d does not hash to its sealed digest", ErrDamaged, i)
	}
	return nil
}
