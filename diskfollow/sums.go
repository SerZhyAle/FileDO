package diskfollow

import (
	"cmp"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"filedo/histstore"
)

// Sums adds the changes of one volume up per folder and minute until they are
// taken as lines of the history. Add is fit for Options.Changes.
type Sums struct {
	root  string
	leave []string

	mu   sync.Mutex
	sums map[folderMinute]*histstore.Changes
}

// NewSums names the indexed folder of the volume ("C:\") and the folders that are
// left out with all below them: the service's own data folder, or the history
// would record itself.
func NewSums(root string, leave ...string) *Sums {
	s := &Sums{root: root}
	for _, l := range leave {
		if l != "" {
			s.leave = append(s.leave, filepath.Clean(l))
		}
	}
	return s
}

func below(path, dir string) bool {
	dir = strings.TrimSuffix(dir, `\`)
	return len(path) >= len(dir) && strings.EqualFold(path[:len(dir)], dir) &&
		(len(path) == len(dir) || path[len(dir)] == '\\')
}

// Add takes one change.
func (s *Sums) Add(c FolderChange) {
	path := filepath.Join(s.root, filepath.FromSlash(c.Path))
	if slices.ContainsFunc(s.leave, func(l string) bool { return below(path, l) }) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	k := folderMinute{path, c.Time.Unix()}
	sum := s.sums[k]
	if sum == nil {
		if s.sums == nil {
			s.sums = map[folderMinute]*histstore.Changes{}
		}
		sum = &histstore.Changes{Path: path}
		s.sums[k] = sum
	}
	sum.Created += c.Created
	sum.Deleted += c.Deleted
	sum.Changed += c.Changed
	sum.MovedIn += c.MovedIn
	sum.MovedOut += c.MovedOut
	sum.Bytes += c.Bytes
}

// Take returns the folder lines collected since the last Take, oldest first. A
// line's time is the start of its minute.
func (s *Sums) Take() []histstore.Line {
	s.mu.Lock()
	sums := s.sums
	s.sums = nil
	s.mu.Unlock()
	lines := make([]histstore.Line, 0, len(sums))
	for k, c := range sums {
		lines = append(lines, histstore.Line{K: histstore.KindFolder, T: k.minute * 1000, Changes: *c})
	}
	slices.SortFunc(lines, func(a, b histstore.Line) int {
		return cmp.Or(cmp.Compare(a.T, b.T), cmp.Compare(a.Path, b.Path))
	})
	return lines
}
