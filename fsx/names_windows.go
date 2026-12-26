//go:build windows

package fsx

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// A name read from a folder may end in a dot or a space: other systems and the
// `\\?\` spelling create such names. Windows drops the ending from an ordinary
// path, so `x\dot.` is not found or, worse, is another file called `dot`
// (FILEDO-0994, FILEDO-1094). Such a path is written in the `\\?\` spelling,
// which is taken literally; LongPath, os and filepath.Join keep it. A path that
// a person typed is not changed: there the ending is dropped, as everywhere.

// PlainName reports whether an ordinary path can name an entry called name. A
// file called NUL is one more that needs the `\\?\` spelling.
func PlainName(name string) bool {
	if name == "" || name == "." || name == ".." {
		return true
	}
	return name[len(name)-1] != '.' && name[len(name)-1] != ' ' && (len(name) > 7 || !devices[strings.ToUpper(name)])
}

var devices = map[string]bool{"CON": true, "PRN": true, "AUX": true, "NUL": true, "CONIN$": true, "CONOUT$": true}

func init() {
	for _, n := range []string{"1", "2", "3", "4", "5", "6", "7", "8", "9", "\u00b9", "\u00b2", "\u00b3"} {
		devices["COM"+n], devices["LPT"+n] = true, true
	}
}

// Exact is full in the `\\?\` spelling when a name in it is one that Windows, or
// a version of it before 11, takes for a device: NUL, aux.c, com1.log.
func Exact(full string) string {
	for _, name := range strings.FieldsFunc(full[len(filepath.VolumeName(full)):], func(r rune) bool { return r == '\\' || r == '/' }) {
		stem, _, _ := strings.Cut(name, ".")
		if devices[strings.ToUpper(strings.TrimRight(stem, " "))] {
			return literal(full)
		}
	}
	return full
}

// Child is the path of the entry name that was read from the folder dir.
func Child(dir, name string) string {
	full := filepath.Join(dir, name)
	if PlainName(name) {
		return full
	}
	return literal(full)
}

// Under is filepath.Join(root, rel) for a rel made of names read from folders.
func Under(root, rel string) string {
	full := filepath.Join(root, rel)
	if !strings.ContainsAny(rel, ". ") {
		return full
	}
	for _, name := range strings.FieldsFunc(rel, func(r rune) bool { return r == '\\' || r == '/' }) {
		if !PlainName(name) {
			return literal(full)
		}
	}
	return full
}

