package backupzip

import (
	"path/filepath"
	"strings"
)

// ZipExtensions are the file extensions a zip written by FileDO may carry
// (FILEDO-0360): the plain .zip and the containers that are zips underneath -
// Android packages and bundles, a Java archive, Windows app packages. The list
// is short and fixed on purpose: a destination named anything else is refused,
// so a typo never produces a zip nobody can name.
var ZipExtensions = []string{".zip", ".apk", ".apks", ".aab", ".jar", ".msix", ".appx"}

// IsZipExtension reports whether ext (with its dot, any case) is one of
// ZipExtensions.
func IsZipExtension(ext string) bool {
	for _, z := range ZipExtensions {
		if strings.EqualFold(ext, z) {
			return true
		}
	}
	return false
}

// HasZipExtension reports whether the name or path ends in one of ZipExtensions.
func HasZipExtension(name string) bool { return IsZipExtension(filepath.Ext(name)) }
