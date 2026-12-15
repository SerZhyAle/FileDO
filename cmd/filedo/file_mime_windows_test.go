//go:build windows

package main

import (
	"mime"
	"testing"
)

func TestLookupWindowsMimeTypeMatchesStdlib(t *testing.T) {
	exts := []string{
		"",
		"txt",
		".txt",
		".TXT",
		".mod",
		".md",
		".json",
		".png",
		".jpg",
		".js",
		".html",
		".css",
		".xml",
		".pdf",
		".zip",
		".exe",
		".svg",
		".wav",
		".mp4",
		".unknown_filedo_ext_0303",
	}
	for _, ext := range exts {
		want := mime.TypeByExtension(ext)
		got := lookupWindowsMimeType(ext)
		if got != want {
			t.Errorf("lookupWindowsMimeType(%q) = %q, want stdlib %q", ext, got, want)
		}
	}
}