// literal is the `\\?\` spelling of a path, without the clean-up of the ending
// that filepath.Abs does.
func literal(p string) string {
	switch {
	case strings.HasPrefix(p, `\\?\`), strings.HasPrefix(p, `\\.\`):
		return p
	case strings.HasPrefix(p, `\\`):
		return `\\?\UNC\` + p[2:]
	case filepath.IsAbs(p):
		return `\\?\` + p
	}
	if filepath.VolumeName(p) != "" || p != "" && p[0] == '\\' {
		return p // `C:name` and `\name` keep the meaning Windows gives them
	}
	wd, err := os.Getwd()
	if err != nil {
		return p
	}
	return literal(filepath.Join(wd, p))
}

// Abs is filepath.Abs, except that a path in the `\\?\` spelling keeps its
// endings: Windows drops them even there, and the result names another file.
func Abs(p string) (string, error) {
	if LiteralOnly(p) {
		return filepath.Clean(p), nil
	}
	return filepath.Abs(p)
}

// LiteralOnly reports a `\\?\` path that names another file, or none, in the
// ordinary spelling, because a name in it ends in a dot or a space.
func LiteralOnly(p string) bool {
	if !strings.HasPrefix(p, `\\?\`) {
		return false
	}
	for _, name := range strings.FieldsFunc(p[4:], func(r rune) bool { return r == '\\' || r == '/' }) {
		if !PlainName(name) {
			return true
		}
	}
	return false
}

// Typed is a path as a person typed it, without the blanks around it. A `\\?\`
// path keeps those at its end, where they are a part of the name.
func Typed(raw string) string {
	if p := strings.TrimLeft(raw, " \t\r\n"); LiteralOnly(p) {
		return p
	}
	return strings.TrimSpace(raw)
}

// HasMask reports a * or ? in a path; the ? of a `\\?\` prefix is not one.
func HasMask(p string) bool {
	return strings.ContainsAny(p[len(filepath.VolumeName(p)):], "*?")
}

// MatchName reports whether a name fits a pattern. Only * and ? stand for
// something else: a bracket is a common part of a Windows name, and read as a
// class of characters it would pick the files of another folder (FILEDO-1207).
// Case does not count, as in every Windows name: *.jpg takes IMG.JPG too.
func MatchName(pattern, name string) bool {
	ok, _ := filepath.Match(strings.ToLower(strings.ReplaceAll(pattern, "[", "[[]")), strings.ToLower(name))
	return ok
}

// Glob is filepath.Glob with the paths of Child and the patterns of MatchName.
func Glob(pattern string) ([]string, error) {
	vol := len(filepath.VolumeName(pattern))
	if !strings.ContainsAny(pattern[vol:], `*?`) {
		if _, err := os.Lstat(pattern); err != nil {
			return nil, nil
		}
		return []string{pattern}, nil
	}
	dir, file := filepath.Split(pattern)
	switch {
	case dir == "":
		dir = "."
	case len(dir) > vol+1:
		dir = dir[:len(dir)-1]
	}
	dirs := []string{dir}
	if len(dir) > vol && strings.ContainsAny(dir[vol:], `*?`) {
		if dir == pattern {
			return nil, filepath.ErrBadPattern
		}
		var err error
		if dirs, err = Glob(dir); err != nil {
			return nil, err
		}
	}
	var found []string
	for _, d := range dirs {
		if info, err := os.Stat(d); err != nil || !info.IsDir() {
			continue
		}
		des, _ := os.ReadDir(d) // sorted; what cannot be read is left out, as in filepath.Glob
		for _, de := range des {
			if MatchName(file, de.Name()) {
				found = append(found, Child(d, de.Name()))
			}
		}
	}
	return found, nil
}

// Rel is filepath.Rel for a path that Child, Under, Walk or WalkDir made below root.
func Rel(root, path string) (string, error) {
	if strings.HasPrefix(path, `\\?\`) && !strings.HasPrefix(root, `\\?\`) {
		root = literal(filepath.Clean(root))
	}
	return filepath.Rel(root, path)
}

// Walk is filepath.Walk with the paths of Child.
func Walk(root string, fn filepath.WalkFunc) error {
	info, err := os.Lstat(root)
	if err != nil {
		err = fn(root, nil, err)
	} else {
		err = walk(root, info, fn)
	}
	if err == filepath.SkipDir || err == filepath.SkipAll {
		return nil
	}
	return err
}

func walk(path string, info fs.FileInfo, fn filepath.WalkFunc) error {
	if !info.IsDir() {
		return fn(path, info, nil)
	}
	des, err := os.ReadDir(path) // sorted
	ferr := fn(path, info, err)
	if err != nil || ferr != nil {
		return ferr // an unreadable folder is told once, with its error
	}
	for _, de := range des {
		child := Child(path, de.Name())
		ci, err := os.Lstat(child)
		if err != nil {
			if err := fn(child, ci, err); err != nil && err != filepath.SkipDir {
				return err
			}
			continue
		}
		if err := walk(child, ci, fn); err != nil && (!ci.IsDir() || err != filepath.SkipDir) {
			return err
		}
	}
	return nil
}

// WalkDir is filepath.WalkDir with the paths of Child.
func WalkDir(root string, fn fs.WalkDirFunc) error {
	info, err := os.Lstat(root)
	if err != nil {
		err = fn(root, nil, err)
	} else {
		err = walkDir(root, fs.FileInfoToDirEntry(info), fn)
	}
	if err == filepath.SkipDir || err == filepath.SkipAll {
		return nil
	}
	return err
}

func walkDir(path string, d fs.DirEntry, fn fs.WalkDirFunc) error {
	if err := fn(path, d, nil); err != nil || !d.IsDir() {
		if err == filepath.SkipDir && d.IsDir() {
			return nil
		}
		return err
	}
	des, err := os.ReadDir(path)
	if err != nil {
		if err = fn(path, d, err); err != nil {
			if err == filepath.SkipDir && d.IsDir() {
				return nil
			}
			return err
		}
	}
	for _, de := range des {
		if err := walkDir(Child(path, de.Name()), de, fn); err != nil {
			if err == filepath.SkipDir {
				break
			}
			return err
		}
	}
	return nil
}
