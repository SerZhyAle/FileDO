//go:build windows

package main

import (
	"context"
	"errors"
	"path/filepath"
	"strings"

	"filedo/fileholders"
	"filedo/servwire"

	"golang.org/x/sys/windows"
)

// holderFacts are the machine facts of "holders"; the tests replace them.
type holderFacts struct {
	driveType  func(root string) uint32
	attributes func(path string) (uint32, error) // of the entry itself, a link is not followed
	find       func(file string) ([]fileholders.Holder, []string, error)
}

var machineHolderFacts = holderFacts{
	driveType: func(root string) uint32 {
		p, err := windows.UTF16PtrFromString(root)
		if err != nil {
			return windows.DRIVE_UNKNOWN
		}
		return windows.GetDriveType(p)
	},
	attributes: func(path string) (uint32, error) {
		p, err := windows.UTF16PtrFromString(`\\?\` + path)
		if err != nil {
			return 0, err
		}
		return windows.GetFileAttributes(p)
	},
	find: func(file string) ([]fileholders.Holder, []string, error) {
		return fileholders.FindAll([]string{file})
	},
}

// holdersRefusal is the path rule: "" when the service may ask about path. The
// service would log on to another computer with the machine's account if it
// followed a link there, so only a plain file on a fixed local disk passes. The
// parts are read from the drive down and nothing below a link is touched.
func holdersRefusal(path string, facts holderFacts) string {
	if len(path) < 4 || !servwire.IsDriveName(path[:2]) || path[2] != '\\' ||
		strings.Contains(path[2:], ":") || filepath.Clean(path) != path {
		return servwire.RefusalNotAllowed
	}
	parts := strings.Split(path[3:], `\`)
	for _, part := range parts {
		// Windows drops a trailing dot or space: another name would be opened.
		if part == "" || strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") {
			return servwire.RefusalNotAllowed
		}
	}
	if facts.driveType(path[:3]) != windows.DRIVE_FIXED {
		return servwire.RefusalNotAllowed
	}
	prefix := path[:2]
	for i, part := range parts {
		prefix += `\` + part
		attr, err := facts.attributes(prefix)
		switch {
		case errors.Is(err, windows.ERROR_FILE_NOT_FOUND), errors.Is(err, windows.ERROR_PATH_NOT_FOUND):
			return servwire.RefusalNotFound
		case errors.Is(err, windows.ERROR_INVALID_NAME):
			return servwire.RefusalNotAllowed
		case err != nil:
			return servwire.RefusalUnreadableToService
		case attr&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0:
			return servwire.RefusalNotAllowed
		case i == len(parts)-1 && attr&windows.FILE_ATTRIBUTE_DIRECTORY != 0:
			return servwire.RefusalNotAllowed // the question is about a file
		}
	}
	return ""
}

// holders names the programs that hold one file. It names programs, never
// contents, so the caller's right to the file is not asked.
func (v *volumeSet) holders(ctx context.Context, path string) *servwire.Answer {
	facts := machineHolderFacts
	if v.holderFacts != nil {
		facts = *v.holderFacts
	}
	if refusal := holdersRefusal(path, facts); refusal != "" {
		return servwire.Refuse(refusal)
	}
	if ctx.Err() != nil {
		return servwire.Refuse(servwire.RefusalFailed)
	}
	found, refused, err := facts.find(path)
	switch {
	case err != nil:
		return servwire.Refuse(servwire.RefusalFailed)
	case len(refused) > 0:
		return servwire.Refuse(servwire.RefusalUnreadableToService)
	}
	return &servwire.Answer{Protocol: servwire.Protocol, OK: true, Holders: found}
}
