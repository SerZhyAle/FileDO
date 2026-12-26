//go:build windows

package dirwatch

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"slices"
	"strings"

	"filedo/fsx"
)

type entry struct {
	path    string // relative, as spelled on disk
	dir     bool
	size    int64
	modNano int64
}

// tree is what the folder holds, by lower-case relative path.
type tree map[string]entry

func entryOf(rel string, info fs.FileInfo) entry {
	return entry{path: rel, dir: info.IsDir(), size: info.Size(), modNano: info.ModTime().UnixNano()}
}

func join(dir, name string) string {
	if dir == "" {
		return name
	}
	return dir + `\` + name
}

// full is the path of rel on disk; a name ending in a dot or a space stays itself.
func full(root, rel string) string {
	if rel == "" {
		return root
	}
	for _, name := range strings.Split(rel, `\`) {
		root = fsx.Child(root, name)
	}
	return root
}

// scan reads the folder rel into t. A folder below the root that cannot be read
// keeps what old knew of it, so that a passing refusal is not a mass deletion.
func scan(ctx context.Context, o *Options, rel string, old, t tree) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	entries, err := os.ReadDir(full(o.Root, rel))
	if err != nil {
		if rel == "" {
			return err
		}
		if !errors.Is(err, fs.ErrNotExist) {
			prefix := strings.ToLower(rel) + `\`
			for key, e := range old {
				if strings.HasPrefix(key, prefix) {
					t[key] = e
				}
			}
		}
		return nil
	}
	for _, de := range entries {
		child := join(rel, de.Name())
		if o.excluded(child) {
			continue
		}
		info, err := de.Info()
		if err != nil {
			continue // gone since it was listed
		}
		e := entryOf(child, info)
		t[strings.ToLower(child)] = e
		if e.dir && o.Recursive {
			if err := scan(ctx, o, child, old, t); err != nil {
				return err
			}
		}
	}
	return nil
}

// diff is what turns old into now. Deletions come first, the deepest first;
// then creations and modifications, parents first.
func diff(old, now tree) []Event {
	var gone, rest []Event
	for key, e := range old {
		if n, ok := now[key]; !ok || n.dir != e.dir {
			gone = append(gone, Event{Kind: Deleted, Path: e.path, IsDir: e.dir})
		}
	}
	for key, n := range now {
		e, ok := old[key]
		switch {
		case !ok || e.dir != n.dir:
			rest = append(rest, Event{Kind: Created, Path: n.path, IsDir: n.dir})
		case !n.dir && (e.size != n.size || e.modNano != n.modNano):
			rest = append(rest, Event{Kind: Modified, Path: n.path})
		}
	}
	slices.SortFunc(gone, func(a, b Event) int { return strings.Compare(b.Path, a.Path) })
	slices.SortFunc(rest, func(a, b Event) int { return strings.Compare(a.Path, b.Path) })
	return append(gone, rest...)
}

// remove drops key and everything under it.
func (t tree) remove(key string) {
	e, ok := t[key]
	delete(t, key)
	if ok && !e.dir {
		return
	}
	for k := range t {
		if strings.HasPrefix(k, key+`\`) {
			delete(t, k)
		}
	}
}

// rename moves from, and everything under it, to to.
func (t tree) rename(from, to string) {
	fromKey, toKey := strings.ToLower(from), strings.ToLower(to)
	moved := tree{}
	for k, e := range t {
		if k == fromKey || strings.HasPrefix(k, fromKey+`\`) {
			delete(t, k)
			e.path = to + e.path[len(from):]
			moved[toKey+k[len(fromKey):]] = e
		}
	}
	for k, e := range moved {
		t[k] = e
	}
}
