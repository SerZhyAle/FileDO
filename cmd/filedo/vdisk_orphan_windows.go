package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"filedo/statedir"

	"golang.org/x/sys/windows"
)

// The block server outlives the command that mounts, and until that command
// has recorded the mount nothing else knows of the server. A command killed
// before that would leave the server running for good, unseen by `vd status`
// and out of reach of `vd unmount`. So the server holds its starter's process
// handle: when the starter is gone and the mount is not recorded, it stops the
// administrator step and ends - or, when the disk came up all the same, it
// records the mount itself.

const (
	// vdServeStarterWord tells `vd _serve` who started it: the inherited
	// process handle, the process id and "e" when that process is elevated,
	// which means the administrator step ran inside it and is gone with it.
	vdServeStarterWord = "starter="
	// vdOrphanGrace is how long the administrator step gets to answer the cancel:
	// longer than its longest wait for a disk and a volume.
	vdOrphanGrace = 3 * time.Minute
	// vdStepStart is how long a step may leave its request unread: it reads and
	// removes the request first, so an old one means that no step started, or
	// that Windows still asks for consent. Without the request it does nothing.
	vdStepStart = 5 * time.Second
	// vdStepRunning ends the name of the file that stands while an administrator step runs.
	vdStepRunning = ".running"
)

// vdStarterHandle makes the handle and the word that hand this process to the
// server it is about to start.
func vdStarterHandle() (windows.Handle, string, error) {
	self := windows.CurrentProcess()
	var h windows.Handle
	if err := windows.DuplicateHandle(self, self, self, &h, windows.SYNCHRONIZE, true, 0); err != nil {
		return 0, "", err
	}
	word := fmt.Sprintf("%s%d:%d", vdServeStarterWord, uint64(h), os.Getpid())
	if windows.GetCurrentProcessToken().IsElevated() {
		word += ":e"
	}
	return h, word, nil
}

// vdStarterWatch follows the starter until the mount is recorded.
type vdStarterWatch struct {
	handle   windows.Handle
	pid      int
	elevated bool
	dir      string
	goneAt   time.Time
	unread   bool                 // no administrator step ever read the request
	recorded func() bool          // the mount is in the mount state
	record   func(vdResult) error // puts it there
	logf     func(string, ...interface{})
}

func vdParseStarter(word string) (*vdStarterWatch, error) {
	parts := strings.Split(strings.TrimPrefix(word, vdServeStarterWord), ":")
	if len(parts) < 2 {
		return nil, vdUsagef("_serve: %s does not name a process", word)
	}
	h, herr := strconv.ParseUint(parts[0], 10, 64)
	pid, perr := strconv.Atoi(parts[1])
	dir, derr := statedir.Dir()
	if herr != nil || perr != nil || derr != nil || pid <= 0 {
		return nil, vdUsagef("_serve: %s does not name a process", word)
	}
	return &vdStarterWatch{handle: windows.Handle(h), pid: pid, dir: dir, elevated: len(parts) > 2 && parts[2] == "e"}, nil
}

// files lists the starter's files of one kind (vdRunElevated).
func (w *vdStarterWatch) files(ext string) []string {
	entries, _ := os.ReadDir(w.dir)
	var found []string
	for _, e := range entries {
		if n := e.Name(); strings.HasPrefix(n, fmt.Sprintf("vd-%d-", w.pid)) && strings.HasSuffix(n, ext) {
			found = append(found, filepath.Join(w.dir, n))
		}
	}
	return found
}

// check is one look. done ends the watch, giveUp ends the server.
func (w *vdStarterWatch) check(sessionActive bool) (done, giveUp bool) {
	if w.goneAt.IsZero() {
		if ev, _ := windows.WaitForSingleObject(w.handle, 0); ev == uint32(windows.WAIT_TIMEOUT) {
			return false, false
		}
		windows.CloseHandle(w.handle)
		if w.recorded() {
			return true, false
		}
		w.goneAt = time.Now()
		w.logf("the command that was mounting (pid %d) ended before the mount was recorded", w.pid)
		for _, step := range w.files(vdStepRunning) {
			os.WriteFile(strings.TrimSuffix(step, vdStepRunning)+".result.json.cancel", []byte("cancel"), 0o600)
		}
	}
	late := time.Since(w.goneAt) > vdOrphanGrace
	for _, p := range w.files(".result.json") {
		b, err := os.ReadFile(p)
		var res vdResult
		if err != nil || json.Unmarshal(b, &res) != nil {
			return late, late // still being written
		}
		if !res.OK || res.Session == "" || !sessionActive {
			w.clean(true)
			return true, true
		}
		if err := w.record(res); err != nil {
			w.logf("the mount at %s could not be recorded: %v", res.MountPath, err)
			return late, late
		}
		w.logf("the disk was up already; recorded the mount at %s", res.MountPath)
		w.clean(true)
		return true, false
	}
	unread := len(w.files(".request.json")) > 0 && time.Since(w.goneAt) > vdStepStart
	if w.elevated || late || unread || len(w.files(vdStepRunning)) == 0 {
		w.unread = unread
		w.clean(false)
		return true, true
	}
	return false, false
}

// clean removes the starter's files. Without an answer the cancel stays: the
// administrator step may still be on its way to read it.
func (w *vdStarterWatch) clean(answered bool) {
	exts := []string{".request.json", ".result.json", vdStepRunning}
	if answered || w.elevated || w.unread {
		exts = append(exts, ".result.json.cancel")
	}
	for _, ext := range exts {
		for _, p := range w.files(ext) {
			os.Remove(p)
		}
	}
}
