package main

import (
	"path/filepath"

	"filedo/fsx"
)

// The per-file entries of the `progress` events outside the parallel copy
// engine (FILEDO-1640, CLI-EVENT-STREAM rule 20): the plain copy, move and the
// policy copy (FILEDO-1616). They go through the collector of FILEDO-1639.

// openJob opens the `progress` stream of a plain copy at its first use; nil
// without an events file. Its first call comes from the walking goroutine,
// before the copy of a file starts.
func (p *CopyProgress) openJob() *copyJobProgress {
	if !p.host.enableJobEvents() {
		return nil
	}
	if p.job == nil {
		var count []string
		if p.jobSource != "" {
			count = []string{p.jobSource}
		}
		p.job = openCopyJob(p.jobVerb, count...)
	}
	return p.job
}

// files is the per-file list of the run's stream; nil without an events file.
func (r *plainCopyRun) files() *progressFiles {
	if job := r.progress.openJob(); job != nil {
		return &job.job.files
	}
	return nil
}

// fileName is the name a `progress` event gives a source: its path below the
// source root, or the file name of a source that is one file.
func (r *plainCopyRun) fileName(path string) string {
	if r.sourceRoot != "" {
		if rel, err := fsx.Rel(r.sourceRoot, path); err == nil {
			return rel
		}
	}
	return filepath.Base(path)
}

// listUncopied lists a source that ended before its copy started.
func (r *plainCopyRun) listUncopied(path string, size int64, state string) {
	if files := r.files(); files != nil {
		files.uncopied(r.fileName(path), size, state)
		r.progress.stepJob(false)
	}
}

// listCopy lists a file as being copied. onBytes counts its bytes and lets the
// stream write its event while a long file is under way; both results are nil
// without an events file.
func (r *plainCopyRun) listCopy(path string, size int64) (*fileProgress, func(int64)) {
	files := r.files()
	if files == nil {
		return nil, nil
	}
	f := files.start(r.fileName(path), size)
	return f, func(n int64) {
		f.advance(n)
		r.progress.stepJob(false)
	}
}

// leftFile is a source a policy copy takes out of the run.
type leftFile struct {
	path string
	size int64
}

// openPolicyJob opens the `progress` stream of a policy copy and lists the
// files its policy leaves where they are. The names are below root. Both results
// do nothing without an events file.
func openPolicyJob(verb, root string, left []leftFile) (*copyJobProgress, moveList) {
	job := openCopyJob(verb)
	if job == nil {
		return nil, moveList{}
	}
	listed := moveList{jp: job.job, roots: []string{root}}
	for _, f := range left {
		listed.ended(f.path, "skipped", f.size)
	}
	return job, listed
}

// moveList lists the files of one move or policy copy. roots are the folders it
// expanded into single files; their files are named below them, every other
// item by its own name.
type moveList struct {
	jp    *jobProgress
	roots []string
}

func (m moveList) name(path string) string {
	for _, root := range m.roots {
		if rel, err := fsx.Rel(root, path); err == nil && rel != "." && filepath.IsLocal(rel) {
			return rel
		}
	}
	return filepath.Base(path)
}

// start lists an item as being moved; nil without an events file.
func (m moveList) start(path string, size int64) *fileProgress {
	if m.jp == nil {
		return nil
	}
	return m.jp.files.start(m.name(path), size)
}

// ended lists an item that had no byte steps: a rename, or one left where it was.
func (m moveList) ended(path, state string, size int64) {
	m.start(path, size).end(state, size)
}

// onBytes counts the bytes of one file and lets the stream write its event
// while a long file is under way. The run's own counts do not change until the
// file is moved.
func (m moveList) onBytes(f *fileProgress) func(int64) {
	if f == nil {
		return nil
	}
	return func(n int64) {
		f.advance(n)
		m.jp.Advance(0, 0)
	}
}

// skipped lists the planned items the conflict policy took out of the run.
func (m moveList) skipped(all, run []plannedMoveItem) {
	if m.jp == nil || len(all) == len(run) {
		return
	}
	stays := make(map[string]bool, len(run))
	for _, pl := range run {
		stays[pl.src.Path] = true
	}
	for _, pl := range all {
		if !stays[pl.src.Path] {
			m.ended(pl.src.Path, "skipped", pl.src.Size)
		}
	}
	m.jp.Done()
}

// endMoved gives a listed file its ending and takes it out of the wave's list,
// so it cannot get a second one.
func endMoved(list []*fileProgress, i int, state string) {
	if f := list[i]; f != nil {
		f.end(state, f.total)
		list[i] = nil
	}
}
