// Package sizehist keeps the folder sizes of earlier looks at a folder, drive
// or share and says what changed between two of them (FILEDO-0954).
//
// A look holds folder paths down to its depth and their sizes. File names are
// never kept: what could not be read is remembered as the folder around it and
// a hash of its path, which is enough to tell whether two looks saw the same
// part of the tree.
package sizehist

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"filedo/statedir"
)

const (
	// Depth is how many folder levels a look keeps unless more are asked for.
	Depth = 3
	// KeepLast is how many of the newest looks are kept; beside them the newest
	// look of every month stays.
	KeepLast = 10

	version = 1
	suffix  = ".json.gz"
)

// Folder is one folder of a look. Path is relative to the root, with "/".
type Folder struct {
	Path       string `json:"p"`
	Size       int64  `json:"s"`
	Incomplete bool   `json:"i,omitempty"`
}

// Blind is one thing a look could not read: the kept folder around it and a
// hash of its own path.
type Blind struct {
	At   string `json:"a"`
	Hash uint64 `json:"h"`
}

// Look is the sizes of one root at one time.
type Look struct {
	Version   int       `json:"version"`
	Root      string    `json:"root"`
	TakenAt   time.Time `json:"takenAt"`
	Depth     int       `json:"depth"`
	Total     int64     `json:"total"`
	RootFiles int64     `json:"rootFiles"`
	Folders   []Folder  `json:"folders"`
	Blind     []Blind   `json:"blind,omitempty"`
}

func pathHash(rel string) uint64 {
	h := fnv.New64a()
	_, _ = io.WriteString(h, strings.ToLower(rel))
	return h.Sum64()
}

func parentOf(rel string) string {
	if i := strings.LastIndexByte(rel, '/'); i >= 0 {
		return rel[:i]
	}
	return ""
}

func depthOf(rel string) int {
	if rel == "" {
		return 0
	}
	return strings.Count(rel, "/") + 1
}

// NewBlind describes the unreadable rel ("" is the root) for a look of depth.
func NewBlind(rel string, depth int) Blind {
	at := strings.ToLower(parentOf(rel))
	for depthOf(at) > depth {
		at = parentOf(at)
	}
	return Blind{At: at, Hash: pathHash(rel)}
}

// Dir is where the looks of one root on one volume live. A different volume
// under the same letter or name has looks of its own.
func Dir(stateRoot, root, volume string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(filepath.Clean(root)) + "\x00" + volume))
	return filepath.Join(stateRoot, "sizes", hex.EncodeToString(sum[:12]))
}

// names returns the kept look files of dir, oldest first, with their times.
func names(dir string) ([]string, []time.Time, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	var files []string
	var times []time.Time
	for _, e := range entries { // ReadDir sorts by name, and the names are fixed-width times
		stem, ok := strings.CutSuffix(e.Name(), suffix)
		if !ok {
			continue
		}
		n, perr := strconv.ParseInt(stem, 10, 64)
		if perr != nil {
			continue
		}
		files = append(files, e.Name())
		times = append(times, time.Unix(0, n))
	}
	return files, times, nil
}

func read(path string) (*Look, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	z, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	defer z.Close()
	var l Look
	if err := json.NewDecoder(z).Decode(&l); err != nil {
		return nil, err
	}
	if l.Version != version {
		return nil, fmt.Errorf("look version %d is not known", l.Version)
	}
	return &l, nil
}

// Latest is the newest look of dir that can be read, or nil when there is none.
func Latest(dir string) (*Look, error) {
	return LatestBefore(dir, time.Time{})
}

// LatestBefore is Latest among the looks taken before the given moment; the
// zero time sets no limit.
func LatestBefore(dir string, before time.Time) (*Look, error) {
	files, times, err := names(dir)
	if err != nil {
		return nil, err
	}
	for i := len(files) - 1; i >= 0; i-- {
		if !before.IsZero() && !times[i].Before(before) {
			continue
		}
		if l, rerr := read(filepath.Join(dir, files[i])); rerr == nil {
			return l, nil
		}
	}
	return nil, nil
}

// Save keeps l in dir and drops the looks that are no longer kept.
func Save(dir string, l *Look) error {
	l.Version = version
	var buf bytes.Buffer
	z := gzip.NewWriter(&buf)
	if err := json.NewEncoder(z).Encode(l); err != nil {
		return err
	}
	if err := z.Close(); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	name := fmt.Sprintf("%020d%s", l.TakenAt.UnixNano(), suffix)
	if err := statedir.WriteFileAtomicUnsynced(filepath.Join(dir, name), buf.Bytes(), 0o600); err != nil {
		return err
	}
	return prune(dir)
}

// prune keeps the newest KeepLast looks and the newest of every month.
func prune(dir string) error {
	files, times, err := names(dir)
	if err != nil {
		return err
	}
	months := map[string]bool{}
	for i := len(files) - 1; i >= 0; i-- {
		month := times[i].Format("2006-01")
		newestOfMonth := !months[month]
		months[month] = true
		if newestOfMonth || i >= len(files)-KeepLast {
			continue
		}
		if rerr := os.Remove(filepath.Join(dir, files[i])); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
			return rerr
		}
	}
	return nil
}

// The kinds of a change. Unreadable means the two looks did not read the same
// part of the folder, so the difference in size says nothing.
const (
	Same       = "same"
	Grown      = "grown"
	Shrunk     = "shrunk"
	New        = "new"
	Removed    = "removed"
	Unreadable = "unreadable"
)

// Change is one folder between two looks.
type Change struct {
	Path       string
	Kind       string
	Before     int64
	Now        int64
	Incomplete bool // not all of it could be read now
	AtLeast    bool // one look read less: the difference is a lower bound
}

