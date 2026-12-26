package main

import (
	"encoding/binary"
	"io"
	"os"
)

// imageSize is the pixel size a picture's own header states (FILEDO-1451).
type imageSize struct {
	Width  int `json:"width"`
	Height int `json:"height"`
}

// readImageSize returns the pixel size of a PNG, JPEG, ICO or BMP file, and nil
// for any other content or a header that cannot be read.
func readImageSize(path string) *imageSize {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil
	}
	return imageSizeFrom(f, st.Size())
}

// imageSizeFrom judges by the content, not by the name. It reads headers only.
func imageSizeFrom(r io.ReaderAt, size int64) *imageSize {
	var head [26]byte
	n, _ := r.ReadAt(head[:], 0)
	b := head[:n]
	var w, h int
	switch {
	case len(b) >= 24 && string(b[:8]) == "\x89PNG\r\n\x1a\n" && string(b[12:16]) == "IHDR":
		w = int(binary.BigEndian.Uint32(b[16:]))
		h = int(binary.BigEndian.Uint32(b[20:]))
	case len(b) >= 26 && string(b[:2]) == "BM":
		switch dib := binary.LittleEndian.Uint32(b[14:]); {
		case dib == 12:
			w = int(binary.LittleEndian.Uint16(b[18:]))
			h = int(binary.LittleEndian.Uint16(b[20:]))
		case dib >= 16 && dib <= 124:
			w = int(int32(binary.LittleEndian.Uint32(b[18:])))
			h = int(int32(binary.LittleEndian.Uint32(b[22:])))
			if h < 0 { // a top-down bitmap
				h = -h
			}
		}
	case len(b) >= 6 && string(b[:4]) == "\x00\x00\x01\x00":
		w, h = icoSize(r, int(binary.LittleEndian.Uint16(b[4:])), size)
	case len(b) >= 4 && b[0] == 0xFF && b[1] == 0xD8 && b[2] == 0xFF:
		w, h = jpegSize(r)
	}
	if w <= 0 || h <= 0 {
		return nil
	}
	return &imageSize{Width: w, Height: h}
}

// icoSize returns the largest picture in the icon directory. Every entry must
// point inside the file, so that other data starting 00 00 01 00 is not an icon.
func icoSize(r io.ReaderAt, count int, size int64) (w, h int) {
	if count < 1 || count > 1024 {
		return 0, 0
	}
	dir := make([]byte, 16*count)
	if _, err := r.ReadAt(dir, 6); err != nil {
		return 0, 0
	}
	for i := 0; i < count; i++ {
		e := dir[16*i:]
		length := int64(binary.LittleEndian.Uint32(e[8:]))
		offset := int64(binary.LittleEndian.Uint32(e[12:]))
		if e[3] != 0 || length == 0 || offset < int64(6+len(dir)) || offset+length > size {
			return 0, 0
		}
		ew, eh := int(e[0]), int(e[1])
		if ew == 0 {
			ew = 256
		}
		if eh == 0 {
			eh = 256
		}
		if ew*eh > w*h {
			w, h = ew, eh
		}
	}
	return w, h
}

// jpegSize walks the marker segments up to the frame header (SOFn). The size is
// the stored one: an Exif orientation is not applied.
func jpegSize(r io.ReaderAt) (w, h int) {
	pos := int64(2)
	var b [9]byte
	for i := 0; i < 4096; i++ {
		n, _ := r.ReadAt(b[:], pos)
		if n < 2 || b[0] != 0xFF {
			break
		}
		marker := b[1]
		switch {
		case marker == 0xFF: // fill byte
			pos++
			continue
		case marker == 0x01 || (marker >= 0xD0 && marker <= 0xD8):
			pos += 2
			continue
		case marker == 0xD9 || marker == 0xDA || n < 4:
			return 0, 0
		}
		if marker >= 0xC0 && marker <= 0xCF && marker != 0xC4 && marker != 0xC8 && marker != 0xCC {
			if n < 9 {
				return 0, 0
			}
			return int(binary.BigEndian.Uint16(b[7:])), int(binary.BigEndian.Uint16(b[5:]))
		}
		length := int64(binary.BigEndian.Uint16(b[2:]))
		if length < 2 {
			break
		}
		pos += 2 + length
	}
	return 0, 0
}
