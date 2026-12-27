//go:build windows

package main

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"filedo/fileident"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// Windows file attributes
const (
	FILE_ATTRIBUTE_READONLY            = 0x01
	FILE_ATTRIBUTE_HIDDEN              = 0x02
	FILE_ATTRIBUTE_SYSTEM              = 0x04
	FILE_ATTRIBUTE_DIRECTORY           = 0x10
	FILE_ATTRIBUTE_ARCHIVE             = 0x20
	FILE_ATTRIBUTE_DEVICE              = 0x40
	FILE_ATTRIBUTE_NORMAL              = 0x80
	FILE_ATTRIBUTE_TEMPORARY           = 0x100
	FILE_ATTRIBUTE_SPARSE_FILE         = 0x200
	FILE_ATTRIBUTE_REPARSE_POINT       = 0x400
	FILE_ATTRIBUTE_COMPRESSED          = 0x800
	FILE_ATTRIBUTE_OFFLINE             = 0x1000
	FILE_ATTRIBUTE_NOT_CONTENT_INDEXED = 0x2000
	FILE_ATTRIBUTE_ENCRYPTED           = 0x4000
)

func getFileInfo(path string, fullScan bool) (FileInfo, error) {
	return getFileInfoWanted(path, func(string) bool { return true })
}

// getFileInfoWanted collects the file facts whose answer keys want accepts and
// does not compute the costly ones it refuses (`info --only`, FILEDO-1610).
func getFileInfoWanted(path string, want func(key string) bool) (FileInfo, error) {
	info, err := os.Stat(path)
	if err != nil {
		return FileInfo{}, fmt.Errorf("failed to get file information for '%s': %w", path, err)
	}

	if info.IsDir() {
		return FileInfo{}, fmt.Errorf("'%s' is a directory, not a file", path)
	}

	creationTime := getFileCreationTime(info)
	extension := strings.ToLower(filepath.Ext(path))
	mimeType := ""
	if want("mimeType") {
		mimeType = lookupWindowsMimeType(extension)
	}

	// Check if file is executable
	isExecutable := isExecutableFile(extension)

	// Get Windows file attributes
	attrs := getWindowsFileAttributes(path)
	var isLink bool
	var linkKind, linkTarget string
	if want("isLink") || want("linkKind") || want("linkTarget") {
		isLink, linkKind, linkTarget = inspectPathLink(path)
	}

	var facts fileident.Facts
	if info.Mode().IsRegular() {
		facts = fileident.ReadSelected(path, longPathForAPI(path), fileident.Want{
			Binary:    want("binary") || want("version"),
			Signature: want("signature"),
			Mark:      want("downloadMark"),
			Access:    want("access"),
		})
	}

	// A cloud placeholder is left alone: reading its header would download it.
	var image *imageSize
	if want("image") && info.Mode().IsRegular() && attrs&(FILE_ATTRIBUTE_OFFLINE|windows.FILE_ATTRIBUTE_RECALL_ON_DATA_ACCESS) == 0 {
		image = readImageSize(path)
	}

	return FileInfo{
		Image:        image,
		Binary:       facts.Binary,
		DownloadMark: facts.Mark,
		Access:       facts.Access,
		Signature:    facts.Signature,
		Path:         path,
		Size:         uint64(info.Size()),
		ModTime:      info.ModTime(),
		CreationTime: creationTime,
		Mode:         info.Mode(),
		Extension:    extension,
		MimeType:     mimeType,
		IsExecutable: isExecutable,
		IsHidden:     attrs&FILE_ATTRIBUTE_HIDDEN != 0,
		IsReadOnly:   attrs&FILE_ATTRIBUTE_READONLY != 0,
		IsSystem:     attrs&FILE_ATTRIBUTE_SYSTEM != 0,
		IsArchive:    attrs&FILE_ATTRIBUTE_ARCHIVE != 0,
		IsTemporary:  attrs&FILE_ATTRIBUTE_TEMPORARY != 0,
		IsCompressed: attrs&FILE_ATTRIBUTE_COMPRESSED != 0,
		IsEncrypted:  attrs&FILE_ATTRIBUTE_ENCRYPTED != 0,
		IsLink:       isLink,
		LinkKind:     linkKind,
		LinkTarget:   linkTarget,
	}, nil
}