// Delta is the difference in bytes; it means nothing for Unreadable.
func (c Change) Delta() int64 { return c.Now - c.Before }

// Diff is what changed from an earlier look to a later one.
type Diff struct {
	Since     time.Time
	Depth     int // folders down to this level were compared
	Total     Change
	RootFiles Change            // files directly in the root
	Folders   map[string]Change // by lower-case path
}

// blindDelta is what one look could not read and the other could.
type blindDelta []Blind

func missingFrom(these, those []Blind) blindDelta {
	have := make(map[uint64]bool, len(those))
	for _, b := range those {
		have[b.Hash] = true
	}
	var out blindDelta
	for _, b := range these {
		if !have[b.Hash] {
			out = append(out, b)
		}
	}
	return out
}

// touches says whether any of d is inside the folder rel, is rel itself, or
// holds it.
func (d blindDelta) touches(rel string) bool {
	if len(d) == 0 {
		return false
	}
	if rel == "" {
		return true
	}
	low := strings.ToLower(rel)
	chain := map[uint64]bool{}
	for p := low; ; p = parentOf(p) {
		chain[pathHash(p)] = true
		if p == "" {
			break
		}
	}
	for _, b := range d {
		if chain[b.Hash] || b.At == low || strings.HasPrefix(b.At, low+"/") {
			return true
		}
	}
	return false
}

// Compare says what changed from prev to cur.
func Compare(prev, cur *Look) *Diff {
	lost := missingFrom(cur.Blind, prev.Blind)   // read before, not now
	gained := missingFrom(prev.Blind, cur.Blind) // read now, not before

	// judge never reports a shrink made by reading less, nor a growth made by
	// reading more.
	judge := func(c Change, isLost, isGained bool) Change {
		d := c.Delta()
		c.AtLeast = (isLost && d > 0) || (isGained && d < 0)
		switch {
		case (isLost && d <= 0 && c.Kind != New) || (isGained && d >= 0 && c.Kind != Removed):
			if isLost || d != 0 {
				c.Kind = Unreadable
			}
		case c.Kind == "" && d > 0:
			c.Kind = Grown
		case c.Kind == "" && d < 0:
			c.Kind = Shrunk
		}
		if c.Kind == "" {
			c.Kind = Same
		}
		return c
	}

	out := &Diff{Since: prev.TakenAt, Depth: min(prev.Depth, cur.Depth), Folders: map[string]Change{}}
	out.Total = judge(Change{Before: prev.Total, Now: cur.Total}, lost.touches(""), gained.touches(""))
	atRoot := func(d blindDelta) bool {
		for _, b := range d {
			if b.At == "" {
				return true
			}
		}
		return false
	}
	out.RootFiles = judge(Change{Before: prev.RootFiles, Now: cur.RootFiles}, atRoot(lost), atRoot(gained))

	before := make(map[string]Folder, len(prev.Folders))
	for _, f := range prev.Folders {
		if depthOf(f.Path) <= out.Depth {
			before[strings.ToLower(f.Path)] = f
		}
	}
	for _, f := range cur.Folders {
		if depthOf(f.Path) > out.Depth {
			continue
		}
		key := strings.ToLower(f.Path)
		c := Change{Path: f.Path, Now: f.Size, Incomplete: f.Incomplete}
		old, had := before[key]
		delete(before, key)
		if had {
			c.Before = old.Size
		} else {
			c.Kind = New
		}
		out.Folders[key] = judge(c, lost.touches(f.Path), gained.touches(f.Path))
	}
	for key, f := range before {
		c := Change{Path: f.Path, Before: f.Size, Kind: Removed}
		out.Folders[key] = judge(c, lost.touches(f.Path), gained.touches(f.Path))
	}
	return out
}

// RootFilesPath stands for the files directly in the root in Grew and Shrank.
const RootFilesPath = ""

// Grew is the folders that grew, the most first; new ones are among them.
func (d *Diff) Grew() []Change { return d.moved(1) }

// Shrank is the folders that shrank, the most first; removed ones are among
// them.
func (d *Diff) Shrank() []Change { return d.moved(-1) }

// moved lists the changes of one sign. A folder whose change is nearly all
// (nine tenths) the change of one folder inside it is left out, so the list
// names the folder where the bytes are, not every folder above it.
func (d *Diff) moved(sign int64) []Change {
	counts := func(c Change) bool {
		return c.Kind != Unreadable && c.Delta()*sign > 0
	}
	explained := map[string]bool{}
	for key, c := range d.Folders {
		if !counts(c) {
			continue
		}
		up := parentOf(key)
		if p, ok := d.Folders[up]; ok && counts(p) && float64(c.Delta()*sign) >= 0.9*float64(p.Delta()*sign) {
			explained[up] = true
		}
	}
	var out []Change
	for key, c := range d.Folders {
		if counts(c) && !explained[key] {
			out = append(out, c)
		}
	}
	if counts(d.RootFiles) {
		c := d.RootFiles
		c.Path = RootFilesPath
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Delta() != b.Delta() {
			return a.Delta()*sign > b.Delta()*sign
		}
		if depthOf(a.Path) != depthOf(b.Path) {
			return depthOf(a.Path) > depthOf(b.Path)
		}
		return strings.ToLower(a.Path) < strings.ToLower(b.Path)
	})
	return out
}

// NotCompared is the folders whose difference says nothing, by path.
func (d *Diff) NotCompared() []string {
	var out []string
	for _, c := range d.Folders {
		if c.Kind == Unreadable {
			out = append(out, c.Path)
		}
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i]) < strings.ToLower(out[j]) })
	return out
}
