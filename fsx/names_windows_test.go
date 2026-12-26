//go:build windows

package fsx

import (
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestChildIsLiteralOnlyWhereTheNameNeedsIt(t *testing.T) {
	for _, c := range []struct{ dir, name, want string }{
		{`C:\a`, `f.txt`, `C:\a\f.txt`},
		{`C:\a`, `f.`, `\\?\C:\a\f.`},
		{`C:\a`, `f `, `\\?\C:\a\f `},
		{`\\srv\share\a`, `f.`, `\\?\UNC\srv\share\a\f.`},
		{`\\?\C:\a.`, `f`, `\\?\C:\a.\f`},
		{`\\?\C:\a.`, `f.`, `\\?\C:\a.\f.`},
	} {
		if got := Child(c.dir, c.name); got != c.want {
			t.Errorf("Child(%q, %q) = %q, want %q", c.dir, c.name, got, c.want)
		}
		if rel, err := Rel(c.dir, Child(c.dir, c.name)); err != nil || rel != c.name {
			t.Errorf("Rel(%q) = %q, %v, want %q", c.dir, rel, err, c.name)
		}
	}
	for _, c := range []struct{ rel, want string }{
		{`b\f.txt`, `C:\a\b\f.txt`},
		{`b.\f`, `\\?\C:\a\b.\f`},
		{`b/f `, `\\?\C:\a\b\f `},
		{`.`, `C:\a`},
		{`..\f`, `C:\f`},
	} {
		if got := Under(`C:\a`, c.rel); got != c.want {
			t.Errorf("Under(%q) = %q, want %q", c.rel, got, c.want)
		}
	}
}

// A sibling `dot` beside `dot.` is what an ordinary path opens instead.
func TestWalkReachesNamesEndingInADotOrASpace(t *testing.T) {
	root := t.TempDir()
	x := `\\?\` + root
	want := []string{`.`, `dot`, `dot\in`, `dot.`, `dot.\in`, `f`, `f `, `f.`}
	for _, d := range []string{`dot`, `dot.`} {
		if err := os.Mkdir(x+`\`+d, 0o755); err != nil {
			t.Skipf("this volume does not take such names: %v", err)
		}
	}
	for _, f := range []string{`dot\in`, `dot.\in`, `f`, `f `, `f.`} {
		if err := os.WriteFile(x+`\`+f, []byte(f), 0o644); err != nil {
			t.Skipf("this volume does not take such names: %v", err)
		}
	}
	check := func(got *[]string, path string, dir bool, err error) error {
		if err != nil {
			t.Errorf("%s: %v", path, err)
			return nil
		}
		rel, err := Rel(root, path)
		if err != nil {
			t.Fatal(err)
		}
		*got = append(*got, rel)
		if !dir {
			if b, err := os.ReadFile(path); err != nil || string(b) != rel {
				t.Errorf("%s holds %q (%v), want its own bytes %q", path, b, err, rel)
			}
		}
		return nil
	}
	var a, b []string
	if err := Walk(root, func(p string, i fs.FileInfo, err error) error { return check(&a, p, i != nil && i.IsDir(), err) }); err != nil {
		t.Fatal(err)
	}
	if err := WalkDir(root, func(p string, d fs.DirEntry, err error) error { return check(&b, p, d != nil && d.IsDir(), err) }); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(a, want) || !reflect.DeepEqual(b, want) {
		t.Errorf("Walk %q\nWalkDir %q\nwant %q", a, b, want)
	}
}

// Ordinary names, and every way a callback can stop, go as in the standard library.
func TestWalkIsTheStandardOneForOrdinaryNames(t *testing.T) {
	root := t.TempDir()
	for _, f := range []string{`a\1`, `a\2`, `b\c\3`, `b\4`, `z`} {
		p := filepath.Join(root, f)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, stop := range []string{"", ".", "a", `a\1`, `b\c`, "z", "missing"} {
		for _, with := range []error{filepath.SkipDir, filepath.SkipAll, fs.ErrInvalid} {
			start := root
			if stop == "missing" {
				start = filepath.Join(root, stop)
			}
			visit := func(got *[]string, p string) error {
				rel, _ := filepath.Rel(root, p)
				*got = append(*got, rel)
				if rel == stop {
					return with
				}
				return nil
			}
			var got, want [2][]string
			gotErr := Walk(start, func(p string, _ fs.FileInfo, _ error) error { return visit(&got[0], p) })
			wantErr := filepath.Walk(start, func(p string, _ fs.FileInfo, _ error) error { return visit(&want[0], p) })
			gotErrD := WalkDir(start, func(p string, _ fs.DirEntry, _ error) error { return visit(&got[1], p) })
			wantErrD := filepath.WalkDir(start, func(p string, _ fs.DirEntry, _ error) error { return visit(&want[1], p) })
			if !reflect.DeepEqual(got, want) || gotErr != wantErr || gotErrD != wantErrD {
				t.Errorf("stop at %q with %v: %q %v %v, want %q %v %v", stop, with, got, gotErr, gotErrD, want, wantErr, wantErrD)
			}
		}
	}
}

func TestTypedPathsKeepALiteralEnding(t *testing.T) {
	for _, c := range []struct{ raw, typed, abs string }{
		{` \\?\C:\a\f. `, `\\?\C:\a\f. `, `\\?\C:\a\f. `},
		{`\\?\C:\a.\b\..\f`, `\\?\C:\a.\b\..\f`, `\\?\C:\a.\f`},
		{` C:\a\f. `, `C:\a\f.`, `C:\a\f`},
		{` \\?\C:\a\f`, `\\?\C:\a\f`, `\\?\C:\a\f`},
	} {
		if got := Typed(c.raw); got != c.typed {
			t.Errorf("Typed(%q) = %q, want %q", c.raw, got, c.typed)
		}
		if got, err := Abs(c.typed); err != nil || got != c.abs {
			t.Errorf("Abs(%q) = %q, %v, want %q", c.typed, got, err, c.abs)
		}
	}
	for p, want := range map[string]bool{`\\?\C:\a`: false, `\\?\C:\a*`: true, `\\?\UNC\s\h\a`: false, `C:\a?`: true} {
		if HasMask(p) != want {
			t.Errorf("HasMask(%q) = %v", p, !want)
		}
	}
}

func TestGlobIsTheStandardOneAndKeepsEndings(t *testing.T) {
	root := t.TempDir()
	for _, f := range []string{`a\1.txt`, `a\2.log`, `ab\1.txt`, `b\[x].txt`} {
		p := filepath.Join(root, f)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, g := range []string{`a\*`, `*\1.txt`, `a*\*.txt`, `a\?.log`, `no\*`, `a\1.txt`, `a\none`, `*`, `a\1.txt\*`} {
		p := filepath.Join(root, g)
		got, gotErr := Glob(p)
		want, wantErr := filepath.Glob(p)
		if len(got) != len(want) || len(got) > 0 && !reflect.DeepEqual(got, want) || gotErr != wantErr {
			t.Errorf("Glob(%q) = %q, %v, want %q, %v", g, got, gotErr, want, wantErr)
		}
	}
	// A bracket is a letter like any other, in a folder and in a name.
	for g, want := range map[string]string{`b\[x]*`: `b\[x].txt`, `b\[x].txt`: `b\[x].txt`, `b\[*`: `b\[x].txt`, `B\*].TXT`: `B\[x].txt`, `[b]\*`: "", `[ab]\?.txt`: "", `a\[1]*`: "", `[`: "", `*\[`: ""} {
		got, err := Glob(filepath.Join(root, g))
		if err != nil || strings.Join(got, "|") != strings.Trim(filepath.Join(root, want), `\`) && (want != "" || len(got) != 0) {
			t.Errorf("Glob(%q) = %q, %v, want %q", g, got, err, want)
		}
	}
	x := `\\?\` + root + `\a\`
	if err := os.WriteFile(x+`1.txt.`, nil, 0o644); err != nil {
		t.Skipf("this volume does not take such names: %v", err)
	}
	got, err := Glob(filepath.Join(root, `a\1*`))
	if want := []string{filepath.Join(root, `a\1.txt`), x + `1.txt.`}; err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("Glob = %q, %v, want %q", got, err, want)
	}
}