// inspectPathLink reports whether path itself is a symbolic link, junction, or
// other name-surrogate reparse point, returning its kind and link target when
// readable. Cloud, dedup, and WOF reparse points are file data, not links.
func inspectPathLink(path string) (bool, string, string) {
	cleaned := filepath.Clean(path)
	if cleaned == "" {
		return false, "", ""
	}
	name, err := windows.UTF16PtrFromString(longPathForAPI(cleaned))
	if err != nil {
		return false, "", ""
	}
	attrs, err := windows.GetFileAttributes(name)
	if err != nil || attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT == 0 {
		return false, "", ""
	}
	var fd windows.Win32finddata
	h, err := windows.FindFirstFile(name, &fd)
	if err != nil {
		return false, "", ""
	}
	windows.FindClose(h)
	tag := fd.Reserved0
	kind := ""
	switch {
	case tag == reparseTagSymlink:
		kind = "symlink"
	case tag == reparseTagMountPoint:
		kind = "junction"
	case tag&reparseTagNameSurrogate != 0:
		kind = "link"
	default:
		return false, "", ""
	}
	target, rerr := os.Readlink(cleaned)
	if rerr != nil {
		target = ""
	}
	return true, kind, target
}

// enrichFileInfo attaches optional inline checksum and/or text-encoding facts
// to an already-collected FileInfo without altering plain info speed when both
// options are off.
func enrichFileInfo(info *FileInfo, hashAlgo string, includeText bool) error {
	if hashAlgo != "" {
		buf := make([]byte, 64*1024)
		digest, hashedBytes, err := computeFileChecksum(info.Path, hashAlgo, buf)
		if err != nil {
			return err
		}
		info.Checksum = &FileChecksumInfo{
			Algorithm: hashAlgo,
			Value:     digest,
			SizeBytes: hashedBytes,
		}
	}
	if includeText {
		analysis, err := inspectOneTextFile(info.Path, int64(info.Size), "")
		if err != nil {
			return err
		}
		info.Text = &analysis
	}
	return nil
}

func getFileCreationTime(info fs.FileInfo) time.Time {
	if stat, ok := info.Sys().(*syscall.Win32FileAttributeData); ok {
		return time.Unix(0, stat.CreationTime.Nanoseconds())
	}
	return time.Time{}
}

func isExecutableFile(extension string) bool {
	executableExtensions := map[string]bool{
		".exe": true,
		".com": true,
		".bat": true,
		".cmd": true,
		".ps1": true,
		".vbs": true,
		".js":  true,
		".jar": true,
		".msi": true,
		".scr": true,
	}
	return executableExtensions[extension]
}

func getWindowsFileAttributes(path string) uint32 {
	pathPtr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0
	}

	attrs, err := windows.GetFileAttributes(pathPtr)
	if err != nil {
		return 0
	}

	return attrs
}

// windowsBuiltinMimeTypes mirrors Go's standard mime builtinTypesLower so
// file metadata lookup avoids importing package mime, whose Windows init
// enumerates every extension subkey under HKEY_CLASSES_ROOT.
var windowsBuiltinMimeTypes = map[string]string{
	".ai":    "application/postscript",
	".apk":   "application/vnd.android.package-archive",
	".apng":  "image/apng",
	".avif":  "image/avif",
	".bin":   "application/octet-stream",
	".bmp":   "image/bmp",
	".com":   "application/octet-stream",
	".css":   "text/css; charset=utf-8",
	".csv":   "text/csv; charset=utf-8",
	".doc":   "application/msword",
	".docx":  "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
	".ehtml": "text/html; charset=utf-8",
	".eml":   "message/rfc822",
	".eps":   "application/postscript",
	".exe":   "application/octet-stream",
	".flac":  "audio/flac",
	".gif":   "image/gif",
	".gz":    "application/gzip",
	".htm":   "text/html; charset=utf-8",
	".html":  "text/html; charset=utf-8",
	".ico":   "image/vnd.microsoft.icon",
	".ics":   "text/calendar; charset=utf-8",
	".jfif":  "image/jpeg",
	".jpeg":  "image/jpeg",
	".jpg":   "image/jpeg",
	".js":    "text/javascript; charset=utf-8",
	".json":  "application/json",
	".m4a":   "audio/mp4",
	".mjs":   "text/javascript; charset=utf-8",
	".mp3":   "audio/mpeg",
	".mp4":   "video/mp4",
	".oga":   "audio/ogg",
	".ogg":   "audio/ogg",
	".ogv":   "video/ogg",
	".opus":  "audio/ogg",
	".pdf":   "application/pdf",
	".pjp":   "image/jpeg",
	".pjpeg": "image/jpeg",
	".png":   "image/png",
	".ppt":   "application/vnd.ms-powerpoint",
	".pptx":  "application/vnd.openxmlformats-officedocument.presentationml.presentation",
	".ps":    "application/postscript",
	".rdf":   "application/rdf+xml",
	".rtf":   "application/rtf",
	".shtml": "text/html; charset=utf-8",
	".svg":   "image/svg+xml",
	".text":  "text/plain; charset=utf-8",
	".tif":   "image/tiff",
	".tiff":  "image/tiff",
	".txt":   "text/plain; charset=utf-8",
	".vtt":   "text/vtt; charset=utf-8",
	".wasm":  "application/wasm",
	".wav":   "audio/wav",
	".webm":  "audio/webm",
	".webp":  "image/webp",
	".xbl":   "text/xml; charset=utf-8",
	".xbm":   "image/x-xbitmap",
	".xht":   "application/xhtml+xml",
	".xhtml": "application/xhtml+xml",
	".xls":   "application/vnd.ms-excel",
	".xlsx":  "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
	".xml":   "text/xml; charset=utf-8",
	".xsl":   "text/xml; charset=utf-8",
	".zip":   "application/zip",
}

