//go:build windows

// Package fileident reads who a file is: the build of a program or installer,
// its signature, the download mark Windows left on it, and who may read and change it. It only
// reads, makes no network request of its own, and reports a fact it cannot read
// as "could not verify" with the reason.
package fileident

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

// CouldNotVerify is what stands in place of a fact that could not be read.
const CouldNotVerify = "could not verify"

// Facts is everything this package can tell about one file.
type Facts struct {
	Binary    *Binary       // nil: not a program or an installer
	Mark      *DownloadMark // nil: no mark, and the file is not one that states "none"
	Access    *Access
	Signature *Signature // nil: not a program or an installer
}

const (
	attrOffline            = 0x00001000
	attrRecallOnOpen       = 0x00040000
	attrRecallOnDataAccess = 0x00400000
)

// Read collects the facts of the regular file at path. apiPath is the same file
// in the form the Win32 API takes (long paths prefixed).
func Read(path, apiPath string) Facts {
	return ReadSelected(path, apiPath, Want{Binary: true, Signature: true, Mark: true, Access: true})
}

// Want names the facts a caller asks for; the others are not computed. A
// signature or a mark needs the kind of the file, so either one reads Binary.
type Want struct {
	Binary, Signature, Mark, Access bool
}

// ReadSelected is Read for the facts of want alone: a signature check and the
// account names of the access list cost far more than the rest of a file's facts.
func ReadSelected(path, apiPath string, want Want) Facts {
	full, err := filepath.Abs(path)
	if err != nil {
		full = path
	}
	var f Facts
	switch {
	case !want.Binary && !want.Signature && !want.Mark:
	case onlineOnly(apiPath):
		// Reading the first bytes would download the file.
		if hasProgramName(full) {
			f.Binary = &Binary{Kind: kindByName(full), Unverified: map[string]string{
				"contents": "the file is online-only and was not downloaded",
			}}
			f.Signature = unverified("the file is online-only and was not downloaded")
		}
	default:
		f.Binary = readBinary(full, apiPath)
		if f.Binary != nil && want.Signature {
			f.Signature = readSignature(apiPath)
		}
	}
	if want.Mark {
		f.Mark = readMark(full, f.Binary != nil)
	}
	if want.Access {
		f.Access = readAccess(apiPath)
	}
	return f
}

func onlineOnly(apiPath string) bool {
	p, err := windows.UTF16PtrFromString(apiPath)
	if err != nil {
		return false
	}
	attrs, err := windows.GetFileAttributes(p)
	return err == nil && attrs&(attrOffline|attrRecallOnOpen|attrRecallOnDataAccess) != 0
}

func hasProgramName(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".exe", ".dll", ".sys", ".msi":
		return true
	}
	return false
}

func kindByName(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".msi":
		return KindInstaller
	case ".dll":
		return KindLibrary
	}
	return KindProgram
}

// readBinary decides the kind by the first bytes, never by the name.
func readBinary(full, apiPath string) *Binary {
	file, err := os.Open(apiPath)
	if err != nil {
		if hasProgramName(full) {
			return &Binary{Kind: kindByName(full), Unverified: map[string]string{"contents": reason(err)}}
		}
		return nil
	}
	defer file.Close()
	head := make([]byte, 8)
	n, err := io.ReadFull(file, head)
	if err != nil && err != io.ErrUnexpectedEOF && err != io.EOF {
		if hasProgramName(full) {
			return &Binary{Kind: kindByName(full), Unverified: map[string]string{"contents": reason(err)}}
		}
		return nil
	}
	head = head[:n]
	switch {
	case len(head) >= 2 && head[0] == 'M' && head[1] == 'Z':
		return readPE(file, apiPath)
	case string(head) == "\xD0\xCF\x11\xE0\xA1\xB1\x1A\xE1":
		return readMSI(full)
	}
	return nil
}

// reason keeps the system's words and drops the path the card already shows.
func reason(err error) string {
	if pe, ok := err.(*os.PathError); ok {
		err = pe.Err
	}
	return strings.TrimRight(fmt.Sprint(err), " .\r\n")
}
