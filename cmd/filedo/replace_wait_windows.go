//go:build windows

package main

import (
	"time"

	"filedo/fileholders"
	"filedo/fsx"
)

// A replacing rename that Windows held says so in the `--json` answer, so a slow
// call explains itself (FILEDO-1372). fsx bounds the wait; this file names who
// held the file and records the time as `data.replaceWait`.

const (
	// replaceHolderGrace is how long the answer waits for the holder's name
	// after the rename has ended.
	replaceHolderGrace = 500 * time.Millisecond
	maxReplaceWaits    = 20

	replaceWaitHeldReason    = "another program had the file open"
	replaceWaitUnknownReason = "Windows held the replacement and named no holder (often a scanner or an indexer)"
)

type replaceWaitFile struct {
	Path     string       `json:"path"`
	WaitedMs int64        `json:"waitedMs"`
	Replaced bool         `json:"replaced"`
	Reason   string       `json:"reason"`
	Holders  []waitHolder `json:"holders,omitempty"`
}

type replaceWaitSummary struct {
	Count    int               `json:"count"`
	WaitedMs int64             `json:"waitedMs"`
	Files    []replaceWaitFile `json:"files"`
}

// replaceHoldersFn asks who has a held file open, without waiting on the holder.
var replaceHoldersFn = waitFindOpenHolders

func init() { fsx.ReplaceWaitObserver = observeReplaceWait }

func waitFindOpenHolders(path string) []waitHolder {
	var out []waitHolder
	for _, h := range fileholders.FindOpen(fsx.LongPath(path)) {
		out = append(out, waitHolder{PID: h.PID, Name: h.Name, Service: h.Service})
	}
	return out
}

// observeReplaceWait is called while the rename is still held, so the holder is
// asked for now: it may be gone by the time the rename ends.
func observeReplaceWait(src, dst string) func(time.Duration, error) {
	found := make(chan []waitHolder, 1)
	find := replaceHoldersFn
	go func() {
		holders := find(dst)
		if len(holders) == 0 {
			holders = find(src)
		}
		found <- holders
	}()
	return func(waited time.Duration, err error) {
		var holders []waitHolder
		select {
		case holders = <-found:
		case <-time.After(replaceHolderGrace):
		}
		runRecordReplaceWait(dst, holders, waited, err == nil)
	}
}

func runRecordReplaceWait(path string, holders []waitHolder, waited time.Duration, replaced bool) {
	file := replaceWaitFile{
		Path:     redactCredentialText(path),
		WaitedMs: waited.Milliseconds(),
		Replaced: replaced,
		Reason:   replaceWaitUnknownReason,
		Holders:  holders,
	}
	if len(holders) > 0 {
		file.Reason = replaceWaitHeldReason
	}
	currentRun.mu.Lock()
	defer currentRun.mu.Unlock()
	if currentRun.line != nil {
		currentRun.line.lockStats.addReplaceWait(file)
		return
	}
	currentRun.lockStats.addReplaceWait(file)
}

func (s *lockRetryStats) addReplaceWait(file replaceWaitFile) {
	s.replaceWaitCount++
	s.replaceWaitedMs += file.WaitedMs
	if len(s.replaceWaits) < maxReplaceWaits {
		s.replaceWaits = append(s.replaceWaits, file)
	}
}
