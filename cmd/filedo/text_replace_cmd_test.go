//go:build windows

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"filedo/statedir"
)

// Concurrent replace-text runs on one file take turns so every non-conflicting
// edit lands without target-missing, file-in-use, silent loss, or leftover
// partial files (FILEDO-1480).
func TestReplaceText_ConcurrentPreservesAllEdits(t *testing.T) {
	for _, noUndo := range []bool{false, true} {
		name := "recycle-undo"
		if noUndo {
			name = "no-undo"
		}
		t.Run(name, func(t *testing.T) {
			t.Setenv(statedir.EnvOverride, t.TempDir())
			newFakeRecycleBackend(t)

			dir := t.TempDir()
			target := filepath.Join(dir, "shared.txt")

			const writers = 12
			var seed strings.Builder
			for i := range writers {
				fmt.Fprintf(&seed, "line_%02d = old_%02d\r\n", i, i)
			}
			if err := os.WriteFile(target, []byte(seed.String()), 0o644); err != nil {
				t.Fatal(err)
			}

			pairsFiles := make([]string, writers)
			for i := range writers {
				pf := filepath.Join(dir, fmt.Sprintf("pairs_%02d.json", i))
				body := fmt.Sprintf(`[{"old":"old_%02d","new":"new_%02d","expect":1}]`, i, i)
				if err := os.WriteFile(pf, []byte(body), 0o644); err != nil {
					t.Fatal(err)
				}
				pairsFiles[i] = pf
			}

			var wg sync.WaitGroup
			errs := make(chan error, writers)
			for i := range writers {
				wg.Add(1)
				go func(idx int) {
					defer wg.Done()
					args := []string{target, "--pairs", pairsFiles[idx]}
					if noUndo {
						args = append(args, "--no-undo")
					}
					opts, err := parseReplaceTextArgs(args)
					if err != nil {
						errs <- fmt.Errorf("writer %d parse: %w", idx, err)
						return
					}
					targetPaths, err := resolveReplaceTextTargets(opts.targets)
					if err != nil {
						errs <- fmt.Errorf("writer %d resolve: %w", idx, err)
						return
					}
					rel, err := acquireEditTurns(inspectContext(), targetPaths)
					if err != nil {
						errs <- fmt.Errorf("writer %d turn: %w", idx, err)
						return
					}
					defer rel()
					if err := validateReplaceTextPaths(targetPaths); err != nil {
						errs <- fmt.Errorf("writer %d validate: %w", idx, err)
						return
					}
					if err := runReplaceTextWithTargets(opts, targetPaths, target, false); err != nil {
						errs <- fmt.Errorf("writer %d run: %w", idx, err)
					}
				}(i)
			}
			wg.Wait()
			close(errs)

			for err := range errs {
				t.Errorf("concurrent replace-text failed: %v", err)
			}

			got, err := os.ReadFile(target)
			if err != nil {
				t.Fatal(err)
			}
			content := string(got)
			for i := range writers {
				wantLine := fmt.Sprintf("line_%02d = new_%02d", i, i)
				if !strings.Contains(content, wantLine) {
					t.Fatalf("missing edit from writer %d (%q) in:\n%s", i, wantLine, content)
				}
			}
			noPartialOf(t, target)
		})
	}
}

// An external modification during preparation (even same-size within 1 ms)
// is refused with exit 12 source-changed without touching the file or leaving
// a staged partial (FILEDO-1480).
func TestReplaceText_ExternalModificationRefusedSourceChanged(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	newFakeRecycleBackend(t)

	dir := t.TempDir()
	target := filepath.Join(dir, "ext.txt")
	pairsFile := filepath.Join(dir, "pairs.json")
	if err := os.WriteFile(target, []byte("alpha = 1111\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pairsFile, []byte(`[{"old":"1111","new":"2222","expect":1}]`), 0o644); err != nil {
		t.Fatal(err)
	}

	origHook := replaceTextBeforeCommitCheck
	t.Cleanup(func() { replaceTextBeforeCommitCheck = origHook })

	externalBytes := []byte("alpha = 9999\n") // exact same byte length as original
	replaceTextBeforeCommitCheck = func(p string) {
		info, err := os.Lstat(p)
		if err != nil {
			t.Errorf("stat before external write: %v", err)
			return
		}
		if err := os.WriteFile(p, externalBytes, 0o644); err != nil {
			t.Errorf("external write: %v", err)
			return
		}
		// Bump mtime by 1 ms (well inside old 2 s sameModTime tolerance).
		bumped := info.ModTime().Add(time.Millisecond)
		if err := os.Chtimes(p, bumped, bumped); err != nil {
			t.Errorf("chtimes: %v", err)
		}
	}

	ans, raw, code := runJSONDispatch(t, "replace-text", target, "--pairs", pairsFile, "--json")
	if code != 12 || ans.Reason != reasonSourceChanged {
		t.Fatalf("expected exit 12 %s, got code=%d reason=%q raw=%s", reasonSourceChanged, code, ans.Reason, raw)
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(externalBytes) {
		t.Fatalf("external bytes overwritten: got %q, want %q", string(got), string(externalBytes))
	}
	noPartialOf(t, target)
}
