//go:build windows

package main

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"filedo/diskindex"
	"filedo/diskvolume"
	"filedo/servwire"

	"golang.org/x/sys/windows"
)

// maxStreams is how many locked files are sent at a time.
const maxStreams = 2

// File attributes of contents that are not on this disk (winnt.h).
const (
	attrRecallOnOpen       = 0x00040000
	attrRecallOnDataAccess = 0x00400000

	attrRefused = windows.FILE_ATTRIBUTE_DIRECTORY | windows.FILE_ATTRIBUTE_REPARSE_POINT |
		windows.FILE_ATTRIBUTE_ENCRYPTED | windows.FILE_ATTRIBUTE_OFFLINE |
		attrRecallOnOpen | attrRecallOnDataAccess
)

// lockedFacts are the machine facts of "locked-file"; the tests replace them.
type lockedFacts struct {
	root     func(serial uint32) (string, error)
	openCopy func(device, rel string, id diskindex.ID, access uint32) (windows.Handle, error)
}

var machineLockedFacts = lockedFacts{root: diskvolume.FixedRoot, openCopy: diskvolume.OpenInCopy}

// closedFolders are never read, whoever asks: a name of the file must not hold
// one of these parts.
var closedFolders = []string{
	`\windows\system32\config\`,
	`\windows\ntds\`,
	`\microsoft\protect\`,
	`\microsoft\credentials\`,
	`\microsoft\vault\`,
	`\microsoft\crypto\`,
}

// closedFiles begin the names of the registry hives outside the closed folders,
// and of the logs beside them, such as "NTUSER.DAT{..}.TM.blf".
var closedFiles = []string{`ntuser.dat`, `usrclass.dat`, `amcache.hve`}

// hiveMark begins every registry hive and its .LOG1 and .LOG2, whatever the
// file is called.
const hiveMark = "regf"

// isHive reports a registry hive by its contents. A start that cannot be read
// counts as one.
func isHive(f io.ReaderAt) bool {
	head := make([]byte, len(hiveMark))
	n, err := f.ReadAt(head, 0)
	if err != nil && !errors.Is(err, io.EOF) {
		return true
	}
	return string(head[:n]) == hiveMark
}

// normalizedDataRel returns the normalized volume-relative path of the
// service's data folder ("\ProgramData\FileDOServ"), matching the form
// diskvolume.Names returns. Any failure fails closed.
func normalizedDataRel(data string) (string, bool) {
	if data == "" {
		return "", false
	}
	p, err := windows.UTF16PtrFromString(data)
	if err != nil {
		return "", false
	}
	h, err := windows.CreateFile(p, windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return "", false
	}
	defer windows.CloseHandle(h)
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil || info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 {
		return "", false
	}
	const (
		volumeNameNone = 0x4
		longPath       = 32 << 10
	)
	buf := make([]uint16, longPath)
	n, err := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), volumeNameNone)
	if err != nil || n == 0 || n >= uint32(len(buf)) {
		return "", false
	}
	rel := windows.UTF16ToString(buf[:n])
	if rel == "" || rel[0] != '\\' {
		return "", false
	}
	return rel, true
}

// closedPlace reports a name, from the volume root, that is in a closed folder
// or in the service's normalized volume-relative data folder, or that is the
// name of a registry hive.
func closedPlace(rel, dataRel string) bool {
	rel = strings.ToLower(rel)
	for _, start := range closedFiles {
		if strings.HasPrefix(rel[strings.LastIndexByte(rel, '\\')+1:], start) {
			return true
		}
	}
	for _, part := range closedFolders {
		if strings.Contains(rel, part) {
			return true
		}
	}
	if dataRel == "" || dataRel[0] != '\\' {
		return true // where the own data is is not known
	}
	return strings.HasPrefix(rel, strings.ToLower(strings.TrimSuffix(dataRel, `\`))+`\`)
}

// mayHandOut applies rules 2 to 4 to an open file and returns its names. It is
// asked of the live file and again of the very handle that is read.
func (v *volumeSet) mayHandOut(h windows.Handle, root string, caller windows.Token) ([]string, bool) {
	dataRel, ok := normalizedDataRel(v.data)
	if !ok {
		return nil, false
	}
	var info windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(h, &info) != nil || info.FileAttributes&attrRefused != 0 {
		return nil, false
	}
	sd, err := diskvolume.Descriptor(h)
	if err != nil {
		return nil, false
	}
	if may, err := diskvolume.MayRead(caller, sd); err != nil || !may {
		return nil, false
	}
	names, err := diskvolume.Names(h, root)
	if err != nil || len(names) == 0 {
		return nil, false
	}
	for _, name := range names {
		if closedPlace(name, dataRel) {
			return nil, false
		}
	}
	return names, true
}

// lockedFile answers with the contents of one file as a shadow copy has them.
// Every "no" of the access rule is the same refusal, so a file the caller may
// not read cannot be told from one that is not there.
func (v *volumeSet) lockedFile(ctx context.Context, req *servwire.Request, caller windows.Token) *servwire.Answer {
	facts := machineLockedFacts
	if v.lockedFacts != nil {
		facts = *v.lockedFacts
	}
	id, ok := servwire.ParseFileID(req.FileID)
	if !ok || req.NotBefore == nil {
		return servwire.Refuse(servwire.RefusalBadRequest)
	}
	no := servwire.Refuse(servwire.RefusalNotAllowed)

	root, err := facts.root(req.Volume)
	if err != nil {
		return no
	}
	live, err := diskvolume.OpenByID(root, id, windows.FILE_READ_ATTRIBUTES|windows.READ_CONTROL)
	if err != nil {
		return no
	}
	names, ok := v.mayHandOut(live, root, caller)
	windows.CloseHandle(live)
	if !ok {
		return no
	}

	if v.shadows == nil {
		return servwire.Refuse(servwire.RefusalFailed)
	}
	if v.streams.Add(1) > maxStreams {
		v.streams.Add(-1)
		return servwire.Refuse(servwire.RefusalBusy)
	}
	done := func() { v.streams.Add(-1) }
	// A time to come would make a new copy for every file.
	notBefore := *req.NotBefore
	if now := time.Now(); notBefore.After(now) {
		notBefore = now
	}
	copied, release, err := v.shadows.acquire(ctx, root, notBefore)
	if err != nil {
		done()
		if v.logf != nil {
			v.logf("locked file: %v", withoutPath(err))
		}
		return servwire.Refuse(servwire.RefusalFailed)
	}
	leave := func() {
		release()
		done()
	}

	h, err := facts.openCopy(copied.Device, names[len(names)-1], id, windows.FILE_GENERIC_READ)
	if err != nil {
		leave()
		return no
	}
	f := os.NewFile(uintptr(h), "locked file")
	var info windows.ByHandleFileInformation
	// The rights may have been others at the moment of the copy.
	if _, ok := v.mayHandOut(h, copied.Device+`\`, caller); !ok || isHive(f) || windows.GetFileInformationByHandle(h, &info) != nil {
		f.Close()
		leave()
		return no
	}
	return &servwire.Answer{
		Protocol: servwire.Protocol, OK: true,
		File: &servwire.LockedFile{
			Size:     int64(info.FileSizeHigh)<<32 | int64(info.FileSizeLow),
			Created:  time.Unix(0, info.CreationTime.Nanoseconds()),
			Modified: time.Unix(0, info.LastWriteTime.Nanoseconds()),
			CopiedAt: copied.Made,
		},
		Body: &lockedBody{File: f, leave: sync.OnceFunc(leave)},
	}
}

// lockedBody is the open file of a copy; closing it gives up the copy.
type lockedBody struct {
	*os.File
	leave func()
}

func (b *lockedBody) Close() error {
	defer b.leave()
	return b.File.Close()
}
