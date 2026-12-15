// Package backupzip is the archive half of `filedo backup` and `filedo restore`
// (SP-0198): the walk that lists what a backup carries, the density probe that
// picks the zip level, the packer that writes the zip through a partial name,
// and the screening and unpacking of a zip on restore. It knows nothing of the
// command line, the credential or the container: cmd/filedo wires those.
//
// The zip is the universal one - deflate or store, UTF-8 names, the
// modification time, zip64 when a size needs it - because a plain backup must
// open in any zip tool on any machine (SP-0198 D8). ACLs, alternate streams and
// links are not carried.
package backupzip

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Entry is one file or folder of the tree being backed up.
type Entry struct {
	// Rel is the path below the source root, separated by '/', as the zip
	// stores it. A folder's Rel carries no trailing slash.
	Rel     string
	Path    string // the absolute path on disk
	Dir     bool
	Size    int64
	ModTime time.Time
}

// WalkOptions tunes Walk.
type WalkOptions struct {
	// IsLink reports whether a path is a link-like reparse point (a junction,
	// a symbolic link, a mount point). The caller supplies the platform's own
	// classification, so there is one test of it in the program, not two; a
	// data reparse point (a cloud or deduplicated file) is not a link.
	IsLink func(path string) bool
	// SkipLinks lets the walk step over a link and list it instead of
	// refusing the whole backup (SP-0198 D7, the `skip-links` word).
	SkipLinks bool
	// SkipSystem drops the system files Windows keeps at a volume root
	// (SystemFiles) - set for a volume or share root only (D6).
	SkipSystem bool
	// Stop is asked between entries; true ends the walk with ErrStopped.
	Stop func() bool
	// Workers bounds parallel directory inspection (> 1 enables concurrent walk).
	Workers int
}

// Walked is what the walk found.
type Walked struct {
	Entries       []Entry // folders and files, parents before children
	Files         int64
	Bytes         int64
	SkippedLinks  []string // Rel of each link stepped over
	SkippedSystem []string // Rel of each system file stepped over
}

// SystemFiles are the names skipped at the top of a volume or share root: the
// paging, hibernation and swap files and the volume's own system folder. They
// cannot be read while Windows runs, and none of them is user data (D6).
var SystemFiles = []string{"pagefile.sys", "hiberfil.sys", "swapfile.sys", "System Volume Information"}

// ErrStopped is a stop requested while the archive work ran.
var ErrStopped = errors.New("backupzip: stopped by request")

// LinkError is a link inside the source, which a backup refuses rather than
// follows: following one can walk in a circle or out of the tree the user
// named, and silently skipping one would pack a tree that is not the one on
// disk.
type LinkError struct{ Path string }

func (e *LinkError) Error() string {
	return fmt.Sprintf("%s is a junction or a symbolic link; a backup does not follow links - pass skip-links to leave it out (it is listed), or back up the folder it points to", e.Path)
}

