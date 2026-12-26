//go:build windows

package backupzip

import (
	"errors"
	"os"
	"reflect"
	"sort"
	"testing"
)

// `dot.` was looked for as `dot`: it was counted as gone, or the wrong file was
// packed under its name (FILEDO-1094).
func TestWalkNamesWhatRestoreRefuses(t *testing.T) {
	root := t.TempDir()
	x := `\\?\` + root + `\`
	for _, d := range []string{`dir.`, `empty `, `ok`} {
		if err := os.Mkdir(x+d, 0o755); err != nil {
			t.Skipf("this volume does not take such names: %v", err)
		}
	}
	for _, f := range []string{`dot`, `dot.`, `dir.\in`, `ok\in`} {
		if err := os.WriteFile(x+f, []byte(f), 0o644); err != nil {
			t.Skipf("this volume does not take such names: %v", err)
		}
	}
	for _, workers := range []int{1, 4} {
		_, err := Walk(root, WalkOptions{Workers: workers, TolerateGone: true})
		var ne *NameError
		if !errors.As(err, &ne) {
			t.Errorf("%d workers: %v, want a NameError", workers, err)
		}
		w, err := Walk(root, WalkOptions{Workers: workers, TolerateGone: true, LeaveOutNames: true})
		if err != nil {
			t.Fatal(err)
		}
		var in, out []string
		for _, e := range w.Entries {
			in = append(in, e.Rel)
		}
		for _, l := range w.LeftOut {
			out = append(out, l.Rel)
			if l.Reason != LeftOutName {
				t.Errorf("%s: reason %q", l.Rel, l.Reason)
			}
		}
		sort.Strings(in)
		sort.Strings(out)
		if want := []string{"dot", "ok", "ok/in"}; !reflect.DeepEqual(in, want) {
			t.Errorf("%d workers: packs %q, want %q", workers, in, want)
		}
		if want := []string{"dir./in", "dot.", "empty "}; !reflect.DeepEqual(out, want) {
			t.Errorf("%d workers: leaves out %q, want %q", workers, out, want)
		}
		if w.Files != 2 || w.Bytes != int64(len("dot")+len(`ok\in`)) || w.Gone != 0 {
			t.Errorf("%d workers: %d files, %d bytes, %d gone", workers, w.Files, w.Bytes, w.Gone)
		}
	}
}
