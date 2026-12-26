package fsx

import (
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/windows"
)

// GetVolumePathName opens every folder on the way up, 0.3-1 ms a path, and a
// command asks it for each of its files. Items of one folder lie on one volume,
// unless the item itself is a mount point, so the answer for a folder is kept
// for a moment and serves the items in it.
const volumeAnswerAge = time.Second

type volumeAnswer struct {
	volume string
	at     time.Time
}

var volumeAnswers struct {
	sync.Mutex
	byFolder map[string]volumeAnswer
}

// VolumePathName is GetVolumePathName: the root of the volume (or mount
// point) that holds p, with a trailing separator.
func VolumePathName(p string) (string, error) {
	path := LongPath(p)
	folder := filepath.Dir(path)
	if folder == path || !filepath.IsAbs(path) || filepath.Clean(path) != path || !isPlainItem(path) {
		return askVolumePathName(path)
	}
	volumeAnswers.Lock()
	known, ok := volumeAnswers.byFolder[folder]
	volumeAnswers.Unlock()
	if ok && time.Since(known.at) < volumeAnswerAge {
		return known.volume, nil
	}
	volume, err := askVolumePathName(path)
	if err != nil {
		return "", err
	}
	volumeAnswers.Lock()
	if volumeAnswers.byFolder == nil || len(volumeAnswers.byFolder) >= 4096 {
		volumeAnswers.byFolder = map[string]volumeAnswer{}
	}
	volumeAnswers.byFolder[folder] = volumeAnswer{volume, time.Now()}
	volumeAnswers.Unlock()
	return volume, nil
}

// isPlainItem says that path is not a link or a mount point: an ordinary item,
// or nothing yet.
func isPlainItem(path string) bool {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false
	}
	attrs, err := windows.GetFileAttributes(name)
	if err != nil {
		return err == windows.ERROR_FILE_NOT_FOUND || err == windows.ERROR_PATH_NOT_FOUND
	}
	return attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT == 0
}

func askVolumePathName(path string) (string, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return "", err
	}
	buf := make([]uint16, windows.MAX_LONG_PATH)
	if err := windows.GetVolumePathName(name, &buf[0], uint32(len(buf))); err != nil {
		return "", err
	}
	v := stripExtendedPrefix(windows.UTF16ToString(buf))
	if !strings.HasSuffix(v, `\`) {
		v += `\`
	}
	return v, nil
}