// lookupWindowsMimeType matches Go stdlib mime.TypeByExtension on Windows
// by querying only HKEY_CLASSES_ROOT\<ext> instead of enumerating all subkeys.
func lookupWindowsMimeType(ext string) string {
	if len(ext) < 2 || ext[0] != '.' {
		return ""
	}
	extLower := strings.ToLower(ext)
	if k, err := registry.OpenKey(registry.CLASSES_ROOT, extLower, registry.READ); err == nil {
		v, _, verr := k.GetStringValue("Content Type")
		_ = k.Close()
		if verr == nil && v != "" {
			if !(extLower == ".js" && (v == "text/plain" || v == "text/plain; charset=utf-8")) {
				if norm, ok := normalizeRegistryMimeType(v); ok {
					return norm
				}
			}
		}
	}
	return windowsBuiltinMimeTypes[extLower]
}

func isMimeTokenChar(b byte) bool {
	if (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') {
		return true
	}
	switch b {
	case '!', '#', '$', '%', '&', '\'', '*', '+', '-', '.', '^', '_', '`', '|', '~':
		return true
	}
	return false
}

func isMimeToken(s string) bool {
	if len(s) == 0 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !isMimeTokenChar(s[i]) {
			return false
		}
	}
	return true
}

func normalizeRegistryMimeType(raw string) (string, bool) {
	base, rest, hasSemi := strings.Cut(raw, ";")
	base = strings.TrimSpace(base)
	slash := strings.IndexByte(base, '/')
	if slash <= 0 || slash == len(base)-1 {
		return "", false
	}
	major := strings.ToLower(strings.TrimSpace(base[:slash]))
	minor := strings.ToLower(strings.TrimSpace(base[slash+1:]))
	if !isMimeToken(major) || !isMimeToken(minor) {
		return "", false
	}
	mediatype := major + "/" + minor
	params := map[string]string{}
	if hasSemi {
		for rest != "" {
			part, next, more := strings.Cut(rest, ";")
			part = strings.TrimSpace(part)
			if part != "" {
				k, v, ok := strings.Cut(part, "=")
				k = strings.ToLower(strings.TrimSpace(k))
				v = strings.TrimSpace(v)
				if !ok || !isMimeToken(k) {
					return "", false
				}
				if len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"' {
					v = v[1 : len(v)-1]
				}
				if _, dup := params[k]; dup {
					return "", false
				}
				params[k] = v
			}
			if !more {
				break
			}
			rest = next
		}
	}
	if strings.HasPrefix(mediatype, "text/") && params["charset"] == "" {
		params["charset"] = "utf-8"
	}
	if len(params) == 0 {
		return mediatype, true
	}
	keys := make([]string, 0, len(params))
	for k := range params {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString(mediatype)
	for _, k := range keys {
		b.WriteString("; ")
		b.WriteString(k)
		b.WriteByte('=')
		val := params[k]
		if isMimeToken(val) {
			b.WriteString(val)
		} else {
			b.WriteByte('"')
			for i := 0; i < len(val); i++ {
				if val[i] == '"' || val[i] == '\\' {
					b.WriteByte('\\')
				}
				b.WriteByte(val[i])
			}
			b.WriteByte('"')
		}
	}
	return b.String(), true
}
