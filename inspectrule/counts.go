// Package inspectrule holds the rules "filedo list" and "filedo sizes" answer by:
// what counts, what matches and in which order it is shown. A walk and an index
// must give the same answer, so each rule exists here once. The package makes no
// Windows call and writes nothing to the console.
package inspectrule

// File attribute bits and reparse tags (winnt.h) the rules read.
const (
	attrDirectory    = 0x10
	attrReparsePoint = 0x400

	tagDedup     = 0x80000013
	tagWOF       = 0x80000017
	tagOneDrive  = 0x80000021
	tagCloudMask = 0xFFFF0FFF
	tagCloud     = 0x9000001A

	tagContainer  = 0x80000018 // IO_REPARSE_TAG_WCI
	tagContainer1 = 0x90001018 // IO_REPARSE_TAG_WCI_1
)

// Kind is what an entry is to a listing or a size summary.
type Kind int

const (
	// Skipped is a link or a reparse point with an unknown tag: neither
	// counted nor walked into.
	Skipped Kind = iota
	// Folder is walked into.
	Folder
	// File is counted.
	File
	// Other is neither: not a regular file.
	Other
)

// DataReparseTag reports whether a reparse tag marks storage of the file's own
// data rather than a link to somewhere else.
func DataReparseTag(tag uint32) bool {
	switch {
	case tag&tagCloudMask == tagCloud:
		return true
	case tag == tagDedup, tag == tagWOF, tag == tagOneDrive:
		return true
	}
	return false
}

// ContainerLayerTag reports whether a reparse tag marks an item of a container's
// base layer (Windows Sandbox). Only the folder that lists such an item calls it a
// reparse point; the item itself is a plain file or folder and counts as one.
// Nothing may open it to find that out: Windows keeps a kernel handle for every
// item of a layer that was opened (FILEDO-1187).
func ContainerLayerTag(tag uint32) bool {
	return tag == tagContainer || tag == tagContainer1
}

// Classify states what counts on a file's attributes and reparse tag; the tag is
// read only when the attributes mark a reparse point. A reparse point with a
// data-storage tag (cloud placeholder, OneDrive, deduplicated or WOF file)
// counts as Folder or File like its plain counterpart; links and unknown tags
// are skipped.
func Classify(attributes, reparseTag uint32) Kind {
	reparse := attributes&attrReparsePoint != 0
	switch {
	case reparse && !DataReparseTag(reparseTag):
		return Skipped
	case attributes&attrDirectory != 0:
		return Folder
	}
	return File
}
