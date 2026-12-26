//go:build windows

package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf16"

	"golang.org/x/sys/windows"

	"filedo/fsx"
)

// `filedo delete <link>` removes a junction or symbolic link itself and never
// looks into its target (FILEDO-1361). The link does not go to the Recycle Bin:
// the journal keeps its reparse data and undo makes the same link again, also
// when the target is gone.

// linkFacts is one junction or symbolic link as it is written on disk.
type linkFacts struct {
	Kind   string // linkKindJunction or linkKindSymlink
	Target string // as the link spells it; a relative symlink stays relative
	Data   []byte // the whole reparse buffer
	IsDir  bool
	Attrs  uint32
	Volume bool // a mount point of a volume
}

// describe is the link as one line of an answer.
func (f *linkFacts) describe() string {
	what := f.Kind
	if f.Kind == linkKindSymlink {
		what = "file symlink"
		if f.IsDir {
			what = "folder symlink"
		}
	}
	return what + " -> " + f.Target
}

// readLinkFacts reads the link at path without following it. It returns nil and
// no error for a reparse point that is neither a junction nor a symbolic link.
func readLinkFacts(path string) (*linkFacts, error) {
	p, err := windows.UTF16PtrFromString(longPathForAPI(path))
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(p, windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	defer windows.CloseHandle(h)
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return nil, &os.PathError{Op: "stat", Path: path, Err: err}
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT == 0 {
		return nil, nil
	}
	buf := make([]byte, windows.MAXIMUM_REPARSE_DATA_BUFFER_SIZE)
	var n uint32
	if err := windows.DeviceIoControl(h, windows.FSCTL_GET_REPARSE_POINT, nil, 0, &buf[0], uint32(len(buf)), &n, nil); err != nil {
		return nil, &os.PathError{Op: "read link", Path: path, Err: err}
	}
	facts, err := parseReparseData(buf[:n])
	if facts != nil {
		facts.IsDir = info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0
		facts.Attrs = info.FileAttributes
	}
	return facts, err
}

func parseReparseData(b []byte) (*linkFacts, error) {
	bad := errors.New("the reparse data of the link cannot be read")
	if len(b) < 16 {
		return nil, nil
	}
	le := binary.LittleEndian
	facts := &linkFacts{Data: append([]byte(nil), b...)}
	start := 16
	switch le.Uint32(b) {
	case windows.IO_REPARSE_TAG_MOUNT_POINT:
		facts.Kind = linkKindJunction
	case windows.IO_REPARSE_TAG_SYMLINK:
		facts.Kind = linkKindSymlink
		start = 20
	default:
		return nil, nil
	}
	name := func(off, length uint16) (string, bool) {
		from, to := start+int(off), start+int(off)+int(length)
		if to > len(b) || from > to {
			return "", false
		}
		u := make([]uint16, (to-from)/2)
		for i := range u {
			u[i] = le.Uint16(b[from+i*2:])
		}
		return string(utf16.Decode(u)), true
	}
	sub, okSub := name(le.Uint16(b[8:]), le.Uint16(b[10:]))
	shown, okShown := name(le.Uint16(b[12:]), le.Uint16(b[14:]))
	if !okSub || !okShown {
		return nil, bad
	}
	facts.Volume = facts.Kind == linkKindJunction && hasPrefixFold(sub, `\??\Volume{`)
	facts.Target = shown
	if facts.Target == "" {
		switch {
		case hasPrefixFold(sub, `\??\UNC\`):
			facts.Target = `\\` + sub[len(`\??\UNC\`):]
		default:
			facts.Target = strings.TrimPrefix(sub, `\??\`)
		}
	}
	return facts, nil
}

// protectedLink judges a link by the place where it stands, never by where it
// leads: a link into the Windows folder is removable, a link that is itself a
// protected folder or stands on the way to one is not.
func (protection *wipeProtection) protectedLink(spelled, canon string) string {
	protection.load()
	for _, pp := range protection.paths {
		for _, place := range []string{pp.abs, pp.resolved.Final} {
			if place != "" && (canonicalWithin(place, spelled) || canonicalWithin(place, canon)) {
				return "target is or contains " + pp.label + " (" + place + ")"
			}
		}
	}
	return ""
}

// removeDeletedLink removes the one name, clearing a read-only flag first.
func removeDeletedLink(path string) error {
	p, err := windows.UTF16PtrFromString(longPathForAPI(path))
	if err != nil {
		return err
	}
	attrs, err := windows.GetFileAttributes(p)
	if err != nil {
		return &os.PathError{Op: "remove", Path: path, Err: err}
	}
	if attrs&windows.FILE_ATTRIBUTE_READONLY != 0 {
		// SetFileAttributes acts on the link itself.
		if err := windows.SetFileAttributes(p, attrs&^windows.FILE_ATTRIBUTE_READONLY); err != nil {
			return &os.PathError{Op: "remove", Path: path, Err: err}
		}
	}
	if err := removeLinkOnly(path); err != nil {
		_ = windows.SetFileAttributes(p, attrs)
		return &os.PathError{Op: "remove", Path: path, Err: err}
	}
	return nil
}

// sameDeletedLink says whether the name holds the link the entry removed.
func sameDeletedLink(e *undoEntryState) bool {
	was, err := parseReparseData(e.Mark)
	if err != nil || was == nil {
		return false
	}
	now, err := readLinkFacts(e.Src)
	return err == nil && now != nil && now.Kind == was.Kind && bytes.EqualFold([]byte(now.Target), []byte(was.Target))
}

// checkDeletedLinkUndo is the answer of a preview, and the first step of undo.
func checkDeletedLinkUndo(e *undoEntryState) (string, string) {
	if _, err := os.Lstat(e.Src); errors.Is(err, os.ErrNotExist) {
		return "", ""
	} else if err != nil {
		return "failed", err.Error()
	}
	if sameDeletedLink(e) {
		return "restored", ""
	}
	return "conflict", "something already exists at the original path (kept untouched)"
}

// undoDeleteLinkEntry makes the removed link again: same kind, same target.
func undoDeleteLinkEntry(e *undoEntryState) (string, string) {
	if status, reason := checkDeletedLinkUndo(e); status != "" {
		return status, reason
	}
	was, err := parseReparseData(e.Mark)
	if err != nil || was == nil {
		return "lost", "the journal no longer holds the link"
	}
	if err := os.MkdirAll(filepath.Dir(e.Src), 0o755); err != nil {
		return "failed", err.Error()
	}
	if was.Kind == linkKindJunction {
		err = createReparseFolder(e.Src, was.Data)
	} else {
		err = createSymlink(e.Src, was.Target, e.IsDir)
	}
	if err != nil {
		return "failed", err.Error()
	}
	if e.Attrs&windows.FILE_ATTRIBUTE_READONLY != 0 {
		if p, perr := windows.UTF16PtrFromString(longPathForAPI(e.Src)); perr == nil {
			_ = windows.SetFileAttributes(p, e.Attrs&^windows.FILE_ATTRIBUTE_REPARSE_POINT)
		}
	}
	return "restored", ""
}

// linkCanonicalPath is the path of the link itself: its folder resolved, its
// own name kept, so a link and its target are never taken for one item.
func linkCanonicalPath(path string) string {
	dir := filepath.Dir(path)
	if res, _, err := fsx.ResolveIdentity(dir); err == nil {
		dir = res.Final
	}
	return filepath.Clean(filepath.Join(dir, filepath.Base(path)))
}

// deleteLinkItem makes the delete item of a link, or says why it stays.
func deleteLinkItem(protection *wipeProtection, path, parentProtected string) (expandedUndoItem, error) {
	var none expandedUndoItem
	refuse := func(format string, args ...interface{}) error {
		return &jsonRefusalError{code: 12, reason: reasonProtectedTarget, err: fmt.Errorf(format, args...)}
	}
	if r := wipeRootBySpelling(path); r != "" {
		return none, protectedTargetError(path, r)
	}
	facts, err := readLinkFacts(path)
	if err != nil {
		return none, preRunError(err)
	}
	if facts == nil {
		return none, refuse("refusing reparse point %q (not a junction or symbolic link)", path)
	}
	if facts.Volume {
		return none, refuse("refusing volume mount point %q", path)
	}
	if parentProtected != "" {
		return none, protectedTargetError(path, parentProtected)
	}
	if r := protection.protectedLink(path, linkCanonicalPath(path)); r != "" {
		return none, protectedTargetError(path, r)
	}
	vol, _ := volumeRootForUndoPath(filepath.Dir(path))
	return expandedUndoItem{Path: path, FileCount: 1, IsDir: facts.IsDir, VolumeRoot: vol, Link: facts}, nil
}

// deleteLinkReport is what the answer says of each link.
func deleteLinkReport(links []expandedUndoItem) []map[string]string {
	out := make([]map[string]string, 0, len(links))
	for _, it := range links {
		out = append(out, map[string]string{"path": it.Path, "kind": it.Link.Kind, "target": it.Link.Target})
	}
	return out
}

// removeLinkItems removes the links of a delete run. With a journal each one is
// written before it goes, with seq 1..len(links).
func removeLinkItems(j *undoJournalWriter, links []expandedUndoItem) (removed []expandedUndoItem, failed []error) {
	for i, it := range links {
		if runStopRequested() {
			break
		}
		line := undoJournalLine{
			Seq: i + 1, Op: undoOpDeleteLink, Phase: undoPhaseIntent, Src: it.Path, Dst: it.Link.Target,
			IsDir: it.IsDir, FileCount: 1, LinkKind: it.Link.Kind, Mark: it.Link.Data, Attrs: it.Link.Attrs,
		}
		if j != nil {
			if err := j.recordEntry(line); err != nil {
				runItem("failed", it.Path, err.Error())
				return removed, append(failed, fmt.Errorf("cannot write undo journal: %w", err))
			}
		}
		err := removeDeletedLink(it.Path)
		line.Phase = undoPhaseDone
		if err != nil {
			line.Phase = undoPhaseAborted
		}
		if j != nil {
			if werr := j.recordEntry(line); werr != nil && err == nil {
				failed = append(failed, fmt.Errorf("the link was removed, but the undo journal cannot be written: %w", werr))
			}
		}
		if err != nil {
			runItem("failed", it.Path, err.Error())
			failed = append(failed, err)
			continue
		}
		removed = append(removed, it)
		recordReceiptDeleted("deleted", it.Path, 0)
		fmt.Printf("Removed link (target untouched): %s (%s)\n", it.Path, it.Link.describe())
	}
	return removed, failed
}
