package fsx

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// The kept answer must be the one Windows gives for the path itself.
func TestVolumePathNameAnswersAsWindowsDoes(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "in")
	if err := os.MkdirAll(in, 0o755); err != nil {
		t.Fatal(err)
	}
	windir := os.Getenv("SystemRoot")
	paths := []string{dir, in, in + `\`, in + `\..`, `C:\`, `C:`, windir, filepath.VolumeName(dir) + `\`, `.`, `\\?\` + in, `NUL`}
	for i := range 4 {
		p := filepath.Join(in, fmt.Sprint(i))
		if i%2 == 0 {
			_ = os.WriteFile(p, []byte("x"), 0o644)
		}
		paths = append(paths, p, filepath.Join(in, "missing", fmt.Sprint(i)), filepath.Join(windir, fmt.Sprint(i)))
	}
	for i, target := range []string{windir, in} { // a junction to another folder, often on another drive
		link := filepath.Join(in, fmt.Sprintf("link%d", i))
		if exec.Command("cmd", "/c", "mklink", "/J", link, target).Run() == nil {
			paths = append(paths, link, filepath.Join(link, "a"), filepath.Join(link, "b"), filepath.Join(link, "system32", "c"))
		}
	}
	for round := range 2 {
		for _, p := range paths {
			want, werr := askVolumePathName(LongPath(p))
			got, err := VolumePathName(p)
			if got != want || (err == nil) != (werr == nil) {
				t.Errorf("round %d: VolumePathName(%q) = %q, %v; Windows says %q, %v", round, p, got, err, want, werr)
			}
		}
	}
}

func BenchmarkVolumePathName(b *testing.B) {
	p := filepath.Join(os.Getenv("SystemRoot"), "System32", "drivers", "etc", "hosts")
	for b.Loop() {
		_, _ = VolumePathName(p)
	}
}
