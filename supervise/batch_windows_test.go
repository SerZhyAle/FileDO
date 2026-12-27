//go:build windows

package supervise

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A batch file whose path holds a space, given an argument that holds one (FILEDO-1730).
func TestRun_BatchFileWithSpacesInPathAndArgument(t *testing.T) {
	root := t.TempDir()
	for _, c := range []struct{ name, dir, program, arg string }{
		{"spaced path, plain argument", "sp ace", "c.cmd", "plain"},
		{"spaced path, spaced argument", "sp ace", "c.cmd", "two words"},
		{"plain path, spaced argument", "plain", "c.cmd", "two words"},
		{"plain path, plain argument", "plain", "c.cmd", "plain"},
		{"bat without extension", "sp ace", "b", "two words"},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := filepath.Join(root, c.dir)
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			file := c.program
			if filepath.Ext(file) == "" {
				file += ".bat"
			}
			if err := os.WriteFile(filepath.Join(dir, file), []byte("@echo arg=%~1\r\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			res, err := Run(context.Background(), Config{
				Program: filepath.Join(dir, c.program), Args: []string{c.arg},
				LogPath: filepath.Join(t.TempDir(), "run.log"), Timeout: 4 * time.Second,
			})
			if err != nil || res.Status != StatusPassed || !strings.Contains(strings.Join(res.Tail, "\n"), "arg="+c.arg) {
				t.Fatalf("status %s, exit %d, tail %q, %v", res.Status, res.ExitCode, res.Tail, err)
			}
		})
	}
}