// Walk lists root's tree. root must be an existing folder; the caller has
// already screened it (a file, a link and a refused root never reach here).
func Walk(root string, o WalkOptions) (Walked, error) {
	isSystem := func(name string) bool {
		for _, s := range SystemFiles {
			if strings.EqualFold(s, name) {
				return true
			}
		}
		return false
	}

	if o.Workers <= 1 {
		var w Walked
		var walk func(dir, rel string) error
		walk = func(dir, rel string) error {
			des, err := os.ReadDir(dir)
			if err != nil {
				return err
			}
			sort.Slice(des, func(i, j int) bool { return des[i].Name() < des[j].Name() })
			for _, de := range des {
				if o.Stop != nil && o.Stop() {
					return ErrStopped
				}
				full := filepath.Join(dir, de.Name())
				r := de.Name()
				if rel != "" {
					r = rel + "/" + de.Name()
				}
				if rel == "" && o.SkipSystem && isSystem(de.Name()) {
					w.SkippedSystem = append(w.SkippedSystem, r)
					continue
				}
				fi, err := os.Lstat(full)
				if err != nil {
					return err
				}
				link := fi.Mode()&fs.ModeSymlink != 0 || (o.IsLink != nil && o.IsLink(full))
				if link {
					if !o.SkipLinks {
						return &LinkError{Path: full}
					}
					w.SkippedLinks = append(w.SkippedLinks, r)
					continue
				}
				if fi.IsDir() {
					w.Entries = append(w.Entries, Entry{Rel: r, Path: full, Dir: true, ModTime: fi.ModTime()})
					if err := walk(full, r); err != nil {
						return err
					}
					continue
				}
				// A regular file, or a data reparse point Go reports as irregular
				// (a cloud or deduplicated file): both are read as files. Anything
				// else - a device, a pipe - is refused by name.
				if !fi.Mode().IsRegular() && fi.Mode()&fs.ModeIrregular == 0 {
					return fmt.Errorf("%s is neither an ordinary file nor a folder, and a backup refuses it", full)
				}
				w.Entries = append(w.Entries, Entry{Rel: r, Path: full, Size: fi.Size(), ModTime: fi.ModTime()})
				w.Files++
				w.Bytes += fi.Size()
			}
			return nil
		}
		if err := walk(root, ""); err != nil {
			return Walked{}, err
		}
		return w, nil
	}

	type dirRec struct {
		entries       []Entry
		skippedLinks  []string
		skippedSystem []string
	}
	type task struct {
		dir string
		rel string
	}

	var (
		mu       sync.Mutex
		stack    = []task{{dir: root, rel: ""}}
		active   int
		firstErr error
		aborted  bool
		byRel    = make(map[string]*dirRec)
	)
	cond := sync.NewCond(&mu)

	var wg sync.WaitGroup
	wg.Add(o.Workers)
	for i := 0; i < o.Workers; i++ {
		go func() {
			defer wg.Done()
			for {
				mu.Lock()
				for len(stack) == 0 && active > 0 && !aborted {
					if o.Stop != nil && o.Stop() {
						aborted = true
						if firstErr == nil {
							firstErr = ErrStopped
						}
						cond.Broadcast()
						break
					}
					cond.Wait()
				}
				if aborted || (len(stack) == 0 && active == 0) {
					mu.Unlock()
					return
				}
				if o.Stop != nil && o.Stop() {
					aborted = true
					if firstErr == nil {
						firstErr = ErrStopped
					}
					cond.Broadcast()
					mu.Unlock()
					return
				}
				t := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				active++
				mu.Unlock()

				rec := &dirRec{}
				var subs []task
				var err error

				des, rerr := os.ReadDir(t.dir)
				if rerr != nil {
					err = rerr
				} else {
					sort.Slice(des, func(i, j int) bool { return des[i].Name() < des[j].Name() })
					for _, de := range des {
						if o.Stop != nil && o.Stop() {
							err = ErrStopped
							break
						}
						full := filepath.Join(t.dir, de.Name())
						r := de.Name()
						if t.rel != "" {
							r = t.rel + "/" + de.Name()
						}
						if t.rel == "" && o.SkipSystem && isSystem(de.Name()) {
							rec.skippedSystem = append(rec.skippedSystem, r)
							continue
						}
						fi, lerr := os.Lstat(full)
						if lerr != nil {
							err = lerr
							break
						}
						link := fi.Mode()&fs.ModeSymlink != 0 || (o.IsLink != nil && o.IsLink(full))
						if link {
							if !o.SkipLinks {
								err = &LinkError{Path: full}
								break
							}
							rec.skippedLinks = append(rec.skippedLinks, r)
							continue
						}
						if fi.IsDir() {
							rec.entries = append(rec.entries, Entry{Rel: r, Path: full, Dir: true, ModTime: fi.ModTime()})
							subs = append(subs, task{dir: full, rel: r})
							continue
						}
						if !fi.Mode().IsRegular() && fi.Mode()&fs.ModeIrregular == 0 {
							err = fmt.Errorf("%s is neither an ordinary file nor a folder, and a backup refuses it", full)
							break
						}
						rec.entries = append(rec.entries, Entry{Rel: r, Path: full, Size: fi.Size(), ModTime: fi.ModTime()})
					}
				}

				mu.Lock()
				active--
				if err != nil {
					if firstErr == nil {
						firstErr = err
					}
					aborted = true
					stack = nil
				} else if !aborted {
					byRel[t.rel] = rec
					for j := len(subs) - 1; j >= 0; j-- {
						stack = append(stack, subs[j])
					}
				}
				cond.Broadcast()
				mu.Unlock()
			}
		}()
	}
	wg.Wait()

	if firstErr != nil {
		return Walked{}, firstErr
	}
	if o.Stop != nil && o.Stop() {
		return Walked{}, ErrStopped
	}

	var w Walked
	var collect func(rel string)
	collect = func(rel string) {
		rec := byRel[rel]
		if rec == nil {
			return
		}
		w.SkippedSystem = append(w.SkippedSystem, rec.skippedSystem...)
		w.SkippedLinks = append(w.SkippedLinks, rec.skippedLinks...)
		for _, e := range rec.entries {
			w.Entries = append(w.Entries, e)
			if e.Dir {
				collect(e.Rel)
			} else {
				w.Files++
				w.Bytes += e.Size
			}
		}
	}
	collect("")
	return w, nil
}
