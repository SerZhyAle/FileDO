package main

import (
	"strings"
	"sync"
	"time"
)

// heldNotices gathers the "this folder changed" messages for Explorer while a
// group of files is put back. One message takes the shell 1-2 ms, the more the
// fuller the Recycle Bin is, and each file named two folders; now every folder
// is named once, at the end of the group. main holds for a whole command: a
// long one tells what has gathered every heldNoticesEvery.
var heldNotices folderNotices

const heldNoticesEvery = time.Second

type folderNotices struct {
	mu      sync.Mutex
	holders int
	folders map[string]string // lower case -> as spelled
	told    time.Time         // when the folders were last sent, or the first was kept
}

// hold starts gathering and returns the function that sends what was gathered.
// Holds may overlap: the last one to end sends.
func (n *folderNotices) hold() (send func()) {
	n.mu.Lock()
	n.holders++
	n.mu.Unlock()
	return func() {
		n.mu.Lock()
		n.holders--
		var folders map[string]string
		if n.holders == 0 {
			folders, n.folders = n.folders, nil
		}
		n.mu.Unlock()
		for _, dir := range folders {
			notifyFolderChanged(dir)
		}
		n.mu.Lock()
		n.told = time.Time{}
		n.mu.Unlock()
	}
}

// keep takes the message for later; false when nobody gathers.
func (n *folderNotices) keep(dir string) bool {
	due := n.gather(dir, time.Now())
	for _, d := range due.folders {
		notifyFolderChanged(d)
	}
	return due.kept
}

type gathered struct {
	kept    bool
	folders map[string]string // to be sent now
}

func (n *folderNotices) gather(dir string, now time.Time) (g gathered) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.holders == 0 {
		return g
	}
	g.kept = true
	if n.folders == nil {
		n.folders = map[string]string{}
	}
	n.folders[strings.ToLower(dir)] = dir
	if n.told.IsZero() {
		n.told = now
	}
	if now.Sub(n.told) >= heldNoticesEvery {
		g.folders, n.folders, n.told = n.folders, nil, now
	}
	return g
}
