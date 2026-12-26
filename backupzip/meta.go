package backupzip

import (
	"archive/zip"
	"encoding/binary"
	"strings"
	"time"

	"filedo/fsx"
)

const dosDirectory = 0x10

// entryHeader is the header of one written entry. The read-only, hidden and
// system attributes go to the DOS byte of the external attributes. A time the
// DOS and Info-ZIP fields cannot hold is stored exactly in the NTFS extra field,
// those fields taking the nearest time they can; Modified stays zero then, or
// the writer would add the clamped time after it and readers take the last one
// (FILEDO-1282).
func entryHeader(name string, method uint16, mod time.Time, attrs uint32) *zip.FileHeader {
	h := &zip.FileHeader{Name: name, Method: method}
	if attrs &= fsx.KeptAttrs; attrs != 0 {
		h.ExternalAttrs = attrs
		if strings.HasSuffix(name, "/") {
			h.ExternalAttrs |= dosDirectory
		}
	}
	clamped := clampZipModTime(mod)
	if clamped.Equal(mod) {
		h.Modified = mod
		return h
	}
	y, m, d := clamped.Date()
	hr, min, sec := clamped.Clock()
	h.ModifiedDate = uint16((y-1980)<<9 | int(m)<<5 | d)
	h.ModifiedTime = uint16(hr<<11 | min<<5 | sec/2)

	ft := fsx.FiletimeFromTime(mod)
	ticks := uint64(ft.HighDateTime)<<32 | uint64(ft.LowDateTime)
	extra := make([]byte, 36)
	binary.LittleEndian.PutUint16(extra[0:], 0x000a) // NTFS
	binary.LittleEndian.PutUint16(extra[2:], 32)
	binary.LittleEndian.PutUint16(extra[8:], 0x0001) // modified, accessed, created
	binary.LittleEndian.PutUint16(extra[10:], 24)
	for off := 12; off < len(extra); off += 8 {
		binary.LittleEndian.PutUint64(extra[off:], ticks)
	}
	h.Extra = extra
	return h
}

// EntryAttrs are the attributes to set on what f restores to: none for an entry
// made on a system whose attribute byte does not mean Windows attributes.
func EntryAttrs(f *zip.File) uint32 {
	if f == nil {
		return 0
	}
	switch f.CreatorVersion >> 8 {
	case 0, 10, 14: // FAT, NTFS, VFAT
		return f.ExternalAttrs & fsx.KeptAttrs
	}
	return 0
}

// priorEntryFits reports whether an entry of an interrupted pack still carries
// e's attributes and, where only the NTFS field holds it, e's time.
func priorEntryFits(f *zip.File, e Entry) bool {
	if EntryAttrs(f) != e.Attrs&fsx.KeptAttrs {
		return false
	}
	return clampZipModTime(e.ModTime).Equal(e.ModTime) || f.Modified.Equal(e.ModTime.Truncate(100))
}
