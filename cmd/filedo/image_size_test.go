package main

import (
	"bytes"
	"testing"
)

func TestImageSizeFromHeader(t *testing.T) {
	ico := "\x00\x00\x01\x00\x02\x00" +
		"\x10\x10\x00\x00\x01\x00\x20\x00\x01\x00\x00\x00\x26\x00\x00\x00" +
		"\x00\x00\x00\x00\x01\x00\x20\x00\x01\x00\x00\x00\x27\x00\x00\x00" + "xy"
	cases := []struct {
		name, body string
		w, h       int
	}{
		{"png", "\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x02\x80\x00\x00\x01\xe0", 640, 480},
		{"bmp top-down", "BM\x00\x00\x00\x00\x00\x00\x00\x00\x36\x00\x00\x00\x28\x00\x00\x00\x03\x00\x00\x00\xfe\xff\xff\xff", 3, 2},
		{"bmp core", "BM\x00\x00\x00\x00\x00\x00\x00\x00\x1a\x00\x00\x00\x0c\x00\x00\x00\x05\x00\x04\x00\x01\x00\x18\x00", 5, 4},
		{"ico largest", ico, 256, 256},
		{"jpeg", "\xff\xd8\xff\xe0\x00\x04ab\xff\xff\xc2\x00\x0b\x08\x00\x20\x00\x30\x01\x01\x11\x00", 48, 32},
		{"jpeg without a frame", "\xff\xd8\xff\xe0 picture \xff\xd9", 0, 0},
		{"cut png", "\x89PNG\r\n\x1a\n", 0, 0},
		{"ico pointing outside", ico[:len(ico)-2], 0, 0},
		{"text", "just some words, long enough to be read as a header", 0, 0},
		{"empty", "", 0, 0},
	}
	for _, c := range cases {
		got := imageSizeFrom(bytes.NewReader([]byte(c.body)), int64(len(c.body)))
		switch {
		case c.w == 0 && got != nil:
			t.Errorf("%s: got %+v, want none", c.name, *got)
		case c.w != 0 && (got == nil || got.Width != c.w || got.Height != c.h):
			t.Errorf("%s: got %+v, want %dx%d", c.name, got, c.w, c.h)
		}
	}
}
